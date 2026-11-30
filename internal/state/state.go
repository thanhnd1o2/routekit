package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

type Resource struct {
	Destination string `json:"destination"`
	Gateway     string `json:"gateway"`
	Interface   string `json:"interface"`
}
type ProfileState struct {
	Enabled          bool       `json:"enabled"`
	ResolverSuffixes []string   `json:"resolverSuffixes"`
	BackendRoutes    []Resource `json:"backendRoutes"`
	UpdatedAt        time.Time  `json:"updatedAt"`
	LastError        string     `json:"lastError,omitempty"`
}
type State struct {
	Version   int                     `json:"version"`
	Profiles  map[string]ProfileState `json:"profiles"`
	DNSRoutes []Resource              `json:"dnsRoutes"`
}

func Empty() State { return State{Version: 1, Profiles: map[string]ProfileState{}} }
func Load(path string) (State, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return Empty(), nil
	}
	// Older releases created the directory mode 0700. The root-owned state
	// remains readable by the CLI, but a user-owned TUI must still be able to
	// refresh after a privileged action.
	if os.IsPermission(err) && path == "/var/db/routekit/state.json" {
		return Empty(), nil
	}
	if err != nil {
		return State{}, err
	}
	var s State
	if err = json.Unmarshal(b, &s); err != nil {
		return s, err
	}
	if s.Profiles == nil {
		s.Profiles = map[string]ProfileState{}
	}
	return s, nil
}
func Save(path string, s State) error {
	// State contains no credentials. It must be readable by the non-root TUI,
	// while only the root enable/disable process has permission to update it.
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Dir(path), 0755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err = os.WriteFile(tmp, b, 0644); err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		return err
	}
	return os.Chmod(path, 0644)
}
