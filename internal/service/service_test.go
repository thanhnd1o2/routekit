package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/travel-app/routekit/internal/config"
	"github.com/travel-app/routekit/internal/network"
	"github.com/travel-app/routekit/internal/network/networktest"
)

func testManager(sys network.System) Manager {
	return Manager{Config: config.Config{Profiles: []config.Profile{{ID: "one", Name: "One", NetworkService: "VPN", Domains: []string{"one.example"}, DNSServers: []string{"10.0.0.53"}, Routes: []string{"10.1.0.0/16"}, Probes: []string{"one.example"}}}}, System: sys}
}

func TestEnableRequiresRoot(t *testing.T) {
	if err := testManager(networktest.New()).Enable(context.Background(), "one", true); err == nil {
		t.Fatal("Enable() without root should fail")
	}
}

func TestRouteMatches(t *testing.T) {
	fake := networktest.New()
	fake.Routes["10.0.0.53/32|10.0.0.1|en7"] = network.Route{Destination: "10.0.0.53/32", Gateway: "10.0.0.1", Interface: "en7"}
	if !RouteMatches(context.Background(), fake, "10.0.0.53/32", "10.0.0.1", "en7") {
		t.Fatal("expected route to match")
	}
}

func TestEnableRollbackOnResolverFailure(t *testing.T) {
	// The mutation path needs root; this test is skipped outside a controlled
	// root test runner, while still documenting the required fake behavior.
	if testing.Short() || os.Geteuid() != 0 {
		t.Skip("requires root test runner")
	}
	fake := networktest.New()
	fake.Snapshots["VPN"] = network.Snapshot{Service: "VPN", Gateway: "10.0.0.1", Interface: "en7", Active: true}
	fake.WriteErr = errors.New("disk full")
	m := testManager(fake)
	m.StatePath = filepath.Join(t.TempDir(), "state.json")
	if err := m.Enable(context.Background(), "one", false); err == nil {
		t.Fatal("expected resolver failure")
	}
	if len(fake.Routes) != 0 {
		t.Fatalf("routes left after rollback: %#v", fake.Routes)
	}
}

func TestEnableRollbackOnRouteFailure(t *testing.T) {
	if testing.Short() || os.Geteuid() != 0 {
		t.Skip("requires root test runner")
	}
	fake := networktest.New()
	fake.Snapshots["VPN"] = network.Snapshot{Service: "VPN", Gateway: "10.0.0.1", Interface: "en7", Active: true}
	fake.FailAddAt = 2 // DNS host route succeeds; backend route fails.
	fake.AddErr = errors.New("route failed")
	m := testManager(fake)
	m.StatePath = filepath.Join(t.TempDir(), "state.json")
	if err := m.Enable(context.Background(), "one", false); err == nil {
		t.Fatal("expected route failure")
	}
	if len(fake.Routes) != 0 {
		t.Fatalf("routes left after rollback: %#v", fake.Routes)
	}
}

func TestDriftedProfiles_NoDrift(t *testing.T) {
	fake := networktest.New()
	// Live snapshot reports the current interface as en7.
	fake.Snapshots["VPN"] = network.Snapshot{Service: "VPN", Gateway: "10.0.0.1", Interface: "en7", Active: true}
	fake.Routes["10.1.0.0/16|10.0.0.1|en7"] = network.Route{Destination: "10.1.0.0/16", Gateway: "10.0.0.1", Interface: "en7"}
	m := testManager(fake)
	m.StatePath = filepath.Join(t.TempDir(), "state.json")
	// State records the same route — no drift expected even if the stored
	// interface name were stale, because DriftedProfiles now uses the live
	// snapshot interface rather than the value saved in state.
	writeState(t, m.StatePath, `{"version":1,"profiles":{"one":{"enabled":true,"resolverSuffixes":["one.example"],"backendRoutes":[{"destination":"10.1.0.0/16","gateway":"10.0.0.1","interface":"en7"}],"updatedAt":"2026-01-01T00:00:00Z"}},"dnsRoutes":[]}`)
	drifted, err := m.DriftedProfiles(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(drifted) != 0 {
		t.Fatalf("expected no drift, got %v", drifted)
	}
}

func TestDriftedProfiles_NoDrift_StaleInterface(t *testing.T) {
	// Simulate the AX88179B scenario: state was saved with en14 but the
	// adapter reconnected as en12. Routes are present on the live interface
	// (en12); drift detection must use the live snapshot, not the stale name.
	fake := networktest.New()
	fake.Snapshots["VPN"] = network.Snapshot{Service: "VPN", Gateway: "10.0.0.1", Interface: "en12", Active: true}
	fake.Routes["10.1.0.0/16|10.0.0.1|en12"] = network.Route{Destination: "10.1.0.0/16", Gateway: "10.0.0.1", Interface: "en12"}
	m := testManager(fake)
	m.StatePath = filepath.Join(t.TempDir(), "state.json")
	// State records the old interface name en14.
	writeState(t, m.StatePath, `{"version":1,"profiles":{"one":{"enabled":true,"resolverSuffixes":["one.example"],"backendRoutes":[{"destination":"10.1.0.0/16","gateway":"10.0.0.1","interface":"en14"}],"updatedAt":"2026-01-01T00:00:00Z"}},"dnsRoutes":[]}`)
	drifted, err := m.DriftedProfiles(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(drifted) != 0 {
		t.Fatalf("expected no drift with stale interface name, got %v", drifted)
	}
}

func TestDriftedProfiles_WithDrift(t *testing.T) {
	fake := networktest.New() // no routes in table
	fake.Snapshots["VPN"] = network.Snapshot{Service: "VPN", Gateway: "10.0.0.1", Interface: "en7", Active: true}
	m := testManager(fake)
	m.StatePath = filepath.Join(t.TempDir(), "state.json")
	writeState(t, m.StatePath, `{"version":1,"profiles":{"one":{"enabled":true,"resolverSuffixes":["one.example"],"backendRoutes":[{"destination":"10.1.0.0/16","gateway":"10.0.0.1","interface":"en7"}],"updatedAt":"2026-01-01T00:00:00Z"}},"dnsRoutes":[]}`)
	drifted, err := m.DriftedProfiles(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(drifted) != 1 || drifted[0] != "one" {
		t.Fatalf("expected [one] drifted, got %v", drifted)
	}
}

func TestSyncRequiresRoot(t *testing.T) {
	synced, errs := testManager(networktest.New()).Sync(context.Background(), true)
	if len(synced) != 0 || len(errs) == 0 {
		t.Fatal("Sync() without root should fail")
	}
}

func writeState(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}
