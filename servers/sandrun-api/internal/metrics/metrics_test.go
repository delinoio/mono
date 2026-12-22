// SPDX-License-Identifier: FSL-1.1-ALv2

package metrics_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/delinoio/mono/servers/internal/telemetry"
	"github.com/delinoio/mono/servers/sandrun-api/internal/metrics"
)

// Not parallel: OpenTelemetry resource detection reads the process environment.
func TestWorkGaugeLease(t *testing.T) {
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")
	t.Setenv("OTEL_SERVICE_NAME", "")
	t.Setenv("OTEL_GO_X_CARDINALITY_LIMIT", "")

	tel, err := telemetry.New(t.Context(), telemetry.Options{
		ServiceName: "sandrun-test", Stdout: io.Discard, LookupEnv: func(string) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := tel.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	m, err := metrics.New(tel.MeterProvider)
	if err != nil {
		t.Fatal(err)
	}

	scrape := func(want, absent []string) {
		t.Helper()
		recorder := httptest.NewRecorder()
		tel.MetricsHandler(nil).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("scrape HTTP status = %d", recorder.Code)
		}
		body := recorder.Body.String()
		lines := strings.Split(body, "\n")
		for _, line := range want {
			if !slices.Contains(lines, line) {
				t.Errorf("scrape lacks %q", line)
			}
		}
		for _, line := range absent {
			if strings.Contains(body, line) {
				t.Errorf("scrape includes %q", line)
			}
		}
	}

	const counter = `sandrun_webhook_deliveries_total{result="ignored",sender="github"} 1`
	const oldRequests = `sandrun_requests{kind="GITHUB_JOB",priority="HIGH",state="QUEUED"} 2`
	const oldRunners = `sandrun_runners{guest_os="LINUX",kind="GITHUB_JOB",state="BUSY"} 3`
	const newRequests = `sandrun_requests{kind="DEV_SESSION",priority="NORMAL",state="RUNNING"} 5`
	const newRunners = `sandrun_runners{guest_os="WINDOWS",kind="DEV_SESSION",state="WARM"} 6`
	gaugeNames := []string{"sandrun_requests", "sandrun_runners"}

	m.WebhookDelivery("github", "ignored")
	scrape([]string{counter}, gaugeNames)

	first, cancelFirst := context.WithCancel(t.Context())
	defer cancelFirst()
	firstRequests := map[[3]string]int64{{"GITHUB_JOB", "HIGH", "QUEUED"}: 2}
	firstRunners := map[[3]string]int64{{"GITHUB_JOB", "LINUX", "BUSY"}: 3}
	stopFirst := m.ObserveWorkGauges(first, func() (map[[3]string]int64, map[[3]string]int64) {
		return firstRequests, firstRunners
	})
	defer stopFirst()
	scrape([]string{counter, oldRequests, oldRunners}, nil)

	cancelFirst()
	// The canceled component can still be finishing its last sample.
	firstRequests = map[[3]string]int64{{"GITHUB_JOB", "HIGH", "QUEUED"}: 4}
	for range 3 {
		scrape([]string{counter}, gaugeNames)
	}

	second, cancelSecond := context.WithCancel(t.Context())
	defer cancelSecond()
	var secondRequests, secondRunners map[[3]string]int64
	stopSecond := m.ObserveWorkGauges(second, func() (map[[3]string]int64, map[[3]string]int64) {
		return secondRequests, secondRunners
	})
	defer stopSecond()
	scrape([]string{counter}, gaugeNames)

	secondRequests = map[[3]string]int64{{"DEV_SESSION", "NORMAL", "RUNNING"}: 5}
	secondRunners = map[[3]string]int64{{"DEV_SESSION", "WINDOWS", "WARM"}: 6}
	stopFirst()
	scrape([]string{counter, newRequests, newRunners}, []string{`kind="GITHUB_JOB"`})

	stopSecond()
	scrape([]string{counter}, gaugeNames)

	// The lease can end, or the registration can change, while the snapshot
	// function runs. The collection must then discard the old snapshot.
	for _, tc := range []struct {
		name     string
		retire   func(cancel context.CancelFunc, stop func())
		replaced bool
	}{
		{name: "canceled", retire: func(cancel context.CancelFunc, _ func()) { cancel() }},
		{name: "cleared", retire: func(_ context.CancelFunc, stop func()) { stop() }},
		{name: "replaced", replaced: true, retire: func(context.CancelFunc, func()) {
			m.ObserveWorkGauges(t.Context(), func() (map[[3]string]int64, map[[3]string]int64) {
				return secondRequests, secondRunners
			})
		}},
	} {
		t.Log("retirement during snapshot:", tc.name)
		ctx, cancel := context.WithCancel(t.Context())
		var stop func()
		stop = m.ObserveWorkGauges(ctx, func() (map[[3]string]int64, map[[3]string]int64) {
			tc.retire(cancel, stop)
			return map[[3]string]int64{{"GITHUB_JOB", "HIGH", "QUEUED"}: 2},
				map[[3]string]int64{{"GITHUB_JOB", "LINUX", "BUSY"}: 3}
		})
		scrape([]string{counter}, gaugeNames)
		// Cleanup of the old source keeps a replacement installed.
		stop()
		cancel()
		if tc.replaced {
			scrape([]string{counter, newRequests, newRunners}, []string{`kind="GITHUB_JOB"`})
		} else {
			scrape([]string{counter}, gaugeNames)
		}
	}
}
