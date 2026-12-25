// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

// recordT stands in for *testing.T so a test can observe the failure that a
// polling helper reports. Fatalf ends the calling goroutine like the real one.
type recordT struct {
	ctx    context.Context
	failed chan string
}

func (r *recordT) Helper()                   {}
func (r *recordT) Context() context.Context  { return r.ctx }
func (r *recordT) Fatalf(f string, a ...any) { r.failed <- fmt.Sprintf(f, a...); runtime.Goexit() }

// runPoll runs fn on its own goroutine and returns the recorded failure, or
// "" when fn returned. It fails the test when fn outlives limit.
func runPoll(t *testing.T, rt *recordT, limit time.Duration, fn func()) (msg string, took time.Duration) {
	t.Helper()
	done := make(chan struct{})
	start := time.Now()
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(limit):
		t.Fatalf("polling helper still blocked after %v", limit)
	}
	select {
	case msg = <-rt.failed:
	default:
	}
	return msg, time.Since(start)
}

// observe stands in for a ghWorld RPC observation against srv.
func observe(t pollT, srv *httptest.Server) error {
	req, err := http.NewRequestWithContext(observeCtx(t), http.MethodGet, srv.URL, nil)
	if err != nil {
		return err
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func TestObservationDeadlineEventuallyBoundsStalledRPC(t *testing.T) {
	t.Parallel()
	stalled := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	t.Cleanup(stalled.Close)
	rt := &recordT{ctx: t.Context(), failed: make(chan string, 1)}
	msg, took := runPoll(t, rt, 10*time.Second, func() {
		eventuallyWithin(rt, 300*time.Millisecond, "runner to register", func() bool {
			if err := observe(rt, stalled); err != nil {
				observeFatal(rt, err)
			}
			return true
		})
	})
	if !strings.Contains(msg, "runner to register") || !strings.Contains(msg, "deadline exceeded") {
		t.Fatalf("diagnostic %q does not name the condition and the deadline", msg)
	}
	if took > 3*time.Second {
		t.Fatalf("eventually returned after %v, want about the 300ms window", took)
	}
}

func TestObservationDeadlineStaysFailsOnStalledRPC(t *testing.T) {
	t.Parallel()
	stalled := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	t.Cleanup(stalled.Close)
	rt := &recordT{ctx: t.Context(), failed: make(chan string, 1)}
	msg, took := runPoll(t, rt, 10*time.Second, func() {
		staysWithin(rt, 200*time.Millisecond, 100*time.Millisecond, "no runner is created", func() bool {
			if err := observe(rt, stalled); err != nil {
				observeFatal(rt, err)
			}
			return true
		})
	})
	if !strings.Contains(msg, "no runner is created") || !strings.Contains(msg, "deadline exceeded") {
		t.Fatalf("diagnostic %q does not name the condition and the deadline", msg)
	}
	if took > 3*time.Second {
		t.Fatalf("stays returned after %v, want about the 300ms budget", took)
	}
}

func TestObservationDeadlineNormalResponseKept(t *testing.T) {
	t.Parallel()
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	t.Cleanup(ok.Close)
	rt := &recordT{ctx: t.Context(), failed: make(chan string, 1)}
	calls := 0
	msg, _ := runPoll(t, rt, 10*time.Second, func() {
		eventuallyWithin(rt, time.Second, "second poll succeeds", func() bool {
			if err := observe(rt, ok); err != nil {
				observeFatal(rt, err)
			}
			calls++
			return calls >= 2
		})
		staysWithin(rt, 150*time.Millisecond, time.Second, "state holds", func() bool {
			return observe(rt, ok) == nil
		})
	})
	if msg != "" || calls != 2 {
		t.Fatalf("control run failed: msg %q, calls %d", msg, calls)
	}
}

func TestObservationDeadlineEventuallyRejectsLateTrueObservation(t *testing.T) {
	t.Parallel()
	rt := &recordT{ctx: t.Context(), failed: make(chan string, 1)}
	msg, _ := runPoll(t, rt, 10*time.Second, func() {
		eventuallyWithin(rt, 100*time.Millisecond, "runner to register", func() bool {
			// The condition becomes true only after the budget has ended.
			time.Sleep(250 * time.Millisecond)
			return true
		})
	})
	if !strings.Contains(msg, "timed out waiting for runner to register") {
		t.Fatalf("late true observation was accepted or misreported: %q", msg)
	}
}

func TestObservationDeadlineEventuallyAcceptsInBudgetTrueObservation(t *testing.T) {
	t.Parallel()
	rt := &recordT{ctx: t.Context(), failed: make(chan string, 1)}
	calls := 0
	msg, _ := runPoll(t, rt, 10*time.Second, func() {
		eventuallyWithin(rt, 5*time.Second, "runner to register", func() bool {
			calls++
			return calls >= 2
		})
	})
	if msg != "" || calls != 2 {
		t.Fatalf("in-budget true observation failed: msg %q, calls %d", msg, calls)
	}
}

func TestObservationDeadlineStaysFailsOnChangeInLastInterval(t *testing.T) {
	t.Parallel()
	rt := &recordT{ctx: t.Context(), failed: make(chan string, 1)}
	const window = 300 * time.Millisecond
	// The condition flips 20ms before the window ends, after the last periodic
	// sample but before the end of the window.
	flipAt := time.Now().Add(window - 20*time.Millisecond)
	msg, _ := runPoll(t, rt, 10*time.Second, func() {
		staysWithin(rt, window, time.Second, "state holds", func() bool {
			return time.Now().Before(flipAt)
		})
	})
	if msg != "state holds changed" {
		t.Fatalf("change in the last interval of the window was missed: %q", msg)
	}
}

func TestObservationDeadlineStaysKeepsUnchangedConditionToWindowEnd(t *testing.T) {
	t.Parallel()
	rt := &recordT{ctx: t.Context(), failed: make(chan string, 1)}
	const window = 300 * time.Millisecond
	start := time.Now()
	var last time.Time
	msg, _ := runPoll(t, rt, 10*time.Second, func() {
		staysWithin(rt, window, time.Second, "state holds", func() bool {
			last = time.Now()
			return true
		})
	})
	if msg != "" {
		t.Fatalf("control run failed: %q", msg)
	}
	if last.Sub(start) < window {
		t.Fatalf("last sample at %v, want one at or after the %v window end", last.Sub(start), window)
	}
}

// TestAwaitUnlinkWithDispatchNamesStalledPhase pins the local bound on the wait
// that follows the opened deletion gate of the unlink tests.
func TestAwaitUnlinkWithDispatchNamesStalledPhase(t *testing.T) {
	t.Parallel()
	run := func(t *testing.T, finalWindow, passWindow time.Duration, done <-chan error, pass func(context.Context)) (error, string) {
		t.Helper()
		rt := &recordT{ctx: t.Context(), failed: make(chan string, 1)}
		var got error
		msg, _ := runPoll(t, rt, 5*time.Second, func() {
			got = awaitUnlinkWithDispatch(rt, t.Context(), finalWindow, passWindow, done, pass)
		})
		return got, msg
	}
	t.Run("returns the unlink result while passes keep running", func(t *testing.T) {
		t.Parallel()
		done := make(chan error, 1)
		want := errors.New("unlink result")
		passes := 0
		got, msg := run(t, time.Second, time.Second, done, func(context.Context) {
			if passes++; passes == 3 {
				done <- want
			}
		})
		if msg != "" || !errors.Is(got, want) || passes != 3 {
			t.Fatalf("got %v, failure %q after %d passes", got, msg, passes)
		}
	})
	t.Run("names the final unlink result when passes return and unlink does not", func(t *testing.T) {
		t.Parallel()
		_, msg := run(t, 100*time.Millisecond, time.Second, make(chan error), func(context.Context) {
			time.Sleep(5 * time.Millisecond)
		})
		if !strings.Contains(msg, "final unlink result") {
			t.Fatalf("failure = %q, want the final unlink result phase", msg)
		}
	})
	t.Run("rejects a result that arrives after the total deadline", func(t *testing.T) {
		t.Parallel()
		done := make(chan error, 1)
		got, msg := run(t, 100*time.Millisecond, time.Second, done, func(context.Context) {
			// The pass returns on its own, past the total window, with the
			// result ready.
			time.Sleep(200 * time.Millisecond)
			done <- errors.New("late unlink result")
		})
		if got != nil || !strings.Contains(msg, "final unlink result") {
			t.Fatalf("got %v, failure %q, want the final unlink result failure and no result", got, msg)
		}
	})
	t.Run("rejects a late result when the pass also stalls", func(t *testing.T) {
		t.Parallel()
		done := make(chan error, 1)
		got, msg := run(t, 100*time.Millisecond, 200*time.Millisecond, done, func(ctx context.Context) {
			<-ctx.Done()
			done <- errors.New("late unlink result")
		})
		if got != nil || msg == "" {
			t.Fatalf("got %v, failure %q, want a failure and no result", got, msg)
		}
	})
	t.Run("accepts a result that a pass delivers within the total deadline", func(t *testing.T) {
		t.Parallel()
		done := make(chan error, 1)
		want := errors.New("on-time unlink result")
		got, msg := run(t, time.Second, time.Second, done, func(context.Context) {
			time.Sleep(10 * time.Millisecond)
			done <- want
		})
		if msg != "" || !errors.Is(got, want) {
			t.Fatalf("got %v, failure %q, want the on-time result", got, msg)
		}
	})
	t.Run("keeps the dispatch pass phase for a stall within the total window", func(t *testing.T) {
		t.Parallel()
		_, msg := run(t, time.Second, 100*time.Millisecond, make(chan error), func(ctx context.Context) {
			<-ctx.Done()
		})
		if !strings.Contains(msg, "dispatch pass") || strings.Contains(msg, "final unlink result") {
			t.Fatalf("failure = %q, want only the dispatch pass phase", msg)
		}
	})
	t.Run("names the dispatch pass when a pass blocks until its context ends", func(t *testing.T) {
		t.Parallel()
		_, msg := run(t, time.Minute, 100*time.Millisecond, make(chan error), func(ctx context.Context) {
			<-ctx.Done()
		})
		if !strings.Contains(msg, "dispatch pass") {
			t.Fatalf("failure = %q, want the dispatch pass phase", msg)
		}
	})
}
