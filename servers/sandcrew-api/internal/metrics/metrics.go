// SPDX-License-Identifier: FSL-1.1-ALv2

// Package metrics exposes bounded OpenTelemetry dimensions to Prometheus.
package metrics

import (
	"context"
	"errors"
	"strings"
	"time"

	"connectrpc.com/connect"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

type Metrics struct {
	sessions                           metric.Int64Gauge
	queue, first, age                  metric.Float64Histogram
	lag                                metric.Int64Histogram
	recoveries, pause, resume, ends    metric.Int64Counter
	creation, lines, bridge, oversized metric.Int64Counter
	r2, credentials                    metric.Int64Counter
}

func New(provider metric.MeterProvider) (*Metrics, error) {
	meter := provider.Meter("github.com/delinoio/mono/servers/sandcrew-api")
	var errs []error
	counter := func(name string) metric.Int64Counter {
		// The Prometheus exporter supplies the _total suffix.
		c, err := meter.Int64Counter("sandcrew_" + name)
		errs = append(errs, err)
		return c
	}
	duration := func(name string) metric.Float64Histogram {
		h, err := meter.Float64Histogram("sandcrew_"+name+"_seconds", metric.WithUnit("s"), metric.WithExplicitBucketBoundaries(.1, .5, 1, 5, 15, 30, 60, 120, 300, 600, 1800, 3600, 14400))
		errs = append(errs, err)
		return h
	}
	m := &Metrics{}
	var err error
	m.sessions, err = meter.Int64Gauge("sandcrew_sessions")
	errs = append(errs, err)
	m.lag, err = meter.Int64Histogram("sandcrew_collector_lag_events", metric.WithExplicitBucketBoundaries(0, 1, 5, 10, 50, 100, 500, 1000, 5000, 10000))
	errs = append(errs, err)
	m.queue = duration("queue_wait")
	m.first = duration("time_to_first_event")
	m.age = duration("collector_event_age")
	m.recoveries = counter("collector_recoveries")
	m.pause = counter("pause_failures")
	m.resume = counter("resume_failures")
	m.ends = counter("session_ends")
	m.creation = counter("session_creation_recoveries")
	m.lines = counter("bridge_unprocessable_lines")
	m.bridge = counter("bridge_errors")
	m.oversized = counter("bridge_exec_too_large")
	m.r2 = counter("r2_flush_failures")
	m.credentials = counter("credential_update_failures")
	return m, errors.Join(errs...)
}

type Phase uint8

const (
	Create Phase = iota
	Resume
)

type ExecPhase uint8

const (
	ExecCreate ExecPhase = iota
	ExecStart
	ExecResume
)

type Recovery uint8

const (
	Truncated Recovery = iota
	ExecEnded
	SequenceGap
	Restart
)

type CreationResult uint8

const (
	Adopted CreationResult = iota
	NotCreated
	CleanedUp
	MemberLeft
)

type LineReason uint8

const (
	LineTooLong LineReason = iota
	Unparsable
)

type Source uint8

const (
	Stream Source = iota
	Replay
)

func label(name string, index int, values ...string) attribute.KeyValue {
	if index < 0 || index >= len(values) {
		return attribute.String(name, "UNSPECIFIED")
	}
	return attribute.String(name, values[index])
}
func enum(name, value, prefix string) attribute.KeyValue {
	if !strings.HasPrefix(value, prefix) {
		return attribute.String(name, "UNSPECIFIED")
	}
	return attribute.String(name, strings.TrimPrefix(value, prefix))
}
func vendor(v pb.AgentVendor) attribute.KeyValue { return enum("vendor", v.String(), "AGENT_VENDOR_") }
func (m *Metrics) Sessions(ctx context.Context, state pb.SessionState, v pb.AgentVendor, n int64) {
	m.sessions.Record(ctx, n, metric.WithAttributes(enum("state", state.String(), "SESSION_STATE_"), vendor(v)))
}
func (m *Metrics) QueueWait(ctx context.Context, p Phase, d time.Duration) {
	m.queue.Record(ctx, d.Seconds(), metric.WithAttributes(label("phase", int(p), "CREATE", "RESUME")))
}
func (m *Metrics) FirstEvent(ctx context.Context, v pb.AgentVendor, d time.Duration) {
	m.first.Record(ctx, d.Seconds(), metric.WithAttributes(vendor(v)))
}
func (m *Metrics) CollectorLag(ctx context.Context, n int64)     { m.lag.Record(ctx, n) }
func (m *Metrics) EventAge(ctx context.Context, d time.Duration) { m.age.Record(ctx, d.Seconds()) }
func (m *Metrics) CollectorRecovery(ctx context.Context, c Recovery) {
	m.recoveries.Add(ctx, 1, metric.WithAttributes(label("cause", int(c), "OUTPUT_TRUNCATED", "EXEC_ENDED", "SEQUENCE_GAP", "RESTART")))
}
func reason(code connect.Code) metric.AddOption {
	if code < connect.CodeCanceled || code > connect.CodeUnauthenticated {
		code = connect.CodeUnknown
	}
	return metric.WithAttributes(attribute.String("reason", strings.ToUpper(code.String())))
}
func (m *Metrics) PauseFailure(ctx context.Context, code connect.Code) {
	m.pause.Add(ctx, 1, reason(code))
}
func (m *Metrics) ResumeFailure(ctx context.Context, code connect.Code) {
	m.resume.Add(ctx, 1, reason(code))
}
func (m *Metrics) SessionEnd(ctx context.Context, r pb.SessionEndReason) {
	m.ends.Add(ctx, 1, metric.WithAttributes(enum("reason", r.String(), "SESSION_END_REASON_")))
}
func (m *Metrics) CreationRecovery(ctx context.Context, result CreationResult) {
	m.creation.Add(ctx, 1, metric.WithAttributes(label("result", int(result), "ADOPTED", "NOT_CREATED", "CLEANED_UP", "MEMBER_LEFT")))
}
func (m *Metrics) UnprocessableLine(ctx context.Context, r LineReason, s Source) {
	m.lines.Add(ctx, 1, metric.WithAttributes(label("reason", int(r), "LINE_TOO_LONG", "UNPARSABLE"), label("source", int(s), "STREAM", "REPLAY")))
}
func (m *Metrics) BridgeError(ctx context.Context, k pb.BridgeErrorKind) {
	m.bridge.Add(ctx, 1, metric.WithAttributes(enum("kind", k.String(), "BRIDGE_ERROR_KIND_")))
}
func (m *Metrics) BridgeExecTooLarge(ctx context.Context, phase ExecPhase) {
	m.oversized.Add(ctx, 1, metric.WithAttributes(label("phase", int(phase), "CREATE", "START", "RESUME")))
}
func (m *Metrics) R2FlushFailure(ctx context.Context)          { m.r2.Add(ctx, 1) }
func (m *Metrics) CredentialUpdateFailure(ctx context.Context) { m.credentials.Add(ctx, 1) }
