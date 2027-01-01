// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const (
	stateRunning  = ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
	statePaused   = ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
	stateFailed   = ownsandv1.SandboxState_SANDBOX_STATE_FAILED
	stateDeleting = ownsandv1.SandboxState_SANDBOX_STATE_DELETING
	stateDeleted  = ownsandv1.SandboxState_SANDBOX_STATE_DELETED

	reasonRestoreFailed = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_RESTORE_FAILED
	reasonLost          = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE
	reasonMaxTTL        = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED
)

// savingRuntime is a fakeRuntime with a memory-state pause.
type savingRuntime struct {
	*fakeRuntime
	// check is the memory-state-pause check; nil omits it.
	check *ownsandv1.HypervisorCheck
	// onSave and onRestore run in the calls and can fail them. After a failed
	// save the VM runs, unless the error is uncertain.
	onSave    func(ctx context.Context) error
	onRestore func(ctx context.Context) error
	// onSnapshot runs in a snapshot of a saved state and can fail it.
	onSnapshot func() error
	// restoreKeepsState makes a failed restore leave the state complete.
	restoreKeepsState bool
	// checkStateErr injects an error before the saved state can be used.
	checkStateErr error

	saves, restores, savedSnapshots atomic.Int32
	lastRestore                     vmruntime.Spec
}

func (r *savingRuntime) Capabilities(context.Context) vmruntime.Capabilities {
	var caps vmruntime.Capabilities
	if r.check != nil {
		caps.Checks = append(caps.Checks, r.check)
	}
	return caps
}

func (r *savingRuntime) PauseToMemoryState(ctx context.Context, vm vmruntime.VM, dir string) (vmruntime.SavedStateInfo, error) {
	r.saves.Add(1)
	if r.onSave != nil {
		if err := r.onSave(ctx); err != nil {
			return vmruntime.SavedStateInfo{}, err
		}
	}
	if err := vmruntime.ResetSavedStateDir(dir); err != nil {
		return vmruntime.SavedStateInfo{}, err
	}
	if err := os.WriteFile(filepath.Join(dir, "memory"), []byte("memory"), 0o600); err != nil {
		return vmruntime.SavedStateInfo{}, err
	}
	size, err := vmruntime.StageSavedState(dir, vmruntime.SavedState{SandboxID: vm.SandboxID()}, "memory")
	if err != nil {
		return vmruntime.SavedStateInfo{}, err
	}
	vm.(*fakeVM).stop()
	return vmruntime.SavedStateInfo{Dir: dir, SizeBytes: size}, vmruntime.CompleteSavedState(dir)
}

func (r *savingRuntime) RestoreFromMemoryState(ctx context.Context, spec vmruntime.Spec, dir string) (vmruntime.VM, error) {
	r.restores.Add(1)
	r.lastRestore = spec
	if _, err := r.CheckSavedState(dir); err != nil {
		return nil, err
	}
	if !r.restoreKeepsState {
		if err := vmruntime.InvalidateSavedState(dir); err != nil {
			return nil, err
		}
	}
	if r.onRestore != nil {
		if err := r.onRestore(ctx); err != nil {
			return nil, err
		}
	}
	r.mu.Lock()
	v := &fakeVM{id: spec.SandboxID, exited: make(chan struct{})}
	r.vms[spec.SandboxID] = v
	r.mu.Unlock()
	return v, os.RemoveAll(dir)
}

func (r *savingRuntime) CheckSavedState(dir string) (int64, error) {
	if r.checkStateErr != nil {
		return 0, r.checkStateErr
	}
	_, size, err := vmruntime.ReadSavedState(dir)
	return size, err
}

func (r *savingRuntime) SnapshotFromSavedState(_ context.Context, _ vmruntime.Spec, stateDir, dst string) (vmruntime.SnapshotInfo, error) {
	r.savedSnapshots.Add(1)
	if _, _, err := vmruntime.ReadSavedState(stateDir); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	if r.onSnapshot != nil {
		if err := r.onSnapshot(); err != nil {
			return vmruntime.SnapshotInfo{}, err
		}
	}
	return vmruntime.SnapshotInfo{SizeBytes: 4}, os.WriteFile(filepath.Join(dst, "disk"), []byte("disk"), 0o600)
}

func memoryPauseCheck(passed bool) *ownsandv1.HypervisorCheck {
	return &ownsandv1.HypervisorCheck{CheckId: vmruntime.CheckMemoryStatePause, Passed: passed}
}

func newSavingEnv(t *testing.T) (*env, *savingRuntime) {
	t.Helper()
	e := newEnv(t)
	rt := &savingRuntime{fakeRuntime: e.rt, check: memoryPauseCheck(true)}
	e.runtime = rt
	e.restart()
	return e, rt
}

func (e *env) pauseCmd(id string) (*ownsandv1.SandboxStateEntry, error) {
	return e.m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: id})
}

func (e *env) resumeCmd(id string) (*ownsandv1.SandboxStateEntry, error) {
	return e.m.Resume(context.Background(), &ownsandv1.ResumeSandboxCommand{SandboxId: id})
}

func (e *env) mustPause(id string) {
	e.t.Helper()
	if entry, err := e.pauseCmd(id); err != nil || entry.GetState() != statePaused {
		e.t.Fatalf("pause = %v, %v", entry, err)
	}
}

func requireCode(t *testing.T, err error, want ownsandv1.ErrorCode) {
	t.Helper()
	var ce *CommandError
	if !errors.As(err, &ce) || ce.Code != want {
		t.Fatalf("error = %v, want code %v", err, want)
	}
}

func (e *env) memoryStateDir(id string) string {
	e.t.Helper()
	dir, err := e.st.MemoryStateDir(id)
	if err != nil {
		e.t.Fatal(err)
	}
	return dir
}

// requireEnded waits for the terminal record and checks that nothing is left.
func (e *env) requireEnded(id string, state ownsandv1.SandboxState, reason ownsandv1.SandboxEndReason) {
	e.t.Helper()
	waitState(e.t, e.m, id, state)
	if got := endReason(e.m, id); got != reason {
		e.t.Fatalf("end reason = %v, want %v", got, reason)
	}
	if _, err := os.Stat(filepath.Dir(e.memoryStateDir(id))); !errors.Is(err, os.ErrNotExist) {
		e.t.Fatalf("memory state after the end: %v, want it removed", err)
	}
}

func TestPauseToDiskAndResume(t *testing.T) {
	t.Parallel()
	e, rt := newSavingEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	entry, err := e.pauseCmd(id)
	if err != nil || entry.GetState() != statePaused || !entry.GetMemoryStateSaved() {
		t.Fatalf("pause = %v, %v", entry, err)
	}
	if rt.pauseCalls != 0 {
		t.Fatal("the memory-state pause also paused the VM in memory")
	}
	// The exit of the stopped VM must not end the sandbox.
	e.m.Tick(context.Background(), true)
	if s, _ := e.m.State(id); s != statePaused {
		t.Fatalf("state after the VM exit = %v", s)
	}
	if e.m.WithRunning(id, func() {}) {
		t.Fatal("a paused sandbox admits an exec")
	}
	if _, ok := e.m.Guest(id); ok {
		t.Fatal("a sandbox without a VM has a guest")
	}
	// A repeated pause confirms the state without another save.
	e.mustPause(id)
	if n := rt.saves.Load(); n != 1 {
		t.Fatalf("saves = %d, want 1", n)
	}

	e.clk.Advance(90 * time.Minute)
	entry, err = e.resumeCmd(id)
	if err != nil || entry.GetState() != stateRunning || entry.GetMemoryStateSaved() {
		t.Fatalf("resume = %v, %v", entry, err)
	}
	if entry.GetRestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE {
		t.Fatalf("resume restore path = %v", entry.GetRestorePath())
	}
	if want := e.clk.Now().Add(time.Hour); !entry.GetIdleDeadline().AsTime().Equal(want) {
		t.Fatalf("idle deadline = %v, want %v", entry.GetIdleDeadline().AsTime(), want)
	}
	if spec := rt.lastRestore; spec.SandboxID != id || spec.Dir != e.st.Path(store.VMsDir, id) || spec.Resources.GetMemoryMib() == 0 || spec.Snapshot != nil {
		t.Fatalf("restore spec = %+v", spec)
	}
	if !e.m.WithRunning(id, func() {}) {
		t.Fatal("the resumed sandbox admits no exec")
	}
	// The new VM is supervised.
	rt.mu.Lock()
	vm := rt.vms[id]
	rt.mu.Unlock()
	vm.stop()
	e.requireEnded(id, stateFailed, reasonLost)
}

// A runtime that implements the interface but does not report the passing check
// keeps the pause in memory.
func TestPauseWithoutCapabilityStaysInMemory(t *testing.T) {
	t.Parallel()
	for name, check := range map[string]*ownsandv1.HypervisorCheck{"no check": nil, "failed check": memoryPauseCheck(false)} {
		t.Run(name, func(t *testing.T) {
			e, rt := newSavingEnv(t)
			rt.check = check
			e.restart()
			id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
			entry, err := e.pauseCmd(id)
			if err != nil || entry.GetState() != statePaused || entry.GetMemoryStateSaved() {
				t.Fatalf("pause = %v, %v", entry, err)
			}
			if rt.saves.Load() != 0 || rt.pauseCalls != 1 {
				t.Fatalf("saves = %d, pauses = %d", rt.saves.Load(), rt.pauseCalls)
			}
			if !e.m.Busy() {
				t.Fatal("a sandbox paused in memory does not block an update")
			}
			// The next capability sample switches the pause over.
			if _, err := e.resumeCmd(id); err != nil {
				t.Fatal(err)
			}
			e.m.SetHypervisorChecks([]*ownsandv1.HypervisorCheck{memoryPauseCheck(true)})
			e.mustPause(id)
			if rt.saves.Load() != 1 {
				t.Fatal("the reported capability was not used")
			}
		})
	}
}

// A VM that the runtime cannot save falls back to the pause in memory.
func TestUnsupportedSaveFallsBackToMemory(t *testing.T) {
	t.Parallel()
	e, rt := newSavingEnv(t)
	rt.onSave = func(context.Context) error { return vmruntime.ErrUnsupported }
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	entry, err := e.pauseCmd(id)
	if err != nil || entry.GetState() != statePaused || entry.GetMemoryStateSaved() || rt.pauseCalls != 1 {
		t.Fatalf("pause = %v, %v (%d in memory)", entry, err, rt.pauseCalls)
	}
	if entry, err = e.resumeCmd(id); err != nil || entry.GetState() != stateRunning || rt.restores.Load() != 0 {
		t.Fatalf("resume = %v, %v", entry, err)
	}
}

func TestPauseNeedsFreeDiskForTheMemory(t *testing.T) {
	t.Parallel()
	e, rt := newSavingEnv(t)
	cmd := e.createCmd(1, time.Hour, 2*time.Hour)
	if _, err := e.m.Create(context.Background(), cmd); err != nil {
		t.Fatal(err)
	}
	id, need := cmd.GetSandboxId(), cmd.GetResources().GetMemoryMib()<<20
	e.freeDisk = &atomic.Int64{}
	e.freeDisk.Store(need - 1)
	entry, err := e.pauseCmd(id)
	requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED)
	if s, _ := e.m.State(id); s != stateRunning || entry.GetState() != stateRunning || rt.saves.Load() != 0 {
		t.Fatalf("state = %v, entry = %v, saves = %d", s, entry, rt.saves.Load())
	}
	e.freeDisk.Store(need)
	e.mustPause(id)
}

func TestConcurrentMemoryStatePausesReserveDisk(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		space     int64
		saveErr   error
		cancel    bool
		probeErr  bool
		firstCode ownsandv1.ErrorCode
	}{
		{name: "one fits", space: 1},
		{name: "both fit", space: 2},
		{name: "save fails", space: 1, saveErr: errors.New("save failed"), firstCode: ownsandv1.ErrorCode_ERROR_CODE_INTERNAL},
		{name: "save unsupported", space: 1, saveErr: vmruntime.ErrUnsupported},
		{name: "save canceled", space: 1, cancel: true, firstCode: ownsandv1.ErrorCode_ERROR_CODE_INTERNAL},
		{name: "first disk probe fails", space: 1, probeErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, rt := newSavingEnv(t)
			first := e.create(time.Hour, 2*time.Hour)
			second := e.create(time.Hour, 2*time.Hour)
			free := tc.space * e.m.memoryBytes(e.m.sandboxes[first.GetSandboxId()].rec.MemoryMiB)
			var probes atomic.Int32
			e.m.freeDisk = func() (int64, error) {
				if probes.Add(1) == 1 && tc.probeErr {
					return 0, errors.New("disk probe failed")
				}
				return free, nil
			}
			entered, release := make(chan struct{}, 2), make(chan struct{})
			var saves atomic.Int32
			rt.onSave = func(ctx context.Context) error {
				attempt := saves.Add(1)
				entered <- struct{}{}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-release:
					if attempt == 1 {
						return tc.saveErr
					}
					return nil
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			firstDone := startMemoryPause(t, e, ctx, first.GetSandboxId())
			waitMemoryPause(t, entered)
			secondDone := startMemoryPause(t, e, t.Context(), second.GetSandboxId())
			if tc.space == 1 {
				result := waitRefusedMemoryPause(t, secondDone, entered)
				requireCode(t, result.err, ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED)
				state, _ := e.m.State(second.GetSandboxId())
				if state != stateRunning || result.GetState() != stateRunning || rt.saves.Load() != 1 {
					t.Fatalf("second state = %v, entry = %v, saves = %d", state, result.SandboxStateEntry, rt.saves.Load())
				}
			} else {
				waitMemoryPause(t, entered)
			}
			if tc.cancel {
				cancel()
			} else {
				close(release)
			}
			result := waitMemoryPause(t, firstDone)
			if tc.firstCode != 0 {
				requireCode(t, result.err, tc.firstCode)
			} else if result.err != nil || result.GetState() != statePaused {
				t.Fatalf("first pause = %v, %v", result.SandboxStateEntry, result.err)
			}
			if tc.cancel {
				close(release)
			}
			if tc.space == 1 {
				e.mustPause(second.GetSandboxId())
			} else if result := waitMemoryPause(t, secondDone); result.err != nil || result.GetState() != statePaused {
				t.Fatalf("second pause = %v, %v", result.SandboxStateEntry, result.err)
			}
		})
	}
}

func TestUncertainMemoryStatePauseReservesDiskOnRetry(t *testing.T) {
	t.Parallel()
	e, rt := newSavingEnv(t)
	first := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	second := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	rt.onSave = func(context.Context) error { return vmruntime.ErrStateUncertain }
	_, err := e.pauseCmd(first)
	requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE)

	need := e.m.memoryBytes(e.m.sandboxes[first].rec.MemoryMiB)
	e.freeDisk = &atomic.Int64{}
	e.freeDisk.Store(need - 1)
	entered, release := make(chan struct{}, 2), make(chan struct{})
	rt.onSave = func(ctx context.Context) error {
		entered <- struct{}{}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	firstDone := startMemoryPause(t, e, t.Context(), first)
	waitMemoryPause(t, entered)
	e.freeDisk.Store(need)
	result := waitRefusedMemoryPause(t, startMemoryPause(t, e, t.Context(), second), entered)
	requireCode(t, result.err, ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED)
	if rt.saves.Load() != 2 {
		t.Fatalf("saves = %d, want 2", rt.saves.Load())
	}
	close(release)
	if result := waitMemoryPause(t, firstDone); result.err != nil || !result.GetMemoryStateSaved() {
		t.Fatalf("retry = %v, %v", result.SandboxStateEntry, result.err)
	}
	e.mustPause(second)
}

func TestMemoryStateRestoreRecoveryReservesDisk(t *testing.T) {
	t.Parallel()
	for _, retry := range []bool{false, true} {
		name := "undo restore"
		if retry {
			name = "retry the undo"
		}
		t.Run(name, func(t *testing.T) {
			e, rt := newSavingEnv(t)
			first := e.create(time.Hour, 2*time.Hour).GetSandboxId()
			second := e.create(time.Hour, 2*time.Hour).GetSandboxId()
			e.mustPause(first)
			need := e.m.memoryBytes(e.m.sandboxes[first].rec.MemoryMiB)
			dir := e.memoryStateDir(first)
			repair := breakFile(t, e.st.Path(store.AgentFile))
			e.freeDisk = &atomic.Int64{}
			e.freeDisk.Store(need - 1)
			if retry {
				rt.onSave = func(context.Context) error { return vmruntime.ErrSaveUnfinished }
				if _, err := e.resumeCmd(first); !errors.Is(err, vmruntime.ErrSaveUnfinished) {
					t.Fatalf("resume error = %v, want an unfinished save", err)
				}
				repair()
			}

			entered, release := make(chan struct{}, 2), make(chan struct{})
			rt.onSave = func(context.Context) error {
				entered <- struct{}{}
				// The recovery uses a context that outlives the command.
				select {
				case <-release:
					return nil
				case <-t.Context().Done():
					return t.Context().Err()
				}
			}
			var recovery <-chan memoryPauseResult
			if retry {
				recovery = startMemoryPause(t, e, t.Context(), first)
			} else {
				recovery = startMemoryStateMove(t, func() (*ownsandv1.SandboxStateEntry, error) {
					return e.m.Resume(t.Context(), &ownsandv1.ResumeSandboxCommand{SandboxId: first})
				})
			}
			waitMemoryPause(t, entered)
			if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("saved state before recovery writes = %v, want it removed by the restore", err)
			}
			e.freeDisk.Store(need)
			secondDone := startMemoryPause(t, e, t.Context(), second)
			result := waitRefusedMemoryPause(t, secondDone, entered)
			requireCode(t, result.err, ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED)
			if result.GetState() != stateRunning {
				t.Fatalf("second entry = %v, want RUNNING", result.SandboxStateEntry)
			}
			close(release)
			result = waitMemoryPause(t, recovery)
			if retry {
				if result.err != nil || result.GetState() != statePaused {
					t.Fatalf("pause retry = %v, %v", result.SandboxStateEntry, result.err)
				}
			} else {
				if result.err == nil {
					t.Fatal("the resume succeeded without a revision")
				}
				repair()
			}
			if _, err := rt.CheckSavedState(dir); err != nil {
				t.Fatalf("recovery did not restore the saved memory state: %v", err)
			}
			e.mustPause(second)
		})
	}
}

func TestRestoreRecoveryKeepsDiskBetweenRetries(t *testing.T) {
	t.Parallel()
	e, rt := newSavingEnv(t)
	first := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	second := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	third := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	leaveRestoreUndoPending(t, e, rt, first)
	sb := e.m.sandboxes[first]
	need := e.m.memoryBytes(sb.rec.MemoryMiB)
	e.freeDisk = &atomic.Int64{}
	e.freeDisk.Store(need)

	assertDiskHeld := func() {
		t.Helper()
		failSave := rt.onSave
		rt.onSave = nil
		defer func() { rt.onSave = failSave }()
		before := rt.saves.Load()
		entry, err := e.pauseCmd(second)
		requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED)
		if entry.GetState() != stateRunning || rt.saves.Load() != before {
			t.Fatalf("second pause reached the runtime or changed state: %v", entry)
		}
	}
	waitForRecovery := func() {
		t.Helper()
		waitFor(t, func() bool {
			e.m.mu.Lock()
			defer e.m.mu.Unlock()
			return !sb.stateRecoveryInFlight
		})
	}
	assertDiskHeld()
	e.m.Tick(t.Context(), false)
	waitForRecovery()
	if rt.saves.Load() != 3 {
		t.Fatalf("saves = %d, want the failed undo and its first retry", rt.saves.Load())
	}
	assertDiskHeld()

	// The next retry needs the same reservation. Space for one more save
	// is enough for the second sandbox to pause while the retry is running.
	entered, release := make(chan struct{}), make(chan struct{})
	var retryStarted atomic.Bool
	rt.onSave = func(context.Context) error {
		if retryStarted.Swap(true) {
			return nil
		}
		close(entered)
		select {
		case <-release:
			return nil
		case <-t.Context().Done():
			return t.Context().Err()
		}
	}
	e.freeDisk.Store(2 * need)
	e.m.Tick(t.Context(), false)
	waitMemoryPause(t, entered)
	e.mustPause(second)
	close(release)
	waitForRecovery()
	if _, err := rt.CheckSavedState(e.memoryStateDir(first)); err != nil {
		t.Fatalf("the retry did not restore the saved memory state: %v", err)
	}
	e.freeDisk.Store(need)
	e.mustPause(third)
}

func TestRestoreRecoveryDiskReleasedByCleanup(t *testing.T) {
	t.Parallel()
	for _, removeAll := range []bool{false, true} {
		name := "delete"
		if removeAll {
			name = "remove device"
		}
		t.Run(name, func(t *testing.T) {
			e, rt := newSavingEnv(t)
			id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
			leaveRestoreUndoPending(t, e, rt, id)
			need := e.m.memoryBytes(e.m.sandboxes[id].rec.MemoryMiB) >> 20
			reservedMiB := func() int64 {
				e.m.memoryStateDiskMu.Lock()
				defer e.m.memoryStateDiskMu.Unlock()
				return e.m.memoryStateReservedMiB
			}
			cleanup := func() error {
				_, err := e.m.Delete(t.Context(), &ownsandv1.DeleteSandboxCommand{SandboxId: id})
				return err
			}
			if removeAll {
				cleanup = func() error { return e.m.RemoveAll(t.Context()) }
			}
			rt.mu.Lock()
			rt.deleteFails = 1
			rt.mu.Unlock()
			if err := cleanup(); err == nil {
				t.Fatal("cleanup succeeded despite a VM deletion failure")
			}
			if got := reservedMiB(); got != need {
				t.Fatalf("reserved MiB after failed cleanup = %d, want %d", got, need)
			}
			if err := cleanup(); err != nil {
				t.Fatal(err)
			}
			if got := reservedMiB(); got != 0 {
				t.Fatalf("reserved MiB after successful cleanup = %d, want 0", got)
			}
		})
	}
}

func TestLiveRestoreRecoveryAllowsPauseAndResumeWhenDiskFull(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		move func(*env, string) (*ownsandv1.SandboxStateEntry, error)
		want ownsandv1.SandboxState
	}{
		{name: "pause", move: (*env).pauseCmd, want: statePaused},
		{name: "resume", move: (*env).resumeCmd, want: stateRunning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, rt := newSavingEnv(t)
			id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
			e.mustPause(id)
			repair := failRevisions(t, e.st)
			rt.onSave = func(context.Context) error { return syscall.ENOSPC }
			if _, err := e.resumeCmd(id); !errors.Is(err, syscall.ENOSPC) {
				t.Fatalf("initial resume error = %v, want the undo save failure", err)
			}
			repair()
			entry, err := tc.move(e, id)
			if err != nil || entry.GetState() != tc.want || entry.GetMemoryStateSaved() {
				t.Fatalf("live %s = %v, %v, want %v without saved memory", tc.name, entry, err, tc.want)
			}
			if record := persistedRecord(t, e.st, id); record.State != tc.want || record.MemoryStateSaved {
				t.Fatalf("saved record = %v, want %v without saved memory", record, tc.want)
			}
			if saves, restores := rt.saves.Load(), rt.restores.Load(); saves != 2 || restores != 1 {
				t.Fatalf("saves = %d, restores = %d, want 2 saves and 1 restore", saves, restores)
			}
			e.m.memoryStateDiskMu.Lock()
			reserved := e.m.memoryStateReservedMiB
			e.m.memoryStateDiskMu.Unlock()
			if reserved != 0 {
				t.Fatalf("reserved MiB after live %s = %d, want 0", tc.name, reserved)
			}
		})
	}
}

func TestLiveRestoreRecoveryKeepsDiskUntilRecordSaved(t *testing.T) {
	t.Parallel()
	e, rt := newSavingEnv(t)
	first := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	second := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	leaveRestoreUndoPending(t, e, rt, first)
	need := e.m.memoryBytes(e.m.sandboxes[first].rec.MemoryMiB)
	e.freeDisk = &atomic.Int64{}
	e.freeDisk.Store(need)

	repairRevision := failRevisions(t, e.st)
	if _, err := e.pauseCmd(first); err == nil {
		t.Fatal("the live pause succeeded without a revision")
	}
	if rt.pauseCalls != 1 {
		t.Fatalf("in-memory pauses = %d, want 1", rt.pauseCalls)
	}
	_, err := e.pauseCmd(second)
	requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED)
	repairRevision()

	repairRecord := breakFile(t, e.st.Path(store.SandboxesDir, first+".json"))
	if _, err := e.resumeCmd(first); err == nil {
		t.Fatal("the live resume succeeded without saving the record")
	}
	if state, _ := e.m.State(first); state != stateRunning {
		t.Fatalf("live state = %v, want RUNNING while the record save is pending", state)
	}
	_, err = e.pauseCmd(second)
	requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED)
	repairRecord()
	e.m.Tick(t.Context(), false)
	if record := persistedRecord(t, e.st, first); record.State != stateRunning || record.MemoryStateSaved {
		t.Fatalf("saved record = %v, want RUNNING without saved memory", record)
	}
	rt.onSave = nil
	e.mustPause(second)
}

func leaveRestoreUndoPending(t *testing.T, e *env, rt *savingRuntime, id string) {
	t.Helper()
	e.mustPause(id)
	dir := e.memoryStateDir(id)
	repair := failRevisions(t, e.st)
	saveErr := errors.New("save failed before staging")
	rt.onSave = func(context.Context) error { return saveErr }
	if _, err := e.resumeCmd(id); !errors.Is(err, saveErr) {
		t.Fatalf("resume error = %v, want the undo save failure", err)
	}
	repair()
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("saved state awaiting recovery = %v, want it removed by the restore", err)
	}
}

type memoryPauseResult struct {
	*ownsandv1.SandboxStateEntry
	err error
}

func startMemoryPause(t *testing.T, e *env, ctx context.Context, id string) <-chan memoryPauseResult {
	t.Helper()
	return startMemoryStateMove(t, func() (*ownsandv1.SandboxStateEntry, error) {
		return e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id})
	})
}

func startMemoryStateMove(t *testing.T, move func() (*ownsandv1.SandboxStateEntry, error)) <-chan memoryPauseResult {
	t.Helper()
	result, finished := make(chan memoryPauseResult, 1), make(chan struct{})
	go func() {
		defer close(finished)
		entry, err := move()
		result <- memoryPauseResult{entry, err}
	}()
	t.Cleanup(func() { waitMemoryPause(t, finished) })
	return result
}

func waitRefusedMemoryPause(t *testing.T, result <-chan memoryPauseResult, entered <-chan struct{}) memoryPauseResult {
	t.Helper()
	select {
	case <-entered:
		t.Fatal("the second pause reached the runtime while the first held the disk space")
	case outcome := <-result:
		return outcome
	case <-time.After(waitStateTimeout):
		t.Fatal("timed out waiting for the second pause to be refused")
	}
	return memoryPauseResult{}
}

func waitMemoryPause[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(waitStateTimeout):
		t.Fatal("timed out waiting for the memory-state pause")
		var zero T
		return zero
	}
}

func TestFailedSaveKeepsTheSandboxRunning(t *testing.T) {
	t.Parallel()
	e, rt := newSavingEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	rt.onSave = func(context.Context) error { return errors.New("disk full") }
	_, err := e.pauseCmd(id)
	requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL)
	if s, _ := e.m.State(id); s != stateRunning || !e.m.WithRunning(id, func() {}) {
		t.Fatalf("state after the failed save = %v", s)
	}
	rt.onSave = nil
	e.mustPause(id)
}

func TestRestoreFailureEndsTheSandbox(t *testing.T) {
	t.Parallel()
	e, rt := newSavingEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.mustPause(id)
	rt.onRestore = func(context.Context) error { return errors.New("incompatible state") }
	entry, err := e.resumeCmd(id)
	requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL)
	if entry.GetState() != stateFailed || entry.GetEndReason() != reasonRestoreFailed {
		t.Fatalf("entry = %v", entry)
	}
	e.requireEnded(id, stateFailed, reasonRestoreFailed)
	if rt.startCount() != 1 {
		t.Fatal("the failed restore booted the disk cold")
	}
	if rt.hasFiles(id) || e.ex.ended[id] != reasonRestoreFailed {
		t.Fatalf("files = %v, exec end reason = %v", rt.hasFiles(id), e.ex.ended[id])
	}
	if got := e.out.states(id); got[len(got)-1] != stateFailed {
		t.Fatalf("sent states = %v", got)
	}
}

// The end of a failed restore keeps its reason when the VM delete fails, also
// across an agent restart.
func TestRestoreFailureRetriesItsEnd(t *testing.T) {
	t.Parallel()
	for _, restart := range []bool{false, true} {
		e, rt := newSavingEnv(t)
		id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
		e.mustPause(id)
		rt.onRestore = func(context.Context) error { return errors.New("incompatible state") }
		rt.deleteFails = 1
		_, err := e.resumeCmd(id)
		requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL)
		if s, _ := e.m.State(id); s != stateDeleting {
			t.Fatalf("state after the failed delete = %v", s)
		}
		if restart {
			e.restart()
		} else {
			e.m.Tick(context.Background(), false)
		}
		e.requireEnded(id, stateFailed, reasonRestoreFailed)
	}
}

// A paused sandbox with a saved state survives an agent restart with its record
// and revision, and resumes afterwards.
func TestRestartKeepsSavedPause(t *testing.T) {
	t.Parallel()
	e, rt := newSavingEnv(t)
	id := e.create(time.Hour, 5*time.Hour).GetSandboxId()
	running := e.create(4*time.Hour, 5*time.Hour).GetSandboxId()
	e.mustPause(id)
	before := e.m.StateEntry(id)
	rt.mu.Lock()
	vm := rt.vms[running]
	rt.mu.Unlock()
	e.m.Close()
	vm.stop()
	e.clk.Advance(3 * time.Hour) // The idle TTL is suspended.
	e.restart()
	var entry *ownsandv1.SandboxStateEntry
	for _, s := range e.m.StateReport(1, nil).GetSandboxes() {
		if s.GetSandboxId() == id {
			entry = s
		}
	}
	if entry.GetState() != statePaused || !entry.GetMemoryStateSaved() || entry.GetRevision().GetCounter() != before.GetRevision().GetCounter() {
		t.Fatalf("entry after the restart = %v, want %v", entry, before)
	}
	// A running sandbox is still lost.
	e.requireEnded(running, stateFailed, reasonLost)
	if entry, err := e.resumeCmd(id); err != nil || entry.GetState() != stateRunning {
		t.Fatalf("resume after the restart = %v, %v", entry, err)
	}
}

func TestRestartEndsPausedSandboxWithoutCompleteState(t *testing.T) {
	t.Parallel()
	for name, damage := range map[string]func(e *env, id string) error{
		"missing":    func(e *env, id string) error { return os.RemoveAll(e.memoryStateDir(id)) },
		"incomplete": func(e *env, id string) error { return vmruntime.InvalidateSavedState(e.memoryStateDir(id)) },
		"truncated": func(e *env, id string) error {
			return os.Truncate(filepath.Join(e.memoryStateDir(id), "memory"), 1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, _ := newSavingEnv(t)
			id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
			e.mustPause(id)
			if err := damage(e, id); err != nil {
				t.Fatal(err)
			}
			e.restart()
			e.requireEnded(id, stateFailed, reasonLost)
		})
	}
}

func TestUnreadableSavedPauseSurvivesRestartAndResume(t *testing.T) {
	t.Parallel()
	e, rt := newSavingEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.mustPause(id)
	before := e.m.StateEntry(id)
	stateDir := e.memoryStateDir(id)
	rt.checkStateErr = fmt.Errorf("%w: %w", vmruntime.ErrUnreadableSavedState, os.ErrPermission)
	logs := &lockedBuffer{}
	e.logger = slog.New(slog.NewTextHandler(logs, nil))
	e.restart()
	if log := logs.String(); !strings.Contains(log, "sandbox_id="+id) || !strings.Contains(log, os.ErrPermission.Error()) {
		t.Fatalf("startup log = %q, want sandbox ID and read error", log)
	}
	requirePaused := func() {
		t.Helper()
		entry := e.m.StateEntry(id)
		if entry.GetState() != statePaused || !entry.GetMemoryStateSaved() ||
			entry.GetRevision().GetCounter() != before.GetRevision().GetCounter() {
			t.Fatalf("entry = %v, want paused revision %v", entry, before)
		}
		if rt.deleteCallCount() != 0 || !rt.hasFiles(id) {
			t.Fatal("unreadable saved state triggered runtime cleanup")
		}
		if _, err := os.Stat(filepath.Join(stateDir, "memory")); err != nil {
			t.Fatalf("saved memory file was lost: %v", err)
		}
	}
	requirePaused()
	_, err := e.resumeCmd(id)
	requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE)
	requirePaused()
	rt.checkStateErr = nil
	if entry, err := e.resumeCmd(id); err != nil || entry.GetState() != stateRunning {
		t.Fatalf("resume after the record is readable = %v, %v", entry, err)
	}
}

func TestUnrecordedPauseRetriesAnUnreadableRollback(t *testing.T) {
	t.Parallel()
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%t", restart), func(t *testing.T) {
			t.Parallel()
			e, rt := newSavingEnv(t)
			id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
			before := e.m.StateEntry(id).GetRevision().GetCounter()
			repair := breakFile(t, e.st.Path(store.AgentFile))
			rt.checkStateErr = fmt.Errorf("%w: %w", vmruntime.ErrUnreadableSavedState, os.ErrPermission)
			if _, err := e.pauseCmd(id); !errors.Is(err, vmruntime.ErrUnreadableSavedState) {
				t.Fatalf("pause = %v, want unreadable state during rollback", err)
			}
			repair()
			if restart {
				e.restart()
			}
			waitForAttempt := func() {
				t.Helper()
				before := rt.restores.Load()
				waitFor(t, func() bool {
					if rt.restores.Load() == before {
						e.m.Tick(t.Context(), false)
					}
					e.m.mu.Lock()
					defer e.m.mu.Unlock()
					return rt.restores.Load() > before && !e.m.sandboxes[id].stateRecoveryInFlight
				})
			}
			waitForAttempt()
			if entry := e.m.StateEntry(id); entry.GetState() != stateRunning || entry.GetRevision().GetCounter() != before ||
				e.m.WithRunning(id, func() {}) || rt.deleteCallCount() != 0 || !rt.hasFiles(id) {
				t.Fatalf("unreadable rollback changed the record, admitted work or deleted files: %v", entry)
			}
			_, err := e.resumeCmd(id)
			requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE)
			rt.checkStateErr = nil
			waitForAttempt()
			if entry := e.m.StateEntry(id); !e.m.WithRunning(id, func() {}) || entry.GetRevision().GetCounter() != before {
				t.Fatalf("retry did not restore the VM of the running record: %v", entry)
			}
		})
	}
}

// A maximum deadline that passed while the agent was down ends the sandbox.
func TestRestartEndsExpiredSavedPause(t *testing.T) {
	t.Parallel()
	e, _ := newSavingEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.mustPause(id)
	e.clk.Advance(3 * time.Hour)
	e.restart()
	e.requireEnded(id, stateDeleted, reasonMaxTTL)
}

func TestSavedPauseExpiresAndDeletes(t *testing.T) {
	t.Parallel()
	e, rt := newSavingEnv(t)
	expired, deleted := e.create(time.Hour, 2*time.Hour).GetSandboxId(), e.create(time.Hour, 24*time.Hour).GetSandboxId()
	e.mustPause(expired)
	e.mustPause(deleted)
	e.clk.Advance(3 * time.Hour)
	e.m.Tick(context.Background(), false)
	e.requireEnded(expired, stateDeleted, reasonMaxTTL)
	if s, _ := e.m.State(deleted); s != statePaused {
		t.Fatalf("idle TTL ended a paused sandbox: %v", s)
	}
	if _, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: deleted}); err != nil {
		t.Fatal(err)
	}
	e.requireEnded(deleted, stateDeleted, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER)
	if rt.hasFiles(deleted) {
		t.Fatal("the delete kept the disk of the paused sandbox")
	}
}

// The idle TTL is suspended from the start of a save, and the maximum TTL
// cancels it.
func TestDeadlinesDuringASave(t *testing.T) {
	t.Parallel()
	e, rt := newSavingEnv(t)
	idle := e.create(time.Hour, 24*time.Hour).GetSandboxId()
	rt.onSave = func(context.Context) error {
		e.clk.Advance(2 * time.Hour)
		e.m.Tick(context.Background(), false)
		if e.m.WithRunning(idle, func() {}) {
			t.Error("a sandbox that is being saved admits an exec")
		}
		return nil
	}
	e.mustPause(idle)

	expiring := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	rt.onSave = func(ctx context.Context) error {
		e.clk.Advance(3 * time.Hour)
		e.m.Tick(context.Background(), false)
		<-ctx.Done()
		return ctx.Err()
	}
	_, err := e.pauseCmd(expiring)
	requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_ABORTED)
	e.requireEnded(expiring, stateDeleted, reasonMaxTTL)
}

// A maximum TTL that passes during a restore ends the sandbox with its own
// reason, and an agent stop keeps a state that the restore did not use.
func TestInterruptedRestore(t *testing.T) {
	t.Parallel()
	e, rt := newSavingEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.mustPause(id)
	rt.restoreKeepsState = true
	for _, checkErr := range []error{nil, vmruntime.ErrUnreadableSavedState} {
		stopped, cancel := context.WithCancel(t.Context())
		rt.onRestore = func(ctx context.Context) error {
			rt.checkStateErr = checkErr
			cancel()
			<-ctx.Done()
			return ctx.Err()
		}
		_, err := e.m.Resume(stopped, &ownsandv1.ResumeSandboxCommand{SandboxId: id})
		cancel()
		requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_ABORTED)
		if s, _ := e.m.State(id); s != statePaused || rt.deleteCallCount() != 0 {
			t.Fatalf("canceled restore with saved state check %v left sandbox in %v and called Delete %d times",
				checkErr, s, rt.deleteCallCount())
		}
	}
	rt.checkStateErr = nil
	rt.onRestore = func(ctx context.Context) error {
		e.clk.Advance(3 * time.Hour)
		e.m.Tick(context.Background(), false)
		<-ctx.Done()
		return ctx.Err()
	}
	_, err := e.resumeCmd(id)
	requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_ABORTED)
	e.requireEnded(id, stateDeleted, reasonMaxTTL)
}

func TestInterruptedRestoreEndsSandboxWhenVMStopIsUnconfirmed(t *testing.T) {
	t.Parallel()
	e, rt := newSavingEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.mustPause(id)
	rt.restoreKeepsState = true
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rt.onRestore = func(context.Context) error {
		cancel()
		return vmruntime.ErrStateUncertain
	}
	_, err := e.m.Resume(ctx, &ownsandv1.ResumeSandboxCommand{SandboxId: id})
	requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL)
	e.requireEnded(id, stateFailed, reasonRestoreFailed)
}

// A pause without a definite result is repeated until it has one.
func TestUncertainSaveIsRepeated(t *testing.T) {
	t.Parallel()
	uncertainOnce := func(rt *savingRuntime, vm func() *fakeVM) {
		rt.onSave = func(context.Context) error {
			rt.onSave = nil
			if vm != nil {
				vm().stop()
			}
			return vmruntime.ErrStateUncertain
		}
	}
	t.Run("tick", func(t *testing.T) {
		e, rt := newSavingEnv(t)
		id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
		uncertainOnce(rt, nil)
		_, err := e.pauseCmd(id)
		requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE)
		if entry, known := e.m.PauseResumeFenceEntry(id); !known || entry != nil {
			t.Fatalf("fence of an uncertain pause = %v, %v", entry, known)
		}
		e.m.Tick(context.Background(), false)
		waitState(t, e.m, id, statePaused)
		if rt.resumeCalls != 0 {
			t.Fatal("the recovery resumed a VM whose state can be saved")
		}
	})
	t.Run("resume", func(t *testing.T) {
		e, rt := newSavingEnv(t)
		id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
		uncertainOnce(rt, nil)
		_, err := e.pauseCmd(id)
		requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE)
		if entry, err := e.resumeCmd(id); err != nil || entry.GetState() != stateRunning || rt.restores.Load() != 1 {
			t.Fatalf("resume = %v, %v (%d restores)", entry, err, rt.restores.Load())
		}
	})
	t.Run("VM exit", func(t *testing.T) {
		e, rt := newSavingEnv(t)
		id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
		uncertainOnce(rt, func() *fakeVM {
			rt.mu.Lock()
			defer rt.mu.Unlock()
			return rt.vms[id]
		})
		_, err := e.pauseCmd(id)
		requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE)
		waitState(t, e.m, id, statePaused)
	})
}

// A state that is on disk keeps its sandbox after the VM ended, until the pause is
// finished or the state is lost.
func TestUnfinishedSaveKeepsTheSandboxAfterTheVMExit(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (e *env, id string, saveErr *atomic.Pointer[error]) {
		e, rt := newSavingEnv(t)
		id = e.create(time.Hour, 2*time.Hour).GetSandboxId()
		saveErr = &atomic.Pointer[error]{}
		saveErr.Store(&vmruntime.ErrSaveUnfinished)
		rt.onSave = func(context.Context) error {
			rt.mu.Lock()
			vm := rt.vms[id]
			rt.mu.Unlock()
			vm.stop()
			if err := saveErr.Load(); err != nil {
				return *err
			}
			return nil
		}
		return e, id, saveErr
	}
	// requireKept waits until the exit watcher left the sandbox to the recovery.
	requireKept := func(e *env, id string, state ownsandv1.SandboxState) {
		e.t.Helper()
		sb, _ := e.m.get(id)
		deadline := time.Now().Add(10 * time.Second)
		for {
			e.m.mu.Lock()
			deferred, ending, got := sb.exitWatchDeferred, sb.ending, sb.rec.State
			e.m.mu.Unlock()
			if deferred && !ending && got == state {
				return
			}
			if time.Now().After(deadline) {
				e.t.Fatalf("deferred = %v, ending = %v, state = %v, want a kept %v sandbox", deferred, ending, got, state)
			}
			time.Sleep(time.Millisecond)
		}
	}
	for name, finish := range map[string]func(e *env, id string){
		"tick":  func(e *env, _ string) { e.m.Tick(context.Background(), false) },
		"pause": func(e *env, id string) { e.mustPause(id) },
		"resume": func(e *env, id string) {
			if entry, err := e.resumeCmd(id); err != nil || entry.GetState() != stateRunning {
				e.t.Fatalf("resume = %v, %v", entry, err)
			}
			e.mustPause(id)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, id, saveErr := setup(t)
			_, err := e.pauseCmd(id)
			requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE)
			requireKept(e, id, stateRunning)
			_, err = e.pauseCmd(id)
			requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE)
			requireKept(e, id, stateRunning)
			saveErr.Store(nil)
			finish(e, id)
			waitState(t, e.m, id, statePaused)
			if entry, err := e.resumeCmd(id); err != nil || entry.GetState() != stateRunning {
				t.Fatalf("resume = %v, %v", entry, err)
			}
		})
	}
	for name, lost := range map[string]error{"lost state": errors.New("the state is gone"), "unknown state": vmruntime.ErrStateUncertain} {
		t.Run(name, func(t *testing.T) {
			e, id, saveErr := setup(t)
			_, err := e.pauseCmd(id)
			requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE)
			requireKept(e, id, stateRunning)
			saveErr.Store(&lost)
			e.m.Tick(context.Background(), false)
			e.requireEnded(id, stateFailed, reasonLost)
		})
	}
	t.Run("undone resume", func(t *testing.T) {
		e, id, saveErr := setup(t)
		saveErr.Store(nil)
		e.mustPause(id)
		saveErr.Store(&vmruntime.ErrSaveUnfinished)
		repair := breakFile(t, e.st.Path(store.AgentFile))
		if _, err := e.resumeCmd(id); err == nil {
			t.Fatal("the resume succeeded without a revision")
		}
		repair()
		requireKept(e, id, statePaused)
		for _, command := range []func(string) (*ownsandv1.SandboxStateEntry, error){e.pauseCmd, e.resumeCmd} {
			_, err := command(id)
			requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE)
			requireKept(e, id, statePaused)
		}
		saveErr.Store(nil)
		if entry, err := e.resumeCmd(id); err != nil || entry.GetState() != stateRunning {
			t.Fatalf("resume = %v, %v", entry, err)
		}
	})
}

// The device limits count a paused sandbox with a saved state by its disk and
// its memory state only, and a resume needs free vCPUs and memory again.
func TestSavedPauseReleasesItsAllocation(t *testing.T) {
	t.Parallel()
	e, rt := newSavingEnv(t)
	create := func(vcpus int32, memory int64) (string, error) {
		cmd := e.createCmd(1, time.Hour, 2*time.Hour)
		cmd.Resources = &ownsandv1.Resources{VcpuCount: vcpus, MemoryMib: memory, DiskGib: 1}
		cmd.Limits = &ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 4096, DiskGib: 10, VcpuOvercommitPercent: 100}
		_, err := e.m.Create(context.Background(), cmd)
		return cmd.GetSandboxId(), err
	}
	e.m.SetLimits(&ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 4096, DiskGib: 10, VcpuOvercommitPercent: 100})
	first, err := create(4, 3000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := create(1, 512); err == nil {
		t.Fatal("a running sandbox released its vCPUs")
	}
	e.mustPause(first)
	e.m.mu.Lock()
	if a := e.m.allocationsLocked(); len(a) != 1 || a[0].VCPUCount != 0 || a[0].MemoryMiB != 0 || a[0].DiskGiB != 4 {
		t.Errorf("allocation of the paused sandbox = %+v, want 4 GiB of disk only", a)
	}
	e.m.mu.Unlock()
	second, err := create(2, 2048)
	if err != nil {
		t.Fatalf("create next to a paused sandbox: %v", err)
	}
	entry, err := e.resumeCmd(first)
	requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED)
	if entry.GetState() != statePaused || rt.restores.Load() != 0 {
		t.Fatalf("refused resume = %v, %d restores", entry, rt.restores.Load())
	}
	e.mustPause(second)
	// A create during the restore finds the vCPUs taken.
	rt.onRestore = func(context.Context) error {
		if _, err := create(1, 512); err == nil {
			t.Error("a create used the vCPUs of a sandbox that is being restored")
		}
		return nil
	}
	if _, err := e.resumeCmd(first); err != nil {
		t.Fatal(err)
	}
}

func TestMemoryStateGiBRoundsUp(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind config.RuntimeKind
		mib  int64
		want int64
	}{
		{config.RuntimeKindFirecracker, 1, 1}, {config.RuntimeKindFirecracker, 1024, 1}, {config.RuntimeKindFirecracker, 1025, 2},
		{config.RuntimeKindHyperV, 1023, 1}, {config.RuntimeKindHyperV, 2047, 2}, {config.RuntimeKindHyperV, 2049, 3},
	} {
		if got := memoryStateGiB(tc.kind, tc.mib); got != tc.want {
			t.Errorf("memoryStateGiB(%v, %d) = %d, want %d", tc.kind, tc.mib, got, tc.want)
		}
	}
}

func TestSavedPauseDoesNotBlockUpdates(t *testing.T) {
	t.Parallel()
	e, rt := newSavingEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	if !e.m.Busy() {
		t.Fatal("a running sandbox is not busy")
	}
	rt.onSave = func(context.Context) error {
		if !e.m.Busy() {
			t.Error("the agent is idle during a save")
		}
		return nil
	}
	e.mustPause(id)
	if e.m.Busy() {
		t.Fatal("a paused sandbox with a saved state blocks an update")
	}
	gate := &resumeGate{}
	e.m.SetCreateGate(gate)
	gate.err = cmdErr(ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "installing")
	_, err := e.resumeCmd(id)
	requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE)
	if s, _ := e.m.State(id); s != statePaused || rt.restores.Load() != 0 {
		t.Fatalf("state = %v after a resume during an installation", s)
	}
	gate.err = nil
	rt.onRestore = func(context.Context) error {
		if gate.held != 1 || !e.m.Busy() {
			t.Errorf("held = %d, busy = %v during a restore", gate.held, e.m.Busy())
		}
		return nil
	}
	if _, err := e.resumeCmd(id); err != nil || gate.held != 0 {
		t.Fatalf("resume: %v, held = %d", err, gate.held)
	}
}

type resumeGate struct {
	err       error
	held      int
	onRelease func()
}

func (g *resumeGate) BeginCreate() (func(), error) { return func() {}, nil }
func (g *resumeGate) BeginStateTransfer() (func(), error) {
	if g.err != nil {
		return nil, g.err
	}
	g.held++
	return func() {
		if g.onRelease != nil {
			g.onRelease()
		}
		g.held--
	}, nil
}

func TestSnapshotOfSavedPause(t *testing.T) {
	t.Parallel()
	e, rt := newSavingEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.mustPause(id)
	snapshotID, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	snap, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapshotID, SandboxId: id})
	if err != nil || snap.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("snapshot = %v, %v", snap, err)
	}
	if rt.savedSnapshots.Load() != 1 || rt.snapshotCallCount() != 0 {
		t.Fatalf("saved snapshots = %d, VM snapshots = %d", rt.savedSnapshots.Load(), rt.snapshotCallCount())
	}
	if s, _ := e.m.State(id); s != statePaused {
		t.Fatalf("source state = %v", s)
	}
	if _, err := e.resumeCmd(id); err != nil {
		t.Fatalf("resume after the snapshot: %v", err)
	}
}

// A capture of a saved state holds the update reservation until its snapshot is
// published or cleaned up, because the paused sandbox does not block an update.
func TestSnapshotOfSavedPauseExcludesUpdates(t *testing.T) {
	t.Parallel()
	e, rt := newSavingEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	gate := &resumeGate{}
	e.m.SetCreateGate(gate)
	snapshot := func() error {
		t.Helper()
		snapshotID, err := uuidv7.NewString()
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapshotID, SandboxId: id})
		return err
	}
	// The running source makes the agent busy, so its capture needs no reservation.
	gate.err = cmdErr(ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "installing")
	if err := snapshot(); err != nil {
		t.Fatalf("snapshot of the running sandbox: %v", err)
	}
	e.mustPause(id)
	requireCode(t, snapshot(), ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE)
	if n := rt.savedSnapshots.Load(); n != 0 {
		t.Fatalf("%d captures ran during an installation", n)
	}
	gate.err = nil
	for _, captureErr := range []error{nil, errors.New("disk full")} {
		rt.onSnapshot = func() error {
			if gate.held != 1 {
				t.Errorf("held = %d during the capture, want 1", gate.held)
			}
			return captureErr
		}
		gate.onRelease = func() {
			// The snapshots of the running and of the paused sandbox. The failed
			// capture is cleaned up.
			if dirs, err := os.ReadDir(e.st.Path(store.SnapshotsDir)); err != nil || len(dirs) != 2 {
				t.Errorf("snapshots at the release = %v, %v, want 2", dirs, err)
			}
		}
		if err := snapshot(); (err == nil) != (captureErr == nil) {
			t.Fatalf("snapshot = %v, want the capture error %v", err, captureErr)
		}
		if gate.held != 0 {
			t.Fatalf("held = %d after the capture", gate.held)
		}
	}
}

// When the revision of a finished move cannot be saved, the manager moves the
// sandbox back, so that the record stays right.
func TestFailedRevisionUndoesTheMove(t *testing.T) {
	t.Parallel()
	e, rt := newSavingEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	repair := breakFile(t, e.st.Path(store.AgentFile))
	if _, err := e.pauseCmd(id); err == nil {
		t.Fatal("the pause succeeded without a revision")
	}
	repair()
	if s, _ := e.m.State(id); s != stateRunning || !e.m.WithRunning(id, func() {}) || rt.restores.Load() != 1 {
		t.Fatalf("state = %v, restores = %d after the undone pause", s, rt.restores.Load())
	}
	e.mustPause(id)
	repair = breakFile(t, e.st.Path(store.AgentFile))
	if _, err := e.resumeCmd(id); err == nil {
		t.Fatal("the resume succeeded without a revision")
	}
	repair()
	if s, _ := e.m.State(id); s != statePaused {
		t.Fatalf("state = %v after the undone resume", s)
	}
	e.restart()
	if entry, err := e.resumeCmd(id); err != nil || entry.GetState() != stateRunning {
		t.Fatalf("resume = %v, %v", entry, err)
	}
}

// A memory state without a live record does not stay on the disk.
func TestRestartRemovesStaleMemoryState(t *testing.T) {
	t.Parallel()
	e, _ := newSavingEnv(t)
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	dir := e.memoryStateDir(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	e.restart()
	if _, err := os.Stat(filepath.Dir(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale memory state: %v", err)
	}
}

func TestSavedMacOSGuestsRetainSlotsAndReleaseCompute(t *testing.T) {
	t.Parallel()
	e, _ := newSavingEnv(t)
	create := func(os ownsandv1.GuestOs) (string, error) {
		cmd := e.createCmd(1, time.Hour, time.Hour)
		cmd.GuestOs = os
		cmd.Limits = &ownsandv1.DeviceLimits{VcpuCount: 2, MemoryMib: 1024, DiskGib: 10, VcpuOvercommitPercent: 100}
		_, err := e.m.Create(t.Context(), cmd)
		return cmd.SandboxId, err
	}
	var ids []string
	for range 2 {
		id, err := create(ownsandv1.GuestOs_GUEST_OS_MACOS)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		e.mustPause(id)
	}
	_, err := create(ownsandv1.GuestOs_GUEST_OS_MACOS)
	requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED)
	linux, err := create(ownsandv1.GuestOs_GUEST_OS_LINUX)
	if err != nil {
		t.Fatal(err)
	}
	e.mustPause(linux)
	for _, id := range ids {
		if entry, err := e.resumeCmd(id); err != nil || entry.GetState() != stateRunning {
			t.Fatalf("resume macOS guest = %v, %v", entry, err)
		}
	}
}
