// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestRetryTransientDBBackoff(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const initial = 20 * time.Millisecond
		var logs bytes.Buffer
		s := &Service{
			Timing: Timing{ExportApplyRetryBackoff: initial},
			Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
		}
		var started []time.Time
		attempts, err := s.retryTransientDB(t.Context(), "db_retry", nil, func(context.Context) error {
			started = append(started, time.Now())
			if len(started) < 4 {
				return &pgconn.PgError{Code: "40001"}
			}
			return nil
		})
		if attempts != 4 || err != nil {
			t.Fatalf("got %d attempts and %v, want four attempts and no error", attempts, err)
		}

		decoder := json.NewDecoder(&logs)
		for i, step := range []time.Duration{initial, 2 * initial, 4 * initial} {
			var record struct {
				Message string        `json:"msg"`
				Attempt int           `json:"attempt"`
				Backoff time.Duration `json:"backoff"`
			}
			if err := decoder.Decode(&record); err != nil {
				t.Fatalf("read retry log %d: %v", i+1, err)
			}
			if record.Message != "db_retry" || record.Attempt != i+1 {
				t.Errorf("retry log %d has event %q and attempt %d", i+1, record.Message, record.Attempt)
			}
			if minimum := step - step/5; record.Backoff < minimum || record.Backoff > step {
				t.Errorf("retry %d logged %s, want %s–%s", i+1, record.Backoff, minimum, step)
			}
			if waited := started[i+1].Sub(started[i]); waited != record.Backoff {
				t.Errorf("retry %d waited %s, logged %s", i+1, waited, record.Backoff)
			}
		}
		if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
			t.Errorf("after three retry logs, got %v, want EOF", err)
		}
	})
}

func TestRetryTransientDBStopsDuringBackoff(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := &Service{
			Timing: Timing{ExportApplyRetryBackoff: exportApplyRetryBackoffMax},
			Logger: slog.New(slog.DiscardHandler),
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() {
			synctest.Wait()
			cancel()
		}()

		lastErr := &pgconn.PgError{Code: "40001"}
		calls := 0
		attempts, err := s.retryTransientDB(ctx, "db_retry", nil, func(context.Context) error {
			calls++
			return lastErr
		})
		if calls != 1 || attempts != 1 || err != lastErr {
			t.Fatalf("got %d calls, %d attempts and %v, want one call, one attempt and %v", calls, attempts, err, lastErr)
		}
	})
}

// cancelAtTimerContext ends the context while the backoff select evaluates
// Done, so both select cases are ready when it chooses one.
type cancelAtTimerContext struct {
	context.Context
	cancel context.CancelFunc
	delay  time.Duration
}

func (c cancelAtTimerContext) Done() <-chan struct{} {
	time.Sleep(c.delay)
	c.cancel()
	return c.Context.Done()
}

func TestRetryTransientDBStopsWhenTimerAndCancellationAreReady(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		// A one-nanosecond step has no jitter.
		const delay = time.Nanosecond
		s := &Service{
			Timing: Timing{ExportApplyRetryBackoff: delay},
			Logger: slog.New(slog.DiscardHandler),
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		lastErr := &pgconn.PgError{Code: "40001"}
		calls := 0
		attempts, err := s.retryTransientDB(cancelAtTimerContext{ctx, cancel, delay}, "db_retry", nil, func(context.Context) error {
			calls++
			return lastErr
		})
		if calls != 1 || attempts != 1 || err != lastErr {
			t.Fatalf("got %d calls, %d attempts and %v, want one call, one attempt and %v", calls, attempts, err, lastErr)
		}
	})
}
