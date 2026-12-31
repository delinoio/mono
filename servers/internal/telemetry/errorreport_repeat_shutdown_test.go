// SPDX-License-Identifier: FSL-1.1-ALv2

package telemetry

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
)

// gatedContext blocks the first call of Done until release is closed. The
// flush of the SDK makes that call before it reaches the transport, so that a
// test can let another shutdown close the client in between.
type gatedContext struct {
	context.Context
	reached chan struct{}
	release chan struct{}
	gate    func()
}

func newGatedContext(ctx context.Context) *gatedContext {
	c := &gatedContext{Context: ctx, reached: make(chan struct{}), release: make(chan struct{})}
	c.gate = sync.OnceFunc(func() {
		close(c.reached)
		<-c.release
	})
	return c
}

func (c *gatedContext) Done() <-chan struct{} {
	c.gate()
	return c.Context.Done()
}

func newRepeatShutdownReporter(t *testing.T) (*errorReporter, *holdingCollector) {
	t.Helper()
	clearSentryEnv(t)
	collector, srv := newHoldingCollector(t, false)
	collector.release()
	reporter, err := newErrorReporter(fixtureDSN(srv), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return reporter, collector
}

func shutdownWithTimeout(t *testing.T, reporter *errorReporter) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), ShutdownTimeout)
	defer cancel()
	return reporter.shutdown(ctx)
}

func checkReceived(t *testing.T, collector *holdingCollector, want ...string) {
	t.Helper()
	requests, messages := collector.received()
	if requests != len(want) || !slices.Equal(messages, want) {
		t.Errorf("collector got %d requests with %v, want %v", requests, messages, want)
	}
}

func TestReporterRepeatedShutdown(t *testing.T) { //nolint:paralleltest // Not parallel: newRepeatShutdownReporter changes the process environment.
	reporter, collector := newRepeatShutdownReporter(t)
	reporter.client.CaptureMessage("accepted", nil, nil)
	for i := range 3 {
		if err := shutdownWithTimeout(t, reporter); err != nil {
			t.Errorf("shutdown %d error = %v, want nil", i+1, err)
		}
	}
	checkReceived(t, collector, "accepted")

	expired, cancelExpired := context.WithTimeout(t.Context(), 0)
	defer cancelExpired()
	if err := reporter.shutdown(expired); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("shutdown with an expired context error = %v, want the deadline error", err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := reporter.shutdown(canceled); !errors.Is(err, context.Canceled) {
		t.Errorf("shutdown with a canceled context error = %v, want the canceled error", err)
	}
}

// TestReporterOverlappingShutdown checks a call whose flush fails because an
// overlapping call closed the client after it sent the reports.
func TestReporterOverlappingShutdown(t *testing.T) { //nolint:paralleltest // Not parallel: newRepeatShutdownReporter changes the process environment.
	reporter, collector := newRepeatShutdownReporter(t)
	reporter.client.CaptureMessage("accepted", nil, nil)

	timeout, cancel := context.WithTimeout(t.Context(), ShutdownTimeout)
	defer cancel()
	ctx := newGatedContext(timeout)
	release := sync.OnceFunc(func() { close(ctx.release) })
	t.Cleanup(release)
	done := make(chan error, 1)
	go func() { done <- reporter.shutdown(ctx) }()
	waitForSignal(t, ctx.reached, "the flush of the first call")
	if err := shutdownWithTimeout(t, reporter); err != nil {
		t.Errorf("overlapping shutdown error = %v, want nil", err)
	}
	release()
	if err := <-done; err != nil {
		t.Errorf("first shutdown error = %v, want nil", err)
	}
	checkReceived(t, collector, "accepted")
}

func TestRepeatedShutdownRecordsNoDeadline(t *testing.T) { //nolint:paralleltest // Not parallel: clearResourceEnv changes the process environment.
	clearResourceEnv(t)
	clearOTLPEnv(t)
	clearSentryEnv(t)
	collector, srv := newHoldingCollector(t, false)
	collector.release()
	var stdout syncBuffer
	tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: &stdout, LookupEnv: dsnEnv(fixtureDSN(srv))})
	if err != nil {
		t.Fatal(err)
	}
	tel.Logger.Error("accepted")

	ctx, cancel := context.WithTimeout(t.Context(), ShutdownTimeout)
	defer cancel()
	if err := tel.Shutdown(ctx); err != nil {
		t.Fatalf("first shutdown error = %v", err)
	}
	// A repeated call also returns the error of the stopped meter provider, so
	// only the deadline matters here.
	if err := tel.Shutdown(ctx); errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("second shutdown error = %v, want no deadline error", err)
	}
	if out := stdout.String(); strings.Contains(out, string(failureDeadlineExceeded)) {
		t.Errorf("stdout has a deadline failure record: %s", out)
	}
	checkReceived(t, collector, "accepted")
}
