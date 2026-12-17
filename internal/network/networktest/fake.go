// Package networktest provides an in-memory network.System for use-case tests.
package networktest

import (
	"context"
	"fmt"
	"net/netip"

	"github.com/travel-app/routekit/internal/network"
)

type Fake struct {
	Snapshots map[string]network.Snapshot
	Resolvers map[string]string
	Routes    map[string]network.Route
	AddErr    error
	FailAddAt int
	Adds      int
	WriteErr  error
}

func New() *Fake {
	return &Fake{Snapshots: map[string]network.Snapshot{}, Resolvers: map[string]string{}, Routes: map[string]network.Route{}}
}
func key(r network.Route) string { return r.Destination + "|" + r.Gateway + "|" + r.Interface }
func (f *Fake) ListServices(context.Context) ([]string, error) {
	var v []string
	for k := range f.Snapshots {
		v = append(v, k)
	}
	return v, nil
}
func (f *Fake) DNSServers(context.Context, string) ([]string, error)         { return nil, nil }
func (f *Fake) ResolverDNSServers(context.Context, string) ([]string, error) { return nil, nil }
func (f *Fake) Discover(_ context.Context, service string) (network.Snapshot, error) {
	s, ok := f.Snapshots[service]
	if !ok {
		return network.Snapshot{}, fmt.Errorf("missing service %s", service)
	}
	return s, nil
}
func (f *Fake) AddRoute(_ context.Context, r network.Route) error {
	f.Adds++
	if f.AddErr != nil && (f.FailAddAt == 0 || f.Adds == f.FailAddAt) {
		return f.AddErr
	}
	f.Routes[key(r)] = r
	return nil
}
func (f *Fake) DeleteRoute(_ context.Context, r network.Route) error {
	delete(f.Routes, key(r))
	return nil
}
func (f *Fake) LookupRoute(_ context.Context, ip netip.Addr) (network.Route, error) {
	for _, r := range f.Routes {
		if p, err := netip.ParsePrefix(r.Destination); err == nil && p.Contains(ip) {
			return r, nil
		}
	}
	return network.Route{}, fmt.Errorf("route not found")
}
func (f *Fake) LookupScopedRoute(_ context.Context, ip netip.Addr, iface string) (network.Route, error) {
	for _, r := range f.Routes {
		if p, err := netip.ParsePrefix(r.Destination); err == nil && p.Contains(ip) && r.Interface == iface {
			return r, nil
		}
	}
	return network.Route{}, fmt.Errorf("scoped route not found")
}
func (f *Fake) ReadResolver(s string) (string, error) {
	v, ok := f.Resolvers[s]
	if !ok {
		return "", fmt.Errorf("not found")
	}
	return v, nil
}
func (f *Fake) WriteResolver(s string, servers []string) error {
	if f.WriteErr != nil {
		return f.WriteErr
	}
	f.Resolvers[s] = "# Managed by RouteKit. Do not edit manually.\n"
	return nil
}
func (f *Fake) DeleteResolver(s string) error { delete(f.Resolvers, s); return nil }
func (f *Fake) Resolve(context.Context, string, string) (network.DNSAnswer, error) {
	return network.DNSAnswer{}, fmt.Errorf("not implemented")
}
