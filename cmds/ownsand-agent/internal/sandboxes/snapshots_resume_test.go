// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"google.golang.org/protobuf/proto"
)

// lockedBuffer is a log sink that the manager and the test goroutine share.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// requireSnapshotFailedClean checks that a failed capture left no snapshot.
func requireSnapshotFailedClean(t *testing.T, e *env, snapID string, entry *ownsandv1.SnapshotStateEntry, err error) {
	t.Helper()
	var ce *CommandError
	if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL || entry != nil {
		t.Fatalf("snapshot %v %v, want an INTERNAL error and no entry", entry, err)
	}
	requireNoSnapshot(t, e, snapID)
}

// requireSnapshotFailedLog checks the "snapshot failed" record in the text
// log: its error attribute must lead with the capture error. The manager joins
// a later resume error after the capture error, so the resume error may follow
// as a secondary cause but must not come first.
func requireSnapshotFailedLog(t *testing.T, logText, wantCause, secondaryCause string) {
	t.Helper()
	var failed []string
	for _, line := range strings.Split(logText, "\n") {
		if strings.Contains(line, `msg="snapshot failed"`) {
			failed = append(failed, line)
		}
	}
	if len(failed) != 1 {
		t.Fatalf("%d snapshot failed log records, want 1; log:\n%s", len(failed), logText)
	}
	_, errAttr, ok := strings.Cut(failed[0], " error=")
	if !ok {
		t.Fatalf("snapshot failed record %q has no error attribute", failed[0])
	}
	errAttr = strings.TrimPrefix(errAttr, `"`)
	if !strings.HasPrefix(errAttr, wantCause) {
		t.Errorf("snapshot failed error %q does not lead with the capture error %q", errAttr, wantCause)
	}
	if i := strings.Index(errAttr, secondaryCause); i >= 0 && i < len(wantCause) {
		t.Errorf("snapshot failed error %q names the resume error %q as the primary cause", errAttr, secondaryCause)
	}
}

func requireNoSnapshot(t *testing.T, e *env, snapID string) {
	t.Helper()
	if e.m.HasSnapshot(snapID) {
		t.Fatal("failed snapshot is known to the manager")
	}
	if got := e.m.StateReport(2, nil).GetSnapshots(); len(got) != 0 {
		t.Fatalf("state report holds %v after a failed capture", got)
	}
	dir, derr := e.st.SnapshotDir(snapID)
	if derr != nil {
		t.Fatal(derr)
	}
	if _, serr := os.Stat(dir); !os.IsNotExist(serr) {
		t.Fatalf("snapshot directory %s remains: %v", dir, serr)
	}
}

func (e *env) sandboxState(id string) ownsandv1.SandboxState {
	e.t.Helper()
	s, ok := e.m.State(id)
	if !ok {
		e.t.Fatalf("sandbox %s unknown", id)
	}
	return s
}

func (e *env) resumeCalls() int {
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	return e.rt.resumeCalls
}

// requireResumeReachesRuntime sends one explicit resume and checks that it
// reaches the runtime and records RUNNING.
func requireResumeReachesRuntime(t *testing.T, e *env, id string) {
	t.Helper()
	before := e.resumeCalls()
	en, err := e.m.Resume(context.Background(), &ownsandv1.ResumeSandboxCommand{SandboxId: id})
	if err != nil || en.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("resume %v %v, want RUNNING", en, err)
	}
	if got := e.resumeCalls(); got != before+1 {
		t.Fatalf("%d runtime Resume calls, want %d: the explicit resume did not reach the runtime", got, before+1)
	}
	e.rt.mu.Lock()
	paused := e.rt.paused[id]
	e.rt.mu.Unlock()
	if paused {
		t.Fatal("the VM is still paused after the explicit resume")
	}
}

// TestSnapshotResumeFailureRecordsSourcePaused checks that a snapshot whose
// runtime paused the running source and could not resume it fails, publishes
// no capture, publishes the source as PAUSED with a newer revision, and that
// one explicit resume then reaches the runtime. The fake runtime runs the
// capture through the shared vmruntime.SnapshotWithPause helper, like the
// macOS and Hyper-V runtimes.
func TestSnapshotResumeFailureRecordsSourcePaused(t *testing.T) {
	e := newEnv(t)
	e.rt.snapshotViaHelper = true
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	before := e.out.lastEntry(id)
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: before.GetRevision()})
	snapID, _ := uuidv7.NewString()

	e.rt.mu.Lock()
	e.rt.resumeErr = errors.New("hcs: resume rejected")
	e.rt.mu.Unlock()
	entry, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
	requireSnapshotFailedClean(t, e, snapID, entry, err)
	if got := e.sandboxState(id); got != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("source state %v, want PAUSED", got)
	}
	last := e.out.lastEntry(id)
	if last.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED || last.GetRevision().GetCounter() <= before.GetRevision().GetCounter() {
		t.Fatalf("published %v, want PAUSED with a revision newer than %d", last, before.GetRevision().GetCounter())
	}
	if got := e.m.StateReport(2, nil).GetSandboxes()[0].GetState(); got != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("state report %v, want PAUSED", got)
	}

	// The runtime accepts a resume again; one explicit resume reaches it.
	e.rt.mu.Lock()
	e.rt.resumeErr = nil
	e.rt.mu.Unlock()
	requireResumeReachesRuntime(t, e, id)
}

// TestSnapshotCaptureAndResumeFailureRecordsSourcePaused checks that a
// capture error stays the command result while the paused source is still
// recorded, and that the manager log names the capture error as the cause of
// the failure and not the later resume error.
func TestSnapshotCaptureAndResumeFailureRecordsSourcePaused(t *testing.T) {
	logs := &lockedBuffer{}
	e := newEnvWithLogger(t, slog.New(slog.NewTextHandler(logs, nil)))
	e.rt.snapshotViaHelper = true
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	snapID, _ := uuidv7.NewString()
	e.rt.mu.Lock()
	e.rt.snapshotErr = errors.New("disk copy failed")
	e.rt.resumeErr = errors.New("hcs: resume rejected")
	e.rt.mu.Unlock()
	entry, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
	requireSnapshotFailedClean(t, e, snapID, entry, err)
	if got := e.sandboxState(id); got != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("source state %v, want PAUSED", got)
	}
	requireSnapshotFailedLog(t, logs.String(), "disk copy failed", "hcs: resume rejected")
	e.rt.mu.Lock()
	e.rt.resumeErr = nil
	e.rt.mu.Unlock()
	requireResumeReachesRuntime(t, e, id)
}

// TestSnapshotUncertainTransitionBypassesRecordedStateShortcut checks the
// outcome that vmruntime.SnapshotWithPause derives from a pause or resume
// error that wraps vmruntime.ErrStateUncertain, like the Hyper-V runtime
// returns after an HCS wait timeout. The manager must refuse another
// capture and must send the next resume to the runtime, although the
// recorded state already equals the requested state.
func TestSnapshotUncertainTransitionBypassesRecordedStateShortcut(t *testing.T) {
	t.Parallel()
	uncertain := fmt.Errorf("%w after a wait timeout", vmruntime.ErrStateUncertain)
	for _, tc := range []struct {
		name      string
		inject    func(rt *fakeRuntime)
		clear     func(rt *fakeRuntime)
		wantState ownsandv1.SandboxState
	}{
		{
			name:      "pause",
			inject:    func(rt *fakeRuntime) { rt.pauseErr = uncertain },
			clear:     func(rt *fakeRuntime) { rt.pauseErr = nil },
			wantState: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING,
		},
		{
			name:      "resume",
			inject:    func(rt *fakeRuntime) { rt.resumeErr = uncertain },
			clear:     func(rt *fakeRuntime) { rt.resumeErr = nil },
			wantState: ownsandv1.SandboxState_SANDBOX_STATE_PAUSED,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.rt.snapshotViaHelper = true
			id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
			e.rt.mu.Lock()
			tc.inject(e.rt)
			e.rt.mu.Unlock()

			snapID, _ := uuidv7.NewString()
			entry, err := e.m.CreateSnapshot(t.Context(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
			requireSnapshotFailedClean(t, e, snapID, entry, err)
			if got := e.sandboxState(id); got != tc.wantState {
				t.Fatalf("source state %v, want %v", got, tc.wantState)
			}

			// The unconfirmed state blocks another capture before it starts.
			nextID, _ := uuidv7.NewString()
			calls := e.rt.snapshotCallCount()
			entry, err = e.m.CreateSnapshot(t.Context(), &ownsandv1.CreateSnapshotCommand{SnapshotId: nextID, SandboxId: id})
			var ce *CommandError
			if entry != nil || !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE || e.rt.snapshotCallCount() != calls {
				t.Fatalf("second snapshot = %v, %v, want UNAVAILABLE before capture", entry, err)
			}

			// A resume reaches the runtime even for the RUNNING record.
			e.rt.mu.Lock()
			tc.clear(e.rt)
			e.rt.mu.Unlock()
			requireResumeReachesRuntime(t, e, id)
		})
	}
}

// terminalSourceBound bounds each wait of the terminal-source fixture. The
// fixture must fail inside it, and not at the package timeout, when the
// capture never starts or the command lock is never released.
const terminalSourceBound = 10 * time.Second

// driveTerminalSource ends the source VM once the capture started and then
// lets the capture finish. It waits for started, the bound and testDone, so a
// capture that never starts cannot leave it blocked. It always closes release
// when it returns, so a fake capture that already started cannot stay blocked.
// The returned channel receives the outcome once and is closed when the
// helper has returned, so a later receive joins the helper.
func driveTerminalSource(started <-chan struct{}, source *fakeVM, release chan<- struct{}, bound time.Duration, testDone <-chan struct{}) <-chan error {
	result := make(chan error, 1)
	go func() {
		defer close(result)
		defer close(release)
		timer := time.NewTimer(bound)
		defer timer.Stop()
		select {
		case <-started:
			source.stop()
			result <- nil
		case <-timer.C:
			result <- fmt.Errorf("snapshot capture did not start within %v", bound)
		case <-testDone:
			result <- errors.New("test ended before the snapshot capture started")
		}
	}()
	return result
}

// awaitSandboxStateWithin waits for the sandbox state and explains a miss
// by the command lock, which is what keeps the exit watcher from ending the
// sandbox after the snapshot command returned.
func awaitSandboxStateWithin(m *Manager, id string, want ownsandv1.SandboxState, bound time.Duration) error {
	err := pollSandboxStateWithin(func() ownsandv1.SandboxState {
		state, _ := m.State(id)
		return state
	}, want, bound)
	if err != nil {
		return fmt.Errorf("sandbox %s did not reach %v within %v after the snapshot command returned (%w): the sandbox command lock was probably not released", id, want, bound, err)
	}
	return nil
}

func TestSnapshotTerminalSourceReleasesCommandLock(t *testing.T) {
	e := newEnv(t)
	e.closeBound = terminalSourceBound
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	snapID, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}

	started, release := make(chan struct{}), make(chan struct{})
	e.rt.snapStarted, e.rt.snapBlock = started, release
	e.rt.snapshotErr = errors.New("resume after snapshot: VM reached a terminal state")
	source := e.vm(id)
	testDone := make(chan struct{})
	driven := driveTerminalSource(started, source, release, terminalSourceBound, testDone)
	// Runs before the manager Close of newEnv: it releases the fake VM and
	// joins the helper with bounded waits, without the command lock under test.
	t.Cleanup(func() {
		close(testDone)
		source.stop()
		select {
		case <-driven:
		case <-time.After(terminalSourceBound):
			t.Errorf("terminal-source helper did not finish within %v", terminalSourceBound)
		}
	})

	entry, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
	if drivenErr := <-driven; drivenErr != nil {
		t.Fatal(drivenErr)
	}
	requireSnapshotFailedClean(t, e, snapID, entry, err)
	if err := awaitSandboxStateWithin(e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_FAILED, terminalSourceBound); err != nil {
		t.Fatal(err)
	}
	if reason := endReason(e.m, id); reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatalf("source end reason %v, want LOST_ON_DEVICE", reason)
	}
}

// TestTerminalSourceFixtureFailsWithinBound is the negative check of the
// terminal-source fixture: with a capture that never starts, a test that ends
// first, or a command lock that is never released, the fixture reports a clear
// failure within its bound and not at the package timeout.
func TestTerminalSourceFixtureFailsWithinBound(t *testing.T) {
	t.Run("capture never starts", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const bound = time.Minute
			start := time.Now()
			release := make(chan struct{})
			// A capture that never starts leaves started open.
			driven := driveTerminalSource(make(chan struct{}), &fakeVM{exited: make(chan struct{})}, release, bound, make(chan struct{}))
			err := <-driven
			if err == nil || !strings.Contains(err.Error(), "did not start within 1m0s") {
				t.Fatalf("outcome %v, want a capture-did-not-start error", err)
			}
			if elapsed := time.Since(start); elapsed != bound {
				t.Fatalf("helper failed after %v, want the %v bound", elapsed, bound)
			}
			synctest.Wait()
			select {
			case <-release:
			default:
				t.Fatal("helper returned without closing release")
			}
		})
	})

	t.Run("test ends before capture starts", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			testDone := make(chan struct{})
			release := make(chan struct{})
			driven := driveTerminalSource(make(chan struct{}), &fakeVM{exited: make(chan struct{})}, release, time.Hour, testDone)
			close(testDone)
			if err := <-driven; err == nil || !strings.Contains(err.Error(), "test ended") {
				t.Fatalf("outcome %v, want a test-ended error", err)
			}
			synctest.Wait()
			select {
			case <-release:
			default:
				t.Fatal("helper returned without closing release")
			}
		})
	})

	t.Run("command lock never released", func(t *testing.T) {
		const bound = 200 * time.Millisecond
		e := newEnv(t)
		id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
		e.m.mu.Lock()
		sb := e.m.sandboxes[id]
		e.m.mu.Unlock()
		// Hold the sandbox command lock like a regression that skips the
		// unlock after a snapshot command. The exit watcher blocks on it.
		sb.cmdMu.Lock()
		unlocked := false
		unlock := func() {
			if !unlocked {
				unlocked = true
				sb.cmdMu.Unlock()
			}
		}
		t.Cleanup(unlock)
		// Close waits for the watcher only after the watcher joined the
		// background work of the manager. The unchanged sandbox state does not
		// show that, so observe the admission itself.
		admitted := make(chan struct{})
		e.m.afterExitWatcherAdmitted = func() { close(admitted) }
		e.stopVM(id)
		select {
		case <-admitted:
		case <-time.After(terminalSourceBound):
			t.Fatalf("the exit watcher was not admitted within %v", terminalSourceBound)
		}

		start := time.Now()
		err := awaitSandboxStateWithin(e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_FAILED, bound)
		if err == nil || !strings.Contains(err.Error(), "command lock was probably not released") {
			t.Fatalf("await = %v, want a command-lock error", err)
		}
		if elapsed := time.Since(start); elapsed > bound+terminalSourceBound {
			t.Fatalf("await took %v, want about %v", elapsed, bound)
		}

		// The exit watcher is still blocked on the lock, so Close does not
		// return. The bounded close reports it instead of waiting forever.
		start = time.Now()
		err = closeWithin(e.m, bound)
		if err == nil || !strings.Contains(err.Error(), "never released") {
			t.Fatalf("closeWithin = %v, want a blocked-Close error", err)
		}
		if elapsed := time.Since(start); elapsed > bound+terminalSourceBound {
			t.Fatalf("closeWithin took %v, want about %v", elapsed, bound)
		}

		// With the lock released the same Close finishes.
		unlock()
		if err := closeWithin(e.m, terminalSourceBound); err != nil {
			t.Fatalf("closeWithin after unlock: %v", err)
		}
	})
}

// TestSnapshotExitedSourceWithStalePausedOutcomeIsNotRecordedPaused checks
// that a runtime outcome of PAUSED does not publish a PAUSED revision once
// the source VM exited during the capture. The exit watcher waits for the
// command lock, so the manager still sees a RUNNING record when the snapshot
// returns; the end reason must stay the one of the original record.
func TestSnapshotExitedSourceWithStalePausedOutcomeIsNotRecordedPaused(t *testing.T) {
	for _, tc := range []struct {
		name      string
		advance   time.Duration
		wantState ownsandv1.SandboxState
		want      ownsandv1.SandboxEndReason
	}{
		{"idle deadline passed", 11 * time.Minute, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED},
		{"both deadlines in the future", 0, ownsandv1.SandboxState_SANDBOX_STATE_FAILED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
			snapID, err := uuidv7.NewString()
			if err != nil {
				t.Fatal(err)
			}
			before := e.out.lastEntry(id)
			started, release := make(chan struct{}), make(chan struct{})
			e.rt.mu.Lock()
			e.rt.snapStarted, e.rt.snapBlock = started, release
			e.rt.snapshotErr = errors.New("resume after snapshot: VM reached a terminal state")
			e.rt.snapshotSourceState = ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
			e.rt.mu.Unlock()
			source := e.vm(id)
			go func() {
				<-started
				e.clk.Advance(tc.advance)
				source.stop()
				close(release)
			}()

			entry, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
			requireSnapshotFailedClean(t, e, snapID, entry, err)
			waitState(t, e.m, id, tc.wantState)
			if reason := endReason(e.m, id); reason != tc.want {
				t.Fatalf("source end reason %v, want %v", reason, tc.want)
			}
			for _, state := range e.out.states(id) {
				if state == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
					t.Fatalf("outbox history %v holds a PAUSED update for an exited source", e.out.states(id))
				}
			}
			if last := e.out.lastEntry(id); last.GetRevision().GetCounter() < before.GetRevision().GetCounter() {
				t.Fatalf("last update %v is older than %v", last, before)
			}
		})
	}
}

// TestSnapshotRuntimeReportedPausedSourceIsRecorded checks the outcome that a
// runtime returns directly with its error, like the Firecracker runtime.
func TestSnapshotRuntimeReportedPausedSourceIsRecorded(t *testing.T) {
	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	snapID, _ := uuidv7.NewString()
	e.rt.mu.Lock()
	e.rt.snapshotErr = errors.New("fcrt: resume after snapshot: rejected")
	e.rt.snapshotSourceState = ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
	e.rt.paused[id] = true
	e.rt.mu.Unlock()
	entry, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
	requireSnapshotFailedClean(t, e, snapID, entry, err)
	if got := e.sandboxState(id); got != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("source state %v, want PAUSED", got)
	}
	requireResumeReachesRuntime(t, e, id)
}

func TestSnapshotRequiresConfirmedSourceState(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		reported    ownsandv1.SandboxState
		actualPause bool
	}{
		{"lost pause reply", ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED, true},
		{"lost resume reply", ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			running := e.create(10*time.Minute, 2*time.Hour)
			id := running.GetSandboxId()
			e.rt.mu.Lock()
			e.rt.snapshotErr = errors.New("injected snapshot failure")
			e.rt.snapshotSourceUncertain = true
			e.rt.snapshotSourceState = tc.reported
			e.rt.paused[id] = tc.actualPause
			e.rt.mu.Unlock()

			snapID, _ := uuidv7.NewString()
			entry, err := e.m.CreateSnapshot(t.Context(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
			requireSnapshotFailedClean(t, e, snapID, entry, err)
			source := e.m.StateEntry(id)
			if tc.reported == ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED {
				if !proto.Equal(source, running) {
					t.Fatalf("source = %v, want unchanged running record %v", source, running)
				}
			} else if source.GetState() != tc.reported || source.GetRevision().GetCounter() <= running.GetRevision().GetCounter() {
				t.Fatalf("source = %v, want a newer paused record", source)
			}
			if fenced, known := e.m.PauseResumeFenceEntry(id); fenced != nil || !known {
				t.Fatalf("pause/resume fence = %v, known = %v, want no confirmed entry", fenced, known)
			}

			nextID, _ := uuidv7.NewString()
			next := &ownsandv1.CreateSnapshotCommand{SnapshotId: nextID, SandboxId: id}
			entry, err = e.m.CreateSnapshot(t.Context(), next)
			var ce *CommandError
			if entry != nil || !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE || e.rt.snapshotCallCount() != 1 {
				t.Fatalf("second snapshot = %v, %v, want UNAVAILABLE before capture", entry, err)
			}
			requireNoSnapshot(t, e, nextID)

			requireResumeReachesRuntime(t, e, id)
			e.rt.mu.Lock()
			e.rt.snapshotErr = nil
			e.rt.mu.Unlock()
			entry, err = e.m.CreateSnapshot(t.Context(), next)
			if err != nil || entry.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY || e.rt.snapshotCallCount() != 2 {
				t.Fatalf("snapshot after confirmation = %v, %v, want READY", entry, err)
			}
		})
	}
}

func TestSnapshotCanceledWithPausedSourceIsRecorded(t *testing.T) {
	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	snapID, _ := uuidv7.NewString()
	e.rt.mu.Lock()
	e.rt.snapshotErr = context.Canceled
	e.rt.snapshotSourceState = ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
	e.rt.paused[id] = true
	e.rt.mu.Unlock()

	started, release := make(chan struct{}), make(chan struct{})
	e.rt.snapStarted, e.rt.snapBlock = started, release
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(release)
		select {
		case <-started:
			cancel()
		case <-ctx.Done():
		}
	}()
	defer func() {
		cancel()
		<-done
	}()

	entry, err := e.m.CreateSnapshot(ctx, &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
	var ce *CommandError
	if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED || entry != nil {
		t.Fatalf("snapshot %v %v, want ABORTED and no entry", entry, err)
	}
	requireNoSnapshot(t, e, snapID)
	report := e.m.StateReport(2, nil).GetSandboxes()
	if len(report) != 1 || report[0].GetSandboxId() != id || report[0].GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("state report %v, want source %s PAUSED", report, id)
	}
	requireResumeReachesRuntime(t, e, id)
}

// TestSnapshotErrorsThatKeepTheSourceState checks the cases in which the
// source record does not change.
func TestSnapshotErrorsThatKeepTheSourceState(t *testing.T) {
	t.Run("ordinary error with unspecified outcome", func(t *testing.T) {
		e := newEnv(t)
		id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
		snapID, _ := uuidv7.NewString()
		before := e.out.lastEntry(id)
		e.rt.mu.Lock()
		e.rt.snapshotErr = errors.New("disk copy failed")
		e.rt.mu.Unlock()
		entry, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
		requireSnapshotFailedClean(t, e, snapID, entry, err)
		if got := e.sandboxState(id); got != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			t.Fatalf("source state %v, want RUNNING", got)
		}
		if last := e.out.lastEntry(id); last != before {
			t.Fatalf("a state update %v was published, want none", last)
		}
	})
	t.Run("capture error with successful resume", func(t *testing.T) {
		e := newEnv(t)
		e.rt.snapshotViaHelper = true
		id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
		snapID, _ := uuidv7.NewString()
		e.rt.mu.Lock()
		e.rt.snapshotErr = errors.New("disk copy failed")
		e.rt.mu.Unlock()
		entry, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
		requireSnapshotFailedClean(t, e, snapID, entry, err)
		if got := e.sandboxState(id); got != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			t.Fatalf("source state %v, want RUNNING", got)
		}
	})
	t.Run("successful snapshot", func(t *testing.T) {
		e := newEnv(t)
		e.rt.snapshotViaHelper = true
		id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
		snapID, _ := uuidv7.NewString()
		en, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
		if err != nil || en.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
			t.Fatalf("snapshot %v %v", en, err)
		}
		if got := e.sandboxState(id); got != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			t.Fatalf("source state %v, want RUNNING", got)
		}
	})
	t.Run("already paused source is not resumed", func(t *testing.T) {
		e := newEnv(t)
		e.rt.snapshotViaHelper = true
		id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
		if _, err := e.m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil {
			t.Fatal(err)
		}
		// A resume of this fake would fail; the capture must not call it.
		e.rt.mu.Lock()
		e.rt.resumeErr = errors.New("must not run")
		e.rt.snapshotErr = errors.New("disk copy failed")
		e.rt.mu.Unlock()
		snapID, _ := uuidv7.NewString()
		entry, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
		requireSnapshotFailedClean(t, e, snapID, entry, err)
		if got := e.sandboxState(id); got != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
			t.Fatalf("source state %v, want PAUSED", got)
		}
		if got := e.resumeCalls(); got != 0 {
			t.Fatalf("%d runtime Resume calls for a source that was already paused", got)
		}
		e.rt.mu.Lock()
		e.rt.snapshotErr = nil
		e.rt.mu.Unlock()
		snapID, _ = uuidv7.NewString()
		en, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
		if err != nil || en.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
			t.Fatalf("snapshot of the paused source %v %v", en, err)
		}
		if got := e.sandboxState(id); got != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED || e.resumeCalls() != 0 {
			t.Fatalf("source state %v after %d resumes, want PAUSED and none", got, e.resumeCalls())
		}
	})
}

func TestSnapshotPausedSourceRecovery(t *testing.T) {
	for _, fault := range []string{"revision", "record"} {
		for _, recovery := range []string{"tick", "resume", "exit", "max TTL"} {
			t.Run(fault+"/"+recovery, func(t *testing.T) {
				logs := &lockedBuffer{}
				e := newEnvWithLogger(t, slog.New(slog.NewJSONHandler(logs, nil)))
				e.rt.snapshotViaHelper = true
				running := e.create(10*time.Minute, 2*time.Hour)
				id := running.GetSandboxId()
				e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: running.GetRevision()})
				n := e.out.count()
				snapID, _ := uuidv7.NewString()

				var restore func()
				if fault == "revision" {
					restore = failRevisions(t, e.st)
				} else {
					blockRecord(t, e.st, id)
					restore = func() { unblockRecord(t, e.st, id) }
				}
				e.rt.resumeErr = errors.New("resume rejected")
				entry, err := e.m.CreateSnapshot(t.Context(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
				requireSnapshotFailedClean(t, e, snapID, entry, err)
				if !strings.Contains(logs.String(), "could not be recorded as paused") || !strings.Contains(logs.String(), id) {
					t.Fatalf("missing sandbox pause storage failure in log:\n%s", logs.String())
				}
				e.m.Tick(t.Context(), true)
				report := e.m.StateReport(3, nil).GetSandboxes()
				if e.out.count() != n || len(report) != 1 || !proto.Equal(report[0], running) {
					t.Fatalf("pause surfaced before persistence: report %v, %d new updates", report, e.out.count()-n)
				}
				// The saved RUNNING record is stale while the pause waits for
				// storage, so the fence must not confirm it.
				if fenced, known := e.m.PauseResumeFenceEntry(id); fenced != nil || !known {
					t.Fatalf("pause/resume fence = %v, known = %v during pending pause, want no confirmed entry", fenced, known)
				}
				if fenced, known := e.m.PauseResumeFenceEntry("unknown-sandbox"); fenced != nil || known {
					t.Fatalf("pause/resume fence for unknown sandbox = %v, known = %v, want nil and false", fenced, known)
				}
				before := e.resumeCalls()
				_, err = e.m.Resume(t.Context(), &ownsandv1.ResumeSandboxCommand{SandboxId: id})
				requireInternal(t, err)
				if e.resumeCalls() != before {
					t.Fatal("resume reached the runtime while pause persistence was failing")
				}

				// The idle deadline passes during the storage fault. The live
				// paused source remains subject to its maximum deadline.
				e.clk.Advance(11 * time.Minute)
				switch recovery {
				case "exit":
					e.stopVM(id)
					// Wait for the failed write before restoring storage. The
					// revision read must close agent.json before removal on
					// Windows. The record write can also sleep between rename
					// retries, so this test needs a real clock.
					deadline := time.Now().Add(5 * time.Second)
					for !strings.Contains(logs.String(), "record lost sandbox failed") {
						if time.Now().After(deadline) {
							t.Fatalf("timed out waiting for the VM exit storage failure:\n%s", logs.String())
						}
						time.Sleep(5 * time.Millisecond)
					}
				case "max TTL":
					e.clk.Advance(2 * time.Hour)
				}
				restore()
				switch recovery {
				case "exit", "max TTL":
					e.tickAndWait()
					want := ownsandv1.SandboxState_SANDBOX_STATE_DELETED
					if recovery == "exit" {
						want = ownsandv1.SandboxState_SANDBOX_STATE_FAILED
					}
					if got := e.sandboxState(id); got != want {
						t.Fatalf("after %s, state %v, want %v", recovery, got, want)
					}
					e.out.mu.Lock()
					defer e.out.mu.Unlock()
					for _, update := range e.out.entries {
						if update.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
							t.Fatalf("published stale PAUSED after %s", recovery)
						}
					}
				case "tick", "resume":
					e.rt.resumeErr = nil
					if recovery == "tick" {
						e.m.Tick(t.Context(), false)
						e.m.Tick(t.Context(), false)
						paused := e.out.lastEntry(id)
						if paused.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED ||
							paused.GetRevision().GetCounter() <= running.GetRevision().GetCounter() ||
							e.out.count() != n+1 || !proto.Equal(e.m.StateEntry(id), paused) {
							t.Fatalf("recovery published %v and %d updates, want one newer PAUSED", paused, e.out.count()-n)
						}
						if rec := persistedRecord(t, e.st, id); rec.State != paused.GetState() || rec.Revision != paused.GetRevision().GetCounter() {
							t.Fatalf("saved record %v does not match PAUSED update %v", rec, paused)
						}
						if fenced, known := e.m.PauseResumeFenceEntry(id); !known || !proto.Equal(fenced, paused) {
							t.Fatalf("pause/resume fence = %v, known = %v after recovery, want saved PAUSED entry %v", fenced, known, paused)
						}
					}
					// Inspect the publication state when the explicit resume
					// reaches the runtime. The hook reads only the outbox and
					// the store, never manager state, because the manager can
					// hold its lock during the runtime call. It is set here,
					// after storage recovered and after the failed snapshot
					// pause, and only the explicit resume reaches it.
					var atRuntime struct {
						calls   int
						count   int
						entry   *ownsandv1.SandboxStateEntry
						persist Record
					}
					e.rt.beforePauseResume = func() {
						atRuntime.calls++
						atRuntime.count = e.out.count()
						atRuntime.entry = e.out.lastEntry(id)
						// Resume runs synchronously on the test goroutine.
						atRuntime.persist = persistedRecord(t, e.st, id)
					}
					requireResumeReachesRuntime(t, e, id)
					e.rt.beforePauseResume = nil
					if atRuntime.calls != 1 {
						t.Fatalf("runtime resume hook ran %d times, want once", atRuntime.calls)
					}
					paused := atRuntime.entry
					if atRuntime.count != n+1 || paused.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED ||
						paused.GetRevision().GetCounter() <= running.GetRevision().GetCounter() {
						t.Fatalf("at runtime resume %d new updates, newest %v, want one PAUSED newer than RUNNING revision %d",
							atRuntime.count-n, paused, running.GetRevision().GetCounter())
					}
					if atRuntime.persist.State != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED ||
						atRuntime.persist.Revision != paused.GetRevision().GetCounter() {
						t.Fatalf("at runtime resume saved record %v does not match PAUSED update %v", atRuntime.persist, paused)
					}
					resumed := e.out.lastEntry(id)
					if e.out.count() != n+2 || resumed.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING ||
						resumed.GetRevision().GetCounter() <= paused.GetRevision().GetCounter() {
						t.Fatalf("resume published %v and %d updates, want PAUSED then a newer RUNNING", resumed, e.out.count()-n)
					}
					if rec := persistedRecord(t, e.st, id); rec.State != resumed.GetState() || rec.Revision != resumed.GetRevision().GetCounter() {
						t.Fatalf("saved record %v does not match RUNNING update %v", rec, resumed)
					}
				}
				requireNoSnapshot(t, e, snapID)
			})
		}
	}
}
