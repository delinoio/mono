// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

const (
	// workerStopTimeout bounds the wait for the background workers after
	// shutdown canceled them: 10 seconds for the worker join and the last
	// usage flush, plus the 5 seconds of the lease release, which runs beside
	// them.
	workerStopTimeout = 15 * time.Second

	// finalFlushGrace is how long the usage finish still waits for the final
	// flush after its window ended, so that a flush that observes its context
	// returns its own error.
	finalFlushGrace = 500 * time.Millisecond

	// databaseCloseTimeout bounds the database close after abandoned workers,
	// which can still hold a pool connection.
	databaseCloseTimeout = 5 * time.Second
)

// shutdownRecordWait bounds how long the process waits for one of its own
// lifecycle log records. It is a variable only so that the startup tests,
// which assert the server_exited record of a child process, can lengthen it.
var shutdownRecordWait = 500 * time.Millisecond

// errWorkerStopTimeout is returned by run when background workers were still
// running after workerStopTimeout, so their last work (the usage flush, the
// lease release) may be lost.
var errWorkerStopTimeout = errors.New("background workers did not stop in time")

// workerStop cancels the background workers and waits for them. Every call
// shares the deadline that the first call set, so the call before the HTTP
// drain and the deferred call together wait at most timeout. Its methods are
// called from one goroutine.
type workerStop struct {
	logger  *slog.Logger
	cancel  context.CancelFunc
	workers *sync.WaitGroup
	timeout time.Duration

	done     chan struct{}
	deadline time.Time
	timedOut bool
}

func newWorkerStop(logger *slog.Logger, cancel context.CancelFunc, workers *sync.WaitGroup, timeout time.Duration) *workerStop {
	return &workerStop{logger: logger, cancel: cancel, workers: workers, timeout: timeout}
}

func (s *workerStop) stopAndWait() {
	if s.done == nil {
		s.done = make(chan struct{})
		s.deadline = time.Now().Add(s.timeout)
		s.cancel()
		go func() {
			s.workers.Wait()
			close(s.done)
		}()
	}
	// A worker that ended meanwhile wins over an expired deadline.
	select {
	case <-s.done:
		return
	default:
	}
	timer := time.NewTimer(time.Until(s.deadline))
	defer timer.Stop()
	select {
	case <-s.done:
	case <-timer.C:
		if !s.timedOut {
			s.timedOut = true
			s.logger.Error("worker_stop_timeout", slog.Duration("timeout", s.timeout))
		}
	}
}

// err reports that a call of stopAndWait gave up on the workers.
func (s *workerStop) err() error {
	if s.timedOut {
		return errWorkerStopTimeout
	}
	return nil
}

// flushUsageFinal runs the final usage flush and returns at the latest
// finalFlushGrace after ctx ended. A metering worker that is stuck holds the
// lock of the flush, which does not observe ctx, so a flush that is still
// running then is abandoned.
func flushUsageFinal(ctx context.Context, a usageFinisher) error {
	done := make(chan error, 1)
	go func() { done <- a.FlushUsageFinal(ctx) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	select {
	case err := <-done:
		return err
	case <-time.After(finalFlushGrace):
		return fmt.Errorf("final usage flush still running: %w", ctx.Err())
	}
}

// closeDatabase calls closeDB. After runErr shows that workers were abandoned,
// it waits at most databaseCloseTimeout, because the close waits for every
// pool connection that is in use.
func closeDatabase(logger *slog.Logger, closeDB func(), runErr error) {
	if !errors.Is(runErr, errWorkerStopTimeout) {
		closeDB()
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		closeDB()
	}()
	select {
	case <-done:
	case <-time.After(databaseCloseTimeout):
		logger.Error("database_close_timeout", slog.Duration("timeout", databaseCloseTimeout))
	}
}

// boundedRecordLogger returns logger with a bound on the wait for each record,
// for the records that the process writes about its own lifecycle. A record
// that does not finish in time is still written if the output recovers before
// the process exits.
//
// Workaround for the log output: a write to standard output takes no context,
// so it blocks for as long as nothing reads the output, and a JSON handler
// also holds the lock that serializes its writes. Without the bound, a stalled
// output holds shutdown at its next record. Remove this when the writer honors
// a deadline.
func boundedRecordLogger(logger *slog.Logger, wait time.Duration) *slog.Logger {
	return slog.New(boundedHandler{next: logger.Handler(), wait: wait})
}

type boundedHandler struct {
	next slog.Handler
	wait time.Duration
}

func (h boundedHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h boundedHandler) Handle(ctx context.Context, record slog.Record) error {
	done := make(chan error, 1)
	record = record.Clone()
	go func() { done <- h.next.Handle(context.WithoutCancel(ctx), record) }()
	select {
	case err := <-done:
		return err
	case <-time.After(h.wait):
		return nil
	}
}

func (h boundedHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return boundedHandler{next: h.next.WithAttrs(attrs), wait: h.wait}
}

func (h boundedHandler) WithGroup(name string) slog.Handler {
	return boundedHandler{next: h.next.WithGroup(name), wait: h.wait}
}
