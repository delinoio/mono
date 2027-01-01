// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/delinoio/mono/cmds/ownsand-guest/guestlisten"
)

func TestInitRPCPort(t *testing.T) {
	t.Setenv(envListen, "")
	if port := initRPCPort(nil); port != guestlisten.DefaultVsockPort {
		t.Fatalf("default RPC port = %d, want %d", port, guestlisten.DefaultVsockPort)
	}
	t.Setenv(envListen, "vsock://:1234")
	if port := initRPCPort(nil); port != 1234 {
		t.Fatalf("RPC port from environment = %d, want 1234", port)
	}
	if port := initRPCPort([]string{"--clock", "ignore", "--listen=vsock://:2345"}); port != 2345 {
		t.Fatalf("RPC port from flag = %d, want 2345", port)
	}
	for _, args := range [][]string{
		{"--listen", "tcp://127.0.0.1:0"},
		{"--listen=unix://@test"},
		{"--listen=vsock://:0"},
		{"--version"},
		{"--unknown"},
	} {
		if port := initRPCPort(args); port != 0 {
			t.Errorf("initRPCPort(%q) = %d, want no init bind", args, port)
		}
	}
}

func TestInitRetainsVsockListeners(t *testing.T) {
	t.Parallel()
	const (
		fixture = "OWNSAND_GUEST_TEST_INIT_VSOCK"
		runFlag = "-test.run=^TestInitRetainsVsockListeners$"
		served  = "adopted both init listeners"
	)
	if spec := os.Getenv(fixture); spec != "" {
		parts := strings.Split(spec, ",")
		rpc := parseInitFixturePort(t, parts[0])
		tunnel := parseInitFixturePort(t, parts[1])
		if child := takeInitChildConfig(); child.started {
			checkInitChildListeners(t, child, rpc, tunnel)
			fmt.Println(served)
			return
		}
		tap, writer, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer tap.Close()
		defer writer.Close()
		setups := 0
		deps := fakeInitTunnelDeps(tap)
		deps.openTap = func(string) (*os.File, error) {
			setups++
			return tap, nil
		}
		starts := 0
		superviseInitHelper([]string{runFlag, "-test.v"}, rpc, tunnelSpec{port: tunnel}, deps, 0, func() bool {
			if starts > 0 {
				// The helper has exited, including its copies of the listeners and TAP.
				requireVsockBindError(t, rpc, unix.EADDRINUSE)
				requireVsockBindError(t, tunnel, unix.EADDRINUSE)
				if _, err := tap.Stat(); err != nil {
					t.Fatalf("init lost the TAP after a helper exit: %v", err)
				}
			}
			starts++
			return starts <= 2
		})
		requireVsockBindError(t, rpc, nil)
		requireVsockBindError(t, tunnel, nil)
		if setups != 1 {
			t.Fatalf("TAP setups = %d, want 1", setups)
		}
		return
	}

	rpc := reserveInitFixtureVsock(t)
	tunnel := reserveInitFixtureVsock(t)
	rpcPort, tunnelPort := initFixtureVsockPort(t, rpc), initFixtureVsockPort(t, tunnel)
	rpc.Close()
	tunnel.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, selfExecutable, runFlag, "-test.v")
	cmd.Env = append(os.Environ(), fixture+"="+fmt.Sprintf("%d,%d", rpcPort, tunnelPort))
	out, err := cmd.CombinedOutput()
	if err != nil || strings.Count(string(out), served) != 2 {
		t.Fatalf("supervisor fixture did not start both children successfully: %v\n%s", err, out)
	}
}

func TestStandaloneGuestBindsVsock(t *testing.T) { //nolint:paralleltest // Not parallel: t.Setenv changes the process environment.
	probe := reserveInitFixtureVsock(t)
	port := initFixtureVsockPort(t, probe)
	probe.Close()

	for _, inheritedMarker := range []string{"1", "tunnel", fmt.Sprintf("%d:1025", os.Getpid())} {
		t.Setenv(envInitChild, inheritedMarker)
		child := takeInitChildConfig()
		l, err := listenGuest(fmt.Sprintf("vsock://:%d", port), child.started)
		if err != nil {
			t.Fatalf("standalone listen with stale marker %q: %v", inheritedMarker, err)
		}
		requireVsockBindError(t, port, unix.EADDRINUSE)
		l.Close()
	}
}

func parseInitFixturePort(t *testing.T, port string) uint32 {
	t.Helper()
	value, err := strconv.ParseUint(port, 10, 32)
	if err != nil {
		t.Fatal(err)
	}
	return uint32(value)
}

func reserveInitFixtureVsock(t *testing.T) *os.File {
	t.Helper()
	file, err := guestlisten.ListenVsockFile(unix.VMADDR_PORT_ANY, nil)
	switch {
	case errors.Is(err, unix.EAFNOSUPPORT), errors.Is(err, unix.ENODEV),
		errors.Is(err, unix.EPROTONOSUPPORT), errors.Is(err, unix.EPERM), errors.Is(err, unix.EACCES):
		t.Skipf("native vsock unavailable: %v", err)
	case err != nil:
		t.Fatal(err)
	}
	t.Cleanup(func() { file.Close() })
	return file
}

func initFixtureVsockPort(t *testing.T, file *os.File) uint32 {
	t.Helper()
	addr, err := unix.Getsockname(int(file.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	return addr.(*unix.SockaddrVM).Port
}

func requireVsockBindError(t *testing.T, port uint32, want error) {
	t.Helper()
	file, err := guestlisten.ListenVsockFile(port, nil)
	if file != nil {
		file.Close()
	}
	if !errors.Is(err, want) {
		t.Fatalf("bind port %d returned %v, want %v", port, err, want)
	}
}

func checkInitChildListeners(t *testing.T, child initChildConfig, rpcPort, tunnelPort uint32) {
	t.Helper()
	if child.tunnelPort != tunnelPort || os.Getenv(envInitChild) != "" {
		t.Fatalf("handed-off tunnel port = %d, want %d and consumed marker", child.tunnelPort, tunnelPort)
	}
	rpc, err := listenGuest(fmt.Sprintf("vsock://:%d", rpcPort), child.started)
	if err != nil {
		t.Fatal(err)
	}
	defer rpc.Close()
	fatal, err := startTunnel(child.tunnelPort, testLogger())
	if err != nil || fatal == nil {
		t.Fatalf("start relay over the inherited tunnel: %v", err)
	}

	out, err := exec.Command("ls", "-l", "/proc/self/fd").CombinedOutput()
	if err != nil {
		t.Fatalf("list child descriptors: %v\n%s", err, out)
	}
	for _, fd := range []int{initRPCFD, initTunnelFD, initTapFD} {
		target, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", fd))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(out), target) {
			t.Errorf("exec inherited the descriptor at fd %d (%s):\n%s", fd, target, out)
		}
	}
}

func TestDefaultLinuxGuestHome(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

// writeExecutableFixture writes a file that the test then executes.
//
// Executing a file that any process holds open for writing fails with ETXTBSY
// ("text file busy"). The write descriptor is close-on-exec, but a fork that
// a parallel test makes during the write copies it into a child that keeps it
// until its own exec. os/exec holds syscall.ForkLock for writing across each
// fork, so holding it for reading across open, write and close keeps every
// fork of this process out of that interval.
func writeExecutableFixture(path string, data []byte, mode os.FileMode) error {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	return os.WriteFile(path, data, mode)
}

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
	if err := writeExecutableFixture(copyPath, src, 0o755); err != nil {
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
	if takeInitChildConfig().started {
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
		cmd := initChildCommand([]string{"-test.run=^TestInitChildCommandSurvivesExecutableMove$", "-test.v"}, nil, initTunnel{})
		if err := cmd.Run(); err != nil {
			t.Fatalf("start %d after the move: %v", i, err)
		}
	}
}

// TestSuperviseHelperReapsOrphansWhileStartFails checks that the restart loop
// reaps an adopted orphan during the retry delay while every start fails, and
// that it still reaps a helper that exits and restarts.
func TestSuperviseHelperReapsOrphansWhileStartFails(t *testing.T) {
	t.Parallel()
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
