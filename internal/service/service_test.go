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
