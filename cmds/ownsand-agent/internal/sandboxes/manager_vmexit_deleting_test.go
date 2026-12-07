// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// lookupVM returns the fake VM of the sandbox. A sandbox that the fake
// inventory does not hold returns an error that names the sandbox ID. The
// lookup holds the runtime lock only for the map read: a caller must never
// dereference the result under that lock, because a nil VM would panic with
// the lock held and block every later runtime call, including test cleanup,
// until the package timeout.
func (r *fakeRuntime) lookupVM(id string) (*fakeVM, error) {
	r.mu.Lock()
	vm := r.vms[id]
	r.mu.Unlock()
	if vm == nil {
		return nil, fmt.Errorf("fake runtime has no VM for sandbox %s", id)
	}
	return vm, nil
}

// stopVM stops the fake VM of the sandbox as a VM that exits on its own. A
// missing VM is reported as a test error with the sandbox ID and nothing else
// happens. It does not stop the test, so hooks that run on a manager goroutine
// can call it.
func (e *env) stopVM(id string) {
	e.t.Helper()
	if err := e.rt.stopVM(id); err != nil {
		e.t.Errorf("stop VM: %v", err)
	}
}

// stopVM signals the exit of the VM of the sandbox, outside the runtime lock.
func (r *fakeRuntime) stopVM(id string) error {
	vm, err := r.lookupVM(id)
	if err != nil {
		return err
	}
	vm.stop()
	return nil
}

// vm returns the fake VM of the sandbox and fails the test, with the sandbox
// ID, when there is none. Call it only on the test goroutine.
func (e *env) vm(id string) *fakeVM {
	e.t.Helper()
	vm, err := e.rt.lookupVM(id)
	if err != nil {
		e.t.Fatalf("look up VM: %v", err)
	}
	return vm
}

func TestTickRetriesLostVMAfterRevisionFailure(t *testing.T) {
	const (
		lost    = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE
		idle    = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED
		max     = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED
		failed  = ownsandv1.SandboxState_SANDBOX_STATE_FAILED
		deleted = ownsandv1.SandboxState_SANDBOX_STATE_DELETED
	)
	for _, tc := range []struct {
		name    string
		pause   bool
		elapsed time.Duration
		state   ownsandv1.SandboxState
		reason  ownsandv1.SandboxEndReason
	}{
		{"running", false, 0, failed, lost},
		{"running past idle", false, 61 * time.Minute, deleted, idle},
		{"paused", true, 0, failed, lost},
		{"paused past idle", true, 61 * time.Minute, failed, lost},
		{"paused past maximum", true, 2 * time.Hour, deleted, max},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				logs := &lockedBuffer{}
				e := newEnvWithLogger(t, slog.New(slog.NewTextHandler(logs, nil)))
				live := e.create(time.Hour, 2*time.Hour)
				id := live.GetSandboxId()
				e.ex.running[id] = true
				if tc.pause {
					var err error
					live, err = e.m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: id})
					if err != nil {
						t.Fatal(err)
					}
				}
				restore := breakFile(t, e.st.Path(store.AgentFile))
				before := e.out.count()
				requireUnchanged := func() {
					t.Helper()
					entry := e.m.StateReport(1, nil).GetSandboxes()[0]
					if entry.GetState() != live.GetState() || entry.GetRevision().GetCounter() != live.GetRevision().GetCounter() || e.out.count() != before {
						t.Fatalf("live revision changed or an update was published while storage was down: %v", entry)
					}
					if !e.rt.hasFiles(id) || e.rt.deleteCallCount() != 0 || e.ex.endedCalls(id) != 0 {
						t.Fatal("cleanup started before the revision was saved")
					}
				}
				requireRevisionError := func(message string) {
					t.Helper()
					for _, line := range strings.Split(logs.String(), "\n") {
						if strings.Contains(line, message) && strings.Contains(line, "sandboxes: persist revision:") {
							return
						}
					}
					t.Fatalf("missing revision error %q in logs:\n%s", message, logs.String())
				}

				e.stopVM(id)
				synctest.Wait()
				requireRevisionError("record lost sandbox failed")
				requireUnchanged()

				e.tickAndWait()
				requireRevisionError("end sandbox failed")
				requireUnchanged()

				e.clk.Advance(tc.elapsed)
				restore()
				e.tickAndWait()
				e.tickAndWait()
				e.tickAndWait()

				entry := e.m.StateReport(2, nil).GetSandboxes()[0]
				if entry.GetState() != tc.state || entry.GetEndReason() != tc.reason || entry.GetRevision().GetCounter() <= live.GetRevision().GetCounter() {
					t.Fatalf("terminal entry = %v, want a newer %v with reason %v", entry, tc.state, tc.reason)
				}
				if e.rt.hasFiles(id) || e.rt.deleteCallCount() != 1 {
					t.Fatal("expected one runtime delete and no remaining files")
				}
				e.ex.mu.Lock()
				calls, reason := e.ex.calls[id], e.ex.ended[id]
				e.ex.mu.Unlock()
				if calls != 1 || reason != tc.reason {
					t.Fatalf("exec tracker notified %d times with %v, want one notification with %v", calls, reason, tc.reason)
				}
				e.out.mu.Lock()
				defer e.out.mu.Unlock()
				updates := e.out.entries[before:]
				if len(updates) != 2 || updates[0].GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETING ||
					updates[0].GetRevision().GetCounter() <= live.GetRevision().GetCounter() || updates[0].GetRevision().GetCounter() >= entry.GetRevision().GetCounter() ||
					updates[1].GetRevision().GetCounter() != entry.GetRevision().GetCounter() || updates[1].GetState() != tc.state || updates[1].GetEndReason() != tc.reason {
					t.Fatalf("published updates = %v, want DELETING followed by the terminal entry", updates)
				}
			})
		})
	}
}

func TestTickRetriesVMExitAfterCallerDeleteCannotRecordRevision(t *testing.T) {
	const (
		lost    = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE
		idle    = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED
		failed  = ownsandv1.SandboxState_SANDBOX_STATE_FAILED
		deleted = ownsandv1.SandboxState_SANDBOX_STATE_DELETED
	)
	for _, tc := range []struct {
		name    string
		elapsed time.Duration
		state   ownsandv1.SandboxState
		reason  ownsandv1.SandboxEndReason
	}{
		{"before TTL", 0, failed, lost},
		{"after idle TTL", 61 * time.Minute, deleted, idle},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				ctx := context.Background()
				live := e.create(time.Hour, 2*time.Hour)
				id := live.GetSandboxId()
				e.ex.running[id] = true
				before := e.out.count()
				started, release := make(chan struct{}), make(chan struct{})
				e.m.beforeEndCommit = func() {
					close(started)
					<-release
				}

				done := make(chan error, 1)
				go func() {
					_, err := e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: id})
					done <- err
				}()
				<-started
				restore := breakFile(t, e.st.Path(store.AgentFile))
				e.stopVM(id)
				// Let the watcher see the exit while Delete owns the end.
				synctest.Wait()
				close(release)
				err := <-done
				e.m.beforeEndCommit = nil
				if err == nil || !strings.Contains(err.Error(), "sandboxes: persist revision:") {
					t.Fatalf("Delete error = %v, want revision failure", err)
				}
				entry := e.m.StateReport(1, nil).GetSandboxes()[0]
				if entry.GetState() != live.GetState() || entry.GetRevision().GetCounter() != live.GetRevision().GetCounter() ||
					e.out.count() != before || e.rt.deleteCallCount() != 0 || e.ex.endedCalls(id) != 0 {
					t.Fatalf("failed delete changed the live record or started cleanup: %v", entry)
				}

				restore()
				e.clk.Advance(tc.elapsed)
				e.tickAndWait()
				e.tickAndWait()
				entry = e.m.StateReport(2, nil).GetSandboxes()[0]
				if entry.GetState() != tc.state || entry.GetEndReason() != tc.reason {
					t.Fatalf("terminal entry = %v, want %v with reason %v", entry, tc.state, tc.reason)
				}
				if e.rt.hasFiles(id) || e.rt.deleteCallCount() != 1 {
					t.Fatal("expected one runtime delete and no remaining files")
				}
				e.ex.mu.Lock()
				calls, reason := e.ex.calls[id], e.ex.ended[id]
				e.ex.mu.Unlock()
				if calls != 1 || reason != tc.reason {
					t.Fatalf("exec tracker notified %d times with %v, want one notification with %v", calls, reason, tc.reason)
				}
				e.out.mu.Lock()
				defer e.out.mu.Unlock()
				updates := e.out.entries[before:]
				if len(updates) != 2 || updates[0].GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETING ||
					updates[0].GetRevision().GetCounter() <= live.GetRevision().GetCounter() ||
					updates[1].GetRevision().GetCounter() <= updates[0].GetRevision().GetCounter() ||
					updates[1].GetSandboxId() != id || updates[1].GetState() != tc.state || updates[1].GetEndReason() != tc.reason ||
					updates[1].GetRevision().GetEpoch() != entry.GetRevision().GetEpoch() ||
					updates[1].GetRevision().GetCounter() != entry.GetRevision().GetCounter() {
					t.Fatalf("published updates = %v, want DELETING followed by the terminal entry", updates)
				}
			})
		})
	}
}

func TestTickRetriesCallerDeleteAfterVMExitsDuringCleanup(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fails int
	}{
		{"first delete succeeds", 0},
		{"next tick succeeds", 1},
		{"next tick also fails", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				ctx := context.Background()
				id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
				started, block := make(chan struct{}), make(chan struct{})
				e.rt.mu.Lock()
				e.rt.deleteStarted, e.rt.deleteBlock, e.rt.deleteFails = started, block, tc.fails
				e.rt.mu.Unlock()
				// A failed assertion before the release below must not leave the
				// blocked runtime Delete behind: it would block the manager Close
				// of the cleanup and end the bubble in a deadlock.
				release := sync.OnceFunc(func() { close(block) })
				t.Cleanup(release)

				done := make(chan error, 1)
				go func() {
					_, err := e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: id})
					done <- err
				}()
				<-started
				e.stopVM(id)
				// Let the watcher handle the exit while Delete still owns the end.
				synctest.Wait()
				release()
				deleteErr := <-done
				e.rt.mu.Lock()
				e.rt.deleteBlock = nil
				e.rt.mu.Unlock()
				if tc.fails > 0 {
					requireInternal(t, deleteErr)
				} else if deleteErr != nil {
					t.Fatal(deleteErr)
				}

				for attempt := 0; attempt < tc.fails; attempt++ {
					if state, _ := e.m.State(id); state != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
						t.Fatalf("state after failed cleanup %d = %v, want DELETING", attempt+1, state)
					}
					if !e.rt.hasFiles(id) || e.ex.endedCalls(id) != 0 {
						t.Fatalf("cleanup %d removed files or notified the exec tracker despite failure", attempt+1)
					}
					e.tickAndWait()
					if calls := e.rt.deleteCallCount(); calls != attempt+2 {
						t.Fatalf("runtime Delete called %d times after tick %d, want %d", calls, attempt+1, attempt+2)
					}
				}
				e.tickAndWait()
				if calls := e.rt.deleteCallCount(); calls != tc.fails+1 {
					t.Fatalf("runtime Delete called %d times, want %d", calls, tc.fails+1)
				}
				if e.rt.hasFiles(id) {
					t.Fatal("runtime files remain after cleanup")
				}
				if state, _ := e.m.State(id); state != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
					t.Fatalf("final state = %v, want DELETED", state)
				}
				const caller = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER
				e.out.mu.Lock()
				var published []ownsandv1.SandboxEndReason
				for _, entry := range e.out.entries {
					if entry.GetSandboxId() == id && entry.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
						published = append(published, entry.GetEndReason())
					}
				}
				e.out.mu.Unlock()
				if len(published) != 1 || published[0] != caller {
					t.Fatalf("published DELETED reasons = %v, want one DELETED_BY_CALLER", published)
				}
				e.ex.mu.Lock()
				reason := e.ex.ended[id]
				e.ex.mu.Unlock()
				if calls := e.ex.endedCalls(id); calls != 1 || reason != caller {
					t.Fatalf("exec tracker notified %d times with %v, want one DELETED_BY_CALLER", calls, reason)
				}
			})
		})
	}
}

// TestVMExitAfterFailedCallerDeleteEndsDeletedByCaller checks that a VM exit
// while a failed caller delete leaves the record in DELETING completes the
// delete with the recorded reason and does not report a lost VM.
func TestVMExitAfterFailedCallerDeleteEndsDeletedByCaller(t *testing.T) {
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.failCallerDelete(id, false)
	e.stopVM(id)
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("end reason %v, want DELETED_BY_CALLER", r)
	}
	e.ex.mu.Lock()
	r := e.ex.ended[id]
	e.ex.mu.Unlock()
	if r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("exec tracker end reason %v, want DELETED_BY_CALLER", r)
	}
	if n := e.ex.endedCalls(id); n != 1 {
		t.Fatalf("exec tracker notified %d times, want 1", n)
	}
}

// TestVMExitAfterFailedCallerDeleteKeepsReasonWhenDeadlinePassed checks that a
// passed deadline does not replace the caller reason recorded by the failed
// delete when the VM exits.
func TestVMExitAfterFailedCallerDeleteKeepsReasonWhenDeadlinePassed(t *testing.T) {
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.failCallerDelete(id, false)
	e.clk.Advance(61 * time.Minute)
	e.stopVM(id)
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("end reason %v, want DELETED_BY_CALLER", r)
	}
}

// TestVMExitAfterPassedIdleDeadlineEndsWithTTLReason checks that a running
// sandbox whose VM exits after the idle deadline passed ends with the TTL
// reason and not LOST_ON_DEVICE.
func TestVMExitAfterPassedIdleDeadlineEndsWithTTLReason(t *testing.T) {
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.clk.Advance(61 * time.Minute)
	e.stopVM(id)
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("end reason %v, want IDLE_TTL_EXPIRED", r)
	}
}

// TestLookupVMReportsAMissingVMWithTheSandboxID checks that the fixture lookup
// of a VM that the fake inventory does not hold names the sandbox ID and
// leaves the runtime lock available. Dereferencing the missing VM under the
// lock instead would panic and block the cleanup of the test.
func TestLookupVMReportsAMissingVMWithTheSandboxID(t *testing.T) {
	t.Parallel()
	const present, missing = "sandbox-present", "sandbox-missing"
	rt := newFakeRuntime(t)
	rt.vms[present] = &fakeVM{id: present, exited: make(chan struct{})}

	vm, err := rt.lookupVM(missing)
	if vm != nil || err == nil || !strings.Contains(err.Error(), missing) {
		t.Fatalf("lookup of a missing VM = %v, %v; want no VM and an error with the sandbox ID %q", vm, err, missing)
	}
	if !rt.mu.TryLock() {
		t.Fatal("runtime lock is held after the failed lookup")
	}
	rt.mu.Unlock()

	vm, err = rt.lookupVM(present)
	if err != nil || vm != rt.vms[present] {
		t.Fatalf("lookup of a present VM = %v, %v; want the inventory entry", vm, err)
	}
	vm.stop()
	select {
	case <-vm.Exited():
	default:
		t.Fatal("stop did not signal the VM exit")
	}
}

// TestStopVMOfAMissingVMLeavesTheRuntimeUsable checks that stopping a VM that
// the fake inventory does not hold returns an error with the sandbox ID, stops
// the VM that it does hold only on request, and leaves the runtime lock
// available so that the cleanup of the test finishes within a bound.
func TestStopVMOfAMissingVMLeavesTheRuntimeUsable(t *testing.T) {
	t.Parallel()
	const present, missing = "sandbox-present", "sandbox-missing"
	rt := newFakeRuntime(t)
	vm := &fakeVM{id: present, exited: make(chan struct{})}
	rt.vms[present] = vm

	if err := rt.stopVM(missing); err == nil || !strings.Contains(err.Error(), missing) {
		t.Fatalf("stop of a missing VM = %v, want an error with the sandbox ID %q", err, missing)
	}
	select {
	case <-vm.Exited():
		t.Fatal("stop of a missing VM stopped another VM")
	default:
	}

	cleaned := make(chan struct{})
	go func() {
		defer close(cleaned)
		// The runtime cleanup takes the same lock for its VM inventory.
		rt.mu.Lock()
		defer rt.mu.Unlock()
		for _, vm := range rt.vms {
			vm.stop()
		}
	}()
	select {
	case <-cleaned:
	case <-time.After(5 * time.Second):
		t.Fatal("runtime cleanup is blocked after the failed stop")
	}
	select {
	case <-vm.Exited():
	default:
		t.Fatal("cleanup did not stop the VM in the inventory")
	}
}
