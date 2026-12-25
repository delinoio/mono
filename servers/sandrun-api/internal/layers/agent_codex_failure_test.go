// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/codex"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/codex/codexfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/lease"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
	"github.com/delinoio/mono/servers/sandrun-api/internal/webhook"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

func TestCodexConfirmedFailureBlocksDelayedConnection(t *testing.T) {
	t.Parallel()
	w := newCodexWebhookWorld(t)
	w.env.StopBackground()
	const sessionID, environmentID = "sess_delayed", "ccarenv_delayed"
	const actionID, failureID = "wh_delayed_connection", "wh_confirmed_failure"
	w.openai.AddSession(sessionID, environmentID)

	actionRead, releaseRead := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseRead) })
	readStarted := sync.OnceFunc(func() { close(actionRead) })
	var deliveries sync.WaitGroup
	t.Cleanup(deliveries.Wait)
	t.Cleanup(release)
	w.openai.SetReadHook(func(ctx context.Context, snapshot codexfake.Session) {
		if snapshot.ID != sessionID || !snapshot.NeedsConnection {
			return
		}
		readStarted()
		select {
		case <-ctx.Done():
		case <-releaseRead:
		}
	})
	action := codexfake.ActionRequired(sessionID)
	failed := codexfake.Event("agent.session.failed", sessionID)
	done := startDelivery(t, &deliveries, w.sender, codexfake.Delivery{ID: actionID, Body: action})
	select {
	case <-actionRead:
	case err := <-done.errs:
		t.Fatalf("connection webhook failed before the active session read: %v", err)
	case <-time.After(lockWaitTimeout):
		t.Fatal("connection webhook did not reach the active session read")
	}

	w.openai.Update(sessionID, func(s *codexfake.Session) {
		s.Status, s.NeedsConnection = "failed", false
	})
	failureStatus := w.deliver(t, failureID, failed)
	release()
	actionStatus := done.status(t, "connection webhook")
	if requests := w.requests(t); len(requests) != 0 {
		t.Fatalf("delayed connection created %d requests for a failed session", len(requests))
	}

	w.assertDelivery(t, failureID, failureStatus, http.StatusOK, webhook.ResultProcessed)
	w.assertDelivery(t, actionID, actionStatus, http.StatusOK, webhook.ResultIgnored)
	reads := w.openai.Reads()
	w.expectDelivery(t, actionID, action, http.StatusOK, webhook.ResultDuplicate)
	w.expectDelivery(t, failureID, failed, http.StatusOK, webhook.ResultDuplicate)
	if w.openai.Reads() != reads {
		t.Fatal("duplicate deliveries repeated the session read")
	}
	t.Log("confirmed failure committed before the stale read returned; ListRequests found no compute")

	const activeID = "sess_still_active"
	w.openai.AddSession(activeID, environmentID)
	w.expectDelivery(t, "wh_active_connection", codexfake.ActionRequired(activeID), http.StatusOK, webhook.ResultProcessed)
	w.requestBySource(t, activeID+":"+environmentID)
}

func TestCodexSessionFailedReleasesComputeAfterAcknowledgment(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		h2c     bool
		restart bool
	}{
		{name: "HTTP_1.1_retry"},
		{name: "h2c_lease_takeover", h2c: true, restart: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newCodexWebhookWorld(t)
			const sessionID, deliveryID = "sess_ack", "wh_failed_ack"
			w.openai.AddSession(sessionID, "ccarenv_ack")
			if code := w.deliver(t, "wh_connect", codexfake.ActionRequired(sessionID)); code != http.StatusOK {
				t.Fatal(code)
			}
			requestID := w.requestBySource(t, sessionID+":ccarenv_ack").GetRequestId()
			var runnerID string
			eventuallyCtx(t, "bound runner with a sandbox", func(ctx context.Context) (bool, error) {
				request, err := w.requestCtx(ctx, requestID)
				if err != nil {
					return false, err
				}
				runnerID = request.GetRunnerId()
				if request.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING || runnerID == "" {
					return false, nil
				}
				runner, err := w.runnerCtx(ctx, runnerID)
				if err != nil {
					return false, err
				}
				return runner.GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK && runner.GetOwnsandSandboxId() != "", nil
			})

			ctx := t.Context()
			observer, err := w.env.DB.ConnectSession(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer observer.Close(context.Background())
			var attempts atomic.Int32
			allowDelete := make(chan struct{})
			release := sync.OnceFunc(func() { close(allowDelete) })
			defer release()
			w.fake.SetDeleteHook(func(ctx context.Context) error {
				attempt := attempts.Add(1)
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-allowDelete:
					if attempt == 1 {
						return connect.NewError(connect.CodeUnavailable, errors.New("temporary OwnSand failure"))
					}
					return nil
				}
			})

			var protocols http.Protocols
			protocols.SetHTTP1(!tc.h2c)
			protocols.SetUnencryptedHTTP2(tc.h2c)
			server := httptest.NewUnstartedServer(w.env.App.Handler())
			server.Config.Protocols = &protocols
			server.Start()
			t.Cleanup(server.Close)
			client := &http.Client{Transport: &http.Transport{Protocols: &protocols}, Timeout: 5 * time.Second}
			t.Cleanup(client.CloseIdleConnections)
			w.openai.Update(sessionID, func(s *codexfake.Session) { s.Status, s.NeedsConnection = "failed", false })
			body := codexfake.Event("agent.session.failed", sessionID)
			key, err := webhook.StandardWebhookKey(codexWebhookSecret)
			if err != nil {
				t.Fatal(err)
			}
			timestamp := strconv.FormatInt(w.env.Clock.Now().Unix(), 10)
			signature := "v1," + codex.Sign(key, deliveryID, timestamp, body)
			deliver := func() {
				t.Helper()
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/webhooks/openai/"+w.integrationID, bytes.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("webhook-id", deliveryID)
				req.Header.Set("webhook-timestamp", timestamp)
				req.Header.Set("webhook-signature", signature)
				resp, err := client.Do(req)
				if err != nil {
					t.Fatalf("acknowledge failure before OwnSand deletion: %v", err)
				}
				defer resp.Body.Close()
				gotBody, err := io.ReadAll(resp.Body)
				wantProtocol := "HTTP/1.1"
				if tc.h2c {
					wantProtocol = "HTTP/2.0"
				}
				if err != nil || resp.StatusCode != http.StatusOK || resp.Proto != wantProtocol || len(gotBody) != 0 {
					t.Fatalf("acknowledgment = %s %d, body %q, read error %v", resp.Proto, resp.StatusCode, gotBody, err)
				}
				t.Logf("read complete empty %s 200 with the OwnSand delete gate closed", resp.Proto)
			}
			assertPending := func() [2]int64 {
				t.Helper()
				if seen, err := webhook.Seen(ctx, observer, webhook.SenderOpenAI, deliveryID); err != nil || !seen {
					t.Fatalf("committed delivery: seen=%v, err=%v", seen, err)
				}
				request, err := w.l.Engine.GetRequest(ctx, observer, w.org.ID, requestID)
				if err != nil {
					t.Fatal(err)
				}
				runner, err := w.l.Engine.GetRunner(ctx, observer, w.org.ID, runnerID)
				if err != nil {
					t.Fatal(err)
				}
				if request.State != sandrunv1.RequestState_REQUEST_STATE_FAILED ||
					request.EndReason != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE ||
					runner.State != sandrunv1.RunnerState_RUNNER_STATE_DELETING ||
					runner.EndReason != sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP || w.fake.Active(w.osOrg) != 1 {
					t.Fatalf("pending cleanup: request=%+v runner=%+v active=%d", request, runner, w.fake.Active(w.osOrg))
				}
				return [2]int64{request.ChangeSeq, runner.ChangeSeq}
			}

			deliver()
			committed := assertPending()
			eventually(t, "blocked OwnSand deletion attempt", func() bool { return attempts.Load() == 1 })
			reads := w.openai.Reads()
			deliver()
			if w.openai.Reads() != reads || assertPending() != committed {
				t.Fatal("duplicate delivery repeated the session lookup or changed the request or runner")
			}
			t.Log("separate connection observed all three committed records and unchanged states after replay")

			if tc.restart {
				w.env.Stop()
				assertPending()
				replica := w.env.NewReplica(t, testenv.WithLayers(w.fake, &layers.Layers{}))
				eventually(t, "replacement lease holder attempting pending cleanup", func() bool {
					return replica.App.Lease.Held() && attempts.Load() >= 2
				})
				t.Log("replacement lease holder picked up pending deletion before OwnSand recovered")
			}
			release()
			eventually(t, "sandbox deletion without a new delivery", func() bool {
				runner, err := w.l.Engine.GetRunner(ctx, observer, w.org.ID, runnerID)
				if err != nil {
					t.Fatal(err)
				}
				return runner.State == sandrunv1.RunnerState_RUNNER_STATE_DELETED &&
					runner.EndReason == sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP &&
					w.fake.Active(w.osOrg) == 0 && attempts.Load() >= 2
			})
			t.Logf("cleanup completed in %d OwnSand attempts", attempts.Load())
		})
	}
}

type codexFailureGate struct {
	requestID       atomic.Pointer[string]
	query           string
	afterRead       bool
	reached, resume chan struct{}
}

type codexFailureGateKey struct{}

func (g *codexFailureGate) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	id := g.requestID.Load()
	if id == nil || q.SQL != g.query || q.Args[len(q.Args)-1] != *id || !g.requestID.CompareAndSwap(id, nil) {
		return ctx
	}
	if g.afterRead {
		return context.WithValue(ctx, codexFailureGateKey{}, true)
	}
	g.pause(ctx)
	return ctx
}

func (g *codexFailureGate) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryEndData) {
	if q.Err == nil && ctx.Value(codexFailureGateKey{}) != nil {
		g.pause(ctx)
	}
}

func (g *codexFailureGate) pause(ctx context.Context) {
	close(g.reached)
	select {
	case <-g.resume:
	case <-ctx.Done():
	}
}

func TestCodexSessionFailedReleasesComputeDuringDispatch(t *testing.T) {
	t.Parallel()
	for _, dispatchFirst := range []bool{true, false} {
		name := "failure first"
		query := "SELECT " + work.RequestColumns + " FROM requests WHERE request_id = $1 FOR UPDATE"
		if dispatchFirst {
			name = "dispatch first"
			query = "SELECT " + work.RequestColumns + " FROM requests WHERE organization_id = $1 AND request_id = $2"
		}
		t.Run(name, func(t *testing.T) {
			gate := &codexFailureGate{query: query, afterRead: dispatchFirst, reached: make(chan struct{}), resume: make(chan struct{})}
			resume := sync.OnceFunc(func() { close(gate.resume) })
			defer resume()
			w := newCodexWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, func(o *app.Options) {
				cfg := o.DB.Pool.Config()
				cfg.ConnConfig.Tracer = gate
				// The gated operation keeps its connection while the other
				// operation needs one, so a one-connection URL must not apply.
				cfg.MaxConns = max(cfg.MaxConns, 2)
				pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(pool.Close)
				o.DB = &db.DB{Pool: pool}
			})
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			_, err := w.env.User(w.org.Admin).Profile.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
				OrganizationId: w.org.ID, RunnerProfileId: w.profileID, Profile: &sandrunv1.RunnerProfile{WarmCount: 1},
				UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"warm_count"}},
			}))
			if err != nil {
				t.Fatal(err)
			}
			var warm *sandrunv1.Runner
			eventually(t, "warm Codex runner", func() bool {
				resp, err := w.env.User(w.org.Owner).Work.ListRunners(ctx, connect.NewRequest(&sandrunv1.ListRunnersRequest{
					OrganizationId: w.org.ID, States: []sandrunv1.RunnerState{sandrunv1.RunnerState_RUNNER_STATE_WARM},
				}))
				if err != nil {
					t.Fatal(err)
				}
				if runners := resp.Msg.GetRunners(); len(runners) == 1 {
					warm = runners[0]
				}
				return warm != nil
			})
			runnerID := warm.GetRunnerId()

			// Serialize dispatcher passes so neither background dispatch nor
			// warm replenishment can change the fixture during the delivery.
			w.env.StopBackground()
			parked := lease.Lease{DB: w.env.DB, InstanceID: "parked"}
			if held, err := parked.TryAcquire(ctx); err != nil || !held {
				t.Fatalf("park lease: held=%v, err=%v", held, err)
			}
			defer parked.Release()

			const sid = "sess_dispatch"
			w.openai.AddSession(sid, "ccarenv_dispatch")
			if code := w.deliver(t, "wh_connect", codexfake.ActionRequired(sid)); code != http.StatusOK {
				t.Fatal(code)
			}
			id := w.requestBySource(t, sid+":ccarenv_dispatch").GetRequestId()
			w.openai.Update(sid, func(s *codexfake.Session) { s.Status, s.NeedsConnection = "failed", false })
			gate.requestID.Store(&id)
			body := codexfake.Event("agent.session.failed", sid)
			if dispatchFirst {
				var deliveries sync.WaitGroup
				t.Cleanup(deliveries.Wait)
				delivered := startDelivery(t, &deliveries, w.sender, codexfake.Delivery{ID: "wh_failed", Body: body})
				select {
				case <-gate.reached:
				case err := <-delivered.errs:
					t.Fatalf("failure delivery failed before reading the queued request: %v", err)
				case r := <-delivered.result:
					t.Fatalf("delivery returned %d before reading the queued request", r.status)
				case <-ctx.Done():
					t.Fatal("delivery did not read the queued request")
				}
				w.l.Engine.Pass(ctx, w.org.ID)
				runCtx, stop := context.WithCancel(ctx)
				reconciled := make(chan struct{})
				go func() {
					defer close(reconciled)
					_ = w.l.Engine.RunReconciler(runCtx)
				}()
				defer func() { stop(); <-reconciled }()
				w.waitRunner(t, runnerID, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
				resume()
				select {
				case r := <-delivered.result:
					if r.err != nil {
						t.Fatalf("failure delivery failed: %v", r.err)
					}
					if r.status != http.StatusOK {
						t.Fatal(r.status)
					}
				case <-ctx.Done():
					t.Fatal("failure delivery did not finish")
				}
				req := w.request(t, id)
				if req.GetState() != sandrunv1.RequestState_REQUEST_STATE_FAILED || req.GetRunnerId() != runnerID ||
					req.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE {
					t.Fatalf("request after dispatch won: %v", req)
				}
				r := w.waitRunner(t, runnerID, sandrunv1.RunnerState_RUNNER_STATE_DELETED)
				if r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP || w.fake.Active(w.osOrg) != 0 {
					t.Fatalf("runner after failure: %v, active sandboxes: %d", r, w.fake.Active(w.osOrg))
				}
				return
			}

			dispatched := make(chan struct{})
			go func() {
				defer close(dispatched)
				w.l.Engine.Pass(ctx, w.org.ID)
			}()
			select {
			case <-gate.reached:
			case <-dispatched:
				t.Fatal("dispatch ended before trying to lock the request")
			case <-ctx.Done():
				t.Fatal("dispatch did not reach the request lock")
			}
			if code := w.deliver(t, "wh_failed", body); code != http.StatusOK {
				t.Fatal(code)
			}
			resume()
			<-dispatched
			req, runner := w.request(t, id), w.runner(t, runnerID)
			if req.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED || req.GetRunnerId() != "" ||
				req.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE {
				t.Fatalf("request after failure won: %v", req)
			}
			if runner.GetState() != sandrunv1.RunnerState_RUNNER_STATE_WARM || runner.GetRequestId() != "" ||
				w.fake.Active(w.osOrg) != 1 || w.fake.Calls("DeleteSandbox") != 0 {
				t.Fatalf("dispatch modified the warm runner: %v", runner)
			}
		})
	}
}

func TestCodexSessionFailedReleasesComputeAfterRedelivery(t *testing.T) {
	t.Parallel()
	// No claim round runs: a startup poll that holds the claim in memory
	// could read the failed session during the replay check and raise the
	// read counter. The dispatcher and the runner reconciler stay active, so
	// the redelivery still ends in the automatic runner deletion.
	timing := fastAgentTiming()
	timing.DisableClaimPolling = true
	w := newCodexWorldWithTiming(t, sandrunv1.GuestOs_GUEST_OS_LINUX, timing)
	ctx := t.Context()
	const sid = "sess_rollback"
	w.openai.AddSession(sid, "ccarenv_rollback")
	if code := w.deliver(t, "wh_connect", codexfake.ActionRequired(sid)); code != http.StatusOK {
		t.Fatal(code)
	}
	id := w.requestBySource(t, sid+":ccarenv_rollback").GetRequestId()
	runnerID := w.eventuallyBoundRunner(t, "runner waits for work", id, func(runner *sandrunv1.Runner) bool {
		return runner.GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	}).GetRunnerId()
	w.openai.Update(sid, func(s *codexfake.Session) { s.Status, s.NeedsConnection = "failed", false })
	_, err := w.env.DB.Pool.Exec(ctx, fmt.Sprintf(`
		CREATE FUNCTION fail_codex_deletion() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'test deletion failure';
		END $$;
		CREATE TRIGGER fail_codex_deletion BEFORE UPDATE OF state ON runners
		FOR EACH ROW WHEN (NEW.state = %d) EXECUTE FUNCTION fail_codex_deletion();`,
		sandrunv1.RunnerState_RUNNER_STATE_DELETING))
	if err != nil {
		t.Fatal(err)
	}
	const deliveryID = "wh_failed"
	body := codexfake.Event("agent.session.failed", sid)
	if code := w.deliver(t, deliveryID, body); code != http.StatusInternalServerError {
		t.Fatal(code)
	}
	if seen, err := webhook.Seen(ctx, w.env.DB.Pool, webhook.SenderOpenAI, deliveryID); err != nil || seen {
		t.Fatalf("rolled-back delivery: seen=%v, err=%v", seen, err)
	}
	req, runner := w.request(t, id), w.runner(t, runnerID)
	if req.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING || runner.GetState() != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK ||
		w.fake.Calls("DeleteSandbox") != 0 {
		t.Fatalf("failed transaction changed request or runner: request=%v runner=%v", req, runner)
	}
	t.Log("runner transition failed with HTTP 500 and rolled back the delivery, request and runner changes")

	if _, err := w.env.DB.Pool.Exec(ctx, "DROP TRIGGER fail_codex_deletion ON runners"); err != nil {
		t.Fatal(err)
	}
	if code := w.deliver(t, deliveryID, body); code != http.StatusOK {
		t.Fatal(code)
	}
	if seen, err := webhook.Seen(ctx, w.env.DB.Pool, webhook.SenderOpenAI, deliveryID); err != nil || !seen {
		t.Fatalf("committed delivery: seen=%v, err=%v", seen, err)
	}
	req = w.waitRequest(t, id, sandrunv1.RequestState_REQUEST_STATE_FAILED)
	runner = w.waitRunner(t, runnerID, sandrunv1.RunnerState_RUNNER_STATE_DELETED)
	if req.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE ||
		runner.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP || w.fake.Active(w.osOrg) != 0 {
		t.Fatalf("redelivery did not release compute: request=%v runner=%v", req, runner)
	}
	reads := w.openai.Reads()
	if code := w.deliver(t, deliveryID, body); code != http.StatusOK || w.openai.Reads() != reads {
		t.Fatalf("duplicate delivery: status=%d, reads=%d -> %d", code, reads, w.openai.Reads())
	}
	// Positive control: a delivery with another ID is not a replay, so it
	// reads the session once and leaves the request terminal.
	reads = w.openai.Reads()
	if code := w.deliver(t, "wh_terminal", body); code != http.StatusOK || w.openai.Reads() != reads+1 {
		t.Fatalf("delivery for the terminal request: status=%d, reads=%d -> %d, want 200 and one more read", code, reads, w.openai.Reads())
	}
	if w.request(t, id).GetState() != sandrunv1.RequestState_REQUEST_STATE_FAILED {
		t.Fatal("delivery for the terminal request changed its outcome")
	}
	if got := runnerStateLogCount(t, w.env.Logs.String(), runnerID, "DELETING"); got != 1 {
		t.Fatalf("runner %s deletion was scheduled %d times, want 1", runnerID, got)
	}
}

// runnerStateLogCount counts the runner_state_changed records in logs that
// carry runnerID and enter state. Records of other runners, other events and
// other fields that merely contain the state text do not count.
func runnerStateLogCount(t *testing.T, logs, runnerID, state string) int {
	t.Helper()
	const msg = "runner_state_changed"
	count := 0
	for line := range strings.SplitSeq(logs, "\n") {
		if !strings.Contains(line, msg) || !strings.Contains(line, runnerID) {
			continue
		}
		var log map[string]any
		if err := json.Unmarshal([]byte(line), &log); err != nil {
			t.Fatal(err)
		}
		if log["msg"] == msg && log["runner_id"] == runnerID && log["state"] == state {
			count++
		}
	}
	return count
}

func TestRunnerStateLogCountScopesRecords(t *testing.T) {
	t.Parallel()
	const runnerID = "runner-1"
	line := func(fields map[string]any) string {
		b, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	deleting := line(map[string]any{"msg": "runner_state_changed", "runner_id": runnerID, "previous_state": "WAITING_FOR_WORK", "state": "DELETING"})
	otherRunner := line(map[string]any{"msg": "runner_state_changed", "runner_id": "runner-2", "previous_state": "WARM", "state": "DELETING"})
	otherEvent := line(map[string]any{"msg": "request_state_changed", "request_id": "req-1", "runner_id": runnerID, "state": "DELETING"})
	otherState := line(map[string]any{"msg": "runner_state_changed", "runner_id": runnerID, "previous_state": "DELETING", "state": "DELETED"})
	for _, tc := range []struct {
		name  string
		lines []string
		want  int
	}{
		{"none", []string{otherState}, 0},
		{"one", []string{otherState, deleting}, 1},
		{"two", []string{deleting, otherState, deleting}, 2},
		{"ignores another runner", []string{deleting, otherRunner}, 1},
		{"ignores another event", []string{deleting, otherEvent}, 1},
		{"only unrelated records", []string{otherRunner, otherEvent}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			logs := strings.Join(tc.lines, "\n") + "\n"
			if got := runnerStateLogCount(t, logs, runnerID, "DELETING"); got != tc.want {
				t.Fatalf("count = %d, want %d", got, tc.want)
			}
		})
	}
}
