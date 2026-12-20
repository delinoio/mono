// SPDX-License-Identifier: Apache-2.0

package monitor

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/resource"
	"go.opentelemetry.io/otel/sdk/trace"
)

// Init exports request spans only when the operator explicitly configures OTLP.
func Init(ctx context.Context) (func(context.Context) error, error) {
	for _, name := range []string{"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"} {
		if raw := os.Getenv(name); raw != "" {
			target, err := url.Parse(raw)
			if err != nil || (target.Scheme != "https" && target.Scheme != "http") || target.Hostname() == "" ||
				target.User != nil || target.RawQuery != "" || target.Fragment != "" {
				return nil, errors.New("invalid OTLP endpoint")
			}
		}
	}
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == "" && os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") == "" {
		return func(context.Context) error { return nil }, nil
	}
	exporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, err
	}
	provider := trace.NewTracerProvider(trace.WithBatcher(exporter), trace.WithResource(
		resource.NewSchemaless(attribute.String("service.name", "delino-gateway"))))
	otel.SetTracerProvider(provider)
	return provider.Shutdown, nil
}

// Start correlates spans with the gateway's own ID. Do not pass caller headers.
func Start(ctx context.Context, requestID string) (context.Context, func()) {
	ctx, span := otel.Tracer("delino-gateway").Start(ctx, "delino.gateway.request")
	span.SetAttributes(attribute.String("delino.gateway.request.id", requestID))
	return ctx, func() { span.End() }
}

type counts struct {
	total, errors, nanos atomic.Uint64
}

var live, mock counts

func record(v Sample) {
	c := &live
	if v.Mock {
		c = &mock
	}
	c.total.Add(1)
	if v.Failed {
		c.errors.Add(1)
	}
	if v.Latency > 0 {
		c.nanos.Add(uint64(v.Latency))
	}
}

// Metrics exposes process-local counters in Prometheus text format. Only the
// traffic class is a label, keeping cardinality fixed and hiding all tenants.
func Metrics() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		for _, m := range []struct {
			name  string
			value func(*counts) float64
		}{
			{"requests_total", func(c *counts) float64 { return float64(c.total.Load()) }},
			{"errors_total", func(c *counts) float64 { return float64(c.errors.Load()) }},
			{"request_duration_seconds_total", func(c *counts) float64 { return float64(c.nanos.Load()) / float64(time.Second) }},
		} {
			fmt.Fprintf(w, "# TYPE delino_gateway_%s counter\ndelino_gateway_%s{traffic=\"live\"} %g\ndelino_gateway_%s{traffic=\"mock\"} %g\n", m.name, m.name, m.value(&live), m.name, m.value(&mock))
		}
	})
}
