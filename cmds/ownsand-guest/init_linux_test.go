// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestDefaultLinuxGuestHome(t *testing.T) {
	for _, tc := range []struct {
		name string
		home string
		want string
	}{
		{name: "unset", home: "", want: "/root"},
		{name: "kernel default", home: "/", want: "/root"},
		{name: "custom home", home: "/srv/x", want: "/srv/x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := defaultLinuxGuestHome(tc.home); got != tc.want {
				t.Fatalf("defaultLinuxGuestHome(%q) = %q, want %q", tc.home, got, tc.want)
			}
		})
	}
}

func TestWaitInitHelperReleasesPidfd(t *testing.T) {
	const subprocess = "OWNSAND_GUEST_TEST_INIT_PIDFD"
	if os.Getenv(subprocess) != "1" {
		// Wait4(-1) must run outside the main test process so it cannot
		// reap children started by other tests.
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWaitInitHelperReleasesPidfd$", "-test.v")
		cmd.Env = append(os.Environ(), subprocess+"=1", "GOGC=off", "GOMEMLIMIT=off")
		out, err := cmd.CombinedOutput()
		t.Logf("wait subprocess output:\n%s", out)
		if err != nil {
			t.Fatalf("wait subprocess: %v", err)
		}
		if strings.Contains(string(out), "--- SKIP: TestWaitInitHelperReleasesPidfd") {
			t.Skip("Go process handles do not use pidfds in this environment")
		}
		return
	}

	baseline := countInitTestPidfds(t)
	// FindProcess uses the Go runtime's pidfd support check.
	probe, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	supported := countInitTestPidfds(t) > baseline
	if err := probe.Release(); err != nil {
		t.Fatal(err)
	}
	if !supported {
		t.Skip("Go process handles do not use pidfds in this environment")
	}

	for cycle := range 4 {
		cmd := exec.Command("/bin/true")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		pid := cmd.Process.Pid
		if got := countInitTestPidfds(t); got != baseline+1 {
			t.Fatalf("cycle %d: after start got %d pidfds, want %d", cycle, got, baseline+1)
		}
		if cycle == 3 {
			// Reap the child first to exercise the wait-error exit.
			if _, err := syscall.Wait4(pid, nil, 0, nil); err != nil {
				t.Fatal(err)
			}
		}
		waitInitHelper(cmd.Process)
		if got := countInitTestPidfds(t); got != baseline {
			t.Fatalf("cycle %d: after wait got %d pidfds, want %d", cycle, got, baseline)
		}
		if _, err := syscall.Wait4(pid, nil, syscall.WNOHANG, nil); !errors.Is(err, syscall.ECHILD) {
			t.Fatalf("cycle %d: wait after reap got %v, want ECHILD", cycle, err)
		}
	}
}

func countInitTestPidfds(t *testing.T) int {
	t.Helper()
	const fdDir = "/proc/self/fd"
	entries, err := os.ReadDir(fdDir)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, entry := range entries {
		target, err := os.Readlink(filepath.Join(fdDir, entry.Name()))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if target == "anon_inode:[pidfd]" {
			count++
		}
	}
	return count
}

func TestWriteResolvConf(t *testing.T) {
	t.Parallel()
	const pnp = "domain example\nnameserver 10.0.0.1\nbootserver 10.0.0.2\nnameserver 10.0.0.3\n"
	tests := []struct {
		name     string
		pnp      string
		writeErr error
		wantData string
		wantDiag string
	}{
		{name: "success", pnp: pnp, wantData: "nameserver 10.0.0.1\nnameserver 10.0.0.3\n"},
		{name: "write failure", pnp: pnp, writeErr: errors.New("read-only file system"), wantData: "nameserver 10.0.0.1\nnameserver 10.0.0.3\n", wantDiag: "ownsand-guest init: write /etc/resolv.conf: read-only file system\n"},
		{name: "no nameserver entries", pnp: "domain example\nbootserver 10.0.0.2\n", writeErr: errors.New("must not be called")},
		{name: "empty", pnp: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var calls int
			var gotName, gotData string
			var diag strings.Builder
			writeResolvConf([]byte(tt.pnp), func(name string, data []byte, _ os.FileMode) error {
				calls++
				gotName, gotData = name, string(data)
				return tt.writeErr
			}, &diag)
			if tt.wantData == "" {
				if calls != 0 {
					t.Fatalf("write called %d times, want 0", calls)
				}
			} else if calls != 1 || gotName != "/etc/resolv.conf" || gotData != tt.wantData {
				t.Fatalf("write = %d calls, %q, %q; want 1 call, /etc/resolv.conf, %q", calls, gotName, gotData, tt.wantData)
			}
			if diag.String() != tt.wantDiag {
				t.Fatalf("diagnostic = %q, want %q", diag.String(), tt.wantDiag)
			}
		})
	}
}

const envInitSupervisorFixture = "OWNSAND_GUEST_TEST_INIT_SUPERVISOR"

// TestInitChildCommandSurvivesExecutableMove runs a copy of the test binary as
// a fixture supervisor. The supervisor moves its own executable away and then
// starts the init child twice, like the restart loop of runInit does.
func TestInitChildCommandSurvivesExecutableMove(t *testing.T) {
	t.Parallel()

	if dir := os.Getenv(envInitSupervisorFixture); dir != "" {
		runInitSupervisorFixture(t, dir)
		return
	}

	dir := t.TempDir()
	src, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatalf("read the test binary: %v", err)
	}
	copyPath := filepath.Join(dir, "supervisor")
	if err := os.WriteFile(copyPath, src, 0o755); err != nil {
		t.Fatalf("write the supervisor copy: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, copyPath, "-test.run=^TestInitChildCommandSurvivesExecutableMove$", "-test.v")
	cmd.Env = append(os.Environ(), envInitSupervisorFixture+"="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("supervisor fixture failed: %v\n%s", err, out)
	}
	if got := strings.Count(string(out), "init-child-ran"); got != 2 {
		t.Fatalf("init child ran %d times, want 2\n%s", got, out)
	}
}

func runInitSupervisorFixture(t *testing.T, dir string) {
	if os.Getenv(envInitChild) != "" {
		// The child of the fixture: report that it ran and exit.
		os.Stdout.WriteString("init-child-ran\n")
		return
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve the executable: %v", err)
	}
	if err := os.Rename(self, filepath.Join(dir, "moved")); err != nil {
		t.Fatalf("move the running executable: %v", err)
	}
	for i := 0; i < 2; i++ {
		cmd := initChildCommand([]string{"-test.run=^TestInitChildCommandSurvivesExecutableMove$", "-test.v"})
		if err := cmd.Run(); err != nil {
			t.Fatalf("start %d after the move: %v", i, err)
		}
	}
}

// TestSuperviseHelperReapsOrphansWhileStartFails checks that the restart loop
// reaps an adopted orphan during the retry delay while every start fails, and
// that it still reaps a helper that exits and restarts.
func TestSuperviseHelperReapsOrphansWhileStartFails(t *testing.T) {
	const subprocess = "OWNSAND_GUEST_TEST_INIT_REAP"
	if os.Getenv(subprocess) != "1" {
		// Wait4(-1) must run outside the main test process so it cannot
		// reap children started by other tests.
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSuperviseHelperReapsOrphansWhileStartFails$", "-test.v")
		cmd.Env = append(os.Environ(), subprocess+"=1")
		out, err := cmd.CombinedOutput()
		t.Logf("reap subprocess output:\n%s", out)
		if err != nil {
			t.Fatalf("reap subprocess: %v", err)
		}
		// The child exits successfully when it skips, so forward the skip
		// instead of reporting a pass for scenarios that never ran. The
		// command error check above stays first, so a failed child fails the
		// parent even when its output contains the skip marker.
		const skipMarker = "--- SKIP: TestSuperviseHelperReapsOrphansWhileStartFails"
		if strings.Contains(string(out), skipMarker) {
			// The child logs its skip reason before the marker, so include
			// the whole captured output.
			t.Skipf("orphan reaping scenarios did not run in the child:\n%s", strings.TrimSpace(string(out)))
		}
		return
	}

	// Adopt orphans like PID 1 does.
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		t.Skipf("PR_SET_CHILD_SUBREAPER is unavailable: %v", err)
	}

	// spawnOrphan starts a grandchild that outlives its parent, so this
	// process adopts it, and returns the grandchild's pid.
	spawnOrphan := func() int {
		t.Helper()
		cmd := exec.Command("/bin/sh", "-c", "sleep 0.3 >/dev/null 2>&1 & echo $!")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("spawn orphan: %v", err)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
		if err != nil {
			t.Fatalf("parse orphan pid %q: %v", out, err)
		}
		return pid
	}
	exists := func(pid int) bool {
		_, err := os.Stat("/proc/" + strconv.Itoa(pid))
		return err == nil
	}

	orphan := spawnOrphan()
	if !exists(orphan) {
		t.Fatalf("orphan %d is not running", orphan)
	}
	starts := 0
	superviseHelper(func() (*os.Process, error) {
		starts++
		return nil, errors.New("start failed")
	}, 800*time.Millisecond, func() bool { return starts < 2 })
	if starts != 2 {
		t.Fatalf("start called %d times, want 2", starts)
	}
	// Wait4 must not find an unreaped child (a zombie would still be one).
	if exists(orphan) {
		t.Fatalf("orphan %d was not reaped while the helper start kept failing", orphan)
	}

	// A helper that exits is still reaped and the loop restarts it, and an
	// orphan that exits during the restart delay is reaped as well.
	orphan = spawnOrphan()
	helperStarts := 0
	superviseHelper(func() (*os.Process, error) {
		helperStarts++
		cmd := exec.Command("/bin/true")
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return cmd.Process, nil
	}, 800*time.Millisecond, func() bool { return helperStarts < 2 })
	if helperStarts != 2 {
		t.Fatalf("helper started %d times, want 2", helperStarts)
	}
	if exists(orphan) {
		t.Fatalf("orphan %d was not reaped during the restart delay", orphan)
	}
	if _, err := syscall.Wait4(-1, nil, syscall.WNOHANG, nil); !errors.Is(err, syscall.ECHILD) {
		t.Fatalf("wait after the loop got %v, want ECHILD", err)
	}
}

// fakeReapClock is a fake clock for reapOrphansUntil. Each wait call advances
// it by waitCost, and sleep advances it by the requested duration.
type fakeReapClock struct {
	current  time.Time
	waitCost time.Duration
	waits    int
	sleeps   []time.Duration
}

func (c *fakeReapClock) now() time.Time { return c.current }

func (c *fakeReapClock) sleep(d time.Duration) {
	c.sleeps = append(c.sleeps, d)
	c.current = c.current.Add(d)
}

// wait returns the next result of results (and the last one again when they
// run out) after it advances the clock.
func (c *fakeReapClock) wait(results []reapWaitResult) func() (int, error) {
	return func() (int, error) {
		r := results[min(c.waits, len(results)-1)]
		c.waits++
		c.current = c.current.Add(c.waitCost)
		return r.pid, r.err
	}
}

type reapWaitResult struct {
	pid int
	err error
}

// TestReapOrphansUntilEndsAtDeadline checks that the restart delay ends at its
// deadline even when every wait keeps returning a ready exit or EINTR, and
// that idle and single-orphan waits keep their behavior.
func TestReapOrphansUntilEndsAtDeadline(t *testing.T) {
	t.Parallel()
	const delay = time.Second
	tests := []struct {
		name string
		// results are the wait results in order; the last one repeats.
		results  []reapWaitResult
		waitCost time.Duration
		// wantMinWaits and wantMaxWaits bound the number of wait calls.
		wantMinWaits, wantMaxWaits int
		wantSleeps                 bool
	}{
		{
			name:         "continuous ready exits",
			results:      []reapWaitResult{{pid: 42}},
			waitCost:     10 * time.Millisecond,
			wantMinWaits: 100, wantMaxWaits: 100,
		},
		{
			name:         "continuous EINTR",
			results:      []reapWaitResult{{err: syscall.EINTR}},
			waitCost:     10 * time.Millisecond,
			wantMinWaits: 100, wantMaxWaits: 100,
		},
		{
			name:         "ready exit then EINTR across the cutoff",
			results:      []reapWaitResult{{pid: 7}, {err: syscall.EINTR}, {pid: 8}, {err: syscall.EINTR}},
			waitCost:     400 * time.Millisecond,
			wantMinWaits: 3, wantMaxWaits: 3,
		},
		{
			name:         "one wait that overruns the deadline",
			results:      []reapWaitResult{{err: syscall.EINTR}},
			waitCost:     2 * delay,
			wantMinWaits: 1, wantMaxWaits: 1,
		},
		{
			name:         "idle",
			results:      []reapWaitResult{{pid: 0}},
			wantMinWaits: 41, wantMaxWaits: 41,
			wantSleeps: true,
		},
		{
			name:         "no child",
			results:      []reapWaitResult{{err: syscall.ECHILD}},
			wantMinWaits: 41, wantMaxWaits: 41,
			wantSleeps: true,
		},
		{
			name:         "single orphan then idle",
			results:      []reapWaitResult{{pid: 9}, {pid: 0}},
			wantMinWaits: 42, wantMaxWaits: 42,
			wantSleeps: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			clock := &fakeReapClock{current: time.Unix(1000, 0), waitCost: tt.waitCost}
			start := clock.current
			done := make(chan struct{})
			go func() {
				defer close(done)
				reapOrphansUntil(start.Add(delay), clock.wait(tt.results), clock.now, clock.sleep)
			}()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("reapOrphansUntil did not return at the deadline")
			}
			if clock.waits < tt.wantMinWaits || clock.waits > tt.wantMaxWaits {
				t.Fatalf("wait called %d times, want %d to %d", clock.waits, tt.wantMinWaits, tt.wantMaxWaits)
			}
			if got := len(clock.sleeps) > 0; got != tt.wantSleeps {
				t.Fatalf("slept = %v (%v), want %v", got, clock.sleeps, tt.wantSleeps)
			}
			for _, d := range clock.sleeps {
				if d <= 0 || d > initReapTick {
					t.Fatalf("sleep of %v, want 0 < d <= %v", d, initReapTick)
				}
			}
			if elapsed := clock.current.Sub(start); elapsed < delay {
				t.Fatalf("returned after %v, before the %v delay", elapsed, delay)
			}
		})
	}
}
