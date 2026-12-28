// SPDX-License-Identifier: FSL-1.1-ALv2

package netpolicy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const ipv4HostDrop = `meta nfproto ipv4 iifname != "osb-*" oifname != "osb-*" drop`

type fakeForwarding struct {
	events []string
	values map[string]int
	fail   string
	err    error
	rules  string
}

func (f *fakeForwarding) checkEvents(t *testing.T, want ...string) {
	t.Helper()
	if !slices.Equal(f.events, want) {
		t.Fatalf("forwarding events = %q, want %q", f.events, want)
	}
	f.events = nil
}

func useFakeForwarding(t *testing.T, m *Manager, global int) *fakeForwarding {
	t.Helper()
	useRealRefresh(m)
	f := &fakeForwarding{
		values: map[string]int{ipv4Forwarding: global, allAcceptRedirects: 0, defaultForwarding: 1,
			interfaceForwarding("eth0"): 1, interfaceForwarding("eth1"): 0},
		err: errors.New("forwarding operation failed"),
	}
	m.forwarding.readSysctl = func(name string) (int, error) {
		return f.values[name], nil
	}
	m.forwarding.writeSysctl = func(name string, value int) error {
		event := fmt.Sprintf("%s=%d", name, value)
		f.events = append(f.events, event)
		if f.fail == event {
			return f.err
		}
		if name == ipv4Forwarding {
			info, err := os.Stat(m.forwarding.marker)
			if err != nil || info.Mode().Perm() != 0o600 {
				return fmt.Errorf("missing or non-private marker before forwarding write: %v", err)
			}
			if value == 1 && !strings.Contains(f.rules, ipv4HostDrop) {
				return errors.New("forwarding enabled before guard was applied")
			}
			if f.values[name] != value {
				// Linux resets these settings when ip_forward changes.
				f.values[allAcceptRedirects] = 1 - value
				f.values[defaultForwarding] = value
				f.values[interfaceForwarding("eth0")] = value
				f.values[interfaceForwarding("eth1")] = value
			}
		}
		f.values[name] = value
		return nil
	}
	m.forwarding.interfaces = func() ([]string, error) { return []string{"eth0", "eth1"}, nil }
	m.forwarding.bridges = func() ([]string, error) { return []string{"br0"}, nil }
	m.applyRules = func(_ context.Context, rules string) error {
		event := "apply policy"
		if strings.Contains(rules, ipv4HostDrop) {
			event = "apply guard"
		}
		f.events = append(f.events, event)
		if f.fail == event {
			return f.err
		}
		f.rules = rules
		return nil
	}
	return f
}

func assertForwardingMarkerAbsent(t *testing.T, m *Manager) {
	t.Helper()
	if _, err := os.Stat(m.forwarding.marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marker still present or unavailable: %v", err)
	}
}

func TestOwnedForwardingLifecycle(t *testing.T) {
	t.Parallel()
	m, _ := newFakeManager(t)
	f := useFakeForwarding(t, m, 0)
	link := mustAttach(t, m, "a")
	f.checkEvents(t, "apply guard", "ip_forward=1")
	snapshot, err := m.forwarding.load()
	if err != nil || snapshot == nil || !snapshot.valid() || *snapshot.AcceptRedirects != 0 ||
		*snapshot.DefaultForwarding != 1 || !slices.Equal(snapshot.ForwardingInterfaces, []string{"eth0"}) {
		t.Fatalf("snapshot = %+v, err = %v", snapshot, err)
	}
	previous := -1
	for _, rule := range []string{`oifname "osb-*" drop`, `meta nfproto ipv4 iifname "eth0" accept`,
		`meta nfproto ipv4 iifname "br0" oifname "br0" accept`, ipv4HostDrop} {
		i := strings.Index(f.rules, rule)
		if i <= previous {
			t.Fatalf("rule %q missing or out of order in applied ruleset:\n%s", rule, f.rules)
		}
		previous = i
	}

	mustAttach(t, m, "b")
	f.checkEvents(t, "apply guard", "ip_forward=1")
	if err := m.HoldLink("a", link.Index); err != nil {
		t.Fatal(err)
	}
	m.Detach("b")
	f.checkEvents(t, "apply guard")
	m.Detach("a")
	f.checkEvents(t, "ip_forward=0", "conf/all/accept_redirects=0", "conf/default/forwarding=1", "conf/eth0/forwarding=1", "apply policy")
	assertForwardingMarkerAbsent(t, m)
	if f.values[ipv4Forwarding] != 0 || f.values[interfaceForwarding("eth0")] != 1 ||
		f.values[interfaceForwarding("eth1")] != 0 || f.values[allAcceptRedirects] != 0 || f.values[defaultForwarding] != 1 {
		t.Fatalf("settings after last detach = %v", f.values)
	}
}

func TestHostOwnedForwarding(t *testing.T) {
	t.Parallel()
	m, _ := newFakeManager(t)
	f := useFakeForwarding(t, m, 1)
	mustAttach(t, m, "a")
	m.Detach("a")
	f.checkEvents(t, "apply policy", "apply policy")
	assertForwardingMarkerAbsent(t, m)
	if f.values[ipv4Forwarding] != 1 {
		t.Fatal("host-owned forwarding was changed")
	}
}

func TestForwardingReadFailureStopsAttach(t *testing.T) {
	t.Parallel()
	m, h := newFakeManager(t)
	f := useFakeForwarding(t, m, 0)
	m.forwarding.readSysctl = func(string) (int, error) { return 0, f.err }
	if _, _, err := m.Attach(t.Context(), "a"); !errors.Is(err, f.err) {
		t.Fatalf("Attach = %v, want sysctl read failure", err)
	}
	f.checkEvents(t)
	assertForwardingMarkerAbsent(t, m)
	if len(h.cmds) != 0 || len(m.used) != 0 || m.attaching != 0 {
		t.Fatalf("failed read left host commands or reservations: %v, %v, %d", h.cmds, m.used, m.attaching)
	}
}

func TestForwardingRollbackAfterFailedOnlyAttach(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"apply guard", "ip_forward=1", "start DNS"} {
		t.Run(failure, func(t *testing.T) {
			m, h := newFakeManager(t)
			f := useFakeForwarding(t, m, 0)
			f.fail = failure
			if failure == "start DNS" {
				h.startDNSErr = f.err
			}
			if _, _, err := m.Attach(t.Context(), "a"); !errors.Is(err, f.err) {
				t.Fatalf("Attach = %v, want setup failure", err)
			}
			want := []string{"apply guard"}
			if failure != "apply guard" {
				want = append(want, "ip_forward=1")
			}
			want = append(want, "ip_forward=0", "conf/all/accept_redirects=0", "conf/default/forwarding=1", "conf/eth0/forwarding=1", "apply policy")
			f.checkEvents(t, want...)
			assertForwardingMarkerAbsent(t, m)
		})
	}
}

func TestAttachingSandboxKeepsForwarding(t *testing.T) {
	t.Parallel()
	m, h := newFakeManager(t)
	f := useFakeForwarding(t, m, 0)
	mustAttach(t, m, "a")
	f.checkEvents(t, "apply guard", "ip_forward=1")
	started := make(chan struct{})
	release := make(chan struct{})
	openRelease := onceFunc(release)
	t.Cleanup(openRelease)
	m.run = func(ctx context.Context, name string, args ...string) error {
		if slices.Equal(args, []string{"tuntap", "add", "dev", TapName(2), "mode", "tap"}) {
			close(started)
			<-release
		}
		return h.run(ctx, name, args...)
	}
	result := attachAsync(t.Context(), m, "b")
	waitFor(t, started, "second tap setup to block")
	m.Detach("a")
	f.checkEvents(t, "apply guard")
	if err := m.CleanupHost(); !errors.Is(err, errAttached) {
		t.Fatalf("CleanupHost during attach = %v, want errAttached", err)
	}
	openRelease()
	if result := <-result; result.err != nil {
		t.Fatal(result.err)
	}
	f.checkEvents(t, "apply guard", "ip_forward=1")
	m.Detach("b")
	f.checkEvents(t, "ip_forward=0", "conf/all/accept_redirects=0", "conf/default/forwarding=1", "conf/eth0/forwarding=1", "apply policy")
	assertForwardingMarkerAbsent(t, m)
}

func TestForwardingRestoreRetriesWithoutSandboxes(t *testing.T) {
	t.Parallel()
	m, h := newFakeManager(t)
	f := useFakeForwarding(t, m, 0)
	mustAttach(t, m, "a")
	f.checkEvents(t, "apply guard", "ip_forward=1")
	f.fail = "conf/default/forwarding=1"
	m.Detach("a")
	f.checkEvents(t, "ip_forward=0", "conf/all/accept_redirects=0", "conf/default/forwarding=1")
	if snapshot, err := m.forwarding.load(); err != nil || snapshot == nil || !strings.Contains(f.rules, ipv4HostDrop) {
		t.Fatalf("partial restore lost the marker or guard: snapshot = %+v, err = %v", snapshot, err)
	}
	if !strings.Contains(h.log(), f.err.Error()) {
		t.Fatal("failed restore was not logged")
	}
	f.fail = ""
	m.poll(t.Context())
	f.checkEvents(t, "ip_forward=0", "conf/all/accept_redirects=0", "conf/default/forwarding=1", "conf/eth0/forwarding=1", "apply policy")
	assertForwardingMarkerAbsent(t, m)
}

func TestForwardingCrashCleanup(t *testing.T) {
	t.Parallel()
	for _, entry := range []string{"manager", "package", "corrupt marker"} {
		t.Run(entry, func(t *testing.T) {
			m, _ := newFakeManager(t)
			f := useFakeForwarding(t, m, 0)
			mustAttach(t, m, "a")
			f.checkEvents(t, "apply guard", "ip_forward=1")
			// Use a new manager with only the old host state and marker.
			restarted, _ := newFakeManager(t)
			restarted.refresh = restarted.refreshPolicy
			restarted.forwarding = m.forwarding
			restarted.run = func(_ context.Context, name string, args ...string) error {
				if name == "nft" && slices.Equal(args, []string{"delete", "table", "inet", TableName}) {
					f.events = append(f.events, "delete table")
					f.rules = ""
				}
				return nil
			}
			if entry == "manager" {
				f.fail = "ip_forward=0"
				if err := restarted.CleanupHost(); !errors.Is(err, f.err) {
					t.Fatalf("CleanupHost = %v, want restore write failure", err)
				}
				f.checkEvents(t, "ip_forward=0")
				if snapshot, err := m.forwarding.load(); err != nil || snapshot == nil || !strings.Contains(f.rules, ipv4HostDrop) {
					t.Fatalf("cleanup lost the marker or guard: snapshot = %+v, err = %v", snapshot, err)
				}
				f.fail = ""
				restarted.poll(t.Context())
			} else {
				if entry == "corrupt marker" {
					if err := os.WriteFile(m.forwarding.marker, []byte("{"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				if err := cleanupHost(restarted.logger, hostCleanupOps{
					listTaps: restarted.listTaps, run: restarted.run,
					tapExists: restarted.tapExists, forwarding: restarted.forwarding,
				}); err != nil {
					t.Fatal(err)
				}
			}
			if entry == "corrupt marker" {
				f.checkEvents(t, "ip_forward=0", "delete table")
			} else {
				f.checkEvents(t, "ip_forward=0", "conf/all/accept_redirects=0", "conf/default/forwarding=1", "conf/eth0/forwarding=1", "delete table")
			}
			assertForwardingMarkerAbsent(t, m)
		})
	}
}

func TestLinuxBridgesSkipsClassAttributes(t *testing.T) {
	t.Parallel()
	class := t.TempDir()
	for _, name := range []string{"br0/bridge", "eth0"} {
		if err := os.MkdirAll(filepath.Join(class, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(class, "bonding_masters"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	bridges, err := linuxBridges(class)
	if err != nil || !slices.Equal(bridges, []string{"br0"}) {
		t.Fatalf("linuxBridges = %q, %v, want br0 and nil", bridges, err)
	}
}
