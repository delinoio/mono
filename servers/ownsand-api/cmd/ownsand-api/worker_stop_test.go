// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// stallingWriter takes records until stall is closed and then blocks every
// write until release is closed, like a standard output that nothing reads.
type stallingWriter struct {
	stall   chan struct{}
	release chan struct{}
}

func (w stallingWriter) Write(p []byte) (int, error) {
	select {
	case <-w.stall:
		<-w.release
	default:
	}
	return len(p), nil
}

// eventLog records shutdown events from several goroutines.
type eventLog struct {
	mu     sync.Mutex
	events []string
}

func (l *eventLog) add(event string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, event)
}

func (l *eventLog) list() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.events)
}

// TestShutdownProceedsPastStalledWorker checks that a worker that never
// returns holds neither the HTTP drain nor the deferred stop past the shared
// deadline, for a signal and for a listener failure.
func TestShutdownProceedsPastStalledWorker(t *testing.T) {
	t.Parallel()
	const timeout = 300 * time.Millisecond
	for _, tc := range []struct {
		name            string
		listenerFailure bool
		stalledLog      bool
	}{
		{name: "signal first"},
		{name: "listener failure", listenerFailure: true},
		// The worker is stuck in a log write, so every later record of the
		// process stalls as well.
		{name: "signal first with stalled log output", stalledLog: true},
		{name: "listener failure with stalled log output", listenerFailure: true, stalledLog: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener := &acceptFailureListener{
				Listener: shutdownTestListener(t), fail: make(chan struct{}),
				closed: make(chan struct{}), err: errors.New("permanent public accept error"),
				// Skip the first real Accept: the injected error is the first
				// result.
				accepted: true,
			}
			release := make(chan struct{})
			writer := stallingWriter{stall: make(chan struct{}), release: release}
			workerLogger := slog.New(slog.NewJSONHandler(writer, nil))
			lifecycle := slog.New(slog.NewTextHandler(io.Discard, nil))
			if tc.stalledLog {
				lifecycle = boundedRecordLogger(workerLogger, 50*time.Millisecond)
			}

			workersCtx, stopWorkers := context.WithCancel(context.Background())
			var workers sync.WaitGroup
			workerBlocked := make(chan struct{})
			workers.Add(1)
			go func() {
				defer workers.Done()
				<-workersCtx.Done()
				if tc.stalledLog {
					close(writer.stall)
					close(workerBlocked)
					workerLogger.Warn("billing_usage_flush_failed")
					return
				}
				close(workerBlocked)
				<-release
			}()
			t.Cleanup(func() {
				close(release)
				workers.Wait()
			})
			stopping := newWorkerStop(lifecycle, stopWorkers, &workers, timeout)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			usage := &fakeUsage{drain: func(context.Context) error { return nil }}
			started := time.Now()
			done := make(chan error, 1)
			go func() {
				done <- runServers(ctx, func() {}, newServer(http.NotFoundHandler(), lifecycle), listener, lifecycle,
					3*time.Second, stopping.stopAndWait, func() {}, usage, nil, nil)
			}()
			if tc.listenerFailure {
				close(listener.fail)
			} else {
				cancel()
			}
			waitForShutdownTest(t, workerBlocked)
			err := waitForShutdownTest(t, done)
			if elapsed := time.Since(started); elapsed < timeout {
				t.Errorf("shutdown took %s, want at least the worker deadline %s", elapsed, timeout)
			}
			if tc.listenerFailure && !errors.Is(err, listener.err) {
				t.Errorf("runServers = %v, want listener error %v", err, listener.err)
			}
			if !tc.listenerFailure && err != nil {
				t.Errorf("runServers = %v, want nil", err)
			}
			if !slices.Equal(usage.calls, []string{"drain", "flush"}) {
				t.Errorf("usage calls = %v, want drain then flush", usage.calls)
			}
			if !errors.Is(stopping.err(), errWorkerStopTimeout) {
				t.Errorf("stop error = %v, want errWorkerStopTimeout", stopping.err())
			}

			// The deferred call shares the expired deadline.
			deferred := time.Now()
			stopping.stopAndWait()
			if elapsed := time.Since(deferred); elapsed >= timeout {
				t.Errorf("deferred stop took %s, want it to return at the expired deadline", elapsed)
			}
		})
	}
}

// TestShutdownCooperativeWorkersStopBeforeDrain checks that workers that obey
// the cancellation finish their last work before the public drain and the
// usage finish, with no timeout.
func TestShutdownCooperativeWorkersStopBeforeDrain(t *testing.T) {
	t.Parallel()
	var events eventLog
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	workersCtx, stopWorkers := context.WithCancel(context.Background())
	var workers sync.WaitGroup
	workers.Add(1)
	go func() {
		defer workers.Done()
		<-workersCtx.Done()
		// Stand in for the last usage flush and the lease release.
		time.Sleep(50 * time.Millisecond)
		events.add("workers flushed and released")
	}()
	stopping := newWorkerStop(logger, stopWorkers, &workers, workerStopTimeout)
	srv := newServer(http.NotFoundHandler(), logger)
	drained := make(chan struct{})
	srv.RegisterOnShutdown(func() {
		events.add("public drain")
		close(drained)
	})
	usage := &fakeUsage{drain: func(context.Context) error {
		<-drained
		events.add("usage drain")
		return nil
	}, flush: func(context.Context) error {
		events.add("usage flush")
		return nil
	}}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := runServers(ctx, func() {}, srv, shutdownTestListener(t), logger, 3*time.Second,
		stopping.stopAndWait, func() {}, usage, nil, nil); err != nil {
		t.Fatalf("runServers = %v", err)
	}
	stopping.stopAndWait()
	if err := stopping.err(); err != nil {
		t.Errorf("stop error = %v", err)
	}
	want := []string{"workers flushed and released", "public drain", "usage drain", "usage flush"}
	if got := events.list(); !slices.Equal(got, want) {
		t.Errorf("events = %q, want %q", got, want)
	}
	if strings.Contains(logs.String(), "worker_stop_timeout") {
		t.Errorf("unexpected timeout record: %s", logs.String())
	}
}

// TestWorkerStopSharesOneDeadline checks that the two calls wait at most the
// timeout together and report it once.
func TestWorkerStopSharesOneDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var logs bytes.Buffer
		var workers sync.WaitGroup
		release := make(chan struct{})
		workers.Go(func() { <-release })
		defer close(release)
		canceled := false
		stopping := newWorkerStop(slog.New(slog.NewJSONHandler(&logs, nil)), func() { canceled = true }, &workers, workerStopTimeout)

		started := time.Now()
		stopping.stopAndWait()
		if !canceled {
			t.Error("the workers were not canceled")
		}
		stopping.stopAndWait()
		if elapsed := time.Since(started); elapsed != workerStopTimeout {
			t.Errorf("both calls took %s, want %s", elapsed, workerStopTimeout)
		}
		if got := strings.Count(logs.String(), "worker_stop_timeout"); got != 1 {
			t.Errorf("worker_stop_timeout records = %d, want 1: %s", got, logs.String())
		}
	})
}

// TestFinishUsageBoundedWhenFinalFlushHangs checks that a final flush that
// does not observe its context, as when a stuck metering worker holds the
// flush lock, ends the usage finish shortly after its window.
func TestFinishUsageBoundedWhenFinalFlushHangs(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		f := &fakeUsage{drain: func(context.Context) error { return nil }, flush: func(context.Context) error {
			<-release
			return nil
		}}
		started := time.Now()
		err := finishUsage(f, slog.New(slog.NewTextHandler(io.Discard, nil)), usageFlushTimeout, usageDrainTimeout)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("finishUsage = %v, want context.DeadlineExceeded", err)
		}
		if elapsed, want := time.Since(started), usageFlushTimeout+finalFlushGrace; elapsed != want {
			t.Errorf("finishUsage took %s, want %s", elapsed, want)
		}
	})
}

// TestCloseDatabaseBoundedAfterAbandonedWorkers checks that only a run that
// abandoned workers stops waiting for the database close.
func TestCloseDatabaseBoundedAfterAbandonedWorkers(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, tc := range []struct {
		name   string
		runErr error
		close  time.Duration
		want   time.Duration
	}{
		{name: "abandoned workers", runErr: errors.Join(errors.New("serve"), errWorkerStopTimeout), close: time.Minute, want: databaseCloseTimeout},
		{name: "stopped workers", runErr: errors.New("serve"), close: time.Minute, want: time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started := time.Now()
				closed := make(chan struct{})
				closeDatabase(logger, func() {
					defer close(closed)
					time.Sleep(tc.close)
				}, tc.runErr)
				if elapsed := time.Since(started); elapsed != tc.want {
					t.Errorf("closeDatabase took %s, want %s", elapsed, tc.want)
				}
				<-closed
			})
		})
	}
}
