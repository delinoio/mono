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

func TestRetryTransientDBMakesFinalAttemptAfterDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const budget = time.Second
		s := &Service{
			Timing: Timing{ExportApplyRetryBackoff: exportApplyRetryBackoffMax},
			Logger: slog.New(slog.DiscardHandler),
		}
		ctx, cancel := context.WithTimeout(t.Context(), budget)
		defer cancel()
		finalErr := &pgconn.PgError{Code: "40001", Message: "final attempt"}
		start := time.Now()
		attempts, err := s.retryTransientDB(ctx, "db_retry", nil, func(ctx context.Context) error {
			if ctx.Err() != nil {
				return finalErr
			}
			return &pgconn.PgError{Code: "40001"}
		})
		if attempts != 2 || err != finalErr || time.Since(start) != budget {
			t.Fatalf("got %d attempts and %v after %s, want two attempts, the final error, and %s", attempts, err, time.Since(start), budget)
		}
	})
}
