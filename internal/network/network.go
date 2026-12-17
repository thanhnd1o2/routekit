package network

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const managedHeader = "# Managed by RouteKit. Do not edit manually."

type Snapshot struct {
	Service   string `json:"service"`
	Interface string `json:"interface"`
	IPv4      string `json:"ipv4"`
	Gateway   string `json:"gateway"`
	Active    bool   `json:"active"`
}
type Route struct {
	Destination string `json:"destination"`
	Gateway     string `json:"gateway"`
	Interface   string `json:"interface"`
}
type DNSAnswer struct {
	Server        string   `json:"server"`
	CanonicalName string   `json:"canonicalName"`
	IPs           []string `json:"ips"`
}
type System interface {
	ListServices(context.Context) ([]string, error)
	DNSServers(context.Context, string) ([]string, error)
	ResolverDNSServers(context.Context, string) ([]string, error)
	Discover(context.Context, string) (Snapshot, error)
	AddRoute(context.Context, Route) error
	DeleteRoute(context.Context, Route) error
	LookupRoute(context.Context, netip.Addr) (Route, error)
	LookupScopedRoute(context.Context, netip.Addr, string) (Route, error)
	ReadResolver(string) (string, error)
	WriteResolver(string, []string) error
	DeleteResolver(string) error
	Resolve(context.Context, string, string) (DNSAnswer, error)
}
type Darwin struct {
	// Elevate routes privileged commands through "sudo -n". Callers must
	// validate credentials first (for example with "sudo -v") so that the
	// cached timestamp lets the command run without an interactive prompt.
	Elevate bool
}

// HasCachedSudo reports whether sudo can run a privileged command without
// prompting. It never opens a password prompt of its own.
func HasCachedSudo(ctx context.Context) bool {
	return exec.CommandContext(ctx, "sudo", "-n", "/usr/bin/true").Run() == nil
}

func (Darwin) DNSServers(ctx context.Context, service string) ([]string, error) {
	out, err := run(ctx, "/usr/sbin/networksetup", "-getdnsservers", service)
	if err != nil {
		return nil, err
	}
	servers := parseDNSAddresses(out)
	return servers, nil
}

// ResolverDNSServers returns the DNS servers macOS associates with a specific
// interface. Filtering by interface matters: routing every system resolver
// through the selected service would send Wi-Fi's DNS through the target
// gateway and break both paths.
func (Darwin) ResolverDNSServers(ctx context.Context, iface string) ([]string, error) {
	out, err := run(ctx, "/usr/sbin/scutil", "--dns")
	if err != nil {
		return nil, err
	}
	return parseDNSServersFor(out, iface), nil
}

// parseDNSServersFor walks scutil --dns blocks, keeping nameserver entries
// whose block declares the requested interface via "if_index : N (iface)".
func parseDNSServersFor(out, iface string) []string {
	servers := []string{}
	seen := map[string]bool{}
	var block []string
	blockIface := ""
	flush := func() {
		if blockIface != iface {
			block = nil
			blockIface = ""
			return
		}
		for _, raw := range block {
			parsed, err := netip.ParseAddr(raw)
			if err != nil || !parsed.IsValid() || !parsed.Is4() || seen[parsed.String()] {
				continue
			}
			servers = append(servers, parsed.String())
			seen[parsed.String()] = true
		}
		block = nil
		blockIface = ""
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "resolver #"):
			flush()
		case strings.HasPrefix(line, "nameserver["):
			if _, after, ok := strings.Cut(line, ":"); ok {
				block = append(block, strings.TrimSpace(after))
			}
		case strings.HasPrefix(line, "if_index"):
			if start := strings.Index(line, "("); start >= 0 {
				if end := strings.Index(line[start:], ")"); end >= 0 {
					blockIface = line[start+1 : start+end]
				}
			}
		}
	}
	flush()
	return servers
}

func parseDNSAddresses(out string) []string {
	servers := []string{}
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "nameserver[") {
			_, after, ok := strings.Cut(line, ":")
			if ok {
				line = strings.TrimSpace(after)
			}
		}
		// RouteKit's current discovery path verifies DNS through the selected
		// service's IPv4 gateway and a /32 host route. Skip IPv6 (especially
		// link-local addresses with a zone) until there is verified IPv6 gateway
		// support; never attempt to force it through an IPv4 route.
		if parsed, e := netip.ParseAddr(line); e == nil && parsed.IsValid() && parsed.Is4() && !seen[parsed.String()] {
			servers = append(servers, parsed.String())
			seen[parsed.String()] = true
		}
	}
	return servers
}

func (Darwin) ListServices(ctx context.Context) ([]string, error) {
	out, err := run(ctx, "/usr/sbin/networksetup", "-listallnetworkservices")
	if err != nil {
		return nil, err
	}
	services := []string{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "An asterisk") || strings.HasPrefix(line, "*") {
			continue
		}
		services = append(services, line)
	}
	return services, nil
}

func run(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}
func (Darwin) Discover(ctx context.Context, service string) (Snapshot, error) {
	out, err := run(ctx, "/usr/sbin/networksetup", "-getinfo", service)
	if err != nil {
		return Snapshot{}, err
	}
	s := Snapshot{Service: service}
	for _, line := range strings.Split(out, "\n") {
		kv := strings.SplitN(line, ": ", 2)
		if len(kv) != 2 {
			continue
		}
		switch kv[0] {
		case "Device":
			s.Interface = kv[1]
		case "IP address":
			s.IPv4 = kv[1]
		case "Router":
			s.Gateway = kv[1]
		}
	}
	// -getinfo does not include Device on all supported macOS versions. Obtain
	// the current BSD interface from the service-order listing instead.
	if s.Interface == "" {
		order, orderErr := run(ctx, "/usr/sbin/networksetup", "-listnetworkserviceorder")
		if orderErr != nil {
			return s, orderErr
		}
		lines := strings.Split(order, "\n")
		for i, line := range lines {
			if !strings.Contains(line, ") "+service) || i+1 >= len(lines) {
				continue
			}
			const marker = "Device: "
			if start := strings.Index(lines[i+1], marker); start >= 0 {
				value := lines[i+1][start+len(marker):]
				s.Interface = strings.TrimSuffix(strings.TrimSpace(value), ")")
				break
			}
		}
	}
	// networksetup -getinfo may return a stale static IP and no Router when
	// the interface is in "Manually Using DHCP Router" mode and has been
	// reassigned a new DHCP lease (e.g. after USB suspend/reconnect). Fall
	// back to ipconfig for the live values.
	if s.Interface != "" {
		if liveIP, err := run(ctx, "/usr/sbin/ipconfig", "getifaddr", s.Interface); err == nil {
			if ip := strings.TrimSpace(liveIP); ip != "" {
				s.IPv4 = ip
			}
		}
		if s.Gateway == "" {
			if gw, err := run(ctx, "/usr/sbin/ipconfig", "getoption", s.Interface, "router"); err == nil {
				if gw = strings.TrimSpace(gw); gw != "" {
					s.Gateway = gw
				}
			}
		}
	}
	s.Active = s.Interface != "" && s.IPv4 != "" && s.Gateway != ""
	if !s.Active {
		return s, fmt.Errorf("service %q has no active IPv4 gateway", service)
	}
	return s, nil
}
func (d Darwin) AddRoute(ctx context.Context, r Route) error {
	args := []string{"-n", "add", "-net", r.Destination, r.Gateway}
	if r.Interface != "" {
		args = append(args, "-ifscope", r.Interface)
	}
	_, err := d.privileged(ctx, "/sbin/route", args...)
	if err == nil {
		return nil
	}
	// A stale host route from an interrupted run must not block discovery.
	// Point the existing entry at the service we just verified instead.
	if strings.Contains(err.Error(), "File exists") {
		changeArgs := []string{"-n", "change", "-net", r.Destination, r.Gateway}
		if r.Interface != "" {
			changeArgs = append(changeArgs, "-ifscope", r.Interface)
		}
		_, changeErr := d.privileged(ctx, "/sbin/route", changeArgs...)
		return changeErr
	}
	return err
}
func (d Darwin) DeleteRoute(ctx context.Context, r Route) error {
	args := []string{"-n", "delete", "-net", r.Destination, r.Gateway}
	if r.Interface != "" {
		args = append(args, "-ifscope", r.Interface)
	}
	_, err := d.privileged(ctx, "/sbin/route", args...)
	if err == nil {
		return nil
	}
	// Cleanup is best-effort; a route already gone is not an error.
	if strings.Contains(err.Error(), "not in table") || strings.Contains(err.Error(), "No such process") || strings.Contains(err.Error(), "not found") {
		return nil
	}
	return err
}

// privileged runs a command directly when the process already has root, and
// through cached sudo credentials otherwise.
func (d Darwin) privileged(ctx context.Context, name string, args ...string) (string, error) {
	if !d.Elevate {
		return run(ctx, name, args...)
	}
	elevated := append([]string{"-n", name}, args...)
	return run(ctx, "sudo", elevated...)
}
func (Darwin) LookupRoute(ctx context.Context, ip netip.Addr) (Route, error) {
	out, err := run(ctx, "/sbin/route", "-n", "get", ip.String())
	if err != nil {
		return Route{}, err
	}
	r := Route{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 {
			switch strings.TrimSuffix(f[0], ":") {
			case "gateway":
				r.Gateway = f[1]
			case "interface":
				r.Interface = f[1]
			}
		}
	}
	return r, nil
}

// LookupScopedRoute looks up a route scoped to a specific interface.
// Routes added with -ifscope are not returned by plain "route get".
func (Darwin) LookupScopedRoute(ctx context.Context, ip netip.Addr, iface string) (Route, error) {
	out, err := run(ctx, "/sbin/route", "-n", "get", "-ifscope", iface, ip.String())
	if err != nil {
		return Route{}, err
	}
	r := Route{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 {
			switch strings.TrimSuffix(f[0], ":") {
			case "gateway":
				r.Gateway = f[1]
			case "interface":
				r.Interface = f[1]
			}
		}
	}
	return r, nil
}
func resolverPath(suffix string) string { return filepath.Join("/etc/resolver", suffix) }
func (Darwin) ReadResolver(suffix string) (string, error) {
	b, err := os.ReadFile(resolverPath(suffix))
	return string(b), err
}
func (Darwin) WriteResolver(suffix string, servers []string) error {
	if err := os.MkdirAll("/etc/resolver", 0755); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString(managedHeader + "\n")
	b.WriteString("# RouteKit resolver suffix: " + suffix + "\n")
	for _, server := range servers {
		b.WriteString("nameserver " + server + "\n")
	}
	b.WriteString("timeout 2\n")
	return os.WriteFile(resolverPath(suffix), []byte(b.String()), 0644)
}
func (Darwin) DeleteResolver(suffix string) error { return os.Remove(resolverPath(suffix)) }
func IsManagedResolver(contents string) bool      { return strings.HasPrefix(contents, managedHeader+"\n") }
func (Darwin) Resolve(ctx context.Context, server, hostname string) (DNSAnswer, error) {
	r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, networkName, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, networkName, net.JoinHostPort(server, "53"))
	}}
	ips, err := r.LookupHost(ctx, hostname)
	if err != nil {
		return DNSAnswer{}, err
	}
	a := DNSAnswer{Server: server, CanonicalName: hostname}
	for _, ip := range ips {
		if parsed, e := netip.ParseAddr(ip); e == nil && parsed.Is4() {
			a.IPs = append(a.IPs, ip)
		}
	}
	if len(a.IPs) == 0 {
		return DNSAnswer{}, fmt.Errorf("DNS server %s returned no IPv4 records for %s", server, hostname)
	}
	return a, nil
}
