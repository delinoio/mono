// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/sandflow-api/internal/db"
)

func TestWorkerEvents(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	var out bytes.Buffer
	original := slog.Default()
	defer slog.SetDefault(original)
	slog.SetDefault(slog.New(slog.NewJSONHandler(&out, nil)))
	if workerEvent([]byte(`{"fields":{"message":"upstream error"}}`)) ||
		workerEvent([]byte(`{"fields":{"message":"sandflow_run_advanced","run_id":"run","prompt":"private"}}`)) ||
		workerEvent([]byte(`{"level":"WARN","fields":{"message":"sandflow_access_deferred","workflow_id":"workflow","scheduler":true,"error":"private"}}`)) ||
		workerEvent([]byte(`{"fields":{"message":"sandflow_schedule_skipped","workflow_id":"workflow"}}`)) ||
		workerEvent([]byte(`{"level":"WARN","fields":{"message":"sandflow_attempt_pending","attempt_id":"attempt","operation":"ListSessionEvents","code":"resource_exhausted","error":"private"}}`)) ||
		workerEvent([]byte(`{"level":"WARN","fields":{"message":"sandflow_workflow_undecodable","workflow_id":"workflow","definition":"private"}}`)) ||
		workerEvent([]byte(`{"level":"WARN","fields":{"message":"sandflow_worker_failed","workflow_id":"workflow","scheduler":true,"stage":"authorize","detail":"private"}}`)) ||
		!workerEvent([]byte(`{"fields":{"message":"sandflow_worker_started"}}`)) {
		t.Fatal("incorrect worker readiness")
	}
	if strings.Contains(out.String(), "private") || strings.Contains(out.String(), "upstream") || !strings.Contains(out.String(), `"run_id":"run"`) {
		t.Fatal("unexpected worker log fields")
	}
	if !strings.Contains(out.String(), `"attempt_id":"attempt","operation":"ListSessionEvents","code":"resource_exhausted"`) {
		t.Fatal("missing structured retry fields")
	}
	if !strings.Contains(out.String(), `"msg":"sandflow_access_deferred","workflow_id":"workflow","scheduler":true`) {
		t.Fatal("missing structured access deferral fields")
	}
	if !strings.Contains(out.String(), `"msg":"sandflow_workflow_undecodable","workflow_id":"workflow"`) {
		t.Fatal("missing undecodable workflow field")
	}
	if !strings.Contains(out.String(), `"msg":"sandflow_schedule_skipped","workflow_id":"workflow"`) {
		t.Fatal("missing schedule skip event")
	}
	if !strings.Contains(out.String(), `"msg":"sandflow_worker_failed","workflow_id":"workflow","scheduler":true,"stage":"authorize"`) {
		t.Fatal("missing worker failure stage field")
	}
	if strings.Contains(out.String(), `"detail"`) {
		t.Fatal("forwarded unknown worker failure field")
	}
}

func TestWorkerTokenFailureEvents(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	var out bytes.Buffer
	original := slog.Default()
	defer slog.SetDefault(original)
	slog.SetDefault(slog.New(slog.NewJSONHandler(&out, nil)))
	for _, tc := range []struct {
		line   string
		kind   string
		status int
	}{
		{
			line:   `{"level":"WARN","fields":{"message":"logto_machine_token_failed","resource":"https://accounts.api.delino.io","scope":"accounts:product-access","kind":"status","status":401,"endpoint":"fixture-private","error":"fixture-private","client_id":"fixture-private","client_secret":"fixture-private","access_token":"fixture-private","body":"fixture-private"}}`,
			kind:   "status",
			status: 401,
		},
		{
			line: `{"level":"WARN","fields":{"message":"logto_machine_token_failed","resource":"https://accounts.api.delino.io","scope":"accounts:product-access","kind":"timeout"}}`,
			kind: "timeout",
		},
		{line: `{"fields":{"message":"logto_machine_token_failed","resource":"fixture-private","scope":"accounts:product-access","kind":"timeout"}}`},
		{line: `{"fields":{"message":"logto_machine_token_failed","resource":"https://accounts.api.delino.io","scope":"fixture-private","kind":"timeout"}}`},
		{line: `{"fields":{"message":"logto_machine_token_failed","resource":"https://accounts.api.delino.io","scope":"accounts:product-access","kind":"fixture-private"}}`},
		{line: `{"fields":{"message":"logto_machine_token_failed","resource":"https://accounts.api.delino.io","scope":"accounts:product-access","kind":"status","status":{"error":"fixture-private"}}}`},
	} {
		out.Reset()
		if workerEvent([]byte(tc.line)) {
			t.Fatal("token warning signaled worker readiness")
		}
		if tc.kind == "" {
			if out.Len() != 0 {
				t.Fatalf("invalid token event reached the service log: %s", &out)
			}
			continue
		}
		var event struct {
			Level    string `json:"level"`
			Message  string `json:"msg"`
			Resource string `json:"resource"`
			Scope    string `json:"scope"`
			Kind     string `json:"kind"`
			Status   *int   `json:"status"`
		}
		if err := json.Unmarshal(out.Bytes(), &event); err != nil {
			t.Fatalf("want one worker token warning, got %q: %v", &out, err)
		}
		if event.Level != "WARN" || event.Message != "logto_machine_token_failed" ||
			event.Resource != "https://accounts.api.delino.io" || event.Scope != "accounts:product-access" ||
			event.Kind != tc.kind || strings.Contains(out.String(), "fixture-private") {
			t.Fatalf("unexpected worker token warning: %s", &out)
		}
		if tc.status == 0 && event.Status != nil || tc.status != 0 && (event.Status == nil || *event.Status != tc.status) {
			t.Fatalf("incorrect worker token warning status: %s", &out)
		}
	}
}

func TestWorkerLifecycle(t *testing.T) {
	binary := os.Getenv("SANDFLOW_TEST_WORKER")
	if binary == "" {
		t.Skip("set SANDFLOW_TEST_WORKER to the built worker")
	}
	fixture := dbfixture.Fixture{EnvVar: "SANDFLOW_TEST_DATABASE_URL", NamePrefix: "sandflow_worker_", Migrate: func(ctx context.Context, url string, _ int64) error {
		d, err := db.Open(ctx, url)
		if err != nil {
			return err
		}
		defer d.Close()
		return d.Migrate(ctx)
	}}
	t.Setenv("DATABASE_URL", fixture.NewURL(t))
	t.Setenv("LOGTO_M2M_CLIENT_ID", "client")
	t.Setenv("LOGTO_M2M_CLIENT_SECRET", "fixture")
	t.Setenv("LOGTO_TOKEN_ENDPOINT", "http://127.0.0.1/token")
	t.Setenv("ACCOUNTS_API_URL", "http://127.0.0.1")
	t.Setenv("SANDRUN_API_URL", "http://127.0.0.1")
	t.Setenv("SANDCREW_API_URL", "http://127.0.0.1")
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	done, err := supervise(ctx, binary, stop)
	if err != nil {
		t.Fatal(err)
	}
	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not stop")
	}
	for _, key := range []string{"LOGTO_M2M_CLIENT_SECRET", "ACCOUNTS_API_URL"} {
		t.Run("missing_"+key, func(t *testing.T) {
			t.Setenv(key, "")
			ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
			defer stop()
			if _, err := supervise(ctx, binary, stop); err == nil {
				t.Fatalf("worker started without %s", key)
			}
		})
	}
}
