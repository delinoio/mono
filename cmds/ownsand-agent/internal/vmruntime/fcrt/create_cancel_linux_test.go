// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// These tests start the test binary as a fake firecracker that serves a
// real API socket, so Runtime.Create runs its real code path: the process
// launch, the snapshot load, the stop of the first process, the cold-boot
// fallback and the failed-create cleanup. They do not run a guest or touch
// /dev/kvm, so they prove the control flow of Create and not that a real
// Firecracker restores or cold boots a snapshot.

const (
	// createAPIHelperEnv makes the test binary act as the fake firecracker
	// API server (see init). It is separate from helperEnv, which only blocks.
	createAPIHelperEnv = "FCRT_TEST_CREATE_API_HELPER"
	// createAPILogEnv names the file where the fake appends one line per
	// event; createAPILoadEnv sets how the fake answers PUT /snapshot/load.
	createAPILogEnv  = "FCRT_TEST_CREATE_API_LOG"
	createAPILoadEnv = "FCRT_TEST_CREATE_API_LOAD"
)

// Answers of the fake to PUT /snapshot/load.
const (
	loadBlock         = "block"           // never answers, until the process is killed
	loadFail          = "fail"            // HTTP 400, as a state file that Firecracker cannot read
	loadResumeAndDrop = "resume-and-drop" // the guest writes to disk before the response is lost
	loadClockBlock    = "clock-block"     // restores and waits for cancellation in SetClock
	loadClockFail     = "clock-fail"      // restores and rejects SetClock
	capturedDisk      = "captured snapshot"
)

type restoreClockGuest struct {
	ownsandv1connect.UnimplementedGuestServiceHandler
	note  func(string)
	block bool
}

func (g restoreClockGuest) CheckReady(context.Context, *connect.Request[ownsandv1.CheckReadyRequest]) (*connect.Response[ownsandv1.CheckReadyResponse], error) {
	return connect.NewResponse(&ownsandv1.CheckReadyResponse{}), nil
}

func (g restoreClockGuest) SetClock(ctx context.Context, _ *connect.Request[ownsandv1.SetClockRequest]) (*connect.Response[ownsandv1.SetClockResponse], error) {
	g.note("guest SetClock")
	if g.block {
		<-ctx.Done()
		return connect.NewResponse(&ownsandv1.SetClockResponse{}), nil
	}
	return nil, connect.NewError(connect.CodeInternal, errors.New("clock rejected"))
}

// The helper runs from init, which precedes TestMain, so TestMain stays
// unchanged. Launch 1 is the memory-state restore attempt; later launches
// are cold boots, which the fake ends at PUT /vsock with an error, so that no
// test waits for a guest helper.
func init() {
	if os.Getenv(createAPIHelperEnv) != "1" {
		return
	}
	logPath, loadMode := os.Getenv(createAPILogEnv), os.Getenv(createAPILoadEnv)
	var sock string
	for i, a := range os.Args {
		if a == "--api-sock" && i+1 < len(os.Args) {
			sock = os.Args[i+1]
		}
	}
	note := func(line string) {
		f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			os.Exit(3)
		}
		fmt.Fprintln(f, line)
		f.Close()
	}
	prior, _ := os.ReadFile(logPath)
	launch := strings.Count(string(prior), "launch ") + 1
	note(fmt.Sprintf("launch %d pid %d", launch, os.Getpid()))
	if loadMode == loadResumeAndDrop && launch > 1 {
		disk, err := readDiskHead(diskFile)
		if err != nil {
			os.Exit(4)
		}
		note("fallback disk: " + string(disk))
	}
	l, err := net.Listen("unix", sock)
	if err != nil {
		os.Exit(2)
	}
	fault := func(w http.ResponseWriter, msg string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"fault_message": msg})
	}
	_ = http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			note(fmt.Sprintf("%d %s %s", launch, req.Method, req.URL.Path))
		}
		switch {
		case req.Method == http.MethodPut && req.URL.Path == "/snapshot/load" && loadMode == loadBlock:
			<-req.Context().Done()
		case req.Method == http.MethodPut && req.URL.Path == "/snapshot/load" && loadMode == loadResumeAndDrop:
			var load snapshotLoad
			if err := json.NewDecoder(req.Body).Decode(&load); err != nil || !load.ResumeVM {
				fault(w, "expected a snapshot load with resume")
				return
			}
			if err := os.WriteFile(diskFile, []byte("changed by resumed guest"), 0o600); err != nil {
				fault(w, err.Error())
				return
			}
			note("restore changed the working disk")
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				os.Exit(5)
			}
			conn.Close()
		case req.Method == http.MethodPut && req.URL.Path == "/snapshot/load" && (loadMode == loadClockBlock || loadMode == loadClockFail):
			guestListener, err := net.Listen("unix", vsockSocket)
			if err != nil {
				fault(w, err.Error())
				return
			}
			mux := http.NewServeMux()
			mux.Handle(ownsandv1connect.NewGuestServiceHandler(restoreClockGuest{note: note, block: loadMode == loadClockBlock}))
			var protocols http.Protocols
			protocols.SetUnencryptedHTTP2(true)
			guest := &http.Server{Handler: mux, Protocols: &protocols}
			go guest.Serve(newVsockListener(guestListener))
			w.WriteHeader(http.StatusNoContent)
		case req.Method == http.MethodPut && req.URL.Path == "/snapshot/load":
			fault(w, "cannot load the snapshot")
		case req.Method == http.MethodPut && req.URL.Path == "/vsock" && launch > 1:
			fault(w, "fake cold boot stops here")
		case req.Method == http.MethodGet:
			w.Write([]byte("{}"))
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	os.Exit(0)
}

// readDiskHead returns the first bytes of the disk at path, as many as the
// content of the captured snapshot disk. The working disk of a cold boot is
// grown to a sparse file of the requested size, so reading it whole would
// read the whole hole.
func readDiskHead(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	head := make([]byte, len(capturedDisk))
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	return head[:n], nil
}

type createFixture struct {
	r    *Runtime
	spec vmruntime.Spec
	log  string
	logs *syncBuffer
}

// syncBuffer collects the structured log of the runtime, which writes from
// several goroutines.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// coldFallbackLog is the message that the runtime logs when it decides to
// boot the snapshot disk cold after a failed restore.
const coldFallbackLog = "booting the snapshot disk cold"

// requireNoColdFallback fails when the create decided on a cold boot.
func (f *createFixture) requireNoColdFallback(t *testing.T) {
	t.Helper()
	if strings.Contains(f.logs.String(), coldFallbackLog) {
		t.Fatal("the create fell back to a cold boot although its context had ended")
	}
}

// newCreateFixture returns a runtime whose firecracker is the fake API
// server, and a spec that is eligible for a memory-state restore.
func newCreateFixture(t *testing.T, loadMode string) *createFixture {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "firecracker")
	if err := os.Symlink(self, bin); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(t.TempDir(), "events.log")
	// The runtime starts the child with the environment of the test.
	t.Setenv(createAPIHelperEnv, "1")
	t.Setenv(createAPILogEnv, logPath)
	t.Setenv(createAPILoadEnv, loadMode)

	snap := t.TempDir()
	// The snapshot and the spec both request a disk of 1 GiB, the smallest
	// size that covers the snapshot disk, so the sizes match (a memory-state
	// restore needs equal sizes). The cold boot grows the working disk to a
	// sparse 1 GiB file, so tests read only its head (see readDiskHead).
	if err := os.WriteFile(filepath.Join(snap, snapDisk), []byte(capturedDisk), 0o600); err != nil {
		t.Fatal(err)
	}
	res := &ownsandv1.Resources{VcpuCount: 1, MemoryMib: 128, DiskGib: 1}
	vmsDir := t.TempDir()
	r := bareRuntime(Options{Binary: bin, VMsDir: vmsDir})
	logs := &syncBuffer{}
	r.logger = slog.New(slog.NewJSONHandler(logs, nil))
	// Delete stops a process that a failed assertion left behind.
	t.Cleanup(func() { r.Close() })
	return &createFixture{r: r, log: logPath, logs: logs, spec: vmruntime.Spec{
		SandboxID: "sbx", Dir: filepath.Join(vmsDir, "sbx"), GuestOS: ownsandv1.GuestOs_GUEST_OS_LINUX,
		NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_NONE, Resources: res, MemoryRestoreAllowed: true,
		Snapshot: &vmruntime.SnapshotSource{SnapshotID: "snap", Dir: snap, HasMemoryState: true, Resources: res},
	}}
}

func (f *createFixture) events(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(f.log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	text := strings.TrimSpace(string(b))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// create runs Create in a goroutine and returns the channel of its result.
func (f *createFixture) create(ctx context.Context) <-chan error {
	done := make(chan error, 1)
	go func() {
		defer close(done)
		_, err := f.r.Create(ctx, f.spec)
		done <- err
	}()
	return done
}

// stopCreateProcess ends the fake's blocked request so Create can clean up.
func (f *createFixture) stopCreateProcess(t *testing.T) {
	t.Helper()
	f.r.mu.Lock()
	v := f.r.vms[f.spec.SandboxID]
	f.r.mu.Unlock()
	if v == nil {
		return
	}
	v.mu.Lock()
	l := v.launch
	v.mu.Unlock()
	if l != nil {
		if _, err := l.signal(f.r.signalGroup); err != nil && !errors.Is(err, syscall.ESRCH) {
			t.Errorf("stop fake firecracker: %v", err)
		}
	}
}

// createResultDeadline bounds how long a test waits for a Create result and
// for the cleanup to join the Create goroutine. It only bounds a failing test,
// so a stalled Create fails here and not at the package timeout.
const createResultDeadline = 10 * time.Second

// receiveCreate returns the next Create result or fails the test when none
// arrives within createResultDeadline.
func receiveCreate[T any](t *testing.T, done <-chan T) T {
	t.Helper()
	timer := time.NewTimer(createResultDeadline)
	defer timer.Stop()
	select {
	case v, ok := <-done:
		if !ok {
			t.Fatal("create channel closed without a result")
		}
		return v
	case <-timer.C:
		t.Fatalf("Create returned no result within %s", createResultDeadline)
	}
	panic("unreachable")
}

// drainCreate drains the unread results and reports whether the Create
// goroutine closed the channel within the deadline.
func drainCreate[T any](done <-chan T, deadline time.Duration) bool {
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	for {
		select {
		case _, ok := <-done:
			if !ok {
				return true
			}
		case <-timer.C:
			return false
		}
	}
}

// killLaunchedProcesses force-kills every fake process that the events log
// names, without going through the runtime settings that a stalled Create
// worker may still read.
func (f *createFixture) killLaunchedProcesses() {
	b, err := os.ReadFile(f.log)
	if err != nil {
		return
	}
	for _, e := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var n, pid int
		if _, err := fmt.Sscanf(e, "launch %d pid %d", &n, &pid); err == nil && pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
}

// joinCreate waits for the Create goroutine to close done. When it stalls, it
// kills the fake processes so that Create can finish, and waits once more.
// It reports whether the goroutine finished. When it returns false the worker
// may still read f.r.signalGroup and f.r.stopTimeout, so the caller must not
// restore them: the cleanup reports the stall and the remaining cleanups, such
// as the runtime Close, still run.
func joinCreate[T any](t *testing.T, f *createFixture, done <-chan T) bool {
	t.Helper()
	if drainCreate(done, createResultDeadline) {
		return true
	}
	t.Errorf("Create did not finish within %s of the cleanup; killing the fake firecracker", createResultDeadline)
	f.killLaunchedProcesses()
	if drainCreate(done, createResultDeadline) {
		return true
	}
	t.Errorf("Create still stalled %s after the kill; leaving the stop settings stubbed", createResultDeadline)
	return false
}

func (f *createFixture) createWithSurvivingProcess(t *testing.T) (context.CancelFunc, <-chan error) {
	t.Helper()
	signalGroup, stopTimeout := f.r.signalGroup, f.r.stopTimeout
	f.r.signalGroup = func(int) error { return nil }
	// The fake stays alive. This only bounds how long Create waits for it to stop.
	f.r.stopTimeout = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := f.create(ctx)
	t.Cleanup(func() {
		cancel()
		// Drain any unread result and wait for the Create goroutine to
		// close the channel before restoring the stop settings for Close.
		// A stalled worker keeps the stubs: restoring them would race with
		// its reads.
		if joinCreate(t, f, done) {
			f.r.signalGroup = signalGroup
			f.r.stopTimeout = stopTimeout
		}
	})
	return cancel, done
}

// waitEvent blocks until the fake logged the event. The deadline only bounds
// a failing test; a passing test waits for the event itself.
func (f *createFixture) waitEvent(t *testing.T, event string) {
	t.Helper()
	f.waitEventBefore(t, event, time.Now().Add(30*time.Second))
}

func (f *createFixture) waitEventBefore(t *testing.T, event string, deadline time.Time) {
	t.Helper()
	for {
		for _, e := range f.events(t) {
			if e == event {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the fake firecracker never logged %q: %q", event, f.events(t))
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func (f *createFixture) launches(t *testing.T) int {
	n := 0
	for _, e := range f.events(t) {
		if strings.HasPrefix(e, "launch ") {
			n++
		}
	}
	return n
}

// firstPID returns the PID that the first fake process logged.
func (f *createFixture) firstPID(t *testing.T) int {
	t.Helper()
	for _, e := range f.events(t) {
		var n, pid int
		if _, err := fmt.Sscanf(e, "launch %d pid %d", &n, &pid); err == nil && n == 1 {
			return pid
		}
	}
	t.Fatal("the fake firecracker logged no launch")
	return 0
}

func (f *createFixture) registered() int {
	f.r.mu.Lock()
	defer f.r.mu.Unlock()
	return len(f.r.vms)
}

func requireProcessGone(t *testing.T, pid int) {
	t.Helper()
	// The runtime must reap the child before the PID disappears.
	if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
		t.Fatalf("process %d of the first launch still exists: %v", pid, err)
	}
}

func requireReleased(t *testing.T, f *createFixture) {
	t.Helper()
	if _, err := os.Stat(f.spec.Dir); !os.IsNotExist(err) {
		t.Fatalf("VM directory kept: %v", err)
	}
	if n := f.registered(); n != 0 {
		t.Fatalf("%d failed VMs still registered", n)
	}
}

// A create whose context ends during the snapshot load reports the context
// error, starts no replacement process and releases the VM.
func TestCreateContextEndedDuringRestoreStartsNoReplacement(t *testing.T) { //nolint:paralleltest // Not parallel: newCreateFixture changes the process environment.
	cases := []struct {
		name string
		want error
		// ctx returns the create context and the function that ends it.
		ctx func() (context.Context, func())
	}{
		{"canceled", context.Canceled, func() (context.Context, func()) {
			ctx, cancel := context.WithCancel(context.Background())
			return ctx, cancel
		}},
		{"deadline", context.DeadlineExceeded, func() (context.Context, func()) {
			// The test expires the deadline itself, once the load is in
			// flight, so no timer decides the order.
			m := newManualDeadlineContext()
			return m, m.expire
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newCreateFixture(t, loadBlock)
			ctx, end := tc.ctx()
			// Allow startup and process cleanup, with a deadline shorter
			// than the independent 60-second HTTP client timeout.
			const createTimeout = 25 * time.Second
			deadline := time.Now().Add(createTimeout)
			done := f.create(ctx)
			t.Cleanup(func() {
				end()
				select {
				case <-done:
				default:
					f.stopCreateProcess(t)
				}
				// Join Create before closing the runtime or removing fixture files.
				joinCreate(t, f, done)
			})
			f.waitEventBefore(t, "1 PUT /snapshot/load", deadline)
			end()
			timer := time.NewTimer(time.Until(deadline))
			defer timer.Stop()
			select {
			case err := <-done:
				if time.Now().After(deadline) {
					t.Fatalf("Create did not return within %s of starting", createTimeout)
				}
				if !errors.Is(err, tc.want) {
					t.Fatalf("create error = %v, want %v", err, tc.want)
				}
			case <-timer.C:
				t.Fatalf("Create did not return within %s of starting", createTimeout)
			}
			if n := f.launches(t); n != 1 {
				t.Fatalf("%d firecracker launches, want 1", n)
			}
			f.requireNoColdFallback(t)
			requireProcessGone(t, f.firstPID(t))
			requireReleased(t, f)
		})
	}
}

func TestCreateContextEndedDuringRestoreClock(t *testing.T) { //nolint:paralleltest // Not parallel: newCreateFixture changes the process environment.
	for _, tc := range []struct {
		name   string
		want   error
		retain bool
	}{
		{name: "canceled", want: context.Canceled},
		{name: "deadline", want: context.DeadlineExceeded},
		{name: "unconfirmed stop", want: context.Canceled, retain: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCreateFixture(t, loadClockBlock)
			signalGroup, stopTimeout := f.r.signalGroup, f.r.stopTimeout
			if tc.retain {
				f.r.signalGroup = func(int) error { return nil }
				f.r.stopTimeout = 20 * time.Millisecond
			}
			var parent context.Context
			var end func()
			if tc.want == context.DeadlineExceeded {
				deadline := newManualDeadlineContext()
				parent, end = deadline, deadline.expire
			} else {
				parent, end = context.WithCancel(context.Background())
			}
			type result struct {
				vm  vmruntime.VM
				err error
			}
			done := make(chan result, 1)
			go func() {
				m, err := f.r.Create(parent, f.spec)
				done <- result{vm: m, err: err}
				close(done)
			}()
			t.Cleanup(func() {
				end()
				// A stalled worker keeps the stubs: restoring them would race
				// with its reads.
				if joinCreate(t, f, done) {
					f.r.signalGroup, f.r.stopTimeout = signalGroup, stopTimeout
				}
			})
			f.waitEvent(t, "guest SetClock")
			end()
			select {
			case res := <-done:
				if res.vm != nil || !errors.Is(res.err, tc.want) {
					t.Fatalf("create returned VM=%v, error=%v, want nil VM and %v", res.vm != nil, res.err, tc.want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("create did not finish after the parent context ended")
			}
			if n := f.launches(t); n != 1 {
				t.Fatalf("%d firecracker launches, want 1", n)
			}
			f.requireNoColdFallback(t)
			pid := f.firstPID(t)
			if tc.retain {
				if err := syscall.Kill(pid, 0); err != nil {
					t.Fatalf("process %d did not survive the first stop: %v", pid, err)
				}
				if _, err := os.Stat(filepath.Join(f.spec.Dir, launchRecordFile)); err != nil {
					t.Fatalf("launch record missing after an unconfirmed stop: %v", err)
				}
				if n := f.registered(); n != 1 {
					t.Fatalf("%d VMs registered after an unconfirmed stop, want 1", n)
				}
				f.r.signalGroup, f.r.stopTimeout = signalGroup, stopTimeout
				if err := f.r.Delete(context.Background(), f.spec.SandboxID); err != nil {
					t.Fatalf("retry retained VM cleanup: %v", err)
				}
			}
			requireProcessGone(t, pid)
			requireReleased(t, f)
		})
	}
}

func TestCreateRestoreClockErrorWithLiveParent(t *testing.T) { //nolint:paralleltest // Not parallel: newCreateFixture changes the process environment.
	f := newCreateFixture(t, loadClockFail)
	m, err := f.r.Create(context.Background(), f.spec)
	if err != nil || m == nil {
		t.Fatalf("create returned VM=%v, error=%v, want a restored VM", m != nil, err)
	}
	if got := m.RestorePath(); got != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE {
		t.Fatalf("restore path = %v, want MEMORY_STATE", got)
	}
	if logs := f.logs.String(); !strings.Contains(logs, `"level":"WARN","msg":"set guest clock after memory restore failed"`) ||
		!strings.Contains(logs, "clock rejected") {
		t.Fatalf("missing clock RPC warning: %s", logs)
	}
	if n := f.launches(t); n != 1 {
		t.Fatalf("%d firecracker launches, want 1", n)
	}
}

// The firecracker process can end while the clock RPC runs, with a live
// context. The create must fail and release the VM; it must not return the
// dead VM, and it must not boot the snapshot disk cold.
func TestCreateProcessExitedDuringRestoreClock(t *testing.T) { //nolint:paralleltest // Not parallel: newCreateFixture changes the process environment.
	f := newCreateFixture(t, loadClockFail)
	f.r.setClock = func(_ context.Context, v *vm, _ time.Time) error {
		if err := syscall.Kill(v.launch.pid, syscall.SIGKILL); err != nil {
			t.Errorf("kill the fake firecracker: %v", err)
		}
		select {
		case <-v.exited:
		case <-time.After(5 * time.Second):
			t.Error("the runtime did not observe the process exit")
		}
		return errors.New("clock rpc: connection reset")
	}
	m, err := f.r.Create(context.Background(), f.spec)
	if m != nil || !errors.Is(err, errFirecrackerExitedDuringBoot) {
		t.Fatalf("create returned VM=%v, error=%v, want nil VM and %v", m != nil, err, errFirecrackerExitedDuringBoot)
	}
	if n := f.launches(t); n != 1 {
		t.Fatalf("%d firecracker launches, want 1", n)
	}
	f.requireNoColdFallback(t)
	requireProcessGone(t, f.firstPID(t))
	requireReleased(t, f)
}

// The context can end while the first process stops, after the restore failed
// with a live context.
func TestCreateContextEndedWhileStoppingFailedRestore(t *testing.T) { //nolint:paralleltest // Not parallel: newCreateFixture changes the process environment.
	f := newCreateFixture(t, loadFail)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	kill := f.r.signalGroup
	f.r.signalGroup = func(pid int) error {
		cancel()
		return kill(pid)
	}
	_, err := f.r.Create(ctx, f.spec)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("create error = %v, want a canceled context", err)
	}
	if n := f.launches(t); n != 1 {
		t.Fatalf("%d firecracker launches, want 1", n)
	}
	// The restore failed while the context was live, so the fallback log is
	// expected here; the launch count shows that no cold boot started.
	requireProcessGone(t, f.firstPID(t))
	requireReleased(t, f)
}

func TestCreateContextEndedAtFallbackLaunch(t *testing.T) { //nolint:paralleltest // Not parallel: newCreateFixture changes the process environment.
	cases := []struct {
		name string
		ctx  func() (context.Context, func())
		want error
	}{
		{"canceled", func() (context.Context, func()) {
			ctx, cancel := context.WithCancel(context.Background())
			return ctx, cancel
		}, context.Canceled},
		{"deadline", func() (context.Context, func()) {
			ctx := newManualDeadlineContext()
			return ctx, ctx.expire
		}, context.DeadlineExceeded},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newCreateFixture(t, loadResumeAndDrop)
			ctx, end := tc.ctx()
			t.Cleanup(end)
			launch := f.r.launchProcess
			attempts, starts := 0, 0
			f.r.launchProcess = func(ctx context.Context, cmd *exec.Cmd) error {
				attempts++
				if attempts == 2 {
					disk, err := readDiskHead(filepath.Join(cmd.Dir, diskFile))
					if err != nil || string(disk) != capturedDisk {
						t.Errorf("fallback working disk = %q, err = %v", disk, err)
					}
					end()
					// Create hands the launcher a context derived from the
					// caller's. A caller context that is not a standard
					// library cancelation context (the manual deadline one)
					// reaches the derived context from another goroutine, so
					// the launcher could still see it live. Gate the launch
					// on the derived context observing the end.
					select {
					case <-ctx.Done():
					case <-time.After(5 * time.Second):
						t.Error("the launch context did not observe the end of the create context")
					}
				}
				err := launch(ctx, cmd)
				if cmd.Process != nil {
					starts++
				}
				return err
			}

			_, err := f.r.Create(ctx, f.spec)
			if !errors.Is(err, tc.want) {
				t.Fatalf("create error = %v, want %v", err, tc.want)
			}
			if attempts != 2 || starts != 1 {
				t.Fatalf("launch attempts = %d, processes started = %d, want 2 and 1", attempts, starts)
			}
			saved, err := os.ReadFile(filepath.Join(f.spec.Snapshot.Dir, snapDisk))
			if err != nil || string(saved) != capturedDisk {
				t.Fatalf("saved snapshot disk = %q, err = %v", saved, err)
			}
			requireProcessGone(t, f.firstPID(t))
			requireReleased(t, f)
		})
	}
}

// When the first process does not exit, the cleanup keeps the registration
// and the directory so that Close and the next agent start can stop it, and
// Create still reports the context error.
func TestCreateContextEndedKeepsVMWhenProcessSurvives(t *testing.T) { //nolint:paralleltest // Not parallel: newCreateFixture changes the process environment.
	f := newCreateFixture(t, loadBlock)
	cancel, done := f.createWithSurvivingProcess(t)
	f.waitEvent(t, "1 PUT /snapshot/load")
	cancel()
	if err := receiveCreate(t, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("create error = %v, want a canceled context", err)
	}
	f.requireNoColdFallback(t)
	if n := f.launches(t); n != 1 {
		t.Fatalf("%d firecracker launches, want 1", n)
	}
	if _, err := os.Stat(f.spec.Dir); err != nil {
		t.Fatalf("VM directory not kept: %v", err)
	}
	if n := f.registered(); n != 1 {
		t.Fatalf("%d VMs registered, want the 1 with the surviving process", n)
	}
}

func TestCreateContextEndedReapsSurvivingProcessOnEarlyExit(t *testing.T) { //nolint:paralleltest // Not parallel: newCreateFixture changes the process environment.
	cases := []struct {
		name          string
		receiveResult bool
	}{
		{name: "after_result", receiveResult: true},
		{name: "in_flight", receiveResult: false},
	}
	for _, tc := range cases {
		// Keep the VM root alive until the parent checks what Close removed.
		vmsDir := t.TempDir()
		var f *createFixture
		var pid int
		if ok := t.Run(tc.name, func(t *testing.T) {
			f = newCreateFixture(t, loadBlock)
			f.r.opts.VMsDir = vmsDir
			f.spec.Dir = filepath.Join(vmsDir, f.spec.SandboxID)
			var done <-chan error
			// Observe the state after the Create cleanup and before Close.
			t.Cleanup(func() {
				select {
				case _, ok := <-done:
					if ok {
						t.Error("create result still pending before runtime close")
					}
				default:
					t.Error("create still running before runtime close")
				}
				if _, err := os.Stat(f.spec.Dir); err != nil {
					t.Errorf("VM directory before runtime close: %v", err)
				}
				if n := f.registered(); n != 1 {
					t.Errorf("%d VMs registered before runtime close, want 1", n)
				}
			})
			cancel, done := f.createWithSurvivingProcess(t)
			f.waitEvent(t, "1 PUT /snapshot/load")
			pid = f.firstPID(t)
			select {
			case err := <-done:
				t.Fatalf("create returned before cancellation: %v", err)
			default:
			}
			if tc.receiveResult {
				cancel()
				if err := receiveCreate(t, done); !errors.Is(err, context.Canceled) {
					t.Fatalf("create error = %v, want a canceled context", err)
				}
			}
			// Run the same cleanup as a fatal assertion and let the parent
			// check the child after this subtest returns.
			t.SkipNow()
		}); ok && f != nil {
			requireProcessGone(t, pid)
			if n := f.registered(); n != 0 {
				t.Errorf("%s: %d VMs still registered after runtime close", tc.name, n)
			}
			if _, err := os.Stat(vmsDir); err != nil {
				t.Errorf("%s: VM root after runtime close: %v", tc.name, err)
			}
			if _, err := os.Stat(f.spec.Dir); !os.IsNotExist(err) {
				t.Errorf("%s: VM directory after runtime close: want absence, stat error = %v", tc.name, err)
			}
		}
	}
}

// A snapshot-load error with a live context still stops the process of the
// attempt and boots the snapshot disk cold with a new process.
func TestCreateLoadErrorWithLiveContextBootsCold(t *testing.T) { //nolint:paralleltest // Not parallel: newCreateFixture changes the process environment.
	f := newCreateFixture(t, loadResumeAndDrop)
	launch := f.r.launchProcess
	starts := 0
	f.r.launchProcess = func(ctx context.Context, cmd *exec.Cmd) error {
		err := launch(ctx, cmd)
		if cmd.Process != nil {
			starts++
		}
		return err
	}
	_, err := f.r.Create(context.Background(), f.spec)
	if err == nil {
		t.Fatal("create succeeded although the fake cold boot ends in an error")
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("create error = %v, want no context error", err)
	}
	if starts != 2 {
		t.Fatalf("%d firecracker launches, want 2 (restore, then cold boot)", starts)
	}
	if !strings.Contains(f.logs.String(), coldFallbackLog) {
		t.Fatal("the create did not log the cold-boot fallback")
	}
	events := f.events(t)
	for _, want := range []string{"restore changed the working disk", "fallback disk: " + capturedDisk, "2 PUT /drives/rootfs"} {
		if !slices.Contains(events, want) {
			t.Fatalf("missing event %q: %q", want, events)
		}
	}
	saved, err := os.ReadFile(filepath.Join(f.spec.Snapshot.Dir, snapDisk))
	if err != nil || string(saved) != capturedDisk {
		t.Fatalf("saved snapshot disk = %q, err = %v", saved, err)
	}
	requireProcessGone(t, f.firstPID(t))
	requireReleased(t, f)
}

func TestCreateFallbackCopyFailureReleasesVM(t *testing.T) { //nolint:paralleltest // Not parallel: newCreateFixture changes the process environment.
	f := newCreateFixture(t, loadFail)
	kill := f.r.signalGroup
	removeSnapshot := sync.OnceFunc(func() {
		if err := os.Remove(filepath.Join(f.spec.Snapshot.Dir, snapDisk)); err != nil {
			t.Errorf("remove snapshot before fallback: %v", err)
		}
	})
	f.r.signalGroup = func(pid int) error {
		removeSnapshot()
		return kill(pid)
	}
	_, err := f.r.Create(context.Background(), f.spec)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("create error = %v, want missing snapshot disk", err)
	}
	if n := f.launches(t); n != 1 {
		t.Fatalf("%d firecracker launches, want 1", n)
	}
	requireProcessGone(t, f.firstPID(t))
	requireReleased(t, f)
}

// gateLaunch makes the launch hook start the real child and then hold the
// create until the test opens the gate, so the child is running but not yet
// published to the VM. It returns the channel that receives the PID of the
// held child and the function that opens the gate.
func (f *createFixture) gateLaunch(t *testing.T) (<-chan int, func()) {
	t.Helper()
	launch := f.r.launchProcess
	held := make(chan int, 1)
	gate := make(chan struct{})
	var once sync.Once
	f.r.launchProcess = func(ctx context.Context, cmd *exec.Cmd) error {
		if err := launch(ctx, cmd); err != nil {
			return err
		}
		held <- cmd.Process.Pid
		<-gate
		return nil
	}
	open := func() { once.Do(func() { close(gate) }) }
	// A failed assertion must not leave the create blocked on the gate.
	t.Cleanup(open)
	return held, open
}

// requireStillBlocked fails when done received a result within a short pause.
// It bounds a negative check, so a teardown that wrongly returns early is
// caught while a correct one only costs the pause.
func requireStillBlocked[T any](t *testing.T, done <-chan T, what string) {
	t.Helper()
	select {
	case v := <-done:
		t.Fatalf("%s returned (%v) while an admitted create still held an unpublished child", what, v)
	case <-time.After(100 * time.Millisecond):
	}
}

// Close must not report success, or remove the VM directory, while an
// admitted create may still publish a live child: it cancels the create,
// waits until the create stopped the child that the launcher started, and
// only then returns.
func TestCloseWaitsForCreateHoldingUnpublishedChild(t *testing.T) { //nolint:paralleltest // Not parallel: newCreateFixture changes the process environment.
	f := newCreateFixture(t, loadBlock)
	held, open := f.gateLaunch(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	created := f.create(ctx)
	pid := receiveCreate(t, held)

	// The child runs, but the create has not published it, so the VM has no
	// process that a stop could signal.
	cancel()
	closed := make(chan error, 1)
	go func() { closed <- f.r.Close() }()
	// Close admits no further create once it started to tear down.
	deadline := time.Now().Add(createResultDeadline)
	for {
		if f.r.creates.Closed() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Close did not start within the deadline")
		}
		time.Sleep(time.Millisecond)
	}
	requireStillBlocked(t, closed, "Close")
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("held child %d is gone before the create published it: %v", pid, err)
	}

	open()
	if err := receiveCreate(t, closed); err != nil {
		t.Fatalf("Close error = %v, want nil", err)
	}
	// Close succeeded, so the child must already be stopped and confirmed,
	// and the VM directory removed.
	requireProcessGone(t, pid)
	if err := receiveCreate(t, created); !errors.Is(err, context.Canceled) {
		t.Fatalf("create error = %v, want a canceled context", err)
	}
	requireReleased(t, f)
	if _, err := f.r.Create(context.Background(), f.spec); !errors.Is(err, errRuntimeClosed) {
		t.Fatalf("create after Close error = %v, want errRuntimeClosed", err)
	}
}

// Delete of one sandbox waits for the admitted create of that sandbox in the
// same way, and leaves the creates of other sandboxes alone.
func TestDeleteWaitsForCreateHoldingUnpublishedChild(t *testing.T) { //nolint:paralleltest // Not parallel: newCreateFixture changes the process environment.
	f := newCreateFixture(t, loadBlock)
	held, open := f.gateLaunch(t)
	created := f.create(context.Background())
	pid := receiveCreate(t, held)

	// Delete of another sandbox does not wait for this create.
	if err := f.r.Delete(context.Background(), "other"); err != nil {
		t.Fatalf("Delete of another sandbox error = %v", err)
	}

	deleted := make(chan error, 1)
	go func() { deleted <- f.r.Delete(context.Background(), f.spec.SandboxID) }()
	requireStillBlocked(t, deleted, "Delete")
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("held child %d is gone before the create published it: %v", pid, err)
	}

	open()
	if err := receiveCreate(t, deleted); err != nil {
		t.Fatalf("Delete error = %v, want nil", err)
	}
	requireProcessGone(t, pid)
	if err := receiveCreate(t, created); !errors.Is(err, context.Canceled) {
		t.Fatalf("create error = %v, want a canceled context", err)
	}
	requireReleased(t, f)
}
