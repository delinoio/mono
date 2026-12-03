// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// fakeElapsed is a controlled monotonic clock for an activity, so the tests
// below depend on no sleep and no timer resolution.
type fakeElapsed struct{ ns atomic.Int64 }

func (f *fakeElapsed) advance(d time.Duration) { f.ns.Add(int64(d)) }
func (f *fakeElapsed) elapsed() time.Duration  { return time.Duration(f.ns.Load()) }

func newFakeActivity(f *fakeElapsed) *activity {
	a := &activity{base: time.Now(), elapsed: f.elapsed}
	a.touch()
	return a
}

func TestActivityIdleGrowsWithElapsedTimeAndTouchResetsIt(t *testing.T) {
	t.Parallel()
	var f fakeElapsed
	a := newFakeActivity(&f)
	if got := a.idle(); got != 0 {
		t.Fatalf("idle of a new activity = %v, want 0", got)
	}
	f.advance(89 * time.Second)
	if got := a.idle(); got != 89*time.Second {
		t.Fatalf("idle = %v, want 89s", got)
	}
	a.touch()
	if got := a.idle(); got != 0 {
		t.Fatalf("idle after touch = %v, want 0", got)
	}
	f.advance(90 * time.Second)
	if got := a.idle(); got < defaultTiming().streamStall {
		t.Fatalf("idle = %v, want at least the stall timeout %v", got, defaultTiming().streamStall)
	}
}

func TestActivityIdleNeverNegative(t *testing.T) {
	t.Parallel()
	var f fakeElapsed
	f.advance(time.Minute)
	a := newFakeActivity(&f)
	// A clock that moves back must not report a negative idle time.
	f.advance(-10 * time.Second)
	if got := a.idle(); got != 0 {
		t.Fatalf("idle = %v, want 0", got)
	}
}

// TestActivityBaseKeepsMonotonicReading guards the property that makes the
// idle time immune to a wall-clock step: time.Since uses the monotonic
// reading of its argument. Round(0), a Unix-time round trip or a Local/UTC
// conversion that strips it would make idle() wall-clock based again, and
// the String form of a Time shows the reading as "m=".
func TestActivityBaseKeepsMonotonicReading(t *testing.T) {
	t.Parallel()
	a := newActivity()
	if !strings.Contains(a.base.String(), " m=") {
		t.Fatalf("activity base %q has no monotonic clock reading", a.base.String())
	}
	if stripped := time.Unix(0, a.base.UnixNano()); strings.Contains(stripped.String(), " m=") {
		t.Fatalf("control: a Unix-time rebuild %q unexpectedly keeps a monotonic reading", stripped.String())
	}
	// With the real clock the idle time is small and a touch never raises it.
	if got := a.idle(); got < 0 || got > time.Minute {
		t.Fatalf("idle of a new activity = %v", got)
	}
}

func TestActivityBodyReadResetsIdle(t *testing.T) {
	t.Parallel()
	var f fakeElapsed
	a := newFakeActivity(&f)
	body := &activityBody{ReadCloser: io.NopCloser(strings.NewReader("abc")), a: a}

	f.advance(60 * time.Second)
	if got := a.idle(); got != 60*time.Second {
		t.Fatalf("idle = %v, want 60s", got)
	}
	buf := make([]byte, 2)
	if n, err := body.Read(buf); n != 2 || err != nil {
		t.Fatalf("Read = %d, %v", n, err)
	}
	if got := a.idle(); got != 0 {
		t.Fatalf("idle after a byte = %v, want 0", got)
	}

	// A read that returns no byte (here the end of the body) does not reset it.
	f.advance(30 * time.Second)
	buf = make([]byte, 8)
	if n, _ := body.Read(buf); n != 1 {
		t.Fatalf("Read = %d, want 1", n)
	}
	f.advance(10 * time.Second)
	if n, err := body.Read(buf); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("Read = %d, %v, want 0, EOF", n, err)
	}
	if got := a.idle(); got != 10*time.Second {
		t.Fatalf("idle after an empty read = %v, want 10s", got)
	}
}

// eofWithDataReader returns its whole payload together with io.EOF in one
// Read call, the case that io.Reader permits and strings.Reader never
// produces.
type eofWithDataReader struct{ data []byte }

func (r *eofWithDataReader) Read(p []byte) (int, error) {
	n := copy(p, r.data)
	r.data = r.data[n:]
	if len(r.data) == 0 {
		return n, io.EOF
	}
	return n, nil
}

// TestActivityBodyReadResetsIdleOnFinalByteWithEOF guards that a byte
// returned together with io.EOF still counts as activity, and that Read
// passes the byte count and the error through unchanged.
func TestActivityBodyReadResetsIdleOnFinalByteWithEOF(t *testing.T) {
	t.Parallel()
	var f fakeElapsed
	a := newFakeActivity(&f)
	body := &activityBody{ReadCloser: io.NopCloser(&eofWithDataReader{data: []byte("z")}), a: a}

	f.advance(45 * time.Second)
	if got := a.idle(); got != 45*time.Second {
		t.Fatalf("idle = %v, want 45s", got)
	}
	buf := make([]byte, 4)
	n, err := body.Read(buf)
	if n != 1 || err != io.EOF { //nolint:errorlint // The pass-through must return io.EOF itself, not a wrapper.
		t.Fatalf("Read = %d, %v, want 1, io.EOF", n, err)
	}
	if got := a.idle(); got != 0 {
		t.Fatalf("idle after a final byte with EOF = %v, want 0", got)
	}
}

// TestStallContextByteBeforeExpiryResetsIdle runs the real stall detector
// under virtual time. Bytes arrive for twice the stall timeout, which a
// detector that does not reset on a byte would cancel. After the last byte the
// stream must stay live through the whole idle interval, up to the first
// detector check that is eligible to cancel, and be cancelled with errStall
// exactly at that check. Virtual time makes both bounds exact, with no real
// sleeps.
func TestStallContextByteBeforeExpiryResetsIdle(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := &Client{timing: testTiming()}
		c.timing.streamStall = 600 * time.Millisecond
		tick := c.timing.streamStall / 20 // mirrors stallContext's check period

		start := time.Now()
		actx, _, stop := c.stallContext(context.Background(), nil, time.Time{})
		defer stop()
		a, ok := actx.Value(activityKey{}).(*activity)
		if !ok {
			t.Fatal("stall context carries no activity")
		}

		var last time.Time
		for time.Since(start) < 2*c.timing.streamStall {
			a.touch()
			last = time.Now()
			time.Sleep(10 * time.Millisecond)
			synctest.Wait()
			if err := context.Cause(actx); err != nil {
				t.Fatalf("stream cancelled with %v while bytes still arrive", err)
			}
		}

		// The detector checks at start + k*tick and cancels at the first check
		// whose idle time reaches the stall timeout.
		firstEligible := start.Add((last.Add(c.timing.streamStall).Sub(start) + tick - 1) / tick * tick)

		// One nanosecond before that check, the stream is still live.
		time.Sleep(time.Until(firstEligible) - time.Nanosecond)
		synctest.Wait()
		if err := context.Cause(actx); err != nil {
			t.Fatalf("stream cancelled with %v before the first eligible check", err)
		}

		// At that check, the stream is cancelled with errStall.
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if cause := context.Cause(actx); !errors.Is(cause, errStall) {
			t.Fatalf("cause = %v, want errStall at the first eligible check", cause)
		}
	})
}
