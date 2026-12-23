// SPDX-License-Identifier: FSL-1.1-ALv2

package metrics_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"

	"github.com/delinoio/mono/servers/accounts-api/internal/metrics"
	"github.com/delinoio/mono/servers/internal/telemetry"
)

const (
	// requestTimeout bounds each test request, including the body read.
	requestTimeout = 5 * time.Second
	// serveStopTimeout bounds the wait for Serve to return after cancel. It is
	// larger than the 5 s drain limit inside Serve so a slow runner still sees
	// Serve's own result instead of a test-side timeout.
	serveStopTimeout = 15 * time.Second
)

// serveRecord records how the graceful cleanup of a fixture server ended. The
// fallback listener.Close registered by listenLoopback also ends Serve, so a
// test that only observes a closed listener cannot tell whether the
// cancel-and-wait path ran. The record can.
type serveRecord struct {
	mu       sync.Mutex
	returned bool
	err      error
}

func (r *serveRecord) set(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.returned, r.err = true, err
}

// verify reports an error unless Serve returned without error before the
// fallback listener.Close ran.
func (r *serveRecord) verify() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case !r.returned:
		return errors.New("Serve did not return before the fallback listener close")
	case r.err != nil:
		return fmt.Errorf("Serve = %w", r.err)
	}
	return nil
}

// startServer serves handler on a new loopback listener and registers a
// cleanup that cancels the server, waits for Serve to return and reports its
// error. t.Cleanup runs on t.Fatal and early exits too, so a failed request
// can no longer leave the server running. Register it after any cleanup that
// must outlive the server, because cleanups run in last-in-first-out order.
func startServer(t *testing.T, handler http.Handler) net.Listener {
	t.Helper()
	listener := listenLoopback(t) // Registers the fallback close first, so it runs last.
	startRecordedServer(t, listener, handler, true)
	return listener
}

// startRecordedServer serves handler on listener and returns a record of the
// graceful cleanup, which it registers on t. The caller owns listener, so its
// fallback close runs when the test that passed to listenLoopback ends, which
// can be a parent of t. With graceful false it skips the cancel-and-wait
// cleanup and only cancels the context, to model a fixture that lost the
// graceful path without leaking the Serve goroutine.
func startRecordedServer(t *testing.T, listener net.Listener, handler http.Handler, graceful bool) *serveRecord {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	record := &serveRecord{}
	go func() {
		done <- metrics.Serve(ctx, listener, handler, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	}()
	if !graceful {
		t.Cleanup(cancel)
		return record
	}
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			record.set(err)
			if err != nil {
				t.Errorf("Serve = %v", err)
			}
		case <-time.After(serveStopTimeout):
			t.Errorf("Serve did not return within %v after cancel", serveStopTimeout)
		}
	})
	return record
}

func listenLoopback(t *testing.T) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return listener
}

func serveListener(t *testing.T, listener net.Listener, handler http.Handler) (context.CancelFunc, func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	var serveErr error
	go func() {
		serveErr = metrics.Serve(ctx, listener, handler, slog.New(slog.NewJSONHandler(io.Discard, nil)))
		close(done)
	}()
	await := func() error {
		t.Helper()
		select {
		case <-done:
			return serveErr
		case <-time.After(serveStopTimeout):
			t.Fatalf("Serve did not return within %v", serveStopTimeout)
			return nil
		}
	}
	t.Cleanup(func() {
		cancel()
		await()
	})
	return cancel, await
}

func TestServeAndShutdown(t *testing.T) {
	// The SDK reads resource settings directly from the process environment.
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")
	t.Setenv("OTEL_SERVICE_NAME", "")
	t.Setenv("OTEL_GO_X_CARDINALITY_LIMIT", "")

	tel, err := telemetry.New(context.Background(), telemetry.Options{
		ServiceName: "accounts-api",
		Stdout:      io.Discard,
		LookupEnv:   func(string) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatal(err)
	}
	// Registered before the server cleanup so telemetry shuts down after Serve.
	t.Cleanup(func() {
		if err := tel.Shutdown(context.Background()); err != nil {
			t.Errorf("telemetry shutdown: %v", err)
		}
	})
	m, err := metrics.New(tel.MeterProvider)
	if err != nil {
		t.Fatal(err)
	}
	m.Webhook("transaction.completed", "applied")
	m.TopUpAttempt("auto", "rejected")
	m.TopUpResult("manual", "completed")
	m.Email("low_balance", "sent")
	m.CreditGrant("subscription_credit")
	m.AutoTopUpDisabled()
	m.UsageReport("ownsand", "charged")
	m.StatusChange("blocked")
	m.LinkedOrganizations("suspended", 3)

	listener := startServer(t, tel.MetricsHandler(nil))
	client := &http.Client{Timeout: requestTimeout}

	resp, err := client.Get("http://" + listener.Addr().String() + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("/metrics status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	parser := expfmt.NewTextParser(model.LegacyValidation)
	families, err := parser.TextToMetricFamilies(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("parse /metrics: %v", err)
	}
	for _, want := range []model.Sample{
		{Metric: model.Metric{model.MetricNameLabel: "accounts_paddle_webhooks_total", "event_type": "transaction.completed", "result": "applied"}, Value: 1},
		{Metric: model.Metric{model.MetricNameLabel: "accounts_top_up_attempts_total", "kind": "auto", "outcome": "rejected"}, Value: 1},
		{Metric: model.Metric{model.MetricNameLabel: "accounts_top_up_results_total", "kind": "manual", "result": "completed"}, Value: 1},
		{Metric: model.Metric{model.MetricNameLabel: "accounts_billing_emails_total", "kind": "low_balance", "result": "sent"}, Value: 1},
		{Metric: model.Metric{model.MetricNameLabel: "accounts_credit_grants_total", "source": "subscription_credit"}, Value: 1},
		{Metric: model.Metric{model.MetricNameLabel: "accounts_auto_top_up_disabled_total"}, Value: 1},
		{Metric: model.Metric{model.MetricNameLabel: "accounts_usage_reports_total", "result": "charged", "service": "ownsand"}, Value: 1},
		{Metric: model.Metric{model.MetricNameLabel: "accounts_billing_status_changes_total", "status": "blocked"}, Value: 1},
		{Metric: model.Metric{model.MetricNameLabel: "accounts_linked_organizations", "status": "suspended"}, Value: 3},
	} {
		family := families[string(want.Metric[model.MetricNameLabel])]
		if family == nil {
			t.Errorf("/metrics lacks %s", want.Metric)
			continue
		}
		samples, err := expfmt.ExtractSamples(&expfmt.DecodeOptions{}, family)
		if err != nil {
			t.Errorf("extract %s samples: %v", family.GetName(), err)
			continue
		}
		index := slices.IndexFunc(samples, func(sample *model.Sample) bool {
			return sample.Metric.Equal(want.Metric)
		})
		if index < 0 {
			t.Errorf("/metrics lacks %s", want.Metric)
		} else if got := samples[index].Value; got != want.Value {
			t.Errorf("%s = %v, want %v", want.Metric, got, want.Value)
		}
	}
	if len(families["go_goroutine_count"].GetMetric()) == 0 {
		t.Error("/metrics lacks go_goroutine_count")
	}
	resp, err = client.Get("http://" + listener.Addr().String() + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("/healthz on the metrics listener = %d, want 404", resp.StatusCode)
	}
}

type closeObservedListener struct {
	net.Listener
	closed chan struct{}
}

func (l closeObservedListener) Close() error {
	err := l.Listener.Close()
	close(l.closed)
	return err
}

// shutdownAcceptListener can accept one scrape before returning a configured
// error. The test or Close can release the blocked Accept.
type shutdownAcceptListener struct {
	net.Listener
	acceptEntered  chan struct{}
	acceptReleased chan struct{}
	releaseOnce    sync.Once
	err            error
	acceptScrape   bool
}

func (l *shutdownAcceptListener) Accept() (net.Conn, error) {
	if l.acceptScrape {
		l.acceptScrape = false
		return l.Listener.Accept()
	}
	close(l.acceptEntered)
	<-l.acceptReleased
	return nil, l.err
}

func (l *shutdownAcceptListener) Close() error {
	err := l.Listener.Close()
	l.releaseAccept()
	return err
}

func (l *shutdownAcceptListener) releaseAccept() {
	l.releaseOnce.Do(func() { close(l.acceptReleased) })
}

var (
	errPermanentAccept = errors.New("metrics listener permanent accept error")
	errTemporaryAccept = &net.DNSError{Err: "metrics listener temporary accept error", IsTemporary: true}
)

func TestServeAcceptErrorDuringShutdown(t *testing.T) {
	for _, tc := range []struct {
		name      string
		acceptErr error
		wantErr   error
	}{
		{name: "permanent failure", acceptErr: errPermanentAccept, wantErr: errPermanentAccept},
		{name: "listener closed", acceptErr: net.ErrClosed},
		{name: "wrapped listener closure", acceptErr: &net.OpError{Op: "accept", Net: "tcp", Err: net.ErrClosed}},
		{name: "HTTP server closed", acceptErr: http.ErrServerClosed},
		{name: "temporary failure", acceptErr: errTemporaryAccept},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener := &shutdownAcceptListener{
				Listener:       listenLoopback(t),
				acceptEntered:  make(chan struct{}),
				acceptReleased: make(chan struct{}),
				err:            tc.acceptErr,
			}
			cancel, await := serveListener(t, listener, http.NotFoundHandler())
			select {
			case <-listener.acceptEntered:
			case <-time.After(requestTimeout):
				t.Fatal("metrics listener did not enter Accept")
			}
			cancel()
			err := await()
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Serve error = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr != nil && strings.Count(err.Error(), tc.wantErr.Error()) != 1 {
				t.Fatalf("Serve error = %q, want one occurrence of %q", err, tc.wantErr)
			}
		})
	}
}

type acceptFuncListener struct {
	net.Listener
	accept func() (net.Conn, error)
}

func (l acceptFuncListener) Accept() (net.Conn, error) { return l.accept() }

func TestServeReturnsPermanentAcceptErrorBeforeShutdown(t *testing.T) {
	listener := acceptFuncListener{
		Listener: listenLoopback(t),
		accept:   func() (net.Conn, error) { return nil, errPermanentAccept },
	}
	_, await := serveListener(t, listener, http.NotFoundHandler())
	if err := await(); err != errPermanentAccept {
		t.Fatalf("Serve error = %v, want the original error %v", err, errPermanentAccept)
	}
}

func TestServeRetriesTemporaryAcceptError(t *testing.T) {
	bound := listenLoopback(t)
	failed := false
	listener := acceptFuncListener{
		Listener: bound,
		accept: func() (net.Conn, error) {
			if !failed {
				failed = true
				return nil, errTemporaryAccept
			}
			return bound.Accept()
		},
	}
	cancel, await := serveListener(t, listener, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	client := &http.Client{Timeout: requestTimeout}
	resp, err := client.Get("http://" + bound.Addr().String() + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /metrics status = %d, want 200", resp.StatusCode)
	}
	cancel()
	if err := await(); err != nil {
		t.Fatalf("Serve error = %v, want nil after a clean shutdown", err)
	}
}

func TestServeDrainsActiveScrape(t *testing.T) {
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")
	t.Setenv("OTEL_SERVICE_NAME", "")
	t.Setenv("OTEL_GO_X_CARDINALITY_LIMIT", "")
	tel, err := telemetry.New(t.Context(), telemetry.Options{
		ServiceName: "accounts-api",
		Stdout:      io.Discard,
		LookupEnv:   func(string) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := tel.Shutdown(context.Background()); err != nil {
			t.Errorf("telemetry shutdown: %v", err)
		}
	})
	metricsHandler := tel.MetricsHandler(nil)

	for _, tc := range []struct {
		name               string
		expires            bool
		acceptErr          error
		listenerFailsFirst bool
	}{
		{name: "listener fails before cancellation", acceptErr: errPermanentAccept, listenerFailsFirst: true},
		{name: "deadline expires", expires: true},
		{name: "deadline expires with permanent accept failure", expires: true, acceptErr: errPermanentAccept},
		{name: "scrape finishes during drain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			listener := listenLoopback(t)
			draining := make(chan struct{})
			var serverListener net.Listener = closeObservedListener{listener, draining}
			if tc.acceptErr != nil {
				serverListener = &shutdownAcceptListener{
					Listener:       serverListener,
					acceptEntered:  make(chan struct{}),
					acceptReleased: make(chan struct{}),
					err:            tc.acceptErr,
					acceptScrape:   true,
				}
			}
			started := make(chan struct{})
			release := make(chan struct{})
			releaseHandler := sync.OnceFunc(func() { close(release) })
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(started)
				select {
				case <-release:
					metricsHandler.ServeHTTP(w, r)
				case <-r.Context().Done():
				}
			})
			cancel, await := serveListener(t, serverListener, handler)
			t.Cleanup(releaseHandler)
			if gated, ok := serverListener.(*shutdownAcceptListener); ok {
				t.Cleanup(gated.releaseAccept)
			}

			conn, err := net.DialTimeout("tcp", listener.Addr().String(), requestTimeout)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := conn.SetDeadline(time.Now().Add(serveStopTimeout)); err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(conn, "GET /metrics HTTP/1.1\r\nHost: localhost\r\n\r\n"); err != nil {
				t.Fatal(err)
			}
			select {
			case <-started:
			case <-time.After(requestTimeout):
				t.Fatal("scrape did not enter the handler")
			}
			if gated, ok := serverListener.(*shutdownAcceptListener); ok {
				select {
				case <-gated.acceptEntered:
				case <-time.After(requestTimeout):
					t.Fatal("metrics listener did not enter its second Accept")
				}
				if tc.listenerFailsFirst {
					gated.releaseAccept()
				}
			}

			if !tc.listenerFailsFirst {
				cancel()
			}
			select {
			case <-draining:
			case <-time.After(requestTimeout):
				t.Fatal("metrics listener did not close")
			}
			if !tc.expires && !tc.listenerFailsFirst {
				releaseHandler()
			}
			serveErr := await()

			if tc.expires && !errors.Is(serveErr, context.DeadlineExceeded) {
				t.Errorf("metrics Serve error = %v, want the drain deadline error", serveErr)
			}
			if tc.acceptErr != nil && !errors.Is(serveErr, tc.acceptErr) {
				t.Errorf("metrics Serve error = %v, want the permanent Accept error", serveErr)
			}
			if tc.expires || tc.listenerFailsFirst {
				if err := conn.SetReadDeadline(time.Now().Add(requestTimeout)); err != nil {
					t.Fatal(err)
				}
				var byteRead [1]byte
				if n, err := conn.Read(byteRead[:]); n != 0 || (!errors.Is(err, io.EOF) && !isConnReset(err)) {
					t.Fatalf("scrape read after Serve returned = (%d, %v), want EOF or connection reset", n, err)
				}
				return
			}

			if serveErr != nil {
				t.Errorf("metrics Serve error = %v, want nil", serveErr)
			}
			resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodGet})
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "go_goroutine_count") {
				t.Fatalf("scrape returned status %d, want 200 with go_goroutine_count", resp.StatusCode)
			}
		})
	}
}

type failingTransport struct{ err error }

func (f failingTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, f.err }

// TestServerStopsAfterFailedRequest proves that a request failure that ends
// the test early, as t.Fatal does, still shuts the metrics server down.
func TestServerStopsAfterFailedRequest(t *testing.T) {
	errInjected := errors.New("injected transport failure")
	// The parent test owns the listener, so its fallback close cannot run
	// before the closure check below.
	listener := listenLoopback(t)
	var record *serveRecord
	// The subtest leaves through the same runtime.Goexit path as t.Fatal, but
	// t.Skip keeps the exit expected so this test can inspect the cleanup result.
	t.Run("early exit", func(t *testing.T) {
		record = startRecordedServer(t, listener, http.NotFoundHandler(), true)
		client := &http.Client{Timeout: requestTimeout, Transport: failingTransport{err: errInjected}}
		resp, err := client.Get("http://" + listener.Addr().String() + "/metrics")
		if err == nil {
			resp.Body.Close()
		}
		if !errors.Is(err, errInjected) {
			t.Fatalf("request error does not wrap the injected failure: %T", err)
		}
		t.Skip("simulated early exit after a failed request")
	})
	if record == nil {
		t.Fatal("subtest did not start the server")
	}
	// The graceful cleanup must have seen Serve return before the fallback
	// listener close, which only runs at the end of the parent test.
	if err := record.verify(); err != nil {
		t.Fatalf("graceful cleanup did not run: %v", err)
	}
	// Serve closes the listener once it has shut down, and nothing else has
	// closed it yet. The deadline turns a listener that Serve left open into a
	// failure instead of a hang.
	if tcp, ok := listener.(*net.TCPListener); ok {
		_ = tcp.SetDeadline(time.Now().Add(serveStopTimeout))
	}
	conn, err := listener.Accept()
	if err == nil {
		conn.Close()
		t.Fatal("listener still accepts connections after the subtest cleanup")
	}
	if !errors.Is(err, net.ErrClosed) {
		t.Fatalf("listener Accept failed for a reason other than closure: %T", err)
	}
}

// TestServerCleanupCheckDetectsMissingGracefulPath is the negative check for
// TestServerStopsAfterFailedRequest: a fixture without the cancel-and-wait
// cleanup must fail the same verification even though its listener is closed.
func TestServerCleanupCheckDetectsMissingGracefulPath(t *testing.T) {
	var record *serveRecord
	t.Run("early exit", func(t *testing.T) {
		record = startRecordedServer(t, listenLoopback(t), http.NotFoundHandler(), false)
		t.Skip("simulated early exit without the graceful cleanup")
	})
	if record == nil {
		t.Fatal("subtest did not start the server")
	}
	if err := record.verify(); err == nil {
		t.Fatal("verification passed for a fixture that skipped the graceful cleanup")
	}
}

func TestNilMetricsRecordNothing(t *testing.T) {
	var m *metrics.Metrics
	m.Webhook("a", "b")
	m.TopUpAttempt("a", "b")
	m.TopUpResult("a", "b")
	m.Email("a", "b")
	m.CreditGrant("a")
	m.AutoTopUpDisabled()
	m.UsageReport("a", "b")
	m.StatusChange("a")
	m.LinkedOrganizations("a", 1)
}

// acceptedListener signals each connection that Accept returns.
type acceptedListener struct {
	net.Listener
	accepted chan struct{}
}

func (l acceptedListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err == nil {
		l.accepted <- struct{}{}
	}
	return conn, err
}

func TestServeClosesPreRequestConnectionsOnShutdown(t *testing.T) {
	t.Parallel()
	listener := acceptedListener{Listener: listenLoopback(t), accepted: make(chan struct{}, 1)}
	cancel, await := serveListener(t, listener, http.NotFoundHandler())

	// The client never sends a byte, so the connection stays in StateNew.
	conn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	select {
	case <-listener.accepted:
	case <-time.After(serveStopTimeout):
		t.Fatal("server did not accept the connection")
	}
	// Let the server record the connection state before shutdown starts.
	time.Sleep(50 * time.Millisecond)

	start := time.Now()
	cancel()
	if err := await(); err != nil {
		t.Fatalf("Serve = %v, want nil", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("Serve took %v with a pre-request connection, want well under the drain timeout", elapsed)
	}
}
