// SPDX-License-Identifier: FSL-1.1-ALv2

package billing_test

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
)

// failureRecorder is a testing.TB that records Fatalf instead of failing the
// real test. Like the real Fatalf, it stops the calling goroutine, so the code
// under test never continues after a fatal report.
type failureRecorder struct {
	testing.TB
	message string
	failed  bool
}

func (r *failureRecorder) Helper() {}

func (r *failureRecorder) Fatalf(format string, args ...any) {
	r.failed = true
	r.message = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

// runRecorded runs fn in its own goroutine, so a recorded Fatalf stops only
// that goroutine, and waits for it to finish.
func runRecorded(fn func()) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	<-done
}

// TestOutboxHelperDistinguishesMissingRowFromLookupError checks the outbox
// helper: a present row is returned, a missing row reports found=false, and any
// other lookup error fails the test instead of reading as a missing row.
func TestOutboxHelperDistinguishesMissingRowFromLookupError(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0)
	ctx := context.Background()
	if _, err := f.db.Pool.Exec(ctx, `INSERT INTO usage_outbox (organization_id, meter, window_start, quantity, amount_usd_micros, seal_time, next_attempt_time)
		VALUES ($1, $2, $3, 7, 9, $3, $3)`, org1, int16(classA), t0); err != nil {
		t.Fatal(err)
	}

	t.Run("present row", func(t *testing.T) {
		t.Parallel()
		rec := &failureRecorder{TB: t}
		var got outboxState
		var found bool
		runRecorded(func() { got, found = f.outboxContext(ctx, rec, org1, classA, t0) })
		if rec.failed {
			t.Fatalf("a present row failed the test: %s", rec.message)
		}
		if !found || got.quantity != 7 || got.amount != 9 || got.attempts != 0 || got.reported || !got.next.Equal(t0) {
			t.Fatalf("present row = %+v found=%v", got, found)
		}
	})

	t.Run("missing row", func(t *testing.T) {
		t.Parallel()
		rec := &failureRecorder{TB: t}
		var found bool
		runRecorded(func() { _, found = f.outboxContext(ctx, rec, org1, classB, t0) })
		if rec.failed {
			t.Fatalf("a missing row failed the test: %s", rec.message)
		}
		if found {
			t.Fatal("a missing row was reported as found")
		}
	})

	t.Run("query error fails the test", func(t *testing.T) {
		t.Parallel()
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		window := t0.Add(-time.Hour)
		rec := &failureRecorder{TB: t}
		var found bool
		runRecorded(func() { _, found = f.outboxContext(canceled, rec, org1, classA, window) })
		if !rec.failed {
			t.Fatal("a lookup error did not fail the test")
		}
		if found {
			t.Fatal("a lookup error was reported as found")
		}
		for _, want := range []string{org1, fmt.Sprint(classA), window.Format(time.RFC3339), "context canceled"} {
			if !strings.Contains(rec.message, want) {
				t.Fatalf("failure message %q misses %q", rec.message, want)
			}
		}
	})
}

// TestCounterHelperFailsOnCanceledContext is the control for the proxied
// fixture deadline: a read under a canceled or expired context fails the test
// with a message that names the query, instead of blocking or reading as zero.
func TestCounterHelperFailsOnCanceledContext(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0)
	ctx := context.Background()
	if _, err := f.db.Pool.Exec(ctx, `INSERT INTO usage_counters (organization_id, meter, window_start, quantity)
		VALUES ($1, $2, $3, 5)`, org1, int16(classA), t0); err != nil {
		t.Fatal(err)
	}

	t.Run("live context reads the sum", func(t *testing.T) {
		t.Parallel()
		rec := &failureRecorder{TB: t}
		var got int64
		runRecorded(func() { got = f.counterContext(ctx, rec, org1, classA, t0) })
		if rec.failed {
			t.Fatalf("a live read failed the test: %s", rec.message)
		}
		if got != 5 {
			t.Fatalf("counter = %d, want 5", got)
		}
	})

	t.Run("canceled context fails the test", func(t *testing.T) {
		t.Parallel()
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		rec := &failureRecorder{TB: t}
		runRecorded(func() { f.counterContext(canceled, rec, org1, classA, t0) })
		if !rec.failed {
			t.Fatal("a canceled read did not fail the test")
		}
		for _, want := range []string{"usage_counters", org1, fmt.Sprint(classA), t0.Format(time.RFC3339), "context canceled"} {
			if !strings.Contains(rec.message, want) {
				t.Fatalf("failure message %q misses %q", rec.message, want)
			}
		}
	})

	t.Run("expired context fails the test", func(t *testing.T) {
		t.Parallel()
		expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
		defer cancel()
		rec := &failureRecorder{TB: t}
		runRecorded(func() { f.counterContext(expired, rec, org1, classA, t0) })
		if !rec.failed || !strings.Contains(rec.message, "deadline exceeded") {
			t.Fatalf("an expired read failed=%v message=%q, want a deadline failure", rec.failed, rec.message)
		}
	})
}
