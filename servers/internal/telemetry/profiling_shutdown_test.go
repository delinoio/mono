// SPDX-License-Identifier: FSL-1.1-ALv2

package telemetry

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// newProfiledTelemetry sets up telemetry that sends its profiles to handler.
// The returned buffer is the standard output of the telemetry.
func newProfiledTelemetry(t *testing.T, handler http.Handler) (*Telemetry, *bytes.Buffer) {
	t.Helper()
	clearResourceEnv(t)
	clearPyroscopeEnv(t)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	out := &bytes.Buffer{}
	tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: out,
		LookupEnv: profilingEnv(map[string]string{EnvPyroscopeServerAddress: srv.URL})})
	if err != nil {
		t.Fatal(err)
	}
	return tel, out
}

// shutdownWithin calls Shutdown with its own timeout and returns the result
// and how long the call took.
func shutdownWithin(t *testing.T, tel *Telemetry, timeout time.Duration) (error, time.Duration) {
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	start := time.Now()
	err := tel.Shutdown(ctx)
	return err, time.Since(start)
}

// profilerStops counts the goroutines that are stopping a profiler.
func profilerStops() int {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			return strings.Count(string(buf[:n]), "telemetry.(*profilerStopper).run(")
		}
		buf = make([]byte, 2*len(buf))
	}
}

func assertNoProfilerStopRemains(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for profilerStops() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("%d goroutines are still stopping a profiler", profilerStops())
		}
		time.Sleep(time.Millisecond)
	}
}

func (s *pyroscopeServer) requestCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.paths)
}

func TestRepeatedShutdownDoesNotWaitForTheStoppedProfiler(t *testing.T) { //nolint:paralleltest // Not parallel: newProfiledTelemetry changes the process environment.
	fixture := &pyroscopeServer{}
	tel, out := newProfiledTelemetry(t, fixture)
	if err := tel.Shutdown(t.Context()); err != nil {
		t.Fatalf("first Shutdown: %v", err)
	}
	uploads := fixture.requestCount()
	if uploads == 0 {
		t.Fatal("the first Shutdown sent no profiles")
	}

	const timeout = 2 * time.Second
	for range 2 {
		// The meter provider reports that it is already shut down. That error
		// is not the concern of this test.
		err, elapsed := shutdownWithin(t, tel, timeout)
		if errors.Is(err, context.DeadlineExceeded) || elapsed >= timeout/2 {
			t.Fatalf("repeated Shutdown = %v after %v, want no wait for the stopped profiler", err, elapsed)
		}
	}
	// A stopped profiler leaves nothing to wait for, even with a done ctx.
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for range 100 {
		if err := tel.profiler.stop(canceled); err != nil {
			t.Fatalf("stop of the stopped profiler = %v", err)
		}
	}
	if n := fixture.requestCount(); n != uploads {
		t.Errorf("uploads = %d after the repeated calls, want %d", n, uploads)
	}
	if strings.Contains(out.String(), string(failureDeadlineExceeded)) {
		t.Errorf("stdout = %q, want no deadline failure", out.String())
	}
	assertNoProfilerStopRemains(t)
}

func TestSimultaneousShutdownsStopTheProfilerOnce(t *testing.T) { //nolint:paralleltest // Not parallel: newProfiledTelemetry changes the process environment.
	// The failure of overlapping stop calls depends on their order, so repeat
	// the run.
	for range 5 {
		fixture := &pyroscopeServer{}
		tel, out := newProfiledTelemetry(t, fixture)
		const timeout = 10 * time.Second
		start := make(chan struct{})
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				<-start
				err, elapsed := shutdownWithin(t, tel, timeout)
				if errors.Is(err, context.DeadlineExceeded) || elapsed >= timeout/2 {
					t.Errorf("Shutdown = %v after %v, want a return before the deadline", err, elapsed)
				}
			})
		}
		close(start)
		wg.Wait()
		if fixture.requestCount() == 0 {
			t.Fatal("no Shutdown call sent profiles")
		}
		if strings.Contains(out.String(), string(failureDeadlineExceeded)) {
			t.Errorf("stdout = %q, want no deadline failure", out.String())
		}
		assertNoProfilerStopRemains(t)
	}
}

func TestOverlappingShutdownsHonorTheirDeadlinesDuringAStalledUpload(t *testing.T) { //nolint:paralleltest // Not parallel: checks goroutine stacks across the process.
	arrived := make(chan struct{})
	held := make(chan struct{})
	markArrived := sync.OnceFunc(func() { close(arrived) })
	release := sync.OnceFunc(func() { close(held) })
	tel, _ := newProfiledTelemetry(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		markArrived()
		<-held
		w.WriteHeader(http.StatusOK)
	}))
	// Registered after the server, so that it runs before the server closes.
	t.Cleanup(release)

	const long = 20 * time.Second
	results := make(chan error, 4)
	go func() {
		err, _ := shutdownWithin(t, tel, long)
		results <- err
	}()
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("the upload of the first Shutdown never reached the server")
	}

	const short = 100 * time.Millisecond
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			err, elapsed := shutdownWithin(t, tel, short)
			if !errors.Is(err, context.DeadlineExceeded) || elapsed > 2*time.Second {
				t.Errorf("overlapping Shutdown = %v after %v, want its own deadline error near %v", err, elapsed, short)
			}
		})
	}
	wg.Wait()
	if n := profilerStops(); n != 1 {
		t.Errorf("%d goroutines are stopping the profiler, want 1", n)
	}
	for range cap(results) - 1 {
		go func() {
			err, _ := shutdownWithin(t, tel, long)
			results <- err
		}()
	}
	release()
	for range cap(results) {
		select {
		case err := <-results:
			if errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("Shutdown = %v, want no deadline error after the server answered", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("Shutdown did not return after the server answered")
		}
	}
	assertNoProfilerStopRemains(t)
}
