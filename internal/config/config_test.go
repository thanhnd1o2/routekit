package config

import (
	"os"
	"path/filepath"
	"testing"
)

func valid() Config {
	return Config{Profiles: []Profile{{ID: "onepv", Name: "OnePV", NetworkService: "AX88179B 2", Domains: []string{"pvcb.vn"}, DNSServers: []string{"10.0.25.28"}, Routes: []string{"10.222.0.0/16"}, Probes: []string{"onepv.pvcb.vn"}}}}
}
func TestValidateAcceptsVerifiedProfile(t *testing.T) {
	if err := valid().Validate(); err != nil {
		t.Fatal(err)
	}
}
func TestValidateRejectsUnsafeRoute(t *testing.T) {
	c := valid()
	c.Profiles[0].Routes = []string{"0.0.0.0/0"}
	if err := c.Validate(); err == nil {
		t.Fatal("expected unsafe route error")
	}
}
func TestValidateRejectsURLProbe(t *testing.T) {
	c := valid()
	c.Profiles[0].Probes = []string{"https://onepv.pvcb.vn/"}
	if err := c.Validate(); err == nil {
		t.Fatal("expected invalid hostname error")
	}
}

func TestProfileRequiresNetworkService(t *testing.T) {
	c := valid()
	c.Profiles[0].NetworkService = ""
	if err := c.Validate(); err == nil {
		t.Fatal("expected missing network service error")
	}
}

func TestWildcardDomainIsNormalizedToResolverSuffix(t *testing.T) {
	c := valid()
	c.Profiles[0].Domains = []string{"*.pvcb.vn"}
	path := filepath.Join(t.TempDir(), "profiles.yaml")
	if err := Save(path, c); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Profiles[0].Domains[0] != "pvcb.vn" {
		t.Fatalf("domain = %q, want pvcb.vn", got.Profiles[0].Domains[0])
	}
}

func TestWildcardProbeIsRejected(t *testing.T) {
	c := valid()
	c.Profiles[0].Probes = []string{"*.pvcb.vn"}
	if err := c.Validate(); err == nil {
		t.Fatal("expected wildcard probe to be rejected")
	}
}

func TestSaveAndLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profiles.yaml")
	if err := Save(path, valid()); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Profiles[0].ID != "onepv" {
		t.Fatalf("unexpected saved profile: %#v", got.Profiles)
	}
}

func TestLoadCreatesMissingConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "routekit", "profiles.yaml")
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Profiles) != 0 {
		t.Fatalf("unexpected profiles: %#v", got.Profiles)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected config file to be created: %v", err)
	}
}
