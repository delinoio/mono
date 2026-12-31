// SPDX-License-Identifier: FSL-1.1-ALv2

package netpolicy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"
)

// Run refreshes the policy periodically only while a sandbox is attached
// and returns when its context ends.
func TestRunRefreshesWhileAttached(t *testing.T) {
	t.Parallel()
	m, _ := newFakeManager(t)
	applied, _ := useRealRefresh(m)
	var n atomic.Int32
	var routeChanged atomic.Bool
	prefix := netip.MustParsePrefix("198.51.100.0/24")
	m.interval = time.Millisecond
	m.hostRoutes = func(context.Context) ([]Route, []netip.Prefix, error) {
		n.Add(1)
		if routeChanged.Load() {
			return nil, []netip.Prefix{prefix}, nil
		}
		return nil, nil, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	// Stop the refresh worker even when an assertion below fails first.
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("Run did not return after the test ended")
		}
	})

	time.Sleep(20 * time.Millisecond)
	if got := n.Load(); got != 0 {
		t.Fatalf("%d refreshes without an attached sandbox", got)
	}
	mustAttach(t, m, "sandbox-a")
	routeChanged.Store(true)
	deadline := time.Now().Add(5 * time.Second)
	for len(applied()) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("no periodic refresh while a sandbox is attached")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	scripts := applied()
	if strings.Contains(scripts[0], prefix.String()) || !strings.Contains(scripts[1], prefix.String()) {
		t.Fatalf("expected the periodic refresh to add %s to the ruleset", prefix)
	}
}

// fakeHost replaces the host operations of a Manager. It records the `ip`
// commands, can block the DNS close and the tap deletion, and can fail the
// tap deletion while the tap still exists.
type fakeHost struct {
	mu          sync.Mutex
	cmds        []string
	dnsAddrs    []netip.AddrPort
	taps        map[string]bool
	delErr      error // returned by `ip link del` while set; the tap stays
	dnsClosing  chan struct{}
	dnsRelease  chan struct{} // when set, DNS Close blocks until closed
	delStarted  chan struct{}
	delRelease  chan struct{} // when set, `ip link del` blocks until closed
	logs        bytes.Buffer
	logger      *slog.Logger
	startDNSErr error
}

type fakeDNS struct {
	h *fakeHost
}

func (d fakeDNS) setUpstream(string) {}

func (d fakeDNS) Close() {
	d.h.mu.Lock()
	closing, release := d.h.dnsClosing, d.h.dnsRelease
	d.h.mu.Unlock()
	if closing != nil {
		select {
		case closing <- struct{}{}:
		default:
		}
	}
	if release != nil {
		<-release
	}
}

func newFakeManager(t *testing.T) (*Manager, *fakeHost) {
	t.Helper()
	h := &fakeHost{taps: map[string]bool{}}
	h.logger = slog.New(slog.NewJSONHandler(&lockedWriter{h: h}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	m := NewManager(h.logger)
	m.resolvConf = filepath.Join(t.TempDir(), "resolv.conf")
	m.refresh = func(context.Context, refreshMode) error { return nil }
	m.forwarding = forwardingOps{
		marker:     filepath.Join(t.TempDir(), "forwarding-marker"),
		readSysctl: func(string) (int, error) { return 1, nil },
	}
	m.hostInterfaces = func() ([]interfacePrefix, error) { return nil, nil }
	m.run = h.run
	m.tableState = func(context.Context) (nftTableState, error) { return nftTablePresent, nil }
	m.startDNS = func(listen netip.AddrPort, _ string, _ *slog.Logger) (dnsForwarder, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.startDNSErr != nil {
			return nil, h.startDNSErr
		}
		h.dnsAddrs = append(h.dnsAddrs, listen)
		return fakeDNS{h: h}, nil
	}
	m.tapExists = func(tap string) bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.taps[tap]
	}
	m.listTaps = func() ([]string, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		taps := make([]string, 0, len(h.taps))
		for tap := range h.taps {
			taps = append(taps, tap)
		}
		slices.Sort(taps)
		return taps, nil
	}
	return m, h
}

type lockedWriter struct{ h *fakeHost }

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.h.mu.Lock()
	defer w.h.mu.Unlock()
	return w.h.logs.Write(p)
}

func (h *fakeHost) run(_ context.Context, name string, args ...string) error {
	line := name + " " + strings.Join(args, " ")
	h.mu.Lock()
	h.cmds = append(h.cmds, line)
	h.mu.Unlock()
	if name != "ip" || len(args) == 0 {
		return nil
	}
	switch {
	case args[0] == "tuntap" && args[1] == "add":
		h.mu.Lock()
		h.taps[args[3]] = true
		h.mu.Unlock()
	case args[0] == "link" && args[1] == "del":
		tap := args[2]
		h.mu.Lock()
		started, release := h.delStarted, h.delRelease
		h.mu.Unlock()
		if started != nil {
			select {
			case started <- struct{}{}:
			default:
			}
		}
		if release != nil {
			<-release
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.delErr != nil {
			return h.delErr
		}
		if !h.taps[tap] {
			return errors.New("Cannot find device")
		}
		delete(h.taps, tap)
	}
	return nil
}

func (h *fakeHost) log() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.logs.String()
}

func mustAttach(t *testing.T, m *Manager, id string) Link {
	t.Helper()
	link, tap, err := m.Attach(t.Context(), id)
	if err != nil {
		t.Fatalf("Attach(%s): %v", id, err)
	}
	if tap != TapName(link.Index) {
		t.Fatalf("Attach(%s) tap = %q, want %q", id, tap, TapName(link.Index))
	}
	return link
}

func detachAsync(m *Manager, id string) <-chan struct{} {
	done := make(chan struct{})
	go func() { m.Detach(id); close(done) }()
	return done
}

func waitFor(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timeout waiting for %s", what)
	}
}

// attachResult is the outcome of an Attach call made off the test goroutine.
type attachResult struct {
	link Link
	tap  string
	err  error
}

// attachAsync runs Attach in a goroutine, so that a competing operation that
// blocks on the manager lock fails the test within a bound instead of hanging
// it. The goroutine must not call t.Fatal, so it reports through the channel.
func attachAsync(ctx context.Context, m *Manager, id string) <-chan attachResult {
	res := make(chan attachResult, 1)
	go func() {
		link, tap, err := m.Attach(ctx, id)
		res <- attachResult{link: link, tap: tap, err: err}
	}()
	return res
}

// awaitAttach waits for an Attach started by attachAsync within the test bound
// and checks its tap name, as mustAttach does.
func awaitAttach(t *testing.T, res <-chan attachResult, id, what string) Link {
	t.Helper()
	select {
	case r := <-res:
		if r.err != nil {
			t.Fatalf("Attach(%s): %v", id, r.err)
		}
		if r.tap != TapName(r.link.Index) {
			t.Fatalf("Attach(%s) tap = %q, want %q", id, r.tap, TapName(r.link.Index))
		}
		return r.link
	case <-time.After(5 * time.Second):
		t.Fatalf("timeout waiting for %s", what)
		return Link{}
	}
}

// onceFunc returns a function that closes ch the first time it is called.
func onceFunc(ch chan struct{}) func() {
	var once sync.Once
	return func() { once.Do(func() { close(ch) }) }
}

// releaseOnCleanup opens a held fixture gate before waiting for the worker
// it blocks, even if a fatal assertion ends the test early.
func releaseOnCleanup(t *testing.T, open func(), done <-chan struct{}, worker string) {
	t.Helper()
	t.Cleanup(func() {
		open()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("%s did not return after the held fixture was released", worker)
		}
	})
}

// startGatedWorker registers cleanup before starting the worker. Closing done
// publishes its result and lets both the test and cleanup observe completion.
func startGatedWorker(t *testing.T, open func(), worker string, run func() error) func() error {
	t.Helper()
	done := make(chan struct{})
	var err error
	releaseOnCleanup(t, open, done, worker)
	go func() {
		err = run()
		close(done)
	}()
	return func() error {
		t.Helper()
		waitFor(t, done, worker)
		return err
	}
}

// A normal attach configures the tap and serves DNS on the gateway of the
// lowest free link.
func TestAttachForUserSetsTapOwner(t *testing.T) {
	t.Parallel()
	manager, host := newFakeManager(t)
	_, tap, err := manager.AttachForUser(t.Context(), "jailed", 2000000000)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Detach("jailed")
	host.mu.Lock()
	defer host.mu.Unlock()
	if !slices.Contains(host.cmds, "ip tuntap add dev "+tap+" mode tap user 2000000000") {
		t.Fatalf("tap owner missing: %v", host.cmds)
	}
}

func TestAttachConfiguresTapAndDNS(t *testing.T) {
	t.Parallel()
	m, h := newFakeManager(t)
	link := mustAttach(t, m, "sandbox-a")
	if link.Index != 1 {
		t.Fatalf("index = %d, want 1", link.Index)
	}
	tap := TapName(link.Index)
	want := []string{
		"ip tuntap add dev " + tap + " mode tap",
		"ip link set " + tap + " address 02:6f:73:67:00:01",
		"ip addr add " + link.Gateway.String() + "/30 dev " + tap,
		"ip link set " + tap + " up",
	}
	h.mu.Lock()
	cmds := strings.Join(h.cmds, "\n")
	addrs := append([]netip.AddrPort(nil), h.dnsAddrs...)
	h.mu.Unlock()
	for _, w := range want {
		if !strings.Contains(cmds, w) {
			t.Errorf("missing command %q in:\n%s", w, cmds)
		}
	}
	if len(addrs) != 1 || addrs[0] != netip.AddrPortFrom(link.Gateway, 53) {
		t.Fatalf("DNS listeners = %v, want the gateway %s port 53", addrs, link.Gateway)
	}
}

// Detach of an unknown sandbox changes nothing.
func TestDetachUnknownSandboxIsNoop(t *testing.T) {
	t.Parallel()
	m, h := newFakeManager(t)
	mustAttach(t, m, "sandbox-a")
	h.mu.Lock()
	before := len(h.cmds)
	h.mu.Unlock()
	m.Detach("unknown")
	h.mu.Lock()
	after := len(h.cmds)
	h.mu.Unlock()
	if before != after {
		t.Fatalf("Detach of an unknown sandbox ran %d commands", after-before)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.used[1] || len(m.attached) != 1 {
		t.Fatalf("state changed: used=%v attached=%d", m.used, len(m.attached))
	}
}

// The link stays reserved while DNS closes, and Detach does not hold the
// manager mutex during the teardown.
func TestDetachReservesLinkUntilDNSClosed(t *testing.T) {
	t.Parallel()
	m, h := newFakeManager(t)
	mustAttach(t, m, "sandbox-a")
	closing, release := make(chan struct{}, 1), make(chan struct{})
	openRelease := onceFunc(release)
	h.mu.Lock()
	h.dnsClosing, h.dnsRelease = closing, release
	h.mu.Unlock()
	done := detachAsync(m, "sandbox-a")
	releaseOnCleanup(t, openRelease, done, "Detach")
	waitFor(t, closing, "DNS close to start")
	// Later DNS forwarders must not block.
	h.mu.Lock()
	h.dnsClosing, h.dnsRelease = nil, nil
	h.mu.Unlock()

	// Another sandbox gets link 2 (and Attach is not blocked by the mutex).
	if link := awaitAttach(t, attachAsync(t.Context(), m, "sandbox-b"), "sandbox-b", "Attach while DNS closes"); link.Index != 2 {
		t.Fatalf("second attach index = %d, want 2 while link 1 is being torn down", link.Index)
	}
	openRelease()
	waitFor(t, done, "Detach")
	// After the teardown, link 1 is the lowest free index again.
	if link := mustAttach(t, m, "sandbox-c"); link.Index != 1 {
		t.Fatalf("third attach index = %d, want 1 after the teardown", link.Index)
	}
}

// The link stays reserved until the tap device is deleted.
func TestDetachReservesLinkUntilTapDeleted(t *testing.T) {
	t.Parallel()
	m, h := newFakeManager(t)
	mustAttach(t, m, "sandbox-a")
	started, release := make(chan struct{}, 1), make(chan struct{})
	openRelease := onceFunc(release)
	h.mu.Lock()
	h.delStarted, h.delRelease = started, release
	h.mu.Unlock()
	done := detachAsync(m, "sandbox-a")
	releaseOnCleanup(t, openRelease, done, "Detach")
	waitFor(t, started, "tap deletion to start")
	// Later deletions must not block.
	h.mu.Lock()
	h.delStarted, h.delRelease = nil, nil
	h.mu.Unlock()

	if link := awaitAttach(t, attachAsync(t.Context(), m, "sandbox-b"), "sandbox-b", "Attach while the tap deletion runs"); link.Index != 2 {
		t.Fatalf("second attach index = %d, want 2 while the tap of link 1 exists", link.Index)
	}
	openRelease()
	waitFor(t, done, "Detach")
	if link := mustAttach(t, m, "sandbox-c"); link.Index != 1 {
		t.Fatalf("third attach index = %d, want 1 after the teardown", link.Index)
	}
}

// A failed deletion of a tap that still exists keeps the link reserved and
// logs the warning; a failed deletion of an absent tap releases the link.
func TestDetachFailedTapDeletion(t *testing.T) {
	t.Parallel()
	m, h := newFakeManager(t)
	mustAttach(t, m, "sandbox-a")
	h.mu.Lock()
	h.delErr = errors.New("operation not permitted")
	h.mu.Unlock()
	m.Detach("sandbox-a")
	log := h.log()
	for _, want := range []string{`"msg":"delete tap device failed"`, `"sandbox_id":"sandbox-a"`, `"tap":"` + TapName(1) + `"`, `"error":`} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %s:\n%s", want, log)
		}
	}
	if link := mustAttach(t, m, "sandbox-b"); link.Index != 2 {
		t.Fatalf("index = %d, want 2: link 1 must stay reserved while its tap exists", link.Index)
	}

	// The tap vanished: the failed deletion no longer keeps the link.
	h.mu.Lock()
	delete(h.taps, TapName(2))
	h.mu.Unlock()
	m.Detach("sandbox-b")
	if link := mustAttach(t, m, "sandbox-c"); link.Index != 2 {
		t.Fatalf("index = %d, want 2: the absent tap frees link 2 (link 1 stays reserved)", link.Index)
	}
}

// A failed setup that cannot remove the tap keeps its link reserved; one that
// leaves no tap releases it.
func TestAttachFailureReservation(t *testing.T) {
	t.Parallel()
	m, h := newFakeManager(t)
	h.startDNSErr = errors.New("address already in use")
	if _, _, err := m.Attach(t.Context(), "sandbox-a"); err == nil {
		t.Fatal("Attach succeeded with a failing DNS start")
	}
	h.mu.Lock()
	h.startDNSErr = nil
	h.mu.Unlock()
	// The fake deleted the tap, so link 1 is free again.
	if link := mustAttach(t, m, "sandbox-b"); link.Index != 1 {
		t.Fatalf("index = %d, want 1 after a clean failure", link.Index)
	}

	h.mu.Lock()
	h.startDNSErr = errors.New("address already in use")
	h.delErr = errors.New("operation not permitted")
	h.mu.Unlock()
	if _, _, err := m.Attach(t.Context(), "sandbox-c"); err == nil {
		t.Fatal("Attach succeeded with a failing DNS start")
	}
	h.mu.Lock()
	h.startDNSErr = nil
	h.delErr = nil
	h.mu.Unlock()
	if link := mustAttach(t, m, "sandbox-d"); link.Index != 3 {
		t.Fatalf("index = %d, want 3: link 2 stays reserved while its tap exists", link.Index)
	}
}

func TestAttachCancellationRollsBack(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		duringRules bool
		keepTap     bool
	}{
		{name: "tap setup"},
		{name: "rule setup", duringRules: true},
		{name: "tap deletion failure", keepTap: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, h := newFakeManager(t)
			applied, _ := useRealRefresh(m)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			blocked := make(chan struct{})
			var tapCleanupBounded, ruleCleanupBounded bool
			m.run = func(runCtx context.Context, name string, args ...string) error {
				if !tc.duringRules && len(args) >= 2 && args[0] == "addr" && args[1] == "add" {
					close(blocked)
					<-runCtx.Done()
					if tc.keepTap {
						h.delErr = errors.New("tap deletion failed")
					}
					return runCtx.Err()
				}
				if slices.Equal(args, []string{"link", "del", TapName(1)}) && ctx.Err() != nil {
					_, hasDeadline := runCtx.Deadline()
					tapCleanupBounded = hasDeadline && runCtx.Err() == nil
				}
				return h.run(runCtx, name, args...)
			}
			m.refresh = func(refreshCtx context.Context, mode refreshMode) error {
				if tc.duringRules && ctx.Err() == nil {
					if err := m.refreshPolicy(refreshCtx, mode); err != nil {
						return err
					}
					close(blocked)
					<-refreshCtx.Done()
					return refreshCtx.Err()
				}
				_, hasDeadline := refreshCtx.Deadline()
				ruleCleanupBounded = hasDeadline && refreshCtx.Err() == nil
				return m.refreshPolicy(refreshCtx, mode)
			}
			res := attachAsync(ctx, m, "sandbox-a")
			waitFor(t, blocked, "network setup to block")
			cancel()
			select {
			case r := <-res:
				if !errors.Is(r.err, context.Canceled) {
					t.Fatalf("Attach error = %v, want context.Canceled", r.err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Attach did not return after cancellation")
			}
			if !tapCleanupBounded || (tc.duringRules && !ruleCleanupBounded) {
				t.Fatal("rollback must run with a live context and its own deadline")
			}
			if len(m.attached) != 0 || len(m.gateways) != 0 || len(h.dnsAddrs) != 0 {
				t.Fatal("canceled attach left a registration, DNS assignment or listener")
			}
			if tc.duringRules {
				scripts := applied()
				if len(scripts) != 2 || len(dnsRuleLines(scripts[0])) != 2 || len(dnsRuleLines(scripts[1])) != 0 {
					t.Fatal("rollback did not remove the DNS exception already applied during setup")
				}
			}
			if h.taps[TapName(1)] != tc.keepTap || m.used[1] != tc.keepTap {
				t.Fatalf("tap exists = %t, index reserved = %t, want both %t", h.taps[TapName(1)], m.used[1], tc.keepTap)
			}
		})
	}
}

// tapDeviceExistsWith treats only a confirmed "no such network interface"
// lookup error as absent; presence and unknown lookup failures keep the
// reservation. The lookup is controlled, so the outcome does not depend on
// the interfaces of the host.
func TestTapDeviceExistsWith(t *testing.T) {
	t.Parallel()
	tap := TapName(1<<14 - 1)
	tests := []struct {
		name   string
		lookup func(string) (*net.Interface, error)
		want   bool
	}{
		{
			name:   "absent",
			lookup: func(string) (*net.Interface, error) { return nil, errors.New(errNoSuchInterface) },
			want:   false,
		},
		{
			name: "absent wrapped in a lookup error",
			lookup: func(string) (*net.Interface, error) {
				return nil, &net.OpError{Op: "route", Net: "ip+net", Err: errors.New(errNoSuchInterface)}
			},
			want: false,
		},
		{
			name:   "present",
			lookup: func(name string) (*net.Interface, error) { return &net.Interface{Name: name}, nil },
			want:   true,
		},
		{
			name:   "unexpected lookup error",
			lookup: func(string) (*net.Interface, error) { return nil, errors.New("permission denied") },
			want:   true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var asked string
			lookup := func(name string) (*net.Interface, error) {
				asked = name
				return tc.lookup(name)
			}
			if got := tapDeviceExistsWith(lookup, tap); got != tc.want {
				t.Fatalf("tapDeviceExistsWith = %t, want %t", got, tc.want)
			}
			if asked != tap {
				t.Fatalf("looked up %q, want %q", asked, tap)
			}
		})
	}
}

// tapDeviceExists reports the loopback interface, which every Linux host
// has, as present through the real lookup.
func TestTapDeviceExistsLoopbackPresent(t *testing.T) {
	t.Parallel()
	if _, err := net.InterfaceByName("lo"); err != nil {
		t.Skipf("no loopback interface in this environment: %v", err)
	}
	if !tapDeviceExists("lo") {
		t.Fatal("the loopback interface is reported as absent")
	}
}

// Two sandboxes whose IDs share the last 11 hex digits (the 44-bit suffix
// that the former name used) get distinct taps, links and gateways, and the
// second attach does not delete the tap of the first.
func TestAttachDistinctTapsForSameIDSuffix(t *testing.T) {
	t.Parallel()
	m, h := newFakeManager(t)
	idA := "0192f4b6-7c3a-7def-8abc-0123456789ab"
	idB := "0192f4b6-7c3b-7000-8abc-1123456789ab"
	linkA, tapA, err := m.Attach(t.Context(), idA)
	if err != nil {
		t.Fatalf("Attach(%s): %v", idA, err)
	}
	linkB, tapB, err := m.Attach(t.Context(), idB)
	if err != nil {
		t.Fatalf("Attach(%s): %v", idB, err)
	}
	if tapA == tapB {
		t.Fatalf("both sandboxes share the tap %q", tapA)
	}
	if linkA.Index == linkB.Index || linkA.Gateway == linkB.Gateway || linkA.Guest == linkB.Guest {
		t.Fatalf("links overlap: %+v %+v", linkA, linkB)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.taps[tapA] || !h.taps[tapB] {
		t.Fatalf("taps = %v, want both %q and %q present", h.taps, tapA, tapB)
	}
	// Only the first attach's own pre-create cleanup may delete its tap.
	dels := 0
	for _, c := range h.cmds {
		if c == "ip link del "+tapA {
			dels++
		}
	}
	if dels != 1 {
		t.Fatalf("`ip link del %s` ran %d times, want 1 (the second attach must not delete it): %v", tapA, dels, h.cmds)
	}
}

// While the teardown of a sandbox is pending, a new attach for an ID with
// the same suffix gets another tap name and leaves the pending tap alone.
func TestAttachDuringPendingDetachKeepsDistinctTap(t *testing.T) {
	t.Parallel()
	m, h := newFakeManager(t)
	idA := "0192f4b6-7c3a-7def-8abc-0123456789ab"
	idB := "0192f4b6-7c3b-7000-8abc-1123456789ab"
	_, tapA, err := m.Attach(t.Context(), idA)
	if err != nil {
		t.Fatalf("Attach(%s): %v", idA, err)
	}
	release := make(chan struct{})
	closing := make(chan struct{}, 1)
	openRelease := onceFunc(release)
	h.mu.Lock()
	h.dnsRelease = release
	h.dnsClosing = closing
	h.mu.Unlock()
	done := detachAsync(m, idA)
	releaseOnCleanup(t, openRelease, done, "Detach")
	waitFor(t, closing, "DNS close start")
	// Later DNS forwarders must not block.
	h.mu.Lock()
	h.dnsRelease, h.dnsClosing = nil, nil
	h.mu.Unlock()
	linkB := awaitAttach(t, attachAsync(t.Context(), m, idB), idB, "Attach while the detach is pending")
	tapB := TapName(linkB.Index)
	if tapB == tapA {
		t.Fatalf("pending and new attachment share the tap %q", tapA)
	}
	h.mu.Lock()
	present := h.taps[tapA]
	h.mu.Unlock()
	if !present {
		t.Fatalf("the pending tap %q was deleted by the new attach", tapA)
	}
	openRelease()
	waitFor(t, done, "Detach")
}

// useRealRefresh makes the manager render the real ruleset from its DNS
// assignments with a fixed host routing table; every applied script is
// recorded and applyErr (when set) fails the application.
func useRealRefresh(m *Manager) (applied func() []string, setApplyErr func(error)) {
	var mu sync.Mutex
	var scripts []string
	var applyErr error
	m.hostRoutes = func(context.Context) ([]Route, []netip.Prefix, error) { return nil, nil, nil }
	m.applyRules = func(_ context.Context, rules string) error {
		mu.Lock()
		defer mu.Unlock()
		if applyErr != nil {
			return applyErr
		}
		scripts = append(scripts, rules)
		return nil
	}
	m.refresh = m.refreshPolicy
	return func() []string {
			mu.Lock()
			defer mu.Unlock()
			return append([]string(nil), scripts...)
		}, func(err error) {
			mu.Lock()
			defer mu.Unlock()
			applyErr = err
		}
}

func TestRefreshReappliesMissingTable(t *testing.T) {
	t.Parallel()
	m, h := newFakeManager(t)
	applied, _ := useRealRefresh(m)
	mustAttach(t, m, "sandbox-a")

	m.tableState = func(context.Context) (nftTableState, error) { return nftTableAbsent, nil }
	if err := m.Refresh(); err != nil {
		t.Fatal(err)
	}
	scripts := applied()
	if len(scripts) != 2 || scripts[0] != scripts[1] {
		t.Fatalf("expected the same ruleset to be applied twice, got %d applications", len(scripts))
	}
	log := h.log()
	if strings.Count(log, `"level":"ERROR","msg":"network policy table missing; reapplying","table":"ownsand","attached_sandboxes":1`) != 1 {
		t.Fatalf("expected one missing-table error, got %s", log)
	}
	if strings.Count(log, `"level":"INFO","msg":"network policy applied"`) != 2 {
		t.Fatalf("expected two successful application records, got %s", log)
	}
}

func TestRefreshSkipsPresentTable(t *testing.T) {
	t.Parallel()
	m, h := newFakeManager(t)
	applied, _ := useRealRefresh(m)
	probes := 0
	m.tableState = func(context.Context) (nftTableState, error) {
		probes++
		return nftTablePresent, nil
	}
	mustAttach(t, m, "sandbox-a")
	if probes != 0 {
		t.Fatalf("initial attach probed the table %d times", probes)
	}

	before := h.log()
	if err := m.Refresh(); err != nil {
		t.Fatal(err)
	}
	if probes != 1 || len(applied()) != 1 {
		t.Fatalf("got %d probes and %d applications, want one of each", probes, len(applied()))
	}
	if after := h.log(); after != before {
		t.Fatalf("refresh of a present table logged %s", strings.TrimPrefix(after, before))
	}
}

func TestRefreshDNSWhileAttached(t *testing.T) {
	t.Parallel()
	m, h := newFakeManager(t)
	applied, setApplyErr := useRealRefresh(m)
	first, second := startGatedUpstream(t), startGatedUpstream(t)
	first.open()
	second.open()
	dial := func(ctx context.Context, network, upstream string) (net.Conn, error) {
		var d net.Dialer
		switch upstream {
		case "192.0.2.53:53", "127.0.0.53:53":
			return d.DialContext(ctx, network, first.addr)
		case "192.0.2.54:53", "[fe80::53%eth-test]:53":
			return d.DialContext(ctx, network, second.addr)
		default:
			return nil, fmt.Errorf("unexpected upstream %s", upstream)
		}
	}
	m.startDNS = func(_ netip.AddrPort, upstream string, logger *slog.Logger) (dnsForwarder, error) {
		return startTestDNS(t, upstream, logger, dnsLimits{
			maxUDPQueries: DefaultDNSMaxUDPQueries, maxTCPConns: DefaultDNSMaxTCPConns,
			dialUDP: dial, dial: dial,
		}), nil
	}
	writeResolver := func(content string) {
		t.Helper()
		staged := m.resolvConf + ".new"
		if err := os.WriteFile(staged, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(staged, m.resolvConf); err != nil {
			t.Fatal(err)
		}
	}
	attach := func(id string) *DNSForwarder {
		t.Helper()
		mustAttach(t, m, id)
		t.Cleanup(func() { m.Detach(id) })
		return m.attached[id].dns.(*DNSForwarder)
	}
	checkQueries := func(up *gatedUpstream, forwarders ...*DNSForwarder) {
		t.Helper()
		udpBefore, tcpBefore := up.udpQueries.Load(), up.tcpConns.Load()
		for _, f := range forwarders {
			udp := dnsUDPQuery(t, f, "probe")
			buf := make([]byte, 16)
			n, err := udp.Read(buf)
			if err != nil || string(buf[:n]) != "ok:probe" {
				t.Fatalf("UDP response %q, error %v", buf[:n], err)
			}
			requireDNSAnswer(t, dnsTCPConn(t, f, "probe"), "probe")
		}
		if udp, tcp := up.udpQueries.Load()-udpBefore, up.tcpConns.Load()-tcpBefore; udp != int32(len(forwarders)) || tcp != udp {
			t.Fatalf("expected upstream got %d UDP queries and %d TCP connections, want %d of each", udp, tcp, len(forwarders))
		}
	}

	writeResolver("nameserver invalid\nnameserver 192.0.2.53\nnameserver 192.0.2.54\n")
	a, b := attach("sandbox-a"), attach("sandbox-b")
	checkQueries(first, a, b)
	before := applied()

	writeResolver("nameserver 192.0.2.54\nnameserver 192.0.2.53\n")
	m.poll(t.Context())
	checkQueries(second, a, b)
	if !slices.Equal(applied(), before) {
		t.Fatal("a DNS-only change reapplied the ruleset")
	}

	m.hostRoutes = func(context.Context) ([]Route, []netip.Prefix, error) {
		return nil, nil, errors.New("read routes failed")
	}
	writeResolver("nameserver 192.0.2.53\n")
	m.poll(t.Context())
	checkQueries(first, a, b)

	m.hostRoutes = func(context.Context) ([]Route, []netip.Prefix, error) { return nil, nil, nil }
	m.tableState = func(context.Context) (nftTableState, error) { return nftTableAbsent, nil }
	setApplyErr(errors.New("apply rules failed"))
	writeResolver("nameserver fe80::53%eth-test\n")
	m.poll(t.Context())
	checkQueries(second, a, b)
	if !slices.Equal(applied(), before) || m.rules != before[len(before)-1] {
		t.Fatal("route and apply failures changed the last successful ruleset")
	}
	if log := h.log(); !strings.Contains(log, "read routes failed") || !strings.Contains(log, "apply rules failed") {
		t.Fatalf("expected both policy errors in the log, got %s", log)
	}

	m.tableState = func(context.Context) (nftTableState, error) { return nftTablePresent, nil }
	setApplyErr(nil)
	writeResolver("nameserver invalid\n")
	m.poll(t.Context())
	checkQueries(second, a, b)
	if err := os.Remove(m.resolvConf); err != nil {
		t.Fatal(err)
	}
	m.poll(t.Context())
	checkQueries(second, a, b)
	fallback := attach("sandbox-fallback")
	if got := *fallback.upstream.Load(); got != "127.0.0.53:53" {
		t.Fatalf("startup fallback = %q", got)
	}
	checkQueries(first, fallback)
	checkQueries(second, a, b)

	writeResolver("nameserver 192.0.2.53\n")
	m.poll(t.Context())
	checkQueries(first, a, b, fallback)
}

func TestRefreshReappliesWhenTableProbeFails(t *testing.T) {
	t.Parallel()
	m, h := newFakeManager(t)
	applied, _ := useRealRefresh(m)
	mustAttach(t, m, "sandbox-a")

	m.tableState = func(context.Context) (nftTableState, error) {
		return nftTableUnknown, errors.New("operation not permitted")
	}
	if err := m.Refresh(); err != nil {
		t.Fatal(err)
	}
	scripts := applied()
	if len(scripts) != 2 || scripts[0] != scripts[1] {
		t.Fatalf("expected the same ruleset to be applied twice, got %d applications", len(scripts))
	}
	if log := h.log(); strings.Count(log, `"level":"WARN","msg":"network policy table check failed; reapplying","table":"ownsand","error":"operation not permitted"`) != 1 {
		t.Fatalf("expected one warning with the probe error, got %s", log)
	}
}

func TestRefreshRetriesFailedReapply(t *testing.T) {
	t.Parallel()
	m, _ := newFakeManager(t)
	applied, setApplyErr := useRealRefresh(m)
	mustAttach(t, m, "sandbox-a")
	before := m.rules
	probes := 0
	m.tableState = func(context.Context) (nftTableState, error) {
		probes++
		return nftTableAbsent, nil
	}

	applyErr := errors.New("apply failed")
	setApplyErr(applyErr)
	if err := m.Refresh(); !errors.Is(err, applyErr) {
		t.Fatalf("Refresh error = %v, want %v", err, applyErr)
	}
	if m.rules != before || len(applied()) != 1 {
		t.Fatal("failed reapplication changed the cached rules or recorded a new script")
	}

	setApplyErr(nil)
	if err := m.Refresh(); err != nil {
		t.Fatal(err)
	}
	scripts := applied()
	if probes != 2 || len(scripts) != 2 || scripts[1] != before {
		t.Fatalf("expected two probes and a successful reapplication, got %d probes and %d applications", probes, len(scripts))
	}
}

func TestTableStateMapsNftErrors(t *testing.T) {
	for _, tc := range []struct {
		name       string
		script     string
		raw        string // executable content written as is, without the argument guard
		state      nftTableState
		diagnostic string
	}{
		{name: "present", script: "exit 0", state: nftTablePresent},
		{name: "missing table", script: "echo 'Error: No such file or directory' >&2; exit 1", state: nftTableAbsent},
		{name: "missing executable", state: nftTableAbsent},
		{name: "start failure", raw: "#!/nonexistent/interpreter-ownsand-test\n", state: nftTableUnknown, diagnostic: "no such file or directory"},
		{name: "unknown", script: "echo 'operation not permitted' >&2; exit 1", state: nftTableUnknown, diagnostic: "operation not permitted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("PATH", dir)
			if tc.raw != "" {
				if err := os.WriteFile(filepath.Join(dir, "nft"), []byte(tc.raw), 0o755); err != nil {
					t.Fatal(err)
				}
			} else if tc.script != "" {
				script := "#!/bin/sh\n[ \"$*\" = 'list table inet ownsand' ] || exit 2\n" + tc.script + "\n"
				if err := os.WriteFile(filepath.Join(dir, "nft"), []byte(script), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			state, err := probeNftTable(t.Context())
			if state != tc.state || (tc.diagnostic == "" && err != nil) ||
				(tc.diagnostic != "" && (err == nil || !strings.Contains(err.Error(), tc.diagnostic))) {
				t.Fatalf("table probe = (%v, %v), want state %v and diagnostic %q", state, err, tc.state, tc.diagnostic)
			}
		})
	}
}

func dnsRuleLines(rules string) []string {
	var out []string
	for _, l := range strings.Split(rules, "\n") {
		if l = strings.TrimSpace(l); strings.Contains(l, "dport 53 accept") {
			out = append(out, l)
		}
	}
	return out
}

func dnsRulesFor(l Link) []string {
	tap := TapName(l.Index)
	return []string{
		`iifname "` + tap + `" ip saddr ` + l.Guest.String() + ` ip daddr ` + l.Gateway.String() + ` udp dport 53 accept`,
		`iifname "` + tap + `" ip saddr ` + l.Guest.String() + ` ip daddr ` + l.Gateway.String() + ` tcp dport 53 accept`,
	}
}

// sourceGuardLinesFor returns the forward chain rule that drops packets
// from the tap of l whose source is not its guest address.
func sourceGuardLinesFor(l Link) []string {
	return []string{`iifname "` + TapName(l.Index) + `" ip saddr != ` + l.Guest.String() + ` drop`}
}

// sourceGuardLines returns the per-tap source guard lines of a ruleset.
func sourceGuardLines(rules string) []string {
	var out []string
	for _, l := range strings.Split(rules, "\n") {
		if l = strings.TrimSpace(l); strings.Contains(l, " ip saddr != ") {
			out = append(out, l)
		}
	}
	return out
}

// Attach and Detach change only the DNS rules of their own tap, and a
// detached tap leaves no exception behind.
func TestAttachDetachChangeOnlyOwnDNSRules(t *testing.T) {
	t.Parallel()
	m, _ := newFakeManager(t)
	applied, _ := useRealRefresh(m)
	a := mustAttach(t, m, "sandbox-a")
	last := func() string {
		s := applied()
		if len(s) == 0 {
			t.Fatal("no ruleset applied")
		}
		return s[len(s)-1]
	}
	if got, want := dnsRuleLines(last()), dnsRulesFor(a); !slices.Equal(got, want) {
		t.Fatalf("after attach a: %q, want %q", got, want)
	}
	if got, want := sourceGuardLines(last()), sourceGuardLinesFor(a); !slices.Equal(got, want) {
		t.Fatalf("after attach a: source guards %q, want %q", got, want)
	}
	b := mustAttach(t, m, "sandbox-b")
	if got, want := dnsRuleLines(last()), append(dnsRulesFor(a), dnsRulesFor(b)...); !slices.Equal(got, want) {
		t.Fatalf("after attach b: %q, want %q", got, want)
	}
	if got, want := sourceGuardLines(last()), append(sourceGuardLinesFor(a), sourceGuardLinesFor(b)...); !slices.Equal(got, want) {
		t.Fatalf("after attach b: source guards %q, want %q", got, want)
	}
	m.Detach("sandbox-a")
	if got, want := dnsRuleLines(last()), dnsRulesFor(b); !slices.Equal(got, want) {
		t.Fatalf("after detach a: %q, want only the rules of b %q", got, want)
	}
	if got, want := sourceGuardLines(last()), sourceGuardLinesFor(b); !slices.Equal(got, want) {
		t.Fatalf("after detach a: source guards %q, want only the guard of b %q", got, want)
	}
	m.Detach("sandbox-b")
	if got := dnsRuleLines(last()); len(got) != 0 {
		t.Fatalf("after detach b: DNS rules remain: %q", got)
	}
	if got := sourceGuardLines(last()); len(got) != 0 {
		t.Fatalf("after detach b: source guards remain: %q", got)
	}
	// A reused tap name gets exactly its own gateway.
	c := mustAttach(t, m, "sandbox-c")
	if c.Index != a.Index {
		t.Fatalf("index = %d, want the reused %d", c.Index, a.Index)
	}
	if got, want := dnsRuleLines(last()), dnsRulesFor(c); !slices.Equal(got, want) {
		t.Fatalf("after reuse: %q, want %q", got, want)
	}
	if got, want := sourceGuardLines(last()), sourceGuardLinesFor(c); !slices.Equal(got, want) {
		t.Fatalf("after reuse: source guards %q, want %q", got, want)
	}
}

// A failed attach leaves no DNS exception: not when the policy refresh
// fails, and not when the DNS forwarder fails after the refresh applied it.
func TestFailedAttachLeavesNoDNSException(t *testing.T) {
	t.Parallel()
	m, h := newFakeManager(t)
	applied, setApplyErr := useRealRefresh(m)
	staged := func() int {
		m.mu.Lock()
		defer m.mu.Unlock()
		return len(m.gateways)
	}

	setApplyErr(errors.New("nft failed"))
	if _, _, err := m.Attach(t.Context(), "sandbox-a"); err == nil {
		t.Fatal("Attach succeeded with a failing ruleset application")
	}
	if n := staged(); n != 0 {
		t.Fatalf("%d staged assignments after a failed refresh", n)
	}
	setApplyErr(nil)

	h.mu.Lock()
	h.startDNSErr = errors.New("address already in use")
	h.mu.Unlock()
	if _, _, err := m.Attach(t.Context(), "sandbox-b"); err == nil {
		t.Fatal("Attach succeeded with a failing DNS start")
	}
	h.mu.Lock()
	h.startDNSErr = nil
	h.mu.Unlock()
	scripts := applied()
	if len(scripts) < 2 {
		t.Fatalf("want a ruleset with the exception and one without, got %d scripts", len(scripts))
	}
	if got := dnsRuleLines(scripts[0]); len(got) != 2 {
		t.Fatalf("first applied ruleset DNS rules = %q, want the two rules of the attaching tap", got)
	}
	if got := dnsRuleLines(scripts[len(scripts)-1]); len(got) != 0 {
		t.Fatalf("the ruleset after the failed attach keeps DNS rules: %q", got)
	}
	if n := staged(); n != 0 {
		t.Fatalf("%d staged assignments after a failed attach", n)
	}
}

// An attach whose own refresh fails after an independent refresh (the
// periodic poll or another attach) applied its staged DNS assignment still
// removes the DNS rules of its tap before it returns, and keeps the rules of
// the other taps.
func TestFailedAttachRemovesDNSRulesAppliedByIndependentRefresh(t *testing.T) {
	t.Parallel()
	m, _ := newFakeManager(t)
	applied, _ := useRealRefresh(m)
	seeded, _, err := m.Attach(t.Context(), "sandbox-a")
	if err != nil {
		t.Fatal(err)
	}

	var (
		mu          sync.Mutex
		routeReads  int
		wantRoutes  = errors.New("route read failed")
		routesRead  = make(chan struct{})
		releaseRead = make(chan struct{})
		attachReady = make(chan struct{})
	)
	openRelease := onceFunc(releaseRead)
	m.hostRoutes = func(context.Context) ([]Route, []netip.Prefix, error) {
		mu.Lock()
		routeReads++
		n := routeReads
		mu.Unlock()
		switch n {
		case 1:
			// The independent refresh holds the refresh lock and has read
			// its routes. It reads the assignments only after the attach
			// staged its own.
			close(routesRead)
			<-releaseRead
			return nil, nil, nil
		case 2:
			// The refresh of the failing attach.
			return nil, nil, wantRoutes
		default:
			return nil, nil, nil
		}
	}
	refresh := m.refresh
	m.refresh = func(ctx context.Context, mode refreshMode) error {
		select {
		case <-attachReady:
		default:
			// The attach staged its assignment and starts its refresh,
			// which waits for the independent refresh.
			close(attachReady)
		}
		return refresh(ctx, mode)
	}

	waitIndependent := startGatedWorker(t, openRelease, "independent refresh", m.Refresh)
	waitFor(t, routesRead, "the independent refresh to read the routes")

	waitAttach := startGatedWorker(t, openRelease, "Attach(sandbox-b)", func() error {
		_, _, err := m.Attach(t.Context(), "sandbox-b")
		return err
	})
	waitFor(t, attachReady, "the attach to stage its assignment")
	openRelease()

	if err := waitIndependent(); err != nil {
		t.Fatalf("independent refresh: %v", err)
	}
	if err := waitAttach(); !errors.Is(err, wantRoutes) {
		t.Fatalf("Attach error = %v, want the route read error", err)
	}

	scripts := applied()
	if len(scripts) != 3 {
		t.Fatalf("want 3 applied rulesets (seed, independent refresh, rollback), got %d", len(scripts))
	}
	if got := dnsRuleLines(scripts[1]); len(got) != 4 {
		t.Fatalf("independent refresh applied DNS rules %q, want the rules of both taps", got)
	}
	if got, want := dnsRuleLines(scripts[2]), dnsRulesFor(seeded); !slices.Equal(got, want) {
		t.Fatalf("DNS rules after the failed attach = %q, want only those of the seeded tap %q", got, want)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.gateways) != 1 || m.gateways[TapName(seeded.Index)].Tap == "" {
		t.Fatalf("staged assignments after the failed attach = %v, want only the seeded tap", m.gateways)
	}
}

// useIPRouteDump replaces the `ip` route dump for the test.
func useIPRouteDump(t *testing.T, dump func(context.Context) ([]byte, error)) {
	t.Helper()
	old := ipRouteDump
	ipRouteDump = dump
	t.Cleanup(func() { ipRouteDump = old })
}

// emptyHostRouteReaders returns readers that succeed with no data apart from
// the IPv4 route dump the test supplies, so the collection logic runs
// without procfs, the `ip` command or the host's interfaces.
func emptyHostRouteReaders(dump string) hostRouteReaders {
	return hostRouteReaders{
		ipv4Dump:          func(context.Context) ([]byte, error) { return []byte(dump), nil },
		ipv4RuleDump:      func(context.Context) ([]byte, error) { return nil, nil },
		ipv6Routes:        func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("")), nil },
		interfacePrefixes: func() ([]netip.Prefix, error) { return nil, nil },
	}
}

// The collection reads the routes of every IPv4 table, and the block set
// holds the prefix of a secondary table with its IPv4-mapped and NAT64 forms.
func TestCollectHostRoutesCollectsSecondaryTables(t *testing.T) {
	t.Parallel()
	routes, onLink, err := collectHostRoutes(t.Context(), emptyHostRouteReaders(ipRouteShowFixture))
	if err != nil {
		t.Fatal(err)
	}
	want := Route{Prefix: pfx("198.51.100.0/24"), Interface: "wg0", Table: "100"}
	if !slices.Contains(routes, want) {
		t.Fatalf("routes lack %v: %v", want, routes)
	}
	v4, v6 := Blocked(routes, onLink)
	if !has(v4, "198.51.100.0/24") || !has(v6, "::ffff:198.51.100.0/120") || !has(v6, "64:ff9b::c633:6400/120") {
		t.Fatal("block set lacks the prefix of the secondary table or its mapped and NAT64 forms")
	}
}

// A missing IPv6 route table is tolerated; every other read error of an
// ancillary source is returned unchanged.
func TestCollectHostRoutesAncillaryReaders(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("reader failed")
	tests := []struct {
		name    string
		mutate  func(*hostRouteReaders)
		wantErr error
	}{
		{
			name: "missing IPv6 table",
			mutate: func(r *hostRouteReaders) {
				r.ipv6Routes = func() (io.ReadCloser, error) {
					return nil, &fs.PathError{Op: "open", Path: "ipv6_route", Err: os.ErrNotExist}
				}
			},
		},
		{
			name: "IPv6 table open error",
			mutate: func(r *hostRouteReaders) {
				r.ipv6Routes = func() (io.ReadCloser, error) { return nil, sentinel }
			},
			wantErr: sentinel,
		},
		{
			name: "IPv6 table read error",
			mutate: func(r *hostRouteReaders) {
				r.ipv6Routes = func() (io.ReadCloser, error) { return io.NopCloser(iotest.ErrReader(sentinel)), nil }
			},
			wantErr: sentinel,
		},
		{
			name: "interface prefixes error",
			mutate: func(r *hostRouteReaders) {
				r.interfacePrefixes = func() ([]netip.Prefix, error) { return nil, sentinel }
			},
			wantErr: sentinel,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			readers := emptyHostRouteReaders(ipRouteShowFixture)
			tt.mutate(&readers)
			routes, onLink, err := collectHostRoutes(t.Context(), readers)
			if tt.wantErr == nil {
				if err != nil || len(routes) == 0 {
					t.Fatalf("collectHostRoutes = %v, %v, want the IPv4 routes and no error", routes, err)
				}
				return
			}
			if !errors.Is(err, tt.wantErr) || routes != nil || onLink != nil {
				t.Fatalf("collectHostRoutes = %v, %v, %v, want no result and %v", routes, onLink, err, tt.wantErr)
			}
		})
	}
}

// The IPv4 route dump error is returned and no routes are reported.
func TestCollectHostRoutesDumpError(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("ip failed")
	readers := emptyHostRouteReaders("")
	readers.ipv4Dump = func(context.Context) ([]byte, error) { return nil, sentinel }
	if routes, _, err := collectHostRoutes(t.Context(), readers); !errors.Is(err, sentinel) || routes != nil {
		t.Fatalf("collectHostRoutes = %v, %v, want the dump error", routes, err)
	}
}

// A failing route dump is an error of HostRoutes, not an empty route list.
func TestHostRoutesDumpFailure(t *testing.T) { //nolint:paralleltest // Not parallel: replaces ipRouteDump.
	useIPRouteDump(t, func(context.Context) ([]byte, error) { return nil, errors.New("ip failed") })
	if routes, _, err := HostRoutes(); err == nil || routes != nil {
		t.Fatalf("HostRoutes = %v, %v: want an error", routes, err)
	}
}

// The real route dump fails when the `ip` command exits with an error
// (an `ip` shim on PATH stands in for a host whose route dump fails).
func TestIPRouteDumpCommandFailure(t *testing.T) {
	dir := t.TempDir()
	shim := filepath.Join(dir, "ip")
	if err := os.WriteFile(shim, []byte("#!/bin/sh\necho 'RTNETLINK answers: Operation not supported' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	_, err := ipRouteDump(t.Context())
	if err == nil || !strings.Contains(err.Error(), "Operation not supported") {
		t.Fatalf("ipRouteDump error = %v, want the exit error with the stderr text", err)
	}
	if _, _, err := HostRoutes(); err == nil {
		t.Fatal("HostRoutes succeeded with a failing ip command")
	}
}

// An unparsable IPv6 record fails the refresh and keeps the last applied
// policy; a later valid read publishes the new routes.
func TestRefreshKeepsRulesWhenIPv6RouteRecordIsUnparsable(t *testing.T) {
	t.Parallel()
	m, _ := newFakeManager(t)
	applied, _ := useRealRefresh(m)
	record := func(dst string) string {
		return dst + " 40 00000000000000000000000000000000 00 00000000000000000000000000000000 00000100 00000001 00000000 00000001 eth0\n"
	}
	table := record("20010db8000100000000000000000000")
	m.hostRoutes = func(ctx context.Context) ([]Route, []netip.Prefix, error) {
		readers := emptyHostRouteReaders("")
		readers.ipv6Routes = func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(table)), nil }
		return collectHostRoutes(ctx, readers)
	}
	if err := m.Refresh(); err != nil {
		t.Fatal(err)
	}
	before := m.rules
	if !strings.Contains(before, "2001:db8:1::/64") {
		t.Fatal("the first refresh did not block the IPv6 route")
	}
	table = record("20010db8000200000000000000000000") + "20010db8000100000000000000000000 40\n"
	if err := m.Refresh(); err == nil || !strings.Contains(err.Error(), "ipv6 route") {
		t.Fatalf("Refresh error = %v, want the IPv6 route error", err)
	}
	if len(applied()) != 1 || m.rules != before {
		t.Fatal("an unparsable IPv6 record changed the applied rules")
	}
	table = record("20010db8000200000000000000000000")
	if err := m.Refresh(); err != nil {
		t.Fatal(err)
	}
	if len(applied()) != 2 || !strings.Contains(m.rules, "2001:db8:2::/64") || strings.Contains(m.rules, "2001:db8:1::/64") {
		t.Fatal("a later valid read did not publish the new routes")
	}
}

// Refresh returns the route error and keeps the last applied rules.
func TestRefreshKeepsRulesWhenRouteDumpFails(t *testing.T) { //nolint:paralleltest // Not parallel: replaces ipRouteDump.
	m, h := newFakeManager(t)
	applied, _ := useRealRefresh(m)
	if err := m.Refresh(); err != nil {
		t.Fatal(err)
	}
	if len(applied()) != 1 {
		t.Fatalf("%d scripts after the first refresh", len(applied()))
	}
	before := m.rules
	useIPRouteDump(t, func(context.Context) ([]byte, error) { return nil, errors.New("ip failed") })
	m.hostRoutes = hostRoutes
	if err := m.Refresh(); err == nil || !strings.Contains(err.Error(), "ip failed") {
		t.Fatalf("Refresh error = %v, want the route dump error", err)
	}
	if len(applied()) != 1 || m.rules != before {
		t.Fatal("a failed route dump changed the applied rules")
	}
	// The periodic refresh logs the failure.
	m.interval = time.Millisecond
	m.refresh = m.refreshPolicy
	m.mu.Lock()
	m.attached["s"] = &attachment{}
	m.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	// Stop the worker before useIPRouteDump restores the shared hook.
	t.Cleanup(func() {
		cancel()
		<-done
	})
	go func() { m.Run(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(h.log(), "network policy refresh failed") {
		if time.Now().After(deadline) {
			t.Fatal("no error log for the failed refresh")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestRefreshKeepsRulesWhenIPRuleDumpFails(t *testing.T) {
	m, h := newFakeManager(t)
	applied, _ := useRealRefresh(m)
	m.hostRoutes = func(ctx context.Context) ([]Route, []netip.Prefix, error) {
		readers := emptyHostRouteReaders("")
		readers.ipv4Dump = ipRouteDump
		readers.ipv4RuleDump = ipRuleDump
		return collectHostRoutes(ctx, readers)
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	ruleDump := filepath.Join(dir, "rules")
	t.Setenv("TEST_RULE_DUMP", ruleDump)
	writeRefreshShim(t, dir, "ip", `
case "$*" in
  "-4 -o route show table all") printf '%s\n' 'default dev tunnel0 table 100' ;;
  "-4 -o rule show")
    if [ ! -f "$TEST_RULE_DUMP" ]; then
      echo 'rule inventory unavailable' >&2
      exit 1
    fi
    /bin/cat "$TEST_RULE_DUMP" ;;
  *) exit 2 ;;
esac
`)
	if err := os.WriteFile(ruleDump, []byte("100: from all to 198.51.100.0/24 lookup 100\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(); err != nil {
		t.Fatal(err)
	}
	before := m.rules
	for _, prefix := range []string{"198.51.100.0/24", "::ffff:198.51.100.0/120", "64:ff9b::c633:6400/120"} {
		if !strings.Contains(before, prefix) {
			t.Errorf("initial rules lack %s", prefix)
		}
	}
	if err := os.WriteFile(ruleDump, []byte("100: from all to invalid lookup 100\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(); err == nil || !strings.Contains(err.Error(), "ip rule") {
		t.Fatalf("Refresh error = %v, want a rule parse error", err)
	}
	if err := os.Remove(ruleDump); err != nil {
		t.Fatal(err)
	}
	m.interval = time.Millisecond
	m.refresh = m.refreshPolicy
	m.attached["s"] = &attachment{}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	t.Cleanup(func() {
		cancel()
		<-done
	})
	go func() {
		m.Run(ctx)
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		logs := h.log()
		if strings.Contains(logs, "network policy refresh failed") && strings.Contains(logs, "rule inventory unavailable") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no rule dump diagnostic in the refresh log: %s", logs)
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	if len(applied()) != 1 || m.rules != before {
		t.Fatal("a failed rule dump changed the applied rules")
	}
}

func TestPeriodicRefreshKeepsRulesWhenInterfaceAddressesFail(t *testing.T) {
	t.Parallel()
	m, h := newFakeManager(t)
	applied, _ := useRealRefresh(m)
	ifaces := []net.Interface{{Name: "lan0"}}
	addressUnavailable := false
	ip := net.IPv4(198, 51, 100, 7)
	m.hostRoutes = func(context.Context) ([]Route, []netip.Prefix, error) {
		prefixes, err := collectInterfacePrefixes(ifaces, func(*net.Interface) ([]net.Addr, error) {
			if addressUnavailable {
				return nil, errors.New("address lookup failed")
			}
			return []net.Addr{&net.IPNet{IP: ip, Mask: net.CIDRMask(24, 32)}}, nil
		}, nil)
		return nil, prefixes, err
	}
	mustAttach(t, m, "sandbox-a")
	if scripts := applied(); len(scripts) != 1 || !strings.Contains(scripts[0], "198.51.100.0/24") {
		t.Fatal("attach did not apply the initial interface prefix")
	}

	addressUnavailable = true
	m.poll(t.Context())
	if len(applied()) != 1 {
		t.Fatal("a failed address read triggered a ruleset apply")
	}
	log := h.log()
	if !strings.Contains(log, "network policy refresh failed") || !strings.Contains(log, `interface \"lan0\": address lookup failed`) {
		t.Fatalf("missing periodic refresh diagnostic in %s", log)
	}

	addressUnavailable = false
	ip = net.IPv4(203, 0, 113, 7)
	m.poll(t.Context())
	if scripts := applied(); len(scripts) != 2 || !strings.Contains(scripts[1], "203.0.113.0/24") || strings.Contains(scripts[1], "198.51.100.0/24") {
		t.Fatal("the next successful poll did not replace the interface prefix")
	}
}

// fakeCleanupHost drives cleanupHost without root: taps lists the sandbox
// tap devices, failures maps a command line to its error, and absent names
// the taps that no longer exist after a failed deletion.
type fakeCleanupHost struct {
	taps     []string
	listErr  error
	failures map[string]error
	absent   map[string]bool
	cmds     []string
}

func (f *fakeCleanupHost) ops() hostCleanupOps {
	return hostCleanupOps{
		listTaps: func() ([]string, error) { return f.taps, f.listErr },
		run: func(_ context.Context, name string, args ...string) error {
			line := name + " " + strings.Join(args, " ")
			f.cmds = append(f.cmds, line)
			return f.failures[line]
		},
		tapExists: func(tap string) bool { return !f.absent[tap] },
	}
}

func discardLogger() *slog.Logger { return slog.New(slog.NewJSONHandler(io.Discard, nil)) }

// Manager.CleanupHost refuses while a sandbox is attached, deletes the tap
// devices and the table through the manager's host operations once no
// sandbox is attached (the device removal), and forgets the applied
// ruleset, so that the next Attach applies the table again.
func TestManagerCleanupHost(t *testing.T) {
	t.Parallel()
	m, h := newFakeManager(t)
	applied, _ := useRealRefresh(m)
	mustAttach(t, m, "sandbox-a")
	if n := len(applied()); n != 1 {
		t.Fatalf("rulesets applied by the attach = %d, want 1", n)
	}
	h.mu.Lock()
	before := len(h.cmds)
	h.mu.Unlock()
	if err := m.CleanupHost(); !errors.Is(err, errAttached) {
		t.Fatalf("CleanupHost with an attached sandbox = %v, want errAttached", err)
	}
	h.mu.Lock()
	if len(h.cmds) != before {
		t.Fatalf("CleanupHost with an attached sandbox ran %q", h.cmds[before:])
	}
	// A stale tap of an earlier process that the manager does not track.
	h.taps["osb-00000000009"] = true
	h.mu.Unlock()
	m.Detach("sandbox-a")
	h.mu.Lock()
	before = len(h.cmds)
	h.mu.Unlock()
	if err := m.CleanupHost(); err != nil {
		t.Fatalf("CleanupHost: %v", err)
	}
	h.mu.Lock()
	got := append([]string(nil), h.cmds[before:]...)
	left := len(h.taps)
	h.mu.Unlock()
	want := []string{"ip link del osb-00000000009", "nft delete table inet ownsand"}
	if !slices.Equal(got, want) {
		t.Fatalf("CleanupHost commands %q, want %q", got, want)
	}
	if left != 0 {
		t.Fatalf("%d tap devices left after CleanupHost", left)
	}
	// The table is gone, so the next attach applies the same ruleset again.
	n := len(applied())
	mustAttach(t, m, "sandbox-b")
	if got := len(applied()); got != n+1 {
		t.Fatalf("rulesets applied by the attach after CleanupHost = %d, want 1", got-n)
	}
}

func TestManagerDelayedPollAfterCleanupHost(t *testing.T) {
	t.Parallel()
	m, h := newFakeManager(t)
	var reads int
	var tablePresent bool
	m.hostRoutes = func(context.Context) ([]Route, []netip.Prefix, error) {
		reads++
		return nil, nil, nil
	}
	m.applyRules = func(context.Context, string) error {
		tablePresent = true
		return nil
	}
	m.run = func(ctx context.Context, name string, args ...string) error {
		if name == "nft" && slices.Equal(args, []string{"delete", "table", "inet", TableName}) {
			tablePresent = false
		}
		return h.run(ctx, name, args...)
	}

	selected := make(chan struct{})
	release := make(chan struct{})
	openRelease := onceFunc(release)
	m.refresh = func(ctx context.Context, mode refreshMode) error {
		if mode == refreshPeriodic {
			close(selected)
			<-release
		}
		return m.refreshPolicy(ctx, mode)
	}
	mustAttach(t, m, "sandbox-a")
	if !tablePresent {
		t.Fatal("the initial attach did not install the table")
	}
	waitPoll := startGatedWorker(t, openRelease, "poll after CleanupHost", func() error {
		m.poll(t.Context())
		return nil
	})
	waitFor(t, selected, "the tick before entering the serialized refresh")

	m.Detach("sandbox-a")
	if err := m.CleanupHost(); err != nil {
		t.Fatalf("CleanupHost: %v", err)
	}
	before := reads
	openRelease()
	if err := waitPoll(); err != nil {
		t.Fatal(err)
	}
	if reads != before || tablePresent || m.rules != "" {
		t.Fatalf("after the delayed tick: route reads = %d, table present = %t, rules cached = %t; want no reads, no table and no cache", reads-before, tablePresent, m.rules != "")
	}
}

// A periodic refresh that reads the host routes while the device removal
// runs CleanupHost applies nothing, so the table that the clean-up deleted
// stays deleted.
func TestManagerRefreshInFlightDuringCleanupHost(t *testing.T) {
	t.Parallel()
	m, _ := newFakeManager(t)
	applied, _ := useRealRefresh(m)
	mustAttach(t, m, "sandbox-a")
	// Bypass the serialized refresh during detach so teardown can finish
	// while the periodic route read is paused.
	m.refresh = func(ctx context.Context, mode refreshMode) error {
		if mode == refreshDirect {
			return nil
		}
		return m.refreshPolicy(ctx, mode)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	openRelease := onceFunc(release)
	m.hostRoutes = func(context.Context) ([]Route, []netip.Prefix, error) {
		close(entered)
		<-release
		return nil, nil, nil
	}
	waitRefresh := startGatedWorker(t, openRelease, "poll during CleanupHost", func() error {
		m.poll(t.Context())
		return nil
	})
	waitFor(t, entered, "the route read before CleanupHost")
	m.Detach("sandbox-a")
	waitCleanup := startGatedWorker(t, openRelease, "CleanupHost while Refresh is paused", m.CleanupHost)
	if err := waitCleanup(); err != nil {
		t.Fatalf("CleanupHost: %v", err)
	}
	n := len(applied())
	openRelease()
	if err := waitRefresh(); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if got := len(applied()); got != n {
		t.Fatalf("the refresh in flight applied %d rulesets after CleanupHost, want 0", got-n)
	}
	m.mu.Lock()
	rules := m.rules
	m.mu.Unlock()
	if rules != "" {
		t.Fatal("the refresh in flight recorded a ruleset after CleanupHost")
	}
}

// Two concurrent refreshes run one after the other: the second does not
// read the routes before the first finished, so the older route snapshot
// cannot be applied after the newer one.
func TestManagerRefreshSerializesRouteSnapshots(t *testing.T) {
	t.Parallel()
	m, _ := newFakeManager(t)
	applied, _ := useRealRefresh(m)
	first := []netip.Prefix{netip.MustParsePrefix("10.1.0.0/16")}
	second := []netip.Prefix{netip.MustParsePrefix("10.2.0.0/16")}
	var reads atomic.Int32
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	secondEntered := make(chan struct{})
	secondContended := make(chan struct{})
	openRelease := onceFunc(releaseFirst)
	m.beforeRefreshLock = func() {
		select {
		case <-firstEntered:
		default:
			return
		}
		// Check contention inside Refresh while the first route read is held.
		// If the gate is free, let the second refresh proceed to the route read.
		select {
		case m.refreshGate <- struct{}{}:
			<-m.refreshGate
			return
		default:
		}
		close(secondContended)
	}
	m.hostRoutes = func(context.Context) ([]Route, []netip.Prefix, error) {
		switch reads.Add(1) {
		case 1:
			close(firstEntered)
			<-releaseFirst
			return nil, first, nil
		default:
			close(secondEntered)
			return nil, second, nil
		}
	}
	waitFirst := startGatedWorker(t, openRelease, "first Refresh", m.Refresh)
	waitFor(t, firstEntered, "the first route read")
	waitSecond := startGatedWorker(t, openRelease, "second Refresh", m.Refresh)
	select {
	case <-secondEntered:
		t.Fatal("the second refresh read the routes while the first was in flight")
	case <-secondContended:
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for the second refresh to reach the lock")
	}
	openRelease()
	if err := waitFirst(); err != nil {
		t.Fatalf("first Refresh: %v", err)
	}
	if err := waitSecond(); err != nil {
		t.Fatalf("second Refresh: %v", err)
	}
	v4, v6 := Blocked(nil, second)
	want := Ruleset(v4, v6, nil)
	m.mu.Lock()
	got := m.rules
	m.mu.Unlock()
	if got != want {
		t.Fatalf("cached rules are not the ruleset of the second route snapshot:\n%s", got)
	}
	scripts := applied()
	if len(scripts) != 2 || scripts[len(scripts)-1] != want {
		t.Fatalf("applied %d scripts, the last one is not the second snapshot", len(scripts))
	}
}

// Every tap and the table are deleted, and the clean-up reports no error.
func TestCleanupHostDeletesEverything(t *testing.T) {
	t.Parallel()
	f := &fakeCleanupHost{taps: []string{"osb-00000000001", "osb-00000000002"}}
	if err := cleanupHost(discardLogger(), f.ops()); err != nil {
		t.Fatalf("cleanupHost: %v", err)
	}
	want := []string{"ip link del osb-00000000001", "ip link del osb-00000000002", "nft delete table inet ownsand"}
	if !slices.Equal(f.cmds, want) {
		t.Fatalf("commands %q, want %q", f.cmds, want)
	}
}

// A failed tap deletion does not stop the other taps or the table; the error
// names each failed resource.
func TestCleanupHostReportsFailuresAndAttemptsEverything(t *testing.T) {
	t.Parallel()
	f := &fakeCleanupHost{
		taps: []string{"osb-00000000001", "osb-00000000002"},
		failures: map[string]error{
			"ip link del osb-00000000001":   errors.New("operation not permitted"),
			"nft delete table inet ownsand": errors.New("nft: operation not permitted"),
		},
	}
	err := cleanupHost(discardLogger(), f.ops())
	if err == nil {
		t.Fatal("cleanupHost reported no error")
	}
	for _, want := range []string{"delete tap device osb-00000000001", "delete nftables table inet ownsand"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not name %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "osb-00000000002") {
		t.Fatalf("error %q names a tap that was deleted", err)
	}
	if len(f.cmds) != 3 {
		t.Fatalf("commands %q: every resource must be attempted", f.cmds)
	}
}

// A resource that is already absent counts as cleaned: a tap that vanished
// during the deletion, and a table that nft reports as missing.
func TestCleanupHostAbsentResourcesAreClean(t *testing.T) {
	t.Parallel()
	for _, tableErr := range []error{
		&commandError{command: "nft delete table inet ownsand", exited: true, stderr: "Error: Could not process rule: No such file or directory"},
		&commandError{command: "nft delete table inet ownsand", err: &exec.Error{Name: "nft", Err: exec.ErrNotFound}},
		&commandError{command: "nft delete table inet ownsand", exited: true, stderr: "table does not exist"},
	} {
		f := &fakeCleanupHost{
			taps: []string{"osb-00000000001"},
			failures: map[string]error{
				"ip link del osb-00000000001":   errors.New("Cannot find device"),
				"nft delete table inet ownsand": tableErr,
			},
			absent: map[string]bool{"osb-00000000001": true},
		}
		if err := cleanupHost(discardLogger(), f.ops()); err != nil {
			t.Fatalf("table error %q: cleanupHost: %v", tableErr, err)
		}
	}
}

// A failed interface listing is reported, and the table is still deleted.
func TestCleanupHostListFailure(t *testing.T) {
	t.Parallel()
	f := &fakeCleanupHost{listErr: errors.New("netlink failed")}
	err := cleanupHost(discardLogger(), f.ops())
	if err == nil || !strings.Contains(err.Error(), "list tap devices") {
		t.Fatalf("error %v", err)
	}
	if !slices.Equal(f.cmds, []string{"nft delete table inet ownsand"}) {
		t.Fatalf("commands %q", f.cmds)
	}
}

// A command that hangs fails only its own resource at its deadline: the
// clean-up still attempts the next tap and the table, and the error names the
// timed-out tap with the deadline error. A deadline never counts as "already
// absent", even when the tap is gone afterwards.
func TestCleanupHostBoundsEachCommand(t *testing.T) {
	t.Parallel()
	var cmds []string
	ops := hostCleanupOps{
		listTaps: func() ([]string, error) { return []string{"osb-00000000001", "osb-00000000002"}, nil },
		run: func(ctx context.Context, name string, args ...string) error {
			line := name + " " + strings.Join(args, " ")
			cmds = append(cmds, line)
			if line == "ip link del osb-00000000001" {
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		},
		tapExists: func(string) bool { return false },
		timeout:   20 * time.Millisecond,
	}
	err := cleanupHost(discardLogger(), ops)
	if err == nil {
		t.Fatal("cleanupHost reported no error for the timed-out tap")
	}
	if !strings.Contains(err.Error(), "delete tap device osb-00000000001") || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error %q does not name the timed-out tap with the deadline error", err)
	}
	if strings.Contains(err.Error(), "osb-00000000002") {
		t.Fatalf("error %q names a tap that was deleted", err)
	}
	want := []string{"ip link del osb-00000000001", "ip link del osb-00000000002", "nft delete table inet ownsand"}
	if !slices.Equal(cmds, want) {
		t.Fatalf("commands %q, want %q: later resources must be attempted", cmds, want)
	}
}

// A table deletion that hangs fails with the deadline error and does not
// count as an absent table.
func TestCleanupHostTableTimeout(t *testing.T) {
	t.Parallel()
	ops := hostCleanupOps{
		listTaps: func() ([]string, error) { return nil, nil },
		run: func(ctx context.Context, _ string, _ ...string) error {
			<-ctx.Done()
			// The diagnostic matches the "absent" patterns on purpose.
			return fmt.Errorf("deadline: %w", errors.Join(ctx.Err(), &commandError{exited: true, stderr: "table does not exist"}))
		},
		tapExists: func(string) bool { return true },
		timeout:   20 * time.Millisecond,
	}
	err := cleanupHost(discardLogger(), ops)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "delete nftables table inet ownsand") {
		t.Fatalf("error %v", err)
	}
}

// A retry after a partial failure succeeds once the remaining resource is
// removable.
func TestCleanupHostRetryAfterPartialFailure(t *testing.T) {
	t.Parallel()
	f := &fakeCleanupHost{
		taps:     []string{"osb-00000000001"},
		failures: map[string]error{"ip link del osb-00000000001": errors.New("operation not permitted")},
	}
	if err := cleanupHost(discardLogger(), f.ops()); err == nil {
		t.Fatal("first attempt reported no error")
	}
	f.failures = nil
	f.cmds = nil
	if err := cleanupHost(discardLogger(), f.ops()); err != nil {
		t.Fatalf("retry: %v", err)
	}
}

// A start failure of nft (here a script whose interpreter is missing, which
// os/exec reports as "no such file or directory") is not an absent table:
// the clean-up reports it, while a missing-table diagnostic of a running nft
// and a missing nft executable still count as clean.
func TestCleanupHostReportsNftStartFailure(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string // executable content of nft; empty means no nft
		wantErr bool
	}{
		{name: "missing executable"},
		{name: "missing table diagnostic", content: "#!/bin/sh\necho 'Error: No such file or directory' >&2\nexit 1\n"},
		{name: "start failure", content: "#!/nonexistent/interpreter-ownsand-test\n", wantErr: true},
		{name: "other failure", content: "#!/bin/sh\necho 'operation not permitted' >&2\nexit 1\n", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("PATH", dir)
			if tc.content != "" {
				if err := os.WriteFile(filepath.Join(dir, "nft"), []byte(tc.content), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			ops := hostCleanupOps{
				listTaps:  func() ([]string, error) { return nil, nil },
				run:       run,
				tapExists: func(string) bool { return true },
			}
			err := cleanupHost(discardLogger(), ops)
			if tc.wantErr != (err != nil) {
				t.Fatalf("cleanupHost error = %v, want error: %v", err, tc.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), "delete nftables table inet ownsand") {
				t.Fatalf("error %q does not name the table", err)
			}
		})
	}
}
