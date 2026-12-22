// SPDX-License-Identifier: FSL-1.1-ALv2

package billing_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// testMeter is an OpenTelemetry meter provider whose metrics the tests read
// directly.
type testMeter struct {
	*sdkmetric.MeterProvider
	reader *sdkmetric.ManualReader
}

func newTestMeter(t *testing.T) *testMeter {
	reader := sdkmetric.NewManualReader()
	m := &testMeter{MeterProvider: sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)), reader: reader}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })
	return m
}

func (m *testMeter) collect(t *testing.T, name string) metricdata.Aggregation {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := m.reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	for _, scope := range rm.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name == name {
				return metric.Data
			}
		}
	}
	return nil
}

// gauge returns the last value of the gauge name with attrs, and false when
// the gauge has no such value.
func (m *testMeter) gauge(t *testing.T, name string, attrs ...attribute.KeyValue) (float64, bool) {
	t.Helper()
	want := attribute.NewSet(attrs...)
	switch data := m.collect(t, name).(type) {
	case nil:
	case metricdata.Gauge[int64]:
		for _, dp := range data.DataPoints {
			if dp.Attributes.Equals(&want) {
				return float64(dp.Value), true
			}
		}
	case metricdata.Gauge[float64]:
		for _, dp := range data.DataPoints {
			if dp.Attributes.Equals(&want) {
				return dp.Value, true
			}
		}
	default:
		t.Fatalf("%s is %T, not a gauge", name, data)
	}
	return 0, false
}

func (m *testMeter) counter(t *testing.T, name string, attrs ...attribute.KeyValue) int64 {
	t.Helper()
	data := m.collect(t, name)
	if data == nil {
		return 0
	}
	sum, ok := data.(metricdata.Sum[int64])
	if !ok || !sum.IsMonotonic {
		t.Fatalf("%s is %T, want an int64 counter", name, data)
	}
	want := attribute.NewSet(attrs...)
	for _, dp := range sum.DataPoints {
		if dp.Attributes.Equals(&want) {
			return dp.Value
		}
	}
	return 0
}

// TestOutboxGaugeScope covers what the outbox depth and report lag gauges
// measure and how their HELP text describes it: only rows of a supported
// meter without a local acknowledgement. An older row of an unsupported meter
// does not raise the lag.
func TestOutboxGaugeScope(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(time.Hour))
	_, client := newFakeAccounts(t)
	reg := newTestMeter(t)
	m := f.metering(client, func(o *billing.Options) { o.Metrics = reg })
	f.seedOutbox(t, org1, unknownMeter, t0.Add(-time.Hour), 1)
	f.seedOutbox(t, org1, relay, t0, 1)
	if err := m.RefreshMetrics(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := gauge(t, reg, "ownsand_billing_usage_report_lag"); got != (55 * time.Minute).Seconds() {
		t.Fatalf("report lag = %v, want the lag of the supported window", got)
	}

	var rm metricdata.ResourceMetrics
	if err := reg.reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	help := map[string]string{}
	for _, scope := range rm.ScopeMetrics {
		for _, metric := range scope.Metrics {
			help[metric.Name] = metric.Description
		}
	}
	for name, wants := range map[string][]string{
		"ownsand_billing_usage_outbox_depth": {"supported (OwnSand) meters", "local acknowledgement"},
		"ownsand_billing_usage_report_lag": {
			"supported (OwnSand) meter", "local acknowledgement", "ownsand_billing_usage_outbox_unsupported_depth",
		},
	} {
		for _, want := range wants {
			if !strings.Contains(help[name], want) {
				t.Errorf("HELP of %s = %q, want it to contain %q", name, help[name], want)
			}
		}
	}
}
