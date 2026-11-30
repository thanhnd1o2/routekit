package service

import (
	"context"
	"fmt"
	"github.com/travel-app/routekit/internal/config"
	"github.com/travel-app/routekit/internal/network"
	"net/netip"
	"strings"
	"time"
)

type AddPreview struct {
	Profile   config.Profile    `json:"profile"`
	Snapshot  network.Snapshot  `json:"snapshot"`
	DNSAnswer network.DNSAnswer `json:"dnsAnswer"`
}

// DiscoverDomain finds every configured network service that can resolve a
// hostname through its own gateway. It is deliberately domain-first: callers
// only need ask users to choose when more than one verified path exists.
func (m Manager) DiscoverDomain(ctx context.Context, hostname string) ([]AddPreview, error) {
	services, err := m.System.ListServices(ctx)
	if err != nil {
		return nil, err
	}
	previews := []AddPreview{}
	for _, service := range services {
		if !m.hasTrustedDNS(service) {
			continue
		}
		preview, err := m.PreviewDomain(ctx, hostname, service)
		if err == nil {
			previews = append(previews, preview)
		}
	}
	if len(previews) == 0 {
		return nil, fmt.Errorf("no active network service could resolve %s through its configured trusted DNS", hostname)
	}
	return previews, nil
}

func (m Manager) hasTrustedDNS(service string) bool {
	// Service/DHCP DNS is discovered while probing; do not require an existing
	// profile for an interface to be considered in auto-detect mode.
	return true
}

func (m Manager) PreviewDomain(ctx context.Context, hostname, serviceName string) (AddPreview, error) {
	return m.previewDomain(ctx, hostname, serviceName, nil)
}

// PreviewDomainWithDNS uses explicitly supplied resolver addresses for a
// one-time wizard lookup. Callers persist them in the resulting profile only
// after the user confirms the preview.
func (m Manager) PreviewDomainWithDNS(ctx context.Context, hostname, serviceName string, dnsServers []string) (AddPreview, error) {
	return m.previewDomain(ctx, hostname, serviceName, dnsServers)
}

func (m Manager) previewDomain(ctx context.Context, hostname, serviceName string, suppliedDNS []string) (AddPreview, error) {
	hostname = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(hostname)), ".")
	if !strings.Contains(hostname, ".") {
		return AddPreview{}, fmt.Errorf("enter a fully-qualified hostname")
	}
	service := serviceName
	if service == "" {
		return AddPreview{}, fmt.Errorf("a network service is required")
	}
	snap, err := m.System.Discover(ctx, service)
	if err != nil {
		return AddPreview{}, err
	}
	dns := append([]string(nil), suppliedDNS...)
	if len(dns) == 0 {
		var err error
		dns, err = m.System.DNSServers(ctx, service)
		if err != nil {
			return AddPreview{}, fmt.Errorf("discover DNS servers for %q: %w", service, err)
		}
		// Some DHCP services expose a gateway/IP but omit per-service DNS from
		// networksetup. Use macOS's dynamic resolver list as candidates, never
		// as an unverified fallback: every candidate is still probed through the
		// selected service's temporary host route below.
		if len(dns) == 0 {
			if resolverDNS, e := m.System.ResolverDNSServers(ctx, snap.Interface); e == nil {
				dns = append(dns, resolverDNS...)
			}
		}
	}
	seen := map[string]bool{}
	for _, server := range dns {
		seen[server] = true
	}
	for _, p := range m.Config.Profiles {
		if m.Config.ServiceFor(p) == service {
			for _, server := range p.DNSServers {
				if !seen[server] {
					dns = append(dns, server)
					seen[server] = true
				}
			}
		}
	}
	for _, server := range m.Config.TrustedDNS {
		if !seen[server] {
			dns = append(dns, server)
			seen[server] = true
		}
	}
	if len(dns) == 0 {
		return AddPreview{}, fmt.Errorf("service %q has no DNS servers; set DNS on the service or configure trustedDns", service)
	}
	// Ensure the DNS request itself takes the selected interface instead of a
	// higher-priority default route such as Wi-Fi. These routes are temporary:
	// the profile is not persisted or applied until the user confirms preview.
	added := []network.Route{}
	defer func() {
		for i := len(added) - 1; i >= 0; i-- {
			_ = m.System.DeleteRoute(ctx, added[i])
		}
	}()
	for _, server := range dns {
		route := network.Route{Destination: server + "/32", Gateway: snap.Gateway, Interface: snap.Interface}
		if err := m.System.AddRoute(ctx, route); err != nil {
			return AddPreview{}, fmt.Errorf("route DNS %s through %s: %w", server, service, err)
		}
		added = append(added, route)
	}
	var answer network.DNSAnswer
	var lastErr error
	for _, server := range dns {
		// Bound each candidate individually so one unreachable resolver cannot
		// consume the whole discovery budget and mask a working server.
		queryCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		a, e := m.System.Resolve(queryCtx, server, hostname)
		cancel()
		if e == nil {
			answer = a
			break
		}
		lastErr = e
	}
	if len(answer.IPs) == 0 {
		return AddPreview{}, fmt.Errorf("could not resolve %s through trusted DNS: %w", hostname, lastErr)
	}
	labels := strings.Split(hostname, ".")
	suffix := strings.Join(labels[len(labels)-2:], ".")
	routes := []string{}
	for _, ip := range answer.IPs {
		parsed, _ := netip.ParseAddr(ip)
		routes = append(routes, parsed.String()+"/32")
	}
	p := config.Profile{ID: strings.ReplaceAll(hostname, ".", "-"), Name: hostname, NetworkService: service, Domains: []string{suffix}, DNSServers: dns, Routes: routes, Probes: []string{hostname}}
	if err := p.Validate(); err != nil {
		return AddPreview{}, err
	}
	return AddPreview{Profile: p, Snapshot: snap, DNSAnswer: answer}, nil
}
