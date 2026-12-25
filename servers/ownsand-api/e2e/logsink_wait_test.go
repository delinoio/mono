// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func appendLines(logs *logSink, lines ...string) {
	logs.mu.Lock()
	defer logs.mu.Unlock()
	logs.lines = append(logs.lines, lines...)
}

func TestWaitLogMessagesDelayedRecords(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		commandCtx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		// Model a successful command that exits just before its deadline.
		time.Sleep(time.Second - time.Millisecond)

		logs := &logSink{}
		appendLines(logs, `api: {"level":"INFO","msg":"billing_sandbox_paused"}`)
		done := make(chan []string, 1)
		go func() {
			done <- logs.waitForLogMessages(t.Context(), "api", logWaitBudget, "billing_sandbox_paused", "billing_sandbox_resumed")
		}()

		// Let the first scan find the second record missing before time advances.
		synctest.Wait()
		<-commandCtx.Done()
		synctest.Wait()
		select {
		case missing := <-done:
			t.Fatalf("the wait ended at the command deadline with missing = %q", missing)
		default:
		}

		appendLines(logs, `api: {"level":"INFO","msg":"billing_sandbox_resumed"}`)
		select {
		case missing := <-done:
			if len(missing) != 0 {
				t.Fatalf("missing = %q, want none", missing)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the wait did not end after the second record arrived")
		}
	})
}

func TestWaitLogMessagesReportsMissing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		logs := &logSink{}
		appendLines(logs,
			`api: {"level":"INFO","msg":"billing_sandbox_paused"}`,
			// Another process and a non-JSON line must not satisfy the wait.
			`agent0: {"level":"INFO","msg":"billing_sandbox_resumed"}`,
			`api: billing_sandbox_resumed`,
		)
		start := time.Now()
		missing := logs.waitForLogMessages(t.Context(), "api", logWaitBudget, "billing_sandbox_paused", "billing_sandbox_resumed")
		if want := []string{"billing_sandbox_resumed"}; !slices.Equal(missing, want) {
			t.Fatalf("missing = %q, want %q", missing, want)
		}
		if elapsed := time.Since(start); elapsed != logWaitBudget {
			t.Fatalf("the wait took %s, want %s", elapsed, logWaitBudget)
		}
	})
}

func TestWaitLogMessagesContextCancelEndsWait(t *testing.T) {
	t.Parallel()
	logs := &logSink{}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	missing := logs.waitForLogMessages(ctx, "api", time.Minute, "billing_sandbox_paused")
	if want := []string{"billing_sandbox_paused"}; !slices.Equal(missing, want) {
		t.Fatalf("missing = %q, want %q", missing, want)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("the wait took %s after the cancel, want it to end at once", elapsed)
	}
}

func TestWaitLogMessagesNoMessages(t *testing.T) {
	t.Parallel()
	if missing := (&logSink{}).waitForLogMessages(context.Background(), "api", time.Second); len(missing) != 0 {
		t.Fatalf("missing = %q, want none", missing)
	}
}

// TestWaitLogMessagesLateScanCannotSucceed holds the log lock through the
// wait budget and then adds the matching records and releases the lock. The
// scan that gets the lock after the budget must not turn the unmatched wait
// into a success, and the diagnostic keeps the order of msgs.
func TestWaitLogMessagesLateScanCannotSucceed(t *testing.T) {
	t.Parallel()
	logs := &logSink{}
	const budget = 50 * time.Millisecond
	logs.mu.Lock()
	done := make(chan []string, 1)
	go func() {
		done <- logs.waitForLogMessages(context.Background(), "api", budget, "billing_sandbox_resumed", "billing_sandbox_paused")
	}()
	time.Sleep(4 * budget)
	logs.lines = append(logs.lines,
		`api: {"level":"INFO","msg":"billing_sandbox_paused"}`,
		`api: {"level":"INFO","msg":"billing_sandbox_resumed"}`,
	)
	logs.mu.Unlock()
	select {
	case missing := <-done:
		if want := []string{"billing_sandbox_resumed", "billing_sandbox_paused"}; !slices.Equal(missing, want) {
			t.Fatalf("missing = %q, want %q", missing, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the wait did not end")
	}
}

// TestWaitLogMessagesEndedContextCannotSucceed starts the wait with a context
// that has ended already: records that are present must not satisfy it.
func TestWaitLogMessagesEndedContextCannotSucceed(t *testing.T) {
	t.Parallel()
	logs := &logSink{}
	appendLines(logs, `api: {"level":"INFO","msg":"billing_sandbox_paused"}`)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	missing := logs.waitForLogMessages(ctx, "api", time.Minute, "billing_sandbox_paused", "billing_sandbox_resumed")
	if want := []string{"billing_sandbox_paused", "billing_sandbox_resumed"}; !slices.Equal(missing, want) {
		t.Fatalf("missing = %q, want %q", missing, want)
	}
}

// TestWaitLogMessagesTimelyMatchSucceeds is the control of the late-scan
// tests: records that are present before the end satisfy the wait at once.
func TestWaitLogMessagesTimelyMatchSucceeds(t *testing.T) {
	t.Parallel()
	logs := &logSink{}
	appendLines(logs,
		`api: {"level":"INFO","msg":"billing_sandbox_paused"}`,
		`api: {"level":"INFO","msg":"billing_sandbox_resumed"}`,
	)
	if missing := logs.waitForLogMessages(context.Background(), "api", time.Minute, "billing_sandbox_resumed", "billing_sandbox_paused"); len(missing) != 0 {
		t.Fatalf("missing = %q, want none", missing)
	}
}

// deadlinePassedContext reports a deadline that has passed while its Err
// still returns nil. It models the gap between the deadline and the moment
// the timer of a context cancels it.
type deadlinePassedContext struct {
	context.Context
	deadline time.Time
}

func (c deadlinePassedContext) Deadline() (time.Time, bool) { return c.deadline, true }

func (deadlinePassedContext) Done() <-chan struct{} { return nil }

func (deadlinePassedContext) Err() error { return nil }

// TestMissingLogMessagesRejectsScanAtDeadline checks the observation boundary:
// a scan that gets the log lock at or after the deadline is discarded even
// when the cancellation of the context is not visible yet, and a scan before
// the deadline, with or without a deadline, still reports its result.
func TestMissingLogMessagesRejectsScanAtDeadline(t *testing.T) {
	t.Parallel()
	logs := &logSink{}
	appendLines(logs,
		`api: {"level":"INFO","msg":"billing_sandbox_paused"}`,
		`api: {"level":"INFO","msg":"billing_sandbox_resumed"}`,
	)
	msgs := []string{"billing_sandbox_resumed", "billing_sandbox_paused"}
	now := time.Now()
	for _, tc := range []struct {
		name     string
		deadline time.Time
	}{
		{name: "elapsed deadline", deadline: now.Add(-time.Hour)},
		{name: "deadline at the scan", deadline: now},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// A deadline that is already at or before the clock stays at or
			// before it when the scan reads the clock, so the case is exact.
			ctx := deadlinePassedContext{Context: context.Background(), deadline: tc.deadline}
			if missing, ok := logs.missingLogMessages(ctx, "api", msgs); ok || missing != nil {
				t.Fatalf("missingLogMessages = (%q, %t), want no result", missing, ok)
			}
		})
	}

	t.Run("timely deadline", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()
		missing, ok := logs.missingLogMessages(ctx, "api", msgs)
		if !ok || len(missing) != 0 {
			t.Fatalf("missingLogMessages = (%q, %t), want (none, true)", missing, ok)
		}
	})
	t.Run("no deadline", func(t *testing.T) {
		t.Parallel()
		missing, ok := logs.missingLogMessages(context.Background(), "api", msgs)
		if !ok || len(missing) != 0 {
			t.Fatalf("missingLogMessages = (%q, %t), want (none, true)", missing, ok)
		}
	})
	t.Run("canceled context", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if missing, ok := logs.missingLogMessages(ctx, "api", msgs); ok || missing != nil {
			t.Fatalf("missingLogMessages = (%q, %t), want no result", missing, ok)
		}
	})
}

// TestWaitLogMessagesPendingCancelCannotSucceed runs the whole wait with a
// context whose deadline has passed and whose cancellation is still pending:
// the matching records must not satisfy it, and the result is the full list in
// the order of msgs because no scan was timely.
func TestWaitLogMessagesPendingCancelCannotSucceed(t *testing.T) {
	t.Parallel()
	logs := &logSink{}
	appendLines(logs,
		`api: {"level":"INFO","msg":"billing_sandbox_paused"}`,
		`api: {"level":"INFO","msg":"billing_sandbox_resumed"}`,
	)
	ctx := deadlinePassedContext{Context: context.Background(), deadline: time.Now().Add(-time.Hour)}
	missing := logs.waitForLogMessages(ctx, "api", time.Minute, "billing_sandbox_resumed", "billing_sandbox_paused")
	if want := []string{"billing_sandbox_resumed", "billing_sandbox_paused"}; !slices.Equal(missing, want) {
		t.Fatalf("missing = %q, want %q", missing, want)
	}
}
