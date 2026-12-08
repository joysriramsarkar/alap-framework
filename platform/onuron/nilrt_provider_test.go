package onuron

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joysriramsarkar/alap-framework/platform/onuron/nilbus"
)

// Compile-time checks: the real NilBus client satisfies the minimal interface,
// and NilRTProvider satisfies every permission-provider extension.
var (
	_ RPCClient           = (*nilbus.Client)(nil)
	_ CapabilityProvider  = (*NilRTProvider)(nil)
	_ CapabilityGranter   = (*NilRTProvider)(nil)
	_ CapabilityRevoker   = (*NilRTProvider)(nil)
	_ CapabilityRequester = (*NilRTProvider)(nil)
)

type nilRTRPCCall struct {
	service string
	method  string
	payload []byte
}

type fakeNilRTRPC struct {
	mu        sync.Mutex
	calls     []nilRTRPCCall
	responder func(service, method string, payload []byte) ([]byte, error)
	block     <-chan struct{}
}

func (f *fakeNilRTRPC) Call(service, method string, payload []byte) ([]byte, error) {
	f.mu.Lock()
	f.calls = append(f.calls, nilRTRPCCall{
		service: service,
		method:  method,
		payload: append([]byte(nil), payload...),
	})
	responder := f.responder
	block := f.block
	f.mu.Unlock()

	if block != nil {
		<-block
	}
	if responder == nil {
		return nil, errors.New("fake nilrt rpc has no responder")
	}
	return responder(service, method, payload)
}

func (f *fakeNilRTRPC) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeNilRTRPC) lastCall(t *testing.T) nilRTRPCCall {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		t.Fatal("expected at least one RPC call")
	}
	call := f.calls[len(f.calls)-1]
	call.payload = append([]byte(nil), call.payload...)
	return call
}

// fakeNilRTContextRPC advertises the optional context-aware surface. The
// provider must prefer CallContext and map its deadline error to ErrNilRTTimeout.
type fakeNilRTContextRPC struct {
	fakeNilRTRPC
}

func (f *fakeNilRTContextRPC) CallContext(ctx context.Context, service, method string, payload []byte) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func decodeNilRTPayload(t *testing.T, payload []byte) map[string]any {
	t.Helper()
	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatalf("request payload is not JSON: %v", err)
	}
	return decoded
}

func TestNilRTProviderGrantedUsesDefaultsAndMetadata(t *testing.T) {
	fake := &fakeNilRTRPC{responder: func(service, method string, payload []byte) ([]byte, error) {
		return []byte(`{"granted":true}`), nil
	}}
	provider := NewNilRTProvider(NilRTProviderConfig{
		Client:    fake,
		AppID:     "org.example.app",
		PackageID: "org.example.app.pkg",
	})

	granted, err := provider.Granted("notifications")
	if err != nil {
		t.Fatalf("Granted failed: %v", err)
	}
	if !granted {
		t.Fatal("expected broker grant")
	}

	call := fake.lastCall(t)
	if call.service != DefaultNilRTService {
		t.Fatalf("service = %q, want %q", call.service, DefaultNilRTService)
	}
	if call.method != DefaultNilRTCheckMethod {
		t.Fatalf("method = %q, want %q", call.method, DefaultNilRTCheckMethod)
	}
	request := decodeNilRTPayload(t, call.payload)
	if request["capability"] != "notifications" {
		t.Fatalf("capability = %v", request["capability"])
	}
	if request["app_id"] != "org.example.app" {
		t.Fatalf("app_id = %v", request["app_id"])
	}
	if request["package_id"] != "org.example.app.pkg" {
		t.Fatalf("package_id = %v", request["package_id"])
	}
}

func TestNilRTProviderCustomServiceAndMethod(t *testing.T) {
	fake := &fakeNilRTRPC{responder: func(service, method string, payload []byte) ([]byte, error) {
		return []byte(`{"granted":true}`), nil
	}}
	provider := NewNilRTProvider(NilRTProviderConfig{
		Client:  fake,
		Service: "com.example.Permissions",
		Method:  "Authorize",
	})

	granted, err := provider.Granted("sensors")
	if err != nil || !granted {
		t.Fatalf("Granted = %v, %v", granted, err)
	}
	call := fake.lastCall(t)
	if call.service != "com.example.Permissions" || call.method != "Authorize" {
		t.Fatalf("called %s.%s", call.service, call.method)
	}
}

func TestNilRTProviderDenies(t *testing.T) {
	fake := &fakeNilRTRPC{responder: func(service, method string, payload []byte) ([]byte, error) {
		return []byte(`{"granted":false,"reason":"user denied"}`), nil
	}}
	provider := NewNilRTProvider(NilRTProviderConfig{Client: fake})

	granted, err := provider.Granted("notifications")
	if err != nil {
		t.Fatalf("a clean denial must not be reported as a provider error: %v", err)
	}
	if granted {
		t.Fatal("expected denial")
	}

	decision, err := provider.Request("notifications", "needed for reminders")
	if err != nil {
		t.Fatalf("Request failed: %v", err)
	}
	if decision.Granted || decision.Reason != "user denied" {
		t.Fatalf("decision = %+v", decision)
	}
}

func TestNilRTProviderRPCErrorFailsClosed(t *testing.T) {
	rpcErr := errors.New("transport down")
	fake := &fakeNilRTRPC{responder: func(service, method string, payload []byte) ([]byte, error) {
		return nil, rpcErr
	}}
	provider := NewNilRTProvider(NilRTProviderConfig{Client: fake})

	granted, err := provider.Granted("notifications")
	if granted {
		t.Fatal("RPC error must deny")
	}
	if !errors.Is(err, rpcErr) {
		t.Fatalf("expected wrapped RPC error, got %v", err)
	}
}

func TestNilRTProviderMalformedAndOversizedResponses(t *testing.T) {
	cases := []struct {
		name string
		body []byte
		want error
	}{
		{name: "nil response", body: nil, want: ErrNilRTMalformedResponse},
		{name: "whitespace", body: []byte("   "), want: ErrNilRTMalformedResponse},
		{name: "invalid json", body: []byte("not json"), want: ErrNilRTMalformedResponse},
		{name: "missing granted", body: []byte(`{"reason":"x"}`), want: ErrNilRTMalformedResponse},
		{name: "wrong granted type", body: []byte(`{"granted":"yes"}`), want: ErrNilRTMalformedResponse},
		{name: "array", body: []byte(`[true]`), want: ErrNilRTMalformedResponse},
		{name: "unexpected status", body: []byte(`{"granted":true,"status":"maintenance"}`), want: ErrNilRTUnexpectedStatus},
		{name: "oversized", body: bytes.Repeat([]byte("a"), MaxNilRTResponseBytes+1), want: ErrNilRTResponseTooLarge},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			body := tc.body
			fake := &fakeNilRTRPC{responder: func(service, method string, payload []byte) ([]byte, error) {
				return body, nil
			}}
			provider := NewNilRTProvider(NilRTProviderConfig{Client: fake})

			granted, err := provider.Granted("notifications")
			if granted {
				t.Fatal("malformed response must deny")
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want errors.Is(_, %v)", err, tc.want)
			}
		})
	}
}

func TestNilRTProviderDenialStatusWins(t *testing.T) {
	fake := &fakeNilRTRPC{responder: func(service, method string, payload []byte) ([]byte, error) {
		return []byte(`{"granted":true,"status":"denied"}`), nil
	}}
	provider := NewNilRTProvider(NilRTProviderConfig{Client: fake})

	granted, err := provider.Granted("notifications")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if granted {
		t.Fatal("an explicit denied status must override granted=true")
	}
}

func TestNilRTProviderTimeoutWithoutContext(t *testing.T) {
	release := make(chan struct{})
	fake := &fakeNilRTRPC{
		block: release,
		responder: func(service, method string, payload []byte) ([]byte, error) {
			return []byte(`{"granted":true}`), nil
		},
	}
	provider := NewNilRTProvider(NilRTProviderConfig{
		Client:  fake,
		Timeout: 20 * time.Millisecond,
	})
	defer close(release)

	start := time.Now()
	granted, err := provider.Granted("notifications")
	if granted {
		t.Fatal("timeout must deny")
	}
	if !errors.Is(err, ErrNilRTTimeout) {
		t.Fatalf("expected ErrNilRTTimeout, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("timeout took too long: %v", elapsed)
	}
}

func TestNilRTProviderTimeoutWithContextClient(t *testing.T) {
	provider := NewNilRTProvider(NilRTProviderConfig{
		Client:  &fakeNilRTContextRPC{},
		Timeout: 20 * time.Millisecond,
	})

	granted, err := provider.Granted("notifications")
	if granted {
		t.Fatal("context timeout must deny")
	}
	if !errors.Is(err, ErrNilRTTimeout) {
		t.Fatalf("expected ErrNilRTTimeout, got %v", err)
	}
}

func TestNilRTProviderNilClient(t *testing.T) {
	provider := NewNilRTProvider(NilRTProviderConfig{})

	granted, err := provider.Granted("notifications")
	if granted || !errors.Is(err, ErrNilRTNoClient) {
		t.Fatalf("Granted = %v, %v", granted, err)
	}
	if _, err := provider.Request("notifications", "reason"); !errors.Is(err, ErrNilRTNoClient) {
		t.Fatalf("Request error = %v", err)
	}
	if err := provider.Grant("notifications"); !errors.Is(err, ErrNilRTNoClient) {
		t.Fatalf("Grant error = %v", err)
	}
	if err := provider.Revoke("notifications"); !errors.Is(err, ErrNilRTNoClient) {
		t.Fatalf("Revoke error = %v", err)
	}
}

func TestNilRTProviderNilReceiverDoesNotPanic(t *testing.T) {
	var provider *NilRTProvider

	if granted, err := provider.Granted("notifications"); granted || err == nil {
		t.Fatalf("Granted = %v, %v", granted, err)
	}
	if _, err := provider.Request("notifications", "reason"); err == nil {
		t.Fatal("expected Request error on nil provider")
	}
	if err := provider.Grant("notifications"); err == nil {
		t.Fatal("expected Grant error on nil provider")
	}
	if err := provider.Revoke("notifications"); err == nil {
		t.Fatal("expected Revoke error on nil provider")
	}
	provider.Invalidate("notifications")
	provider.InvalidateAll()
}

func TestNilRTProviderInvalidBusTarget(t *testing.T) {
	cases := []struct {
		name    string
		service string
		method  string
	}{
		{name: "bad service", service: "bad service", method: "Check"},
		{name: "bad method", service: DefaultNilRTService, method: "Check Now"},
		{name: "long service", service: strings.Repeat("a", MaxNilRTBusTargetBytes+1), method: "Check"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeNilRTRPC{responder: func(service, method string, payload []byte) ([]byte, error) {
				return []byte(`{"granted":true}`), nil
			}}
			provider := NewNilRTProvider(NilRTProviderConfig{
				Client:  fake,
				Service: tc.service,
				Method:  tc.method,
			})
			if _, err := provider.Granted("notifications"); !errors.Is(err, ErrNilRTInvalidTarget) {
				t.Fatalf("error = %v, want ErrNilRTInvalidTarget", err)
			}
			if got := fake.callCount(); got != 0 {
				t.Fatalf("invalid target must not reach the bus, got %d calls", got)
			}
		})
	}
}

func TestNilRTProviderRequestSizeLimit(t *testing.T) {
	fake := &fakeNilRTRPC{responder: func(service, method string, payload []byte) ([]byte, error) {
		return []byte(`{"granted":true}`), nil
	}}

	t.Run("oversized metadata", func(t *testing.T) {
		provider := NewNilRTProvider(NilRTProviderConfig{
			Client: fake,
			AppID:  strings.Repeat("a", MaxNilRTRequestBytes),
		})
		if _, err := provider.Granted("notifications"); !errors.Is(err, ErrNilRTRequestTooLarge) {
			t.Fatalf("error = %v, want ErrNilRTRequestTooLarge", err)
		}
		if got := fake.callCount(); got != 0 {
			t.Fatalf("oversized request must not reach the bus, got %d calls", got)
		}
	})

	t.Run("oversized capability", func(t *testing.T) {
		provider := NewNilRTProvider(NilRTProviderConfig{Client: fake})
		if _, err := provider.Granted(strings.Repeat("a", MaxNilRTCapabilityBytes+1)); err == nil {
			t.Fatal("expected an error for an oversized capability name")
		}
		if got := fake.callCount(); got != 0 {
			t.Fatalf("invalid capability must not reach the bus, got %d calls", got)
		}
	})
}

func TestNilRTProviderCacheTTLAndInvalidation(t *testing.T) {
	var allow atomic.Bool
	allow.Store(true)
	fake := &fakeNilRTRPC{responder: func(service, method string, payload []byte) ([]byte, error) {
		if allow.Load() {
			return []byte(`{"granted":true}`), nil
		}
		return []byte(`{"granted":false,"reason":"expired at broker"}`), nil
	}}
	provider := NewNilRTProvider(NilRTProviderConfig{
		Client:   fake,
		CacheTTL: time.Minute,
	})
	now := time.Unix(1_700_000_000, 0)
	provider.now = func() time.Time { return now }

	if granted, err := provider.Granted("notifications"); err != nil || !granted {
		t.Fatalf("first check = %v, %v", granted, err)
	}
	if granted, err := provider.Granted("notifications"); err != nil || !granted {
		t.Fatalf("cached check = %v, %v", granted, err)
	}
	if got := fake.callCount(); got != 1 {
		t.Fatalf("expected one RPC while cached, got %d", got)
	}

	// Expire the entry and flip the broker to deny: the stale grant must not win.
	now = now.Add(2 * time.Minute)
	allow.Store(false)
	if granted, err := provider.Granted("notifications"); err != nil || granted {
		t.Fatalf("expired check = %v, %v", granted, err)
	}
	if got := fake.callCount(); got != 2 {
		t.Fatalf("expected RPC after expiry, got %d calls", got)
	}

	// Denials are cached too.
	if granted, err := provider.Granted("notifications"); err != nil || granted {
		t.Fatalf("cached denial = %v, %v", granted, err)
	}
	if got := fake.callCount(); got != 2 {
		t.Fatalf("cached denial must not call the broker, got %d calls", got)
	}

	// Explicit invalidation forces a fresh check.
	allow.Store(true)
	provider.Invalidate("notifications")
	if granted, err := provider.Granted("notifications"); err != nil || !granted {
		t.Fatalf("check after invalidation = %v, %v", granted, err)
	}
	if got := fake.callCount(); got != 3 {
		t.Fatalf("expected RPC after invalidation, got %d calls", got)
	}
}

func TestNilRTProviderInvalidationDuringInflightCheck(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var enterOnce sync.Once
	fake := &fakeNilRTRPC{}
	fake.responder = func(service, method string, payload []byte) ([]byte, error) {
		enterOnce.Do(func() { close(entered) })
		<-release
		return []byte(`{"granted":true}`), nil
	}
	provider := NewNilRTProvider(NilRTProviderConfig{
		Client:   fake,
		CacheTTL: time.Hour,
	})

	done := make(chan error, 1)
	go func() {
		_, err := provider.Granted("notifications")
		done <- err
	}()

	<-entered
	provider.Invalidate("notifications")
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("in-flight check failed: %v", err)
	}

	before := fake.callCount()
	granted, err := provider.Granted("notifications")
	if err != nil || !granted {
		t.Fatalf("check after in-flight invalidation = %v, %v", granted, err)
	}
	if got := fake.callCount(); got != before+1 {
		t.Fatalf("an in-flight grant must not be cached after invalidation; got %d calls", got)
	}
}

func TestNilRTProviderCacheDisabledByDefault(t *testing.T) {
	fake := &fakeNilRTRPC{responder: func(service, method string, payload []byte) ([]byte, error) {
		return []byte(`{"granted":true}`), nil
	}}
	provider := NewNilRTProvider(NilRTProviderConfig{Client: fake})

	for i := 0; i < 3; i++ {
		if granted, err := provider.Granted("notifications"); err != nil || !granted {
			t.Fatalf("check %d = %v, %v", i, granted, err)
		}
	}
	if got := fake.callCount(); got != 3 {
		t.Fatalf("caching must be opt-in, got %d calls for 3 checks", got)
	}
}

func TestNilRTProviderDoesNotCacheErrors(t *testing.T) {
	rpcErr := errors.New("temporary broker failure")
	fake := &fakeNilRTRPC{}
	fake.responder = func(service, method string, payload []byte) ([]byte, error) {
		if fake.callCount() == 1 {
			return nil, rpcErr
		}
		return []byte(`{"granted":true}`), nil
	}
	provider := NewNilRTProvider(NilRTProviderConfig{
		Client:   fake,
		CacheTTL: time.Hour,
	})

	if _, err := provider.Granted("notifications"); !errors.Is(err, rpcErr) {
		t.Fatalf("first check error = %v", err)
	}
	granted, err := provider.Granted("notifications")
	if err != nil || !granted {
		t.Fatalf("second check = %v, %v", granted, err)
	}
	if got := fake.callCount(); got != 2 {
		t.Fatalf("errors must not be cached, got %d calls", got)
	}
}

func TestNilRTProviderGrantAndRevokeMethods(t *testing.T) {
	fake := &fakeNilRTRPC{responder: func(service, method string, payload []byte) ([]byte, error) {
		switch method {
		case "Ask":
			return []byte(`{"granted":true}`), nil
		case "Withdraw":
			return []byte(`{"status":"ok"}`), nil
		default:
			return nil, errors.New("unexpected method " + method)
		}
	}}
	provider := NewNilRTProvider(NilRTProviderConfig{
		Client:        fake,
		RequestMethod: "Ask",
		RevokeMethod:  "Withdraw",
		AppID:         "org.example.app",
	})

	if err := provider.Grant("notifications"); err != nil {
		t.Fatalf("Grant failed: %v", err)
	}
	grantCall := fake.lastCall(t)
	if grantCall.method != "Ask" {
		t.Fatalf("grant method = %q", grantCall.method)
	}
	grantRequest := decodeNilRTPayload(t, grantCall.payload)
	if grantRequest["capability"] != "notifications" {
		t.Fatalf("grant capability = %v", grantRequest["capability"])
	}
	if grantRequest["app_id"] != "org.example.app" {
		t.Fatalf("grant app_id = %v", grantRequest["app_id"])
	}

	if err := provider.Revoke("notifications"); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	revokeCall := fake.lastCall(t)
	if revokeCall.method != "Withdraw" {
		t.Fatalf("revoke method = %q", revokeCall.method)
	}
	revokeRequest := decodeNilRTPayload(t, revokeCall.payload)
	if revokeRequest["capability"] != "notifications" {
		t.Fatalf("revoke capability = %v", revokeRequest["capability"])
	}
}

func TestNilRTProviderGrantDenial(t *testing.T) {
	fake := &fakeNilRTRPC{responder: func(service, method string, payload []byte) ([]byte, error) {
		return []byte(`{"granted":false,"reason":"policy forbids this"}`), nil
	}}
	provider := NewNilRTProvider(NilRTProviderConfig{Client: fake})

	err := provider.Grant("notifications")
	if !errors.Is(err, ErrNilRTDenied) {
		t.Fatalf("error = %v, want ErrNilRTDenied", err)
	}
	if !strings.Contains(err.Error(), "policy forbids this") {
		t.Fatalf("expected the broker reason, got %v", err)
	}
}

func TestNilRTProviderRequestSanitizesReason(t *testing.T) {
	fake := &fakeNilRTRPC{responder: func(service, method string, payload []byte) ([]byte, error) {
		return []byte(`{"granted":true,"reason":"ok"}`), nil
	}}
	provider := NewNilRTProvider(NilRTProviderConfig{
		Client: fake,
		AppID:  "org.example.app",
	})

	decision, err := provider.Request("camera", "line one\nline two\tend")
	if err != nil {
		t.Fatalf("Request failed: %v", err)
	}
	if !decision.Granted || decision.Reason != "ok" {
		t.Fatalf("decision = %+v", decision)
	}

	call := fake.lastCall(t)
	if call.method != DefaultNilRTRequestMethod {
		t.Fatalf("request method = %q", call.method)
	}
	request := decodeNilRTPayload(t, call.payload)
	if request["reason"] != "line one line two end" {
		t.Fatalf("sanitized reason = %q", request["reason"])
	}
	if request["app_id"] != "org.example.app" {
		t.Fatalf("app_id = %v", request["app_id"])
	}
}

func TestNilRTProviderRevokeInvalidatesCacheEvenOnError(t *testing.T) {
	revokeErr := errors.New("revoke unavailable")
	fake := &fakeNilRTRPC{responder: func(service, method string, payload []byte) ([]byte, error) {
		if method == DefaultNilRTRevokeMethod {
			return nil, revokeErr
		}
		return []byte(`{"granted":true}`), nil
	}}
	provider := NewNilRTProvider(NilRTProviderConfig{
		Client:   fake,
		CacheTTL: time.Hour,
	})

	if granted, err := provider.Granted("notifications"); err != nil || !granted {
		t.Fatalf("initial check = %v, %v", granted, err)
	}
	if err := provider.Revoke("notifications"); !errors.Is(err, revokeErr) {
		t.Fatalf("revoke error = %v", err)
	}
	if granted, err := provider.Granted("notifications"); err != nil || !granted {
		t.Fatalf("check after failed revoke = %v, %v", granted, err)
	}
	if got := fake.callCount(); got != 3 {
		t.Fatalf("failed revoke must still invalidate the cache; got %d calls", got)
	}
}

func TestNilRTProviderRevokeMalformedResponse(t *testing.T) {
	fake := &fakeNilRTRPC{responder: func(service, method string, payload []byte) ([]byte, error) {
		if method == DefaultNilRTRevokeMethod {
			return []byte("not json"), nil
		}
		return []byte(`{"granted":true}`), nil
	}}
	provider := NewNilRTProvider(NilRTProviderConfig{Client: fake})

	if err := provider.Revoke("notifications"); !errors.Is(err, ErrNilRTMalformedResponse) {
		t.Fatalf("revoke error = %v, want ErrNilRTMalformedResponse", err)
	}
}

func TestNilRTAdapterDenyByDefaultWithoutProvider(t *testing.T) {
	adapter := New()
	if adapter.CheckCapability("notifications") {
		t.Fatal("a new adapter must deny capabilities")
	}
	requirePermissionError(t, adapter.SendNotification("no", "no"), "notifications")
}

func TestNilRTAdapterProviderGrant(t *testing.T) {
	fake := &fakeNilRTRPC{responder: func(service, method string, payload []byte) ([]byte, error) {
		var request struct {
			Capability string `json:"capability"`
		}
		if err := json.Unmarshal(payload, &request); err != nil {
			return nil, err
		}
		if request.Capability == "notifications" {
			return []byte(`{"granted":true}`), nil
		}
		return []byte(`{"granted":false}`), nil
	}}
	provider := NewNilRTProvider(NilRTProviderConfig{Client: fake})

	adapter := New()
	adapter.SetCapabilityProvider(provider)
	if err := adapter.Init(); err != nil {
		t.Fatalf("adapter.Init failed: %v", err)
	}
	defer adapter.Shutdown()

	if !adapter.CheckCapability("notifications") {
		t.Fatal("expected provider grant")
	}
	if adapter.CheckCapability("sensors") {
		t.Fatal("unrelated capabilities must remain denied")
	}
	if err := adapter.SendNotification("Hello", "provider grant"); err != nil {
		t.Fatalf("SendNotification failed: %v", err)
	}
}

func TestNilRTAdapterProviderDenialFailsClosed(t *testing.T) {
	fake := &fakeNilRTRPC{responder: func(service, method string, payload []byte) ([]byte, error) {
		return []byte(`{"granted":false,"reason":"not allowed"}`), nil
	}}
	provider := NewNilRTProvider(NilRTProviderConfig{Client: fake})

	adapter := New()
	adapter.SetCapabilityProvider(provider)
	if err := adapter.Init(); err != nil {
		t.Fatalf("adapter.Init failed: %v", err)
	}
	defer adapter.Shutdown()

	if adapter.CheckCapability("notifications") {
		t.Fatal("broker denial must deny")
	}
	permissionErr := requirePermissionError(t, adapter.SendNotification("no", "no"), "notifications")
	if !strings.Contains(permissionErr.Reason, "not granted") {
		t.Fatalf("unexpected reason: %q", permissionErr.Reason)
	}
	if got := adapter.Capabilities(); len(got) != 0 {
		t.Fatalf("a broker denial must not create a local grant, got %v", got)
	}
}

func TestNilRTAdapterProviderErrorFailsClosed(t *testing.T) {
	rpcErr := errors.New("broker offline")
	fake := &fakeNilRTRPC{responder: func(service, method string, payload []byte) ([]byte, error) {
		return nil, rpcErr
	}}
	provider := NewNilRTProvider(NilRTProviderConfig{Client: fake})

	adapter := New()
	adapter.SetCapabilityProvider(provider)
	if err := adapter.Init(); err != nil {
		t.Fatalf("adapter.Init failed: %v", err)
	}
	defer adapter.Shutdown()

	if adapter.CheckCapability("notifications") {
		t.Fatal("provider error must deny")
	}
	permissionErr := requirePermissionError(t, adapter.SendNotification("no", "no"), "notifications")
	if !errors.Is(permissionErr, rpcErr) {
		t.Fatalf("expected wrapped RPC error, got %v", permissionErr)
	}
}

func TestNilRTAdapterRequestCapabilitiesRecordsGrant(t *testing.T) {
	fake := &fakeNilRTRPC{responder: func(service, method string, payload []byte) ([]byte, error) {
		if method == DefaultNilRTRequestMethod {
			return []byte(`{"granted":true}`), nil
		}
		return []byte(`{"granted":false}`), nil
	}}
	provider := NewNilRTProvider(NilRTProviderConfig{Client: fake})

	adapter := New()
	adapter.SetCapabilityProvider(provider)

	if err := adapter.RequestCapabilities("notifications"); err != nil {
		t.Fatalf("RequestCapabilities failed: %v", err)
	}
	if got, want := adapter.Capabilities(), []string{"notifications"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Capabilities() = %v, want %v", got, want)
	}
	if !adapter.CheckCapability("notifications") {
		t.Fatal("expected the recorded grant to be visible")
	}
	if call := fake.lastCall(t); call.method != DefaultNilRTRequestMethod {
		t.Fatalf("expected Request RPC, got %q", call.method)
	}
}

func TestNilRTAdapterRevokeOverridesProvider(t *testing.T) {
	fake := &fakeNilRTRPC{responder: func(service, method string, payload []byte) ([]byte, error) {
		if method == DefaultNilRTRevokeMethod {
			return []byte(`{"status":"ok"}`), nil
		}
		return []byte(`{"granted":true}`), nil
	}}
	provider := NewNilRTProvider(NilRTProviderConfig{Client: fake})

	adapter := New()
	adapter.SetCapabilityProvider(provider)

	if !adapter.CheckCapability("notifications") {
		t.Fatal("expected provider grant before revocation")
	}
	if err := adapter.RevokeCapability("notifications"); err != nil {
		t.Fatalf("RevokeCapability failed: %v", err)
	}
	if adapter.CheckCapability("notifications") {
		t.Fatal("local revocation must override a permissive broker")
	}
	if got := adapter.Capabilities(); len(got) != 0 {
		t.Fatalf("Capabilities() after revoke = %v", got)
	}

	// The broker itself still grants; the adapter deny override is what wins.
	if granted, err := provider.Granted("notifications"); err != nil || !granted {
		t.Fatalf("provider direct check = %v, %v", granted, err)
	}
}

func TestNilRTAdapterNilClientFailsClosed(t *testing.T) {
	adapter := New()
	adapter.SetCapabilityProvider(NewNilRTProvider(NilRTProviderConfig{}))

	if adapter.CheckCapability("notifications") {
		t.Fatal("a nil RPC client must deny")
	}
	permissionErr := requirePermissionError(t, adapter.SendNotification("no", "no"), "notifications")
	if !errors.Is(permissionErr, ErrNilRTNoClient) {
		t.Fatalf("expected ErrNilRTNoClient, got %v", permissionErr)
	}
}
