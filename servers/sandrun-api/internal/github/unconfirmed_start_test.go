// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// A paused attach acknowledges an admitted exec with a Started event that has
// no start time. The GitHub runner must stay pending under its reserved exec ID.
func TestRunnerStartWithoutStartTimeStaysPending(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		missing bool
	}{
		{name: "timestamped continuation"},
		{name: "missing exec", missing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newGHWorld(t, worldOpts{})
			w.link(t, 501, "acme")
			w.createProfile(t, ghProfile("linux", 0))

			var launches atomic.Int32
			var attaches atomic.Int32
			execIDs := make(chan string, 1)
			settle := make(chan struct{})
			release := sync.OnceFunc(func() { close(settle) })
			exit := make(chan struct{})
			finish := sync.OnceFunc(func() { close(exit) })
			t.Cleanup(release)
			t.Cleanup(finish)
			w.os.SetExec(func(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
				if !strings.Contains(strings.Join(p.Command, " "), "--jitconfig") || launches.Add(1) > 1 {
					return w.progs.exec(ctx, sandboxID, p)
				}
				execIDs <- p.ExecID
				// The SDK handles the paused event itself, so the callback sees
				// only the timestamp-free acknowledgement before the stream ends.
				if err := p.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStarted, ExecID: p.ExecID}); err != nil {
					return nil, err
				}
				<-ctx.Done()
				return nil, ctx.Err()
			}, func(ctx context.Context, sandboxID, execID string, p ownsand.AttachParams) (*ownsand.ExecResult, error) {
				attaches.Add(1)
				select {
				case <-settle:
				default:
					// The sandbox is still paused.
					if err := p.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStarted, ExecID: execID}); err != nil {
						return nil, err
					}
					return nil, errors.New("the fake attach stream ended")
				}
				if tc.missing {
					return nil, connect.NewWireError(connect.CodeNotFound, errors.New("exec not found"))
				}
				now := time.Now()
				if err := p.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStarted, ExecID: execID, StartTime: &now}); err != nil {
					return nil, err
				}
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-exit:
				}
				code := int64(0)
				return &ownsand.ExecResult{ExecID: execID, Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
			})

			w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
			var execID string
			select {
			case execID = <-execIDs:
			case <-time.After(15 * time.Second):
				t.Fatal("timed out waiting for the runner program")
			}
			eventually(t, "the pending follower attaching", func() bool { return attaches.Load() > 1 })
			runners := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_PREPARING)
			if len(runners) != 1 {
				t.Fatalf("got %d preparing runners, want 1", len(runners))
			}
			runnerID := runners[0].GetRunnerId()
			ids := func() (saved, pending string) {
				t.Helper()
				if err := w.env.DB.Pool.QueryRow(t.Context(), `SELECT COALESCE(program_exec_id::text, ''),
					COALESCE(pending_program_exec_id::text, '') FROM runners WHERE runner_id = $1`, runnerID).Scan(&saved, &pending); err != nil {
					t.Fatal(err)
				}
				return saved, pending
			}
			stays(t, "the pending runner with the reserved exec ID", func() bool {
				saved, pending := ids()
				return w.runner(t, runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_PREPARING &&
					saved == "" && pending == execID && launches.Load() == 1
			})

			release()
			if tc.missing {
				eventually(t, "the start failure of the missing exec", func() bool {
					return w.runner(t, runnerID).GetEndReason() == sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED
				})
				return
			}
			eventually(t, "the confirmed start of the reserved exec", func() bool {
				saved, pending := ids()
				return w.runner(t, runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK &&
					saved == execID && pending == ""
			})
			if n := launches.Load(); n != 1 {
				t.Fatalf("runner program launches = %d, want 1", n)
			}
			finish()
			eventually(t, "deleted after the program exits", func() bool {
				return w.runner(t, runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
			})
		})
	}
}
