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
		out, err = appendInterfacePrefixes(out, addrs)
		if err != nil {
			return nil, fmt.Errorf("netpolicy: parse addresses for interface %q: %w", iface.Name, err)
		}
	}
	return out, nil
}

// Windows can also report individual addresses without a network mask.
func appendInterfacePrefixes(out []netip.Prefix, addrs []net.Addr) ([]netip.Prefix, error) {
	for _, a := range addrs {
		switch v := a.(type) {
		case *net.IPNet:
			ip, ok := netip.AddrFromSlice(v.IP)
			ones, bits := v.Mask.Size()
			if !ok || bits != ip.Unmap().BitLen() {
				return nil, fmt.Errorf("invalid interface prefix")
			}
			out = append(out, netip.PrefixFrom(ip.Unmap(), ones))
		case *net.IPAddr:
			ip, ok := netip.AddrFromSlice(v.IP)
			if !ok {
				return nil, fmt.Errorf("invalid interface address")
			}
			ip = ip.Unmap()
			out = append(out, netip.PrefixFrom(ip, ip.BitLen()))
		default:
			return nil, fmt.Errorf("unexpected interface address type %T", a)
		}
	}
	return out, nil
}

func currentPrefixes() ([]netip.Prefix, error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("empty host address inventory")
	}
	return appendInterfacePrefixes(make([]netip.Prefix, 0, len(addrs)), addrs)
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
	routes  func() ([]Route, []netip.Prefix, error)
	current func() ([]netip.Prefix, error)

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
	return &Filter{logger: logger, routes: HostRoutes, current: currentPrefixes}
}

// Refresh blocks forwarding on an incomplete inventory. The old destinations
// may now belong to a host interface or a private route.
func (f *Filter) Refresh() error {
	routes, onLink, err := f.routes()
	if err != nil {
		f.mu.Lock()
		if f.valid {
			f.valid = false
			f.notifyLocked()
		}
		f.mu.Unlock()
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
	if changed {
		f.notifyLocked()
	}
	f.mu.Unlock()
	if changed {
		f.logger.Info("network policy filter updated", "blocked_ipv4_prefixes", len(v4), "blocked_ipv6_prefixes", len(v6), "host_addresses", len(host))
	}
	return nil
}

func (f *Filter) notifyLocked() {
	if f.changed != nil {
		close(f.changed)
		f.changed = nil
	}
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

// AllowsDial checks the current IPv4 link addresses just before opening a
// guest socket. A new host address can appear between periodic route polls.
// Call only after acquiring a flow slot and outside the network lock.
func (f *Filter) AllowsDial(dst netip.Addr) bool {
	if !dst.Is4() {
		return false
	}
	prefixes, err := f.current()
	if err != nil {
		f.logger.Debug("network policy dial address check failed", "error", err)
		return false
	}
	for _, p := range prefixes {
		if p.Addr().Unmap() == dst || (p.Bits() > 0 && p.Contains(dst)) {
			return false
		}
	}
	return f.Allows(dst)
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
	f.current = func() ([]netip.Prefix, error) {
		_, onLink, err := routes()
		return onLink, err
	}
}
