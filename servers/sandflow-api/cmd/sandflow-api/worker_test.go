// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/sandflow-api/internal/db"
)

func TestWorkerEvents(t *testing.T) {
	var out bytes.Buffer
	original := slog.Default()
	defer slog.SetDefault(original)
	slog.SetDefault(slog.New(slog.NewJSONHandler(&out, nil)))
	if workerEvent([]byte(`{"fields":{"message":"upstream error"}}`)) ||
		workerEvent([]byte(`{"fields":{"message":"sandflow_run_advanced","run_id":"run","prompt":"private"}}`)) ||
		workerEvent([]byte(`{"fields":{"message":"sandflow_schedule_skipped","workflow_id":"workflow","prompt":"private"}}`)) ||
		workerEvent([]byte(`{"level":"WARN","fields":{"message":"sandflow_attempt_pending","attempt_id":"attempt","operation":"ListSessionEvents","code":"resource_exhausted","error":"private"}}`)) ||
		!workerEvent([]byte(`{"fields":{"message":"sandflow_worker_started"}}`)) {
		t.Fatal("incorrect worker readiness")
	}
	if strings.Contains(out.String(), "private") || strings.Contains(out.String(), "upstream") || !strings.Contains(out.String(), `"run_id":"run"`) {
		t.Fatal("unexpected worker log fields")
	}
	if !strings.Contains(out.String(), `"attempt_id":"attempt","operation":"ListSessionEvents","code":"resource_exhausted"`) {
		t.Fatal("missing structured retry fields")
	}
	if !strings.Contains(out.String(), `"msg":"sandflow_schedule_skipped","workflow_id":"workflow"`) {
		t.Fatal("missing structured schedule skip event")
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
	t.Setenv("LOGTO_M2M_CLIENT_SECRET", "")
	ctx, stop = context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	if _, err := supervise(ctx, binary, stop); err == nil {
		t.Fatal("worker started without credentials")
	}
}
