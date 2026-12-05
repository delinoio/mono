// SPDX-License-Identifier: FSL-1.1-ALv2

package netpolicy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestCollectInterfacePrefixesReturnsAddressReadError(t *testing.T) {
	t.Parallel()
	ifaces := []net.Interface{{Name: "first"}, {Name: "excluded"}, {Name: "unreadable"}}
	readErr := errors.New("address lookup failed")
	var reads []string
	prefixes, err := collectInterfacePrefixes(ifaces, func(iface *net.Interface) ([]net.Addr, error) {
		reads = append(reads, iface.Name)
		if iface.Name == "unreadable" {
			return nil, readErr
		}
		return []net.Addr{&net.IPNet{IP: net.IPv4(198, 51, 100, 7), Mask: net.CIDRMask(24, 32)}}, nil
	}, func(name string) bool { return name == "excluded" })
	if !errors.Is(err, readErr) || !strings.Contains(err.Error(), `interface "unreadable"`) || prefixes != nil {
		t.Fatalf("collectInterfacePrefixes = %v, %v, want no prefixes and the named interface error", prefixes, err)
	}
	if !slices.Equal(reads, []string{"first", "unreadable"}) {
		t.Fatalf("read addresses for %v, want only the included interfaces", reads)
	}
}

func TestFilterRunRecoversFromInterfaceAddressReadFailures(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var logs bytes.Buffer
		f := NewFilter(slog.New(slog.NewTextHandler(&logs, nil)))
		ifaces := []net.Interface{{Name: "stable"}, {Name: "changing"}}
		var changingAddress atomic.Pointer[net.IPNet]
		f.SetRoutesForTest(func() ([]Route, []netip.Prefix, error) {
			prefixes, err := collectInterfacePrefixes(ifaces, func(iface *net.Interface) ([]net.Addr, error) {
				if iface.Name == "stable" {
					return []net.Addr{&net.IPNet{IP: net.IPv4(192, 0, 2, 7), Mask: net.CIDRMask(24, 32)}}, nil
				}
				address := changingAddress.Load()
				if address == nil {
					return nil, errors.New("address lookup failed")
				}
				return []net.Addr{address}, nil
			}, nil)
			return nil, prefixes, err
		})
		oldDestination := netip.MustParseAddr("198.51.100.8")
		newDestination := netip.MustParseAddr("203.0.113.8")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			f.Run(ctx)
		}()
		synctest.Wait()
		if f.Allows(oldDestination) || f.Allows(newDestination) {
			t.Fatal("the first failed refresh opened the filter")
		}

		changingAddress.Store(&net.IPNet{IP: net.IPv4(198, 51, 100, 7), Mask: net.CIDRMask(24, 32)})
		time.Sleep(RefreshInterval)
		synctest.Wait()
		if f.Allows(oldDestination) || !f.Allows(newDestination) {
			t.Fatal("the first successful refresh did not apply the current prefixes")
		}

		changingAddress.Store(nil)
		time.Sleep(RefreshInterval)
		synctest.Wait()
		if f.Allows(oldDestination) || !f.Allows(newDestination) {
			t.Fatal("a failed periodic refresh replaced the last complete snapshot")
		}
		changingAddress.Store(&net.IPNet{IP: net.IPv4(203, 0, 113, 7), Mask: net.CIDRMask(24, 32)})
		time.Sleep(RefreshInterval)
		synctest.Wait()
		if !f.Allows(oldDestination) || f.Allows(newDestination) {
			t.Fatal("the next successful refresh did not replace the previous snapshot")
		}
		cancel()
		<-done
		if strings.Count(logs.String(), "network policy filter refresh failed") != 2 ||
			strings.Count(logs.String(), `interface \"changing\": address lookup failed`) != 2 {
			t.Fatalf("expected diagnostics for both failed reads, got %s", &logs)
		}
	})
}

func TestFilter(t *testing.T) {
	f := NewFilter(slog.New(slog.NewTextHandler(io.Discard, nil)))
	public := netip.MustParseAddr("8.8.8.8")
	if f.Allows(public) {
		t.Fatal("a filter allows destinations before its first refresh")
	}
	routes := []Route{
		{Prefix: pfx("0.0.0.0/0"), Interface: "en0"},
		{Prefix: pfx("0.0.0.0/1"), Interface: "utun3"},
		{Prefix: pfx("128.0.0.0/1"), Interface: "utun3"},
		{Prefix: pfx("203.0.113.0/24"), Interface: "utun4"},
	}
	onLink := []netip.Prefix{pfx("198.51.100.7/24"), pfx("2001:db8:1::5/64")}
	f.SetRoutesForTest(func() ([]Route, []netip.Prefix, error) { return routes, onLink, nil })
	if err := f.Refresh(); err != nil {
		t.Fatal(err)
	}
	for addr, want := range map[string]bool{
		"8.8.8.8":         true,
		"1.1.1.1":         true,
		"2606:4700::1":    true,
		"192.168.0.10":    false,
		"10.0.0.1":        false,
		"127.0.0.1":       false,
		"169.254.1.1":     false,
		"198.51.100.7":    false,
		"198.51.100.20":   false,
		"203.0.113.5":     false,
		"2001:db8:1::9":   false,
		"fe80::1":         false,
		"::ffff:10.0.0.1": false,
		"64:ff9b::a00:1":  false,
	} {
		if got := f.Allows(netip.MustParseAddr(addr)); got != want {
			t.Errorf("Allows(%s) = %v, want %v", addr, got, want)
		}
	}
	// A failed refresh keeps the last state.
	f.SetRoutesForTest(func() ([]Route, []netip.Prefix, error) { return nil, nil, errors.New("boom") })
	if err := f.Refresh(); err == nil {
		t.Fatal("refresh error lost")
	}
	if !f.Allows(public) || f.Allows(netip.MustParseAddr("10.0.0.1")) {
		t.Fatal("a failed refresh changed the filter")
	}
}

// Changed signals a refresh that changes what Allows accepts and stays quiet
// for a refresh that does not.
func TestFilterChangedSignalsDecisionChanges(t *testing.T) {
	f := NewFilter(slog.New(slog.NewTextHandler(io.Discard, nil)))
	routes := []Route{{Prefix: pfx("0.0.0.0/0"), Interface: "en0"}}
	onLink := []netip.Prefix{pfx("198.51.100.7/24")}
	f.SetRoutesForTest(func() ([]Route, []netip.Prefix, error) { return routes, onLink, nil })

	signalled := func(ch <-chan struct{}) bool {
		select {
		case <-ch:
			return true
		default:
			return false
		}
	}
	ch := f.Changed()
	if again := f.Changed(); again != ch {
		t.Fatal("Changed returned a new channel although nothing changed")
	}
	if signalled(ch) {
		t.Fatal("Changed signalled before a refresh")
	}
	if err := f.Refresh(); err != nil {
		t.Fatal(err)
	}
	if !signalled(ch) {
		t.Fatal("the first refresh did not signal")
	}

	ch = f.Changed()
	if err := f.Refresh(); err != nil {
		t.Fatal(err)
	}
	if signalled(ch) {
		t.Fatal("a refresh with the same routes signalled")
	}

	// A new route blocks 203.0.113.0/24.
	routes = append(routes, Route{Prefix: pfx("203.0.113.0/24"), Interface: "utun4"})
	if !f.Allows(netip.MustParseAddr("203.0.113.5")) {
		t.Fatal("203.0.113.5 was blocked before the new route")
	}
	if err := f.Refresh(); err != nil {
		t.Fatal(err)
	}
	if !signalled(ch) {
		t.Fatal("a new blocked route did not signal")
	}
	if f.Allows(netip.MustParseAddr("203.0.113.5")) {
		t.Fatal("203.0.113.5 stayed allowed after the new route")
	}

	// A host address that moves inside already blocked prefixes still changes
	// the decision for the old and the new address.
	ch = f.Changed()
	onLink = []netip.Prefix{pfx("198.51.100.9/24")}
	if err := f.Refresh(); err != nil {
		t.Fatal(err)
	}
	if !signalled(ch) {
		t.Fatal("a changed host address did not signal")
	}

	// A failed refresh keeps the state and signals nothing.
	ch = f.Changed()
	f.SetRoutesForTest(func() ([]Route, []netip.Prefix, error) { return nil, nil, errors.New("boom") })
	if err := f.Refresh(); err == nil {
		t.Fatal("refresh error lost")
	}
	if signalled(ch) {
		t.Fatal("a failed refresh signalled")
	}
}
