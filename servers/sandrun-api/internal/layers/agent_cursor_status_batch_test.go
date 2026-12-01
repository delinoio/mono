// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/cursor"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/cursor/cursorfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

func TestCursorPollChecksLaterWorkerBatches(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	pollCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var firstBatch []string
	for i := 1; i <= 100; i++ {
		firstBatch = append(firstBatch, "worker-"+strconv.Itoa(i))
	}

	fake := cursorfake.New(t, cursorKey, "sandrun-pool")
	var calls atomic.Int32
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/private-workers" {
			fake.Server.Config.Handler.ServeHTTP(w, r)
			return
		}
		workers := strings.Split(r.URL.Query().Get("workerIds"), ",")
		switch calls.Add(1) {
		case 1:
			if !slices.Equal(workers, firstBatch) {
				t.Errorf("first poll workers = %v, want %v", workers, firstBatch)
			}
			cancel()
			http.Error(w, "poll canceled", http.StatusServiceUnavailable)
		case 2:
			if !slices.Equal(workers, firstBatch) {
				t.Errorf("second poll first batch = %v, want %v", workers, firstBatch)
			}
			http.Error(w, "first batch unavailable", http.StatusServiceUnavailable)
		case 3:
			if !slices.Equal(workers, []string{"worker-101"}) {
				t.Errorf("second poll last batch = %v, want [worker-101]", workers)
			}
			// A status for a worker from the failed batch must be ignored.
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"workers":[{"workerId":"worker-101","connectedAtMs":1},{"workerId":"worker-1","isInUse":true}]}`))
		default:
			t.Error("unexpected worker status call")
			http.Error(w, "unexpected call", http.StatusBadRequest)
		}
	}))
	t.Cleanup(vendor.Close)

	w := startCursorWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX,
		layers.Options{Cursor: cursor.Options{BaseURL: vendor.URL}}, fake)
	w.env.StopBackground() // Drive each poll explicitly after seeding the waiting runners.
	pool := w.env.DB.Pool
	if _, err := pool.Exec(ctx, `
WITH workers AS (
  SELECT gen_random_uuid() AS request_id, gen_random_uuid() AS runner_id,
    'worker-' || n AS worker_id, $10::timestamptz + n * interval '1 millisecond' AS created
  FROM generate_series(1, 101) AS n
), requests_added AS (
  INSERT INTO requests (request_id, organization_id, runner_profile_id, kind, source, source_key,
    state, priority, queue_time, queue_deadline, runner_id, create_time, update_time)
  SELECT request_id, $1, $2, $4, $5, worker_id, $6, $11, created, created + interval '1 hour',
    runner_id, created, created FROM workers
  RETURNING request_id, source_key, create_time
), runners_added AS (
  INSERT INTO runners (runner_id, organization_id, runner_profile_id, kind, guest_os, state,
    request_id, idempotency_key, create_request, create_time, update_time)
  SELECT runner_id, $1, $2, $4, $7, $8, request_id, gen_random_uuid(), ''::bytea, created, created
  FROM workers
)
INSERT INTO agent_claims (request_id, organization_id, agent_integration_id, vendor,
  vendor_request_id, worker_id, scope, state, create_time, update_time)
SELECT request_id, $1, $3, $9, source_key, source_key, 'sandrun-pool', $12, create_time, create_time
FROM requests_added`,
		w.org.ID, w.profileID, w.integrationID, sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION, work.SourceCursor,
		sandrunv1.RequestState_REQUEST_STATE_STARTING, sandrunv1.GuestOs_GUEST_OS_LINUX,
		sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK, sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR,
		w.env.Clock.Now(), sandrunv1.Priority_PRIORITY_NORMAL, agent.ClaimHeld); err != nil {
		t.Fatal(err)
	}

	w.l.Agents.Poll(pollCtx)
	if got := calls.Load(); got != 1 {
		t.Fatalf("worker status calls after cancellation = %d, want 1", got)
	}
	t.Log("Canceling the first poll during its first status call stopped it after one HTTP request.")

	w.l.Agents.Poll(ctx)
	if got := calls.Load(); got != 3 {
		t.Fatalf("total worker status calls = %d, want 3 after two calls in the second poll", got)
	}
	var waiting, busy int
	if err := pool.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE c.worker_id <> 'worker-101' AND r.state = $1 AND n.state = $2),
       count(*) FILTER (WHERE c.worker_id = 'worker-101' AND r.state = $3 AND n.state = $4)
FROM agent_claims c JOIN requests r ON r.request_id = c.request_id
JOIN runners n ON n.runner_id = r.runner_id
WHERE c.agent_integration_id = $5`,
		sandrunv1.RequestState_REQUEST_STATE_STARTING, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK,
		sandrunv1.RequestState_REQUEST_STATE_RUNNING, sandrunv1.RunnerState_RUNNER_STATE_BUSY, w.integrationID,
	).Scan(&waiting, &busy); err != nil {
		t.Fatal(err)
	}
	if waiting != 100 || busy != 1 {
		t.Fatalf("first-batch waiting pairs = %d, last-batch busy pairs = %d, want 100 and 1", waiting, busy)
	}
	logs := w.env.Logs.String()
	if !strings.Contains(logs, `"msg":"agent_session_check_failed"`) || !strings.Contains(logs, `"error":"CURSOR get_workers: HTTP 503"`) {
		t.Fatal("the poll did not log the failed worker status call with HTTP 503")
	}
	t.Log("One poll logged HTTP 503, left all 100 first-batch runners waiting, and moved worker 101 to BUSY.")
}
