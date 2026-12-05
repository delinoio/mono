// SPDX-License-Identifier: FSL-1.1-ALv2

package netpolicy

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"
)

// RefreshInterval is how often the agent recomputes the blocked prefixes
// from the routing table and the interface addresses, so it follows
// interface, address and route changes.
const RefreshInterval = 30 * time.Second

// InterfacePrefixes returns the address prefixes of every host interface
// whose name skip does not reject. It returns no prefixes if a read fails.
func InterfacePrefixes(skip func(name string) bool) ([]netip.Prefix, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	return collectInterfacePrefixes(ifaces, (*net.Interface).Addrs, skip)
}

func collectInterfacePrefixes(ifaces []net.Interface, readAddrs func(*net.Interface) ([]net.Addr, error), skip func(string) bool) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, iface := range ifaces {
		if skip != nil && skip(iface.Name) {
			continue
		}
		addrs, err := readAddrs(&iface)
		if err != nil {
			return nil, fmt.Errorf("netpolicy: read addresses for interface %q: %w", iface.Name, err)
		}
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok {
				if p, err := netip.ParsePrefix(ipn.String()); err == nil {
					out = append(out, p)
				}
			}
		}
	}
	return out, nil
}

// Filter decides which guest destinations the OUTBOUND policy allows, for
// the userspace network stack of the macOS and Windows runtimes (package
// netstack), which opens every guest connection from the agent. It blocks
// the prefixes of Blocked for the current host routes and interface
// prefixes, and every address of the host. A Filter is safe for concurrent
// use.
type Filter struct {
	logger *slog.Logger
	// routes reads the host routes and interface prefixes; tests replace it.
	routes func() ([]Route, []netip.Prefix, error)

	mu    sync.RWMutex
	v4    []netip.Prefix
	v6    []netip.Prefix
	host  map[netip.Addr]bool
	valid bool
	// changed is closed, and then replaced on the next Changed call, when a
	// Refresh changes the decision of Allows for some address.
	changed chan struct{}
}

// NewFilter returns a filter that blocks everything until its first
// successful Refresh.
func NewFilter(logger *slog.Logger) *Filter {
	return &Filter{logger: logger, routes: HostRoutes}
}

// Refresh recomputes the blocked prefixes and the host addresses. After a
// failure the filter keeps its last state (or keeps blocking everything
// before its first success).
func (f *Filter) Refresh() error {
	routes, onLink, err := f.routes()
	if err != nil {
		return err
	}
	host := map[netip.Addr]bool{}
	for _, p := range onLink {
		host[p.Addr().Unmap()] = true
	}
	masked := make([]netip.Prefix, 0, len(onLink))
	for _, p := range onLink {
		masked = append(masked, p.Masked())
	}
	v4, v6 := Blocked(routes, masked)
	f.mu.Lock()
	changed := !f.valid || !slices.Equal(v4, f.v4) || !slices.Equal(v6, f.v6) || !maps.Equal(host, f.host)
	f.v4, f.v6, f.host, f.valid = v4, v6, host, true
	if changed && f.changed != nil {
		close(f.changed)
		f.changed = nil
	}
	f.mu.Unlock()
	if changed {
		f.logger.Info("network policy filter updated", "blocked_ipv4_prefixes", len(v4), "blocked_ipv6_prefixes", len(v6), "host_addresses", len(host))
	}
	return nil
}

// Changed returns a channel that a Refresh closes when it changes which
// addresses Allows accepts. A closed channel never reopens: a caller that
// wants the next change calls Changed again, and then re-evaluates the
// connections it tracks, so a change between the two calls is not missed.
func (f *Filter) Changed() <-chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.changed == nil {
		f.changed = make(chan struct{})
	}
	return f.changed
}

// Allows reports whether a guest may open a connection to addr.
func (f *Filter) Allows(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	if !f.valid {
		return false
	}
	if f.host[addr.Unmap()] {
		return false
	}
	// An IPv4 address also matches the IPv4-mapped and NAT64 prefixes
	// through the IPv4 list; an IPv6 address is checked in the IPv6 list,
	// which holds those embedded forms too.
	list := f.v6
	if addr.Is4() {
		list = f.v4
	}
	for _, p := range list {
		if p.Contains(addr) {
			return false
		}
	}
	return true
}

// Run refreshes the filter every RefreshInterval until ctx ends. It
// refreshes once at start.
func (f *Filter) Run(ctx context.Context) {
	if err := f.Refresh(); err != nil {
		f.logger.Error("network policy filter refresh failed", "error", err)
	}
	t := time.NewTicker(RefreshInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := f.Refresh(); err != nil {
				f.logger.Error("network policy filter refresh failed", "error", err)
			}
		}
	}
}

// SetRoutesForTest replaces the host route reader of f.
func (f *Filter) SetRoutesForTest(routes func() ([]Route, []netip.Prefix, error)) {
	f.routes = routes
}
