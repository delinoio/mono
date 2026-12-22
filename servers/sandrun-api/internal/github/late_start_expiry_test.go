// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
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
