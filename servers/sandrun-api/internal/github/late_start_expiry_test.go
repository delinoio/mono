// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"testing"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// TestInProgressAtQueueDeadline checks how a GitHub job that is reported as
// started while its request is still QUEUED meets the queue deadline. The
// dispatcher does not run (manualDispatch), so the expiry sweep is held back
// and the in_progress delivery gets the request lock before the sweep can.
func TestInProgressAtQueueDeadline(t *testing.T) {
	t.Parallel()
	// The profile of ghProfile waits one hour at most.
	const queueWait = time.Hour
	cases := []struct {
		name string
		// startedAt returns the started_at of the payload from the queue time
		// of the request; nil omits the field.
		startedAt func(queued time.Time) any
		expired   bool
	}{
		{"started after the deadline", func(q time.Time) any { return q.Add(queueWait + time.Minute).Format(time.RFC3339Nano) }, true},
		{"started at the deadline", func(q time.Time) any { return q.Add(queueWait).Format(time.RFC3339Nano) }, true},
		{"started before the deadline but delivered after it", func(q time.Time) any { return q.Add(queueWait - time.Minute).Format(time.RFC3339Nano) }, false},
		{"without started_at, processed after the deadline", func(time.Time) any { return nil }, true},
		{"malformed started_at, processed after the deadline", func(time.Time) any { return "not a time" }, true},
		{"numeric started_at, processed after the deadline", func(time.Time) any { return 1700000000 }, true},
		{"boolean started_at, processed after the deadline", func(time.Time) any { return true }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newGHWorld(t, worldOpts{manualDispatch: true})
			// The reconciler drivers keep running: they follow the runner
			// program, while only the test runs the dispatcher and its sweep.
			runnerID, _ := prepareWaitingRunner(t, w)
			queued := w.requestOfJob(t, 1)
			if queued.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
				t.Fatalf("request before the start: %v", queued)
			}
			queueTime := queued.GetQueuedAt().AsTime()
			w.env.Clock.Advance(queueWait + 2*time.Minute)

			ev := job("in_progress", 501, 1, sandRunLinux, "sandrun-"+runnerID)
			if v := tc.startedAt(queueTime); v != nil {
				ev["workflow_job"].(map[string]any)["started_at"] = v
			}
			w.send(t, "workflow_job", ev)

			req := w.requestOfJob(t, 1)
			if tc.expired {
				if req.GetState() != sandrunv1.RequestState_REQUEST_STATE_EXPIRED || req.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT ||
					req.GetRunnerId() != runnerID || req.GetStartedAt() != nil {
					t.Fatalf("request after the late start: %v", req)
				}
			} else if req.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING || req.GetRunnerId() != runnerID {
				t.Fatalf("request after the in-time start: %v", req)
			}
			// The runner serves the GitHub job in both cases.
			runner := w.runner(t, runnerID)
			if runner.GetState() != sandrunv1.RunnerState_RUNNER_STATE_BUSY || runner.GetRequestId() != req.GetRequestId() {
				t.Fatalf("runner after the start: %v", runner)
			}
			// The sweep after the event changes nothing.
			w.l.Engine.Pass(t.Context(), w.org.ID)
			if again := w.requestOfJob(t, 1); again.GetState() != req.GetState() || again.GetEndReason() != req.GetEndReason() {
				t.Fatalf("request after the sweep: %v, want %v", again, req)
			}

			// The job ends: the runner program exits, the runner is cleaned up
			// as for any GitHub job, and the completed event keeps the request
			// state that the start produced.
			w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, "sandrun-"+runnerID))
			eventually(t, "the busy runner deleted after its program exit", func() bool {
				got := w.runner(t, runnerID)
				if got.GetState() == sandrunv1.RunnerState_RUNNER_STATE_BUSY {
					w.progs.exit(got.GetOwnsandSandboxId())
				}
				return got.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED && got.GetEndReason() == sandrunv1.RunnerEndReason_RUNNER_END_REASON_WORK_DONE
			})
			final := w.requestOfJob(t, 1)
			if tc.expired {
				if final.GetState() != sandrunv1.RequestState_REQUEST_STATE_EXPIRED || final.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT {
					t.Fatalf("request after completed: %v", final)
				}
			} else if final.GetState() != sandrunv1.RequestState_REQUEST_STATE_ENDED || final.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED {
				t.Fatalf("request after completed: %v", final)
			}
		})
	}
}

// TestInProgressAfterEnd checks the ordering that TestInProgressAtQueueDeadline
// leaves out: the request already ended (the expiry sweep took the request
// lock first, or the completed event came first) when the in_progress event
// arrives. GitHub ran the job on the named runner, so the runner must change
// to BUSY and cannot cover another queued job as idle capacity. The request
// keeps its terminal state, and the normal cleanup follows the program exit.
func TestInProgressAfterEnd(t *testing.T) {
	t.Parallel()
	const queueWait = time.Hour
	cases := []struct {
		name string
		// end brings request 1 to its terminal state.
		end       func(t *testing.T, w *ghWorld, runnerID string)
		wantState sandrunv1.RequestState
		wantEnd   sandrunv1.RequestEndReason
	}{
		{
			name: "expiry sweep first",
			end: func(t *testing.T, w *ghWorld, _ string) {
				w.env.Clock.Advance(queueWait + 2*time.Minute)
				w.l.Engine.Pass(t.Context(), w.org.ID)
			},
			wantState: sandrunv1.RequestState_REQUEST_STATE_EXPIRED,
			wantEnd:   sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT,
		},
		{
			name: "completed event first",
			end: func(t *testing.T, w *ghWorld, _ string) {
				w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, ""))
			},
			wantState: sandrunv1.RequestState_REQUEST_STATE_CANCELED,
			wantEnd:   sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newGHWorld(t, worldOpts{manualDispatch: true})
			runnerID, _ := prepareWaitingRunner(t, w)
			tc.end(t, w, runnerID)
			ended := w.requestOfJob(t, 1)
			if ended.GetState() != tc.wantState || ended.GetEndReason() != tc.wantEnd || ended.GetRunnerId() != "" {
				t.Fatalf("request before the start event: %v", ended)
			}

			// A second job queues. The idle runner still covers it, so the
			// dispatcher starts no runner for it.
			w.send(t, "workflow_job", job("queued", 501, 2, sandRunLinux, ""))
			w.l.Engine.Pass(t.Context(), w.org.ID)
			if got := len(w.runners(t)); got != 1 {
				t.Fatalf("runners while the idle runner covers the second job: %d", got)
			}

			// GitHub reports that the runner took the first job.
			w.send(t, "workflow_job", job("in_progress", 501, 1, sandRunLinux, "sandrun-"+runnerID))
			runner := w.runner(t, runnerID)
			req := w.requestOfJob(t, 1)
			if runner.GetState() != sandrunv1.RunnerState_RUNNER_STATE_BUSY || runner.GetRequestId() != req.GetRequestId() {
				t.Fatalf("runner after the start event: %v", runner)
			}
			if req.GetState() != tc.wantState || req.GetEndReason() != tc.wantEnd || req.GetRunnerId() != runnerID || req.GetStartedAt() != nil {
				t.Fatalf("request after the start event: %v", req)
			}

			// A repeated delivery changes nothing.
			w.send(t, "workflow_job", job("in_progress", 501, 1, sandRunLinux, "sandrun-"+runnerID))
			if again := w.runner(t, runnerID); again.GetState() != sandrunv1.RunnerState_RUNNER_STATE_BUSY || again.GetRequestId() != req.GetRequestId() {
				t.Fatalf("runner after the repeated event: %v", again)
			}

			// The busy runner no longer covers the second job: the dispatcher
			// starts another runner for it.
			w.l.Engine.Pass(t.Context(), w.org.ID)
			eventually(t, "a second runner for the queued job", func() bool {
				w.l.Engine.Pass(t.Context(), w.org.ID)
				return len(w.runners(t)) == 2
			})
			if second := w.requestOfJob(t, 2); second.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
				t.Fatalf("second request: %v", second)
			}

			// The program exit cleans the busy runner up as for any GitHub job.
			eventually(t, "the busy runner deleted after its program exit", func() bool {
				got := w.runner(t, runnerID)
				if got.GetState() == sandrunv1.RunnerState_RUNNER_STATE_BUSY {
					w.progs.exit(got.GetOwnsandSandboxId())
				}
				return got.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED && got.GetEndReason() == sandrunv1.RunnerEndReason_RUNNER_END_REASON_WORK_DONE
			})
			if final := w.requestOfJob(t, 1); final.GetState() != tc.wantState || final.GetEndReason() != tc.wantEnd {
				t.Fatalf("request after the cleanup: %v", final)
			}
		})
	}
}

// TestInProgressAfterEndDoesNotLockBoundRunner checks the lock order of a
// repeated in_progress event for an ended request whose runner already serves
// it. The program-exit cleanup locks such a runner and then its request, so
// the event path (which holds the request lock) must not wait for the runner
// lock. A transaction that holds the runner lock stands for that cleanup: the
// repeated event must return without waiting for it.
func TestInProgressAfterEndDoesNotLockBoundRunner(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	runnerID, _ := prepareWaitingRunner(t, w)
	w.env.Clock.Advance(time.Hour + 2*time.Minute)
	w.l.Engine.Pass(t.Context(), w.org.ID)
	w.send(t, "workflow_job", job("in_progress", 501, 1, sandRunLinux, "sandrun-"+runnerID))
	if got := w.runner(t, runnerID); got.GetState() != sandrunv1.RunnerState_RUNNER_STATE_BUSY {
		t.Fatalf("runner after the first start event: %v", got)
	}

	tx, err := w.env.DB.Pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
	if _, err := tx.Exec(t.Context(), "SELECT 1 FROM runners WHERE runner_id = $1 FOR UPDATE", runnerID); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		w.send(t, "workflow_job", job("in_progress", 501, 1, sandRunLinux, "sandrun-"+runnerID))
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the repeated start event waits for the lock of a runner that already serves the request")
	}
}
