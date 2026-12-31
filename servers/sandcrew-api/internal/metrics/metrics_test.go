// SPDX-License-Identifier: FSL-1.1-ALv2

package metrics

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/servers/internal/telemetry"
)

func TestExposition(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	tel, err := telemetry.New(ctx, telemetry.Options{ServiceName: "sandcrew-api", Stdout: io.Discard, LookupEnv: func(string) (string, bool) { return "", false }})
	if err != nil {
		t.Fatal(err)
	}
	defer tel.Shutdown(context.Background())
	m, err := New(tel.MeterProvider)
	if err != nil {
		t.Fatal(err)
	}
	m.Sessions(ctx, 1, 1, 2)
	m.QueueWait(ctx, Create, time.Minute)
	m.FirstEvent(ctx, 2, time.Second)
	m.CollectorLag(ctx, 1)
	m.EventAge(ctx, time.Second)
	m.CollectorRecovery(ctx, Restart)
	m.PauseFailure(ctx, connect.CodeUnavailable)
	m.ResumeFailure(ctx, connect.CodeUnknown)
	m.SessionEnd(ctx, 5)
	m.CreationRecovery(ctx, Adopted)
	m.UnprocessableLine(ctx, Unparsable, Replay)
	m.BridgeError(ctx, 1)
	m.BridgeExecTooLarge(ctx, ExecStart)
	m.R2FlushFailure(ctx)
	m.CredentialUpdateFailure(ctx)
	w := httptest.NewRecorder()
	tel.MetricsHandler(nil).ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
	text := w.Body.String()
	for _, name := range []string{"sessions{", "queue_wait_seconds_count", "time_to_first_event_seconds_count", "collector_lag_events_count", "collector_event_age_seconds_count", "collector_recoveries_total", "pause_failures_total", "resume_failures_total", "session_ends_total", "session_creation_recoveries_total", "bridge_unprocessable_lines_total", "bridge_errors_total", "bridge_exec_too_large_total", "r2_flush_failures_total", "credential_update_failures_total"} {
		if !strings.Contains(text, "sandcrew_"+name) {
			t.Errorf("missing %s", name)
		}
	}
	for _, label := range []string{`vendor="CLAUDE_CODE"`, `state="QUEUED"`, `reason="RESTORE_FAILED"`, `result="ADOPTED"`, `source="REPLAY"`, `cause="RESTART"`, `phase="START"`} {
		if !strings.Contains(text, label) {
			t.Errorf("missing %s", label)
		}
	}
}
