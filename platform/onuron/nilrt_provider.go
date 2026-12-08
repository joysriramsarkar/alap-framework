package onuron

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// RPCClient is the minimal NilBus client surface used by NilRTProvider. The
// concrete *nilbus.Client satisfies it. Keeping the interface small lets tests
// and embedders substitute a fake without a live Onuron host.
type RPCClient interface {
	Call(service, method string, payload []byte) ([]byte, error)
}

// ContextRPCClient is an optional extension of RPCClient for clients that can
// honor cancellation. When the configured client implements it, NilRTProvider
// calls CallContext so a timeout cancels the underlying transport. Otherwise
// NilRTProvider runs Call in a goroutine and reports a timeout when the
// deadline elapses; the discarded call may continue in the background until the
// client returns because a non-context Call cannot be cancelled.
type ContextRPCClient interface {
	CallContext(ctx context.Context, service, method string, payload []byte) ([]byte, error)
}

// Defaults used by NilRTProvider when the configuration leaves the
// corresponding field empty. They match the names reserved by the (not yet
// in-tree) nilrt permission broker.
const (
	DefaultNilRTService       = "org.onuron.PermissionService"
	DefaultNilRTCheckMethod   = "Check"
	DefaultNilRTRequestMethod = "Request"
	DefaultNilRTRevokeMethod  = "Revoke"
	DefaultNilRTTimeout       = 2 * time.Second
)

// Bounds applied to every broker exchange. They keep a hostile or buggy peer
// from forcing unbounded allocation or parsing work.
const (
	MaxNilRTRequestBytes    = 8 << 10
	MaxNilRTResponseBytes   = 8 << 10
	MaxNilRTCapabilityBytes = 256
	MaxNilRTReasonRunes     = 200
	MaxNilRTBusTargetBytes  = 255
)

// Errors returned by NilRTProvider. They are safe to compare with errors.Is;
// none of them embeds request or response payload bytes.
var (
	// ErrNilRTNoClient means the provider was constructed without an RPC client.
	ErrNilRTNoClient = errors.New("onuron: nilrt permission broker has no RPC client")
	// ErrNilRTTimeout means the broker did not answer before the configured deadline.
	ErrNilRTTimeout = errors.New("onuron: nilrt permission broker call timed out")
	// ErrNilRTInvalidTarget means the configured service or method name is invalid.
	ErrNilRTInvalidTarget = errors.New("onuron: nilrt permission service or method is invalid")
	// ErrNilRTRequestTooLarge means the encoded request exceeded MaxNilRTRequestBytes.
	ErrNilRTRequestTooLarge = errors.New("onuron: nilrt permission request exceeds size limit")
	// ErrNilRTResponseTooLarge means the broker response exceeded MaxNilRTResponseBytes.
	ErrNilRTResponseTooLarge = errors.New("onuron: nilrt permission response exceeds size limit")
	// ErrNilRTMalformedResponse means the response was not a bounded JSON object
	// with a boolean granted field.
	ErrNilRTMalformedResponse = errors.New("onuron: nilrt permission broker returned a malformed response")
	// ErrNilRTUnexpectedStatus means the response carried a status the provider
	// does not understand. The call fails closed.
	ErrNilRTUnexpectedStatus = errors.New("onuron: nilrt permission broker returned an unexpected status")
	// ErrNilRTDenied means the broker answered with granted=false.
	ErrNilRTDenied = errors.New("onuron: nilrt permission broker denied the capability")

	errNilRTProvider = errors.New("onuron: nilrt permission provider is nil")
)

// NilRTProviderConfig configures a NilRTProvider.
type NilRTProviderConfig struct {
	// Client is the NilBus client used to reach the permission broker. A nil
	// client is allowed; every permission check then fails closed with
	// ErrNilRTNoClient.
	Client RPCClient
	// Service and Method select the check RPC. Empty values default to
	// DefaultNilRTService and DefaultNilRTCheckMethod.
	Service string
	Method  string
	// RequestMethod is used by Request/Grant. Empty defaults to
	// DefaultNilRTRequestMethod.
	RequestMethod string
	// RevokeMethod is used by Revoke. Empty defaults to DefaultNilRTRevokeMethod.
	RevokeMethod string
	// Timeout bounds each broker call. Values <= 0 default to DefaultNilRTTimeout.
	Timeout time.Duration
	// CacheTTL is how long a broker decision is reused for check calls. Values
	// <= 0 disable caching; caching is opt-in so that revocation at the broker
	// is observed promptly unless the embedder explicitly accepts a TTL.
	CacheTTL time.Duration
	// AppID and PackageID are passed as request metadata. They are NOT
	// authentication: the broker must authenticate the bus peer separately.
	AppID     string
	PackageID string
}

// NilRTDecision is the broker's answer to a permission request.
type NilRTDecision struct {
	Granted bool
	Reason  string
}

// CapabilityRequester is an optional extension implemented by NilRTProvider for
// explicit, reason-carrying permission requests. The returned decision is
// informational; callers that want the grant recorded on an Adapter must still
// go through Adapter.GrantCapabilities or Adapter.RequestCapabilities.
type CapabilityRequester interface {
	Request(capability, reason string) (NilRTDecision, error)
}

// NilRTProvider is a CapabilityProvider backed by the nilrt permission broker
// over NilBus.
//
// # Trust boundary
//
// AppID and PackageID are request metadata used by broker policy. They are not
// credentials and are not proof of identity. The bus peer/trust boundary
// (for example Unix socket permissions and the broker's knowledge of which
// process sent a request) must authenticate the caller. A process able to call
// the broker directly can claim any app or package identifier, so the broker
// must never treat these fields as authentication.
//
// # Failure behaviour
//
// Every failure mode fails closed: a nil client, RPC error, timeout, oversized
// request or response, malformed JSON, or an unexpected status all yield a
// denial. Responses are parsed only after a size check and never panic on a nil
// response. Errors never contain request or response payload bytes; transport
// errors from the client are wrapped so callers can classify them.
//
// # Concurrency
//
// NilRTProvider is safe for concurrent use. The configured RPCClient must also
// be safe for concurrent use (nilbus.Client is).
type NilRTProvider struct {
	client        RPCClient
	service       string
	method        string
	requestMethod string
	revokeMethod  string
	timeout       time.Duration
	cacheTTL      time.Duration
	appID         string
	packageID     string

	mu         sync.Mutex
	cache      map[string]nilRTCacheEntry
	generation uint64
	now        func() time.Time
}

type nilRTCacheEntry struct {
	decision NilRTDecision
	expires  time.Time
}

// NewNilRTProvider builds a permission provider from cfg. Invalid service or
// method names are retained and rejected at call time with
// ErrNilRTInvalidTarget, so an invalid configuration fails closed rather than
// silently falling back to a different service.
func NewNilRTProvider(cfg NilRTProviderConfig) *NilRTProvider {
	provider := &NilRTProvider{
		client:        cfg.Client,
		service:       strings.TrimSpace(cfg.Service),
		method:        strings.TrimSpace(cfg.Method),
		requestMethod: strings.TrimSpace(cfg.RequestMethod),
		revokeMethod:  strings.TrimSpace(cfg.RevokeMethod),
		timeout:       cfg.Timeout,
		cacheTTL:      cfg.CacheTTL,
		appID:         strings.TrimSpace(cfg.AppID),
		packageID:     strings.TrimSpace(cfg.PackageID),
		cache:         make(map[string]nilRTCacheEntry),
		now:           time.Now,
	}
	if provider.service == "" {
		provider.service = DefaultNilRTService
	}
	if provider.method == "" {
		provider.method = DefaultNilRTCheckMethod
	}
	if provider.requestMethod == "" {
		provider.requestMethod = DefaultNilRTRequestMethod
	}
	if provider.revokeMethod == "" {
		provider.revokeMethod = DefaultNilRTRevokeMethod
	}
	if provider.timeout <= 0 {
		provider.timeout = DefaultNilRTTimeout
	}
	return provider
}

// Granted implements CapabilityProvider. It consults the broker's check RPC,
// subject to the configured cache, and denies on every error.
func (p *NilRTProvider) Granted(capability string) (bool, error) {
	if p == nil {
		return false, errNilRTProvider
	}
	name, err := normalizeNilRTCapability(capability)
	if err != nil {
		return false, err
	}
	if decision, ok := p.cachedDecision(name); ok {
		return decision.Granted, nil
	}
	generation := p.cacheGeneration()

	payload, err := p.marshalRequest(nilRTCheckRequest{
		Capability: name,
		AppID:      p.appID,
		PackageID:  p.packageID,
	})
	if err != nil {
		return false, err
	}
	data, err := p.call(p.method, payload)
	if err != nil {
		return false, err
	}
	decision, err := parseNilRTResponse(data)
	if err != nil {
		return false, err
	}
	p.storeDecision(name, decision, generation)
	return decision.Granted, nil
}

// Request asks the broker to grant capability, passing reason for the broker's
// policy/consent flow. It always performs a fresh RPC (a cached denial must not
// prevent a user from approving a request) and stores the answer in the cache.
func (p *NilRTProvider) Request(capability, reason string) (NilRTDecision, error) {
	if p == nil {
		return NilRTDecision{}, errNilRTProvider
	}
	name, err := normalizeNilRTCapability(capability)
	if err != nil {
		return NilRTDecision{}, err
	}
	generation := p.cacheGeneration()
	payload, err := p.marshalRequest(nilRTGrantRequest{
		Capability: name,
		Reason:     sanitizeNilRTReason(reason),
		AppID:      p.appID,
		PackageID:  p.packageID,
	})
	if err != nil {
		return NilRTDecision{}, err
	}
	data, err := p.call(p.requestMethod, payload)
	if err != nil {
		return NilRTDecision{}, err
	}
	decision, err := parseNilRTResponse(data)
	if err != nil {
		return NilRTDecision{}, err
	}
	p.storeDecision(name, decision, generation)
	return decision, nil
}

// Grant implements CapabilityGranter. Adapter.RequestCapabilities uses it to
// obtain an explicit broker grant and then records the grant locally. A broker
// denial is returned as an error wrapping ErrNilRTDenied.
func (p *NilRTProvider) Grant(capability string) error {
	decision, err := p.Request(capability, "")
	if err != nil {
		return err
	}
	if decision.Granted {
		return nil
	}
	name := strings.TrimSpace(capability)
	if decision.Reason != "" {
		return fmt.Errorf("%w: %q: %s", ErrNilRTDenied, name, decision.Reason)
	}
	return fmt.Errorf("%w: %q", ErrNilRTDenied, name)
}

// Revoke implements CapabilityRevoker. The local cache entry is always removed
// before the broker is contacted, so a transport failure cannot leave a stale
// cached grant behind. Adapter.RevokeCapability additionally records a local
// deny override that wins over any later broker grant.
func (p *NilRTProvider) Revoke(capability string) error {
	if p == nil {
		return errNilRTProvider
	}
	name, err := normalizeNilRTCapability(capability)
	if err != nil {
		return err
	}
	p.Invalidate(name)

	payload, err := p.marshalRequest(nilRTRevokeRequest{
		Capability: name,
		AppID:      p.appID,
		PackageID:  p.packageID,
	})
	if err != nil {
		return err
	}
	data, err := p.call(p.revokeMethod, payload)
	if err != nil {
		return err
	}
	return parseNilRTRevokeResponse(data)
}

// Invalidate removes the cached decision for capability. It is safe to call on
// a nil provider.
func (p *NilRTProvider) Invalidate(capability string) {
	if p == nil {
		return
	}
	capability = strings.TrimSpace(capability)
	if capability == "" {
		return
	}
	p.mu.Lock()
	delete(p.cache, capability)
	p.generation++
	p.mu.Unlock()
}

// InvalidateAll removes every cached decision. It is safe to call on a nil
// provider.
func (p *NilRTProvider) InvalidateAll() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.cache = make(map[string]nilRTCacheEntry)
	p.generation++
	p.mu.Unlock()
}

func (p *NilRTProvider) cachedDecision(capability string) (NilRTDecision, bool) {
	if p.cacheTTL <= 0 {
		return NilRTDecision{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.cache[capability]
	if !ok {
		return NilRTDecision{}, false
	}
	if !p.clock().Before(entry.expires) {
		delete(p.cache, capability)
		return NilRTDecision{}, false
	}
	return entry.decision, true
}

func (p *NilRTProvider) storeDecision(capability string, decision NilRTDecision, generation uint64) {
	if p.cacheTTL <= 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	// An explicit invalidation (for example a revocation) happened while the
	// RPC was in flight: do not resurrect the stale answer.
	if generation != p.generation {
		return
	}
	if p.cache == nil {
		p.cache = make(map[string]nilRTCacheEntry)
	}
	p.cache[capability] = nilRTCacheEntry{
		decision: decision,
		expires:  p.clock().Add(p.cacheTTL),
	}
}

func (p *NilRTProvider) cacheGeneration() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.generation
}

func (p *NilRTProvider) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

func (p *NilRTProvider) marshalRequest(value any) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("onuron: encoding nilrt permission request: %w", err)
	}
	if len(data) > MaxNilRTRequestBytes {
		return nil, ErrNilRTRequestTooLarge
	}
	return data, nil
}

func (p *NilRTProvider) call(method string, payload []byte) ([]byte, error) {
	if p == nil {
		return nil, errNilRTProvider
	}
	if p.client == nil {
		return nil, ErrNilRTNoClient
	}
	if !validNilRTBusTarget(p.service) || !validNilRTBusTarget(method) {
		return nil, fmt.Errorf("%w: %q.%q", ErrNilRTInvalidTarget, p.service, method)
	}
	if len(payload) > MaxNilRTRequestBytes {
		return nil, ErrNilRTRequestTooLarge
	}

	ctx, cancel := context.WithTimeout(context.Background(), p.timeout)
	defer cancel()

	if client, ok := p.client.(ContextRPCClient); ok {
		data, err := client.CallContext(ctx, p.service, method, payload)
		if err != nil {
			return nil, wrapNilRTCallError(err, p.service, method)
		}
		return data, nil
	}

	// Call has no context. Run it in a goroutine and abandon the result when the
	// deadline expires. The buffered channel lets the goroutine finish cleanly
	// once the client's own timeout fires.
	type callResult struct {
		data []byte
		err  error
	}
	results := make(chan callResult, 1)
	go func() {
		data, err := p.client.Call(p.service, method, payload)
		results <- callResult{data: data, err: err}
	}()

	select {
	case result := <-results:
		if result.err != nil {
			return nil, wrapNilRTCallError(result.err, p.service, method)
		}
		return result.data, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("%w: %s.%s", ErrNilRTTimeout, p.service, method)
	}
}

func wrapNilRTCallError(err error, service, method string) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return fmt.Errorf("%w: %s.%s", ErrNilRTTimeout, service, method)
	}
	return fmt.Errorf("onuron: nilrt permission broker call %s.%s failed: %w", service, method, err)
}

type nilRTCheckRequest struct {
	Capability string `json:"capability"`
	AppID      string `json:"app_id,omitempty"`
	PackageID  string `json:"package_id,omitempty"`
}

type nilRTGrantRequest struct {
	Capability string `json:"capability"`
	Reason     string `json:"reason,omitempty"`
	AppID      string `json:"app_id,omitempty"`
	PackageID  string `json:"package_id,omitempty"`
}

type nilRTRevokeRequest struct {
	Capability string `json:"capability"`
	AppID      string `json:"app_id,omitempty"`
	PackageID  string `json:"package_id,omitempty"`
}

func parseNilRTResponse(data []byte) (NilRTDecision, error) {
	if len(data) > MaxNilRTResponseBytes {
		return NilRTDecision{}, ErrNilRTResponseTooLarge
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return NilRTDecision{}, fmt.Errorf("%w: empty response", ErrNilRTMalformedResponse)
	}

	var response struct {
		Granted *bool  `json:"granted"`
		Reason  string `json:"reason"`
		Status  string `json:"status"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return NilRTDecision{}, fmt.Errorf("%w", ErrNilRTMalformedResponse)
	}
	if response.Granted == nil {
		return NilRTDecision{}, fmt.Errorf("%w: missing granted field", ErrNilRTMalformedResponse)
	}

	ok, denied := classifyNilRTStatus(response.Status)
	if !ok {
		return NilRTDecision{}, fmt.Errorf("%w: %q", ErrNilRTUnexpectedStatus, sanitizeNilRTReason(response.Status))
	}
	decision := NilRTDecision{
		Granted: *response.Granted,
		Reason:  sanitizeNilRTReason(response.Reason),
	}
	// An explicit denial status wins over a contradictory granted=true field.
	if denied {
		decision.Granted = false
	}
	return decision, nil
}

func parseNilRTRevokeResponse(data []byte) error {
	if len(data) > MaxNilRTResponseBytes {
		return ErrNilRTResponseTooLarge
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}

	var response struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return fmt.Errorf("%w", ErrNilRTMalformedResponse)
	}
	ok, denied := classifyNilRTStatus(response.Status)
	if !ok || denied {
		return fmt.Errorf("%w: %q", ErrNilRTUnexpectedStatus, sanitizeNilRTReason(response.Status))
	}
	return nil
}

func classifyNilRTStatus(status string) (ok, denied bool) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "", "ok", "success", "granted", "allowed", "allow":
		return true, false
	case "denied", "deny", "forbidden", "rejected":
		return true, true
	default:
		return false, false
	}
}

func normalizeNilRTCapability(capability string) (string, error) {
	capability = strings.TrimSpace(capability)
	if capability == "" {
		return "", errors.New("onuron: nilrt capability name is empty")
	}
	if len(capability) > MaxNilRTCapabilityBytes {
		return "", fmt.Errorf("onuron: nilrt capability name exceeds %d bytes", MaxNilRTCapabilityBytes)
	}
	if !validCapabilityName(capability) {
		return "", fmt.Errorf("onuron: nilrt capability name %q is invalid", capability)
	}
	return capability, nil
}

func validNilRTBusTarget(target string) bool {
	return target != "" &&
		len(target) <= MaxNilRTBusTargetBytes &&
		validCapabilityName(target)
}

func sanitizeNilRTReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return ""
	}
	var builder strings.Builder
	count := 0
	for _, r := range reason {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			r = ' '
		case r < 0x20 || r == 0x7f:
			continue
		}
		builder.WriteRune(r)
		count++
		if count >= MaxNilRTReasonRunes {
			break
		}
	}
	return strings.TrimSpace(builder.String())
}
