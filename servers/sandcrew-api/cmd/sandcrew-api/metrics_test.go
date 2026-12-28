// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/delinoio/mono/servers/internal/telemetry"
)

const metricsWriteFailure = "fixture metrics write failure"

type failingMetricsWriter struct{ http.ResponseWriter }

func (failingMetricsWriter) Write([]byte) (int, error) {
	return 0, errors.New(metricsWriteFailure)
}

func TestMetricsHandlerLogsWriteError(t *testing.T) {
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")
	var logs bytes.Buffer
	tel, err := telemetry.New(t.Context(), telemetry.Options{
		ServiceName: "metrics-test",
		Stdout:      &logs,
		LookupEnv:   func(string) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tel.Shutdown(t.Context())

	writer := failingMetricsWriter{httptest.NewRecorder()}
	newMetricsHandler(tel).ServeHTTP(writer, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if output := logs.String(); strings.Count(output, metricsWriteFailure) != 1 || !strings.Contains(output, `"level":"ERROR"`) {
		t.Errorf("logged %q; want one error-level record for %q", output, metricsWriteFailure)
	}
}
