// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"golang.org/x/sys/unix"
)

// helperEnv makes the test binary act as a long-running stand-in for
// firecracker: the real-process tests start it through a symbolic link named
// firecracker.
const helperEnv = "FCRT_TEST_FIRECRACKER_HELPER"

// isFirecrackerHelperInvocation reports whether the process was started as
// the firecracker stand-in: the marker is set and the arguments carry the
// `--api-sock api.sock --id ownsand-<id>` shape that every fixture and the
// runtime launch pass. The marker alone is not enough: a test binary that
// inherits the marker from its environment and runs with ordinary go test
// flags must reach m.Run() instead of blocking.
func isFirecrackerHelperInvocation(marker string, args []string) bool {
	if marker != "1" {
		return false
	}
	var hasSock, hasID bool
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--api-sock":
			hasSock = hasSock || args[i+1] == apiSocket
		case "--id":
			hasID = hasID || strings.HasPrefix(args[i+1], idPrefix)
		}
	}
	return hasSock && hasID
}

func TestMain(m *testing.M) {
	if isFirecrackerHelperInvocation(os.Getenv(helperEnv), os.Args[1:]) {
		// A bare `select {}` is killed by Go's deadlock detector when the
		// binary is built with CGO_ENABLED=0 (no runnable goroutines and no
		// pending timers). Waiting on a signal channel keeps the signal
		// handling goroutine alive. Only SIGUSR2 is caught, so SIGTERM and
		// SIGKILL still end the helper as they would end firecracker.
		block := make(chan os.Signal, 1)
		signal.Notify(block, syscall.SIGUSR2)
		<-block
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// Only tests can launch a stand-in directly, without a privileged jail.
func newTestRuntime(opts Options, cleanup func() error) (*Runtime, error) {
	r, err := newRuntime(opts, cleanup)
	if err != nil {
		return nil, err
	}
	r.jailErr = nil
	r.testCommand = func(v *vm) *exec.Cmd {
		os.Remove(filepath.Join(v.dir, apiSocket))
		os.Remove(filepath.Join(v.dir, vsockSocket))
		cmd := exec.Command(r.opts.Binary, "--api-sock", apiSocket, "--id", idPrefix+v.id)
		cmd.Dir = v.dir
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		return cmd
	}
	return r, nil
}

// bareRuntime returns a runtime without a network manager and with a quiet
// logger, for tests that start fake firecracker processes.
func bareRuntime(opts Options) *Runtime {
	opts.Logger = quiet()
	r, err := newTestRuntime(opts, func() error { return nil })
	if err != nil {
		panic(err)
	}
	return r
}

// fakeProc is one fixture process. immortal keeps it alive after a kill, as
// a process stuck in uninterruptible sleep does.
type fakeProc struct {
	start    uint64
	args     []string
	alive    bool
	immortal bool
}

type fakeHandle struct {
	host *fakeHost
	pid  int
	proc *fakeProc
}

func (h *fakeHandle) kill() error {
	h.host.mu.Lock()
	defer h.host.mu.Unlock()
	h.host.signals = append(h.host.signals, h.pid)
	if !h.proc.alive {
		return errProcessGone
	}
	if !h.proc.immortal {
		h.proc.alive = false
	}
	return nil
}

func (h *fakeHandle) unreaped() error {
	h.host.mu.Lock()
	defer h.host.mu.Unlock()
	if !h.proc.alive {
		return errProcessGone
	}
	return nil
}

func (h *fakeHandle) waitExit(time.Duration) bool {
	h.host.mu.Lock()
	defer h.host.mu.Unlock()
	return !h.proc.alive
}

func (h *fakeHandle) close() {
	h.host.mu.Lock()
	h.host.closed++
	h.host.mu.Unlock()
}

type fakeHost struct {
	mu      sync.Mutex
	boot    string
	procs   map[int]*fakeProc
	signals []int
	closed  int
	// onOpen runs inside open, before the handle is bound; it simulates a
	// PID reuse between the check and the open.
	onOpen func(pid int)
	// handleProc, when set, is the process that an opened handle refers to,
	// while lookups by PID still show the process in procs.
	handleProc *fakeProc
	// openErr and cmdlineErr make open and cmdline fail the way an
	// exhausted descriptor table or an unreadable /proc entry does.
	openErr    error
	cmdlineErr error
}

func newFakeHost() *fakeHost { return &fakeHost{boot: "boot-a", procs: map[int]*fakeProc{}} }

func (h *fakeHost) add(pid int, p *fakeProc) *fakeProc {
	h.mu.Lock()
	h.procs[pid] = p
	h.mu.Unlock()
	return p
}

func (h *fakeHost) live(pid int) (*fakeProc, error) {
	p, ok := h.procs[pid]
	if !ok || !p.alive {
		return nil, errProcessGone
	}
	return p, nil
}

func (h *fakeHost) bootID() (string, error) { return h.boot, nil }

func (h *fakeHost) startTime(pid int) (uint64, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p, err := h.live(pid)
	if err != nil {
		return 0, err
	}
	return p.start, nil
}

func (h *fakeHost) cmdline(pid int) ([]string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cmdlineErr != nil {
		return nil, h.cmdlineErr
	}
	p, err := h.live(pid)
	if err != nil {
		return nil, err
	}
	return p.args, nil
}

func (h *fakeHost) listPIDs() ([]int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var pids []int
	for pid, p := range h.procs {
		if p.alive {
			pids = append(pids, pid)
		}
	}
	sort.Ints(pids)
	return pids, nil
}

func (h *fakeHost) open(pid int) (procHandle, error) {
	if h.openErr != nil {
		return nil, h.openErr
	}
	if h.onOpen != nil {
		h.onOpen(pid)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	p, err := h.live(pid)
	if err != nil {
		return nil, err
	}
	if h.handleProc != nil {
		p = h.handleProc
	}
	return &fakeHandle{host: h, pid: pid, proc: p}, nil
}

func (h *fakeHost) signalled() []int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]int(nil), h.signals...)
}

func fcArgs(id string) []string {
	return []string{"/usr/bin/firecracker", "--api-sock", apiSocket, "--id", idPrefix + id}
}

// fixture is a runtime over a fake process table and a VMs directory.
type fixture struct {
	t    *testing.T
	r    *Runtime
	host *fakeHost
	logs *bytes.Buffer
	vms  string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	logs := &bytes.Buffer{}
	vms := t.TempDir()
	r, err := newTestRuntime(Options{Binary: "firecracker", VMsDir: vms, Logger: slog.New(slog.NewJSONHandler(logs, nil))}, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	host := newFakeHost()
	r.host = host
	r.stopTimeout = 20 * time.Millisecond
	return &fixture{t: t, r: r, host: host, logs: logs, vms: vms}
}

// orphan registers a firecracker process of an earlier agent process with a
// valid launch record and returns its VM directory.
func (f *fixture) orphan(id string, pid int) (string, *fakeProc) {
	f.t.Helper()
	p := f.host.add(pid, &fakeProc{start: 4242, args: fcArgs(id), alive: true})
	dir := filepath.Join(f.vms, id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := writeLaunchRecord(f.host, dir, id, pid); err != nil {
		f.t.Fatal(err)
	}
	return dir, p
}

func (f *fixture) exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestParseStartTime(t *testing.T) {
	t.Parallel()
	// The command name contains spaces and parentheses; field 22 is 98765.
	stat := "1234 (fire) (cracker )) S 1 1234 1234 0 -1 4194560 100 0 0 0 1 2 0 0 20 0 1 0 98765 1000 100 18446744073709551615"
	got, err := parseStartTime(stat)
	if err != nil || got != 98765 {
		t.Fatalf("start time %d, %v", got, err)
	}
	for _, bad := range []string{"", "1234 firecracker S 1", "1 (x) S 1 2"} {
		if _, err := parseStartTime(bad); err == nil {
			t.Fatalf("parsed %q", bad)
		}
	}
}

func TestLinuxProcsReadsProcTree(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("sys/kernel/random/boot_id", "abc-123\n")
	write("77/stat", "77 (fire cracker) S 1 77 77 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 5551 0 0 0\n")
	write("77/cmdline", "/bin/firecracker\x00--id\x00ownsand-x\x00")
	write("self/stat", "")
	p := linuxProcs{root: root}
	if boot, err := p.bootID(); err != nil || boot != "abc-123" {
		t.Fatalf("boot ID %q %v", boot, err)
	}
	if st, err := p.startTime(77); err != nil || st != 5551 {
		t.Fatalf("start time %d %v", st, err)
	}
	if args, err := p.cmdline(77); err != nil || len(args) != 3 || args[2] != "ownsand-x" {
		t.Fatalf("cmdline %q %v", args, err)
	}
	if _, err := p.startTime(78); !errors.Is(err, errProcessGone) {
		t.Fatalf("missing process: %v", err)
	}
	if pids, err := p.listPIDs(); err != nil || len(pids) != 1 || pids[0] != 77 {
		t.Fatalf("pids %v %v", pids, err)
	}
}

// TestProcEntryGone checks that a /proc read that fails because the process
// ended counts as a gone process. The kernel fails a read of /proc/<pid>/stat
// or /proc/<pid>/cmdline of a process that exits during the read with ESRCH,
// not with ENOENT, so a verification of a VM that stops at that moment must
// not report an unreadable /proc.
func TestProcEntryGone(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"missing entry", &os.PathError{Op: "open", Path: "/proc/9/stat", Err: syscall.ENOENT}, true},
		{"process ended during the read", &os.PathError{Op: "read", Path: "/proc/9/stat", Err: syscall.ESRCH}, true},
		{"unix errno", unix.ESRCH, true},
		{"permission denied", &os.PathError{Op: "open", Path: "/proc/9/stat", Err: syscall.EACCES}, false},
		{"descriptor table full", &os.PathError{Op: "open", Path: "/proc/9/stat", Err: syscall.EMFILE}, false},
	} {
		if got := procEntryGone(tc.err); got != tc.want {
			t.Errorf("%s: procEntryGone(%v) = %t, want %t", tc.name, tc.err, got, tc.want)
		}
	}
}

func TestVerifyLaunchMatrix(t *testing.T) {
	t.Parallel()
	const id = "sb1"
	cases := []struct {
		name   string
		mutate func(f *fixture, dir string, p *fakeProc)
		want   launchSkipReason // empty: the process is verified
	}{
		{"valid record", func(*fixture, string, *fakeProc) {}, ""},
		{"record missing", func(f *fixture, dir string, _ *fakeProc) {
			os.Remove(filepath.Join(dir, launchRecordFile))
		}, skipRecordMissing},
		{"directory missing", func(f *fixture, dir string, _ *fakeProc) { os.RemoveAll(dir) }, skipRecordMissing},
		{"record unparsable", func(f *fixture, dir string, _ *fakeProc) {
			os.WriteFile(filepath.Join(dir, launchRecordFile), []byte("{not json"), 0o600)
		}, skipRecordUnreadable},
		{"record of an unknown version", func(f *fixture, dir string, _ *fakeProc) {
			os.WriteFile(filepath.Join(dir, launchRecordFile), []byte(`{"version":99,"sandbox_id":"sb1","pid":10,"boot_id":"boot-a","start_time":4242}`), 0o600)
		}, skipRecordUnreadable},
		{"record names another sandbox", func(f *fixture, dir string, _ *fakeProc) {
			os.WriteFile(filepath.Join(dir, launchRecordFile), []byte(`{"version":1,"sandbox_id":"other","pid":10,"boot_id":"boot-a","start_time":4242}`), 0o600)
		}, skipRecordForeign},
		{"record readable by others", func(f *fixture, dir string, _ *fakeProc) {
			os.Chmod(filepath.Join(dir, launchRecordFile), 0o644)
		}, skipRecordForeign},
		{"record is a link", func(f *fixture, dir string, _ *fakeProc) {
			real := filepath.Join(f.vms, "elsewhere.json")
			raw, _ := os.ReadFile(filepath.Join(dir, launchRecordFile))
			os.WriteFile(real, raw, 0o600)
			os.Remove(filepath.Join(dir, launchRecordFile))
			os.Symlink(real, filepath.Join(dir, launchRecordFile))
		}, skipRecordForeign},
		{"directory open to group", func(f *fixture, dir string, _ *fakeProc) { os.Chmod(dir, 0o770) }, skipRecordForeign},
		{"directory is a link", func(f *fixture, dir string, _ *fakeProc) {
			moved := dir + ".real"
			os.Rename(dir, moved)
			os.Symlink(moved, dir)
		}, skipRecordForeign},
		{"host rebooted", func(f *fixture, _ string, _ *fakeProc) { f.host.boot = "boot-b" }, skipBootChanged},
		{"process ended", func(_ *fixture, _ string, p *fakeProc) { p.alive = false }, skipProcessGone},
		{"PID reused with another start time", func(_ *fixture, _ string, p *fakeProc) { p.start = 9999 }, skipProcessChanged},
		{"PID reused by an unrelated command", func(_ *fixture, _ string, p *fakeProc) { p.args = []string{"/bin/sleep", "60"} }, skipProcessChanged},
		{"process of another sandbox", func(_ *fixture, _ string, p *fakeProc) { p.args = fcArgs("other") }, skipProcessChanged},
		{"PID reused between check and open", func(f *fixture, _ string, _ *fakeProc) {
			f.host.onOpen = func(pid int) {
				f.host.mu.Lock()
				f.host.procs[pid] = &fakeProc{start: 7777, args: fcArgs(id), alive: true}
				f.host.mu.Unlock()
			}
		}, skipProcessChanged},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			dir, p := f.orphan(id, 10)
			tc.mutate(f, dir, p)
			got, reason, _ := verifyLaunch(f.host, dir, id)
			if reason != tc.want {
				t.Fatalf("reason %q, want %q", reason, tc.want)
			}
			if (got != nil) != (tc.want == "") {
				t.Fatalf("verified process %v with reason %q", got, reason)
			}
			if got != nil {
				got.handle.close()
			}
			if tc.want != "" {
				if f.host.closed != 0 && tc.want != skipProcessChanged {
					t.Fatalf("%d handles opened for a skipped process", f.host.closed)
				}
			}
		})
	}
}

// A process that fails the proof is never signalled by Delete, and the skip
// is logged with its reason; the leftover directory is still removed.
func TestDeleteSkipsUnverifiedProcess(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		setup  func(f *fixture)
		reason launchSkipReason
	}{
		"pre-upgrade VM without record": {func(f *fixture) {
			f.host.add(10, &fakeProc{start: 1, args: fcArgs("sb1"), alive: true})
			os.MkdirAll(filepath.Join(f.vms, "sb1"), 0o700)
		}, skipRecordMissing},
		"foreign process with the same --id": {func(f *fixture) {
			f.orphan("sb1", 10)
			f.host.procs[10].start = 5 // PID reused
		}, skipProcessChanged},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			tc.setup(f)
			if err := f.r.Delete(context.Background(), "sb1"); err != nil {
				t.Fatal(err)
			}
			if got := f.host.signalled(); len(got) != 0 {
				t.Fatalf("signalled %v", got)
			}
			if !f.host.procs[10].alive {
				t.Fatal("unverified process was killed")
			}
			if out := f.logs.String(); !strings.Contains(out, `"reason":"`+string(tc.reason)+`"`) || !strings.Contains(out, `"sandbox_id":"sb1"`) {
				t.Fatalf("no diagnostic with reason %q in logs: %s", tc.reason, out)
			}
			if f.exists(filepath.Join(f.vms, "sb1")) {
				t.Fatal("VM directory kept")
			}
		})
	}
}

// A verified orphan is killed; while it survives the bounded wait Delete
// fails and keeps the directory, and a repeated Delete finishes.
func TestDeleteOrphanWaitsForExit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir, p := f.orphan("sb1", 10)
	p.immortal = true
	err := f.r.Delete(context.Background(), "sb1")
	if err == nil || !strings.Contains(err.Error(), "did not stop") {
		t.Fatalf("Delete of a surviving orphan: %v", err)
	}
	if !f.exists(filepath.Join(dir, launchRecordFile)) {
		t.Fatal("launch record removed while the orphan still runs")
	}
	if got := f.host.signalled(); len(got) != 1 || got[0] != 10 {
		t.Fatalf("signalled %v", got)
	}
	// The process ends (the kernel finished tearing it down).
	f.host.mu.Lock()
	p.alive = false
	f.host.mu.Unlock()
	if err := f.r.Delete(context.Background(), "sb1"); err != nil {
		t.Fatalf("Delete after the exit: %v", err)
	}
	if f.exists(dir) {
		t.Fatal("VM directory kept after the exit")
	}
	if f.host.closed != 1 {
		t.Fatalf("%d handles closed, want the 1 that was opened", f.host.closed)
	}
}

func TestStopForResetWaitsForOwnedProcess(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir, owned := f.orphan("sb1", 10)
	foreign := f.host.add(11, &fakeProc{start: 4243, args: fcArgs("sb1"), alive: true})
	owned.immortal = true

	err := stopForReset(f.vms, f.host, f.r.stopTimeout, f.r.logger)
	if err == nil || !strings.Contains(err.Error(), "did not stop") {
		t.Fatalf("stop with a surviving process: %v", err)
	}
	record := filepath.Join(dir, launchRecordFile)
	if !f.exists(record) {
		t.Fatal("launch record was removed before exit")
	}

	owned.immortal = false
	if err := stopForReset(f.vms, f.host, f.r.stopTimeout, f.r.logger); err != nil {
		t.Fatalf("retry stop: %v", err)
	}
	if owned.alive || !foreign.alive {
		t.Fatalf("owned alive: %t, unowned same-ID process alive: %t", owned.alive, foreign.alive)
	}
	if got := f.host.signalled(); len(got) != 2 || got[0] != 10 || got[1] != 10 {
		t.Fatalf("signalled %v, want [10 10]", got)
	}
	if !f.exists(record) {
		t.Fatal("stop removed the launch record before the state wipe")
	}
}

func TestStopForResetPreservesUnverifiedLaunchRecord(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir, owned := f.orphan("sb1", 10)
	f.host.openErr = syscall.EMFILE

	err := stopForReset(f.vms, f.host, f.r.stopTimeout, f.r.logger)
	if !errors.Is(err, syscall.EMFILE) || !strings.Contains(err.Error(), "sb1") {
		t.Fatalf("stop with an unverified record: %v", err)
	}
	if !f.exists(filepath.Join(dir, launchRecordFile)) || !owned.alive || len(f.host.signalled()) != 0 {
		t.Fatal("an inconclusive verification changed the launch record or process")
	}
}

// An operational failure while verifying a process (here: no descriptor for
// the process handle, or an unreadable command line) is not proof that the
// process is not ours: Delete fails and keeps the directory and the launch
// record, so that a retry can still prove ownership. Running reports the
// failure instead of hiding the VM.
func TestVerificationErrorsKeepVMState(t *testing.T) {
	t.Parallel()
	cases := map[string]func(h *fakeHost){
		"process handle cannot be opened": func(h *fakeHost) { h.openErr = syscall.EMFILE },
		"command line cannot be read":     func(h *fakeHost) { h.cmdlineErr = syscall.EACCES },
	}
	for name, inject := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			dir, p := f.orphan("sb1", 10)
			inject(f.host)
			if err := f.r.Delete(context.Background(), "sb1"); err == nil {
				t.Fatal("Delete succeeded although the process could not be verified")
			}
			if !f.exists(filepath.Join(dir, launchRecordFile)) {
				t.Fatal("launch record removed after a verification error")
			}
			if _, err := f.r.Running(context.Background()); err == nil {
				t.Fatal("Running hid a VM that could not be verified")
			}
			// The retry succeeds once the host works again.
			f.host.openErr, f.host.cmdlineErr = nil, nil
			if err := f.r.Delete(context.Background(), "sb1"); err != nil {
				t.Fatalf("retry: %v", err)
			}
			if p.alive {
				t.Fatal("process survived the retry")
			}
			if f.exists(dir) {
				t.Fatal("VM directory kept after the retry")
			}
		})
	}
}

// A launch record that exists but cannot be decoded, or has an unsupported
// shape, proves neither ownership nor that the process ended. Delete returns
// an error, signals nothing and keeps the VM directory and the record, so that
// the sandbox manager keeps the sandbox for a retry. Running does not fail
// for it, so that one damaged record does not stop the restart reconciliation
// of the other sandboxes. Once the record is valid again, a retry succeeds.
func TestDeleteKeepsStateForUninterpretableRecord(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"malformed JSON":       "garbage",
		"unknown version":      `{"version":99,"sandbox_id":"sb1","pid":10,"boot_id":"boot-a","start_time":4242}`,
		"missing PID":          `{"version":1,"sandbox_id":"sb1","boot_id":"boot-a","start_time":4242}`,
		"missing boot ID":      `{"version":1,"sandbox_id":"sb1","pid":10,"start_time":4242}`,
		"empty record":         "",
		"JSON of another type": `[1,2,3]`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			dir, p := f.orphan("sb1", 10)
			record := filepath.Join(dir, launchRecordFile)
			valid, err := os.ReadFile(record)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(record, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				err := f.r.Delete(context.Background(), "sb1")
				if !errors.Is(err, errRecordUninterpretable) {
					t.Fatalf("Delete %d: %v, want an error that wraps errRecordUninterpretable", i, err)
				}
				if got := f.host.signalled(); len(got) != 0 || !p.alive {
					t.Fatalf("signalled %v (process alive: %t) without proof of ownership", got, p.alive)
				}
				if !f.exists(dir) || !f.exists(record) {
					t.Fatal("VM directory or launch record removed")
				}
			}
			if out := f.logs.String(); !strings.Contains(out, `"reason":"`+string(skipRecordUnreadable)+`"`) || !strings.Contains(out, `"sandbox_id":"sb1"`) {
				t.Fatalf("no diagnostic with reason %q in logs: %s", skipRecordUnreadable, out)
			}
			ids, err := f.r.Running(context.Background())
			if err != nil || len(ids) != 0 {
				t.Fatalf("Running %v, %v: a damaged record must be neither reported nor an inventory failure", ids, err)
			}
			// The operator repairs the record: the retry proves ownership.
			if err := os.WriteFile(record, valid, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := f.r.Delete(context.Background(), "sb1"); err != nil {
				t.Fatalf("retry with a valid record: %v", err)
			}
			if p.alive || f.exists(dir) {
				t.Fatalf("process alive: %t, VM directory kept: %t", p.alive, f.exists(dir))
			}
		})
	}
}

// A valid record of a process that ended is cleaned up as before, and an
// repeated Delete of the then absent sandbox succeeds.
func TestDeleteCleansUpRecordOfEndedProcess(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir, p := f.orphan("sb1", 10)
	p.alive = false
	if err := f.r.Delete(context.Background(), "sb1"); err != nil {
		t.Fatal(err)
	}
	if f.exists(dir) {
		t.Fatal("VM directory kept")
	}
	if err := f.r.Delete(context.Background(), "sb1"); err != nil {
		t.Fatalf("repeated Delete: %v", err)
	}
}

func TestDeleteAbsentVMIsIdempotent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for i := 0; i < 2; i++ {
		if err := f.r.Delete(context.Background(), "nothing"); err != nil {
			t.Fatal(err)
		}
	}
	// The same with an empty process table and no VMs directory at all.
	r, err := newTestRuntime(Options{Binary: "firecracker", Logger: quiet()}, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	r.host = newFakeHost()
	if err := r.Delete(context.Background(), "nothing"); err != nil {
		t.Fatal(err)
	}
}

// trackedVM registers a VM whose firecracker child is a fixture: the exit
// channel stays open until the test closes it.
func (f *fixture) trackedVM(id string, pid int) (*vm, chan struct{}) {
	f.t.Helper()
	dir := filepath.Join(f.vms, id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		f.t.Fatal(err)
	}
	dirFile, err := os.Open(dir)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() {
		if err := dirFile.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			f.t.Errorf("close directory for tracked VM %q: %v", id, err)
		}
	})
	exited := make(chan struct{})
	// The fixture has no reaper: the test closes exited, so the launch gate
	// stays open and a stop signals the group.
	v := &vm{id: id, dir: dir, dirFile: dirFile, exited: exited, cmd: &exec.Cmd{Process: &os.Process{Pid: pid}}}
	v.launch = &launch{pid: pid, exited: exited}
	f.r.mu.Lock()
	f.r.vms[id] = v
	f.r.mu.Unlock()
	return v, exited
}

func TestDeleteTrackedWaitsForExit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	v, exited := f.trackedVM("sb1", 321)
	var mu sync.Mutex
	var signalled []int
	f.r.signalGroup = func(pid int) error {
		mu.Lock()
		signalled = append(signalled, pid)
		mu.Unlock()
		return nil // the signal is delivered, the process does not end
	}
	err := f.r.Delete(context.Background(), "sb1")
	if err == nil || !strings.Contains(err.Error(), "did not stop") {
		t.Fatalf("Delete of a surviving child: %v", err)
	}
	if _, lerr := f.r.lookup("sb1"); lerr != nil {
		t.Fatal("registration dropped while the process lives")
	}
	if !f.exists(v.dir) {
		t.Fatal("VM directory removed while the process lives")
	}
	ids, err := f.r.Running(context.Background())
	if err != nil {
		t.Fatalf("Running: %v (ids %v)", err, ids)
	}
	if len(ids) != 1 {
		t.Fatalf("Running %v, want the surviving VM", ids)
	}
	if _, err := v.dirFile.Stat(); err != nil {
		t.Fatalf("directory handle closed while the process lives: %v", err)
	}
	close(exited)
	if err := f.r.Delete(context.Background(), "sb1"); err != nil {
		t.Fatalf("Delete after the exit: %v", err)
	}
	if _, err := v.dirFile.Stat(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("directory handle after Delete: got %v, want %v", err, os.ErrClosed)
	}
	if _, lerr := f.r.lookup("sb1"); lerr == nil {
		t.Fatal("VM still registered")
	}
	if f.exists(v.dir) {
		t.Fatal("VM directory kept")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(signalled) != 1 || signalled[0] != 321 {
		t.Fatalf("signalled %v: an exited child must not be signalled again", signalled)
	}
	if err := f.r.Delete(context.Background(), "sb1"); err != nil {
		t.Fatalf("repeated Delete: %v", err)
	}
}

// A tracked child that already ended is not signalled: its PID may name
// another process once the wait goroutine reaped it.
func TestStopDoesNotSignalExitedChild(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	v, exited := f.trackedVM("sb1", 321)
	close(exited)
	f.r.signalGroup = func(int) error { t.Fatal("signalled an exited child"); return nil }
	if err := f.r.stop(v); err != nil {
		t.Fatal(err)
	}
}

func TestRunningListsOnlyVerifiedOrphans(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.orphan("verified", 10)
	f.host.add(11, &fakeProc{start: 1, args: fcArgs("norecord"), alive: true})
	os.MkdirAll(filepath.Join(f.vms, "norecord"), 0o700)
	f.orphan("stale", 12)
	f.host.procs[12].alive = false
	ids, err := f.r.Running(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != "verified" {
		t.Fatalf("Running %v", ids)
	}
	if f.host.closed != 1 {
		t.Fatalf("%d handles closed, want 1", f.host.closed)
	}
	if out := f.logs.String(); !strings.Contains(out, `"sandbox_id":"norecord"`) {
		t.Fatalf("no diagnostic for the unverified process: %s", out)
	}
}

func TestRunningFailsWhenVMDirectoryCannotBeListed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	// A regular file in place of the directory makes ReadDir fail with
	// ENOTDIR, an operational error that is not "does not exist".
	file := filepath.Join(t.TempDir(), "vms")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f.r.opts.VMsDir = file
	if ids, err := f.r.Running(context.Background()); err == nil {
		t.Fatalf("Running returned %v without an error", ids)
	}
}

func TestWriteLaunchRecord(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir, _ := f.orphan("sb1", 10)
	st, err := os.Stat(filepath.Join(dir, launchRecordFile))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("record %v %v", st, err)
	}
	rec, reason, err := readLaunchRecord(dir, "sb1")
	if err != nil || reason != "" {
		t.Fatalf("read: %q %v", reason, err)
	}
	if rec.PID != 10 || rec.BootID != "boot-a" || rec.StartTime != 4242 || rec.SandboxID != "sb1" {
		t.Fatalf("record %+v", rec)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("temporary files left: %v", entries)
	}
	// A process that is gone cannot be recorded.
	f.host.procs[10].alive = false
	if err := writeLaunchRecord(f.host, dir, "sb1", 10); err == nil {
		t.Fatal("recorded a missing process")
	}
}

// helperBinary links the test binary as firecracker.
func helperBinary(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "firecracker")
	if err := os.Symlink(self, link); err != nil {
		t.Fatal(err)
	}
	return link
}

func startHelper(t *testing.T, bin, dir, id string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(bin, "--api-sock", apiSocket, "--id", idPrefix+id)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), helperEnv+"=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		// os.Process.Kill returns os.ErrProcessDone once Wait reaped the
		// child, so a PID that the kernel may have reused is never signalled.
		if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Errorf("kill helper %d: %v", cmd.Process.Pid, err)
		}
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Errorf("helper %d was not reaped within 10s of the kill", cmd.Process.Pid)
		}
	})

	waitForCmdlineID(t, newLinuxProcs(), cmd.Process.Pid, id)
	return cmd
}

// waitForCmdlineID waits until /proc/<pid>/cmdline of a child that
// exec.Cmd.Start just returned for shows the sandbox ID.
//
// Start returns once the child has replaced its image with exec, but the
// kernel fills in the argument range that /proc/<pid>/cmdline reads only
// after that point (the parent resumes when the old address space is
// released, before the new argument vector is set up). In that short window
// the file reads as empty although the process exists with its final start
// time. verifyLaunch compares the command line, so it reports
// process_mismatch for a live child that it reads inside the window. The
// poll ends as soon as the argument vector is visible, and the deadline only
// bounds a child that never shows it.
func waitForCmdlineID(t *testing.T, procs procHost, pid int, id string) {
	t.Helper()
	const readyTimeout = 5 * time.Second
	deadline := time.Now().Add(readyTimeout)
	for {
		args, err := procs.cmdline(pid)
		remaining := time.Until(deadline)
		if remaining <= 0 {
			t.Fatalf("process %d did not show sandbox ID %q within %s (last cmdline %q, read error %v)", pid, id, readyTimeout, args, err)
		}
		if err == nil && cmdlineHasID(args, id) {
			return
		}
		time.Sleep(min(5*time.Millisecond, remaining))
	}
}

// procStatReader returns the contents of /proc/<pid>/stat. Tests inject their
// own reader to exercise the probe against read failures and malformed state.
type procStatReader func(pid int) ([]byte, error)

func readProcStat(pid int) ([]byte, error) {
	return os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
}

// processAliveWith reports whether pid runs, from the state in its stat
// record. It separates a confirmed answer from an inconclusive observation:
// a nil error means the answer is certain, and any error means the probe could
// not tell, so the caller must fail instead of treating it as "ended".
func processAliveWith(read procStatReader, pid int) (bool, error) {
	raw, err := read(pid)
	if err != nil {
		// ENOENT is a process that is gone. ESRCH is a process that exits
		// while the read runs. Both are confirmed ends. Other failures, such
		// as EACCES, say nothing about the process.
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			return false, nil
		}
		return false, fmt.Errorf("read stat of process %d: %w", pid, err)
	}
	// The state is the first field after the command name, which the last
	// ')' ends because the name itself can contain ')'.
	text := string(raw)
	i := strings.LastIndexByte(text, ')')
	if i < 0 {
		return false, fmt.Errorf("stat of process %d has no command name terminator: %q", pid, text)
	}
	fields := strings.Fields(text[i+1:])
	if len(fields) == 0 {
		return false, fmt.Errorf("stat of process %d has no state field: %q", pid, text)
	}
	state := fields[0]
	if len(state) != 1 || !(state[0] >= 'A' && state[0] <= 'Z' || state[0] >= 'a' && state[0] <= 'z') {
		return false, fmt.Errorf("stat of process %d has malformed state %q: %q", pid, state, text)
	}
	// Z is a zombie that the parent did not reap yet. X (or x on older
	// kernels) is a process that the parent's wait call is reaping right now:
	// the pidfd reports the exit, the child still has a /proc entry, and the
	// state reads X until the entry vanishes. Both count as ended, or a test
	// that checks right after the kill sees a process that is already gone.
	switch state {
	case "Z", "X", "x":
		return false, nil
	}
	return true, nil
}

// errProcessEnded returns nil when pid ended after operation. It returns an
// error that names the PID and the operation when the process still runs or
// when the probe cannot tell.
func errProcessEnded(read procStatReader, pid int, operation string) error {
	alive, err := processAliveWith(read, pid)
	if err != nil {
		return fmt.Errorf("cannot observe whether process %d ended after %s: %w", pid, operation, err)
	}
	if alive {
		return fmt.Errorf("process %d still alive after %s", pid, operation)
	}
	return nil
}

// errProcessSurvived returns nil when pid still runs after operation. It
// returns an error that names the PID and the operation when the process
// ended or when the probe cannot tell, so an inconclusive probe never reads as
// a kill.
func errProcessSurvived(read procStatReader, pid int, operation string) error {
	alive, err := processAliveWith(read, pid)
	if err != nil {
		return fmt.Errorf("cannot observe whether process %d survived %s: %w", pid, operation, err)
	}
	if !alive {
		return fmt.Errorf("process %d did not survive %s", pid, operation)
	}
	return nil
}

func TestProcessAliveWith(t *testing.T) {
	t.Parallel()
	stat := func(raw string) procStatReader {
		return func(int) ([]byte, error) { return []byte(raw), nil }
	}
	fail := func(err error) procStatReader {
		return func(int) ([]byte, error) { return nil, err }
	}
	tests := []struct {
		name      string
		read      procStatReader
		wantAlive bool
		wantErr   bool
	}{
		{"sleeping", stat("42 (helper) S 1 42 42 0 -1"), true, false},
		{"running", stat("42 (helper) R 1 42 42 0 -1"), true, false},
		{"closing parenthesis in command", stat("42 (he) lper) S 1 42 42 0 -1"), true, false},
		{"state in command name only", stat("42 (S Z) S 1 42 42 0 -1"), true, false},
		{"zombie", stat("42 (helper) Z 1 42 42 0 -1"), false, false},
		{"dead X", stat("42 (helper) X 1 42 42 0 -1"), false, false},
		{"dead x", stat("42 (helper) x 1 42 42 0 -1"), false, false},
		{"wrapped not exist", fail(fmt.Errorf("open: %w", os.ErrNotExist)), false, false},
		{"no such process", fail(&os.PathError{Op: "read", Path: "/proc/42/stat", Err: syscall.ESRCH}), false, false},
		{"wrapped permission", fail(fmt.Errorf("read: %w", os.ErrPermission)), false, true},
		{"empty record", stat(""), false, true},
		{"no state field", stat("42 (helper)"), false, true},
		{"no parenthesis", stat("42 helper Z"), false, true},
		{"multi-character state", stat("42 (helper) SZ 1"), false, true},
		{"numeric state", stat("42 (helper) 5 1"), false, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			alive, err := processAliveWith(tc.read, 42)
			if (err != nil) != tc.wantErr || alive != tc.wantAlive {
				t.Fatalf("processAliveWith = (%v, %v), want alive %v, error %v", alive, err, tc.wantAlive, tc.wantErr)
			}
		})
	}
}

func requireOrphanCleanupPrerequisites(t *testing.T) {
	t.Helper()
	checkProcAccess := func(operation, path string, err error) {
		t.Helper()
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
			t.Skipf("cannot %s %s: %v", operation, path, err)
		}
		if err != nil {
			t.Fatalf("probe: cannot %s %s: %v", operation, path, err)
		}
	}

	pid := os.Getpid()
	procDir := filepath.Join("/proc", strconv.Itoa(pid))
	for _, path := range []string{
		"/proc/sys/kernel/random/boot_id",
		filepath.Join(procDir, "stat"),
		filepath.Join(procDir, "cmdline"),
	} {
		_, err := os.ReadFile(path)
		checkProcAccess("read", path, err)
	}
	_, err := os.ReadDir("/proc")
	checkProcAccess("enumerate", "/proc", err)

	if reason, err := probePidfdOpen(unix.PidfdOpen, unix.Close, pid); err != nil {
		t.Fatalf("probe: %v", err)
	} else if reason != "" {
		t.Skip(reason)
	}
}

// probePidfdOpen opens and closes a pidfd of pid. It returns a skip reason
// when the host cannot open pidfds (the syscall is missing, or a sandbox
// such as a container seccomp profile denies it) and an error for every other
// failure.
func probePidfdOpen(open func(pid, flags int) (int, error), closeFd func(int) error, pid int) (string, error) {
	fd, err := open(pid, 0)
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, os.ErrPermission) {
		return fmt.Sprintf("pidfd_open unavailable: %v", err), nil
	}
	if err != nil {
		return "", fmt.Errorf("pidfd_open: %w", err)
	}
	if err := closeFd(fd); err != nil {
		return "", fmt.Errorf("close probe pidfd: %w", err)
	}
	return "", nil
}

func TestProbePidfdOpenClassifiesErrors(t *testing.T) {
	t.Parallel()
	closeOK := func(int) error { return nil }
	fail := func(err error) func(int, int) (int, error) {
		return func(int, int) (int, error) { return -1, err }
	}
	for name, err := range map[string]error{"missing syscall": unix.ENOSYS, "denied": unix.EPERM, "access denied": unix.EACCES} {
		reason, probeErr := probePidfdOpen(fail(err), closeOK, 1)
		if reason == "" || probeErr != nil {
			t.Errorf("%s: probe = %q, %v, want a skip reason", name, reason, probeErr)
		}
	}
	if reason, err := probePidfdOpen(fail(unix.EMFILE), closeOK, 1); reason != "" || err == nil {
		t.Errorf("unexpected error: probe = %q, %v, want a fatal error", reason, err)
	}
	opened := func(int, int) (int, error) { return 7, nil }
	if reason, err := probePidfdOpen(opened, closeOK, 1); reason != "" || err != nil {
		t.Errorf("supported host: probe = %q, %v, want neither", reason, err)
	}
	if reason, err := probePidfdOpen(opened, func(int) error { return unix.EBADF }, 1); reason != "" || err == nil {
		t.Errorf("failed close: probe = %q, %v, want a fatal error", reason, err)
	}
}

// Against real processes and the live /proc: a launch record written like
// startProcess writes it proves a stand-in firecracker, Running reports it
// and Delete kills it through its pidfd and waits for the exit, while a
// process that merely carries the same --id convention stays untouched.
func TestRealProcessOrphanCleanup(t *testing.T) {
	t.Parallel()
	requireOrphanCleanupPrerequisites(t)
	bin := helperBinary(t)
	vms := t.TempDir()
	r, err := newTestRuntime(Options{Binary: bin, VMsDir: vms, Logger: quiet()}, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"owned", "foreign"} {
		if err := os.MkdirAll(filepath.Join(vms, id), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	owned := startHelper(t, bin, filepath.Join(vms, "owned"), "owned")
	foreign := startHelper(t, bin, filepath.Join(vms, "foreign"), "foreign") // no launch record
	if err := writeLaunchRecord(r.host, filepath.Join(vms, "owned"), "owned", owned.Process.Pid); err != nil {
		t.Fatalf("write owned launch record: %v", err)
	}
	p, reason, err := verifyLaunch(r.host, filepath.Join(vms, "owned"), "owned")
	if p == nil {
		t.Fatalf("verify owned launch record: reason %q, error %v", reason, err)
	}
	p.handle.close()
	ids, err := r.Running(context.Background())
	if err != nil {
		t.Fatalf("Running: %v (ids %v)", err, ids)
	}
	if len(ids) != 1 || ids[0] != "owned" {
		t.Fatalf("Running %v", ids)
	}
	r.stopTimeout = 5 * time.Second
	if err := r.Delete(context.Background(), "owned"); err != nil {
		t.Fatal(err)
	}
	if err := errProcessEnded(readProcStat, owned.Process.Pid, "Delete"); err != nil {
		t.Fatalf("verified process: %v", err)
	}
	if _, err := os.Stat(filepath.Join(vms, "owned")); !os.IsNotExist(err) {
		t.Fatalf("VM directory kept: %v", err)
	}
	if err := r.Delete(context.Background(), "foreign"); err != nil {
		t.Fatal(err)
	}
	if err := errProcessSurvived(readProcStat, foreign.Process.Pid, "Delete"); err != nil {
		t.Fatalf("process without a launch record: %v", err)
	}
}

func TestRealProcessReset(t *testing.T) {
	t.Parallel()
	requireOrphanCleanupPrerequisites(t)
	bin := helperBinary(t)
	stateDir := t.TempDir()
	vms := filepath.Join(stateDir, store.VMsDir)
	dir := filepath.Join(vms, "sb1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	owned := startHelper(t, bin, dir, "sb1")
	unowned := startHelper(t, bin, dir, "sb1")
	if err := writeLaunchRecord(newLinuxProcs(), dir, "sb1", owned.Process.Pid); err != nil {
		t.Fatal(err)
	}

	record := filepath.Join(dir, launchRecordFile)
	if err := store.ResetDirBeforeWipe(stateDir, func() error {
		if err := StopForReset(vms, quiet()); err != nil {
			return err
		}
		// Check both processes before failing so a failure reports every
		// observation; only the verified process must stop.
		if err := errProcessEnded(readProcStat, owned.Process.Pid, "StopForReset"); err != nil {
			t.Errorf("verified process: %v", err)
		}
		if err := errProcessSurvived(readProcStat, unowned.Process.Pid, "StopForReset"); err != nil {
			t.Errorf("unverified process: %v", err)
		}
		if t.Failed() {
			t.Fatal("only the verified process must stop")
		}
		if _, err := os.Stat(record); err != nil {
			t.Fatalf("launch record missing before wipe: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("reset: %v", err)
	}
	if _, err := os.Stat(record); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("launch record after reset: %v", err)
	}
}

// startProcess writes the launch record of the real child, and stop kills
// the child and waits until it ended.
func TestStartProcessRecordsLaunchAndStopKillsChild(t *testing.T) {
	// verifyLaunch opens a pidfd and reads /proc, like the orphan cleanup
	// tests. Skip on hosts without usable pidfds instead of failing.
	requireOrphanCleanupPrerequisites(t)
	bin := helperBinary(t)
	vms := t.TempDir()
	r, err := newTestRuntime(Options{Binary: bin, VMsDir: vms, Logger: quiet()}, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	r.stopTimeout = 5 * time.Second
	dir := filepath.Join(vms, "sb1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	dirFile, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dirFile.Close() })
	v := &vm{id: "sb1", dir: dir, dirFile: dirFile, network: ownsandv1.NetworkMode_NETWORK_MODE_NONE}
	// Stop can run before launch or after the explicit stop. Register it here
	// so a failed assertion after launch still stops and reaps the child.
	t.Cleanup(func() {
		if err := r.stop(v); err != nil {
			t.Errorf("stop fixture child: %v", err)
		}
	})
	t.Setenv(helperEnv, "1")
	// The stand-in serves no API socket, so the start must fail while it
	// waits for the socket. A fixed deadline would also expire when the
	// scheduler delays the launch request, and the launcher then fails before
	// it starts any child. Cancel the context only after the launch returned
	// instead: startProcess writes the launch record before it waits for the
	// socket, so a readiness error proves that the child started and that its
	// record exists. barrierWait only bounds a hung launch.
	ctx, cancel := context.WithTimeout(t.Context(), barrierWait)
	defer cancel()
	launchProcess := r.launchProcess
	r.launchProcess = func(ctx context.Context, cmd *exec.Cmd) error {
		if err := launchProcess(ctx, cmd); err != nil {
			return err
		}
		cancel()
		return nil
	}
	err = r.startProcess(ctx, v)
	if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "fcrt: API socket not ready:") {
		t.Fatalf("startProcess error = %v, want API readiness cancellation after the launch", err)
	}
	if v.cmd == nil {
		t.Fatal("no child started")
	}
	rec, reason, err := readLaunchRecord(dir, "sb1")
	if err != nil || reason != "" {
		t.Fatalf("launch record: %q %v", reason, err)
	}
	if rec.PID != v.cmd.Process.Pid {
		t.Fatalf("record PID %d, child %d", rec.PID, v.cmd.Process.Pid)
	}
	// The launcher returns right after exec, when /proc/<pid>/cmdline of the
	// child can still be empty; wait for the arguments before the check
	// compares them.
	waitForCmdlineID(t, r.host, v.cmd.Process.Pid, "sb1")
	if p, reason, err := verifyLaunch(r.host, dir, "sb1"); p == nil {
		t.Fatalf("record of the live child not verified: %q %v", reason, err)
	} else {
		p.handle.close()
	}
	if err := r.stop(v); err != nil {
		t.Fatal(err)
	}
	select {
	case <-v.exited:
	default:
		t.Fatal("stop returned before the child ended")
	}
	if v.cmd != nil {
		t.Fatal("stopped child still referenced")
	}
}

// A handle whose process is not the one that the PID lookups describe is no
// proof of an exit: the exit of that process must not let Delete or a reset
// treat the VM as ended. An exit of the handle's process is visible through
// the handle, while the lookups still show the recorded process.
func TestMismatchedProcessHandleIsNotVerified(t *testing.T) {
	t.Parallel()
	const id = "sb1"
	f := newFixture(t)
	dir, recorded := f.orphan(id, 10)
	f.host.handleProc = &fakeProc{start: 7777, alive: false}

	p, reason, err := verifyLaunch(f.host, dir, id)
	if p != nil || reason != skipProcessChanged || !errors.Is(err, errVerifyIO) {
		t.Fatalf("verifyLaunch() = %v, %q, %v; want no process, %q and %v", p, reason, err, skipProcessChanged, errVerifyIO)
	}
	if err := f.r.Delete(context.Background(), id); !errors.Is(err, errVerifyIO) {
		t.Fatalf("Delete() = %v, want %v", err, errVerifyIO)
	}
	if err := stopForReset(f.vms, f.host, f.r.stopTimeout, quiet()); !errors.Is(err, errVerifyIO) {
		t.Fatalf("stopForReset() = %v, want %v", err, errVerifyIO)
	}
	if !f.exists(filepath.Join(dir, launchRecordFile)) {
		t.Error("the launch record was removed")
	}
	if got := f.host.signalled(); len(got) != 0 {
		t.Errorf("signalled %v, want none", got)
	}
	if !recorded.alive {
		t.Error("the recorded process ended")
	}

	// A later attempt with a matching handle cleans up.
	f.host.handleProc = nil
	if err := f.r.Delete(context.Background(), id); err != nil {
		t.Fatalf("Delete() after a matching verification = %v", err)
	}
	if f.exists(dir) {
		t.Error("the VM directory was kept")
	}
}

// The kernel reports a process of a pidfd as existing until it is reaped, and
// as gone afterwards.
func TestPidfdReportsReapedProcess(t *testing.T) {
	t.Parallel()
	requireOrphanCleanupPrerequisites(t)
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reaped := false
	reap := func() {
		if !reaped {
			reaped = true
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}
	defer reap()
	handle, err := newLinuxProcs().open(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.close()
	if err := handle.unreaped(); err != nil {
		t.Fatalf("unreaped() of a running process = %v", err)
	}
	if err := handle.kill(); err != nil {
		t.Fatal(err)
	}
	if !handle.waitExit(10 * time.Second) {
		t.Fatal("the process did not exit")
	}
	if err := handle.unreaped(); err != nil {
		t.Fatalf("unreaped() of an exited, unreaped process = %v", err)
	}
	reap()
	if err := handle.unreaped(); !errors.Is(err, errProcessGone) {
		t.Fatalf("unreaped() of a reaped process = %v, want %v", err, errProcessGone)
	}
}
