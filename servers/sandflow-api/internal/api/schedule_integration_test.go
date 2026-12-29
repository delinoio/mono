// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
	"github.com/delinoio/mono/servers/sandflow-api/internal/engine"
)

func TestWorkerSkipsUnfinishedSchedules(t *testing.T) {
	worker := os.Getenv("SANDFLOW_TEST_WORKER")
	if worker == "" {
		t.Skip("set SANDFLOW_TEST_WORKER to the built worker")
	}
	for _, status := range []engine.Status{engine.StatusWaiting, engine.StatusRunning, engine.StatusPaused} {
		t.Run(string(status), func(t *testing.T) {
			ctx := t.Context()
			d := database(t)
			c := client(t, &Service{DB: d})
			w := create(t, c)
			startRun := func(delivery *v1.StartRunRequest) string {
				t.Helper()
				res, err := c.StartRun(ctx, request(delivery))
				if err != nil {
					t.Fatal(err)
				}
				return res.Msg.Run.RunId
			}
			cancelRun := func(id string) {
				t.Helper()
				got, err := c.Intervene(ctx, request(&v1.InterveneRequest{RunId: id, Action: v1.Action_ACTION_CANCEL}))
				if err != nil || got.Msg.Run.Status != v1.Status_STATUS_CANCELLED {
					t.Fatalf("cancel run: %v", err)
				}
				var finishedAt *time.Time
				if err := d.Pool.QueryRow(ctx, "SELECT finished_at FROM runs WHERE run_id=$1", id).Scan(&finishedAt); err != nil || finishedAt == nil {
					t.Fatalf("cancelled run finish time = %v, error = %v", finishedAt, err)
				}
			}
			execSQL := func(query string, args ...any) {
				t.Helper()
				if _, err := d.Pool.Exec(ctx, query, args...); err != nil {
					t.Fatal(err)
				}
			}

			first := &v1.StartRunRequest{WorkflowId: w.WorkflowId, RequestId: id(t)}
			runID := startRun(first)
			var raw []byte
			if err := d.Pool.QueryRow(ctx, "SELECT state FROM runs WHERE run_id=$1", runID).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var e execution
			if err := json.Unmarshal(raw, &e); err != nil {
				t.Fatal(err)
			}
			e.Run.Status = status
			state, brief, err := encode(e)
			if err != nil {
				t.Fatal(err)
			}
			// Park the fixture run so the worker's execution loops cannot
			// transition it while the schedulers race to process the timer.
			execSQL("UPDATE runs SET state=$2,summary=$3,due_at=NULL WHERE run_id=$1", runID, state, brief)

			wantRuns := 1
			if status == engine.StatusWaiting {
				manual := startRun(&v1.StartRunRequest{WorkflowId: w.WorkflowId, RequestId: id(t)})
				event := startRun(&v1.StartRunRequest{WorkflowId: w.WorkflowId, RequestId: id(t), EventName: w.EventName})
				if manual == runID || event == runID || event == manual || startRun(first) != runID {
					t.Fatal("manual/event starts or idempotent redelivery changed")
				}
				cancelRun(manual)
				cancelRun(event)
				execSQL("UPDATE runs SET finished_at=NULL WHERE run_id=$1", manual)
				wantRuns += 2
			}
			forceDue := func() {
				t.Helper()
				execSQL("UPDATE workflows SET next_trigger=now()-interval '5 hours' WHERE workflow_id=$1", w.WorkflowId)
			}
			forceDue()
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			t.Cleanup(upstream.Close)
			for range 2 {
				cmd := exec.CommandContext(ctx, worker)
				cmd.Env = []string{
					"DATABASE_URL=" + d.Pool.Config().ConnConfig.ConnString(),
					"LOGTO_M2M_CLIENT_ID=client", "LOGTO_M2M_CLIENT_SECRET=fixture",
					"LOGTO_TOKEN_ENDPOINT=" + upstream.URL + "/token",
					"SANDRUN_API_URL=" + upstream.URL, "SANDCREW_API_URL=" + upstream.URL,
					"TOKIO_WORKER_THREADS=2",
				}
				cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
			}

			checkTimer := func(wantSkips uint64, wantRuns int, skipped bool) {
				t.Helper()
				poll, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				for {
					var advanced, sameInterval bool
					var skips uint64
					var runs int
					err := d.Pool.QueryRow(poll, `SELECT next_trigger>now(),
 COALESCE(next_trigger=last_skipped_at+make_interval(secs => $2),false), skipped_count,
 (SELECT count(*) FROM runs WHERE workflow_id=$1) FROM workflows WHERE workflow_id=$1`, w.WorkflowId, w.IntervalSeconds).
						Scan(&advanced, &sameInterval, &skips, &runs)
					if err != nil {
						t.Fatal(err)
					}
					if advanced {
						if skips != wantSkips || runs != wantRuns || sameInterval != skipped {
							t.Fatalf("after timer: skips = %d, runs = %d, advanced from skip = %t", skips, runs, sameInterval)
						}
						return
					}
					select {
					case <-poll.Done():
						t.Fatal("scheduled timer did not advance")
					case <-time.After(20 * time.Millisecond):
					}
				}
			}
			checkTimer(1, wantRuns, true)
			list, err := c.ListWorkflows(ctx, request(&v1.ListWorkflowsRequest{}))
			if err != nil || len(list.Msg.Workflows) != 1 {
				t.Fatalf("list workflows: %v", err)
			}
			listed := list.Msg.Workflows[0]
			if listed.SkippedCount != 1 || !listed.LastSkippedAt.IsValid() {
				t.Fatalf("skip fields missing: count = %d, time = %v", listed.SkippedCount, listed.LastSkippedAt)
			}
			w.SkippedCount, w.LastSkippedAt = 99, timestamppb.New(time.Unix(123, 0))
			if status == engine.StatusWaiting {
				w.IntervalSeconds = 365 * 24 * 3600
			}
			saved, err := c.SaveWorkflow(ctx, request(&v1.SaveWorkflowRequest{Workflow: w}))
			if err != nil || saved.Msg.Workflow.SkippedCount != 1 || !proto.Equal(saved.Msg.Workflow.LastSkippedAt, listed.LastSkippedAt) {
				t.Fatalf("save did not return stored skip fields: %v", err)
			}
			if err := d.Pool.QueryRow(ctx, "SELECT definition FROM workflows WHERE workflow_id=$1", w.WorkflowId).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var definition v1.Workflow
			if err := proto.Unmarshal(raw, &definition); err != nil || definition.SkippedCount != 0 || definition.LastSkippedAt != nil {
				t.Fatalf("stored definition contains skip fields: %v", err)
			}
			cancelRun(runID)
			if status == engine.StatusWaiting {
				// An old API can cancel immediately before the annual timer
				// fires, before the periodic reconciliation sees the summary.
				execSQL("UPDATE runs SET finished_at=NULL WHERE run_id=$1", runID)
			}
			forceDue()
			checkTimer(1, wantRuns+1, false)
		})
	}
}
