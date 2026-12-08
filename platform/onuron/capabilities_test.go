package onuron

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/joysriramsarkar/alap-framework/platform/onuron/nilhal"
)

type staticCapabilityProvider struct {
	granted map[string]bool
	err     error
}

func (p *staticCapabilityProvider) Granted(capability string) (bool, error) {
	if p.err != nil {
		return false, p.err
	}
	return p.granted[capability], nil
}

type grantingCapabilityProvider struct {
	granted    map[string]bool
	denied     map[string]bool
	grantErr   error
	grantCalls []string
}

func (p *grantingCapabilityProvider) Granted(capability string) (bool, error) {
	return p.granted[capability], nil
}

func (p *grantingCapabilityProvider) Grant(capability string) error {
	p.grantCalls = append(p.grantCalls, capability)
	if p.grantErr != nil {
		return p.grantErr
	}
	if p.denied[capability] {
		return errors.New("denied by policy")
	}
	if p.granted == nil {
		p.granted = make(map[string]bool)
	}
	p.granted[capability] = true
	return nil
}

type revokingCapabilityProvider struct {
	staticCapabilityProvider
	revoked   []string
	revokeErr error
}

func (p *revokingCapabilityProvider) Revoke(capability string) error {
	p.revoked = append(p.revoked, capability)
	if p.revokeErr != nil {
		return p.revokeErr
	}
	if p.granted != nil {
		p.granted[capability] = false
	}
	return nil
}

func requirePermissionError(t *testing.T, err error, capability string) *PermissionError {
	t.Helper()
	if err == nil {
		t.Fatalf("expected permission error for %q, got nil", capability)
	}
	var permissionErr *PermissionError
	if !errors.As(err, &permissionErr) {
		t.Fatalf("expected *PermissionError, got %T: %v", err, err)
	}
	if permissionErr.Capability != capability {
		t.Fatalf("expected capability %q, got %q", capability, permissionErr.Capability)
	}
	return permissionErr
}

func TestAdapterDeniesCapabilitiesByDefault(t *testing.T) {
	adapter := New()

	for _, capability := range []string{"storage.read", "notifications", "sensors", "network"} {
		if adapter.CheckCapability(capability) {
			t.Errorf("expected %q to be denied before Init", capability)
		}
	}
	if got := adapter.Capabilities(); len(got) != 0 {
		t.Errorf("expected no granted capabilities, got %v", got)
	}

	if err := adapter.Init(); err != nil {
		t.Fatalf("adapter.Init failed: %v", err)
	}
	defer adapter.Shutdown()

	for _, capability := range []string{"storage.read", "notifications", "sensors", "network"} {
		if adapter.CheckCapability(capability) {
			t.Errorf("Init must not grant %q", capability)
		}
	}

	requirePermissionError(t, adapter.SendNotification("title", "body"), "notifications")
	_, err := adapter.ReadSensorData(int(nilhal.SensorAccelerometer))
	requirePermissionError(t, err, "sensors")
}

func TestExplicitGrantAndRevoke(t *testing.T) {
	adapter := New()
	if err := adapter.Init(); err != nil {
		t.Fatalf("adapter.Init failed: %v", err)
	}
	defer adapter.Shutdown()

	if err := adapter.GrantCapabilities("sensors", "notifications"); err != nil {
		t.Fatalf("GrantCapabilities failed: %v", err)
	}
	want := []string{"notifications", "sensors"}
	if got := adapter.Capabilities(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Capabilities() = %v, want %v", got, want)
	}
	if !adapter.CheckCapability("notifications") || !adapter.CheckCapability("sensors") {
		t.Fatal("expected explicitly granted capabilities to be available")
	}

	if err := adapter.SendNotification("Welcome", "explicit grant"); err != nil {
		t.Fatalf("SendNotification failed: %v", err)
	}
	data, err := adapter.ReadSensorData(int(nilhal.SensorAccelerometer))
	if err != nil || len(data) != 3 {
		t.Fatalf("ReadSensorData = %v, %v", data, err)
	}

	if err := adapter.RevokeCapability("notifications"); err != nil {
		t.Fatalf("RevokeCapability failed: %v", err)
	}
	if adapter.CheckCapability("notifications") {
		t.Fatal("expected revoked capability to be denied")
	}
	requirePermissionError(t, adapter.SendNotification("nope", "revoked"), "notifications")
	if got := adapter.Capabilities(); !reflect.DeepEqual(got, []string{"sensors"}) {
		t.Fatalf("Capabilities() after revoke = %v", got)
	}

	if err := adapter.GrantCapabilities(); err == nil {
		t.Fatal("expected error granting an empty list")
	}
	if err := adapter.GrantCapabilities("   "); err == nil {
		t.Fatal("expected error granting a blank capability name")
	}
	if err := adapter.RevokeCapability(""); err == nil {
		t.Fatal("expected error revoking a blank capability name")
	}

	// Re-granting clears the deny override.
	if err := adapter.GrantCapabilities("notifications"); err != nil {
		t.Fatalf("re-grant failed: %v", err)
	}
	if !adapter.CheckCapability("notifications") {
		t.Fatal("expected re-granted capability to be available")
	}
}

func TestProviderDeniesCapability(t *testing.T) {
	adapter := New()
	adapter.SetCapabilityProvider(&staticCapabilityProvider{granted: map[string]bool{}})
	if err := adapter.Init(); err != nil {
		t.Fatalf("adapter.Init failed: %v", err)
	}
	defer adapter.Shutdown()

	if adapter.CheckCapability("notifications") {
		t.Fatal("expected provider denial")
	}
	permissionErr := requirePermissionError(t, adapter.SendNotification("no", "no"), "notifications")
	if !strings.Contains(permissionErr.Reason, "not granted") {
		t.Fatalf("expected provider denial reason, got %q", permissionErr.Reason)
	}
	if got := adapter.Capabilities(); len(got) != 0 {
		t.Fatalf("provider denial must not create local grants, got %v", got)
	}
}

func TestProviderGrantsCapability(t *testing.T) {
	adapter := New()
	adapter.SetCapabilityProvider(&staticCapabilityProvider{granted: map[string]bool{"notifications": true}})
	if err := adapter.Init(); err != nil {
		t.Fatalf("adapter.Init failed: %v", err)
	}
	defer adapter.Shutdown()

	if !adapter.CheckCapability("notifications") {
		t.Fatal("expected provider-granted notifications")
	}
	if adapter.CheckCapability("sensors") {
		t.Fatal("expected sensors to remain denied")
	}
	if err := adapter.SendNotification("Hello", "provider grant"); err != nil {
		t.Fatalf("SendNotification failed: %v", err)
	}
	_, err := adapter.ReadSensorData(int(nilhal.SensorAccelerometer))
	requirePermissionError(t, err, "sensors")
}

func TestProviderErrorFailsClosed(t *testing.T) {
	brokerErr := errors.New("permission broker offline")
	adapter := New()
	adapter.SetCapabilityProvider(&staticCapabilityProvider{err: brokerErr})
	if err := adapter.Init(); err != nil {
		t.Fatalf("adapter.Init failed: %v", err)
	}
	defer adapter.Shutdown()

	if adapter.CheckCapability("notifications") {
		t.Fatal("provider error must deny the capability")
	}

	permissionErr := requirePermissionError(t, adapter.SendNotification("no", "no"), "notifications")
	if !errors.Is(permissionErr, brokerErr) {
		t.Fatalf("expected wrapped broker error, got %v", permissionErr)
	}
	if !strings.Contains(permissionErr.Error(), "permission broker offline") {
		t.Fatalf("expected broker error text, got %q", permissionErr.Error())
	}
}

func TestNilProviderRestoresDeny(t *testing.T) {
	adapter := New()
	adapter.SetCapabilityProvider(&staticCapabilityProvider{granted: map[string]bool{"notifications": true}})
	if !adapter.CheckCapability("notifications") {
		t.Fatal("expected provider grant before reset")
	}

	adapter.SetCapabilityProvider(nil)
	if adapter.CheckCapability("notifications") {
		t.Fatal("nil provider must deny all capabilities")
	}
	if err := adapter.GrantCapabilities("notifications"); err != nil {
		t.Fatal(err)
	}
	if !adapter.CheckCapability("notifications") {
		t.Fatal("explicit local grant should still work with a nil provider")
	}
}

func TestRequestCapabilitiesThroughGranter(t *testing.T) {
	adapter := New()
	provider := &grantingCapabilityProvider{granted: make(map[string]bool)}
	adapter.SetCapabilityProvider(provider)

	if err := adapter.RequestCapabilities("notifications", "sensors", "notifications"); err != nil {
		t.Fatalf("RequestCapabilities failed: %v", err)
	}
	if got, want := adapter.Capabilities(), []string{"notifications", "sensors"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Capabilities() = %v, want %v", got, want)
	}
	if got, want := provider.grantCalls, []string{"notifications", "sensors"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("grant calls = %v, want %v", got, want)
	}
}

func TestRequestCapabilitiesGranterDenial(t *testing.T) {
	adapter := New()
	provider := &grantingCapabilityProvider{
		granted: make(map[string]bool),
		denied:  map[string]bool{"sensors": true},
	}
	adapter.SetCapabilityProvider(provider)

	err := adapter.RequestCapabilities("notifications", "sensors")
	requirePermissionError(t, err, "sensors")
	if !adapter.CheckCapability("notifications") {
		t.Fatal("expected earlier capability to be granted")
	}
	if adapter.CheckCapability("sensors") {
		t.Fatal("expected denied capability to remain denied")
	}
}

func TestRequestCapabilitiesGranterError(t *testing.T) {
	grantErr := errors.New("consent dialog dismissed")
	adapter := New()
	provider := &grantingCapabilityProvider{grantErr: grantErr}
	adapter.SetCapabilityProvider(provider)

	err := adapter.RequestCapabilities("notifications")
	permissionErr := requirePermissionError(t, err, "notifications")
	if !errors.Is(permissionErr, grantErr) {
		t.Fatalf("expected wrapped grant error, got %v", permissionErr)
	}
}

func TestRevokeCapabilityOverridesProvider(t *testing.T) {
	adapter := New()
	provider := &revokingCapabilityProvider{
		staticCapabilityProvider: staticCapabilityProvider{granted: map[string]bool{"notifications": true}},
	}
	adapter.SetCapabilityProvider(provider)

	if !adapter.CheckCapability("notifications") {
		t.Fatal("expected provider grant before revocation")
	}
	if err := adapter.RevokeCapability("notifications"); err != nil {
		t.Fatalf("RevokeCapability failed: %v", err)
	}
	if adapter.CheckCapability("notifications") {
		t.Fatal("local revocation must override a permissive provider")
	}
	if got, want := provider.revoked, []string{"notifications"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("provider revoke calls = %v, want %v", got, want)
	}
}

func TestApplyManifestPermissionsRequiresProvider(t *testing.T) {
	adapter := New()
	err := adapter.ApplyManifestPermissions([]byte("[NilAx]\nPermissions = notifications, sensors\n"))
	requirePermissionError(t, err, "notifications")
	if got := adapter.Capabilities(); len(got) != 0 {
		t.Fatalf("parsing a manifest must not grant capabilities, got %v", got)
	}
}

func TestApplyManifestPermissionsWithStaticProvider(t *testing.T) {
	adapter := New()
	adapter.SetCapabilityProvider(&staticCapabilityProvider{granted: map[string]bool{"notifications": true}})

	if err := adapter.ApplyManifestPermissions([]byte("[NilAx]\nPermissions = notifications\n")); err != nil {
		t.Fatalf("ApplyManifestPermissions failed: %v", err)
	}
	if got, want := adapter.Capabilities(), []string{"notifications"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Capabilities() = %v, want %v", got, want)
	}

	err := adapter.ApplyManifestPermissions([]byte("[NilAx]\nPermissions = sensors\n"))
	requirePermissionError(t, err, "sensors")
	if got, want := adapter.Capabilities(), []string{"notifications"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("denied manifest permission must not be granted, got %v", got)
	}
}

func TestApplyManifestPermissionsWithGranter(t *testing.T) {
	adapter := New()
	provider := &grantingCapabilityProvider{granted: make(map[string]bool)}
	adapter.SetCapabilityProvider(provider)
	if err := adapter.Init(); err != nil {
		t.Fatalf("adapter.Init failed: %v", err)
	}
	defer adapter.Shutdown()

	manifest := []byte(`[NilAx]
Name = Demo
Permissions = notifications, sensors
`)
	if err := adapter.ApplyManifestPermissions(manifest); err != nil {
		t.Fatalf("ApplyManifestPermissions failed: %v", err)
	}
	if got, want := adapter.Capabilities(), []string{"notifications", "sensors"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Capabilities() = %v, want %v", got, want)
	}
	if err := adapter.SendNotification("Hello", "manifest grant"); err != nil {
		t.Fatalf("SendNotification failed: %v", err)
	}
	if _, err := adapter.ReadSensorData(int(nilhal.SensorAccelerometer)); err != nil {
		t.Fatalf("ReadSensorData failed: %v", err)
	}
}

func TestApplyManifestPermissionsProviderError(t *testing.T) {
	brokerErr := errors.New("manifest broker unavailable")
	adapter := New()
	adapter.SetCapabilityProvider(&staticCapabilityProvider{err: brokerErr})

	err := adapter.ApplyManifestPermissions([]byte("[NilAx]\nPermissions = notifications\n"))
	permissionErr := requirePermissionError(t, err, "notifications")
	if !errors.Is(permissionErr, brokerErr) {
		t.Fatalf("expected wrapped broker error, got %v", permissionErr)
	}
}
