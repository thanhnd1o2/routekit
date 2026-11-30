package profile

import (
	"testing"

	"github.com/travel-app/routekit/internal/config"
)

type memoryStore struct{ value config.Config }

func (s *memoryStore) Load() (config.Config, error) { return s.value, nil }
func (s *memoryStore) Save(c config.Config) error   { s.value = c; return nil }

func testConfig() config.Config {
	return config.Config{Profiles: []config.Profile{{ID: "one", Name: "One", NetworkService: "VPN", Domains: []string{"one.example"}, DNSServers: []string{"10.0.0.1"}, Routes: []string{"10.0.0.1/32"}, Probes: []string{"one.example"}}}}
}

func TestCreateRenameDelete(t *testing.T) {
	store := &memoryStore{value: testConfig()}
	s := Service{Store: store}
	c, err := s.Create(store.value, config.Profile{ID: "two", Name: "Two", NetworkService: "VPN", Domains: []string{"two.example"}, DNSServers: []string{"10.0.0.2"}, Routes: []string{"10.0.0.2/32"}, Probes: []string{"two.example"}})
	if err != nil || len(c.Profiles) != 2 {
		t.Fatalf("Create() = %#v, %v", c, err)
	}
	c, err = s.Rename(c, "two", "Renamed")
	if err != nil || c.Profiles[1].Name != "Renamed" {
		t.Fatalf("Rename() = %#v, %v", c, err)
	}
	c, err = s.Delete(c, "two")
	if err != nil || len(c.Profiles) != 1 {
		t.Fatalf("Delete() = %#v, %v", c, err)
	}
}
