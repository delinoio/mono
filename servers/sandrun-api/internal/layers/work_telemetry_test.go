// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestCancelRequestTelemetryAfterCommit(t *testing.T) {
	t.Parallel()
	w, reader := newWorkTelemetryWorld(t)
	owner := w.env.User(w.org.Owner)
	profileID := w.createProfile(t, devProfileProto("dev", 0, sandrunv1.Priority_PRIORITY_NORMAL))
	session := w.createSession(t, owner, profileID)
	id := session.GetDevSessionId()
	w.env.Clock.Advance(7 * time.Second)

	cancel := func() (*connect.Response[sandrunv1.CancelRequestResponse], error) {
		return owner.Work.CancelRequest(t.Context(), connect.NewRequest(&sandrunv1.CancelRequestRequest{
			OrganizationId: w.org.ID, RequestId: id,
		}))
	}
	const action = sandrunv1.AuditAction_AUDIT_ACTION_REQUEST_CANCELED
	const queued = sandrunv1.RequestState_REQUEST_STATE_QUEUED
	const canceled = sandrunv1.RequestState_REQUEST_STATE_CANCELED
	const userCanceled = sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER
	endedLabels := workLabels("state", "CANCELED", "end_reason", "CANCELED_BY_USER")
	queueLabels := workLabels("priority", "NORMAL")
	assertSignals := func(wantCount uint64, wantWait float64) {
		t.Helper()
		if got := countAudit(t, w.env, w.org.ID, action); uint64(got) != wantCount {
			t.Fatalf("cancel audit count = %d, want %d", got, wantCount)
		}
		if got := transitionLogs(t, w, id, "request_state_changed", "QUEUED", "CANCELED"); uint64(got) != wantCount {
			t.Fatalf("queued cancellation logs = %d, want %d", got, wantCount)
		}
		if wantCount > 0 {
			requireTransitionReason(t, w, id, "request_state_changed", "QUEUED", "CANCELED", "CANCELED_BY_USER")
		}
		assertWorkMetric(t, reader, "sandrun_requests_ended", endedLabels, wantCount, 0)
		assertWorkMetric(t, reader, "sandrun_request_queue_wait_seconds", queueLabels, wantCount, wantWait)
	}

	execTelemetrySQL(t, w, fmt.Sprintf("ALTER TABLE audit_events ADD CONSTRAINT reject_cancel CHECK (action <> %d)", action))
	_, err := cancel()
	wantCode(t, "cancel with rejected audit insert", err, connect.CodeInternal)
	if got := w.session(t, id).GetState(); got != queued {
		t.Fatalf("request state after the rejected insert = %v, want QUEUED", got)
	}
	assertSignals(0, 0)
	execTelemetrySQL(t, w, "ALTER TABLE audit_events DROP CONSTRAINT reject_cancel")

	execTelemetrySQL(t, w, fmt.Sprintf(`
		CREATE FUNCTION reject_cancel_commit() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'injected cancellation commit failure' USING ERRCODE = '23514';
		END;
		$$;
		CREATE CONSTRAINT TRIGGER reject_cancel_commit AFTER INSERT ON audit_events
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.action = %d)
			EXECUTE FUNCTION reject_cancel_commit();`, action))
	_, err = cancel()
	wantCode(t, "cancel with deferred audit failure", err, connect.CodeInternal)
	if got := w.session(t, id).GetState(); got != queued {
		t.Fatalf("request state after the rejected commit = %v, want QUEUED", got)
	}
	assertSignals(0, 0)
	execTelemetrySQL(t, w, "DROP TRIGGER reject_cancel_commit ON audit_events")

	result, err := cancel()
	if err != nil {
		t.Fatal(err)
	}
	if r := result.Msg.GetRequest(); r.GetState() != canceled || r.GetEndReason() != userCanceled {
		t.Fatalf("cancel retry returned %v", r)
	}
	if got := w.session(t, id).GetState(); got != canceled {
		t.Fatalf("persisted request state = %v, want CANCELED", got)
	}
	assertSignals(1, 7)
	t.Log("Statement and commit failures each left the request queued with zero audits, cancellation logs, ended events and queue-wait samples. The retry persisted CANCELED_BY_USER and emitted one of each.")
}

func TestRequestStartTelemetryAfterCommit(t *testing.T) {
	t.Parallel()
	w, reader := newWorkTelemetryWorld(t)
	profileID := w.createProfile(t, devProfileProto("dev", 0, sandrunv1.Priority_PRIORITY_NORMAL))
	id := w.createSession(t, w.env.User(w.org.Owner), profileID).GetDevSessionId()
	failCommit := rejectWorkTransitionCommit(t, w, "requests",
		int16(sandrunv1.RequestState_REQUEST_STATE_QUEUED), int16(sandrunv1.RequestState_REQUEST_STATE_STARTING))
	w.env.Clock.Advance(7 * time.Second)
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateError = nil })
	waitForRejectedWorkCommit(t, w)
	if got := w.session(t, id).GetState(); got != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("request state after rollback = %v, want QUEUED", got)
	}
	assertWorkMetric(t, reader, "sandrun_request_queue_wait_seconds", workLabels("priority", "NORMAL"), 0, 0)
	if got := transitionLogs(t, w, id, "request_state_changed", "QUEUED", "STARTING"); got != 0 {
		t.Fatalf("request start logs after rollback = %d", got)
	}

	failCommit()
	w.waitState(t, id, sandrunv1.RequestState_REQUEST_STATE_STARTING)
	eventually(t, "post-commit request start log", func() bool {
		return transitionLogs(t, w, id, "request_state_changed", "QUEUED", "STARTING") == 1 &&
			workMetricCount(t, reader, "sandrun_request_queue_wait_seconds", workLabels("priority", "NORMAL")) == 1
	})
	assertWorkMetric(t, reader, "sandrun_request_queue_wait_seconds", workLabels("priority", "NORMAL"), 1, 7)
	requireTransitionReason(t, w, id, "request_state_changed", "QUEUED", "STARTING", "NONE")
	t.Log("A rejected start commit left the request queued with zero start logs and samples. The committed retry produced one start log and a 7-second queue-wait sample.")
}

func TestRunnerReadinessTelemetryAfterCommit(t *testing.T) {
	t.Parallel()
	w, reader := newWorkTelemetryWorld(t)
	const preparing = sandrunv1.RunnerState_RUNNER_STATE_PREPARING
	const warm = sandrunv1.RunnerState_RUNNER_STATE_WARM
	failCommit := rejectWorkTransitionCommit(t, w, "runners", int16(preparing), int16(warm))
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateError = nil })
	profileID := w.createProfile(t, devProfileProto("warm", 1, sandrunv1.Priority_PRIORITY_NORMAL))
	var sandboxID, runnerID string
	eventually(t, "warm reservation", func() bool {
		sandboxes := w.fake.Sandboxes(w.osOrg)
		if len(sandboxes) != 1 {
			return false
		}
		sandboxID = sandboxes[0].GetSandboxId()
		runnerID = sandboxes[0].GetLabels()["sandrun.runner-id"]
		return true
	})
	w.env.Clock.Advance(13 * time.Second)
	w.fake.SetRunning(w.osOrg, sandboxID)
	waitForRejectedWorkCommit(t, w)

	var state sandrunv1.RunnerState
	var readyTime *time.Time
	readRunner := func() {
		t.Helper()
		if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT state, ready_time FROM runners WHERE runner_id = $1", runnerID).Scan(&state, &readyTime); err != nil {
			t.Fatal(err)
		}
	}
	readRunner()
	if state != preparing || readyTime != nil {
		t.Fatalf("runner after rollback = %s, ready_time %v, want PREPARING and no timestamp", state, readyTime)
	}
	assertWorkMetric(t, reader, "sandrun_runner_start_seconds", workLabels("guest_os", "LINUX"), 0, 0)
	if got := transitionLogs(t, w, runnerID, "runner_state_changed", "PREPARING", "WARM"); got != 0 {
		t.Fatalf("runner readiness logs after rollback = %d", got)
	}

	failCommit()
	eventually(t, "runner readiness commit and log", func() bool {
		readRunner()
		return state == warm && readyTime != nil &&
			transitionLogs(t, w, runnerID, "runner_state_changed", "PREPARING", "WARM") == 1 &&
			workMetricCount(t, reader, "sandrun_runner_start_seconds", workLabels("guest_os", "LINUX")) == 1
	})
	assertWorkMetric(t, reader, "sandrun_runner_start_seconds", workLabels("guest_os", "LINUX"), 1, 13)
	requireTransitionReason(t, w, runnerID, "runner_state_changed", "PREPARING", "WARM", "NONE")

	// Leave no capacity for a replacement, so the metric stays specific to this runner.
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.MaxSandboxes = 1 })
	session := w.createSession(t, w.env.User(w.org.Owner), profileID)
	w.waitState(t, session.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	eventually(t, "busy transition of the same runner", func() bool {
		return transitionLogs(t, w, runnerID, "runner_state_changed", "WARM", "BUSY") == 1 &&
			transitionLogs(t, w, session.GetDevSessionId(), "request_state_changed", "STARTING", "RUNNING") == 1
	})
	assertWorkMetric(t, reader, "sandrun_runner_start_seconds", workLabels("guest_os", "LINUX"), 1, 13)
	requireTransitionReason(t, w, runnerID, "runner_state_changed", "WARM", "BUSY", "NONE")
	requireTransitionReason(t, w, session.GetDevSessionId(), "request_state_changed", "STARTING", "RUNNING", "NONE")
	t.Log("A rejected readiness commit left the runner PREPARING with no ready_time, WARM log or startup sample. The retry produced one WARM log and a 13-second startup sample. BUSY added no startup sample.")
}

func newWorkTelemetryWorld(t *testing.T, opts ...testenv.Option) (*workWorld, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	w := &workWorld{
		world: newWorld(t, append([]testenv.Option{func(o *app.Options) { o.Metrics = provider }}, opts...)...),
		osOrg: api.NewID(),
	}
	w.fake.AddOrg(w.osOrg, ownsandKey('a'))
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("no device has free capacity"))
		o.StartRunning = false
	})
	if _, err := w.setLink(w.org.Admin, w.osOrg, ownsandKey('a')); err != nil {
		t.Fatal(err)
	}
	return w, reader
}

func execTelemetrySQL(t *testing.T, w *workWorld, sql string) {
	t.Helper()
	if _, err := w.env.DB.Pool.Exec(t.Context(), sql); err != nil {
		t.Fatal(err)
	}
}

func rejectWorkTransitionCommit(t *testing.T, w *workWorld, table string, from, to int16) func() {
	t.Helper()
	execTelemetrySQL(t, w, fmt.Sprintf(`
		CREATE FUNCTION reject_work_commit() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'injected work transition commit failure' USING ERRCODE = '23514';
		END;
		$$;
		CREATE CONSTRAINT TRIGGER reject_work_commit AFTER UPDATE ON %s
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (OLD.state = %d AND NEW.state = %d)
			EXECUTE FUNCTION reject_work_commit();`, table, from, to))
	return func() {
		t.Helper()
		execTelemetrySQL(t, w, "DROP TRIGGER reject_work_commit ON "+table)
	}
}

func waitForRejectedWorkCommit(t *testing.T, w *workWorld) {
	t.Helper()
	eventually(t, "logged injected commit error", func() bool {
		return strings.Contains(w.env.Logs.String(), "injected work transition commit failure")
	})
}

// transitionLogRecords returns every log record in logs that claims the
// transition of the entity id from state from to state to, whatever its end
// reason is. Counting by entity, event and state pair only keeps a premature
// record with a wrong or missing end_reason visible to the rollback checks.
func transitionLogRecords(t *testing.T, logs, id, msg, from, to string) []map[string]any {
	t.Helper()
	idKey := "request_id"
	if msg == "runner_state_changed" {
		idKey = "runner_id"
	}
	var records []map[string]any
	for line := range strings.SplitSeq(logs, "\n") {
		if !strings.Contains(line, msg) || !strings.Contains(line, id) {
			continue
		}
		var log map[string]any
		if err := json.Unmarshal([]byte(line), &log); err != nil {
			t.Fatal(err)
		}
		if log["msg"] == msg && log[idKey] == id && log["previous_state"] == from && log["state"] == to {
			records = append(records, log)
		}
	}
	return records
}

// transitionLogs counts the transition records of one entity and state pair
// regardless of their end reason. Rollback and exactly-once checks use it so
// that a phantom record cannot hide behind a mislabeled end reason.
func transitionLogs(t *testing.T, w *workWorld, id, msg, from, to string) int {
	t.Helper()
	return len(transitionLogRecords(t, w.env.Logs.String(), id, msg, from, to))
}

// checkTransitionReason reports whether records hold exactly one record and
// that record carries the end reason want. A record without an end_reason
// field fails the check.
func checkTransitionReason(records []map[string]any, want string) error {
	if len(records) != 1 {
		return fmt.Errorf("transition records = %d, want exactly 1", len(records))
	}
	reason, ok := records[0]["end_reason"]
	if !ok {
		return fmt.Errorf("transition record has no end_reason, want %q", want)
	}
	if reason != want {
		return fmt.Errorf("transition record end_reason = %v, want %q", reason, want)
	}
	return nil
}

// requireTransitionReason asserts that the entity logged the state pair once
// and that the single record carries the expected end reason.
func requireTransitionReason(t *testing.T, w *workWorld, id, msg, from, to, wantReason string) {
	t.Helper()
	if err := checkTransitionReason(transitionLogRecords(t, w.env.Logs.String(), id, msg, from, to), wantReason); err != nil {
		t.Fatalf("%s %s %s->%s: %v", msg, id, from, to, err)
	}
}

func TestTransitionLogHelperDetectsMislabeledRecords(t *testing.T) {
	t.Parallel()
	const (
		requestMsg = "request_state_changed"
		runnerMsg  = "runner_state_changed"
		id         = "req-1"
	)
	record := func(msg, idKey, id, from, to string, reason any) string {
		fields := map[string]any{"msg": msg, idKey: id, "previous_state": from, "state": to}
		if reason != nil {
			fields["end_reason"] = reason
		}
		line, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		return string(line)
	}
	logs := func(lines ...string) string { return strings.Join(lines, "\n") + "\n" }
	correct := record(requestMsg, "request_id", id, "QUEUED", "CANCELED", "CANCELED_BY_USER")
	wrongReason := record(requestMsg, "request_id", id, "QUEUED", "CANCELED", "TIMED_OUT")
	missingReason := record(requestMsg, "request_id", id, "QUEUED", "CANCELED", nil)

	count := func(logs string) int {
		return len(transitionLogRecords(t, logs, id, requestMsg, "QUEUED", "CANCELED"))
	}
	reasonErr := func(logs string) error {
		return checkTransitionReason(transitionLogRecords(t, logs, id, requestMsg, "QUEUED", "CANCELED"), "CANCELED_BY_USER")
	}

	t.Run("a phantom record counts whatever its end reason is", func(t *testing.T) {
		t.Parallel()
		for name, line := range map[string]string{"wrong reason": wrongReason, "missing reason": missingReason, "correct reason": correct} {
			if got := count(logs(line)); got != 1 {
				t.Errorf("%s: records = %d, want 1", name, got)
			}
		}
	})
	t.Run("a mislabeled record fails the reason check", func(t *testing.T) {
		t.Parallel()
		for name, line := range map[string]string{"wrong reason": wrongReason, "missing reason": missingReason} {
			if err := reasonErr(logs(line)); err == nil {
				t.Errorf("%s: reason check passed, want a failure", name)
			}
		}
	})
	t.Run("a correct later record does not hide an earlier phantom", func(t *testing.T) {
		t.Parallel()
		for name, phantom := range map[string]string{"wrong reason": wrongReason, "missing reason": missingReason} {
			both := logs(phantom, correct)
			if got := count(both); got != 2 {
				t.Errorf("%s: records = %d, want 2", name, got)
			}
			if err := reasonErr(both); err == nil {
				t.Errorf("%s: reason check passed with two records, want a failure", name)
			}
		}
	})
	t.Run("one correctly labeled record passes the reason check", func(t *testing.T) {
		t.Parallel()
		if got := count(logs(correct)); got != 1 {
			t.Errorf("records = %d, want 1", got)
		}
		if err := reasonErr(logs(correct)); err != nil {
			t.Errorf("reason check failed: %v", err)
		}
		if err := reasonErr(logs()); err == nil {
			t.Error("reason check passed with no record, want a failure")
		}
	})
	t.Run("unrelated state pairs, entities and events stay out of the count", func(t *testing.T) {
		t.Parallel()
		unrelated := logs(
			record(requestMsg, "request_id", id, "QUEUED", "STARTING", "NONE"),
			record(requestMsg, "request_id", id, "STARTING", "CANCELED", "CANCELED_BY_USER"),
			record(requestMsg, "request_id", "req-2", "QUEUED", "CANCELED", "CANCELED_BY_USER"),
			record(runnerMsg, "runner_id", id, "QUEUED", "CANCELED", "CANCELED_BY_USER"),
			"not a transition log line",
		)
		if got := count(unrelated); got != 0 {
			t.Errorf("records = %d, want 0", got)
		}
	})
}

func workLabels(pairs ...string) attribute.Set {
	attrs := []attribute.KeyValue{attribute.String("kind", "DEV_SESSION")}
	for i := 0; i < len(pairs); i += 2 {
		attrs = append(attrs, attribute.String(pairs[i], pairs[i+1]))
	}
	return attribute.NewSet(attrs...)
}

func workMetricCount(t *testing.T, reader *sdkmetric.ManualReader, name string, labels attribute.Set) uint64 {
	t.Helper()
	count, _ := workMetric(t, reader, name, labels)
	return count
}

func assertWorkMetric(t *testing.T, reader *sdkmetric.ManualReader, name string, labels attribute.Set, wantCount uint64, wantSum float64) {
	t.Helper()
	count, sum := workMetric(t, reader, name, labels)
	if count != wantCount || sum != wantSum {
		t.Fatalf("%s count = %d, sum = %g, want %d and %g", name, count, sum, wantCount, wantSum)
	}
}

func workMetric(t *testing.T, reader *sdkmetric.ManualReader, name string, labels attribute.Set) (uint64, float64) {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &collected); err != nil {
		t.Fatal(err)
	}
	var count uint64
	var sum float64
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != name {
				continue
			}
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, p := range data.DataPoints {
					if !p.Attributes.Equals(&labels) {
						t.Fatalf("%s unexpected labels %v", name, p.Attributes.ToSlice())
					}
					count += uint64(p.Value)
				}
			case metricdata.Histogram[float64]:
				for _, p := range data.DataPoints {
					if !p.Attributes.Equals(&labels) {
						t.Fatalf("%s unexpected labels %v", name, p.Attributes.ToSlice())
					}
					count += p.Count
					sum += p.Sum
				}
			default:
				t.Fatalf("%s unexpected aggregation %T", name, data)
			}
		}
	}
	return count, sum
}

const commitFaultMarker = "work-commit-fault-marker"

// markWorkTransition makes the server send commitFaultMarker in a NOTICE when
// a row of table moves from state from to state to, so that dbtest.CommitFault
// disrupts only the COMMIT of that transition.
func markWorkTransition(t *testing.T, w *workWorld, table string, from, to int16) {
	t.Helper()
	execTelemetrySQL(t, w, fmt.Sprintf(`
		CREATE FUNCTION mark_work_commit() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE NOTICE '%s';
			RETURN NULL;
		END;
		$$;
		CREATE TRIGGER mark_work_commit AFTER UPDATE ON %s
			FOR EACH ROW WHEN (OLD.state = %d AND NEW.state = %d)
			EXECUTE FUNCTION mark_work_commit();`, commitFaultMarker, table, from, to))
}

func TestCancelRequestTelemetryUncertainCommit(t *testing.T) {
	t.Parallel()
	fault := dbtest.NewCommitFault(commitFaultMarker)
	w, reader := newWorkTelemetryWorld(t, testenv.WithCommitFault(t, fault))
	owner := w.env.User(w.org.Owner)
	profileID := w.createProfile(t, devProfileProto("dev", 0, sandrunv1.Priority_PRIORITY_NORMAL))
	markWorkTransition(t, w, "requests",
		int16(sandrunv1.RequestState_REQUEST_STATE_QUEUED), int16(sandrunv1.RequestState_REQUEST_STATE_CANCELED))
	endedLabels := workLabels("state", "CANCELED", "end_reason", "CANCELED_BY_USER")
	queueLabels := workLabels("priority", "NORMAL")
	cancel := func(id string) error {
		_, err := owner.Work.CancelRequest(t.Context(), connect.NewRequest(&sandrunv1.CancelRequestRequest{
			OrganizationId: w.org.ID, RequestId: id,
		}))
		return err
	}

	// The connection breaks before COMMIT reaches the server: the request stays
	// queued and the settled outcome is "aborted", so nothing is emitted.
	aborted := w.createSession(t, owner, profileID).GetDevSessionId()
	w.env.Clock.Advance(7 * time.Second)
	fault.Arm(dbtest.CommitFaultDropBeforeCommit)
	if err := cancel(aborted); err == nil {
		t.Fatal("cancel succeeded although the commit connection broke")
	}
	if got := w.session(t, aborted).GetState(); got != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("request state after the aborted commit = %v, want QUEUED", got)
	}
	assertWorkMetric(t, reader, "sandrun_requests_ended", endedLabels, 0, 0)
	assertWorkMetric(t, reader, "sandrun_request_queue_wait_seconds", queueLabels, 0, 0)
	if got := transitionLogs(t, w, aborted, "request_state_changed", "QUEUED", "CANCELED"); got != 0 {
		t.Fatalf("cancellation logs after the aborted commit = %d", got)
	}

	// PostgreSQL commits but the reply is lost: the telemetry appears once.
	fault.Arm(dbtest.CommitFaultLoseReply)
	if err := cancel(aborted); err == nil {
		t.Fatal("cancel returned success although the commit reply was lost")
	}
	if got := w.session(t, aborted).GetState(); got != sandrunv1.RequestState_REQUEST_STATE_CANCELED {
		t.Fatalf("request state after the lost reply = %v, want CANCELED", got)
	}
	if fault.Fired() != 2 {
		t.Fatalf("fault fired %d times, want 2", fault.Fired())
	}
	assertWorkMetric(t, reader, "sandrun_requests_ended", endedLabels, 1, 0)
	assertWorkMetric(t, reader, "sandrun_request_queue_wait_seconds", queueLabels, 1, 7)
	if got := transitionLogs(t, w, aborted, "request_state_changed", "QUEUED", "CANCELED"); got != 1 {
		t.Fatalf("cancellation logs after the lost reply = %d, want 1", got)
	}
	requireTransitionReason(t, w, aborted, "request_state_changed", "QUEUED", "CANCELED", "CANCELED_BY_USER")

	// The retry observes the committed state and registers nothing again.
	wantCode(t, "retry after the lost reply", cancel(aborted), connect.CodeFailedPrecondition)
	assertWorkMetric(t, reader, "sandrun_requests_ended", endedLabels, 1, 0)
	assertWorkMetric(t, reader, "sandrun_request_queue_wait_seconds", queueLabels, 1, 7)
	if got := transitionLogs(t, w, aborted, "request_state_changed", "QUEUED", "CANCELED"); got != 1 {
		t.Fatalf("cancellation logs after the retry = %d, want 1", got)
	}
	requireTransitionReason(t, w, aborted, "request_state_changed", "QUEUED", "CANCELED", "CANCELED_BY_USER")
	t.Log("A connection lost before COMMIT left the request queued with no telemetry. A lost COMMIT reply left it canceled with one ended event, one queue-wait sample and one log. The retry added none.")
}

func TestRunnerReadinessTelemetryUncertainCommit(t *testing.T) {
	t.Parallel()
	fault := dbtest.NewCommitFault(commitFaultMarker)
	w, reader := newWorkTelemetryWorld(t, testenv.WithCommitFault(t, fault))
	const preparing = sandrunv1.RunnerState_RUNNER_STATE_PREPARING
	const warm = sandrunv1.RunnerState_RUNNER_STATE_WARM
	markWorkTransition(t, w, "runners", int16(preparing), int16(warm))
	fault.Arm(dbtest.CommitFaultLoseReply)
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateError = nil })
	w.createProfile(t, devProfileProto("warm", 1, sandrunv1.Priority_PRIORITY_NORMAL))
	var sandboxID, runnerID string
	eventually(t, "warm reservation", func() bool {
		sandboxes := w.fake.Sandboxes(w.osOrg)
		if len(sandboxes) != 1 {
			return false
		}
		sandboxID = sandboxes[0].GetSandboxId()
		runnerID = sandboxes[0].GetLabels()["sandrun.runner-id"]
		return true
	})
	w.env.Clock.Advance(13 * time.Second)
	w.fake.SetRunning(w.osOrg, sandboxID)
	eventually(t, "lost readiness commit reply", func() bool { return fault.Fired() == 1 })
	eventually(t, "readiness telemetry after the lost reply", func() bool {
		return transitionLogs(t, w, runnerID, "runner_state_changed", "PREPARING", "WARM") == 1 &&
			workMetricCount(t, reader, "sandrun_runner_start_seconds", workLabels("guest_os", "LINUX")) == 1
	})
	var state sandrunv1.RunnerState
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT state FROM runners WHERE runner_id = $1", runnerID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != warm {
		t.Fatalf("runner state = %s, want WARM", state)
	}
	// Later passes see WARM and must not register the transition again.
	w.env.Clock.Advance(time.Second)
	time.Sleep(time.Second)
	assertWorkMetric(t, reader, "sandrun_runner_start_seconds", workLabels("guest_os", "LINUX"), 1, 13)
	if got := transitionLogs(t, w, runnerID, "runner_state_changed", "PREPARING", "WARM"); got != 1 {
		t.Fatalf("readiness logs = %d, want 1", got)
	}
	requireTransitionReason(t, w, runnerID, "runner_state_changed", "PREPARING", "WARM", "NONE")
	t.Log("A lost readiness COMMIT reply left the runner WARM with one WARM log and one 13-second startup sample, and later passes added none.")
}
