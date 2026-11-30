// Package profile contains profile-configuration use cases shared by the CLI
// and TUI. It deliberately has no dependency on the network or root access.
package profile

import (
	"fmt"
	"strings"

	"github.com/travel-app/routekit/internal/config"
)

type Store interface {
	Load() (config.Config, error)
	Save(config.Config) error
}

type Service struct{ Store Store }

func (s Service) Create(c config.Config, p config.Profile) (config.Config, error) {
	if _, exists := c.Profile(p.ID); exists {
		return c, fmt.Errorf("profile %q already exists", p.ID)
	}
	c.Profiles = append(c.Profiles, p)
	c.Normalize()
	if err := c.Validate(); err != nil {
		return c, err
	}
	if err := s.Store.Save(c); err != nil {
		return c, err
	}
	return s.Store.Load()
}

func (s Service) Rename(c config.Config, id, name string) (config.Config, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return c, fmt.Errorf("profile name cannot be empty")
	}
	for i := range c.Profiles {
		if c.Profiles[i].ID == id {
			c.Profiles[i].Name = name
			if err := s.Store.Save(c); err != nil {
				return c, err
			}
			return s.Store.Load()
		}
	}
	return c, fmt.Errorf("unknown profile %q", id)
}

func (s Service) Delete(c config.Config, id string) (config.Config, error) {
	kept := make([]config.Profile, 0, len(c.Profiles))
	found := false
	for _, p := range c.Profiles {
		if p.ID == id {
			found = true
			continue
		}
		kept = append(kept, p)
	}
	if !found {
		return c, fmt.Errorf("unknown profile %q", id)
	}
	c.Profiles = kept
	if err := s.Store.Save(c); err != nil {
		return c, err
	}
	return s.Store.Load()
}
