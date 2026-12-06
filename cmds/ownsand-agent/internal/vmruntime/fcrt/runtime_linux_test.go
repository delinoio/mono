// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// writeExecutable writes a script that a test then executes.
//
// Executing a file that any process still holds open for writing fails with
// ETXTBSY ("text file busy"). The write descriptor is close-on-exec, but a
// fork that races with this write copies the table, including the descriptor,
// into a child that keeps it until its own exec completes. Parallel tests fork
// constantly, so the race made exec of a freshly written script fail
// intermittently. Go's os/exec holds syscall.ForkLock for writing across each
// fork, so holding it for reading across open, write and close keeps every
// in-process fork entirely before the open or after the close, and no child
// inherits the descriptor. This is not a retry and needs no removal: it is the
// supported way to keep a descriptor out of concurrent children.
func writeExecutable(t *testing.T, path, content string) {
	t.Helper()
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
		t.Fatal(err)
	}
}

// versionProbeCheck runs Capabilities against a stand-in binary script and
// returns the firecracker-binary check with the elapsed time.
func versionProbeCheck(t *testing.T, ctx context.Context, script string) (*ownsandv1.HypervisorCheck, time.Duration) {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "firecracker")
	writeExecutable(t, binary, "#!/bin/sh\n"+script)
	r, err := New(Options{Binary: binary, Kernel: "/nonexistent", Rootfs: "/nonexistent", Logger: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	caps := r.Capabilities(ctx)
	elapsed := time.Since(start)
	i := slices.IndexFunc(caps.Checks, func(c *ownsandv1.HypervisorCheck) bool {
		return c.GetCheckId() == "firecracker-binary"
	})
	if i < 0 {
		t.Fatal("missing firecracker-binary check")
	}
	return caps.Checks[i], elapsed
}

// processGone reports whether pid no longer runs. A zombie that nobody has
// reaped yet counts as gone: it holds no pipe and executes nothing.
func processGone(pid int) bool {
	if err := unix.Kill(pid, 0); err != nil {
		return err == unix.ESRCH
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		// A process that exits between the signal check and this read makes the
		// read fail with ENOENT or ESRCH; either way it is gone.
		return true
	}
	// The state is the first field after the parenthesised command name.
	s := string(stat)
	i := strings.LastIndexByte(s, ')')
	return i >= 0 && i+2 < len(s) && s[i+2] == 'Z'
}

// fixtureChildren records the pid of every child that a stand-in script starts
// and, at test cleanup, kills each of them and verifies that none still runs.
// The cleanup runs after the test body, so it also covers a failed assertion.
type fixtureChildren struct {
	pidFile string
}

func newFixtureChildren(t *testing.T) *fixtureChildren {
	t.Helper()
	c := &fixtureChildren{pidFile: filepath.Join(t.TempDir(), "children.pid")}
	t.Cleanup(func() {
		data, err := os.ReadFile(c.pidFile)
		if err != nil {
			return
		}
		var pids []int
		for _, field := range strings.Fields(string(data)) {
			if pid, err := strconv.Atoi(field); err == nil {
				pids = append(pids, pid)
				_ = unix.Kill(pid, unix.SIGKILL)
			}
		}
		for _, pid := range pids {
			deadline := time.Now().Add(5 * time.Second)
			for !processGone(pid) && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			if !processGone(pid) {
				t.Errorf("fixture child %d still runs after teardown", pid)
			}
		}
	})
	return c
}

// recorded returns the number of pids recorded so far.
func (c *fixtureChildren) recorded() int {
	data, err := os.ReadFile(c.pidFile)
	if err != nil {
		return 0
	}
	return len(strings.Fields(string(data)))
}

// cancelWhenRecorded cancels the context once n children have recorded their
// pids, or after a bound if they never do. A fixed delay could cancel before a
// child recorded its pid, which would leave that child running unobserved.
func (c *fixtureChildren) cancelWhenRecorded(t *testing.T, n int, cancel context.CancelFunc) {
	t.Helper()
	go func() {
		defer cancel()
		deadline := time.Now().Add(3 * time.Second)
		for c.recorded() < n && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
	}()
}

// background returns script lines that start `sleep 30` in the background and
// record its pid.
func (c *fixtureChildren) background() string {
	return "sleep 30 &\necho $! >> '" + c.pidFile + "'\n"
}

// foreground returns a script line that runs `sleep 30` in the foreground and
// records its pid. The inner shell appends its own pid and then execs sleep,
// which keeps that pid, so the recorded pid is the one that holds the pipe.
func (c *fixtureChildren) foreground() string {
	return "sh -c 'echo $$ >> \"$1\"; exec sleep 30' sh '" + c.pidFile + "'\n"
}

// holdPipeScript starts a background helper that keeps stdout open for longer
// than any probe bound and records its pid so the test can stop it.
func holdPipeScript(t *testing.T) (script string, children *fixtureChildren) {
	t.Helper()
	children = newFixtureChildren(t)
	return children.background(), children
}

func TestCapabilitiesVersionProbeNormal(t *testing.T) {
	t.Parallel()
	check, _ := versionProbeCheck(t, t.Context(), "echo 'Firecracker "+PinnedVersion+"'\n")
	if !check.GetPassed() || check.GetDetail() != "Firecracker "+PinnedVersion {
		t.Fatalf("version probe = %v", check)
	}
}

func TestCapabilitiesVersionProbePinnedVersionMatch(t *testing.T) {
	t.Parallel()
	advisory := "; this agent is tested with Firecracker " + PinnedVersion
	tests := []struct {
		name   string
		banner string
		want   string
	}{
		{"exact", "Firecracker " + PinnedVersion, "Firecracker " + PinnedVersion},
		{"release candidate", "Firecracker v1.17.0-rc.1", "Firecracker v1.17.0-rc.1" + advisory},
		{"newer patch", "Firecracker v1.17.1", "Firecracker v1.17.1" + advisory},
		{"extra digit", "Firecracker v1.17.01", "Firecracker v1.17.01" + advisory},
		{"quoted pinned version", "unknown (expected " + PinnedVersion + ")", "unknown (expected " + PinnedVersion + ")" + advisory},
		{"missing product name", PinnedVersion, PinnedVersion + advisory},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			check, _ := versionProbeCheck(t, t.Context(), "echo '"+tc.banner+"'\n")
			if !check.GetPassed() || check.GetDetail() != tc.want {
				t.Fatalf("version probe = %v, want passed with detail %q", check, tc.want)
			}
		})
	}
}

func TestCapabilitiesVersionProbeFailureKeepsDetail(t *testing.T) {
	t.Parallel()
	check, _ := versionProbeCheck(t, t.Context(), "echo 'Firecracker v1.17.1'\nexit 1\n")
	if check.GetPassed() || check.GetDetail() != "firecracker is not installed or does not run" {
		t.Fatalf("failed version probe = %v", check)
	}
}

func TestCapabilitiesVersionProbePipeHeldAfterExit(t *testing.T) {
	t.Parallel()
	script, _ := holdPipeScript(t)
	check, elapsed := versionProbeCheck(t, t.Context(), script+"echo 'Firecracker "+PinnedVersion+"'\nexit 0\n")
	if check.GetPassed() {
		t.Fatalf("version probe passed with an output pipe held open: %v", check)
	}
	// The helper holds the pipe for 30 s; the probe must stop after the
	// one-second wait delay, well before its own five-second deadline.
	if elapsed >= 4*time.Second {
		t.Fatalf("version probe took %v with a held output pipe", elapsed)
	}
}

func TestCapabilitiesVersionProbeContextCancel(t *testing.T) {
	t.Parallel()
	script, children := holdPipeScript(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// Cancel once both the background and the foreground child run, so the
	// shell is killed while its children hold the output pipe.
	children.cancelWhenRecorded(t, 2, cancel)
	// The shell waits for a foreground child, so cancellation kills the shell
	// while its child still holds the output pipe.
	check, elapsed := versionProbeCheck(t, ctx, script+children.foreground()+"echo never\n")
	if check.GetPassed() {
		t.Fatalf("version probe passed after cancellation: %v", check)
	}
	if elapsed >= 4*time.Second {
		t.Fatalf("version probe took %v after cancellation", elapsed)
	}
}
