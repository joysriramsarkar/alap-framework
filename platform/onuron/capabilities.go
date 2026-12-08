package onuron

import (
	"fmt"
	"sort"
	"strings"
)

// CapabilityProvider is the authority consulted before an operation that
// requires a capability is allowed to proceed. It represents one of the
// trusted Onuron sources of permission: a signed package manifest, a trusted
// publisher, an explicit user consent decision, or the nilrt permission
// broker.
//
// Granted must return (false, nil) when the capability is unknown or denied.
// A non-nil error means the authority could not be reached; callers must fail
// closed (deny) in that case.
type CapabilityProvider interface {
	Granted(capability string) (bool, error)
}

// PermissionBroker is an alias for CapabilityProvider. It is the preferred
// name when the provider is the nilrt permission broker.
type PermissionBroker = CapabilityProvider

// CapabilityGranter is an optional extension implemented by providers that
// support an explicit grant request (for example, a user-consent prompt or the
// nilrt broker). RequestCapabilities and ApplyManifestPermissions use it when
// available.
type CapabilityGranter interface {
	Grant(capability string) error
}

// CapabilityRevoker is an optional extension implemented by providers that can
// process a revocation. RevokeCapability calls it when available but always
// enforces a local deny override, so a provider failure cannot re-enable a
// revoked capability.
type CapabilityRevoker interface {
	Revoke(capability string) error
}

// PermissionError reports that a capability-gated operation was denied. It is
// returned by RequireCapability and by every capability-gated Adapter method.
type PermissionError struct {
	Capability string
	Reason     string
	Err        error
}

// Error implements the error interface.
func (e *PermissionError) Error() string {
	if e == nil {
		return "onuron: permission denied"
	}
	msg := fmt.Sprintf("onuron: permission denied for capability %q", e.Capability)
	if e.Reason != "" {
		msg += ": " + e.Reason
	}
	return msg
}

// Unwrap exposes the underlying provider error, if any.
func (e *PermissionError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// capabilityState returns a snapshot of the local grant state for name.
// The caller must not hold a.mu.
func (a *Adapter) capabilityState(name string) (granted, revoked bool, provider CapabilityProvider) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.capabilities[name], a.revoked[name], a.provider
}

// SetCapabilityProvider configures the trusted authority consulted for
// capabilities that have not been explicitly granted by the embedding host.
// Passing nil restores the safe deny-by-default behaviour.
func (a *Adapter) SetCapabilityProvider(provider CapabilityProvider) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.provider = provider
}

// GrantCapabilities explicitly grants capabilities to this adapter. It is
// intended for trusted host/embedder code after the package signature has been
// verified and user consent obtained. It does not consult the provider; use
// RequestCapabilities or ApplyManifestPermissions for broker-mediated grants.
func (a *Adapter) GrantCapabilities(names ...string) error {
	if len(names) == 0 {
		return fmt.Errorf("onuron: no capabilities specified")
	}
	cleaned := make([]string, 0, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			return fmt.Errorf("onuron: empty capability name")
		}
		cleaned = append(cleaned, name)
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.capabilities == nil {
		a.capabilities = make(map[string]bool)
	}
	if a.revoked == nil {
		a.revoked = make(map[string]bool)
	}
	for _, name := range cleaned {
		a.capabilities[name] = true
		delete(a.revoked, name)
	}
	return nil
}

// RevokeCapability removes an explicit grant and records a deny override. The
// override also wins over a provider that would otherwise grant the
// capability, so revocation cannot be undone by a permissive broker. If the
// provider implements CapabilityRevoker its Revoke method is called; a failure
// is reported but the local deny override remains in effect.
func (a *Adapter) RevokeCapability(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("onuron: empty capability name")
	}

	a.mu.Lock()
	delete(a.capabilities, name)
	if a.revoked == nil {
		a.revoked = make(map[string]bool)
	}
	a.revoked[name] = true
	provider := a.provider
	a.mu.Unlock()

	if revoker, ok := provider.(CapabilityRevoker); ok {
		if err := revoker.Revoke(name); err != nil {
			return fmt.Errorf("onuron: provider failed to revoke capability %q: %w", name, err)
		}
	}
	return nil
}

// Capabilities returns the capabilities explicitly granted to this adapter, in
// sorted order. Capabilities that are only granted dynamically by the provider
// are not included because a provider is not required to be enumerable.
func (a *Adapter) Capabilities() []string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	names := make([]string, 0, len(a.capabilities))
	for name, granted := range a.capabilities {
		if granted {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// CheckCapability reports whether the adapter currently holds a capability.
// It never panics and fails closed: an absent provider, a revoked capability,
// a provider denial, or a provider error all yield false.
func (a *Adapter) CheckCapability(capName string) bool {
	capName = strings.TrimSpace(capName)
	if capName == "" {
		return false
	}

	granted, revoked, provider := a.capabilityState(capName)
	if granted {
		return true
	}
	if revoked || provider == nil {
		return false
	}

	ok, err := provider.Granted(capName)
	if err != nil {
		return false
	}
	return ok
}

// RequireCapability returns nil when the capability is held and a descriptive
// *PermissionError otherwise. Capability-gated Adapter operations use it so a
// denial is always reported rather than causing a panic.
func (a *Adapter) RequireCapability(capName string) error {
	name := strings.TrimSpace(capName)
	if name == "" {
		return &PermissionError{Capability: capName, Reason: "empty capability name"}
	}

	granted, revoked, provider := a.capabilityState(name)
	if granted {
		return nil
	}
	if revoked {
		return &PermissionError{Capability: name, Reason: "capability has been revoked"}
	}
	if provider == nil {
		return &PermissionError{Capability: name, Reason: "no capability provider configured; deny by default"}
	}

	ok, err := provider.Granted(name)
	if err != nil {
		return &PermissionError{
			Capability: name,
			Reason:     "capability provider error: " + err.Error(),
			Err:        err,
		}
	}
	if !ok {
		return &PermissionError{Capability: name, Reason: "not granted by capability provider"}
	}
	return nil
}

// RequestCapabilities asks the configured provider to grant each capability.
// Providers that implement CapabilityGranter receive an explicit Grant call;
// otherwise their Granted method is consulted. Capabilities already held are
// skipped. A denial or provider error stops the request and is returned as a
// *PermissionError.
//
// Approved capabilities are recorded locally and remain in effect until
// RevokeCapability is called. A provider-side revocation that happens after a
// successful request is not observed automatically; hosts should revoke
// locally when the broker reports a change.
func (a *Adapter) RequestCapabilities(names ...string) error {
	cleaned := make([]string, 0, len(names))
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			return fmt.Errorf("onuron: empty capability name")
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		cleaned = append(cleaned, name)
	}

	for _, name := range cleaned {
		a.mu.RLock()
		locallyGranted := a.capabilities[name]
		a.mu.RUnlock()
		if locallyGranted {
			continue
		}
		_, _, provider := a.capabilityState(name)
		if err := a.requestCapability(provider, name); err != nil {
			return err
		}
	}
	return nil
}

func (a *Adapter) requestCapability(provider CapabilityProvider, name string) error {
	if provider == nil {
		return &PermissionError{Capability: name, Reason: "no capability provider configured; deny by default"}
	}

	if granter, ok := provider.(CapabilityGranter); ok {
		if err := granter.Grant(name); err != nil {
			return &PermissionError{
				Capability: name,
				Reason:     "capability provider denied grant: " + err.Error(),
				Err:        err,
			}
		}
	} else {
		ok, err := provider.Granted(name)
		if err != nil {
			return &PermissionError{
				Capability: name,
				Reason:     "capability provider error: " + err.Error(),
				Err:        err,
			}
		}
		if !ok {
			return &PermissionError{Capability: name, Reason: "not granted by capability provider"}
		}
	}

	// Record the provider-approved grant locally. This keeps behaviour stable
	// if the provider is later replaced or becomes temporarily unavailable.
	a.mu.Lock()
	if a.capabilities == nil {
		a.capabilities = make(map[string]bool)
	}
	delete(a.revoked, name)
	a.capabilities[name] = true
	a.mu.Unlock()
	return nil
}
