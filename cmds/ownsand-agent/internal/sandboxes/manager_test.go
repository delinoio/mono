// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type fakeVM struct {
	id     string
	exited chan struct{}
	once   sync.Once
	// dial, when set, connects to a fake guest helper. Without it the VM has
	// no guest.
	dial func(context.Context) (net.Conn, error)
}

func (v *fakeVM) SandboxID() string { return v.id }
func (v *fakeVM) Dial(ctx context.Context) (net.Conn, error) {
	if v.dial != nil {
		return v.dial(ctx)
	}
	return nil, errors.New("fake VM has no guest")
}
func (v *fakeVM) RestorePath() ownsandv1.SandboxRestorePath {
	return ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_BASE_IMAGE
}
func (v *fakeVM) Exited() <-chan struct{} { return v.exited }
func (v *fakeVM) stop()                   { v.once.Do(func() { close(v.exited) }) }

type fakeRuntime struct {
	mu        sync.Mutex
	kind      config.RuntimeKind
	vms       map[string]*fakeVM
	paused    map[string]bool
	createErr error
	block     chan struct{}
	// guestDial, when set, becomes the Dial of every VM that Create returns.
	guestDial func(context.Context) (net.Conn, error)

	snapshotCalls int
	// lastMoveDeadline and lastMoveHasDeadline record the deadline of the
	// context of the latest Pause or Resume call.
	lastMoveDeadline    time.Time
	lastMoveHasDeadline bool
	// snapStarted and snapBlock, when set, make Snapshot signal that the
	// capture started and wait until snapBlock is closed.
	snapStarted chan struct{}
	snapBlock   chan struct{}
	// snapshotErr, when set, makes Snapshot fail after it wrote its content,
	// like a runtime whose resume failed after a completed capture.
	snapshotErr error
	// snapshotSourceState is the SourceState that Snapshot returns with
	// snapshotErr, like a runtime that paused the source and could not resume
	// it (PAUSED). The fake does not pause the VM for this outcome.
	snapshotSourceState     ownsandv1.SandboxState
	snapshotSourceUncertain bool
	// snapshotViaHelper makes Snapshot behave like the macOS and Hyper-V
	// runtimes: it runs the capture through vmruntime.SnapshotWithPause, with
	// the Pause and Resume of the fake, so a resumeErr models a rejected
	// resume that leaves the VM paused.
	snapshotViaHelper bool
	// runningErr, when set, makes Running fail like a runtime whose VM
	// inventory is incomplete; it still returns the IDs it knows.
	runningErr error
	// deleteFails is the number of Delete calls that fail before one works.
	deleteFails int
	deleteCalls int
	// onDelete, when set, runs at the start of every Delete with the sandbox
	// ID, outside the fake's lock, like time that passes while a VM stop is
	// blocked.
	onDelete func(id string)
	// deleteStarted and deleteBlock, when set, make Delete signal that the
	// stop started and wait until deleteBlock is closed, like a VM stop that
	// is still running.
	deleteStarted chan struct{}
	deleteBlock   chan struct{}
	// deleteGates holds per-sandbox gates: Delete of a sandbox with a gate
	// waits until that gate is closed, independently of the other sandboxes
	// and of deleteBlock. gateDelete registers a gate.
	deleteGates map[string]*deleteGate
	// pauseErr and resumeErr, when set, make Pause and Resume fail.
	pauseErr  error
	resumeErr error
	// beforePauseResume runs when a pause or resume reaches the runtime.
	beforePauseResume func()
	// pauseCalls and resumeCalls count the Pause and Resume calls that
	// reached the fake, including failing ones.
	pauseCalls  int
	resumeCalls int
	// onCreate, when set, runs in Create after the VM started.
	onCreate func(spec vmruntime.Spec)
	// createStarted signals that Create reached the gate before VM startup.
	createStarted chan struct{}
	// files holds the sandbox IDs whose runtime files exist. Create adds an
	// ID, a successful Delete removes it, and a test adds an ID to model the
	// files that a lost VM leaves behind.
	files  map[string]bool
	starts int // Create calls, counted before any block or error
}

func (r *fakeRuntime) startCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.starts
}

func (r *fakeRuntime) snapshotCallCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.snapshotCalls
}

func newFakeRuntime(t *testing.T) *fakeRuntime {
	rt := &fakeRuntime{kind: config.RuntimeKindProcess, vms: map[string]*fakeVM{}, paused: map[string]bool{}, files: map[string]bool{}}
	// Keep VMs in the inventory across simulated restarts. At final cleanup,
	// signal any VMs that Delete did not already stop, even if the test
	// replaced this runtime.
	t.Cleanup(func() {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		for _, vm := range rt.vms {
			vm.stop()
		}
	})
	return rt
}

func (r *fakeRuntime) Kind() config.RuntimeKind { return r.kind }
func (r *fakeRuntime) Capabilities(context.Context) vmruntime.Capabilities {
	return vmruntime.Capabilities{}
}
func (r *fakeRuntime) Create(ctx context.Context, spec vmruntime.Spec) (vmruntime.VM, error) {
	r.mu.Lock()
	r.starts++
	r.mu.Unlock()
	if r.block != nil {
		if r.createStarted != nil {
			close(r.createStarted)
		}
		select {
		case <-r.block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if r.createErr != nil {
		return nil, r.createErr
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	v := &fakeVM{id: spec.SandboxID, exited: make(chan struct{}), dial: r.guestDial}
	r.vms[spec.SandboxID] = v
	if r.onCreate != nil {
		r.onCreate(spec)
	}
	r.files[spec.SandboxID] = true
	return v, nil
}
func (r *fakeRuntime) Pause(ctx context.Context, vm vmruntime.VM) error {
	if r.beforePauseResume != nil {
		r.beforePauseResume()
	}
	r.mu.Lock()
	r.pauseCalls++
	r.lastMoveDeadline, r.lastMoveHasDeadline = ctx.Deadline()
	r.mu.Unlock()
	if r.pauseErr != nil {
		return r.pauseErr
	}
	r.mu.Lock()
	r.paused[vm.SandboxID()] = true
	r.mu.Unlock()
	return nil
}
func (r *fakeRuntime) Resume(ctx context.Context, vm vmruntime.VM) error {
	if r.beforePauseResume != nil {
		r.beforePauseResume()
	}
	r.mu.Lock()
	r.resumeCalls++
	r.lastMoveDeadline, r.lastMoveHasDeadline = ctx.Deadline()
	r.mu.Unlock()
	if r.resumeErr != nil {
		return r.resumeErr
	}
	r.mu.Lock()
	r.paused[vm.SandboxID()] = false
	r.mu.Unlock()
	return nil
}
func (r *fakeRuntime) Snapshot(ctx context.Context, vm vmruntime.VM, dir string) (vmruntime.SnapshotInfo, error) {
	r.mu.Lock()
	r.snapshotCalls++
	r.mu.Unlock()
	if r.snapStarted != nil {
		close(r.snapStarted)
		<-r.snapBlock
	}
	capture := func() (vmruntime.SnapshotInfo, error) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return vmruntime.SnapshotInfo{}, fmt.Errorf("create fake snapshot directory: %w", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "disk"), []byte("disk"), 0o600); err != nil {
			return vmruntime.SnapshotInfo{}, fmt.Errorf("write fake snapshot disk: %w", err)
		}
		r.mu.Lock()
		snapshotErr := r.snapshotErr
		outcome := vmruntime.SnapshotInfo{SourceState: r.snapshotSourceState, SourceStateUncertain: r.snapshotSourceUncertain}
		r.mu.Unlock()
		if snapshotErr != nil {
			return outcome, snapshotErr
		}
		return vmruntime.SnapshotInfo{SizeBytes: 4}, nil
	}
	if !r.snapshotViaHelper {
		return capture()
	}
	r.mu.Lock()
	wasPaused := r.paused[vm.SandboxID()]
	r.mu.Unlock()
	return vmruntime.SnapshotWithPause(slog.New(slog.NewTextHandler(io.Discard, nil)), vm.SandboxID(), wasPaused,
		func() error { return r.Pause(ctx, vm) },
		func() error { return r.Resume(ctx, vm) },
		capture)
}
func (r *fakeRuntime) Delete(_ context.Context, id string) error {
	if r.onDelete != nil {
		r.onDelete(id)
	}
	r.mu.Lock()
	r.deleteCalls++
	if gate := r.deleteGates[id]; gate != nil {
		r.mu.Unlock()
		gate.enter()
		r.mu.Lock()
	}
	if r.deleteBlock != nil {
		started, block := r.deleteStarted, r.deleteBlock
		r.deleteStarted = nil
		r.mu.Unlock()
		if started != nil {
			close(started)
		}
		<-block
		r.mu.Lock()
	}
	if r.deleteFails > 0 {
		r.deleteFails--
		r.mu.Unlock()
		return errors.New("injected stop failure")
	}
	v := r.vms[id]
	delete(r.vms, id)
	delete(r.files, id)
	r.mu.Unlock()
	if v != nil {
		v.stop()
	}
	return nil
}

// deleteGate holds the Delete of one sandbox until release is called.
type deleteGate struct {
	reached chan struct{}
	open    chan struct{}
	once    sync.Once
	opened  sync.Once
}

// enter signals that a Delete reached the gate and waits until it is open.
func (g *deleteGate) enter() {
	g.once.Do(func() { close(g.reached) })
	<-g.open
}

// release opens the gate. It is safe to call more than once.
func (g *deleteGate) release() { g.opened.Do(func() { close(g.open) }) }

// gateDelete makes the runtime Delete of the sandbox id wait on a gate of its
// own. Call it before the delete starts.
func (r *fakeRuntime) gateDelete(id string) *deleteGate {
	g := &deleteGate{reached: make(chan struct{}), open: make(chan struct{})}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.deleteGates == nil {
		r.deleteGates = map[string]*deleteGate{}
	}
	r.deleteGates[id] = g
	return g
}

func (r *fakeRuntime) hasFiles(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.files[id]
}

// Running lists the VMs whose process is still alive, like the runtimes that
// skip a VM with a closed exit channel. An exited VM keeps its handle and
// files in the fake until Delete removes them.
func (r *fakeRuntime) Running(context.Context) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var ids []string
	for id, v := range r.vms {
		select {
		case <-v.exited:
			continue
		default:
		}
		ids = append(ids, id)
	}
	return ids, r.runningErr
}
func (r *fakeRuntime) Close() error { return nil }

type outbox struct {
	mu      sync.Mutex
	entries []*ownsandv1.SandboxStateEntry
}

func (o *outbox) SendSandboxUpdate(e *ownsandv1.SandboxStateEntry) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.entries = append(o.entries, e)
	return true
}

func (o *outbox) states(id string) []ownsandv1.SandboxState {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out []ownsandv1.SandboxState
	for _, e := range o.entries {
		if e.GetSandboxId() == id && (len(out) == 0 || out[len(out)-1] != e.GetState()) {
			out = append(out, e.GetState())
		}
	}
	return out
}

// entriesOf returns every update sent for the sandbox, in send order. Unlike
// states it does not collapse adjacent equal states, so a duplicate
// publication stays visible. Updates of other sandboxes are ignored.
func (o *outbox) entriesOf(id string) []*ownsandv1.SandboxStateEntry {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out []*ownsandv1.SandboxStateEntry
	for _, e := range o.entries {
		if e.GetSandboxId() == id {
			out = append(out, e)
		}
	}
	return out
}

// requireEntryStates checks the exact state sequence of the updates without
// collapsing adjacent equal states.
func requireEntryStates(t *testing.T, entries []*ownsandv1.SandboxStateEntry, want []ownsandv1.SandboxState) {
	t.Helper()
	got := make([]ownsandv1.SandboxState, len(entries))
	for i, e := range entries {
		got[i] = e.GetState()
	}
	requireStates(t, got, want)
}

type execs struct {
	mu      sync.Mutex
	running map[string]bool
	ended   map[string]ownsandv1.SandboxEndReason
	// calls counts the SandboxEnded notifications of each sandbox.
	calls map[string]int
}

func (e *execs) HasRunningExec(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running[id]
}
func (e *execs) SandboxEnded(id string, r ownsandv1.SandboxEndReason) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ended[id] = r
	if e.calls == nil {
		e.calls = map[string]int{}
	}
	e.calls[id]++
}

func (e *execs) endedCalls(id string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.calls[id]
}

type env struct {
	t   *testing.T
	st  *store.Store
	rt  *fakeRuntime
	clk *clock
	m   *Manager
	out *outbox
	ex  *execs
	// logger is the manager logger; nil selects the default logger.
	logger *slog.Logger
	// closeBound bounds the manager Close in restart and in the test cleanup;
	// zero selects waitStateTimeout.
	closeBound time.Duration

	freeDiskCalls atomic.Int64
}

// removeAllAndWipe includes the store wipe that follows successful runtime
// deletion during authenticated device removal.
func (e *env) removeAllAndWipe(ctx context.Context) error {
	cleanup, err := e.st.LockCleanup(ctx)
	if err != nil {
		return err
	}
	defer cleanup.Close()
	if err := e.m.RemoveAll(ctx); err != nil {
		return err
	}
	return cleanup.WipeLocalData()
}

func newEnv(t *testing.T) *env { return newEnvWithLogger(t, nil) }

// newEnvWithLogger is newEnv with a manager logger that a test can read.
func newEnvWithLogger(t *testing.T, logger *slog.Logger) *env {
	requireTrustedProcess(t)
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, st: st, rt: newFakeRuntime(t), clk: &clock{now: time.Now()}, out: &outbox{}, ex: &execs{running: map[string]bool{}, ended: map[string]ownsandv1.SandboxEndReason{}}, logger: logger}
	e.restart()
	return e
}

func (e *env) restart() {
	e.t.Helper()
	// Stop before a replacement shares the store and the runtime with a
	// manager that still has background work.
	if err := e.closeForRestart(); err != nil {
		e.t.Fatal(err)
	}
	m, err := New(context.Background(), Options{
		Store:   e.st,
		Runtime: e.rt,
		Now:     e.clk.Now,
		Logger:  e.logger,
		FreeDisk: func() (int64, error) {
			e.freeDiskCalls.Add(1)
			return 1 << 50, nil
		},
	})
	if err != nil {
		e.t.Fatal(err)
	}
	m.SetOutbox(e.out)
	m.SetExecTracker(e.ex)
	e.m = m
	// Cleanup runs before the runtime signals VM exits and before the store
	// directory is removed. Close waits for background ends that write records.
	// The wait is bounded: an end that blocks on a command lock that a
	// regression never released must fail the test and not hang the package.
	e.t.Cleanup(func() {
		if err := closeWithin(m, e.closeTimeout()); err != nil {
			e.t.Error(err)
		}
	})
}

// closeForRestart closes the current manager, if there is one, within the
// bound of the fixture.
func (e *env) closeForRestart() error {
	if e.m == nil {
		return nil
	}
	return closeWithin(e.m, e.closeTimeout())
}

func (e *env) closeTimeout() time.Duration {
	if e.closeBound == 0 {
		return waitStateTimeout
	}
	return e.closeBound
}

// closeWithin closes the manager and reports an error when Close does not
// return within bound. A timed-out Close keeps running in its goroutine and
// returns once the blocked background end can finish.
func closeWithin(m *Manager, bound time.Duration) error {
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		m.Close()
	}()
	timer := time.NewTimer(bound)
	defer timer.Stop()
	select {
	case <-closed:
		return nil
	case <-timer.C:
		return fmt.Errorf("manager Close did not return within %v: a background end is blocked, probably on a command lock that was never released", bound)
	}
}

// TestRestartBoundsBlockedClose checks that the step before a restart reports a
// background worker that does not stop, and that a restart completes after the
// worker finishes.
func TestRestartBoundsBlockedClose(t *testing.T) {
	const bound = 200 * time.Millisecond
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	// The gate holds the exit watcher after Close started to wait for it.
	admitted, gate := make(chan struct{}), make(chan struct{})
	e.m.afterExitWatcherAdmitted = func() {
		close(admitted)
		<-gate
	}
	release := sync.OnceFunc(func() { close(gate) })
	// Runs before the manager Close of newEnv.
	t.Cleanup(release)
	e.stopVM(id)
	select {
	case <-admitted:
	case <-time.After(waitStateTimeout):
		t.Fatalf("the exit watcher was not admitted within %v", waitStateTimeout)
	}

	old := e.m
	e.closeBound = bound
	if err := e.closeForRestart(); err == nil || !strings.Contains(err.Error(), "did not return within 200ms") {
		t.Fatalf("closeForRestart = %v, want a blocked-Close error", err)
	}

	release()
	e.closeBound = 0
	e.restart()
	if e.m == old {
		t.Fatal("restart kept the old manager")
	}
}

var limits = &ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 4096, DiskGib: 20, VcpuOvercommitPercent: 100}

func (e *env) createCmd(vcpu int32, idle, max time.Duration) *ownsandv1.CreateSandboxCommand {
	e.t.Helper()
	id, err := uuidv7.NewString()
	if err != nil {
		e.t.Fatalf("generate sandbox ID for create: %v", err)
	}
	return &ownsandv1.CreateSandboxCommand{
		SandboxId:   id,
		Source:      &ownsandv1.CreateSandboxCommand_BaseImage{BaseImage: ownsandv1.BaseImage_BASE_IMAGE_LINUX},
		Resources:   &ownsandv1.Resources{VcpuCount: vcpu, MemoryMib: 512, DiskGib: 1},
		NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_NONE,
		GuestOs:     ownsandv1.GuestOs_GUEST_OS_LINUX,
		IdleTtl:     durationpb.New(idle),
		MaxTtl:      durationpb.New(max),
		CreateTime:  timestamppb.New(e.clk.Now()),
		MaxDeadline: timestamppb.New(e.clk.Now().Add(max)),
		Limits:      limits,
	}
}

func (e *env) create(idle, max time.Duration) *ownsandv1.SandboxStateEntry {
	e.t.Helper()
	entry, err := e.m.Create(context.Background(), e.createCmd(1, idle, max))
	if err != nil {
		e.t.Fatal(err)
	}
	return entry
}

const waitStateTimeout = 30 * time.Second

func waitState(t *testing.T, m *Manager, id string, want ownsandv1.SandboxState) {
	t.Helper()
	if err := pollSandboxState(func() ownsandv1.SandboxState {
		state, _ := m.State(id)
		return state
	}, want); err != nil {
		t.Fatal(err)
	}
}

func pollSandboxState(readState func() ownsandv1.SandboxState, want ownsandv1.SandboxState) error {
	return pollSandboxStateWithin(readState, want, waitStateTimeout)
}

// pollSandboxStateWithin polls until the state is want or bound passes.
func pollSandboxStateWithin(readState func() ownsandv1.SandboxState, want ownsandv1.SandboxState, bound time.Duration) error {
	deadline := time.Now().Add(bound)
	for time.Now().Before(deadline) {
		if readState() == want {
			return nil
		}
		time.Sleep(5 * time.Millisecond)
	}
	if state := readState(); state != want {
		return fmt.Errorf("sandbox state %v, want %v", state, want)
	}
	return nil
}

func TestPollSandboxState(t *testing.T) {
	t.Parallel()
	const (
		running  = ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
		deleting = ownsandv1.SandboxState_SANDBOX_STATE_DELETING
		deleted  = ownsandv1.SandboxState_SANDBOX_STATE_DELETED
	)
	for _, tc := range []struct {
		name       string
		finalState ownsandv1.SandboxState
		wantError  string
	}{
		{name: "final read matches", finalState: deleted},
		{
			name:       "final state appears in timeout error",
			finalState: deleting,
			wantError:  "sandbox state SANDBOX_STATE_DELETING, want SANDBOX_STATE_DELETED",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				err := pollSandboxState(func() ownsandv1.SandboxState {
					if time.Since(start) < 30*time.Second {
						return running
					}
					return tc.finalState
				}, deleted)
				if elapsed := time.Since(start); elapsed != 30*time.Second {
					t.Errorf("polling took %v, want 30s", elapsed)
				}
				if tc.wantError == "" {
					if err != nil {
						t.Fatalf("final read: %v", err)
					}
				} else if err == nil || err.Error() != tc.wantError {
					t.Fatalf("timeout error = %v, want %q", err, tc.wantError)
				}
			})
		})
	}
}

func endReason(m *Manager, id string) ownsandv1.SandboxEndReason {
	for _, e := range m.Entries() {
		if e.GetSandboxId() == id {
			return e.GetEndReason()
		}
	}
	return 0
}

func TestWithRunning(t *testing.T) {
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	called := false
	if !e.m.WithRunning(id, func() { called = true }) || !called {
		t.Fatal("WithRunning skipped a running sandbox")
	}
	unknown, _ := uuidv7.NewString()
	if e.m.WithRunning(unknown, func() { t.Fatal("called for an unknown sandbox") }) {
		t.Fatal("WithRunning accepted an unknown sandbox")
	}
	if _, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: id}); err != nil {
		t.Fatal(err)
	}
	if e.m.WithRunning(id, func() { t.Fatal("called for a deleted sandbox") }) {
		t.Fatal("WithRunning accepted a deleted sandbox")
	}
}

func entry2src() *ownsandv1.CreateSandboxCommand_BaseImage {
	return &ownsandv1.CreateSandboxCommand_BaseImage{BaseImage: ownsandv1.BaseImage_BASE_IMAGE_LINUX}
}

// blockRecord makes every later save of the sandbox record fail: it replaces
// the record file with a non-empty directory, which the atomic rename cannot
// overwrite.
func blockRecord(t *testing.T, st *store.Store, id string) {
	t.Helper()
	path := st.Path(store.SandboxesDir, id+".json")
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func unblockRecord(t *testing.T, st *store.Store, id string) {
	t.Helper()
	if err := os.RemoveAll(st.Path(store.SandboxesDir, id+".json")); err != nil {
		t.Fatal(err)
	}
}

func requireInternal(t *testing.T, err error) {
	t.Helper()
	var ce *CommandError
	if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
		t.Fatalf("want an internal error, got %v", err)
	}
}

// failRevisions makes every later revision write fail, and returns the
// function that repairs the store. A directory in place of agent.json makes
// the store unable to read the file that holds the revision counter; the
// fault does not depend on directory permissions, and the sandbox record
// directory stays writable, so only the revision persistence fails. The
// repair is idempotent, and the cleanup also covers a failed assertion.
func failRevisions(t *testing.T, st *store.Store) (restore func()) {
	t.Helper()
	agentFile := st.Path(store.AgentFile)
	saved := agentFile + ".saved"
	if err := os.Rename(agentFile, saved); err != nil {
		t.Error(err)
		return func() {}
	}
	if err := os.Mkdir(agentFile, 0o700); err != nil {
		t.Error(err)
		return func() {}
	}
	restore = func() {
		if _, err := os.Stat(saved); err != nil {
			return
		}
		// On Windows, a background end retry that reads the directory at
		// the same moment holds a handle on it, and the removal fails with
		// "being used by another process". Retry until the handle closes.
		// Remove this loop only if the manager stops reading the agent file
		// from a goroutine that outlives the failed operation.
		var removeErr error
		for deadline := time.Now().Add(5 * time.Second); ; {
			if removeErr = os.Remove(agentFile); removeErr == nil {
				break
			}
			if !time.Now().Before(deadline) {
				t.Error(removeErr)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err := os.Rename(saved, agentFile); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(restore)
	return restore
}

// persistedState returns the state of the saved record of a sandbox.
func persistedState(t *testing.T, st *store.Store, id string) ownsandv1.SandboxState {
	t.Helper()
	return persistedRecord(t, st, id).State
}

func persistedRecord(t *testing.T, st *store.Store, id string) Record {
	t.Helper()
	data, err := os.ReadFile(st.Path(store.SandboxesDir, id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var rec Record
	if err := json.Unmarshal(data, &rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

func requireStates(t *testing.T, got, want []ownsandv1.SandboxState) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("reported states %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("reported states %v, want %v", got, want)
		}
	}
}

// waitFor polls cond until it holds. It uses waitStateTimeout, like
// waitState: every condition here waits for a manager step that persists
// records, and each save is a synchronous fsync plus rename. On a loaded
// Windows runner one such step took 7 s, longer than the 5 s that this
// helper used to allow, while the manager itself was healthy. The limit
// only matters for a failing run, because a passing run returns at the
// first true read. A final read after the deadline accepts a condition that
// became true during the last sleep.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitStateTimeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	if cond() {
		return
	}
	t.Fatal("condition not met in time")
}
