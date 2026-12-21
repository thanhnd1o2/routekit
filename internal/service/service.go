package service

import (
	"context"
	"fmt"
	"github.com/travel-app/routekit/internal/config"
	"github.com/travel-app/routekit/internal/network"
	"github.com/travel-app/routekit/internal/state"
	"net/netip"
	"os"
	"time"
)

type Manager struct {
	Config     config.Config
	ConfigPath string
	StatePath  string
	System     network.System
}

func (m Manager) Status(ctx context.Context) (network.Snapshot, state.State, error) {
	s, e := state.Load(m.StatePath)
	if e != nil {
		return network.Snapshot{}, s, e
	}
	serviceName := ""
	// Use the first profile's service for the dashboard snapshot. Individual
	// profiles always own their network-service selection.
	if len(m.Config.Profiles) > 0 {
		serviceName = m.Config.ServiceFor(m.Config.Profiles[0])
	}
	if serviceName == "" {
		return network.Snapshot{}, s, nil
	}
	snap, e := m.System.Discover(ctx, serviceName)
	return snap, s, e
}
func requireRoot() error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("this operation requires root; rerun with sudo")
	}
	return nil
}
func (m Manager) Enable(ctx context.Context, id string, dry bool) error {
	if err := requireRoot(); err != nil {
		return err
	}
	p, ok := m.Config.Profile(id)
	if !ok {
		return fmt.Errorf("unknown profile %q", id)
	}
	snap, err := m.System.Discover(ctx, m.Config.ServiceFor(p))
	if err != nil {
		return err
	}
	if dry {
		return nil
	}
	s, err := state.Load(m.StatePath)
	if err != nil {
		return err
	}
	created := []network.Route{}
	rollback := func() {
		for i := len(created) - 1; i >= 0; i-- {
			_ = m.System.DeleteRoute(ctx, created[i])
		}
	}
	for _, dns := range p.DNSServers {
		destination := dns + "/32"
		found := false
		for _, existing := range s.DNSRoutes {
			if existing.Destination == destination && existing.Gateway == snap.Gateway && existing.Interface == snap.Interface {
				// The state file records what RouteKit previously installed, but
				// routes can disappear after DHCP changes, reboot, or manual
				// cleanup. Trust the routing table, not stale state.
				found = RouteMatches(ctx, m.System, destination, snap.Gateway, snap.Interface)
			}
		}
		if !found {
			r := network.Route{Destination: destination, Gateway: snap.Gateway, Interface: snap.Interface}
			if err = m.System.AddRoute(ctx, r); err != nil {
				rollback()
				return fmt.Errorf("add DNS route %s: %w", dns, err)
			}
			created = append(created, r)
			s.DNSRoutes = append(s.DNSRoutes, state.Resource{Destination: destination, Gateway: snap.Gateway, Interface: snap.Interface})
		}
	}
	for _, d := range p.Domains {
		old, e := m.System.ReadResolver(d)
		if e == nil && !network.IsManagedResolver(old) {
			rollback()
			return fmt.Errorf("resolver %s exists but is not managed by RouteKit", d)
		}
		if err = m.System.WriteResolver(d, p.DNSServers); err != nil {
			rollback()
			return err
		}
	}
	routes := []state.Resource{}
	for _, cidr := range p.Routes {
		r := network.Route{Destination: cidr, Gateway: snap.Gateway, Interface: snap.Interface}
		if err = m.System.AddRoute(ctx, r); err != nil {
			rollback()
			return fmt.Errorf("add backend route %s: %w", cidr, err)
		}
		created = append(created, r)
		routes = append(routes, state.Resource{Destination: cidr, Gateway: snap.Gateway, Interface: snap.Interface})
	}
	s.Profiles[id] = state.ProfileState{Enabled: true, ResolverSuffixes: p.Domains, BackendRoutes: routes, UpdatedAt: time.Now()}
	return state.Save(m.StatePath, s)
}
func (m Manager) Disable(ctx context.Context, id string, dry bool) error {
	if err := requireRoot(); err != nil {
		return err
	}
	s, err := state.Load(m.StatePath)
	if err != nil {
		return err
	}
	ps, ok := s.Profiles[id]
	if !ok || !ps.Enabled {
		return nil
	}
	if dry {
		return nil
	}
	for _, r := range ps.BackendRoutes {
		if err := m.System.DeleteRoute(ctx, network.Route{Destination: r.Destination, Gateway: r.Gateway, Interface: r.Interface}); err != nil {
			return err
		}
	}
	delete(s.Profiles, id)
	// DNS routes are shared. Only remove a route after positively establishing
	// that no remaining enabled profile needs that exact destination/path. A
	// failed service lookup must be treated as unknown, not unused: removing a
	// shared DNS route on a transient DHCP/service lookup failure disconnects
	// every other enabled profile from internal DNS.
	keptDNS := make([]state.Resource, 0, len(s.DNSRoutes))
	for _, route := range s.DNSRoutes {
		stillUsed := false
		usageUnknown := false
		for otherID := range s.Profiles {
			other, exists := m.Config.Profile(otherID)
			if !exists {
				usageUnknown = true
				continue
			}
			otherService := m.Config.ServiceFor(other)
			if otherService == "" {
				usageUnknown = true
				continue
			}
			snap, err := m.System.Discover(ctx, otherService)
			if err != nil {
				usageUnknown = true
				continue
			}
			for _, dns := range other.DNSServers {
				if route.Destination == dns+"/32" && route.Gateway == snap.Gateway && route.Interface == snap.Interface {
					stillUsed = true
				}
			}
		}
		if !stillUsed && !usageUnknown {
			if err := m.System.DeleteRoute(ctx, network.Route{Destination: route.Destination, Gateway: route.Gateway, Interface: route.Interface}); err != nil {
				return err
			}
			continue
		}
		keptDNS = append(keptDNS, route)
	}
	s.DNSRoutes = keptDNS
	for _, d := range ps.ResolverSuffixes {
		used := false
		for _, other := range s.Profiles {
			for _, suffix := range other.ResolverSuffixes {
				if suffix == d {
					used = true
				}
			}
		}
		if !used {
			body, e := m.System.ReadResolver(d)
			if e == nil && network.IsManagedResolver(body) {
				if err = m.System.DeleteResolver(d); err != nil {
					return err
				}
			}
		}
	}
	return state.Save(m.StatePath, s)
}
// DriftedProfiles returns the IDs of enabled profiles that have at least one
// backend route missing from the current routing table. This is a read-only
// check and does not require root.
//
// The interface name stored in state may differ from the current BSD name when
// the adapter is reconnected (e.g. AX88179B cycling en12→en14→en12). To
// avoid false positives, drift is evaluated against the live snapshot rather
// than the stale interface name recorded at enable-time.
func (m Manager) DriftedProfiles(ctx context.Context) ([]string, error) {
	s, err := state.Load(m.StatePath)
	if err != nil {
		return nil, err
	}
	var drifted []string
	for id, ps := range s.Profiles {
		if !ps.Enabled {
			continue
		}
		p, ok := m.Config.Profile(id)
		if !ok {
			drifted = append(drifted, id)
			continue
		}
		snap, err := m.System.Discover(ctx, m.Config.ServiceFor(p))
		if err != nil {
			// Cannot determine current interface; treat as drifted so Sync
			// can attempt recovery once the service is reachable again.
			drifted = append(drifted, id)
			continue
		}
		for _, r := range ps.BackendRoutes {
			if !RouteMatches(ctx, m.System, r.Destination, snap.Gateway, snap.Interface) {
				drifted = append(drifted, id)
				break
			}
		}
	}
	return drifted, nil
}

// Sync re-enables every currently-enabled profile, reconciling any routes or
// resolver files that were lost after a reboot, DHCP change, or
// network-service reorder. Enable is idempotent: routes that are already
// correct are left untouched. Returns the IDs of profiles that were
// successfully processed and any per-profile errors encountered.
func (m Manager) Sync(ctx context.Context, dry bool) ([]string, []error) {
	if err := requireRoot(); err != nil {
		return nil, []error{err}
	}
	s, err := state.Load(m.StatePath)
	if err != nil {
		return nil, []error{err}
	}
	var synced []string
	var errs []error
	for id, ps := range s.Profiles {
		if !ps.Enabled {
			continue
		}
		if err := m.Enable(ctx, id, dry); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", id, err))
			continue
		}
		synced = append(synced, id)
	}
	return synced, errs
}

func RouteMatches(ctx context.Context, sys network.System, destination, gateway, iface string) bool {
	p, e := netip.ParsePrefix(destination)
	if e != nil {
		return false
	}
	r, e := sys.LookupRoute(ctx, p.Addr())
	return e == nil && r.Gateway == gateway && r.Interface == iface
}
