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
		logs := &logSink{}
		appendLines(logs, `api: {"level":"INFO","msg":"billing_sandbox_paused"}`)
		done := make(chan []string, 1)
		go func() {
			done <- logs.waitForLogMessages(t.Context(), "api", logWaitBudget, "billing_sandbox_paused", "billing_sandbox_resumed")
		}()

		// Wait for the first scan to finish without advancing the fake clock.
		// A polling waiter blocks on its ticker after finding the second record missing.
		synctest.Wait()
		select {
		case missing := <-done:
			t.Fatalf("the wait ended with missing = %q before the second record arrived", missing)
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
	logs := &logSink{}
	appendLines(logs,
		`api: {"level":"INFO","msg":"billing_sandbox_paused"}`,
		// Another process and a non-JSON line must not satisfy the wait.
		`agent0: {"level":"INFO","msg":"billing_sandbox_resumed"}`,
		`api: billing_sandbox_resumed`,
	)
	start := time.Now()
	missing := logs.waitForLogMessages(context.Background(), "api", 200*time.Millisecond, "billing_sandbox_paused", "billing_sandbox_resumed")
	if want := []string{"billing_sandbox_resumed"}; !slices.Equal(missing, want) {
		t.Fatalf("missing = %q, want %q", missing, want)
	}
	if elapsed := time.Since(start); elapsed < 150*time.Millisecond || elapsed > 5*time.Second {
		t.Fatalf("the wait took %s, want it to use its 200ms budget", elapsed)
	}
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
