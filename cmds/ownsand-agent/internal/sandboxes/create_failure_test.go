// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"fmt"
	"runtime/pprof"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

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
			// The exit watcher goroutine inherits this label from Create.
			watcherLabel := fmt.Sprintf("watcher-%d", exitWatcherLabels.Add(1))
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
						// Keep the exit inside the create's end. The watcher
						// then sees ending and leaves the exit unrecorded.
						waitForExitWatcherToReturn(t, watcherLabel)
					}
				}
			}
			var entry *ownsandv1.SandboxStateEntry
			var err error
			pprof.Do(context.Background(), pprof.Labels(exitWatcherLabelKey, watcherLabel), func(ctx context.Context) {
				entry, err = e.m.Create(ctx, cmd)
			})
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

// exitWatcherLabelKey labels the goroutines that one test's Create starts, so
// that the test can find its own exit watcher among the watchers of parallel
// tests.
const exitWatcherLabelKey = "ownsand_test_exit_watcher"

var exitWatcherLabels atomic.Uint64

// waitForExitWatcherToReturn waits until no goroutine with the label runs
// Manager.watchVM. A watcher that sees a VM exit while the create's end owns
// the sandbox returns without recording it. Without this wait, a watcher that
// the scheduler runs only after the end failed would retry the cleanup in the
// background and race the test's assertions. It fails the test after five
// seconds.
func waitForExitWatcherToReturn(t *testing.T, label string) {
	t.Helper()
	want := fmt.Sprintf("%q:%q", exitWatcherLabelKey, label)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		var profile strings.Builder
		// Debug level 1 is the only goroutine profile format that prints the
		// goroutine labels.
		if err := pprof.Lookup("goroutine").WriteTo(&profile, 1); err != nil {
			t.Errorf("read the goroutine profile: %v", err)
			return
		}
		running := false
		for group := range strings.SplitSeq(profile.String(), "\n\n") {
			if strings.Contains(group, want) && strings.Contains(group, "(*Manager).watchVM") {
				running = true
				break
			}
		}
		if !running {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Errorf("exit watcher %s did not return while the create's end owned the sandbox", label)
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
