// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"os"
	"path/filepath"
	"runtime/pprof"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/ownsand/validate"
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
	// closeBound bounds the manager Close in the test cleanup; zero selects
	// waitStateTimeout.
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
	if e.m != nil {
		e.m.Close()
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
		bound := e.closeBound
		if bound == 0 {
			bound = waitStateTimeout
		}
		if err := closeWithin(m, bound); err != nil {
			e.t.Error(err)
		}
	})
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

func TestCreateDeleteLifecycle(t *testing.T) {
	e := newEnv(t)
	entry := e.create(time.Hour, 2*time.Hour)
	id := entry.GetSandboxId()
	if entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING || entry.GetIdleDeadline() == nil || entry.GetRevision().GetEpoch() != e.m.Epoch() {
		t.Fatalf("entry %v", entry)
	}
	// A repeated create returns the current state.
	again, err := e.m.Create(context.Background(), &ownsandv1.CreateSandboxCommand{SandboxId: id, Source: entry2src(), Resources: &ownsandv1.Resources{VcpuCount: 1, MemoryMib: 1, DiskGib: 1}, NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_NONE, GuestOs: ownsandv1.GuestOs_GUEST_OS_LINUX, IdleTtl: durationpb.New(time.Hour), MaxTtl: durationpb.New(time.Hour), MaxDeadline: timestamppb.Now(), Limits: limits})
	if err != nil || again.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("repeated create %v %v", again, err)
	}
	del, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: id})
	if err != nil || del.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || del.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("delete %v %v", del, err)
	}
	if stored := persistedRecord(t, e.st, id); !proto.Equal(stored.Entry(e.m.Epoch()), del) {
		t.Fatalf("persisted record = %+v, want entry %v", stored, del)
	}
	want := []ownsandv1.SandboxState{
		ownsandv1.SandboxState_SANDBOX_STATE_CREATING, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING,
		ownsandv1.SandboxState_SANDBOX_STATE_DELETING, ownsandv1.SandboxState_SANDBOX_STATE_DELETED,
	}
	requireStates(t, e.out.states(id), want)
	if e.ex.ended[id] != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatal("execs not ended with the sandbox")
	}
	if ids, _ := e.rt.Running(context.Background()); len(ids) != 0 {
		t.Fatal("VM still runs")
	}
	// Delete is idempotent.
	if again, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: id}); err != nil || again.GetRevision().GetCounter() != del.GetRevision().GetCounter() {
		t.Fatalf("repeated delete %v %v", again, err)
	}
	// Revisions increase.
	var last uint64
	for _, en := range e.out.entries {
		if en.GetRevision().GetCounter() <= last {
			t.Fatal("revision did not increase")
		}
		last = en.GetRevision().GetCounter()
	}
}

func TestDeleteKeepsSavedRevisionIfRecordSaveFailsBeforeStop(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	running := e.create(time.Hour, 2*time.Hour)
	id := running.GetSandboxId()
	cmd := &ownsandv1.DeleteSandboxCommand{SandboxId: id}
	restore := breakFile(t, e.st.Path(store.SandboxesDir, id+".json"))
	n := e.out.count()

	entry, err := e.m.Delete(ctx, cmd)
	if entry != nil || err == nil || !strings.Contains(err.Error(), "sandboxes: save record:") {
		t.Fatalf("delete = %v, %v, want a record save error without an entry", entry, err)
	}
	agent, err := e.st.LoadAgent()
	if err != nil || agent.RevisionCounter <= running.GetRevision().GetCounter() {
		t.Fatalf("agent state = %v, %v, want a persisted counter beyond the running revision", agent, err)
	}
	e.rt.mu.Lock()
	deleteCalls := e.rt.deleteCalls
	e.rt.mu.Unlock()
	if ids, err := e.rt.Running(ctx); err != nil || !slices.Equal(ids, []string{id}) || deleteCalls != 0 {
		t.Fatalf("running VMs = %v, %v, runtime delete calls = %d, want the VM and no delete calls", ids, err, deleteCalls)
	}
	if got := e.out.count(); got != n {
		t.Fatalf("updates after failed delete = %d, want %d", got, n)
	}
	if got := e.m.StateEntry(id); !proto.Equal(got, running) {
		t.Fatalf("state after failed delete = %v, want %v", got, running)
	}
	if report := e.m.StateReport(1, nil); len(report.GetSandboxes()) != 1 || !proto.Equal(report.GetSandboxes()[0], running) {
		t.Fatalf("report after failed delete = %v, want only %v", report.GetSandboxes(), running)
	}
	e.m.Tick(ctx, true)
	if got := e.out.lastEntry(id); e.out.count() != n+1 || !proto.Equal(got, running) {
		t.Fatalf("resend after failed delete = %v, want one resend of %v", got, running)
	}

	restore()
	if saved := persistedRecord(t, e.st, id); !proto.Equal(saved.Entry(e.m.Epoch()), running) {
		t.Fatalf("persisted record after failed delete = %+v, want entry %v", saved, running)
	}
	entry, err = e.m.Delete(ctx, cmd)
	if err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED ||
		entry.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER ||
		entry.GetRevision().GetCounter() <= agent.RevisionCounter {
		t.Fatalf("delete after recovery = %v, %v, want a newer DELETED entry with caller reason", entry, err)
	}
	if saved := persistedRecord(t, e.st, id); !proto.Equal(saved.Entry(e.m.Epoch()), entry) {
		t.Fatalf("persisted record after retry = %+v, want entry %v", saved, entry)
	}
	requireStates(t, e.out.states(id), []ownsandv1.SandboxState{
		ownsandv1.SandboxState_SANDBOX_STATE_CREATING, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING,
		ownsandv1.SandboxState_SANDBOX_STATE_DELETING, ownsandv1.SandboxState_SANDBOX_STATE_DELETED,
	})
}

func TestDeleteRetriesTerminalRecordSaveAfterRuntimeStops(t *testing.T) {
	const timeout = 5 * time.Second
	ctx := context.Background()
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	cmd := &ownsandv1.DeleteSandboxCommand{SandboxId: id}
	started, block := make(chan struct{}), make(chan struct{})
	e.rt.mu.Lock()
	e.rt.deleteStarted, e.rt.deleteBlock = started, block
	e.rt.mu.Unlock()
	release := sync.OnceFunc(func() { close(block) })
	var entry *ownsandv1.SandboxStateEntry
	var deleteErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		entry, deleteErr = e.m.Delete(ctx, cmd)
	}()
	t.Cleanup(func() {
		release()
		select {
		case <-done:
		case <-time.After(timeout):
			t.Error("delete did not finish during cleanup")
		}
	})
	select {
	case <-started:
	case <-done:
		t.Fatalf("delete finished before runtime cleanup: %v, %v", entry, deleteErr)
	case <-time.After(timeout):
		t.Fatal("timed out waiting for runtime cleanup")
	}
	deleting := persistedRecord(t, e.st, id)
	if deleting.State != ownsandv1.SandboxState_SANDBOX_STATE_DELETING || deleting.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("record before runtime cleanup = %+v, want DELETING with caller reason", deleting)
	}
	restore := breakFile(t, e.st.Path(store.SandboxesDir, id+".json"))
	release()
	select {
	case <-done:
	case <-time.After(timeout):
		t.Fatal("timed out waiting for delete")
	}
	// A second runtime Delete would now return normally and count as a call.
	e.rt.mu.Lock()
	e.rt.deleteBlock = nil
	e.rt.mu.Unlock()

	checkFailedDelete := func(seq uint64, entry *ownsandv1.SandboxStateEntry, err error) {
		t.Helper()
		if entry != nil || err == nil || !strings.Contains(err.Error(), "sandboxes: save record:") {
			t.Fatalf("delete %d = %v, %v, want a record save error without an entry", seq, entry, err)
		}
		want := deleting.Entry(e.m.Epoch())
		if report := e.m.StateReport(seq, nil); len(report.GetSandboxes()) != 1 || !proto.Equal(report.GetSandboxes()[0], want) {
			t.Fatalf("state report after delete %d = %v, want only %v", seq, report.GetSandboxes(), want)
		}
		if got := e.out.lastEntry(id); !proto.Equal(got, want) {
			t.Fatalf("update after delete %d = %v, want %v", seq, got, want)
		}
		n := e.out.count()
		e.m.Tick(ctx, true)
		if got := e.out.lastEntry(id); e.out.count() != n+1 || !proto.Equal(got, want) {
			t.Fatalf("resend after delete %d = %v, want one resend of %v", seq, got, want)
		}
		// The stopped runtime makes Tick retry the failing save; wait for it.
		e.m.bg.Wait()
		if got := e.out.lastEntry(id); e.out.count() != n+1 || !proto.Equal(got, want) {
			t.Fatalf("failed save retry after delete %d published %v, want only %v", seq, got, want)
		}
	}
	checkFailedDelete(1, entry, deleteErr)
	// Once the runtime stopped, even a delete with a different reason must
	// complete the outcome already recorded in DELETING.
	cmd.EndReason = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED
	entry, deleteErr = e.m.Delete(ctx, cmd)
	checkFailedDelete(2, entry, deleteErr)
	restore()
	if stored := persistedRecord(t, e.st, id); stored.EndReason != deleting.EndReason || !proto.Equal(stored.Entry(e.m.Epoch()), deleting.Entry(e.m.Epoch())) {
		t.Fatalf("record after failed saves = %+v, want %+v", stored, deleting)
	}

	// Both TTLs are far away, so only the stopped runtime makes Tick retry the
	// terminal record save without another Delete.
	e.m.Tick(ctx, false)
	e.m.bg.Wait()
	entry = e.out.lastEntry(id)
	if entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || entry.GetEndReason() != deleting.EndReason ||
		entry.GetRevision().GetCounter() <= deleting.Revision {
		t.Fatalf("tick after recovery = %v, want a newer DELETED entry with %v", entry, deleting.EndReason)
	}
	if stored := persistedRecord(t, e.st, id); !proto.Equal(stored.Entry(e.m.Epoch()), entry) {
		t.Fatalf("persisted record = %+v, want entry %v", stored, entry)
	}
	if update := e.out.lastEntry(id); !proto.Equal(update, entry) {
		t.Fatalf("terminal update = %v, want %v", update, entry)
	}
	if again, err := e.m.Delete(ctx, cmd); err != nil || !proto.Equal(again, entry) {
		t.Fatalf("idempotent delete = %v, %v, want %v", again, err, entry)
	}
	e.rt.mu.Lock()
	calls := e.rt.deleteCalls
	e.rt.mu.Unlock()
	if ended := e.ex.endedCalls(id); calls != 1 || ended != 1 {
		t.Fatalf("runtime delete calls = %d, exec end notifications = %d, want one each", calls, ended)
	}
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

func TestDeleteBeforeCreateRejectsCreate(t *testing.T) {
	e := newEnv(t)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	del, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: cmd.GetSandboxId()})
	if err != nil || del.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		t.Fatalf("delete %v %v", del, err)
	}
	if _, err := e.m.Create(context.Background(), cmd); err == nil {
		t.Fatal("create after delete accepted")
	}
	if ids, _ := e.rt.Running(context.Background()); len(ids) != 0 {
		t.Fatal("VM created after delete")
	}
}

// TestDeleteMarkerIsNotReportedUntilItIsSaved checks that a delete of an
// unknown sandbox whose marker cannot be saved fails, leaves no in-memory
// marker, and that a retry saves the marker so that it survives a restart and
// a delayed create is still rejected. The marker file is blocked in one case
// and the revision counter in the other.
func TestDeleteMarkerIsNotReportedUntilItIsSaved(t *testing.T) {
	cases := []struct {
		name  string
		fault func(t *testing.T, e *env, id string) (restore func())
	}{
		{"record save fails", func(t *testing.T, e *env, id string) func() {
			blockRecord(t, e.st, id)
			return func() { unblockRecord(t, e.st, id) }
		}},
		{"revision save fails", func(t *testing.T, e *env, id string) func() {
			return failRevisions(t, e.st)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			ctx := context.Background()
			cmd := e.createCmd(1, time.Hour, time.Hour)
			id := cmd.GetSandboxId()
			del := &ownsandv1.DeleteSandboxCommand{SandboxId: id}
			restore := tc.fault(t, e, id)
			for attempt := 1; attempt <= 2; attempt++ {
				en, err := e.m.Delete(ctx, del)
				requireInternal(t, err)
				if en != nil {
					t.Fatalf("delete attempt %d returned entry %v with its error", attempt, en)
				}
				if _, ok := e.m.State(id); ok {
					t.Fatalf("delete attempt %d left an unsaved marker in memory", attempt)
				}
				if got := e.out.states(id); len(got) != 0 {
					t.Fatalf("delete attempt %d sent updates %v for an unsaved marker", attempt, got)
				}
			}
			restore()
			en, err := e.m.Delete(ctx, del)
			if err != nil || en.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
				t.Fatalf("delete after the store recovered = %v, %v", en, err)
			}
			if got := persistedState(t, e.st, id); got != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
				t.Fatalf("persisted state = %v; want DELETED", got)
			}
			e.restart()
			if _, err := e.m.Create(ctx, cmd); err == nil {
				t.Fatal("create after the restart accepted; the delete marker was lost")
			}
			if e.rt.startCount() != 0 {
				t.Fatal("VM created after the delete")
			}
		})
	}
}

const createGateTimeout = 5 * time.Second

type gateCreateResult struct {
	entry *ownsandv1.SandboxStateEntry
	err   error
}

// blockingGate holds creates in BeginCreate until the test or cleanup releases it.
// entered receives one value per BeginCreate call that started waiting.
type blockingGate struct {
	entered  chan struct{}
	released chan struct{}
	release  func()
	results  chan gateCreateResult
	workers  []<-chan struct{}
}

func newBlockingGate(t *testing.T, workerCount int) *blockingGate {
	released := make(chan struct{})
	g := &blockingGate{
		entered:  make(chan struct{}, workerCount),
		released: released,
		release:  sync.OnceFunc(func() { close(released) }),
		results:  make(chan gateCreateResult, workerCount),
	}
	// Tests construct the gate after newEnv so workers can finish before
	// cleanup closes the manager and removes its store.
	t.Cleanup(func() {
		g.release()
		timer := time.NewTimer(createGateTimeout)
		defer timer.Stop()
		for i, worker := range g.workers {
			select {
			case <-worker:
			case <-timer.C:
				t.Errorf("gate cleanup: create worker %d did not return within %s", i+1, createGateTimeout)
				return
			}
		}
	})
	return g
}

func (g *blockingGate) BeginCreate() (func(), error) {
	select {
	case g.entered <- struct{}{}:
	case <-g.released:
	}
	<-g.released
	return func() {}, nil
}

func (g *blockingGate) startCreate(ctx context.Context, m *Manager, cmd *ownsandv1.CreateSandboxCommand) {
	stopped := make(chan struct{})
	g.workers = append(g.workers, stopped)
	go func() {
		defer close(stopped)
		entry, err := m.Create(ctx, cmd)
		g.results <- gateCreateResult{entry, err}
	}()
}

func (g *blockingGate) waitEntry(ctx context.Context, stage string) error {
	var res gateCreateResult
	select {
	case <-g.entered:
		return nil
	case res = <-g.results:
	case <-ctx.Done():
		// Report the create result if it arrived by the time the wait expired.
		select {
		case res = <-g.results:
		default:
			return fmt.Errorf("%s: wait for gate entry: %w", stage, ctx.Err())
		}
	}
	if res.err != nil {
		return fmt.Errorf("%s: create returned before gate entry with entry %v: %w", stage, res.entry, res.err)
	}
	return fmt.Errorf("%s: create returned before gate entry with entry %v and no error", stage, res.entry)
}

func (g *blockingGate) requireEntry(t *testing.T, stage string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), createGateTimeout)
	defer cancel()
	if err := g.waitEntry(ctx, stage); err != nil {
		t.Fatal(err)
	}
}

func (g *blockingGate) waitResult(t *testing.T, stage string) gateCreateResult {
	t.Helper()
	select {
	case res := <-g.results:
		return res
	case <-time.After(createGateTimeout):
		t.Fatalf("%s: create did not return within %s", stage, createGateTimeout)
		return gateCreateResult{}
	}
}

type gateOperationResult[T any] struct {
	value T
	err   error
}

// runGateOperation runs fn, a call that competes with a create held at the gate,
// in a worker that the gate cleanup joins, and waits for it for at most timeout.
// The context that fn receives expires with the wait, so an operation that
// honors its context stops when the wait gives up. The returned error reports
// only a wait that expired; fn's own error is in the result.
func runGateOperation[T any](ctx context.Context, g *blockingGate, stage string, timeout time.Duration, fn func(context.Context) (T, error)) (gateOperationResult[T], error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stopped := make(chan struct{})
	g.workers = append(g.workers, stopped)
	done := make(chan gateOperationResult[T], 1)
	go func() {
		defer close(stopped)
		value, err := fn(ctx)
		done <- gateOperationResult[T]{value, err}
	}()
	select {
	case res := <-done:
		return res, nil
	case <-ctx.Done():
		// Report the operation result if it arrived by the time the wait expired.
		select {
		case res := <-done:
			return res, nil
		default:
			return gateOperationResult[T]{}, fmt.Errorf("%s: operation did not return within %s: %w", stage, timeout, ctx.Err())
		}
	}
}

// requireGateOperation fails the test when the competing operation does not
// return within createGateTimeout.
func requireGateOperation[T any](t *testing.T, g *blockingGate, stage string, fn func(context.Context) (T, error)) gateOperationResult[T] {
	t.Helper()
	res, err := runGateOperation(t.Context(), g, stage, createGateTimeout, fn)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestCreateGateRecheckAfterConcurrentDelete(t *testing.T) {
	e := newEnv(t)
	gate := newBlockingGate(t, 1)
	e.m.SetCreateGate(gate)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	gate.startCreate(t.Context(), e.m, cmd)
	gate.requireEntry(t, "create before concurrent delete")
	deleted := requireGateOperation(t, gate, "concurrent delete", func(ctx context.Context) (*ownsandv1.SandboxStateEntry, error) {
		return e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: cmd.GetSandboxId()})
	})
	del, err := deleted.value, deleted.err
	if err != nil || del.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		t.Fatalf("delete %v %v", del, err)
	}
	if entries := e.m.StateReport(1, nil).GetSandboxes(); len(entries) != 1 ||
		entries[0].GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED ||
		entries[0].GetRevision().GetCounter() != del.GetRevision().GetCounter() {
		t.Fatalf("state report after delete = %v, want only the saved delete marker", entries)
	}
	gate.release()
	res := gate.waitResult(t, "create after concurrent delete")
	var ce *CommandError
	if !errors.As(res.err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("create after concurrent delete: %v", res.err)
	}
	if n := e.rt.startCount(); n != 0 {
		t.Fatalf("VM starts after delete = %d, want 0", n)
	}
	if got, _ := e.m.State(cmd.GetSandboxId()); got != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		t.Fatalf("record state %v, want DELETED", got)
	}
}

func TestStateReportDropsRejectedCreateReceipt(t *testing.T) {
	e := newEnv(t)
	// The commands are valid, but the device has no capacity to admit them.
	e.m.SetLimits(&ownsandv1.DeviceLimits{})
	cmd := e.createCmd(1, time.Hour, time.Hour)
	first, second := e.m.ReceiveCreate(cmd), e.m.ReceiveCreate(cmd)

	invalid := e.createCmd(1, time.Hour, time.Hour)
	invalid.MaxDeadline = nil
	rejectInvalid := e.m.ReceiveCreate(invalid)
	if entries := e.m.StateReport(1, nil).GetSandboxes(); len(entries) != 1 || entries[0].GetSandboxId() != cmd.GetSandboxId() {
		t.Fatalf("state report = %v, want only the valid create", entries)
	}
	if _, err := rejectInvalid(t.Context()); err == nil {
		t.Fatal("create without a deadline succeeded")
	}

	for i, create := range []func(context.Context) (*ownsandv1.SandboxStateEntry, error){first, second} {
		entry, err := create(t.Context())
		var commandErr *CommandError
		if entry != nil || !errors.As(err, &commandErr) || commandErr.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
			t.Fatalf("create = (%v, %v), want FAILED_PRECONDITION", entry, err)
		}
		if entries := e.m.StateReport(uint64(i+2), nil).GetSandboxes(); len(entries) != 1-i {
			t.Fatalf("state report after rejection %d = %v", i+1, entries)
		}
	}
}

func TestCreateGateRecheckAfterRemoval(t *testing.T) {
	e := newEnv(t)
	gate := newBlockingGate(t, 1)
	e.m.SetCreateGate(gate)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	gate.startCreate(t.Context(), e.m, cmd)
	gate.requireEntry(t, "create before removal")
	removed := requireGateOperation(t, gate, "removal", func(ctx context.Context) (struct{}, error) {
		return struct{}{}, e.m.RemoveAll(ctx)
	})
	if removed.err != nil {
		t.Fatal(removed.err)
	}
	if entries := e.m.StateReport(1, nil).GetSandboxes(); len(entries) != 0 {
		t.Fatalf("state report during removal = %v, want no receipts", entries)
	}
	gate.release()
	res := gate.waitResult(t, "create after removal")
	var ce *CommandError
	if !errors.As(res.err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Errorf("create after removal: %v, want FAILED_PRECONDITION", res.err)
	}
	if n := e.rt.startCount(); n != 0 {
		t.Errorf("VM starts after removal = %d, want 0", n)
	}
	if entries := e.m.Entries(); len(entries) != 0 {
		t.Errorf("sandboxes registered after removal: %v", entries)
	}
	if _, err := os.Stat(e.st.Path(store.SandboxesDir, cmd.GetSandboxId()+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("sandbox record after removal: %v, want absent", err)
	}
}

func TestCreateGateRecheckDuplicateCreateStartsOnce(t *testing.T) {
	e := newEnv(t)
	gate := newBlockingGate(t, 2)
	e.m.SetCreateGate(gate)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	for range 2 {
		gate.startCreate(t.Context(), e.m, cmd)
	}
	gate.requireEntry(t, "first duplicate create")
	gate.requireEntry(t, "second duplicate create")
	gate.release()
	for i := range 2 {
		res := gate.waitResult(t, fmt.Sprintf("duplicate create result %d", i+1))
		if res.err != nil || res.entry.GetSandboxId() != cmd.GetSandboxId() {
			t.Fatalf("create: %v %v", res.entry, res.err)
		}
	}
	if n := e.rt.startCount(); n != 1 {
		t.Fatalf("VM starts = %d, want 1", n)
	}
}

func TestCreateGateControlStartsOnce(t *testing.T) {
	e := newEnv(t)
	gate := newBlockingGate(t, 1)
	gate.release()
	e.m.SetCreateGate(gate)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	gate.startCreate(t.Context(), e.m, cmd)
	res := gate.waitResult(t, "create through open gate")
	if res.err != nil || res.entry.GetSandboxId() != cmd.GetSandboxId() {
		t.Fatalf("create: %v %v", res.entry, res.err)
	}
	if n := e.rt.startCount(); n != 1 {
		t.Fatalf("VM starts = %d, want 1", n)
	}
}

func TestCreateGateControlEntryWait(t *testing.T) {
	t.Run("early result", func(t *testing.T) {
		e := newEnv(t)
		gate := newBlockingGate(t, 1)
		e.m.SetCreateGate(gate)
		cmd := e.createCmd(1, time.Hour, time.Hour)
		cmd.SandboxId = ""
		gate.startCreate(t.Context(), e.m, cmd)
		ctx, cancel := context.WithTimeout(t.Context(), createGateTimeout)
		defer cancel()
		err := gate.waitEntry(ctx, "invalid sandbox ID")
		var ce *CommandError
		if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT ||
			!strings.Contains(err.Error(), "invalid sandbox ID: create returned before gate entry") ||
			!strings.Contains(err.Error(), "sandbox_id") {
			t.Fatalf("gate entry wait = %v, want the sandbox ID validation error", err)
		}
	})
	t.Run("missing entry and result", func(t *testing.T) {
		gate := newBlockingGate(t, 1)
		ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
		defer cancel()
		err := gate.waitEntry(ctx, "missing create")
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "missing create: wait for gate entry") {
			t.Fatalf("gate entry wait = %v, want a gate entry deadline", err)
		}
	})
}

func TestCreateGateControlOperationWait(t *testing.T) {
	gate := newBlockingGate(t, 1)
	// The operation waits for the gate release, as a delete that the held create
	// blocks would, so only the wait can end it and the gate cleanup joins the worker.
	_, err := runGateOperation(t.Context(), gate, "blocked operation", time.Millisecond, func(context.Context) (struct{}, error) {
		<-gate.released
		return struct{}{}, nil
	})
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "blocked operation: operation did not return within") {
		t.Fatalf("operation wait = %v, want a stage-named deadline", err)
	}
	if len(gate.workers) != 1 {
		t.Fatalf("tracked workers = %d, want 1", len(gate.workers))
	}
}

func TestCreateGateControlCleanupAfterDeleteFailure(t *testing.T) {
	// Skip in the parent: t.Run reports true for a subtest that newEnv skips,
	// and the code after it would then use a gate that was never assigned.
	requireTrustedProcess(t)
	var gate *blockingGate
	if !t.Run("failed delete", func(t *testing.T) {
		e := newEnv(t)
		gate = newBlockingGate(t, 1)
		e.m.SetCreateGate(gate)
		cmd := e.createCmd(1, time.Hour, time.Hour)
		gate.startCreate(t.Context(), e.m, cmd)
		gate.requireEntry(t, "create before failed delete")
		id := cmd.GetSandboxId()
		blockRecord(t, e.st, id)
		deleted := requireGateOperation(t, gate, "failed delete", func(ctx context.Context) (*ownsandv1.SandboxStateEntry, error) {
			return e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: id})
		})
		requireInternal(t, deleted.err)
		// Exit with the gate held, as the delete test does on failure.
	}) {
		return
	}
	select {
	case <-gate.workers[0]:
	default:
		t.Fatal("gate cleanup did not join the create worker")
	}
	res := gate.waitResult(t, "create after failed delete cleanup")
	requireInternal(t, res.err)
}

func TestDeleteCancelsRunningCreate(t *testing.T) {
	const timeout = 5 * time.Second
	e := newEnv(t)
	e.rt.block = make(chan struct{})
	e.rt.createStarted = make(chan struct{})
	cmd := e.createCmd(1, time.Hour, time.Hour)

	type result struct {
		entry *ownsandv1.SandboxStateEntry
		err   error
	}
	createResult, deleteResult := make(chan result, 1), make(chan result, 1)
	createDone := make(chan struct{})
	var deleteDone chan struct{}
	ctx, cancel := context.WithCancel(context.Background())
	// Keep the runtime gate held. Cancel only after the test finishes its
	// assertions so cleanup cannot satisfy a missing Delete cancellation.
	t.Cleanup(func() {
		cancel()
		join, stop := context.WithTimeout(context.Background(), timeout)
		defer stop()
		for _, worker := range []struct {
			name string
			done <-chan struct{}
		}{{"create", createDone}, {"delete", deleteDone}} {
			if worker.done == nil {
				continue
			}
			select {
			case <-worker.done:
			case <-join.Done():
				t.Errorf("cleanup timed out waiting for the %s worker", worker.name)
			}
		}
	})

	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	go func() {
		defer close(createDone)
		entry, err := e.m.Create(ctx, cmd)
		createResult <- result{entry, err}
	}()
	select {
	case <-e.rt.createStarted:
	case res := <-createResult:
		t.Fatalf("create returned before runtime entry with entry %v and error %v", res.entry, res.err)
	case <-deadline.C:
		t.Fatalf("timed out after %s waiting for create to enter the runtime", timeout)
	}

	deleteDone = make(chan struct{})
	go func() {
		defer close(deleteDone)
		entry, err := e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: cmd.GetSandboxId()})
		deleteResult <- result{entry, err}
	}()
	select {
	case res := <-deleteResult:
		if res.err != nil || res.entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
			t.Fatalf("delete returned entry %v and error %v, want DELETED", res.entry, res.err)
		}
	case <-deadline.C:
		t.Fatalf("timed out after %s waiting for delete to finish while runtime create is blocked", timeout)
	}

	select {
	case res := <-createResult:
		var ce *CommandError
		if !errors.As(res.err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
			t.Fatalf("create returned entry %v and error %v, want ABORTED", res.entry, res.err)
		}
	case <-deadline.C:
		t.Fatalf("timed out after %s waiting for create to return after delete", timeout)
	}
}

func TestCreateLimits(t *testing.T) {
	// The bubble waits for all VM watchers to exit after fixture cleanup.
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		for _, c := range []struct {
			vcpu int32
			code ownsandv1.ErrorCode
		}{
			{5, ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION},
		} {
			_, err := e.m.Create(context.Background(), e.createCmd(c.vcpu, time.Hour, time.Hour))
			var ce *CommandError
			if !errors.As(err, &ce) || ce.Code != c.code {
				t.Fatalf("vcpu %d: %v", c.vcpu, err)
			}
		}
		for range 4 {
			if _, err := e.m.Create(context.Background(), e.createCmd(1, time.Hour, time.Hour)); err != nil {
				t.Fatal(err)
			}
		}
		_, err := e.m.Create(context.Background(), e.createCmd(1, time.Hour, time.Hour))
		var ce *CommandError
		if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED {
			t.Fatalf("fifth vCPU: %v", err)
		}
		// Overcommit 200% doubles the vCPU limit, from the stricter limits.
		e.m.SetLimits(&ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 4096, DiskGib: 20, VcpuOvercommitPercent: 200})
		cmd := e.createCmd(1, time.Hour, time.Hour)
		cmd.Limits = &ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 4096, DiskGib: 20, VcpuOvercommitPercent: 200}
		if _, err := e.m.Create(context.Background(), cmd); err != nil {
			t.Fatalf("overcommit: %v", err)
		}
	})
	cpuLimits := func(count, percent int32) *ownsandv1.DeviceLimits {
		snapshot := proto.CloneOf(limits)
		snapshot.VcpuCount = count
		snapshot.VcpuOvercommitPercent = percent
		return snapshot
	}
	for _, tc := range []struct {
		name        string
		first       *ownsandv1.DeviceLimits
		second      *ownsandv1.DeviceLimits
		reserved    int32
		requested   int32
		wantCode    ownsandv1.ErrorCode
		wantMessage string
	}{
		{name: "aggregate 16", first: cpuLimits(4, 400), second: cpuLimits(8, 200), reserved: 8, requested: 1},
		{name: "aggregate 32", first: cpuLimits(16, 200), second: cpuLimits(8, 400), reserved: 16, requested: 1},
		{name: "lower aggregate exceeded", first: cpuLimits(4, 400), second: cpuLimits(8, 225), reserved: 16, requested: 1,
			wantCode: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, wantMessage: "device vCPU limit reached"},
		{name: "lower raw count exceeded", first: cpuLimits(4, 400), second: cpuLimits(8, 200), requested: 5,
			wantCode: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, wantMessage: "sandbox vCPU count exceeds the device vCPU limit"},
		{name: "one snapshot", first: cpuLimits(4, 400), reserved: 8, requested: 1},
		{name: "no snapshots", requested: 1,
			wantCode: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, wantMessage: "device limits are unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, order := range []struct {
				name    string
				command *ownsandv1.DeviceLimits
				current *ownsandv1.DeviceLimits
			}{
				{"first snapshot in command", tc.first, tc.second},
				{"second snapshot in command", tc.second, tc.first},
			} {
				t.Run(order.name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						e := newEnv(t)
						for remaining := tc.reserved; remaining > 0; {
							count := min(remaining, tc.first.GetVcpuCount())
							cmd := e.createCmd(count, time.Hour, time.Hour)
							cmd.Limits = tc.first
							if _, err := e.m.Create(t.Context(), cmd); err != nil {
								t.Fatalf("reserve %d vCPUs: %v", count, err)
							}
							remaining -= count
						}
						e.m.SetLimits(order.current)
						cmd := e.createCmd(tc.requested, time.Hour, time.Hour)
						cmd.Limits = order.command
						entry, err := e.m.Create(t.Context(), cmd)
						if tc.wantCode == ownsandv1.ErrorCode_ERROR_CODE_UNSPECIFIED {
							if err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
								t.Fatalf("create: entry %v, error %v, want RUNNING", entry, err)
							}
							return
						}
						var ce *CommandError
						if !errors.As(err, &ce) || ce.Code != tc.wantCode || ce.Error() != tc.wantMessage {
							t.Fatalf("create: %v, want %v (%s)", err, tc.wantCode, tc.wantMessage)
						}
					})
				})
			}
		})
	}
}

func TestCreateMemoryLimits(t *testing.T) {
	for _, tc := range []struct {
		name      string
		existing  int64
		request   int64
		scheduled int64
		current   int64
		state     ownsandv1.SandboxState
		windows   bool
		process   bool
		reject    bool
	}{
		{name: "existing odd", existing: 511, request: 512, scheduled: 1024, current: 1023, reject: true},
		{name: "incoming odd", existing: 512, request: 511, scheduled: 1024, current: 1023, reject: true},
		{name: "both odd", existing: 511, request: 511, scheduled: 1024, current: 1023, reject: true},
		{name: "Windows guest", existing: 2047, request: 2049, scheduled: 4098, current: 4097, windows: true, reject: true},
		{name: "odd boundary", existing: 511, request: 511, scheduled: 1024, current: 1024},
		{name: "even boundary", existing: 512, request: 512, scheduled: 1024, current: 1024},
		{name: "scheduled limit is stricter", existing: 511, request: 511, scheduled: 1023, current: 1024, reject: true},
		{name: "process uses raw sizes", existing: 511, request: 512, scheduled: 1024, current: 1023, process: true},
		{name: "rounded request overflow", request: math.MaxInt64, scheduled: math.MaxInt64, current: math.MaxInt64, reject: true},
		{name: "total overflow", existing: math.MaxInt64 - 1, request: 2, scheduled: math.MaxInt64, current: math.MaxInt64, reject: true},
		{name: "creating", existing: 511, request: 512, scheduled: 1024, current: 1023, state: ownsandv1.SandboxState_SANDBOX_STATE_CREATING, reject: true},
		{name: "paused", existing: 511, request: 512, scheduled: 1024, current: 1023, state: ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, reject: true},
		{name: "deleting", existing: 511, request: 512, scheduled: 1024, current: 1023, state: ownsandv1.SandboxState_SANDBOX_STATE_DELETING, reject: true},
		{name: "deleted", existing: 511, request: 512, scheduled: 1024, current: 1023, state: ownsandv1.SandboxState_SANDBOX_STATE_DELETED},
		{name: "failed", existing: 511, request: 512, scheduled: 1024, current: 1023, state: ownsandv1.SandboxState_SANDBOX_STATE_FAILED},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Set up the fixture directories directly so it also runs on
			// Windows under an account that cannot apply the service ACL.
			st, err := store.OpenForRead(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			for _, dir := range []string{store.SandboxesDir, store.SnapshotsDir} {
				if err := os.Mkdir(st.Path(dir), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			rt := newFakeRuntime(t)
			if !tc.process {
				rt.kind = config.RuntimeKindHyperV
			}
			e := &env{t: t, st: st, rt: rt, clk: &clock{now: time.Now()}, out: &outbox{}, ex: &execs{running: map[string]bool{}, ended: map[string]ownsandv1.SandboxEndReason{}}}
			e.restart()

			scheduled := proto.CloneOf(limits)
			scheduled.MemoryMib = tc.scheduled
			current := proto.CloneOf(scheduled)
			current.MemoryMib = tc.current
			lastSpec := vmruntime.Spec{}
			rt.onCreate = func(spec vmruntime.Spec) { lastSpec = spec }
			newCommand := func(memory int64) *ownsandv1.CreateSandboxCommand {
				cmd := e.createCmd(1, time.Hour, time.Hour)
				cmd.Limits = scheduled
				cmd.Resources.MemoryMib = memory
				if tc.windows {
					cmd.GuestOs = ownsandv1.GuestOs_GUEST_OS_WINDOWS
					cmd.Source = &ownsandv1.CreateSandboxCommand_BaseImage{BaseImage: ownsandv1.BaseImage_BASE_IMAGE_WINDOWS}
				}
				return cmd
			}
			checkAdmitted := func(cmd *ownsandv1.CreateSandboxCommand, entry *ownsandv1.SandboxStateEntry, err error, wantMemory int64) {
				t.Helper()
				id := cmd.GetSandboxId()
				if err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
					t.Fatalf("create requested %d MiB: entry = %v, error = %v", wantMemory, entry, err)
				}
				stored := persistedRecord(t, st, id)
				if cmd.GetResources().GetMemoryMib() != wantMemory || stored.MemoryMiB != wantMemory ||
					lastSpec.SandboxID != id || lastSpec.Resources.GetMemoryMib() != wantMemory {
					t.Fatalf("memory MiB in command, record, runtime spec = %d, %d, %d, want %d in each",
						cmd.GetResources().GetMemoryMib(), stored.MemoryMiB, lastSpec.Resources.GetMemoryMib(), wantMemory)
				}
			}
			if tc.existing != 0 {
				cmd := newCommand(tc.existing)
				entry, err := e.m.Create(t.Context(), cmd)
				checkAdmitted(cmd, entry, err, tc.existing)
				if tc.state != ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED {
					e.m.mu.Lock()
					e.m.sandboxes[cmd.GetSandboxId()].rec.State = tc.state
					e.m.mu.Unlock()
				}
			}
			e.m.SetLimits(current)
			starts, diskProbes := rt.startCount(), e.freeDiskCalls.Load()
			cmd := newCommand(tc.request)
			entry, err := e.m.Create(t.Context(), cmd)
			if !tc.reject {
				checkAdmitted(cmd, entry, err, tc.request)
				if got := rt.startCount() - starts; got != 1 {
					t.Fatalf("runtime create calls = %d, want 1", got)
				}
				return
			}
			var ce *CommandError
			if entry != nil || !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED || ce.Message != "device memory limit reached" {
				t.Fatalf("entry = %v, error = %v, want RESOURCE_EXHAUSTED (device memory limit reached)", entry, err)
			}
			if got := rt.startCount() - starts; got != 0 {
				t.Fatalf("runtime create calls = %d, want 0", got)
			}
			if got := e.freeDiskCalls.Load() - diskProbes; got != 0 {
				t.Fatalf("free disk probes = %d, want 0", got)
			}
			if state, found := e.m.State(cmd.GetSandboxId()); found {
				t.Errorf("rejected create has an in-memory record in state %s", state)
			}
			if _, err := os.Stat(st.Path(store.SandboxesDir, cmd.GetSandboxId()+".json")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("stat rejected record: %v, want file not found", err)
			}
		})
	}
}

// TestCreateRejectsDiskThatOverflowsBytes sends a disk_gib whose byte count
// does not fit in a signed 64-bit integer. The agent rejects it as
// INVALID_ARGUMENT that names resources.disk_gib, before the limit check, the
// free disk probe and the runtime see it, and keeps no record.
func TestCreateRejectsDiskThatOverflowsBytes(t *testing.T) {
	for _, disk := range []int64{validate.MaxDiskGiB + 1, math.MaxInt64} {
		t.Run(fmt.Sprintf("disk_gib=%d", disk), func(t *testing.T) {
			e := newEnv(t)
			cmd := e.createCmd(1, time.Hour, time.Hour)
			cmd.Resources.DiskGib = disk
			// A permissive device limit isolates resource validation from capacity checks.
			cmd.Limits = &ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 4096, DiskGib: math.MaxInt64, VcpuOvercommitPercent: 100}
			_, err := e.m.Create(t.Context(), cmd)
			var ce *CommandError
			if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT || !strings.Contains(ce.Error(), "resources.disk_gib") {
				t.Fatalf("err = %v, want INVALID_ARGUMENT naming resources.disk_gib", err)
			}
			if n := e.freeDiskCalls.Load(); n != 0 {
				t.Fatalf("free disk probes = %d, want 0", n)
			}
			if n := e.rt.startCount(); n != 0 {
				t.Fatalf("runtime starts = %d, want 0", n)
			}
			if n := len(e.m.Entries()); n != 0 {
				t.Fatalf("entries = %d, want 0", n)
			}
		})
	}

	t.Run("valid_disk", func(t *testing.T) {
		e := newEnv(t)
		entry := e.create(time.Hour, time.Hour)
		if n := e.freeDiskCalls.Load(); n != 1 {
			t.Fatalf("free disk probes = %d, want 1", n)
		}
		if n := e.rt.startCount(); n != 1 {
			t.Fatalf("runtime starts = %d, want 1", n)
		}
		if state := entry.GetState(); state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			t.Fatalf("sandbox state = %v, want RUNNING", state)
		}
	})
}

func TestTTLExpiry(t *testing.T) {
	e := newEnv(t)
	idle := e.create(10*time.Minute, time.Hour).GetSandboxId()
	maxed := e.create(10*time.Minute, 20*time.Minute).GetSandboxId()
	busy := e.create(10*time.Minute, time.Hour).GetSandboxId()
	paused := e.create(10*time.Minute, time.Hour).GetSandboxId()
	if _, err := e.m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: paused}); err != nil {
		t.Fatal(err)
	}
	e.ex.mu.Lock()
	e.ex.running[busy] = true
	e.ex.running[maxed] = true
	e.ex.mu.Unlock()
	e.clk.Advance(11 * time.Minute)
	e.m.Tick(context.Background(), false)
	waitState(t, e.m, idle, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if r := endReason(e.m, idle); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("idle reason %v", r)
	}
	for _, id := range []string{busy, paused, maxed} {
		if s, _ := e.m.State(id); s == ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
			t.Fatalf("sandbox %s ended early", id)
		}
	}
	e.clk.Advance(10 * time.Minute)
	e.m.Tick(context.Background(), false)
	waitState(t, e.m, maxed, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if r := endReason(e.m, maxed); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
		t.Fatalf("max reason %v", r)
	}
	// The paused sandbox's idle clock does not run; max TTL still applies.
	if s, _ := e.m.State(paused); s != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("paused state %v", s)
	}
	e.clk.Advance(time.Hour)
	e.m.Tick(context.Background(), false)
	waitState(t, e.m, paused, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	// A running exec does not hold the sandbox past its max TTL.
	waitState(t, e.m, busy, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if r := endReason(e.m, busy); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
		t.Fatalf("busy reason %v", r)
	}
}

func TestTTLExpiryCancelsRunningCreate(t *testing.T) {
	e := newEnv(t)
	e.rt.block = make(chan struct{})
	e.rt.createStarted = make(chan struct{})
	e.rt.onCreate = func(vmruntime.Spec) { t.Error("the runtime started a VM after TTL expiry") }
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := e.m.Create(ctx, cmd)
		done <- err
	}()
	select {
	case <-e.rt.createStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("create did not reach the runtime")
	}
	e.clk.Advance(2 * time.Hour)
	e.m.Tick(ctx, false)
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if err := <-done; err != nil {
		t.Fatalf("create returned an error while Tick owned expiry: %v", err)
	}
	if reason := endReason(e.m, id); reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
		t.Fatalf("end reason %v, want MAX_TTL_EXPIRED", reason)
	}
}

// tickEndObserver counts both Tick dispatch logs. Tick emits these logs
// synchronously after claiming an end and before starting the end worker.
type tickEndObserver struct {
	slog.Handler
	scheduled atomic.Int64
}

func (o *tickEndObserver) Handle(_ context.Context, record slog.Record) error {
	switch record.Message {
	case "sandbox TTL expired", "retrying sandbox cleanup":
		o.scheduled.Add(1)
	}
	return nil
}

func newTickEndEnv(t *testing.T) (*env, *tickEndObserver) {
	t.Helper()
	observer := &tickEndObserver{Handler: slog.NewTextHandler(io.Discard, nil)}
	return newEnvWithLogger(t, slog.New(observer)), observer
}

func (o *tickEndObserver) tick(e *env, id string, resend bool) int64 {
	e.t.Helper()
	e.m.mu.Lock()
	sb := e.m.sandboxes[id]
	e.m.mu.Unlock()

	// Observe dispatch while the command lock prevents the worker from
	// entering runtime Delete.
	sb.cmdMu.Lock()
	defer sb.cmdMu.Unlock()
	callsBefore := e.rt.deleteCallCount()
	scheduledBefore := o.scheduled.Load()
	e.m.Tick(e.t.Context(), resend)
	if calls := e.rt.deleteCallCount(); calls != callsBefore {
		e.t.Fatalf("runtime Delete calls with the worker blocked = %d, want %d", calls, callsBefore)
	}
	return o.scheduled.Load() - scheduledBefore
}

// TestTTLEndRetriesAfterStopFailure checks that a failed stop during TTL
// termination leaves the sandbox in DELETING and that a later Tick completes
// the end exactly once.
func TestTTLEndRetriesAfterStopFailure(t *testing.T) {
	e, ends := newTickEndEnv(t)
	id := e.create(10*time.Minute, time.Hour).GetSandboxId()
	e.rt.mu.Lock()
	e.rt.deleteFails = 1
	e.rt.deleteCalls = 0
	e.rt.mu.Unlock()
	e.clk.Advance(11 * time.Minute)
	e.m.Tick(context.Background(), false)
	waitFor(t, func() bool {
		e.rt.mu.Lock()
		defer e.rt.mu.Unlock()
		return e.rt.deleteCalls == 1
	})
	// The failed attempt must clear the ending flag so Tick can select the
	// sandbox again. It stays DELETING until the retry.
	waitFor(t, func() bool {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		return !e.m.sandboxes[id].ending
	})
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		t.Fatalf("state after failed stop %v, want DELETING", s)
	}
	e.ex.mu.Lock()
	_, ended := e.ex.ended[id]
	e.ex.mu.Unlock()
	if ended {
		t.Fatal("exec tracker notified before the VM stopped")
	}
	e.m.Tick(context.Background(), false)
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("end reason %v", r)
	}
	e.rt.mu.Lock()
	calls := e.rt.deleteCalls
	e.rt.mu.Unlock()
	if calls != 2 {
		t.Fatalf("runtime Delete calls %d, want 2", calls)
	}
	e.ex.mu.Lock()
	r := e.ex.ended[id]
	e.ex.mu.Unlock()
	if r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("exec tracker end reason %v", r)
	}
	if scheduled := ends.tick(e, id, false); scheduled != 0 {
		t.Fatalf("Tick scheduled %d ends after TTL deletion, want 0", scheduled)
	}
	if calls := e.rt.deleteCallCount(); calls != 2 {
		t.Fatalf("runtime Delete calls after terminal %d, want 2", calls)
	}
}

// TestMaxTTLReasonSurvivesRetryOfPausedSandbox checks that a retry after a
// failed stop keeps MAX_TTL_EXPIRED for a paused sandbox. The record in
// DELETING keeps the selected TTL reason even if the idle deadline from
// before the pause has also passed.
func TestMaxTTLReasonSurvivesRetryOfPausedSandbox(t *testing.T) {
	e := newEnv(t)
	id := e.create(10*time.Minute, time.Hour).GetSandboxId()
	if en, err := e.m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil || en.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("pause: %v %v", en, err)
	}
	e.rt.mu.Lock()
	e.rt.deleteFails = 1
	e.rt.deleteCalls = 0
	e.rt.mu.Unlock()
	// Only the maximum deadline passed; the idle deadline is stale.
	e.clk.Advance(2 * time.Hour)
	e.m.Tick(context.Background(), false)
	waitFor(t, func() bool {
		e.rt.mu.Lock()
		defer e.rt.mu.Unlock()
		return e.rt.deleteCalls == 1
	})
	waitFor(t, func() bool {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		return !e.m.sandboxes[id].ending
	})
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		t.Fatalf("state after failed stop %v, want DELETING", s)
	}
	e.m.Tick(context.Background(), false)
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
		t.Fatalf("end reason after retry %v, want MAX_TTL_EXPIRED", r)
	}
	e.ex.mu.Lock()
	r := e.ex.ended[id]
	e.ex.mu.Unlock()
	if r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
		t.Fatalf("exec tracker end reason %v, want MAX_TTL_EXPIRED", r)
	}
}

// failCallerDelete pauses the sandbox when pause is set, makes the next
// runtime Delete fail and runs a caller delete. It returns when the failed
// attempt left the record in DELETING with the ending flag cleared.
func (e *env) failCallerDelete(id string, pause bool) {
	e.t.Helper()
	if pause {
		if en, err := e.m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil || en.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
			e.t.Fatalf("pause: %v %v", en, err)
		}
	}
	e.rt.mu.Lock()
	e.rt.deleteFails = 1
	e.rt.mu.Unlock()
	if _, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: id}); err == nil {
		e.t.Fatal("delete succeeded although the runtime Delete failed")
	}
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		e.t.Fatalf("state after failed delete %v, want DELETING", s)
	}
	if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED {
		// A non-terminal entry carries no end reason on the wire.
		e.t.Fatalf("entry end reason %v while DELETING", r)
	}
	waitFor(e.t, func() bool {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		return !e.m.sandboxes[id].ending
	})
}

// TestCallerDeleteRetryKeepsReasonWhenIdleDeadlinePassed checks that a Tick
// retry of a failed caller delete of a paused sandbox ends it as
// DELETED_BY_CALLER. The idle deadline from before the pause still makes the
// retry due.
func TestCallerDeleteRetryKeepsReasonWhenIdleDeadlinePassed(t *testing.T) {
	e := newEnv(t)
	id := e.create(10*time.Minute, 24*time.Hour).GetSandboxId()
	e.failCallerDelete(id, true)
	// Only the stale idle deadline passed; the maximum deadline did not.
	e.clk.Advance(time.Hour)
	e.m.Tick(context.Background(), false)
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("end reason after retry %v, want DELETED_BY_CALLER", r)
	}
	e.ex.mu.Lock()
	r, ended := e.ex.ended[id]
	e.ex.mu.Unlock()
	if !ended || r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("exec tracker end reason %v (notified %v), want DELETED_BY_CALLER", r, ended)
	}
}

// TestCallerDeleteRetryKeepsReasonWhenMaxDeadlinePassed checks that the
// recorded caller reason also wins over MAX_TTL_EXPIRED on a Tick retry.
func TestCallerDeleteRetryKeepsReasonWhenMaxDeadlinePassed(t *testing.T) {
	e := newEnv(t)
	id := e.create(10*time.Minute, time.Hour).GetSandboxId()
	e.failCallerDelete(id, true)
	e.clk.Advance(2 * time.Hour)
	e.m.Tick(context.Background(), false)
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("end reason after retry %v, want DELETED_BY_CALLER", r)
	}
}

// TestCallerDeleteRetryWaitsForDeadline checks that Tick waits for a TTL
// deadline to retry a failed caller delete while its VM is still running.
func TestCallerDeleteRetryWaitsForDeadline(t *testing.T) {
	e, ends := newTickEndEnv(t)
	id := e.create(time.Hour, 24*time.Hour).GetSandboxId()
	e.failCallerDelete(id, false)
	if scheduled := ends.tick(e, id, false); scheduled != 0 {
		t.Fatalf("Tick scheduled %d ends before a deadline passed, want 0", scheduled)
	}
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		t.Fatalf("state %v, want DELETING", s)
	}

	// A due retry is visible even while the worker waits for the command lock.
	e.clk.Advance(time.Hour)
	if scheduled := ends.tick(e, id, false); scheduled != 1 {
		t.Fatalf("Tick scheduled %d ends once the deadline passed, want 1", scheduled)
	}
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
}

// TestRestartKeepsCallerReasonOfDeletingSandbox checks that an agent start
// finishes a caller delete that failed before the restart with
// DELETED_BY_CALLER, also when the idle deadline or both deadlines passed
// while the agent was stopped.
func TestRestartKeepsCallerReasonOfDeletingSandbox(t *testing.T) {
	for _, tc := range []struct {
		name  string
		pause bool
		wait  time.Duration
	}{
		{"idle deadline passed", true, time.Hour},
		{"both deadlines passed", true, 48 * time.Hour},
		{"no deadline passed", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			id := e.create(10*time.Minute, 24*time.Hour).GetSandboxId()
			e.failCallerDelete(id, tc.pause)
			// The agent restarts; the VM ended with the agent process.
			e.rt = newFakeRuntime(t)
			e.clk.Advance(tc.wait)
			e.restart()
			if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
				t.Fatalf("state after restart %v, want DELETED", s)
			}
			if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
				t.Fatalf("end reason after restart %v, want DELETED_BY_CALLER", r)
			}
		})
	}
}

// TestCallerDeleteEndsFailedTTLEnd checks that a caller delete after a failed
// TTL end records DELETED_BY_CALLER, and that a failed TTL end keeps its TTL
// reason when Tick retries it (see TestTTLEndRetriesAfterStopFailure and
// TestMaxTTLReasonSurvivesRetryOfPausedSandbox for the Tick retry).
func TestCallerDeleteEndsFailedTTLEnd(t *testing.T) {
	e := newEnv(t)
	id := e.create(10*time.Minute, time.Hour).GetSandboxId()
	e.rt.mu.Lock()
	e.rt.deleteFails = 1
	e.rt.deleteCalls = 0
	e.rt.mu.Unlock()
	e.clk.Advance(11 * time.Minute)
	e.m.Tick(context.Background(), false)
	waitFor(t, func() bool {
		e.rt.mu.Lock()
		defer e.rt.mu.Unlock()
		return e.rt.deleteCalls == 1
	})
	waitFor(t, func() bool {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		return !e.m.sandboxes[id].ending
	})
	if _, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: id}); err != nil {
		t.Fatalf("caller delete after a failed TTL end: %v", err)
	}
	if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("end reason %v, want DELETED_BY_CALLER", r)
	}
	e.ex.mu.Lock()
	r := e.ex.ended[id]
	e.ex.mu.Unlock()
	if r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("exec tracker end reason %v, want DELETED_BY_CALLER", r)
	}
}

// TestCloseWaitsForTTLEnds checks that Close returns only after every TTL end
// that Tick started has written its record, whichever end finishes first, and
// that a Tick after Close starts no end. Each sandbox has its own delete gate,
// so a Close that waits for only one end cannot pass.
func TestCloseWaitsForTTLEnds(t *testing.T) {
	for _, tc := range []struct {
		name         string
		releaseFirst int // index of the sandbox whose delete finishes first
	}{
		{name: "first sandbox finishes first", releaseFirst: 0},
		{name: "second sandbox finishes first", releaseFirst: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				first := e.create(time.Minute, time.Hour).GetSandboxId()
				second := e.create(time.Minute, time.Hour).GetSandboxId()
				third := e.create(3*time.Minute, time.Hour).GetSandboxId()
				ids := []string{first, second}
				gates := []*deleteGate{e.rt.gateDelete(first), e.rt.gateDelete(second)}
				defer func() {
					for _, g := range gates {
						g.release()
					}
					// Let the VM watchers exit even if an assertion fails.
					e.rt.mu.Lock()
					for _, vm := range e.rt.vms {
						vm.stop()
					}
					e.rt.mu.Unlock()
				}()

				e.clk.Advance(2 * time.Minute)
				e.m.Tick(t.Context(), false)
				synctest.Wait()
				for i, g := range gates {
					select {
					case <-g.reached:
					default:
						t.Fatalf("Delete of sandbox %s never reached its gate", ids[i])
					}
				}
				if calls := e.rt.deleteCallCount(); calls != 2 {
					t.Fatalf("Delete calls while the gates are closed = %d, want 2", calls)
				}

				closeDone := make(chan struct{})
				go func() {
					e.m.Close()
					close(closeDone)
				}()
				synctest.Wait()
				select {
				case <-closeDone:
					t.Fatal("Close returned while both TTL deletes were blocked")
				default:
				}

				done, pending := tc.releaseFirst, 1-tc.releaseFirst
				gates[done].release()
				synctest.Wait()
				if state, _ := e.m.State(ids[done]); state != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
					t.Errorf("released sandbox %s state = %v, want DELETED", ids[done], state)
				}
				if state, _ := e.m.State(ids[pending]); state != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
					t.Errorf("gated sandbox %s state = %v, want DELETING", ids[pending], state)
				}
				select {
				case <-closeDone:
					t.Fatalf("Close returned while the delete of sandbox %s was still blocked", ids[pending])
				default:
				}

				gates[pending].release()
				synctest.Wait()
				select {
				case <-closeDone:
				default:
					t.Fatal("Close did not return after the last delete gate opened")
				}
				for _, id := range ids {
					if state, _ := e.m.State(id); state != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
						t.Errorf("sandbox %s state after Close = %v, want DELETED", id, state)
					}
				}

				e.clk.Advance(2 * time.Minute)
				e.m.Tick(t.Context(), false)
				synctest.Wait()
				e.m.mu.Lock()
				sb := e.m.sandboxes[third]
				ending := sb != nil && sb.ending
				e.m.mu.Unlock()
				if ending {
					t.Error("Tick after Close marked the due sandbox as ending")
				}
				if state, _ := e.m.State(third); state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
					t.Errorf("due sandbox state after post-close Tick = %v, want RUNNING", state)
				}
				if calls := e.rt.deleteCallCount(); calls != 2 {
					t.Errorf("Delete calls after post-close Tick = %d, want 2", calls)
				}
			})
		})
	}
}

func TestEqualDeadlinesGiveMaxTTL(t *testing.T) {
	now := time.Now()
	r := Record{State: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, IdleDeadline: now, MaxDeadline: now}
	if got := r.ttlReason(now); got != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
		t.Fatalf("equal deadlines: %v", got)
	}
	r.IdleDeadline = now.Add(-time.Second)
	if got := r.ttlReason(now); got != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("earlier idle: %v", got)
	}
	if got := r.ttlReason(now.Add(-2 * time.Second)); got != 0 {
		t.Fatalf("no deadline passed: %v", got)
	}
}

func TestEndReasonAtKeepsRecordedReasonOfDeletingRecord(t *testing.T) {
	now := time.Now()
	deleting := func(reason ownsandv1.SandboxEndReason, idle, max time.Time) Record {
		return Record{State: ownsandv1.SandboxState_SANDBOX_STATE_DELETING, EndReason: reason, IdleDeadline: idle, MaxDeadline: max}
	}
	const (
		caller = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER
		idle   = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED
		maxTTL = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED
		none   = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED
	)
	past, future := now.Add(-time.Minute), now.Add(time.Hour)
	for _, tc := range []struct {
		name string
		rec  Record
		want ownsandv1.SandboxEndReason
	}{
		{"caller, idle passed", deleting(caller, past, future), caller},
		{"caller, max passed", deleting(caller, future, past), caller},
		{"caller, both passed", deleting(caller, past, past), caller},
		{"caller, none passed", deleting(caller, future, future), none},
		{"idle TTL, max passed", deleting(idle, future, past), idle},
		{"max TTL, idle passed", deleting(maxTTL, past, future), maxTTL},
		{"running, idle passed", Record{State: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, IdleDeadline: past, MaxDeadline: future}, idle},
	} {
		if got := tc.rec.endReasonAt(now); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestRestartReconcile(t *testing.T) {
	e := newEnv(t)
	lost := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	expired := e.create(5*time.Minute, 2*time.Hour).GetSandboxId()
	epoch := e.m.Epoch()
	// The agent restarts: every VM ended with the agent process.
	e.rt = newFakeRuntime(t)
	e.clk.Advance(10 * time.Minute)
	e.restart()
	if e.m.Epoch() != epoch {
		t.Fatal("epoch changed without a lost state directory")
	}
	if s, _ := e.m.State(lost); s != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || endReason(e.m, lost) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatalf("lost sandbox %v %v", s, endReason(e.m, lost))
	}
	// A passed TTL wins over LOST_ON_DEVICE.
	if s, _ := e.m.State(expired); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || endReason(e.m, expired) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("expired sandbox %v %v", s, endReason(e.m, expired))
	}
	// A lost state directory gets a new epoch.
	os.Remove(e.st.Path(store.AgentFile))
	e.restart()
	if e.m.Epoch() == epoch {
		t.Fatal("epoch kept after the state was lost")
	}
}

// TestRestartFailsWhenRuntimeInventoryFails checks that a failed VM inventory
// fails the startup reconciliation before any delete or record transition,
// and that the error wraps the runtime error.
func TestRestartFailsWhenRuntimeInventoryFails(t *testing.T) {
	e := newEnv(t)
	live := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	loadRecord := func() Record {
		t.Helper()
		var record Record
		if err := e.st.LoadSandboxes(func(data []byte) error {
			var decoded Record
			if err := json.Unmarshal(data, &decoded); err != nil {
				return err
			}
			if decoded.SandboxID == live {
				record = decoded
			}
			return nil
		}); err != nil {
			t.Fatalf("load sandbox records: %v", err)
		}
		if record.SandboxID == "" {
			t.Fatalf("persisted sandbox %s is missing", live)
		}
		return record
	}
	before := loadRecord()
	if before.State != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("persisted state before restart = %v, want RUNNING", before.State)
	}

	// The VM survives the restart, but the runtime can only return a
	// partial inventory.
	cause := errors.New("enumeration denied")
	rt := newFakeRuntime(t)
	rt.vms[live] = &fakeVM{id: live, exited: make(chan struct{})}
	rt.files[live] = true
	rt.runningErr = cause
	ctx := context.Background()
	if ids, err := rt.Running(ctx); !slices.Equal(ids, []string{live}) || !errors.Is(err, cause) {
		t.Fatalf("Running = %v, %v, want [%s] and %v", ids, err, live, cause)
	}

	e.rt = rt
	e.m.Close()
	_, err := New(ctx, Options{Store: e.st, Runtime: rt, Now: e.clk.Now, FreeDisk: func() (int64, error) { return 1 << 50, nil }})
	if !errors.Is(err, cause) {
		t.Fatalf("New = %v, want an error that wraps %v", err, cause)
	}
	if calls, hasVM, hasFiles := rt.deleteCalls, rt.vms[live] != nil, rt.hasFiles(live); calls != 0 || !hasVM || !hasFiles {
		t.Fatalf("after failed inventory: delete calls = %d, VM present = %t, files present = %t, want 0, true, true", calls, hasVM, hasFiles)
	}
	afterFailure := loadRecord()
	if afterFailure.State != before.State || afterFailure.EndReason != before.EndReason || afterFailure.Revision != before.Revision {
		t.Fatalf("persisted record after failed inventory = (%v, %v, revision %d), want (%v, %v, revision %d)",
			afterFailure.State, afterFailure.EndReason, afterFailure.Revision, before.State, before.EndReason, before.Revision)
	}

	rt.runningErr = nil
	e.restart()
	if calls, hasVM, hasFiles := rt.deleteCalls, rt.vms[live] != nil, rt.hasFiles(live); calls != 1 || hasVM || hasFiles {
		t.Fatalf("after retry: delete calls = %d, VM present = %t, files present = %t, want 1, false, false", calls, hasVM, hasFiles)
	}
	afterRetry := loadRecord()
	if afterRetry.State != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || afterRetry.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE || afterRetry.Revision <= before.Revision {
		t.Fatalf("persisted record after retry = (%v, %v, revision %d), want (FAILED, LOST_ON_DEVICE, revision > %d)",
			afterRetry.State, afterRetry.EndReason, afterRetry.Revision, before.Revision)
	}
}

// TestRestartDeletesSurvivorFromInventory checks that a successful inventory
// that lists a VM unknown to the records still stops it.
func TestRestartDeletesSurvivorFromInventory(t *testing.T) {
	e := newEnv(t)
	survivor := "0197a000-0000-7000-8000-000000000001"
	e.rt.files[survivor] = true
	e.rt.vms[survivor] = &fakeVM{id: survivor, exited: make(chan struct{})}
	// A VM with an open exit channel is alive, so the inventory lists it.
	if ids, err := e.rt.Running(context.Background()); err != nil || len(ids) != 1 || ids[0] != survivor {
		t.Fatalf("inventory of a live VM = %v, %v, want [%s]", ids, err, survivor)
	}
	e.restart()
	if e.rt.hasFiles(survivor) || e.rt.deleteCalls == 0 {
		t.Fatalf("the surviving VM was not deleted (delete calls %d)", e.rt.deleteCalls)
	}
}

// TestRestartRemovesRuntimeFilesOfLostSandboxes checks that a restart removes
// the runtime files of every live record whose VM is gone, before the record
// ends, for a lost VM and for a passed TTL.
func TestRestartRemovesRuntimeFilesOfLostSandboxes(t *testing.T) {
	e := newEnv(t)
	lost := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	expired := e.create(5*time.Minute, 2*time.Hour).GetSandboxId()
	// The agent restarts: the VMs ended with the agent process, and their
	// files stay on the device.
	e.rt = newFakeRuntime(t)
	e.rt.files[lost] = true
	e.rt.files[expired] = true
	e.clk.Advance(10 * time.Minute)
	e.restart()
	if e.rt.hasFiles(lost) || e.rt.hasFiles(expired) {
		t.Fatal("runtime files of a lost sandbox kept")
	}
	if s, _ := e.m.State(lost); s != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || endReason(e.m, lost) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatalf("lost sandbox %v %v", s, endReason(e.m, lost))
	}
	if s, _ := e.m.State(expired); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || endReason(e.m, expired) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("expired sandbox %v %v", s, endReason(e.m, expired))
	}
	// The terminal records are dropped after the acknowledgement.
	var acks []*ownsandv1.SandboxUpdateAck
	for _, entry := range e.m.Entries() {
		acks = append(acks, &ownsandv1.SandboxUpdateAck{SandboxId: entry.GetSandboxId(), Revision: entry.GetRevision()})
	}
	e.m.AckStateReport(&ownsandv1.StateReportAck{ReportSequence: 1, Sandboxes: acks})
	for _, id := range []string{lost, expired} {
		if _, ok := e.m.State(id); ok {
			t.Fatalf("terminal record of %s kept after the acknowledgement", id)
		}
	}
}

// TestRestartClassifiesWithTimeAfterCleanup checks that startup
// reconciliation reads the clock for each record after its own cleanup. Two
// records have the same 15-minute idle TTL, and every Delete moves the clock
// by 10 minutes. Whichever record the startup cleans first ends at 10
// minutes, before its TTL, so it ends FAILED / LOST_ON_DEVICE. The record that
// is cleaned second ends at 20 minutes, after its TTL, so it ends DELETED /
// IDLE_TTL_EXPIRED. A clock sample that is cached across records (before the
// loop or after the first Delete) ends both records with the same reason. The
// cleanup order follows map iteration, so the test reads it from the Delete
// calls.
func TestRestartClassifiesWithTimeAfterCleanup(t *testing.T) {
	e := newEnv(t)
	first := e.create(15*time.Minute, 2*time.Hour).GetSandboxId()
	second := e.create(15*time.Minute, 2*time.Hour).GetSandboxId()
	// The agent restarts: the VMs ended with the agent process. No time has
	// passed yet, so no TTL has passed when reconcile starts.
	e.rt = newFakeRuntime(t)
	e.rt.files[first] = true
	e.rt.files[second] = true
	var (
		mu    sync.Mutex
		order []string
	)
	e.rt.onDelete = func(id string) {
		mu.Lock()
		order = append(order, id)
		mu.Unlock()
		e.clk.Advance(10 * time.Minute)
	}
	e.restart()
	mu.Lock()
	cleaned := append([]string(nil), order...)
	mu.Unlock()
	if len(cleaned) != 2 || cleaned[0] == cleaned[1] {
		t.Fatalf("startup deleted %v, want each of the two sandboxes once", cleaned)
	}
	reported := map[string]*ownsandv1.SandboxStateEntry{}
	for _, entry := range e.m.StateReport(1, nil).GetSandboxes() {
		reported[entry.GetSandboxId()] = entry
	}
	for i, id := range cleaned {
		wantState, wantReason := ownsandv1.SandboxState_SANDBOX_STATE_FAILED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE
		if i == 1 {
			wantState, wantReason = ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED
		}
		if s, _ := e.m.State(id); s != wantState || endReason(e.m, id) != wantReason {
			t.Fatalf("sandbox cleaned #%d: state %v / %v, want %v / %v", i+1, s, endReason(e.m, id), wantState, wantReason)
		}
		if rec := persistedRecord(t, e.st, id); rec.State != wantState || rec.EndReason != wantReason {
			t.Fatalf("sandbox cleaned #%d: saved record %v / %v, want %v / %v", i+1, rec.State, rec.EndReason, wantState, wantReason)
		}
		entry := reported[id]
		if entry == nil || entry.GetState() != wantState || entry.GetEndReason() != wantReason {
			t.Fatalf("sandbox cleaned #%d: state report entry %v, want %v / %v", i+1, entry, wantState, wantReason)
		}
	}
}

// TestRestartKeepsRecordLiveWhenFileRemovalFails checks that a failed Delete
// at start leaves the record live and persisted, so the next start retries,
// and that the terminal state is reported only after the files are gone.
func TestRestartKeepsRecordLiveWhenFileRemovalFails(t *testing.T) {
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.rt = newFakeRuntime(t)
	e.rt.files[id] = true
	e.rt.deleteFails = 1
	e.restart()
	if !e.rt.hasFiles(id) {
		t.Fatal("files removed although Delete failed")
	}
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("state after failed Delete %v, want RUNNING", s)
	}
	// The record file still holds the live state.
	e.restart()
	if e.rt.hasFiles(id) {
		t.Fatal("files kept after the retry")
	}
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || endReason(e.m, id) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatalf("state after retry %v %v", s, endReason(e.m, id))
	}
}

// TestRemoveAllRetriesFailedDeletion checks that a device removal whose
// runtime deletion fails keeps the failed sandbox tracked, with its record
// and files, and returns the error; the retry deletes it again and wipes the
// local data, and a further call after the complete clean-up does nothing.
func TestRemoveAllRetriesFailedDeletion(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	failed := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	other := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.rt.deleteFails = 1
	if err := e.removeAllAndWipe(ctx); err == nil {
		t.Fatal("RemoveAll returned nil although a runtime Delete failed")
	}
	if e.rt.deleteCalls != 2 {
		t.Fatalf("Delete calls after the first attempt = %d, want 2", e.rt.deleteCalls)
	}
	// Exactly one sandbox is still tracked and still has its record and files.
	tracked := e.m.Entries()
	if len(tracked) != 1 {
		t.Fatalf("tracked sandboxes after a failed deletion = %d, want 1", len(tracked))
	}
	left := tracked[0].GetSandboxId()
	if left != failed && left != other {
		t.Fatalf("unexpected tracked sandbox %q", left)
	}
	if !e.rt.hasFiles(left) {
		t.Fatal("runtime files of the failed sandbox were removed")
	}
	if _, err := os.Stat(e.st.Path(store.SandboxesDir, left+".json")); err != nil {
		t.Fatalf("record of the failed sandbox was wiped: %v", err)
	}

	if err := e.removeAllAndWipe(ctx); err != nil {
		t.Fatalf("retry returned %v", err)
	}
	if e.rt.deleteCalls != 3 {
		t.Fatalf("Delete calls after the retry = %d, want 3 (only the failed sandbox again)", e.rt.deleteCalls)
	}
	if len(e.m.Entries()) != 0 || e.rt.hasFiles(left) {
		t.Fatalf("sandbox kept after the retry: %v", e.m.Entries())
	}
	if _, err := os.Stat(e.st.Path(store.SandboxesDir, left+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("record kept after the complete clean-up: %v", err)
	}

	if err := e.removeAllAndWipe(ctx); err != nil {
		t.Fatalf("RemoveAll after a complete clean-up returned %v", err)
	}
	if e.rt.deleteCalls != 3 {
		t.Fatalf("Delete calls after a complete clean-up = %d, want 3", e.rt.deleteCalls)
	}
}

// TestRemoveAllDropsCompletedDeletionsBeforeRestart checks that a device
// removal in which one runtime deletion succeeds and another fails removes
// the completed sandbox's record at once, keeps the failed one, and that an
// agent restart then neither deletes nor reports the completed sandbox again.
func TestRemoveAllDropsCompletedDeletionsBeforeRestart(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	b := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.rt.deleteFails = 1
	if err := e.removeAllAndWipe(ctx); err == nil {
		t.Fatal("RemoveAll returned nil although a runtime Delete failed")
	}
	if e.rt.deleteCalls != 2 {
		t.Fatalf("Delete calls after the first attempt = %d, want 2", e.rt.deleteCalls)
	}
	var kept, done string
	for _, id := range []string{a, b} {
		if _, err := os.Stat(e.st.Path(store.SandboxesDir, id+".json")); err == nil {
			kept = id
		} else if errors.Is(err, os.ErrNotExist) {
			done = id
		} else {
			t.Fatal(err)
		}
	}
	if kept == "" || done == "" {
		t.Fatalf("records after a partial removal: kept %q, completed %q; want one of each", kept, done)
	}

	e.restart()
	// The restart reconciles only the failed sandbox: its VM outlived the
	// agent, so reconcile deletes it once. The completed sandbox has no
	// record and gets no further Delete.
	if e.rt.deleteCalls != 3 {
		t.Fatalf("Delete calls after the restart = %d, want 3 (one for the remaining sandbox only)", e.rt.deleteCalls)
	}
	if _, ok := e.m.State(done); ok {
		t.Fatal("completed sandbox is tracked again after the restart")
	}
	if s, _ := e.m.State(kept); s != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || endReason(e.m, kept) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatalf("remaining sandbox state after the restart %v %v, want FAILED / LOST_ON_DEVICE", s, endReason(e.m, kept))
	}

	if err := e.removeAllAndWipe(ctx); err != nil {
		t.Fatalf("retry returned %v", err)
	}
	if e.rt.hasFiles(kept) || e.rt.hasFiles(done) {
		t.Fatal("runtime files left after the complete removal")
	}
}

func TestRemoveAllCancelsCreateAndRetriesFailedDeletion(t *testing.T) {
	e := newEnv(t)
	e.rt.block = make(chan struct{})
	e.rt.deleteFails = 1
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	created := make(chan error, 1)
	go func() {
		_, err := e.m.Create(t.Context(), cmd)
		created <- err
	}()
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_CREATING)

	removed := make(chan error, 1)
	go func() { removed <- e.removeAllAndWipe(t.Context()) }()
	select {
	case err := <-created:
		if err == nil {
			t.Fatal("canceled create succeeded")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("removal did not cancel the create")
	}
	select {
	case err := <-removed:
		if err == nil {
			t.Fatal("removal succeeded despite the delete failure")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("removal did not return")
	}
	if entries := e.m.Entries(); len(entries) != 1 || entries[0].GetSandboxId() != id {
		t.Fatalf("sandboxes after the delete failure: %v, want %s", entries, id)
	}
	record := e.st.Path(store.SandboxesDir, id+".json")
	if _, err := os.Stat(record); err != nil {
		t.Fatalf("sandbox record after the delete failure: %v", err)
	}

	// A regression must return from Create even if it bypasses the fence.
	close(e.rt.block)
	requireCreateRefused := func() {
		t.Helper()
		_, err := e.m.Create(t.Context(), e.createCmd(1, time.Hour, time.Hour))
		var ce *CommandError
		if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
			t.Fatalf("fresh create after removal: %v, want FAILED_PRECONDITION", err)
		}
	}
	requireCreateRefused()
	if err := e.removeAllAndWipe(t.Context()); err != nil {
		t.Fatalf("removal retry failed: %v", err)
	}
	requireCreateRefused()
	if entries := e.m.Entries(); len(entries) != 0 {
		t.Errorf("sandboxes after the retry: %v", entries)
	}
	if _, err := os.Stat(record); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("sandbox record after the retry: %v, want absent", err)
	}
	if calls := e.rt.deleteCallCount(); calls != 2 {
		t.Errorf("runtime Delete calls = %d, want 2", calls)
	}
}

// TestRestartPendingCleanupRejectsVMOperations checks that a live record kept
// for a cleanup retry has no VM, so pause, resume and snapshot are rejected
// instead of passing a nil VM to the runtime.
func TestRestartPendingCleanupRejectsVMOperations(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	running := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	paused := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	if _, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: paused}); err != nil {
		t.Fatal(err)
	}
	e.rt = newFakeRuntime(t)
	e.rt.files[running], e.rt.files[paused] = true, true
	e.rt.deleteFails = 2
	e.restart()

	checkFailedPrecondition := func(operation string, err error) {
		t.Helper()
		const want = ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION
		var commandErr *CommandError
		if !errors.As(err, &commandErr) || commandErr == nil {
			t.Errorf("%s during pending restart cleanup: got %T (%v), want *CommandError with code %v", operation, err, err, want)
		} else if commandErr.Code != want {
			t.Errorf("%s during pending restart cleanup: got code %v, want %v", operation, commandErr.Code, want)
		}
	}

	_, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: running})
	checkFailedPrecondition("pause", err)
	_, err = e.m.Resume(ctx, &ownsandv1.ResumeSandboxCommand{SandboxId: paused})
	checkFailedPrecondition("resume", err)
	for _, id := range []string{running, paused} {
		snapshotID, err := uuidv7.NewString()
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.m.CreateSnapshot(ctx, &ownsandv1.CreateSnapshotCommand{SnapshotId: snapshotID, SandboxId: id})
		checkFailedPrecondition("snapshot of "+id, err)
	}
	if s, _ := e.m.State(running); s != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("state %v, want RUNNING", s)
	}
	if s, _ := e.m.State(paused); s != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("state %v, want PAUSED", s)
	}
}

func TestWithRunningRejectsRestartPendingCleanup(t *testing.T) {
	e := newEnv(t)
	entry := e.create(time.Hour, 2*time.Hour)
	id, deadline := entry.GetSandboxId(), entry.GetIdleDeadline().AsTime()
	e.rt = newFakeRuntime(t)
	e.rt.files[id] = true
	e.rt.deleteFails = 1
	e.restart()

	if state, ok := e.m.State(id); !ok || state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("retained state = %v, present = %v, want RUNNING", state, ok)
	}
	if e.m.WithRunning(id, func() { t.Error("called WithRunning callback without a VM") }) {
		t.Error("WithRunning admitted a sandbox without a VM")
	}

	e.clk.Advance(30 * time.Minute)
	e.m.Touch(id)
	sb := e.m.sandboxes[id]
	if !sb.rec.IdleDeadline.Equal(deadline) || sb.idleDirty {
		t.Errorf("Touch left deadline = %v, dirty = %v, want %v and clean", sb.rec.IdleDeadline, sb.idleDirty, deadline)
	}

	e.ex.running[id] = true
	e.clk.Advance(30*time.Minute + time.Second)
	e.m.Tick(context.Background(), false)
	e.m.bg.Wait()
	if !sb.rec.IdleDeadline.Equal(deadline) || sb.idleDirty {
		t.Errorf("Tick left deadline = %v, dirty = %v, want %v and clean", sb.rec.IdleDeadline, sb.idleDirty, deadline)
	}
	if state, _ := e.m.State(id); state != ownsandv1.SandboxState_SANDBOX_STATE_DELETED ||
		endReason(e.m, id) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Errorf("state after Tick = %v, reason = %v, want DELETED/IDLE_TTL_EXPIRED", state, endReason(e.m, id))
	}
	if calls := e.rt.deleteCallCount(); calls != 2 || e.rt.hasFiles(id) {
		t.Errorf("Delete calls = %d, files remain = %v, want two calls and no files", calls, e.rt.hasFiles(id))
	}
}

// TestTouchFileAfterIdleDeadline checks that a file operation that arrives
// after the idle deadline elapsed does not renew it, while one before the
// deadline does, and that a running exec or Touch (exec start/end) still renews.
func TestTouchFileAfterIdleDeadline(t *testing.T) {
	ctx := context.Background()
	t.Run("late file operation does not renew", func(t *testing.T) {
		e := newEnv(t)
		id := e.create(time.Hour, 4*time.Hour).GetSandboxId()
		e.clk.Advance(time.Hour + time.Second)
		e.m.TouchFile(id)
		e.m.Tick(ctx, false)
		e.m.bg.Wait()
		if state, _ := e.m.State(id); state != ownsandv1.SandboxState_SANDBOX_STATE_DELETED ||
			endReason(e.m, id) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
			t.Errorf("state = %v, reason = %v, want DELETED/IDLE_TTL_EXPIRED", state, endReason(e.m, id))
		}
	})
	t.Run("file operation before the deadline renews", func(t *testing.T) {
		e := newEnv(t)
		id := e.create(time.Hour, 4*time.Hour).GetSandboxId()
		e.clk.Advance(59 * time.Minute)
		e.m.TouchFile(id)
		e.clk.Advance(2 * time.Minute)
		e.m.Tick(ctx, false)
		e.m.bg.Wait()
		if state, _ := e.m.State(id); state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			t.Errorf("state = %v, want RUNNING", state)
		}
	})
	t.Run("running exec keeps the sandbox active", func(t *testing.T) {
		e := newEnv(t)
		id := e.create(time.Hour, 4*time.Hour).GetSandboxId()
		e.ex.running[id] = true
		e.clk.Advance(time.Hour + time.Second)
		e.m.TouchFile(id)
		e.m.Tick(ctx, false)
		e.m.bg.Wait()
		if state, _ := e.m.State(id); state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			t.Errorf("state = %v, want RUNNING", state)
		}
	})
	t.Run("Touch still renews an elapsed deadline", func(t *testing.T) {
		e := newEnv(t)
		id := e.create(time.Hour, 4*time.Hour).GetSandboxId()
		e.clk.Advance(time.Hour + time.Second)
		e.m.Touch(id)
		e.m.Tick(ctx, false)
		e.m.bg.Wait()
		if state, _ := e.m.State(id); state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			t.Errorf("state = %v, want RUNNING", state)
		}
	})
}

func TestSurvivingVMIsStoppedAtStart(t *testing.T) {
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.restart() // same runtime: the VM survived
	if ids, _ := e.rt.Running(context.Background()); len(ids) != 0 {
		t.Fatal("surviving VM not stopped")
	}
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_FAILED {
		t.Fatalf("state %v", s)
	}
}

func TestLostVM(t *testing.T) {
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.stopVM(id)
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
	if endReason(e.m, id) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatal("lost VM reason")
	}
}

// loseVMWithFailedEnd stops the VM of the sandbox as a lost VM while the next
// runtime Delete fails, and returns when the failed end left the record in
// DELETING with the ending flag cleared and the runtime Delete was called once.
func (e *env) loseVMWithFailedEnd(id string) {
	e.t.Helper()
	// Look the VM up before the runtime lock: a missing VM fails the test
	// without holding the lock or changing the delete counters. The counters
	// and the VM exit stay in one critical section, so the exit watcher cannot
	// observe the exit with stale counters.
	vm := e.vm(id)
	e.rt.mu.Lock()
	e.rt.deleteFails = 1
	e.rt.deleteCalls = 0
	vm.stop()
	e.rt.mu.Unlock()
	waitFor(e.t, func() bool {
		e.rt.mu.Lock()
		calls := e.rt.deleteCalls
		e.rt.mu.Unlock()
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		return calls == 1 && !e.m.sandboxes[id].ending
	})
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		e.t.Fatalf("state after the failed end %v, want DELETING", s)
	}
	e.m.mu.Lock()
	reason := e.m.sandboxes[id].rec.EndReason
	e.m.mu.Unlock()
	if reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		e.t.Fatalf("recorded end reason %v, want LOST_ON_DEVICE", reason)
	}
}

// TestRestartEndsLostVMAsFailedAfterFailedEnd checks that a lost VM whose end
// failed (the record stays in DELETING with LOST_ON_DEVICE) ends FAILED with
// LOST_ON_DEVICE at the next start, not DELETED.
func TestRestartEndsLostVMAsFailedAfterFailedEnd(t *testing.T) {
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.loseVMWithFailedEnd(id)
	// The exited VM is not in the inventory, like a runtime that skips a VM
	// with a closed exit channel, but its handle and files stay for Delete.
	// Startup therefore reaches it through the saved record and not through
	// the survivor loop.
	ids, err := e.rt.Running(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, listed := range ids {
		if listed == id {
			t.Fatalf("inventory %v lists the exited VM %s", ids, id)
		}
	}
	if !e.rt.hasFiles(id) {
		t.Fatal("runtime files removed although the first Delete failed")
	}
	e.restart()
	if calls := e.rt.deleteCallCount(); calls != 2 {
		t.Fatalf("runtime Delete calls %d, want 2 (the failed end and the startup retry)", calls)
	}
	if e.rt.hasFiles(id) {
		t.Fatal("runtime files kept after the startup Delete")
	}
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || endReason(e.m, id) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatalf("state after restart %v %v, want FAILED LOST_ON_DEVICE", s, endReason(e.m, id))
	}
}

// TestTickRetriesFailedEndOfLostVM checks that a running agent ends a lost VM
// whose first end failed as FAILED/LOST_ON_DEVICE at a later Tick, without a
// passed deadline, and notifies the exec tracker exactly once.
func TestTickRetriesFailedEndOfLostVM(t *testing.T) {
	e, ends := newTickEndEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.loseVMWithFailedEnd(id)
	if n := e.ex.endedCalls(id); n != 0 {
		t.Fatalf("exec tracker notified %d times before the VM was stopped", n)
	}
	if scheduled := ends.tick(e, id, false); scheduled != 1 {
		t.Fatalf("Tick scheduled %d lost VM retries, want 1", scheduled)
	}
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
	if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatalf("end reason %v, want LOST_ON_DEVICE", r)
	}
	// Further Ticks leave the terminal record alone, including during a resend.
	for _, resend := range []bool{false, true} {
		if scheduled := ends.tick(e, id, resend); scheduled != 0 {
			t.Fatalf("Tick with resend=%t scheduled %d ends after lost VM cleanup, want 0", resend, scheduled)
		}
	}
	if n := e.ex.endedCalls(id); n != 1 {
		t.Fatalf("exec tracker notified %d times, want 1", n)
	}
	e.rt.mu.Lock()
	calls := e.rt.deleteCalls
	e.rt.mu.Unlock()
	if calls != 2 {
		t.Fatalf("runtime Delete calls %d, want 2", calls)
	}
}

// TestFailedEndOfLostVMKeepsDeadlineWinning checks that a passed TTL deadline
// wins over the recorded LOST_ON_DEVICE of a failed end, at a Tick and at a
// restart.
func TestFailedEndOfLostVMKeepsDeadlineWinning(t *testing.T) {
	for _, restart := range []bool{false, true} {
		e := newEnv(t)
		id := e.create(5*time.Minute, 2*time.Hour).GetSandboxId()
		e.loseVMWithFailedEnd(id)
		e.clk.Advance(10 * time.Minute)
		if restart {
			e.restart()
		} else {
			e.m.Tick(context.Background(), false)
		}
		waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
		if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
			t.Fatalf("restart=%v: end reason %v, want IDLE_TTL_EXPIRED", restart, r)
		}
	}
}

func TestFailedEndOfPausedLostVMIgnoresIdleDeadline(t *testing.T) {
	for _, tc := range []struct {
		name      string
		elapsed   time.Duration
		wantState ownsandv1.SandboxState
		wantEnd   ownsandv1.SandboxEndReason
	}{
		{"idle passed", 10 * time.Minute, ownsandv1.SandboxState_SANDBOX_STATE_FAILED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE},
		{"max passed", 2 * time.Hour, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED},
	} {
		for _, retry := range []string{"tick", "restart"} {
			t.Run(tc.name+"/"+retry, func(t *testing.T) {
				ctx := context.Background()
				e := newEnv(t)
				id := e.create(5*time.Minute, time.Hour).GetSandboxId()
				if entry, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
					t.Fatalf("pause: %v %v", entry, err)
				}
				e.loseVMWithFailedEnd(id)
				if n := e.ex.endedCalls(id); n != 0 {
					t.Fatalf("exec tracker notified %d times before cleanup succeeded", n)
				}
				e.clk.Advance(tc.elapsed)
				if retry == "restart" {
					e.restart()
				} else {
					e.m.Tick(ctx, false)
				}
				waitState(t, e.m, id, tc.wantState)
				if reason := endReason(e.m, id); reason != tc.wantEnd {
					t.Fatalf("end reason %v, want %v", reason, tc.wantEnd)
				}
				if retry == "tick" {
					e.m.Tick(ctx, true)
					e.ex.mu.Lock()
					reason, calls := e.ex.ended[id], e.ex.calls[id]
					e.ex.mu.Unlock()
					if reason != tc.wantEnd || calls != 1 {
						t.Fatalf("exec tracker notified %d times with %v, want 1 with %v", calls, reason, tc.wantEnd)
					}
				}
			})
		}
	}
}

func TestRestartLegacyFailedEndOfPausedLostVM(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	id := e.create(5*time.Minute, time.Hour).GetSandboxId()
	if entry, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("pause: %v %v", entry, err)
	}
	e.loseVMWithFailedEnd(id)
	data, err := os.ReadFile(e.st.Path(store.SandboxesDir, id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var record map[string]json.RawMessage
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	delete(record, "paused_at_end")
	if err := e.st.SaveSandbox(id, record); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(10 * time.Minute)
	e.restart()
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if reason := endReason(e.m, id); reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("legacy end reason %v, want IDLE_TTL_EXPIRED", reason)
	}
}

// TestRestartEndsFailedCallerDeleteAsDeleted checks that a DELETING record
// with a caller or TTL reason still ends DELETED with that reason at a start.
func TestRestartEndsFailedCallerDeleteAsDeleted(t *testing.T) {
	e := newEnv(t)
	caller := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.failCallerDelete(caller, false)
	ttl := e.create(10*time.Minute, time.Hour).GetSandboxId()
	e.rt.mu.Lock()
	e.rt.deleteFails = 1
	e.rt.mu.Unlock()
	e.clk.Advance(11 * time.Minute)
	e.m.Tick(context.Background(), false)
	waitFor(t, func() bool {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		sb := e.m.sandboxes[ttl]
		return !sb.ending && sb.rec.State == ownsandv1.SandboxState_SANDBOX_STATE_DELETING
	})
	e.restart()
	if s, _ := e.m.State(caller); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || endReason(e.m, caller) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("caller delete %v %v", s, endReason(e.m, caller))
	}
	if s, _ := e.m.State(ttl); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || endReason(e.m, ttl) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("ttl end %v %v", s, endReason(e.m, ttl))
	}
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

func TestCreateFirstRecordFailureRollsBack(t *testing.T) {
	e := newEnv(t)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	blockRecord(t, e.st, id)
	_, err := e.m.Create(context.Background(), cmd)
	requireInternal(t, err)
	if e.rt.startCount() != 0 {
		t.Fatal("a VM started although the record was not saved")
	}
	if _, ok := e.m.State(id); ok {
		t.Fatal("unrecorded sandbox is still known")
	}
	if len(e.m.Entries()) != 0 || len(e.m.StateReport(1, nil).GetSandboxes()) != 0 || e.m.Busy() {
		t.Fatal("unrecorded sandbox is still reported or busy")
	}
	// The rolled-back sandbox does not count against the limits: three more
	// one-vCPU sandboxes and the retry below fill the four-vCPU device.
	for range 3 {
		if _, err := e.m.Create(context.Background(), e.createCmd(1, time.Hour, time.Hour)); err != nil {
			t.Fatalf("create after rollback: %v", err)
		}
	}
	// A retry of the same command after the store recovers creates one VM.
	unblockRecord(t, e.st, id)
	entry, err := e.m.Create(context.Background(), cmd)
	if err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("retry %v %v", entry, err)
	}
	if e.rt.startCount() != 4 {
		t.Fatalf("starts %d, want 4", e.rt.startCount())
	}
}

func TestCreateRunningRecordFailureStillWatchesVM(t *testing.T) {
	e := newEnv(t)
	e.m.runningBackoff = time.Millisecond
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	// The first save works; the running save fails.
	e.rt.onCreate = func(vmruntime.Spec) { blockRecord(t, e.st, id) }
	_, err := e.m.Create(context.Background(), cmd)
	requireInternal(t, err)
	if e.rt.startCount() != 1 {
		t.Fatalf("starts %d, want 1", e.rt.startCount())
	}
	if _, ok := e.m.State(id); !ok {
		t.Fatal("sandbox with a running VM is not tracked")
	}
	// Once the store works again, the VM exit ends the record.
	unblockRecord(t, e.st, id)
	e.stopVM(id)
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
	if endReason(e.m, id) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatal("lost VM reason")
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
		if err := os.Remove(agentFile); err != nil {
			t.Error(err)
			return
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

// TestCreateRecoversFromOneRevisionFailure checks that one failed revision
// write after the VM started does not fail the create: the next attempt
// publishes RUNNING, with the one VM that already runs.
func TestCreateRecoversFromOneRevisionFailure(t *testing.T) {
	e := newEnv(t)
	e.m.runningBackoff = time.Millisecond
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	var restore func()
	e.rt.onCreate = func(vmruntime.Spec) { restore = failRevisions(t, e.st) }
	attempts := 0
	e.m.onRunningCommitFailed = func(attempt int, willRetry bool) {
		attempts++
		if !willRetry {
			t.Error("the first failure did not schedule a retry")
		}
		if state, _ := e.m.State(id); state != ownsandv1.SandboxState_SANDBOX_STATE_CREATING {
			t.Errorf("a revision failure changed the record to %v", state)
		}
		restore()
	}
	entry, err := e.m.Create(context.Background(), cmd)
	if err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("create %v %v", entry, err)
	}
	if attempts != 1 || e.rt.startCount() != 1 {
		t.Fatalf("failed attempts %d, VM starts %d, want 1 and 1", attempts, e.rt.startCount())
	}
	if got := persistedState(t, e.st, id); got != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("saved record state %v, want RUNNING", got)
	}
	requireStates(t, e.out.states(id), []ownsandv1.SandboxState{ownsandv1.SandboxState_SANDBOX_STATE_CREATING, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING})
	if ids, _ := e.rt.Running(context.Background()); len(ids) != 1 {
		t.Fatalf("running VMs %v, want one", ids)
	}
}

func TestCreateRejectsVMExitBeforeRunningRecordRetry(t *testing.T) {
	e := newEnv(t)
	e.m.runningBackoff = time.Millisecond
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	var restore func()
	e.rt.onCreate = func(vmruntime.Spec) { restore = failRevisions(t, e.st) }
	attempts := 0
	e.m.onRunningCommitFailed = func(attempt int, willRetry bool) {
		attempts++
		if attempt != 1 || !willRetry {
			t.Fatalf("attempt %d willRetry %v, want the first failure with a retry", attempt, willRetry)
		}
		e.stopVM(id)
		restore()
	}

	entry, err := e.m.Create(t.Context(), cmd)
	requireInternal(t, err)
	rec := persistedRecord(t, e.st, id)
	if rec.State != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || rec.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		t.Fatalf("saved state = %v, reason = %v, want FAILED / CREATE_FAILED", rec.State, rec.EndReason)
	}
	if !proto.Equal(rec.Entry(e.m.Epoch()), entry) {
		t.Fatalf("saved entry = %v, want create result %v", rec.Entry(e.m.Epoch()), entry)
	}
	if attempts != 1 || e.rt.startCount() != 1 {
		t.Fatalf("failed attempts %d, VM starts %d, want 1 and 1", attempts, e.rt.startCount())
	}
	if e.rt.hasFiles(id) {
		t.Fatal("VM files remain after failed-create cleanup")
	}
	requireStates(t, e.out.states(id), []ownsandv1.SandboxState{
		ownsandv1.SandboxState_SANDBOX_STATE_CREATING,
		ownsandv1.SandboxState_SANDBOX_STATE_DELETING,
		ownsandv1.SandboxState_SANDBOX_STATE_FAILED,
	})
}

// TestCreateFailsWhenVMExitsDuringRunningSave closes the VM exit signal while
// a successful RUNNING save completes. The exit watcher waits for the create
// command lock, so only the create can account for the exit. It must report a
// failure, never queue RUNNING, and run the create-failure lifecycle with
// consistent record revisions.
func TestCreateFailsWhenVMExitsDuringRunningSave(t *testing.T) {
	t.Parallel()
	const (
		creating = ownsandv1.SandboxState_SANDBOX_STATE_CREATING
		deleting = ownsandv1.SandboxState_SANDBOX_STATE_DELETING
		failed   = ownsandv1.SandboxState_SANDBOX_STATE_FAILED
	)
	e := newEnv(t)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	var savedRevision uint64
	e.m.afterRunningSave = func() {
		e.m.afterRunningSave = nil
		// The hook runs under m.mu right after the RUNNING save succeeded.
		savedRevision = persistedRecord(t, e.st, id).Revision
		e.stopVM(id)
	}

	entry, err := e.m.Create(t.Context(), cmd)
	requireInternal(t, err)
	if savedRevision == 0 {
		t.Fatal("the running save hook did not run")
	}
	rec := persistedRecord(t, e.st, id)
	if rec.State != failed || rec.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		t.Fatalf("saved state = %v, reason = %v, want FAILED / CREATE_FAILED", rec.State, rec.EndReason)
	}
	if !proto.Equal(rec.Entry(e.m.Epoch()), entry) {
		t.Fatalf("saved entry = %v, want create result %v", rec.Entry(e.m.Epoch()), entry)
	}
	if got := entry.GetRevision().GetCounter(); got <= savedRevision {
		t.Fatalf("failed revision %d, want above the unpublished RUNNING revision %d", got, savedRevision)
	}
	if e.rt.hasFiles(id) {
		t.Fatal("VM files remain after failed-create cleanup")
	}
	if ids, _ := e.rt.Running(t.Context()); len(ids) != 0 {
		t.Fatalf("running VMs %v, want none", ids)
	}
	requireStates(t, e.out.states(id), []ownsandv1.SandboxState{creating, deleting, failed})
}

// TestCreateRestoresPublishedRecordWhenExitedVMEndFails fails the first end
// commit after a VM exit during the RUNNING save. The unpublished RUNNING
// record must not stay on disk: the durable record must equal the published
// CREATING record, and a later Tick must still end the sandbox.
func TestCreateRestoresPublishedRecordWhenExitedVMEndFails(t *testing.T) {
	t.Parallel()
	const creating = ownsandv1.SandboxState_SANDBOX_STATE_CREATING
	e := newEnv(t)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	var restore func()
	var savedRevision uint64
	e.m.afterRunningSave = func() {
		e.m.afterRunningSave = nil
		savedRevision = persistedRecord(t, e.st, id).Revision
		e.stopVM(id)
		// The next revision write, the first end commit, fails.
		restore = failRevisions(t, e.st)
	}

	entry, err := e.m.Create(t.Context(), cmd)
	requireInternal(t, err)
	if entry != nil || restore == nil {
		t.Fatalf("create entry = %v (hook ran %v), want none after a failed end", entry, restore != nil)
	}
	published := e.out.states(id)
	requireStates(t, published, []ownsandv1.SandboxState{creating})
	rec := persistedRecord(t, e.st, id)
	if rec.State != creating || rec.Revision >= savedRevision {
		t.Fatalf("saved record = state %v revision %d, want the published CREATING record below revision %d", rec.State, rec.Revision, savedRevision)
	}

	restore()
	e.tickAndWait()
	if got := persistedState(t, e.st, id); got == creating || got == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("saved state after retry = %v, want the sandbox ended", got)
	}
}

// TestCreatePublishesRunningWhenVMLivesDuringRunningSave keeps the normal
// path: a live VM publishes the saved revision.
func TestCreatePublishesRunningWhenVMLivesDuringRunningSave(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	ran := false
	e.m.afterRunningSave = func() { e.m.afterRunningSave = nil; ran = true }

	entry, err := e.m.Create(t.Context(), cmd)
	if err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING || !ran {
		t.Fatalf("create = %v, %v (hook ran %v), want RUNNING", entry, err, ran)
	}
	rec := persistedRecord(t, e.st, id)
	if rec.State != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING || rec.Revision != entry.GetRevision().GetCounter() {
		t.Fatalf("saved record = %v, want RUNNING at the reply revision of %v", rec, entry)
	}
	requireStates(t, e.out.states(id), []ownsandv1.SandboxState{ownsandv1.SandboxState_SANDBOX_STATE_CREATING, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING})
}

// cancellationWakeUpBound bounds how long a fixture waits for a cancelled
// context to wake a retry wait. It is far below the package timeout and far
// above the time a working wake-up needs.
const cancellationWakeUpBound = 30 * time.Second

func TestCreateStopsRetryingRunningRecordAfterCancellation(t *testing.T) {
	e := newEnv(t)
	e.m.runningBackoff = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	var restore func()
	e.rt.onCreate = func(vmruntime.Spec) { restore = failRevisions(t, e.st) }
	failures := 0
	e.m.onRunningCommitFailed = func(attempt int, willRetry bool) {
		failures++
		if attempt != 1 || !willRetry {
			t.Errorf("attempt %d willRetry = %t, want 1 and true", attempt, willRetry)
		}
		restore()
		cancel()
	}

	// The retry wait is one hour long, so a wait that ignores the cancelled
	// context would block Create until the package timeout. Run Create in a
	// goroutine and bound the wait so a missing wake-up fails this fixture
	// with a focused message instead.
	type createResult struct {
		entry *ownsandv1.SandboxStateEntry
		err   error
	}
	created := make(chan createResult, 1)
	go func() {
		entry, err := e.m.Create(ctx, cmd)
		created <- createResult{entry, err}
	}()
	var entry *ownsandv1.SandboxStateEntry
	select {
	case res := <-created:
		entry = res.entry
		requireInternal(t, res.err)
	case <-time.After(cancellationWakeUpBound):
		t.Fatalf("Create did not return within %s of cancelling the context: the running-record retry wait ignored the cancellation", cancellationWakeUpBound)
	}
	rec := persistedRecord(t, e.st, id)
	if rec.State != ownsandv1.SandboxState_SANDBOX_STATE_FAILED ||
		rec.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED ||
		!proto.Equal(rec.Entry(e.m.Epoch()), entry) {
		t.Fatalf("saved record = %v / %v, result = %v, want a matching FAILED / CREATE_FAILED entry", rec.State, rec.EndReason, entry)
	}
	requireStates(t, e.out.states(id), []ownsandv1.SandboxState{
		ownsandv1.SandboxState_SANDBOX_STATE_CREATING,
		ownsandv1.SandboxState_SANDBOX_STATE_DELETING,
		ownsandv1.SandboxState_SANDBOX_STATE_FAILED,
	})
	if failures != 1 || e.rt.startCount() != 1 || e.rt.deleteCalls != 1 {
		t.Fatalf("failed attempts %d, VM starts %d, deletes %d, want 1 each", failures, e.rt.startCount(), e.rt.deleteCalls)
	}
	if ids, err := e.rt.Running(context.Background()); err != nil || len(ids) != 0 || e.rt.hasFiles(id) {
		t.Fatalf("running VMs %v, error %v, files remain %t", ids, err, e.rt.hasFiles(id))
	}
}

func TestRemovalOwnsTeardownAfterRunningRecordSaveFails(t *testing.T) {
	for _, tc := range []struct {
		name     string
		attempts int
	}{
		{name: "wake a waiting retry", attempts: DefaultRunningAttempts},
		{name: "refuse fallback teardown", attempts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				e.m.runningAttempts = tc.attempts
				e.m.runningBackoff = time.Hour
				e.rt.block = make(chan struct{})
				e.rt.createStarted = make(chan struct{})
				e.rt.deleteFails = 1
				failed := make(chan bool, tc.attempts)
				resumeFailure := make(chan struct{})
				resume := sync.OnceFunc(func() { close(resumeFailure) })
				e.m.onRunningCommitFailed = func(_ int, willRetry bool) {
					failed <- willRetry
					<-resumeFailure
				}

				ctx, cancel := context.WithCancel(t.Context())
				var workers sync.WaitGroup
				defer func() {
					cancel()
					resume()
					workers.Wait()
				}()
				cmd := e.createCmd(1, time.Hour, time.Hour)
				id := cmd.GetSandboxId()
				type result struct {
					entry *ownsandv1.SandboxStateEntry
					err   error
				}
				created := make(chan result, 1)
				workers.Go(func() {
					entry, err := e.m.Create(ctx, cmd)
					created <- result{entry, err}
				})
				<-e.rt.createStarted
				path := e.st.Path(store.SandboxesDir, id+".json")
				original, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				blockRecord(t, e.st, id)
				close(e.rt.block)
				if willRetry := <-failed; willRetry != (tc.attempts > 1) {
					t.Fatalf("willRetry = %v with %d attempts", willRetry, tc.attempts)
				}
				if tc.attempts > 1 {
					resume()
					synctest.Wait() // Create is now in the retry wait.
				}

				// Hold removal after closing admission so the create must
				// leave teardown to removal even before removal cancels
				// runtime starts or acquires the sandbox command lock.
				finishImport, err := e.m.BeginSnapshotImport()
				if err != nil {
					t.Fatal(err)
				}
				defer finishImport()
				removed := make(chan error, 1)
				workers.Go(func() { removed <- e.removeAllAndWipe(ctx) })
				synctest.Wait()
				unblockRecord(t, e.st, id)
				if err := os.WriteFile(path, original, 0o600); err != nil {
					t.Fatal(err)
				}
				resume()
				synctest.Wait()
				select {
				case res := <-created:
					var ce *CommandError
					if !errors.As(res.err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED ||
						res.entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_CREATING {
						t.Fatalf("create returned %v, %v, want CREATING and ABORTED", res.entry, res.err)
					}
				default:
					t.Fatal("create did not return when removal started")
				}
				if tc.attempts == 1 {
					// An unexpected VM exit during removal must leave
					// runtime cleanup with removal too.
					e.stopVM(id)
					synctest.Wait()
				}
				if calls := e.rt.deleteCallCount(); calls != 0 {
					t.Fatalf("runtime Delete calls before removal drained imports = %d, want 0", calls)
				}
				if state := persistedState(t, e.st, id); state != ownsandv1.SandboxState_SANDBOX_STATE_CREATING {
					t.Fatalf("persisted state = %v, want CREATING", state)
				}

				finishImport()
				if err := <-removed; err == nil {
					t.Fatal("removal succeeded despite the delete failure")
				}
				if err := e.removeAllAndWipe(ctx); err != nil {
					t.Fatalf("removal retry failed: %v", err)
				}
				if calls := e.rt.deleteCallCount(); calls != 2 {
					t.Fatalf("runtime Delete calls = %d, want 2", calls)
				}
				if entries := e.m.Entries(); len(entries) != 0 || e.rt.hasFiles(id) {
					t.Errorf("sandbox kept after removal: %v", entries)
				}
				requireStates(t, e.out.states(id), []ownsandv1.SandboxState{ownsandv1.SandboxState_SANDBOX_STATE_CREATING})
			})
		})
	}
}

func TestCreateRecoversFromOneRecordSaveFailure(t *testing.T) {
	t.Run("unacknowledged", func(t *testing.T) {
		testCreateRunningRecordSaveFailures(t, 1, false)
	})
	t.Run("acknowledged", func(t *testing.T) {
		testCreateRunningRecordSaveFailures(t, 1, true)
	})
}

func TestCreateStopsVMWhenRunningRecordCannotBePublishedAfterSaveFailures(t *testing.T) {
	testCreateRunningRecordSaveFailures(t, DefaultRunningAttempts, false)
}

func testCreateRunningRecordSaveFailures(t *testing.T, failures int, acked bool) {
	t.Helper()
	e := newEnv(t)
	e.m.runningBackoff = time.Millisecond
	ctx := context.Background()
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	var creating *ownsandv1.SandboxStateEntry
	e.rt.onCreate = func(vmruntime.Spec) {
		rec := persistedRecord(t, e.st, id)
		creating = rec.Entry(e.m.Epoch())
		if acked {
			e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: creating.GetRevision()})
		}
		blockRecord(t, e.st, id)
	}
	attempts := 0
	e.m.onRunningCommitFailed = func(attempt int, willRetry bool) {
		attempts++
		if attempt != attempts || willRetry != (attempt < DefaultRunningAttempts) {
			t.Errorf("attempt %d willRetry %v after %d failures", attempt, willRetry, attempts)
		}
		if state, _ := e.m.State(id); state != creating.GetState() {
			t.Errorf("state = %v, want CREATING", state)
		}
		report := e.m.StateReport(uint64(attempt), nil).GetSandboxes()
		if len(report) != 1 || !proto.Equal(report[0], creating) {
			t.Errorf("report = %v, want the original CREATING entry %v", report, creating)
		}
		e.m.mu.Lock()
		gotAcked := e.m.sandboxes[id].rec.Acked
		e.m.mu.Unlock()
		if gotAcked != acked {
			t.Errorf("Acked = %t, want %t", gotAcked, acked)
		}
		wantUpdates := 1
		if !acked {
			wantUpdates += attempts - 1
		}
		if got := len(e.out.entries); got != wantUpdates {
			t.Errorf("updates before resend = %d, want %d", got, wantUpdates)
		}
		e.m.Tick(ctx, true)
		if !acked {
			wantUpdates++
		}
		if got := len(e.out.entries); got != wantUpdates {
			t.Errorf("updates after resend = %d, want %d", got, wantUpdates)
		}
		for _, update := range e.out.entries {
			if !proto.Equal(update, creating) {
				t.Errorf("update = %v, want the original CREATING entry %v", update, creating)
			}
		}
		called := false
		if e.m.WithRunning(id, func() { called = true }) || called {
			t.Error("WithRunning admitted a sandbox whose RUNNING save failed")
		}
		if attempt == failures {
			unblockRecord(t, e.st, id)
		}
	}
	entry, err := e.m.Create(ctx, cmd)
	if attempts != failures || e.rt.startCount() != 1 {
		t.Fatalf("failed attempts %d, VM starts %d, want %d and 1", attempts, e.rt.startCount(), failures)
	}
	rec := persistedRecord(t, e.st, id)
	if !proto.Equal(rec.Entry(e.m.Epoch()), entry) {
		t.Fatalf("saved entry = %v, want create result %v", rec.Entry(e.m.Epoch()), entry)
	}
	if failures == DefaultRunningAttempts {
		requireInternal(t, err)
		if rec.State != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || rec.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
			t.Fatalf("saved record state = %v, reason = %v, want FAILED / CREATE_FAILED", rec.State, rec.EndReason)
		}
		if ids, _ := e.rt.Running(ctx); len(ids) != 0 || e.rt.hasFiles(id) {
			t.Fatalf("VM %v or its files remain", ids)
		}
		requireStates(t, e.out.states(id), []ownsandv1.SandboxState{
			ownsandv1.SandboxState_SANDBOX_STATE_CREATING,
			ownsandv1.SandboxState_SANDBOX_STATE_DELETING,
			ownsandv1.SandboxState_SANDBOX_STATE_FAILED,
		})
		return
	}
	if err != nil || rec.State != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING || rec.Revision <= creating.GetRevision().GetCounter() || rec.Acked {
		t.Fatalf("create result = %v, saved Acked = %t, error = %v, want an unacknowledged RUNNING entry with a new revision", entry, rec.Acked, err)
	}
	if last := e.out.entries[len(e.out.entries)-1]; !proto.Equal(last, entry) {
		t.Fatalf("last update = %v, want saved RUNNING entry %v", last, entry)
	}
	called := false
	if !e.m.WithRunning(id, func() { called = true }) || !called {
		t.Fatal("WithRunning refused the sandbox after its RUNNING save succeeded")
	}
}

// TestCreateStopsVMWhenRunningRecordCannotBePublished checks that a create
// whose RUNNING record fails every attempt does not report success with a VM
// that nobody tracks: it ends the sandbox as CREATE_FAILED and stops the VM.
func TestCreateStopsVMWhenRunningRecordCannotBePublished(t *testing.T) {
	e := newEnv(t)
	e.m.runningBackoff = time.Millisecond
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	var restore func()
	e.rt.onCreate = func(vmruntime.Spec) { restore = failRevisions(t, e.st) }
	attempts := 0
	e.m.onRunningCommitFailed = func(attempt int, willRetry bool) {
		attempts++
		if attempt != attempts || willRetry != (attempt < DefaultRunningAttempts) {
			t.Errorf("attempt %d willRetry %v after %d failures", attempt, willRetry, attempts)
		}
		if !willRetry {
			// The store works again for the teardown.
			restore()
		}
	}
	entry, err := e.m.Create(context.Background(), cmd)
	requireInternal(t, err)
	if attempts != DefaultRunningAttempts {
		t.Fatalf("failed attempts %d, want %d", attempts, DefaultRunningAttempts)
	}
	if entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || entry.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		t.Fatalf("entry %v", entry)
	}
	if ids, _ := e.rt.Running(context.Background()); len(ids) != 0 || e.rt.hasFiles(id) {
		t.Fatalf("VM %v or its files remain", ids)
	}
	if got := persistedState(t, e.st, id); got != ownsandv1.SandboxState_SANDBOX_STATE_FAILED {
		t.Fatalf("saved record state %v, want FAILED", got)
	}
	if e.ex.ended[id] != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		t.Fatal("execs not ended with the sandbox")
	}
	for _, state := range e.out.states(id) {
		if state == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			t.Fatal("RUNNING reported for a sandbox that did not publish it")
		}
	}
	if e.rt.startCount() != 1 {
		t.Fatalf("VM starts %d, want 1", e.rt.startCount())
	}
}

func TestCreateFailureEndRetry(t *testing.T) {
	const (
		deleting = ownsandv1.SandboxState_SANDBOX_STATE_DELETING
		failed   = ownsandv1.SandboxState_SANDBOX_STATE_FAILED
		reason   = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED
	)
	for _, retry := range []string{"restart", "deadline"} {
		t.Run(retry, func(t *testing.T) {
			e := newEnv(t)
			e.m.runningBackoff = time.Millisecond
			cmd := e.createCmd(1, time.Hour, 2*time.Hour)
			id := cmd.GetSandboxId()
			var restore func()
			e.rt.onCreate = func(vmruntime.Spec) { restore = failRevisions(t, e.st) }
			e.m.onRunningCommitFailed = func(_ int, willRetry bool) {
				if !willRetry {
					restore()
					e.rt.mu.Lock()
					e.rt.deleteFails = 1
					e.rt.mu.Unlock()
				}
			}
			entry, err := e.m.Create(context.Background(), cmd)
			requireInternal(t, err)
			if entry != nil {
				t.Fatalf("create returned entry %v after cleanup failed", entry)
			}
			if got := persistedState(t, e.st, id); got != deleting {
				t.Fatalf("saved state after failed cleanup = %v, want DELETING", got)
			}
			e.m.mu.Lock()
			gotReason, ending := e.m.sandboxes[id].rec.EndReason, e.m.sandboxes[id].ending
			e.m.mu.Unlock()
			if gotReason != reason || ending {
				t.Fatalf("failed cleanup left reason %v and ending %v, want CREATE_FAILED and false", gotReason, ending)
			}

			var reported *ownsandv1.SandboxStateEntry
			if retry == "restart" {
				e.restart()
				report := e.m.StateReport(1, nil)
				if len(report.GetSandboxes()) != 1 {
					t.Fatalf("state report contains %d sandboxes, want 1", len(report.GetSandboxes()))
				}
				reported = report.GetSandboxes()[0]
			} else {
				e.tickAndWait()
				if calls := e.rt.deleteCallCount(); calls != 1 {
					t.Fatalf("runtime Delete called %d times before the deadline, want 1", calls)
				}
				e.clk.Advance(3 * time.Hour)
				e.tickAndWait()
				reported = e.out.lastEntry(id)
				e.tickAndWait()
				if calls := e.ex.endedCalls(id); calls != 1 || e.ex.ended[id] != reason {
					t.Fatalf("exec tracker received %d notifications with reason %v, want one CREATE_FAILED", calls, e.ex.ended[id])
				}
			}
			if reported.GetSandboxId() != id || reported.GetState() != failed || reported.GetEndReason() != reason {
				t.Fatalf("reported sandbox after retry = %v, want FAILED / CREATE_FAILED", reported)
			}
			if got := persistedState(t, e.st, id); got != failed {
				t.Fatalf("saved state after retry = %v, want FAILED", got)
			}
		})
	}
}

// TestCreateFailureEndRetriesAfterConfirmedVMExit checks that a failed
// runtime delete of a CREATE_FAILED end does not lose a confirmed VM exit:
// the next Tick before any TTL retries the cleanup and publishes the terminal
// FAILED / CREATE_FAILED entry. A VM that still runs is not retried before
// the deadline.
func TestCreateFailureEndRetriesAfterConfirmedVMExit(t *testing.T) {
	const (
		deleting = ownsandv1.SandboxState_SANDBOX_STATE_DELETING
		failed   = ownsandv1.SandboxState_SANDBOX_STATE_FAILED
		reason   = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED
	)
	for _, exited := range []bool{true, false} {
		name := "vm still running"
		if exited {
			name = "vm exited during the failed delete"
		}
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.m.runningBackoff = time.Millisecond
			cmd := e.createCmd(1, time.Hour, 2*time.Hour)
			id := cmd.GetSandboxId()
			var restore func()
			e.rt.onCreate = func(vmruntime.Spec) { restore = failRevisions(t, e.st) }
			e.m.onRunningCommitFailed = func(_ int, willRetry bool) {
				if willRetry {
					return
				}
				restore()
				e.rt.mu.Lock()
				e.rt.deleteFails = 1
				e.rt.mu.Unlock()
				if exited {
					// The VM exits while the first runtime delete runs and fails.
					e.rt.onDelete = func(string) {
						e.rt.onDelete = nil
						e.stopVM(id)
					}
				}
			}
			entry, err := e.m.Create(context.Background(), cmd)
			requireInternal(t, err)
			if entry != nil {
				t.Fatalf("create returned entry %v after cleanup failed", entry)
			}
			if got := persistedState(t, e.st, id); got != deleting {
				t.Fatalf("saved state after failed cleanup = %v, want DELETING", got)
			}
			if calls := e.rt.deleteCallCount(); calls != 1 {
				t.Fatalf("runtime Delete called %d times by the create, want 1", calls)
			}

			e.tickAndWait()
			if !exited {
				// The VM runs and no deadline passed, so Tick leaves the end alone.
				if calls := e.rt.deleteCallCount(); calls != 1 {
					t.Fatalf("runtime Delete called %d times before the deadline, want 1", calls)
				}
				if got := persistedState(t, e.st, id); got != deleting {
					t.Fatalf("saved state = %v, want DELETING until the deadline", got)
				}
				return
			}
			if calls := e.rt.deleteCallCount(); calls != 2 {
				t.Fatalf("runtime Delete called %d times after the next Tick, want 2", calls)
			}
			rec := persistedRecord(t, e.st, id)
			if rec.State != failed || rec.EndReason != reason {
				t.Fatalf("saved record state = %v, reason = %v, want FAILED / CREATE_FAILED", rec.State, rec.EndReason)
			}
			if last := e.out.lastEntry(id); last.GetState() != failed || last.GetEndReason() != reason {
				t.Fatalf("last published entry = %v, want FAILED / CREATE_FAILED", last)
			}
			if e.rt.hasFiles(id) {
				t.Fatal("runtime files remain after the retried cleanup")
			}
			if calls := e.ex.endedCalls(id); calls != 1 || e.ex.ended[id] != reason {
				t.Fatalf("exec tracker received %d notifications with reason %v, want one CREATE_FAILED", calls, e.ex.ended[id])
			}
		})
	}
}

// TestCreateKeepsSandboxTrackedWhenTheEndFails checks that, when neither the
// RUNNING record nor the end of the sandbox can be recorded, the sandbox and
// its VM stay tracked, and that a delete or a TTL tick ends them later.
func TestCreateKeepsSandboxTrackedWhenTheEndFails(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  func(t *testing.T, e *env, id string)
		want ownsandv1.SandboxEndReason
	}{
		{"delete", func(t *testing.T, e *env, id string) {
			if _, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: id}); err != nil {
				t.Fatal(err)
			}
		}, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER},
		{"ttl", func(t *testing.T, e *env, id string) {
			e.clk.Advance(2 * time.Hour)
			e.m.Tick(context.Background(), false)
			waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
		}, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.m.runningBackoff = time.Millisecond
			cmd := e.createCmd(1, time.Hour, time.Hour)
			id := cmd.GetSandboxId()
			var restore func()
			e.rt.onCreate = func(vmruntime.Spec) { restore = failRevisions(t, e.st) }
			_, err := e.m.Create(context.Background(), cmd)
			requireInternal(t, err)
			if _, ok := e.m.State(id); !ok {
				t.Fatal("sandbox with a running VM is not tracked")
			}
			if ids, _ := e.rt.Running(context.Background()); len(ids) != 1 {
				t.Fatalf("running VMs %v, want the one that started", ids)
			}
			e.m.mu.Lock()
			ending := e.m.sandboxes[id].ending
			e.m.mu.Unlock()
			if ending {
				t.Fatal("the failed end left the sandbox ending, so no later end could retry")
			}
			restore()
			tc.end(t, e, id)
			if state, _ := e.m.State(id); state != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
				t.Fatalf("state %v, want DELETED", state)
			}
			if got := endReason(e.m, id); got != tc.want {
				t.Fatalf("end reason %v, want %v", got, tc.want)
			}
			if ids, _ := e.rt.Running(context.Background()); len(ids) != 0 || e.rt.hasFiles(id) {
				t.Fatalf("VM %v or its files remain", ids)
			}
		})
	}
}

// TestCreateYieldsToConcurrentTTLEnd checks that a TTL end keeps ownership
// whether it claims teardown before a retry or after the last failed attempt.
func TestCreateYieldsToConcurrentTTLEnd(t *testing.T) {
	for _, tc := range []struct {
		name    string
		attempt int
	}{
		{name: "before retry", attempt: 1},
		{name: "after final failure", attempt: DefaultRunningAttempts},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.m.runningBackoff = time.Millisecond
			cmd := e.createCmd(1, time.Hour, 2*time.Hour)
			id := cmd.GetSandboxId()
			var restore func()
			e.rt.onCreate = func(vmruntime.Spec) { restore = failRevisions(t, e.st) }
			e.m.onRunningCommitFailed = func(attempt int, willRetry bool) {
				if attempt != tc.attempt {
					return
				}
				if willRetry != (tc.attempt < DefaultRunningAttempts) {
					t.Errorf("attempt %d willRetry = %t", attempt, willRetry)
				}
				// Tick claims the end while the create holds the command lock.
				e.clk.Advance(3 * time.Hour)
				e.m.Tick(context.Background(), false)
				restore()
			}
			entry, err := e.m.Create(context.Background(), cmd)
			e.m.bg.Wait()
			if err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_CREATING {
				t.Fatalf("create %v %v, want CREATING while Tick owns expiry", entry, err)
			}
			const (
				deleted = ownsandv1.SandboxState_SANDBOX_STATE_DELETED
				reason  = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED
			)
			rec := persistedRecord(t, e.st, id)
			if rec.State != deleted || rec.EndReason != reason {
				t.Fatalf("saved record = %v / %v, want %v / %v", rec.State, rec.EndReason, deleted, reason)
			}
			requireStates(t, e.out.states(id), []ownsandv1.SandboxState{
				ownsandv1.SandboxState_SANDBOX_STATE_CREATING,
				ownsandv1.SandboxState_SANDBOX_STATE_DELETING,
				deleted,
			})
			for _, update := range e.out.entries {
				if update.GetState() == deleted && update.GetEndReason() != reason {
					t.Fatalf("reported update %v, want %v", update, reason)
				}
			}
			if calls := e.ex.endedCalls(id); calls != 1 || e.ex.ended[id] != reason {
				t.Fatalf("exec tracker called %d times with %v, want one call with %v", calls, e.ex.ended[id], reason)
			}
			if ids, _ := e.rt.Running(context.Background()); len(ids) != 0 || e.rt.hasFiles(id) {
				t.Fatalf("VM %v or its files remain", ids)
			}
			if starts := e.rt.startCount(); starts != 1 || e.rt.deleteCalls != 1 {
				t.Fatalf("VM starts %d, deletes %d, want 1 and 1", starts, e.rt.deleteCalls)
			}
		})
	}
}

func TestAcksDropEndedRecords(t *testing.T) {
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	ctx := context.Background()
	del, err := e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: id})
	if err != nil {
		t.Fatal(err)
	}
	path := e.st.Path(store.SandboxesDir, id+".json")
	// A stale acknowledgement keeps the record.
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: &ownsandv1.SandboxRevision{Epoch: e.m.Epoch(), Counter: del.GetRevision().GetCounter() - 1}})
	if _, ok := e.m.State(id); !ok {
		t.Fatal("record dropped by a stale ack")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("record file after a stale ack: %v", err)
	}
	count := e.out.count()
	e.m.Tick(ctx, true)
	if e.out.count() != count+1 || !proto.Equal(e.out.lastEntry(id), del) {
		t.Fatal("stale ack suppressed the current revision's resend")
	}
	report := e.m.StateReport(1, nil)
	if len(report.GetSandboxes()) != 1 || report.GetStateEpoch() != e.m.Epoch() {
		t.Fatalf("report %v", report)
	}
	e.m.AckStateReport(&ownsandv1.StateReportAck{ReportSequence: 1, Sandboxes: []*ownsandv1.SandboxUpdateAck{{SandboxId: id, Revision: del.GetRevision()}}})
	if _, ok := e.m.State(id); ok {
		t.Fatal("ended record kept after the acknowledgement")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("ended record file should be absent: %v", err)
	}
}

// blockRecordRemoval moves the saved file aside and blocks its path with a
// nonempty directory. The fault also works when the tests run as root.
func blockRecordRemoval(t *testing.T, st *store.Store, id string) func() {
	t.Helper()
	path := st.Path(store.SandboxesDir, id+".json")
	saved := filepath.Join(t.TempDir(), "record.json")
	if err := os.Rename(path, saved); err != nil {
		t.Fatal(err)
	}
	blockRecord(t, st, id)
	return func() {
		unblockRecord(t, st, id)
		if err := os.Rename(saved, path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAcksDropEndedRecordsRetryRemoval(t *testing.T) {
	for _, tc := range []struct {
		name      string
		ackReport bool
		missing   bool
	}{
		{name: "update ack"},
		{name: "full report ack", ackReport: true},
		{name: "file already missing at retry", missing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			e := newEnv(t)
			id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
			end, err := e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: id})
			if err != nil {
				t.Fatal(err)
			}
			e.m.StateReport(1, nil)
			restore := blockRecordRemoval(t, e.st, id)
			if tc.ackReport {
				e.m.AckStateReport(&ownsandv1.StateReportAck{ReportSequence: 1})
			} else {
				e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: end.GetRevision()})
			}

			count := e.out.count()
			e.m.Tick(ctx, true)
			if e.out.count() != count || len(e.m.Entries()) != 0 || len(e.m.StateReport(2, nil).GetSandboxes()) != 0 {
				t.Fatal("acknowledged terminal record remains visible while removal is pending")
			}
			if _, ok := e.m.recordRemovals[id]; !ok {
				t.Fatal("a second removal error lost the retry")
			}

			restore()
			path := e.st.Path(store.SandboxesDir, id+".json")
			if tc.missing {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			e.m.Tick(ctx, false)
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("terminal record should be absent after the retry: %v", err)
			}
			if _, ok := e.m.recordRemovals[id]; ok {
				t.Fatal("completed removal is still pending")
			}
			e.restart()
			if len(e.m.StateReport(1, nil).GetSandboxes()) != 0 {
				t.Fatal("removed terminal record returned after restart")
			}
		})
	}
}

func TestAcksDropEndedRecordsPreserveReplacementMarker(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	cmd := e.createCmd(1, time.Hour, 2*time.Hour)
	id := cmd.GetSandboxId()
	if _, err := e.m.Create(ctx, cmd); err != nil {
		t.Fatal(err)
	}
	deleteCmd := &ownsandv1.DeleteSandboxCommand{SandboxId: id}
	end, err := e.m.Delete(ctx, deleteCmd)
	if err != nil {
		t.Fatal(err)
	}
	e.m.StateReport(1, nil)
	restore := blockRecordRemoval(t, e.st, id)
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: end.GetRevision()})

	_, err = e.m.Delete(ctx, deleteCmd)
	requireInternal(t, err)
	if _, ok := e.m.recordRemovals[id]; !ok {
		t.Fatal("a failed replacement save canceled the removal")
	}
	restore()
	marker, err := e.m.Delete(ctx, deleteCmd)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := e.m.recordRemovals[id]; ok {
		t.Fatal("the saved replacement marker did not cancel the removal")
	}
	e.m.AckStateReport(&ownsandv1.StateReportAck{ReportSequence: 1})
	count := e.out.count()
	e.m.Tick(ctx, true)
	if e.out.count() != count+1 || !proto.Equal(e.out.lastEntry(id), marker) {
		t.Fatal("old full-report acknowledgement suppressed the replacement revision")
	}
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: marker.GetRevision()})
	e.m.Tick(ctx, false)
	e.restart()
	var createErr *CommandError
	if _, err := e.m.Create(ctx, cmd); !errors.As(err, &createErr) || createErr.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("late create should be rejected by the saved delete marker: %v", err)
	}
}

func TestResendAndIdleReports(t *testing.T) {
	e := newEnv(t)
	const idleTTL = 10 * time.Minute
	created := e.create(idleTTL, 2*time.Hour)
	id := created.GetSandboxId()
	n := e.out.count()
	e.m.Tick(context.Background(), true)
	if e.out.count() != n+1 {
		t.Fatalf("resend: %d entries, want %d", e.out.count(), n+1)
	}
	resent := e.out.lastEntry(id)
	if !proto.Equal(resent, created) {
		t.Fatalf("resent update %v, want %v", resent, created)
	}
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: resent.GetRevision()})
	n = e.out.count()

	e.clk.Advance(10 * time.Second)
	e.m.Touch(id)
	wantDeadline := e.clk.Now().Add(idleTTL)
	e.m.Tick(context.Background(), true)
	if e.out.count() != n+1 {
		t.Fatalf("moved idle deadline: %d entries, want %d", e.out.count(), n+1)
	}
	got := e.out.lastEntry(id)
	if got.GetRevision().GetCounter() <= resent.GetRevision().GetCounter() {
		t.Fatalf("revision %d, want newer than %d", got.GetRevision().GetCounter(), resent.GetRevision().GetCounter())
	}
	if !got.GetIdleDeadline().AsTime().Equal(wantDeadline) {
		t.Fatalf("idle deadline %v, want %v", got.GetIdleDeadline().AsTime(), wantDeadline)
	}

	e.clk.Advance(10 * time.Second)
	e.m.Touch(id)
	wantDeadline = e.clk.Now().Add(idleTTL)
	e.m.Tick(context.Background(), false)
	if e.out.count() != n+1 {
		t.Fatal("idle deadline reported twice within a minute")
	}
	e.clk.Advance(50 * time.Second)
	e.m.Tick(context.Background(), false)
	if e.out.count() != n+2 {
		t.Fatalf("idle deadline at the one-minute boundary: %d entries, want %d", e.out.count(), n+2)
	}
	if deadline := e.out.lastEntry(id).GetIdleDeadline().AsTime(); !deadline.Equal(wantDeadline) {
		t.Fatalf("idle deadline %v, want %v", deadline, wantDeadline)
	}
}

// count returns the number of entries sent so far.
func (o *outbox) count() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.entries)
}

// lastEntry returns the newest outbox entry of the sandbox.
func (o *outbox) lastEntry(id string) *ownsandv1.SandboxStateEntry {
	o.mu.Lock()
	defer o.mu.Unlock()
	for i := len(o.entries) - 1; i >= 0; i-- {
		if o.entries[i].GetSandboxId() == id {
			return o.entries[i]
		}
	}
	return nil
}

// requireTerminalResend checks that every resend Tick sends the unacknowledged
// terminal entry of the sandbox again, with the given state and end reason.
func requireTerminalResend(t *testing.T, e *env, id string, state ownsandv1.SandboxState, reason ownsandv1.SandboxEndReason) {
	t.Helper()
	// The record turns terminal before the end sends its update.
	waitFor(t, func() bool { return e.out.lastEntry(id).GetState() == state })
	for i := 0; i < 3; i++ {
		n := e.out.count()
		e.m.Tick(context.Background(), true)
		if e.out.count() != n+1 {
			t.Fatalf("resend %d: %d entries, want %d", i, e.out.count(), n+1)
		}
		got := e.out.lastEntry(id)
		if got.GetState() != state || got.GetEndReason() != reason {
			t.Fatalf("resend %d: state %v end reason %v, want %v %v", i, got.GetState(), got.GetEndReason(), state, reason)
		}
	}
}

// TestResendTerminalUpdateAfterDelete checks that Tick resends the
// unacknowledged terminal update of a deleted sandbox until the control plane
// acknowledges it, and then stops.
func TestResendTerminalUpdateAfterDelete(t *testing.T) {
	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	del, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: id})
	if err != nil {
		t.Fatal(err)
	}
	requireTerminalResend(t, e, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER)
	// The acknowledgement drops the record, so nothing is resent.
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: del.GetRevision()})
	n := e.out.count()
	e.m.Tick(context.Background(), true)
	if e.out.count() != n {
		t.Fatal("acknowledged terminal update resent")
	}
}

func TestResendTerminalUpdateAfterTTL(t *testing.T) {
	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	e.clk.Advance(11 * time.Minute)
	e.m.Tick(context.Background(), false)
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	requireTerminalResend(t, e, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED)
}

func TestResendTerminalUpdateAfterLostVM(t *testing.T) {
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.stopVM(id)
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
	requireTerminalResend(t, e, id, ownsandv1.SandboxState_SANDBOX_STATE_FAILED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE)
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: e.out.lastEntry(id).GetRevision()})
	n := e.out.count()
	e.m.Tick(context.Background(), true)
	if e.out.count() != n {
		t.Fatal("acknowledged lost-VM update resent")
	}
}

// TestResendSkipsSandboxWhoseEndIsRunning checks that Tick sends no terminal
// update for a sandbox whose VM stop has not returned, and starts no second
// end for it.
func TestResendSkipsSandboxWhoseEndIsRunning(t *testing.T) {
	const waitTimeout = 5 * time.Second

	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	e.rt.mu.Lock()
	e.rt.deleteStarted = make(chan struct{})
	e.rt.deleteBlock = make(chan struct{})
	started, block := e.rt.deleteStarted, e.rt.deleteBlock
	e.rt.mu.Unlock()
	release := sync.OnceFunc(func() { close(block) })
	done := make(chan struct{})
	// Release and join the delete worker before the manager and store clean up.
	t.Cleanup(func() {
		release()
		select {
		case <-done:
		case <-time.After(waitTimeout):
			t.Error("timed out waiting for sandbox Delete during cleanup")
		}
	})

	// Closing done publishes deleteErr and lets cleanup observe completion too.
	var deleteErr error
	go func() {
		_, deleteErr = e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: id})
		close(done)
	}()
	select {
	case <-started:
	case <-done:
		t.Fatalf("sandbox Delete returned before runtime entry: %v", deleteErr)
	case <-time.After(waitTimeout):
		t.Fatal("timed out waiting for sandbox Delete to enter the runtime")
	}
	n := e.out.count()
	e.clk.Advance(11 * time.Minute)
	e.m.Tick(context.Background(), true)
	if e.out.count() != n {
		t.Fatalf("Tick sent %d entries while the end was running", e.out.count()-n)
	}
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		t.Fatalf("state %v, want DELETING", s)
	}
	e.rt.mu.Lock()
	calls := e.rt.deleteCalls
	e.rt.mu.Unlock()
	if calls != 1 {
		t.Fatalf("%d runtime Delete calls while the end was running, want 1", calls)
	}
	release()
	select {
	case <-done:
		if deleteErr != nil {
			t.Fatal(deleteErr)
		}
	case <-time.After(waitTimeout):
		t.Fatal("timed out waiting for sandbox Delete to finish after releasing the runtime")
	}
	requireTerminalResend(t, e, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER)
}

func TestPauseResumeAndSnapshot(t *testing.T) {
	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	if en, err := e.m.Resume(context.Background(), &ownsandv1.ResumeSandboxCommand{SandboxId: id}); err != nil || en.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("resume running %v %v", en, err)
	}
	if en, err := e.m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil || en.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("pause %v %v", en, err)
	}
	if !e.m.Busy() {
		t.Fatal("paused sandbox not busy")
	}
	snapID, _ := uuidv7.NewString()
	snap, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
	if err != nil || snap.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY || snap.GetResources().GetVcpuCount() != 1 {
		t.Fatalf("snapshot %v %v", snap, err)
	}
	dir, err := e.st.SnapshotDir(snapID)
	if err != nil {
		t.Fatal(err)
	}
	disk, err := os.ReadFile(filepath.Join(dir, contentDir, "disk"))
	if err != nil {
		t.Fatal(err)
	}
	if string(disk) != "disk" || snap.GetSizeBytes() != 4 {
		t.Fatalf("snapshot disk = %q, reported size = %d, want four-byte disk", disk, snap.GetSizeBytes())
	}
	e.clk.Advance(time.Hour)
	en, err := e.m.Resume(context.Background(), &ownsandv1.ResumeSandboxCommand{SandboxId: id})
	if err != nil || en.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING || !en.GetIdleDeadline().AsTime().After(e.clk.Now()) {
		t.Fatalf("resume %v %v", en, err)
	}
	// A sandbox from the snapshot.
	cmd := e.createCmd(1, time.Hour, time.Hour)
	cmd.Source = &ownsandv1.CreateSandboxCommand_SnapshotId{SnapshotId: snapID}
	if _, err := e.m.Create(context.Background(), cmd); err != nil {
		t.Fatal(err)
	}
	// Snapshot records survive a restart.
	e.restart()
	if !e.m.HasSnapshot(snapID) {
		t.Fatal("snapshot lost at restart")
	}
	if report := e.m.StateReport(2, nil); len(report.GetSnapshots()) != 1 {
		t.Fatal("snapshot missing from the state report")
	}
}

func TestSnapshotFilesystemErrorNeverYieldsReady(t *testing.T) {
	for _, tc := range []struct {
		name         string
		blockCapture func(string) error
		logError     string
	}{
		{
			name: "directory creation",
			blockCapture: func(dir string) error {
				return os.WriteFile(dir, []byte("blocks directory creation"), 0o600)
			},
			logError: "create fake snapshot directory: mkdir ",
		},
		{
			name: "disk write",
			blockCapture: func(dir string) error {
				return os.MkdirAll(filepath.Join(dir, "disk"), 0o700)
			},
			logError: "write fake snapshot disk: open ",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := &lockedBuffer{}
			e := newEnvWithLogger(t, slog.New(slog.NewTextHandler(logs, nil)))
			id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
			snapID, err := uuidv7.NewString()
			if err != nil {
				t.Fatal(err)
			}
			dir, err := e.st.SnapshotDir(snapID)
			if err != nil {
				t.Fatal(err)
			}
			e.rt.snapStarted = make(chan struct{})
			e.rt.snapBlock = make(chan struct{})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			setupErr := make(chan error, 1)
			go func() {
				defer close(e.rt.snapBlock)
				// The manager prepares its snapshot directory before the fake starts.
				select {
				case <-e.rt.snapStarted:
					setupErr <- tc.blockCapture(filepath.Join(dir, contentDir))
				case <-ctx.Done():
				}
			}()
			entry, err := e.m.CreateSnapshot(ctx, &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
			select {
			case err := <-setupErr:
				if err != nil {
					t.Fatalf("prepare filesystem fixture: %v", err)
				}
			default:
				t.Fatalf("snapshot returned before fixture setup: %v, %v", entry, err)
			}
			requireSnapshotFailedClean(t, e, snapID, entry, err)
			if got := logs.String(); !strings.Contains(got, tc.logError) {
				t.Fatalf("snapshot log does not include the filesystem failure %q: %s", tc.logError, got)
			}
		})
	}
}

// TestSnapshotErrorNeverYieldsReady checks that an error from the runtime
// snapshot, for example a resume that failed after a completed capture, fails
// the command with INTERNAL and leaves no snapshot record, no snapshot
// content and no READY entry in the state report, and that a retry works.
func TestSnapshotErrorNeverYieldsReady(t *testing.T) {
	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	snapID, _ := uuidv7.NewString()
	e.rt.mu.Lock()
	e.rt.snapshotErr = errors.New("resume after snapshot: hcs: resume rejected")
	e.rt.mu.Unlock()
	entry, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
	var ce *CommandError
	if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL || entry != nil {
		t.Fatalf("snapshot %v %v, want an INTERNAL error and no entry", entry, err)
	}
	if e.m.HasSnapshot(snapID) {
		t.Fatal("failed snapshot is known to the manager")
	}
	for _, s := range e.m.StateReport(2, nil).GetSnapshots() {
		t.Fatalf("state report holds the snapshot %v after a failed capture", s)
	}
	if dir, err := e.st.SnapshotDir(snapID); err != nil {
		t.Fatal(err)
	} else {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("snapshot directory %s remains: %v", dir, err)
		}
	}
	// The error leaves the capture unregistered, so a retry can succeed.
	e.rt.mu.Lock()
	e.rt.snapshotErr = nil
	e.rt.mu.Unlock()
	if en, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id}); err != nil || en.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("retry %v %v", en, err)
	}
}

func TestUnpublishedSnapshotCleanup(t *testing.T) {
	for _, failure := range []string{"capture", "publication", "cancellation"} {
		t.Run(failure, func(t *testing.T) {
			for _, cleanupFails := range []bool{false, true} {
				t.Run(fmt.Sprintf("cleanupFails=%t", cleanupFails), func(t *testing.T) {
					e := newEnv(t)
					sandboxID := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
					snapID, err := uuidv7.NewString()
					if err != nil {
						t.Fatal(err)
					}
					dir, err := e.st.SnapshotDir(snapID)
					if err != nil {
						t.Fatal(err)
					}
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					wantCode := ownsandv1.ErrorCode_ERROR_CODE_INTERNAL
					switch failure {
					case "capture":
						e.rt.snapshotErr = errors.New("injected capture failure")
					case "publication":
						e.m.SetSnapshotPublishHookForTest(func(string) {
							// Publication cannot rename a staged record that is gone.
							if err := os.Remove(filepath.Join(dir, ".record.pending")); err != nil {
								t.Fatal(err)
							}
						})
					case "cancellation":
						wantCode = ownsandv1.ErrorCode_ERROR_CODE_ABORTED
						e.m.SetSnapshotPublishHookForTest(func(string) { cancel() })
					}
					if cleanupFails {
						e.m.SetSnapshotRemovalHookForTest(func(string) error {
							return errors.New("injected removal failure")
						})
					}
					create := &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sandboxID}
					entry, err := e.m.CreateSnapshot(ctx, create)
					var commandErr *CommandError
					if entry != nil || !errors.As(err, &commandErr) || commandErr.Code != wantCode {
						t.Fatalf("create = %v, %v, want no entry and %s", entry, err, wantCode)
					}
					if _, err := os.Stat(filepath.Join(dir, "record.json")); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("published record after failed create: %v, want absent", err)
					}

					if cleanupFails {
						snapshots := e.m.StateReport(1, nil).GetSnapshots()
						if len(snapshots) != 1 || snapshots[0].GetSnapshotId() != snapID || snapshots[0].GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_FAILED {
							t.Fatalf("state report = %v, want %s FAILED", snapshots, snapID)
						}
						if _, release, ok := e.m.AcquireSnapshot(snapID); ok {
							release()
							t.Fatal("failed capture is acquirable")
						}
						if entry, err := e.m.CreateSnapshot(t.Context(), create); entry != nil || !errors.As(err, &commandErr) || commandErr.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
							t.Fatalf("duplicate create = %v, %v, want FAILED_PRECONDITION", entry, err)
						}
						deleteCmd := &ownsandv1.DeleteSnapshotCommand{SnapshotId: snapID}
						if err := e.m.DeleteSnapshot(deleteCmd); !errors.As(err, &commandErr) || commandErr.Code != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
							t.Fatalf("delete with a removal fault = %v, want INTERNAL", err)
						}
						if data, err := os.ReadFile(filepath.Join(dir, contentDir, "disk")); err != nil || string(data) != "disk" {
							t.Fatalf("partial content after failed removal = %q, %v", data, err)
						}
						e.m.SetSnapshotRemovalHookForTest(nil)
						if err := e.m.DeleteSnapshot(deleteCmd); err != nil {
							t.Fatalf("retry delete after clearing the fault: %v", err)
						}
					}
					if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("capture directory after successful cleanup: %v, want absent", err)
					}
					if e.m.HasSnapshot(snapID) || len(e.m.StateReport(2, nil).GetSnapshots()) != 0 {
						t.Fatal("snapshot still present after successful cleanup")
					}
				})
			}
		})
	}
}

// TestFailedPauseAndResumeKeepTheRecordedState checks that the manager records
// PAUSED or RUNNING only when the runtime reports success, for example when a
// runtime refuses a pause or a resume because the helper of the sandbox exited.
func TestFailedPauseAndResumeKeepTheRecordedState(t *testing.T) {
	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	var ce *CommandError

	e.rt.pauseErr = errors.New("injected pause failure")
	if _, err := e.m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: id}); !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
		t.Fatalf("failed pause = %v; want an internal error", err)
	}
	if got := e.m.StateReport(1, nil).GetSandboxes()[0].GetState(); got != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("state after the failed pause = %v; want RUNNING", got)
	}

	e.rt.pauseErr = nil
	if _, err := e.m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil {
		t.Fatal(err)
	}
	e.rt.resumeErr = errors.New("injected resume failure")
	if _, err := e.m.Resume(context.Background(), &ownsandv1.ResumeSandboxCommand{SandboxId: id}); !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
		t.Fatalf("failed resume = %v; want an internal error", err)
	}
	if got := e.m.StateReport(2, nil).GetSandboxes()[0].GetState(); got != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("state after the failed resume = %v; want PAUSED", got)
	}
}

// TestPauseDoesNotPublishPausedWhenTheVMExitsDuringPause checks that a runtime
// that reports a successful pause for a VM that exited meanwhile does not make
// the manager publish PAUSED. The exit watcher waits for the command lock that
// Pause holds, so the manager must check the exit itself.
func TestPauseDoesNotPublishPausedWhenTheVMExitsDuringPause(t *testing.T) {
	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	e.rt.beforePauseResume = func() {
		e.stopVM(id)
	}
	var ce *CommandError
	_, err := e.m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: id})
	if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
		t.Fatalf("pause of a VM that exited = %v; want an internal error", err)
	}
	if got, _ := e.m.State(id); got == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("state after the pause of a VM that exited = %v; want it not PAUSED", got)
	}
}

func TestPauseResumeRetriesAnUnconfirmedRuntimeMove(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"pause", "resume"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
			pause := func() (*ownsandv1.SandboxStateEntry, error) {
				return e.m.Pause(t.Context(), &ownsandv1.PauseSandboxCommand{SandboxId: id})
			}
			resume := func() (*ownsandv1.SandboxStateEntry, error) {
				return e.m.Resume(t.Context(), &ownsandv1.ResumeSandboxCommand{SandboxId: id})
			}
			move, correct, fault := pause, resume, &e.rt.pauseErr
			if name == "resume" {
				if _, err := pause(); err != nil {
					t.Fatal(err)
				}
				move, correct, fault = resume, pause, &e.rt.resumeErr
			}

			before := e.m.StateEntry(id)
			updates := e.out.count()
			// Simulate a change that took effect before communication failed.
			e.rt.mu.Lock()
			e.rt.paused[id] = name == "pause"
			e.rt.mu.Unlock()
			*fault = fmt.Errorf("injected lost reply: %w", vmruntime.ErrStateUncertain)
			entry, err := move()
			var ce *CommandError
			if entry != nil || !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
				t.Fatalf("unconfirmed move = %v, %v, want no entry and UNAVAILABLE", entry, err)
			}
			if got := e.m.StateEntry(id); !proto.Equal(got, before) || e.out.count() != updates {
				t.Fatalf("unconfirmed move changed or published the old record: %v, want %v", got, before)
			}
			if entry, known := e.m.PauseResumeFenceEntry(id); entry != nil || !known {
				t.Fatalf("unconfirmed fence = %v, known=%v, want no state", entry, known)
			}
			snapID, _ := uuidv7.NewString()
			snap, err := e.m.CreateSnapshot(t.Context(), &ownsandv1.CreateSnapshotCommand{SandboxId: id, SnapshotId: snapID})
			if snap != nil || !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE || e.rt.snapshotCallCount() != 0 {
				t.Fatalf("snapshot during uncertainty = %v, %v, want UNAVAILABLE before capture", snap, err)
			}

			*fault = nil
			_, pauses, resumes := e.rt.vmState(id)
			entry, err = correct()
			if err != nil || entry.GetState() != before.GetState() || entry.GetRevision().GetCounter() <= before.GetRevision().GetCounter() {
				t.Fatalf("corrective command = %v, %v, want the original state with a new revision", entry, err)
			}
			paused, gotPauses, gotResumes := e.rt.vmState(id)
			if paused != (name == "resume") || gotPauses+gotResumes != pauses+resumes+1 {
				t.Fatalf("corrective command did not settle the runtime: paused=%v, pause calls=%d, resume calls=%d", paused, gotPauses, gotResumes)
			}
			if fenced, known := e.m.PauseResumeFenceEntry(id); !known || !proto.Equal(fenced, entry) {
				t.Fatalf("fence after correction = %v, known=%v, want %v", fenced, known, entry)
			}
			if got := e.out.lastEntry(id); !proto.Equal(got, entry) {
				t.Fatalf("published entry = %v, want %v", got, entry)
			}
		})
	}
}

// vmState reports the pause and call counters of the fake runtime for a sandbox.
func (r *fakeRuntime) vmState(id string) (paused bool, pauseCalls, resumeCalls int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.paused[id], r.pauseCalls, r.resumeCalls
}

// breakFile replaces the file at path with a directory so that the atomic
// write of that file fails, and returns the function that restores the bytes.
func breakFile(t *testing.T, path string) (restore func()) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestPauseAndResumeUndoTheRuntimeWhenTheRevisionSaveFails checks that a pause
// or a resume that the runtime accepted is undone when the revision counter
// cannot be persisted, so that the VM keeps matching the unchanged record.
func TestPauseAndResumeUndoTheRuntimeWhenTheRevisionSaveFails(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	agentPath := filepath.Join(e.st.Dir(), store.AgentFile)
	pauseCmd := &ownsandv1.PauseSandboxCommand{SandboxId: id}
	resumeCmd := &ownsandv1.ResumeSandboxCommand{SandboxId: id}
	check := func(step string, en *ownsandv1.SandboxStateEntry, err error, wantErr bool, state ownsandv1.SandboxState, paused bool, pauseCalls, resumeCalls int) {
		t.Helper()
		if wantErr {
			if err == nil || !strings.Contains(err.Error(), "sandboxes: persist revision:") || en != nil {
				t.Fatalf("%s: entry %v, error %v; want a nil entry and a persist-revision error", step, en, err)
			}
		} else if err != nil || en.GetState() != state {
			t.Fatalf("%s: entry %v, error %v; want state %v", step, en, err, state)
		}
		if got, _ := e.m.State(id); got != state {
			t.Fatalf("%s: record state = %v; want %v", step, got, state)
		}
		gotPaused, gotPause, gotResume := e.rt.vmState(id)
		if gotPaused != paused || gotPause != pauseCalls || gotResume != resumeCalls {
			t.Fatalf("%s: paused=%v pause calls=%d resume calls=%d; want %v %d %d", step, gotPaused, gotPause, gotResume, paused, pauseCalls, resumeCalls)
		}
	}

	restore := breakFile(t, agentPath)
	en, err := e.m.Pause(ctx, pauseCmd)
	check("pause with a failing revision save", en, err, true, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, false, 1, 1)
	restore()
	en, err = e.m.Pause(ctx, pauseCmd)
	check("pause after the store recovered", en, err, false, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, true, 2, 1)

	restore = breakFile(t, agentPath)
	en, err = e.m.Resume(ctx, resumeCmd)
	check("resume with a failing revision save", en, err, true, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, true, 3, 2)
	restore()
	en, err = e.m.Resume(ctx, resumeCmd)
	check("resume after the store recovered", en, err, false, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, false, 3, 3)
}

// TestPauseResumeRollbackIsBoundedAndKeepsStateUncertain checks the rollback
// that follows a failed revision save: the runtime gets a bounded context, so
// a native wait can end within the rollback budget, and a rollback that ends
// at that deadline is joined with the save error and leaves the VM state
// uncertain, never confirmed.
func TestPauseResumeRollbackIsBoundedAndKeepsStateUncertain(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"pause_rollback", "resume_rollback"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			ctx := t.Context()
			id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
			original := func() (*ownsandv1.SandboxStateEntry, error) {
				return e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id})
			}
			undoFault := &e.rt.resumeErr
			if name == "resume_rollback" {
				if _, err := original(); err != nil {
					t.Fatal(err)
				}
				original = func() (*ownsandv1.SandboxStateEntry, error) {
					return e.m.Resume(ctx, &ownsandv1.ResumeSandboxCommand{SandboxId: id})
				}
				undoFault = &e.rt.pauseErr
			}
			*undoFault = context.DeadlineExceeded
			restore := breakFile(t, filepath.Join(e.st.Dir(), store.AgentFile))
			before := time.Now()
			entry, err := original()
			restore()
			if entry != nil || err == nil || !strings.Contains(err.Error(), "sandboxes: persist revision:") || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("original command = %v, %v; want the revision error joined with the rollback deadline error", entry, err)
			}
			e.rt.mu.Lock()
			deadline, hasDeadline := e.rt.lastMoveDeadline, e.rt.lastMoveHasDeadline
			e.rt.mu.Unlock()
			if !hasDeadline || !deadline.After(before) || deadline.After(before.Add(time.Minute)) {
				t.Fatalf("rollback context deadline = %v (set: %v), want a bound within one minute of %v", deadline, hasDeadline, before)
			}
			e.m.mu.Lock()
			uncertain := e.m.sandboxes[id].runtimeStateUncertain
			e.m.mu.Unlock()
			if !uncertain {
				t.Fatal("sandbox is not marked runtime-state-uncertain after the rollback ended at its deadline")
			}
		})
	}
}

func TestPauseResumeAfterFailedRollback(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"pause_rollback", "resume_rollback"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			ctx := t.Context()
			id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
			pause := func() (*ownsandv1.SandboxStateEntry, error) {
				return e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id})
			}
			resume := func() (*ownsandv1.SandboxStateEntry, error) {
				return e.m.Resume(ctx, &ownsandv1.ResumeSandboxCommand{SandboxId: id})
			}
			original, retry, undoFault := pause, resume, &e.rt.resumeErr
			wantPaused := name == "resume_rollback"
			if wantPaused {
				if _, err := pause(); err != nil {
					t.Fatal(err)
				}
				original, retry, undoFault = resume, pause, &e.rt.pauseErr
			}
			before := e.m.StateEntry(id)
			restore := breakFile(t, filepath.Join(e.st.Dir(), store.AgentFile))
			undoErr := errors.New("injected undo failure")
			*undoFault = undoErr
			entry, err := original()
			restore()
			if entry != nil || err == nil || !strings.Contains(err.Error(), "sandboxes: persist revision:") || !errors.Is(err, undoErr) {
				t.Fatalf("original command = %v, %v; want both the revision and undo errors", entry, err)
			}
			if entry = e.m.StateEntry(id); !proto.Equal(entry, before) {
				t.Fatalf("record after the failed rollback = %v, want %v", entry, before)
			}
			if paused, _, _ := e.rt.vmState(id); paused == wantPaused {
				t.Fatalf("runtime still matches the record: paused=%v", paused)
			}
			if entry, known := e.m.PauseResumeFenceEntry(id); !known || entry != nil {
				t.Fatalf("fence after the failed rollback = %v, known=%v; want completion without state", entry, known)
			}
			if entry, err = retry(); entry != nil || err == nil {
				t.Fatalf("retry with the runtime fault = %v, %v; want an error without state", entry, err)
			}
			*undoFault = nil
			entry, err = retry()
			if err != nil || entry.GetState() != before.GetState() || entry.GetRevision().GetCounter() <= before.GetRevision().GetCounter() {
				t.Fatalf("retry after clearing the faults = %v, %v; want the original state with a new revision", entry, err)
			}
			if paused, _, _ := e.rt.vmState(id); paused != wantPaused {
				t.Fatalf("runtime paused=%v, want %v", paused, wantPaused)
			}
			if fenced, known := e.m.PauseResumeFenceEntry(id); !known || !proto.Equal(fenced, entry) {
				t.Fatalf("fence after recovery = %v, known=%v; want %v", fenced, known, entry)
			}
		})
	}
}

func TestPauseDoesNotUndoWhenOnlyTheRecordSaveFails(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	created := e.create(10*time.Minute, 2*time.Hour)
	id := created.GetSandboxId()
	cmd := &ownsandv1.PauseSandboxCommand{SandboxId: id}
	restore := breakFile(t, e.st.Path(store.SandboxesDir, id+".json"))
	if en, err := e.m.Pause(ctx, cmd); en != nil || err == nil || !strings.Contains(err.Error(), "sandboxes: save record:") {
		t.Fatalf("pause = %v, %v; want a nil entry and a save error", en, err)
	}
	e.m.Tick(ctx, true)
	paused := e.out.entries[len(e.out.entries)-1]
	if paused.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED || paused.GetRevision().GetCounter() != created.GetRevision().GetCounter()+1 {
		t.Fatalf("resend = %v; want PAUSED with the next revision", paused)
	}
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: paused.GetRevision()})
	if en, err := e.m.Pause(ctx, cmd); en != nil || err == nil || !strings.Contains(err.Error(), "sandboxes: save record:") {
		t.Fatalf("second pause = %v, %v; want a nil entry and a save error", en, err)
	}

	restore()
	e.m.Tick(ctx, false)
	saved := persistedRecord(t, e.st, id)
	if saved.State != paused.GetState() || saved.Revision != paused.GetRevision().GetCounter() || !saved.Acked {
		t.Fatalf("record after recovery = %+v; want the acknowledged PAUSED revision %d", saved, paused.GetRevision().GetCounter())
	}
	if paused, pauseCalls, resumeCalls := e.rt.vmState(id); !paused || pauseCalls != 1 || resumeCalls != 0 {
		t.Fatalf("paused=%v pause calls=%d resume calls=%d; want true 1 0", paused, pauseCalls, resumeCalls)
	}

	e.rt = newFakeRuntime(t)
	e.clk.Advance(11 * time.Minute)
	e.restart()
	record := persistedRecord(t, e.st, id)
	if record.State != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || record.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatalf("after idle deadline: %v %v; want FAILED with LOST_ON_DEVICE", record.State, record.EndReason)
	}
	if err := e.st.SaveSandbox(id, &saved); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(2 * time.Hour)
	e.restart()
	record = persistedRecord(t, e.st, id)
	if record.State != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || record.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
		t.Fatalf("after max deadline: %v %v; want DELETED with MAX_TTL_EXPIRED", record.State, record.EndReason)
	}
}

func TestResumeRecordSaveCanRecover(t *testing.T) {
	for _, viaAck := range []bool{false, true} {
		name := "repeated command"
		if viaAck {
			name = "acknowledgement"
		}
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			ctx := context.Background()
			id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
			pause := &ownsandv1.PauseSandboxCommand{SandboxId: id}
			resume := &ownsandv1.ResumeSandboxCommand{SandboxId: id}
			paused, err := e.m.Pause(ctx, pause)
			if err != nil {
				t.Fatal(err)
			}
			e.clk.Advance(time.Minute)
			wantIdle := e.clk.Now().Add(10 * time.Minute)
			path := e.st.Path(store.SandboxesDir, id+".json")
			restore := breakFile(t, path)
			if en, err := e.m.Resume(ctx, resume); en != nil || err == nil || !strings.Contains(err.Error(), "sandboxes: save record:") {
				t.Fatalf("resume = %v, %v; want a nil entry and a save error", en, err)
			}
			running := e.m.StateEntry(id)
			if running.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING || running.GetRevision().GetCounter() != paused.GetRevision().GetCounter()+1 {
				t.Fatalf("current record = %v; want RUNNING with the next revision", running)
			}
			restore()
			if viaAck {
				e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: running.GetRevision()})
			} else if en, err := e.m.Resume(ctx, resume); err != nil || !proto.Equal(en, running) {
				t.Fatalf("repeated resume = %v, %v; want %v", en, err, running)
			}
			saved := persistedRecord(t, e.st, id)
			if saved.State != running.GetState() || saved.Revision != running.GetRevision().GetCounter() || saved.Acked != viaAck || !saved.IdleDeadline.Equal(wantIdle) {
				t.Fatalf("record after recovery = %+v; want RUNNING revision %d, acked=%t and idle deadline %v", saved, running.GetRevision().GetCounter(), viaAck, wantIdle)
			}

			// A later same-target command has no pending write.
			restore = breakFile(t, path)
			defer restore()
			if en, err := e.m.Resume(ctx, resume); err != nil || !proto.Equal(en, running) {
				t.Fatalf("resume after the record was saved = %v, %v; want %v", en, err, running)
			}
			if paused, pauseCalls, resumeCalls := e.rt.vmState(id); paused || pauseCalls != 1 || resumeCalls != 1 {
				t.Fatalf("paused=%v pause calls=%d resume calls=%d; want false 1 1", paused, pauseCalls, resumeCalls)
			}
		})
	}
}

func TestPauseRecordSaveYieldsToNewerTransition(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	path := e.st.Path(store.SandboxesDir, id+".json")
	restore := breakFile(t, path)
	if _, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id}); err == nil {
		t.Fatal("pause succeeded with the record path blocked")
	}
	paused := e.m.StateEntry(id)
	if _, err := e.m.Resume(ctx, &ownsandv1.ResumeSandboxCommand{SandboxId: id}); err == nil {
		t.Fatal("resume succeeded with the record path blocked")
	}
	running := e.m.StateEntry(id)
	restore()
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: paused.GetRevision()})
	e.m.Tick(ctx, false)
	saved := persistedRecord(t, e.st, id)
	if saved.State != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING || saved.Revision != running.GetRevision().GetCounter() || saved.Acked {
		t.Fatalf("record after recovery = %+v; want unacknowledged RUNNING revision %d", saved, running.GetRevision().GetCounter())
	}

	restore = breakFile(t, path)
	if _, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id}); err == nil {
		t.Fatal("pause succeeded with the record path blocked")
	}
	restore()
	deleted, err := e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: id})
	if err != nil || deleted.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		t.Fatalf("delete = %v, %v; want DELETED", deleted, err)
	}
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: deleted.GetRevision()})
	e.m.Tick(ctx, false)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat after terminal acknowledgement and tick = %v; want no record", err)
	}
}

func TestPauseResumeYieldsToClaimedMaxTTL(t *testing.T) {
	t.Parallel()
	const maxTTL = 2 * time.Hour
	for _, name := range []string{"pause", "resume"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			id := e.create(maxTTL, maxTTL).GetSandboxId()
			pause := func() (*ownsandv1.SandboxStateEntry, error) {
				return e.m.Pause(t.Context(), &ownsandv1.PauseSandboxCommand{SandboxId: id})
			}
			move := pause
			if name == "resume" {
				if entry, err := pause(); err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
					t.Fatalf("initial pause = %v, %v, want PAUSED", entry, err)
				}
				move = func() (*ownsandv1.SandboxStateEntry, error) {
					return e.m.Resume(t.Context(), &ownsandv1.ResumeSandboxCommand{SandboxId: id})
				}
			}
			updatesBefore := e.out.count()
			before := e.m.StateEntry(id).GetRevision().GetCounter()
			entered, released, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(released) })
			e.rt.beforePauseResume = sync.OnceFunc(func() {
				close(entered)
				<-released
			})
			t.Cleanup(func() {
				release()
				<-done
			})
			var entry *ownsandv1.SandboxStateEntry
			var err error
			e.clk.Advance(maxTTL - time.Second)
			go func() {
				defer close(done)
				entry, err = move()
			}()
			select {
			case <-entered:
			case <-time.After(waitStateTimeout):
				t.Fatal("command did not reach the runtime")
			}
			e.clk.Advance(time.Second)
			e.m.Tick(t.Context(), false)
			release()
			<-done
			var commandErr *CommandError
			if entry != nil || !errors.As(err, &commandErr) || commandErr.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
				t.Errorf("command after TTL claim = %v, %v, want no entry and ABORTED", entry, err)
			}

			waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
			e.m.Close() // Wait for the expiry worker to send the terminal update.
			e.out.mu.Lock()
			defer e.out.mu.Unlock()
			updates := e.out.entries[updatesBefore:]
			if len(updates) != 2 {
				t.Fatalf("updates after TTL claim = %v, want only DELETING and DELETED", updates)
			}
			for i, want := range []ownsandv1.SandboxState{
				ownsandv1.SandboxState_SANDBOX_STATE_DELETING,
				ownsandv1.SandboxState_SANDBOX_STATE_DELETED,
			} {
				got := updates[i]
				revision := before + uint64(i) + 1
				if got.GetState() != want || got.GetRevision().GetCounter() != revision {
					t.Errorf("update after TTL claim = %v, want revision %d with %v", got, revision, want)
				}
			}
			if reason := updates[1].GetEndReason(); reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
				t.Errorf("terminal update reason = %v, want MAX_TTL_EXPIRED", reason)
			}
		})
	}
}

func TestPauseRecordSaveYieldsToMaxTTL(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	created := e.create(10*time.Minute, 2*time.Hour)
	id := created.GetSandboxId()
	cmd := &ownsandv1.PauseSandboxCommand{SandboxId: id}
	restore := breakFile(t, e.st.Path(store.SandboxesDir, id+".json"))
	if _, err := e.m.Pause(ctx, cmd); err == nil {
		t.Fatal("pause succeeded with the record path blocked")
	}
	paused := e.m.StateEntry(id)
	restore()

	e.clk.Advance(2 * time.Hour)
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: paused.GetRevision()})
	var commandErr *CommandError
	if _, err := e.m.Pause(ctx, cmd); !errors.As(err, &commandErr) || commandErr.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
		t.Fatalf("repeated pause after expiration = %v; want ABORTED", err)
	}

	// Tick claims the end, but it cannot save the teardown record until it
	// gets the command lock. The expired PAUSED record must not be saved.
	sb, _ := e.m.get(id)
	saved := func() Record {
		sb.cmdMu.Lock()
		defer sb.cmdMu.Unlock()
		e.m.Tick(ctx, false)
		return persistedRecord(t, e.st, id)
	}()
	if saved.State != created.GetState() || saved.Revision != created.GetRevision().GetCounter() {
		t.Fatalf("record before expiration teardown = %+v; want the original RUNNING revision", saved)
	}
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if reason := endReason(e.m, id); reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
		t.Fatalf("expiration reason = %v; want MAX_TTL_EXPIRED", reason)
	}
}

func TestDeleteSnapshotDuringCreate(t *testing.T) {
	const waitTimeout = 5 * time.Second

	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	snapID, err := uuidv7.NewString()
	if err != nil {
		t.Fatalf("generate snapshot ID: %v", err)
	}
	e.rt.snapStarted = make(chan struct{})
	e.rt.snapBlock = make(chan struct{})
	type result struct {
		entry *ownsandv1.SnapshotStateEntry
		err   error
	}
	results := make(chan result, 1)
	workerDone := make(chan struct{})
	release := sync.OnceFunc(func() { close(e.rt.snapBlock) })
	t.Cleanup(func() {
		release()
		select {
		case <-workerDone:
		case <-time.After(waitTimeout):
			t.Errorf("snapshot create worker did not exit during cleanup within %s", waitTimeout)
		}
	})
	go func() {
		defer close(workerDone)
		entry, err := e.m.CreateSnapshot(t.Context(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
		results <- result{entry, err}
	}()
	var ce *CommandError
	select {
	case <-e.rt.snapStarted:
	case res := <-results:
		if errors.As(res.err, &ce) {
			t.Fatalf("snapshot create returned before capture started with %s: %v (entry=%v)", ce.Code, res.err, res.entry)
		}
		t.Fatalf("snapshot create returned before capture started: entry=%v, error=%v", res.entry, res.err)
	case <-time.After(waitTimeout):
		t.Fatalf("snapshot capture did not start within %s", waitTimeout)
	}
	// While the capture runs, the snapshot is not recorded and not reported.
	if e.m.HasSnapshot(snapID) {
		t.Fatal("capturing snapshot is recorded")
	}
	if report := e.m.StateReport(2, nil); len(report.GetSnapshots()) != 0 {
		t.Fatal("capturing snapshot is in the state report")
	}
	// A second create for the same snapshot does not touch the capture.
	other := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	if _, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: other}); !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("duplicate create during capture = %v", err)
	}
	if err := e.m.DeleteSnapshot(&ownsandv1.DeleteSnapshotCommand{SnapshotId: snapID}); err != nil {
		t.Fatalf("delete during capture = %v", err)
	}
	release()
	var res result
	select {
	case res = <-results:
	case <-time.After(waitTimeout):
		t.Fatalf("snapshot create did not finish after releasing capture within %s", waitTimeout)
	}
	if !errors.As(res.err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
		t.Fatalf("create after a delete = %v, %v", res.entry, res.err)
	}
	if e.m.HasSnapshot(snapID) {
		t.Fatal("snapshot published after its delete")
	}
	if report := e.m.StateReport(3, nil); len(report.GetSnapshots()) != 0 {
		t.Fatal("deleted snapshot in the state report")
	}
	if dir, err := e.m.ImportDir(snapID); err != nil {
		t.Fatal(err)
	} else if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("snapshot directory after the aborted create: %v", err)
	}
	// The aborted create leaves no trace: a new create of the same ID works
	// and a repeated create returns the same snapshot.
	e.rt.snapStarted = nil
	if _, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id}); err != nil {
		t.Fatalf("create after the aborted create = %v", err)
	}
	if _, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id}); err != nil {
		t.Fatalf("duplicate create = %v", err)
	}
	if !e.m.HasSnapshot(snapID) {
		t.Fatal("snapshot missing after a normal create")
	}
	e.restart()
	if !e.m.HasSnapshot(snapID) {
		t.Fatal("snapshot missing after restart")
	}
}

// TestSnapshotCanceledDuringCreateNeverYieldsReady checks that a runtime that
// returns success after the capture context ended (a copy that ignores its
// cancellation) leaves no snapshot record, no snapshot content, no READY
// entry and no pending capture, and that a retry on a live context publishes
// the snapshot.
func TestSnapshotCanceledDuringCreateNeverYieldsReady(t *testing.T) {
	const waitTimeout = 5 * time.Second

	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	snapID, _ := uuidv7.NewString()
	e.rt.snapStarted = make(chan struct{})
	e.rt.snapBlock = make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type result struct {
		entry *ownsandv1.SnapshotStateEntry
		err   error
	}
	results := make(chan result, 1)
	workerDone := make(chan struct{})
	release := sync.OnceFunc(func() { close(e.rt.snapBlock) })
	t.Cleanup(func() {
		release()
		select {
		case <-workerDone:
		case <-time.After(waitTimeout):
			t.Errorf("snapshot create worker did not exit during cleanup within %s", waitTimeout)
		}
	})
	go func() {
		defer close(workerDone)
		entry, err := e.m.CreateSnapshot(ctx, &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
		results <- result{entry, err}
	}()
	var ce *CommandError
	select {
	case <-e.rt.snapStarted:
	case res := <-results:
		if errors.As(res.err, &ce) {
			t.Fatalf("snapshot create returned before capture started with %s: %v (entry=%v)", ce.Code, res.err, res.entry)
		}
		t.Fatalf("snapshot create returned before capture started: entry=%v, error=%v", res.entry, res.err)
	case <-time.After(waitTimeout):
		t.Fatalf("snapshot capture did not start within %s", waitTimeout)
	}
	// Cancel while capture runs. The fake runtime still succeeds.
	cancel()
	release()
	var res result
	select {
	case res = <-results:
	case <-time.After(waitTimeout):
		t.Fatalf("snapshot create did not finish after canceling and releasing capture within %s", waitTimeout)
	}
	if res.entry != nil || !errors.As(res.err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
		t.Fatalf("create after cancel = %v, %v; want ABORTED and no entry", res.entry, res.err)
	}
	if e.m.HasSnapshot(snapID) {
		t.Fatal("canceled snapshot is known to the manager")
	}
	for _, s := range e.m.StateReport(2, nil).GetSnapshots() {
		t.Fatalf("state report holds the snapshot %v after a canceled capture", s)
	}
	dir, err := e.st.SnapshotDir(snapID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("snapshot directory after the canceled create: %v", err)
	}
	// The sandbox and its VM are untouched, and the pending entry is
	// released: a retry on a live context publishes READY.
	e.rt.snapStarted = nil
	entry, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
	if err != nil || entry.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("retry after cancel = %v, %v", entry, err)
	}
	// A later create with a canceled context returns the published snapshot
	// and does not remove it.
	canceled, cancel2 := context.WithCancel(context.Background())
	cancel2()
	if again, err := e.m.CreateSnapshot(canceled, &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id}); err != nil || again.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("create of a published snapshot on a canceled context = %v, %v", again, err)
	}
	if !e.m.HasSnapshot(snapID) {
		t.Fatal("published snapshot lost after a canceled duplicate create")
	}
}

func TestDeleteSnapshot(t *testing.T) {
	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	snapID, _ := uuidv7.NewString()
	if _, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id}); err != nil {
		t.Fatal(err)
	}
	// A delete of a snapshot in use by two readers succeeds at once and
	// takes effect when the last reader ends; the snapshot takes no new
	// readers meanwhile.
	_, release, ok := e.m.AcquireSnapshot(snapID)
	if !ok {
		t.Fatal("AcquireSnapshot failed")
	}
	_, release2, ok := e.m.AcquireSnapshot(snapID)
	if !ok {
		t.Fatal("second AcquireSnapshot failed")
	}
	if err := e.m.DeleteSnapshot(&ownsandv1.DeleteSnapshotCommand{SnapshotId: snapID}); err != nil {
		t.Fatalf("delete in use = %v", err)
	}
	if !e.m.HasSnapshot(snapID) {
		t.Fatal("snapshot in use deleted before its readers ended")
	}
	if _, _, ok := e.m.AcquireSnapshot(snapID); ok {
		t.Fatal("AcquireSnapshot of a snapshot being deleted succeeded")
	}
	if _, _, ok := e.m.SnapshotContent(snapID); ok {
		t.Fatal("SnapshotContent of a snapshot being deleted succeeded")
	}
	var ce *CommandError
	fromSnap := e.createCmd(1, 10*time.Minute, 2*time.Hour)
	fromSnap.Source = &ownsandv1.CreateSandboxCommand_SnapshotId{SnapshotId: snapID}
	if _, err := e.m.Create(context.Background(), fromSnap); !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("create from a snapshot being deleted = %v", err)
	}
	release()
	release() // A second call is a no-op.
	if !e.m.HasSnapshot(snapID) {
		t.Fatal("snapshot deleted while a reader remains")
	}
	release2()
	if e.m.HasSnapshot(snapID) {
		t.Fatal("snapshot still recorded after its last reader ended")
	}
	if dir, err := e.m.ImportDir(snapID); err != nil {
		t.Fatal(err)
	} else if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("snapshot directory after the deferred delete: %v", err)
	}
	// Deleting an unknown snapshot succeeds.
	if err := e.m.DeleteSnapshot(&ownsandv1.DeleteSnapshotCommand{SnapshotId: snapID}); err != nil {
		t.Fatalf("delete again = %v", err)
	}
	if err := e.m.DeleteSnapshot(&ownsandv1.DeleteSnapshotCommand{SnapshotId: "nope"}); !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT {
		t.Fatalf("delete invalid = %v", err)
	}
	// The deletion survives a restart.
	e.restart()
	if e.m.HasSnapshot(snapID) {
		t.Fatal("snapshot back after restart")
	}
	if report := e.m.StateReport(2, nil); len(report.GetSnapshots()) != 0 {
		t.Fatal("deleted snapshot in the state report")
	}
}

func TestMacOSSnapshotHardwareModels(t *testing.T) {
	e := newEnv(t)
	add := func(guest ownsandv1.GuestOs, model string) string {
		id, _ := uuidv7.NewString()
		dir, err := e.m.ImportDir(id)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, contentDir), 0o700); err != nil {
			t.Fatal(err)
		}
		entry, err := e.m.AddImportedSnapshot(context.Background(), &ownsandv1.SnapshotStateEntry{
			SnapshotId: id, GuestOs: guest, Resources: &ownsandv1.Resources{VcpuCount: 2, MemoryMib: 4096, DiskGib: 64},
			MacosHardwareModel: []byte(model),
		})
		if err != nil || string(entry.GetMacosHardwareModel()) != model {
			t.Fatalf("import %v %v", entry, err)
		}
		return id
	}
	add(ownsandv1.GuestOs_GUEST_OS_MACOS, "model-a")
	add(ownsandv1.GuestOs_GUEST_OS_MACOS, "model-a")
	b := add(ownsandv1.GuestOs_GUEST_OS_MACOS, "model-b")
	// A Linux snapshot never reports a macOS hardware model.
	add(ownsandv1.GuestOs_GUEST_OS_LINUX, "model-c")
	assertModels := func(stage string) {
		t.Helper()
		models := e.m.MacOSHardwareModels()
		got := make([]string, 0, len(models))
		for _, model := range models {
			got = append(got, string(model))
		}
		slices.Sort(got)
		want := []string{"model-a", "model-b"}
		if !slices.Equal(got, want) {
			t.Fatalf("models %s = %q, want %q", stage, got, want)
		}
	}
	assertModels("before restart")
	// The record keeps the model across an agent restart.
	e.restart()
	assertModels("after restart")
	if err := e.m.DeleteSnapshot(&ownsandv1.DeleteSnapshotCommand{SnapshotId: b}); err != nil {
		t.Fatal(err)
	}
	if got := e.m.MacOSHardwareModels(); len(got) != 1 || string(got[0]) != "model-a" {
		t.Fatalf("models after delete %q", got)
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

func TestLockSnapshotImportSerializesOneIDOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		idA, _ := uuidv7.NewString()
		idB, _ := uuidv7.NewString()
		unlockA, err := e.m.LockSnapshotImport(context.Background(), idA)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(unlockA)

		// Another ID takes its own lock at once.
		const lockBTimeout = time.Second
		ctxB, cancelB := context.WithTimeout(t.Context(), lockBTimeout)
		unlockB, err := e.m.LockSnapshotImport(ctxB, idB)
		cancelB()
		if err != nil {
			t.Fatalf("snapshot B (%s) could not acquire its import lock within %s while snapshot A (%s) was held: %v", idB, lockBTimeout, idA, err)
		}
		unlockB()

		ctxA, cancelA := context.WithCancel(t.Context())
		defer cancelA()
		acquired := make(chan error, 1)
		go func() {
			unlock, err := e.m.LockSnapshotImport(ctxA, idA)
			if err == nil {
				defer unlock()
			}
			acquired <- err
			<-ctxA.Done()
		}()

		// Let the contender run while A is still held.
		synctest.Wait()
		select {
		case err := <-acquired:
			t.Fatalf("second import of the same ID returned before release: %v", err)
		default:
		}

		unlockA()
		unlockA() // A second release is a no-op.
		select {
		case err := <-acquired:
			if err != nil {
				t.Fatalf("waiting import failed to acquire the released lock: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("waiting import did not acquire the released lock")
		}
		cancelA()
		synctest.Wait()

		e.m.mu.Lock()
		left := len(e.m.importLocks)
		e.m.mu.Unlock()
		if left != 0 {
			t.Fatalf("%d import locks remain after every release", left)
		}
	})
}

func TestLockSnapshotImportWaitEndsWithItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		id, _ := uuidv7.NewString()
		unlock, err := e.m.LockSnapshotImport(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(unlock)

		e.m.mu.Lock()
		holder := e.m.importLocks[id]
		e.m.mu.Unlock()

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, err = e.m.LockSnapshotImport(ctx, id)
		var ce *CommandError
		if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
			t.Fatalf("timed-out wait = %v, want ABORTED", err)
		}
		if ctx.Err() != context.DeadlineExceeded {
			t.Fatal("wait returned before its deadline")
		}

		e.m.mu.Lock()
		current := e.m.importLocks[id]
		e.m.mu.Unlock()
		if holder == nil || current != holder {
			t.Fatal("timed-out waiter removed or replaced the holder's import lock entry")
		}

		nextCtx, cancelNext := context.WithTimeout(t.Context(), time.Second)
		defer cancelNext()
		acquired := make(chan error, 1)
		go func() {
			release, err := e.m.LockSnapshotImport(nextCtx, id)
			if err == nil {
				release()
			}
			acquired <- err
		}()

		synctest.Wait()
		select {
		case err := <-acquired:
			t.Fatalf("third import returned before the holder released the lock: %v", err)
		default:
		}

		unlock()
		if err := <-acquired; err != nil {
			t.Fatalf("third import could not acquire the released lock: %v", err)
		}

		e.m.mu.Lock()
		left := len(e.m.importLocks)
		e.m.mu.Unlock()
		if left != 0 {
			t.Fatalf("%d import locks remain after every release", left)
		}
	})
}

func TestLockSnapshotImportCanceledContextAbortsWithFreeLock(t *testing.T) {
	e := newEnv(t)
	id, _ := uuidv7.NewString()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// With a free lock and a canceled context both select cases are ready, so
	// repeat to make a random pick of the lock case practically certain.
	for i := 0; i < 200; i++ {
		unlock, err := e.m.LockSnapshotImport(ctx, id)
		var ce *CommandError
		if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
			if unlock != nil {
				unlock()
			}
			t.Fatalf("iteration %d: pre-canceled import with a free lock = %v, want ABORTED", i, err)
		}
		if unlock != nil {
			t.Fatalf("iteration %d: aborted import returned an unlock function", i)
		}
		e.m.mu.Lock()
		left := len(e.m.importLocks)
		e.m.mu.Unlock()
		if left != 0 {
			t.Fatalf("iteration %d: %d import locks remain after the aborted import", i, left)
		}
	}
	// The aborted imports left no token behind: a live context takes the lock.
	again, err := e.m.LockSnapshotImport(context.Background(), id)
	if err != nil {
		t.Fatalf("lock after aborted imports = %v", err)
	}
	again()
	e.m.mu.Lock()
	left := len(e.m.importLocks)
	e.m.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d import locks remain after every release", left)
	}
}

// TestIdleReportRetriesAfterRevisionWriteFailure checks that a failed revision
// write keeps the idle-deadline report pending: a later tick publishes the
// current deadline with a newer revision after storage recovers, without
// another activity event, and a successful report still follows the throttle.
func TestIdleReportRetriesAfterRevisionWriteFailure(t *testing.T) {
	e := newEnv(t)
	const idleTTL = 10 * time.Minute
	id := e.create(idleTTL, 2*time.Hour).GetSandboxId()
	acked := e.out.lastEntry(id)
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: acked.GetRevision()})
	n := e.out.count()

	e.clk.Advance(30 * time.Second)
	e.m.Touch(id)
	wantDeadline := e.clk.Now().Add(idleTTL)

	// A directory in place of agent.json makes the revision write fail: the
	// store cannot read the file that holds the revision counter. The fault
	// does not depend on directory permissions, which neither block file
	// creation on Windows nor apply to root, and the sandbox record directory
	// stays writable, so only the revision persistence fails.
	agentFile := e.st.Path(store.AgentFile)
	savedAgentFile := agentFile + ".saved"
	if err := os.Rename(agentFile, savedAgentFile); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(agentFile, 0o700); err != nil {
		t.Fatal(err)
	}
	// restoreAgentFile puts agent.json back; it is idempotent so that the
	// cleanup also covers a failed assertion before the explicit restore.
	restoreAgentFile := func() {
		if _, err := os.Stat(savedAgentFile); err != nil {
			return
		}
		if err := os.Remove(agentFile); err != nil {
			t.Error(err)
			return
		}
		if err := os.Rename(savedAgentFile, agentFile); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(restoreAgentFile)
	e.m.Tick(context.Background(), false)
	if e.out.count() != n {
		t.Fatal("idle deadline reported although the revision write failed")
	}
	restoreAgentFile()

	// Storage recovered; no new Touch. The next tick retries.
	e.m.Tick(context.Background(), false)
	if e.out.count() != n+1 {
		t.Fatalf("idle deadline not retried after recovery: %d entries, want %d", e.out.count(), n+1)
	}
	got := e.out.lastEntry(id)
	if got.GetRevision().GetCounter() <= acked.GetRevision().GetCounter() {
		t.Fatalf("revision %d, want newer than %d", got.GetRevision().GetCounter(), acked.GetRevision().GetCounter())
	}
	if !got.GetIdleDeadline().AsTime().Equal(wantDeadline) {
		t.Fatalf("idle deadline %v, want %v", got.GetIdleDeadline().AsTime(), wantDeadline)
	}

	// The successful report starts the one-minute throttle.
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: got.GetRevision()})
	e.clk.Advance(10 * time.Second)
	e.m.Touch(id)
	wantDeadline = e.clk.Now().Add(idleTTL)
	e.m.Tick(context.Background(), false)
	if e.out.count() != n+1 {
		t.Fatal("idle deadline reported again within a minute of a successful report")
	}
	e.clk.Advance(50 * time.Second)
	e.m.Tick(context.Background(), false)
	if e.out.count() != n+2 {
		t.Fatalf("idle deadline at the one-minute boundary: %d entries, want %d", e.out.count(), n+2)
	}
	if deadline := e.out.lastEntry(id).GetIdleDeadline().AsTime(); !deadline.Equal(wantDeadline) {
		t.Fatalf("idle deadline %v, want %v", deadline, wantDeadline)
	}
}

// TestIdleReportSkipsAcknowledgedTerminalRecord checks that an idle report
// that Tick collected cannot publish a revision or recreate the record file of
// a sandbox that ended and was acknowledged before the report ran.
func TestIdleReportSkipsAcknowledgedTerminalRecord(t *testing.T) {
	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: e.out.lastEntry(id).GetRevision()})
	e.m.Touch(id)

	var updatesAfterAck int
	e.m.beforeIdleReports = func(reports []idleReport) {
		e.m.beforeIdleReports = nil
		if !slices.ContainsFunc(reports, func(report idleReport) bool {
			return report.sb.rec.SandboxID == id
		}) {
			t.Fatalf("Tick did not collect an idle report for sandbox %q", id)
		}
		del, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: id})
		if err != nil {
			t.Fatal(err)
		}
		e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: del.GetRevision()})
		updatesAfterAck = e.out.count()
	}
	e.m.Tick(context.Background(), false)

	if e.m.beforeIdleReports != nil {
		t.Fatal("Tick did not run the hook before publishing idle reports")
	}
	if got := e.out.count(); got != updatesAfterAck {
		t.Fatalf("outbox has %d updates after Tick, want %d", got, updatesAfterAck)
	}
	if _, ok := e.m.State(id); ok {
		t.Fatal("acknowledged terminal record kept")
	}
	if _, err := os.Stat(e.st.Path(store.SandboxesDir, id+".json")); !os.IsNotExist(err) {
		t.Fatalf("record file recreated by a stale idle report: %v", err)
	}
	if got := e.out.lastEntry(id); got.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		t.Fatalf("last update state %v, want DELETED", got.GetState())
	}
	e.restart()
	if _, ok := e.m.State(id); ok {
		t.Fatal("restarted manager loaded the dropped record")
	}
}

// retainFailedCreate models a runtime whose Create failed and whose stop
// failed: it keeps the VM handle and the files of the sandbox for a later
// stop.
func (r *fakeRuntime) retainFailedCreate(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.vms[id] = &fakeVM{id: id, exited: make(chan struct{})}
	r.files[id] = true
}

func (r *fakeRuntime) deleteCallCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.deleteCalls
}

func (e *env) pendingCleanups() int {
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	return len(e.m.cleanupPending)
}

// tickAndWait runs a Tick and waits for the background work that it started.
func (e *env) tickAndWait() {
	e.t.Helper()
	e.m.Tick(context.Background(), false)
	e.m.bg.Wait()
}

// TestFailedCreateRetriesStopUntilItSucceeds checks that a failed create
// whose VM stop failed stays eligible for clean-up: Tick retries the runtime
// Delete, the retained VM handle and files stay until a Delete succeeds, and
// no further Delete follows the success.
func TestFailedCreateRetriesStopUntilItSucceeds(t *testing.T) {
	e := newEnv(t)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	e.rt.createErr = errors.New("injected create failure")
	e.rt.deleteFails = 2
	e.rt.retainFailedCreate(id)

	entry, err := e.m.Create(context.Background(), cmd)
	if err == nil {
		t.Fatal("create succeeded although the runtime failed")
	}
	if entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || entry.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		t.Fatalf("entry %v/%v, want FAILED/CREATE_FAILED", entry.GetState(), entry.GetEndReason())
	}
	for _, state := range e.out.states(id) {
		if state == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			t.Fatal("RUNNING reported after the runtime rejected startup")
		}
	}
	if got := e.pendingCleanups(); got != 1 {
		t.Fatalf("pending clean-ups after the failed create = %d, want 1", got)
	}
	if calls := e.rt.deleteCallCount(); calls != 0 {
		t.Fatalf("Create itself called the runtime Delete %d times, want 0", calls)
	}

	for attempt := 1; attempt <= 2; attempt++ {
		e.tickAndWait()
		if calls := e.rt.deleteCallCount(); calls != attempt {
			t.Fatalf("runtime Delete calls after tick %d = %d, want %d", attempt, calls, attempt)
		}
		if !e.rt.hasFiles(id) || len(e.rt.vms) != 1 {
			t.Fatalf("retained VM released by failing Delete %d", attempt)
		}
		if got := e.pendingCleanups(); got != 1 {
			t.Fatalf("pending clean-ups after failing tick %d = %d, want 1", attempt, got)
		}
	}

	e.tickAndWait()
	if calls := e.rt.deleteCallCount(); calls != 3 {
		t.Fatalf("runtime Delete calls after the successful tick = %d, want 3", calls)
	}
	if e.rt.hasFiles(id) {
		t.Fatal("files retained after a successful Delete")
	}
	if running, _ := e.rt.Running(context.Background()); len(running) != 0 {
		t.Fatalf("VM handles retained after a successful Delete: %v", running)
	}
	if got := e.pendingCleanups(); got != 0 {
		t.Fatalf("pending clean-ups after success = %d, want 0", got)
	}
	e.tickAndWait()
	if calls := e.rt.deleteCallCount(); calls != 3 {
		t.Fatalf("runtime Delete calls after a completed clean-up = %d, want 3", calls)
	}
}

func TestBusyUntilAllFailedCreateCleanupCompletes(t *testing.T) {
	e := newEnv(t)
	e.rt.createErr = errors.New("injected create failure")
	e.rt.deleteFails = 1
	for _, retainVM := range []bool{true, false} {
		cmd := e.createCmd(1, time.Hour, time.Hour)
		id := cmd.GetSandboxId()
		if retainVM {
			e.rt.retainFailedCreate(id)
		}
		entry, err := e.m.Create(t.Context(), cmd)
		if err == nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_FAILED {
			t.Fatalf("Create = (%v, %v), want a failed create", entry, err)
		}
		e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: entry.GetRevision()})
		if entry := e.m.StateEntry(id); entry != nil {
			t.Fatalf("terminal acknowledgement kept the record: %v", entry)
		}
	}
	if !e.m.Busy() {
		t.Fatal("idle with two acknowledged failed creates awaiting cleanup")
	}
	e.tickAndWait()
	if pending := e.pendingCleanups(); pending != 1 || !e.m.Busy() {
		t.Fatalf("after one Delete succeeded: pending = %d, busy = %t, want (1, true)", pending, e.m.Busy())
	}
	e.tickAndWait()
	if pending := e.pendingCleanups(); pending != 0 || e.m.Busy() {
		t.Fatalf("after the last Delete succeeded: pending = %d, busy = %t, want (0, false)", pending, e.m.Busy())
	}
	if calls := e.rt.deleteCallCount(); calls != 3 {
		t.Fatalf("runtime Delete calls = %d, want 3 including idempotent confirmation", calls)
	}
}

// failCreateSave lets the runtime fail after the initial CREATING save,
// while the store cannot commit the subsequent failed-create transition.
//
// It waits for each step by event, with no wall-clock limit. Both the wait for
// the runtime create and the wait for the failed create cover fsynced record
// and marker saves, and a Windows runner can stall such a save for longer than
// any fixed limit that a test could choose. A hang ends at the go test timeout
// with the goroutine dump, and a create that returns early fails at once.
func failCreateSave(t *testing.T, e *env, fault func(string) func()) (string, Record, func()) {
	t.Helper()
	cmd := e.createCmd(1, time.Hour, 2*time.Hour)
	id := cmd.GetSandboxId()
	e.rt.createErr = errors.New("injected create failure")
	e.rt.retainFailedCreate(id)
	started, release := make(chan struct{}), make(chan struct{})
	e.rt.createStarted, e.rt.block = started, release
	type result struct {
		entry *ownsandv1.SandboxStateEntry
		err   error
	}
	done := make(chan result, 1)
	go func() {
		entry, err := e.m.Create(t.Context(), cmd)
		done <- result{entry: entry, err: err}
	}()
	select {
	case <-started:
	case got := <-done:
		t.Fatalf("create returned before the runtime started: %v, %v", got.entry, got.err)
	}
	creating := persistedRecord(t, e.st, id)
	restore := fault(id)
	close(release)
	got := <-done
	requireInternal(t, got.err)
	if got.entry != nil {
		t.Fatalf("failed save returned an entry: %v", got.entry)
	}
	return id, creating, restore
}

func TestFailedCreateRetriesTerminalSaveBeforeCleanup(t *testing.T) {
	for _, fault := range []string{"cleanup-marker", "revision", "record"} {
		t.Run(fault, func(t *testing.T) {
			e := newEnv(t)
			id, creating, restore := failCreateSave(t, e, func(id string) func() {
				switch fault {
				case "cleanup-marker":
					return blockCleanupMarkerSave(t, e.st, id)
				case "revision":
					return failRevisions(t, e.st)
				default:
					return breakFile(t, e.st.Path(store.SandboxesDir, id+".json"))
				}
			})

			for attempt := range 3 {
				if attempt > 0 {
					e.m.Tick(t.Context(), true)
					e.m.bg.Wait()
				}
				current := e.m.StateReport(1, nil).GetSandboxes()[0]
				if current.GetState() != creating.State || current.GetRevision().GetCounter() != creating.Revision {
					t.Fatalf("state report during storage fault = %v, want saved CREATING revision %d", current, creating.Revision)
				}
				if states := e.out.states(id); !slices.Equal(states, []ownsandv1.SandboxState{creating.State}) {
					t.Fatalf("published states during storage fault = %v, want only CREATING", states)
				}
				if fault != "record" && persistedRecord(t, e.st, id) != creating {
					t.Fatal("failed storage write changed the saved CREATING record")
				}
			}
			if calls := e.rt.deleteCallCount(); calls != 0 || e.pendingCleanups() != 1 {
				t.Fatalf("during storage fault: Delete calls = %d, pending = %d, want 0 and 1", calls, e.pendingCleanups())
			}

			restore()
			e.rt.deleteFails = 1
			e.tickAndWait()
			failed := persistedRecord(t, e.st, id)
			if failed.State != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || failed.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED || failed.Revision <= creating.Revision {
				t.Fatalf("saved record after recovery = %+v, want a new FAILED/CREATE_FAILED revision", failed)
			}
			update := e.out.entries[len(e.out.entries)-1]
			if !proto.Equal(update, failed.Entry(e.m.Epoch())) {
				t.Fatalf("published update = %v, want saved record %v", update, failed.Entry(e.m.Epoch()))
			}
			if calls := e.rt.deleteCallCount(); calls != 1 || !e.rt.hasFiles(id) {
				t.Fatalf("after first cleanup: Delete calls = %d, files present = %t, want 1 and true", calls, e.rt.hasFiles(id))
			}
			e.tickAndWait()
			e.tickAndWait()
			running, _ := e.rt.Running(t.Context())
			if calls := e.rt.deleteCallCount(); calls != 2 || len(running) != 0 || e.rt.hasFiles(id) || e.pendingCleanups() != 0 {
				t.Fatalf("after cleanup: Delete calls = %d, running = %v, files present = %t, pending = %d", calls, running, e.rt.hasFiles(id), e.pendingCleanups())
			}
		})
	}
}

// TestFailedCreateRetriesTerminalSaveAfterRuntimeStops checks a failed create
// whose RUNNING save failed: the DELETING save and the runtime Delete work, and
// only the terminal save fails. The saved DELETING record stays visible, and
// one Tick after the store recovers commits FAILED without a TTL deadline,
// without another runtime Delete or another exec-end notification.
func TestFailedCreateRetriesTerminalSaveAfterRuntimeStops(t *testing.T) {
	e := newEnv(t)
	e.m.runningAttempts = 1
	cmd := e.createCmd(1, time.Hour, 2*time.Hour)
	id := cmd.GetSandboxId()
	var restoreRunning, restoreEnd func()
	// The RUNNING save is the first save after the runtime create, and it
	// is the only one that fails before the end starts.
	e.rt.onCreate = func(vmruntime.Spec) { restoreRunning = breakFile(t, e.st.Path(store.SandboxesDir, id+".json")) }
	e.m.onRunningCommitFailed = func(int, bool) { restoreRunning() }
	started, block := make(chan struct{}), make(chan struct{})
	e.rt.deleteStarted, e.rt.deleteBlock = started, block
	type result struct {
		entry *ownsandv1.SandboxStateEntry
		err   error
	}
	done := make(chan result, 1)
	go func() {
		entry, err := e.m.Create(t.Context(), cmd)
		done <- result{entry: entry, err: err}
	}()
	select {
	case <-started:
	case got := <-done:
		t.Fatalf("create returned before the runtime Delete: %v, %v", got.entry, got.err)
	}
	deleting := persistedRecord(t, e.st, id)
	if deleting.State != ownsandv1.SandboxState_SANDBOX_STATE_DELETING || deleting.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		t.Fatalf("record before the runtime Delete = %+v, want DELETING with CREATE_FAILED", deleting)
	}
	// The terminal save is the first save after the runtime Delete.
	restoreEnd = breakFile(t, e.st.Path(store.SandboxesDir, id+".json"))
	close(block)
	got := <-done
	requireInternal(t, got.err)
	if got.entry != nil {
		t.Fatalf("failed terminal save returned an entry: %v", got.entry)
	}
	want := deleting.Entry(e.m.Epoch())
	if report := e.m.StateReport(1, nil); len(report.GetSandboxes()) != 1 || !proto.Equal(report.GetSandboxes()[0], want) {
		t.Fatalf("state report after the failed terminal save = %v, want only %v", report.GetSandboxes(), want)
	}
	if last := e.out.lastEntry(id); !proto.Equal(last, want) {
		t.Fatalf("update after the failed terminal save = %v, want %v", last, want)
	}

	// The deadlines are far away, so only the stopped runtime makes Tick
	// retry. While the store fails, the retry publishes nothing new.
	e.tickAndWait()
	if last := e.out.lastEntry(id); !proto.Equal(last, want) {
		t.Fatalf("update after a failed retry = %v, want %v", last, want)
	}
	restoreEnd()
	e.tickAndWait()
	failed := e.out.lastEntry(id)
	if failed.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_FAILED ||
		failed.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED ||
		failed.GetRevision().GetCounter() <= deleting.Revision {
		t.Fatalf("tick after recovery = %v, want a newer FAILED entry with CREATE_FAILED", failed)
	}
	if stored := persistedRecord(t, e.st, id); !proto.Equal(stored.Entry(e.m.Epoch()), failed) {
		t.Fatalf("persisted record = %+v, want entry %v", stored, failed)
	}
	if calls, ends := e.rt.deleteCallCount(), e.ex.endedCalls(id); calls != 1 || ends != 1 {
		t.Fatalf("runtime Delete calls = %d, exec-end notifications = %d, want 1 and 1", calls, ends)
	}
}

func TestFailedCreateRetryPreservesEndOwner(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reason ownsandv1.SandboxEndReason
	}{
		{name: "caller", reason: ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER},
		{name: "TTL", reason: ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED},
		{name: "removal", reason: ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DEVICE_REMOVED},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			id, _, restore := failCreateSave(t, e, func(string) func() { return failRevisions(t, e.st) })
			restore()
			started, block := make(chan struct{}), make(chan struct{})
			e.rt.deleteStarted, e.rt.deleteBlock = started, block
			release := sync.OnceFunc(func() { close(block) })
			defer release()
			done := make(chan error, 1)
			switch tc.name {
			case "caller":
				go func() {
					_, err := e.m.Delete(t.Context(), &ownsandv1.DeleteSandboxCommand{SandboxId: id})
					done <- err
				}()
			case "TTL":
				e.clk.Advance(2 * time.Hour)
				e.m.Tick(t.Context(), false)
			case "removal":
				go func() { done <- e.m.RemoveAll(t.Context()) }()
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("end did not start runtime cleanup")
			}
			e.m.Tick(t.Context(), false)
			if calls := e.rt.deleteCallCount(); calls != 1 {
				t.Fatalf("overlapping Delete calls = %d, want 1", calls)
			}
			release()
			if tc.name != "TTL" {
				select {
				case err := <-done:
					if err != nil {
						t.Fatal(err)
					}
				case <-ctx.Done():
					t.Fatal("end did not finish")
				}
			}
			e.tickAndWait()
			if slices.Contains(e.out.states(id), ownsandv1.SandboxState_SANDBOX_STATE_FAILED) {
				t.Fatal("failed-create retry replaced the end")
			}
			if tc.name == "removal" {
				if _, ok := e.m.State(id); ok {
					t.Fatal("device removal kept the sandbox")
				}
			} else if rec := persistedRecord(t, e.st, id); rec.State != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || rec.EndReason != tc.reason {
				t.Fatalf("saved end = %v/%v, want DELETED/%v", rec.State, rec.EndReason, tc.reason)
			}
			if e.ex.ended[id] != tc.reason || e.rt.deleteCallCount() != 1 {
				t.Fatalf("exec end reason = %v, Delete calls = %d, want %v and 1", e.ex.ended[id], e.rt.deleteCallCount(), tc.reason)
			}
		})
	}
}

func retainedFailedCreate(t *testing.T, e *env, ack bool) string {
	t.Helper()
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	e.rt.createErr = errors.New("injected create failure")
	e.rt.retainFailedCreate(id)

	entry, err := e.m.Create(t.Context(), cmd)
	if err == nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_FAILED {
		t.Fatalf("failed create: %v, %v", entry, err)
	}
	if ack {
		e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: entry.GetRevision()})
		if _, ok := e.m.State(id); ok {
			t.Fatal("terminal acknowledgement kept the record")
		}
	}
	if got := e.pendingCleanups(); got != 1 {
		t.Fatalf("pending cleanups = %d, want 1", got)
	}
	if err := os.Mkdir(e.st.Path(store.VMsDir, id), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.st.Path(store.ImagesDir, "keep-until-wipe"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return id
}

func checkFailedCreateFiles(t *testing.T, e *env, id string, present bool) {
	t.Helper()
	for _, path := range []string{e.st.Path(store.VMsDir, id), e.st.Path(store.ImagesDir, "keep-until-wipe")} {
		_, err := os.Stat(path)
		if (present && err != nil) || (!present && !errors.Is(err, os.ErrNotExist)) {
			t.Errorf("stat %s: %v, want file presence %t", path, err, present)
		}
	}
}

func TestRemoveAllRetriesAcknowledgedFailedCreate(t *testing.T) {
	e := newEnv(t)
	id := retainedFailedCreate(t, e, true)
	e.rt.deleteFails = 1

	if err := e.removeAllAndWipe(t.Context()); err == nil {
		t.Fatal("RemoveAll succeeded despite the failed VM deletion")
	}
	if calls := e.rt.deleteCallCount(); calls != 1 {
		t.Errorf("Delete calls after failure = %d, want 1", calls)
	}
	running, _ := e.rt.Running(t.Context())
	if len(running) != 1 || running[0] != id || e.pendingCleanups() != 1 {
		t.Errorf("running VMs = %v, pending cleanups = %d, want retained VM and cleanup", running, e.pendingCleanups())
	}
	checkFailedCreateFiles(t, e, id, true)

	for range 2 {
		if err := e.removeAllAndWipe(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	e.tickAndWait()
	if calls := e.rt.deleteCallCount(); calls != 2 || e.pendingCleanups() != 0 {
		t.Errorf("Delete calls = %d, pending cleanups = %d, want 2 calls and no pending cleanups", calls, e.pendingCleanups())
	}
	if running, _ := e.rt.Running(t.Context()); len(running) != 0 {
		t.Errorf("VMs still running after removal: %v", running)
	}
	checkFailedCreateFiles(t, e, id, false)
}

func TestRemoveAllWaitsForFailedCreateCleanup(t *testing.T) {
	for _, tc := range []struct {
		name           string
		acknowledged   bool
		removalOwns    bool
		cancelRemoval  bool
		deleteFailures int
	}{
		{name: "background-acknowledged", acknowledged: true},
		{name: "background-unacknowledged"},
		{name: "background-fails", acknowledged: true, deleteFailures: 1},
		{name: "background-cancel-wait", acknowledged: true, cancelRemoval: true},
		{name: "removal-cancel-wait", acknowledged: true, removalOwns: true, cancelRemoval: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				id := retainedFailedCreate(t, e, tc.acknowledged)
				started, block := make(chan struct{}), make(chan struct{})
				e.rt.deleteStarted, e.rt.deleteBlock = started, block
				e.rt.deleteFails = tc.deleteFailures
				release := sync.OnceFunc(func() { close(block) })
				defer release()

				if !tc.removalOwns {
					e.m.Tick(t.Context(), false)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				removed := make(chan error, 1)
				go func() { removed <- e.m.RemoveAll(ctx) }()
				synctest.Wait()
				select {
				case <-started:
				default:
					t.Fatal("runtime deletion did not start")
				}
				e.m.Tick(t.Context(), false)
				synctest.Wait()

				select {
				case err := <-removed:
					t.Fatalf("removal did not wait for the blocked deletion: %v", err)
				default:
				}
				if calls := e.rt.deleteCallCount(); calls != 1 {
					t.Errorf("Delete calls while cleanup is blocked = %d, want 1", calls)
				}
				checkFailedCreateFiles(t, e, id, true)

				if tc.cancelRemoval {
					cancel()
					synctest.Wait()
					select {
					case err := <-removed:
						if !errors.Is(err, context.Canceled) {
							t.Errorf("removal error = %v, want canceled", err)
						}
					default:
						t.Fatal("removal did not return when its context ended")
					}
					checkFailedCreateFiles(t, e, id, true)
					if e.pendingCleanups() != 1 {
						t.Error("canceled removal dropped pending cleanup")
					}
				}
				release()
				if !tc.cancelRemoval {
					if err := <-removed; (err != nil) != (tc.deleteFailures != 0) {
						t.Fatalf("removal returned %v, injected failures = %d", err, tc.deleteFailures)
					}
				}
				e.m.bg.Wait()

				if tc.deleteFailures != 0 {
					checkFailedCreateFiles(t, e, id, true)
					if e.pendingCleanups() != 1 {
						t.Error("failed background Delete dropped pending cleanup")
					}
				}
				if err := e.removeAllAndWipe(t.Context()); err != nil {
					t.Fatal(err)
				}
				if calls := e.rt.deleteCallCount(); calls != 1+tc.deleteFailures {
					t.Errorf("Delete calls after cleanup = %d, want %d", calls, 1+tc.deleteFailures)
				}
				checkFailedCreateFiles(t, e, id, false)
			})
		})
	}
}

// TestSuccessfulCreateSchedulesNoCleanup checks that a successful create adds
// no clean-up and that Tick makes no runtime Delete for a running sandbox.
func TestSuccessfulCreateSchedulesNoCleanup(t *testing.T) {
	e := newEnv(t)
	id := e.create(time.Hour, time.Hour).GetSandboxId()
	if got := e.pendingCleanups(); got != 0 {
		t.Fatalf("pending clean-ups after a successful create = %d, want 0", got)
	}
	e.tickAndWait()
	if calls := e.rt.deleteCallCount(); calls != 0 {
		t.Fatalf("Tick called the runtime Delete %d times for sandbox %s, want 0", calls, id)
	}
}

// TestFailedCreateCleanupWaitsForLiveRecord checks that the retry leaves the
// sandbox alone while a live record with the same ID exists: that record owns
// the VM and its own end calls the runtime Delete.
func TestFailedCreateCleanupWaitsForLiveRecord(t *testing.T) {
	e := newEnv(t)
	id := e.create(time.Hour, time.Hour).GetSandboxId()
	e.m.mu.Lock()
	e.m.cleanupPending[id] = cleanupFromInventory
	e.m.mu.Unlock()
	e.tickAndWait()
	if calls := e.rt.deleteCallCount(); calls != 0 {
		t.Fatalf("clean-up retry stopped the live sandbox: %d runtime Delete calls", calls)
	}
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("sandbox state %v, want RUNNING", s)
	}
}

// TestFailedCreateCleanupStopsAfterClose checks that no retry starts after
// Close.
func TestFailedCreateCleanupStopsAfterClose(t *testing.T) {
	e := newEnv(t)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	e.rt.createErr = errors.New("injected create failure")
	e.rt.deleteFails = 1
	e.rt.retainFailedCreate(cmd.GetSandboxId())
	if _, err := e.m.Create(context.Background(), cmd); err == nil {
		t.Fatal("create succeeded although the runtime failed")
	}
	e.m.Close()
	e.tickAndWait()
	if calls := e.rt.deleteCallCount(); calls != 0 {
		t.Fatalf("Tick retried the clean-up after Close: %d runtime Delete calls", calls)
	}
}

// TestBusyWhileVMStopIsPendingOrFailed checks that a DELETING sandbox keeps
// the agent busy while its VM stop is running and after the stop failed,
// because the VM may still be live, and stops counting once a retry confirmed
// the stop.
func TestBusyWhileVMStopIsPendingOrFailed(t *testing.T) {
	const timeout = 5 * time.Second
	e := newEnv(t)
	ctx := context.Background()
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	e.rt.mu.Lock()
	e.rt.deleteStarted = make(chan struct{})
	e.rt.deleteBlock = make(chan struct{})
	e.rt.deleteFails = 1
	started, block := e.rt.deleteStarted, e.rt.deleteBlock
	e.rt.mu.Unlock()
	release := sync.OnceFunc(func() { close(block) })
	var entry *ownsandv1.SandboxStateEntry
	var deleteErr error
	done := make(chan struct{})
	t.Cleanup(func() {
		release()
		select {
		case <-done:
		case <-time.After(timeout):
			t.Error("delete did not finish during cleanup")
		}
	})
	go func() {
		defer close(done)
		entry, deleteErr = e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: id})
	}()
	select {
	case <-started:
	case <-done:
		t.Fatalf("delete finished before the VM stop started: %v, %v", entry, deleteErr)
	case <-time.After(timeout):
		t.Fatal("timed out waiting for the VM stop to start")
	}
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		t.Fatalf("state %v, want DELETING", s)
	}
	if !e.m.Busy() {
		t.Fatal("not busy while the VM stop is pending")
	}
	// The injected failure ends the pending stop without confirming it.
	release()
	select {
	case <-done:
	case <-time.After(timeout):
		t.Fatal("timed out waiting for delete after releasing the VM stop")
	}
	requireInternal(t, deleteErr)
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		t.Fatalf("state after failed stop %v, want DELETING", s)
	}
	if !e.m.Busy() {
		t.Fatal("not busy after the VM stop failed")
	}
	// The retry confirms the stop and ends the record.
	e.rt.mu.Lock()
	e.rt.deleteBlock = nil
	e.rt.mu.Unlock()
	if _, err := e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: id}); err != nil {
		t.Fatal(err)
	}
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		t.Fatalf("state after retry %v, want DELETED", s)
	}
	if e.m.Busy() {
		t.Fatal("busy after the VM stop was confirmed")
	}
}

// TestBusyUntilRestartCleanupConfirmsStop checks that a DELETING record from
// before a restart keeps the agent busy while the runtime cannot confirm the
// stop, and that a later start whose cleanup works ends it.
func TestBusyUntilRestartCleanupConfirmsStop(t *testing.T) {
	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	e.rt.mu.Lock()
	e.rt.deleteFails = 1
	e.rt.mu.Unlock()
	if _, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: id}); err == nil {
		t.Fatal("delete succeeded despite the injected stop failure")
	}
	e.rt = newFakeRuntime(t)
	e.rt.files[id] = true
	e.rt.deleteFails = 1
	e.restart()
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		t.Fatalf("state %v, want DELETING while the cleanup fails", s)
	}
	if !e.m.Busy() {
		t.Fatal("not busy while the restart cleanup cannot confirm the stop")
	}
	e.restart()
	if s, _ := e.m.State(id); !(s == ownsandv1.SandboxState_SANDBOX_STATE_DELETED || s == ownsandv1.SandboxState_SANDBOX_STATE_FAILED) {
		t.Fatalf("state %v, want a terminal state", s)
	}
	if e.m.Busy() {
		t.Fatal("busy after the restart cleanup confirmed the stop")
	}
}

// manualDeadlineContext is a context whose deadline expiry the test triggers:
// until expire is called it is active, and afterwards Done is closed and Err is
// context.DeadlineExceeded. It makes a deadline case deterministic, with no
// real timer that could fire before the command reaches the lock.
type manualDeadlineContext struct {
	context.Context
	mu   sync.Mutex
	done chan struct{}
	err  error
}

func newManualDeadlineContext(parent context.Context) *manualDeadlineContext {
	return &manualDeadlineContext{Context: parent, done: make(chan struct{})}
}

func (c *manualDeadlineContext) Done() <-chan struct{} { return c.done }

func (c *manualDeadlineContext) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Deadline reports a deadline far in the future, like a context that has a
// timeout that has not elapsed.
func (c *manualDeadlineContext) Deadline() (time.Time, bool) {
	return time.Now().Add(24 * time.Hour), true
}

func (c *manualDeadlineContext) expire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err == nil {
		c.err = context.DeadlineExceeded
		close(c.done)
	}
}

// TestPauseResumeEndedContextSkipsRuntime checks that a pause or resume whose
// context ends while it waits for the sandbox command lock fails before the
// runtime call and leaves the state and revision as they were. The test holds
// the lock, observes the command of its own subtest waiting on it with an
// active context, and only then ends the context, so a check of the context
// at command entry alone does not pass.
func TestPauseResumeEndedContextSkipsRuntime(t *testing.T) {
	t.Parallel()
	endings := []struct {
		name string
		// start returns an active context, the function that ends it and the
		// error that ctx.Err must report afterwards.
		start func(t *testing.T) (context.Context, func(), error)
	}{
		{"canceled", func(t *testing.T) (context.Context, func(), error) {
			ctx, cancel := context.WithCancel(t.Context())
			return ctx, cancel, context.Canceled
		}},
		{"expired deadline", func(t *testing.T) (context.Context, func(), error) {
			ctx := newManualDeadlineContext(t.Context())
			return ctx, ctx.expire, context.DeadlineExceeded
		}},
	}
	for _, pause := range []bool{true, false} {
		name := "resume"
		if pause {
			name = "pause"
		}
		for _, ending := range endings {
			t.Run(name+"/"+ending.name, func(t *testing.T) {
				t.Parallel()
				e := newEnv(t)
				id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
				run := func(ctx context.Context) (*ownsandv1.SandboxStateEntry, error) {
					if pause {
						return e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id})
					}
					return e.m.Resume(ctx, &ownsandv1.ResumeSandboxCommand{SandboxId: id})
				}
				if !pause {
					if _, err := e.m.Pause(t.Context(), &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil {
						t.Fatal(err)
					}
				}
				runtimeCalls := func() int {
					e.rt.mu.Lock()
					defer e.rt.mu.Unlock()
					return e.rt.pauseCalls + e.rt.resumeCalls
				}
				before, callsBefore, updates := e.m.StateEntry(id), runtimeCalls(), e.out.count()

				sb, ok := e.m.get(id)
				if !ok {
					t.Fatal("sandbox is unknown")
				}
				ctx, end, wantErr := ending.start(t)
				defer end()
				if err := ctx.Err(); err != nil {
					t.Fatalf("context before the command = %v, want active", err)
				}
				// Hold the lock until the command waits on it, and release it
				// even when an assertion fails, so that the command never
				// stays blocked.
				sb.cmdMu.Lock()
				unlock := sync.OnceFunc(sb.cmdMu.Unlock)
				defer unlock()
				type result struct {
					entry *ownsandv1.SandboxStateEntry
					err   error
				}
				done := make(chan result, 1)
				worker := nextPauseResumeWorkerLabel()
				go pprof.Do(context.Background(), pprof.Labels(pauseResumeWorkerLabelKey, worker), func(context.Context) {
					entry, err := run(ctx)
					done <- result{entry, err}
				})
				waitForPauseResumeWorkerLockWait(t, worker)
				if err := ctx.Err(); err != nil {
					t.Fatalf("context at the observed lock wait = %v, want active", err)
				}
				select {
				case got := <-done:
					t.Fatalf("command finished while the test held the lock: %v, %v", got.entry, got.err)
				default:
				}
				end()
				if err := ctx.Err(); !errors.Is(err, wantErr) {
					t.Fatalf("context after it ended = %v, want %v", err, wantErr)
				}
				unlock()
				var got result
				select {
				case got = <-done:
				case <-time.After(5 * time.Second):
					t.Fatal("command did not finish after the lock was released")
				}

				var ce *CommandError
				if got.entry != nil || !errors.As(got.err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
					t.Fatalf("command = %v, %v, want no entry and ABORTED", got.entry, got.err)
				}
				if n := runtimeCalls(); n != callsBefore {
					t.Errorf("runtime calls = %d, want %d", n, callsBefore)
				}
				if after := e.m.StateEntry(id); !proto.Equal(after, before) || e.out.count() != updates {
					t.Errorf("record = %v, want %v with no update", after, before)
				}

				// Control: the same command with an active context goes through.
				entry, err := run(t.Context())
				want := ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
				if pause {
					want = ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
				}
				if err != nil || entry.GetState() != want || runtimeCalls() != callsBefore+1 {
					t.Fatalf("control = %v, %v after %d runtime calls, want state %v and one call", entry, err, runtimeCalls()-callsBefore, want)
				}
			})
		}
	}
}

// TestTickRestoresTheRecordedStateAfterAFailedRollback checks that a manager
// tick moves the VM back to the recorded state once the runtime can, without a
// public request or a new revision, and then makes no further runtime move.
func TestTickRestoresTheRecordedStateAfterAFailedRollback(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"pause_rollback", "resume_rollback"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			ctx := t.Context()
			id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
			original, undoFault, wantPaused := e.m.Pause, &e.rt.resumeErr, false
			if name == "resume_rollback" {
				if _, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil {
					t.Fatal(err)
				}
				wantPaused, undoFault = true, &e.rt.pauseErr
			}
			run := func() error {
				if wantPaused {
					_, err := e.m.Resume(ctx, &ownsandv1.ResumeSandboxCommand{SandboxId: id})
					return err
				}
				_, err := original(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id})
				return err
			}
			before := e.m.StateEntry(id)
			restore := breakFile(t, filepath.Join(e.st.Dir(), store.AgentFile))
			undoErr := errors.New("injected undo failure")
			*undoFault = undoErr
			err := run()
			restore()
			if err == nil || !errors.Is(err, undoErr) || !strings.Contains(err.Error(), "sandboxes: persist revision:") {
				t.Fatalf("failed command error = %v; want both errors", err)
			}
			// The runtime still fails: the tick keeps the uncertainty.
			e.tickAndWait()
			if paused, _, _ := e.rt.vmState(id); paused == wantPaused {
				t.Fatalf("VM matches the record while the runtime fails: paused=%v", paused)
			}
			if entry, _ := e.m.PauseResumeFenceEntry(id); entry != nil {
				t.Fatalf("fence = %v; want no state while the runtime is uncertain", entry)
			}
			*undoFault = nil
			// The recovery runs in the background, so wait for it.
			e.tickAndWait()
			paused, pauseCalls, resumeCalls := e.rt.vmState(id)
			if paused != wantPaused {
				t.Fatalf("VM paused=%v after the recovery tick; want %v", paused, wantPaused)
			}
			if after := e.m.StateEntry(id); !proto.Equal(after, before) {
				t.Fatalf("record after recovery = %v; want unchanged %v", after, before)
			}
			if entry, known := e.m.PauseResumeFenceEntry(id); !known || !proto.Equal(entry, before) {
				t.Fatalf("fence after recovery = %v, known=%v; want %v", entry, known, before)
			}
			e.tickAndWait()
			if _, p, r := e.rt.vmState(id); p != pauseCalls || r != resumeCalls {
				t.Fatalf("calls after a settled tick = %d/%d; want %d/%d", p, r, pauseCalls, resumeCalls)
			}
			// A repeated command for the recorded state makes no extra move.
			settled := func() error {
				if wantPaused {
					_, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id})
					return err
				}
				_, err := e.m.Resume(ctx, &ownsandv1.ResumeSandboxCommand{SandboxId: id})
				return err
			}
			if err := settled(); err != nil {
				t.Fatal(err)
			}
			if _, p, r := e.rt.vmState(id); p != pauseCalls || r != resumeCalls {
				t.Fatalf("calls after a settled command = %d/%d; want %d/%d", p, r, pauseCalls, resumeCalls)
			}
		})
	}
}

// TestTickDoesNotRestoreAfterDelete checks that a delete that takes ownership
// of the sandbox prevents a later stale restore.
func TestTickDoesNotRestoreAfterDelete(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	restore := breakFile(t, filepath.Join(e.st.Dir(), store.AgentFile))
	e.rt.resumeErr = errors.New("injected undo failure")
	if _, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id}); err == nil {
		t.Fatal("pause unexpectedly succeeded")
	}
	restore()
	e.rt.resumeErr = nil
	if _, err := e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: id}); err != nil {
		t.Fatal(err)
	}
	_, p0, r0 := e.rt.vmState(id)
	e.tickAndWait()
	if _, p, r := e.rt.vmState(id); p != p0 || r != r0 {
		t.Fatalf("tick moved the runtime after delete: %d/%d, want %d/%d", p, r, p0, r0)
	}
}

// TestResumeAbortsWhenTheVMExitedBeforeTheCommit checks that a resume whose VM
// exits after the runtime reports success does not publish RUNNING or reset
// the idle deadline of a lost sandbox. The exit watcher waits for the command
// lock that Resume holds, so the manager must check the exit itself. The live
// VM is the control: the guest clock failure after a resume stays a warning.
func TestResumeAbortsWhenTheVMExitedBeforeTheCommit(t *testing.T) {
	for _, exited := range []bool{true, false} {
		name := "live VM"
		if exited {
			name = "VM exited during resume"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			e := newEnv(t)
			id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
			paused, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id})
			if err != nil {
				t.Fatal(err)
			}
			e.clk.Advance(time.Minute)
			sentBefore := e.out.outboxLen()
			if exited {
				e.rt.beforePauseResume = func() {
					e.stopVM(id)
				}
			}

			entry, err := e.m.Resume(ctx, &ownsandv1.ResumeSandboxCommand{SandboxId: id})
			if !exited {
				// The fake VM has no guest, so the guest clock fails too.
				if err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
					t.Fatalf("resume of a live VM = %v, %v; want RUNNING", entry, err)
				}
				if !entry.GetIdleDeadline().AsTime().After(paused.GetIdleDeadline().AsTime()) {
					t.Fatalf("idle deadline %v was not reset from %v", entry.GetIdleDeadline().AsTime(), paused.GetIdleDeadline().AsTime())
				}
				if sent := e.out.outboxLen(); sent != sentBefore+1 {
					t.Fatalf("outbox holds %d updates, want %d", sent, sentBefore+1)
				}
				return
			}

			var ce *CommandError
			if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED || entry != nil {
				t.Fatalf("resume of an exited VM = %v, %v; want ABORTED without an entry", entry, err)
			}
			if sent := e.out.outboxLen(); sent != sentBefore {
				t.Fatalf("outbox gained %d updates for the exited VM", sent-sentBefore)
			}
			stored := loadStoredSandbox(t, e, id)
			if stored.State != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED || stored.Revision != paused.GetRevision().GetCounter() || !stored.IdleDeadline.Equal(paused.GetIdleDeadline().AsTime()) {
				t.Fatalf("stored record %v revision %d idle deadline %v; want the paused record with revision %d and idle deadline %v",
					stored.State, stored.Revision, stored.IdleDeadline, paused.GetRevision().GetCounter(), paused.GetIdleDeadline().AsTime())
			}
			// The exit watcher takes the command lock once Resume returns.
			waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
			if reason := endReason(e.m, id); reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
				t.Fatalf("end reason %v, want LOST_ON_DEVICE", reason)
			}
		})
	}
}
