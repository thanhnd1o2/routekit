package config

import (
	"fmt"
	"net/netip"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

type Config struct {
	TrustedDNS []string  `yaml:"trustedDns,omitempty"`
	Profiles   []Profile `yaml:"profiles"`
}
type Profile struct {
	ID             string   `yaml:"id"`
	Name           string   `yaml:"name"`
	NetworkService string   `yaml:"networkService,omitempty"`
	Domains        []string `yaml:"domains"`
	DNSServers     []string `yaml:"dnsServers"`
	Routes         []string `yaml:"routes"`
	Probes         []string `yaml:"probes"`
}

var dnsName = regexp.MustCompile(`(?i)^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)
var profileID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

func DefaultPath() string {
	home, _ := os.UserHomeDir()
	// Root reads the invoking user's profile config, not /var/root. This keeps
	// "sudo routekit enable" on the same file the TUI and "add" use.
	if os.Geteuid() == 0 {
		if name := os.Getenv("SUDO_USER"); name != "" {
			if u, err := user.Lookup(name); err == nil && u.HomeDir != "" {
				home = u.HomeDir
			}
		}
	}
	return filepath.Join(home, ".config", "routekit", "profiles.yaml")
}
func Load(path string) (Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			// Profile configuration belongs to the invoking user. Creating it
			// while running under sudo would leave a root-owned file that the
			// TUI and "add" can no longer write.
			if os.Geteuid() == 0 {
				return Config{}, fmt.Errorf("%s does not exist; create it as your own user, not with sudo", path)
			}
			c := Config{}
			if err := Save(path, c); err != nil {
				return c, fmt.Errorf("create profiles: %w", err)
			}
			return c, nil
		}
		if os.IsPermission(err) {
			return Config{}, fmt.Errorf("cannot read %s: %w; fix ownership with: sudo chown -R \"$USER\":staff %q", path, err, filepath.Dir(path))
		}
		return Config{}, err
	}
	var c Config
	if err := yaml.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("parse profiles: %w", err)
	}
	c.Normalize()
	return c, c.Validate()
}

// Save writes a validated configuration atomically. Profile configuration is
// user-owned, so this deliberately never requires root permissions.
func Save(path string, c Config) error {
	c.Normalize()
	if err := c.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	b, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Normalize converts a wildcard split-DNS suffix such as "*.example.com"
// into macOS's resolver suffix form, "example.com". Wildcards are accepted
// only as a domains input convenience; probes always remain concrete hosts.
func (c *Config) Normalize() {
	for i := range c.Profiles {
		for j, domain := range c.Profiles[i].Domains {
			c.Profiles[i].Domains[j] = strings.TrimPrefix(strings.TrimSpace(domain), "*.")
		}
	}
}
func (c Config) Profile(id string) (Profile, bool) {
	for _, p := range c.Profiles {
		if p.ID == id {
			return p, true
		}
	}
	return Profile{}, false
}

// ServiceFor returns the macOS network service explicitly assigned to a profile.
func (c Config) ServiceFor(p Profile) string {
	return p.NetworkService
}
func (c Config) Validate() error {
	c.Normalize()
	for _, raw := range c.TrustedDNS {
		if _, err := netip.ParseAddr(raw); err != nil {
			return fmt.Errorf("invalid trusted DNS server %q", raw)
		}
	}
	seen := map[string]bool{}
	domains := map[string]string{}
	for _, p := range c.Profiles {
		if err := p.Validate(); err != nil {
			return fmt.Errorf("profile %q: %w", p.ID, err)
		}
		if strings.TrimSpace(p.NetworkService) == "" {
			return fmt.Errorf("profile %q requires networkService", p.ID)
		}
		if seen[p.ID] {
			return fmt.Errorf("duplicate profile id %q", p.ID)
		}
		seen[p.ID] = true
		for _, d := range p.Domains {
			if prev, ok := domains[d]; ok && prev != p.ID {
				return fmt.Errorf("domain %q is used by both %s and %s", d, prev, p.ID)
			}
			domains[d] = p.ID
		}
	}
	return nil
}
func (p Profile) Validate() error {
	if !profileID.MatchString(p.ID) {
		return fmt.Errorf("id must contain lowercase letters, digits, and hyphens")
	}
	if strings.TrimSpace(p.Name) == "" {
		return fmt.Errorf("name is required")
	}
	if len(p.Domains) == 0 || len(p.DNSServers) == 0 || len(p.Routes) == 0 || len(p.Probes) == 0 {
		return fmt.Errorf("domains, dnsServers, routes, and probes are required")
	}
	for _, d := range p.Domains {
		d = strings.TrimPrefix(d, "*.")
		if !dnsName.MatchString(d) {
			return fmt.Errorf("invalid DNS name %q", d)
		}
	}
	for _, d := range p.Probes {
		if !dnsName.MatchString(d) {
			return fmt.Errorf("invalid DNS name %q", d)
		}
	}
	for _, raw := range p.DNSServers {
		ip, err := netip.ParseAddr(raw)
		if err != nil || !ip.IsValid() {
			return fmt.Errorf("invalid DNS server %q", raw)
		}
	}
	for _, raw := range p.Routes {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil {
			return fmt.Errorf("invalid route %q", raw)
		}
		if prefix.Bits() == 0 || prefix.Addr().IsLoopback() || prefix.Addr().IsLinkLocalUnicast() || prefix.Addr().IsMulticast() {
			return fmt.Errorf("unsafe route %q", raw)
		}
	}
	return nil
}
