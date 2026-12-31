// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"path/filepath"
	"runtime/pprof"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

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
	t.Parallel()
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
