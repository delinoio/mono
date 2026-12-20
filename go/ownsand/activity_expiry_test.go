// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// TestActivityTouchAtIdleDeadlineExpiresForGood checks that a byte that
// arrives at or after the idle deadline does not refresh the activity, runs
// the expiry callback once and leaves the activity expired for every later
// byte, while a byte before the deadline extends it.
func TestActivityTouchAtIdleDeadlineExpiresForGood(t *testing.T) {
	t.Parallel()
	var f fakeElapsed
	expired := 0
	a := newFakeActivity(&f)
	a.stall = 10 * time.Second
	a.onExpire = func() { expired++ }

	f.advance(10*time.Second - time.Nanosecond)
	if !a.touch() || expired != 0 {
		t.Fatalf("a byte one nanosecond before the deadline: live = false or %d expiries, want live and none", expired)
	}
	// The previous byte moved the deadline.
	f.advance(10*time.Second - time.Nanosecond)
	if !a.touch() {
		t.Fatal("a byte before the moved deadline did not extend the activity")
	}
	f.advance(10 * time.Second)
	if a.touch() || expired != 1 {
		t.Fatalf("a byte at the deadline: live = true or %d expiries, want expired once", expired)
	}
	if got := a.idle(); got != 10*time.Second {
		t.Fatalf("idle after an expired byte = %v, want 10s (not refreshed)", got)
	}
	// Expiry is final, also for a byte that arrives within the limit of the
	// time of the last refresh, and it runs the callback only once.
	f.advance(-9 * time.Second)
	if a.touch() || expired != 1 {
		t.Fatalf("a byte after expiry: live = true or %d expiries, want expired and one callback", expired)
	}
}

// TestActivityBodyDiscardsBytesAfterIdleDeadline checks that a body read that
// returns bytes at or after the idle deadline delivers none of them and fails
// with the stall error, even together with io.EOF.
func TestActivityBodyDiscardsBytesAfterIdleDeadline(t *testing.T) {
	t.Parallel()
	var f fakeElapsed
	a := newFakeActivity(&f)
	a.stall = 10 * time.Second
	body := &activityBody{ReadCloser: io.NopCloser(&eofWithDataReader{data: []byte("late")}), a: a}

	f.advance(10 * time.Second)
	buf := make([]byte, 8)
	if n, err := body.Read(buf); n != 0 || !errors.Is(err, errStall) {
		t.Fatalf("Read = %d, %v, want 0 and the stall error", n, err)
	}

	// A read that returns no byte is no activity and is not discarded.
	var g fakeElapsed
	b := newFakeActivity(&g)
	b.stall = 10 * time.Second
	empty := &activityBody{ReadCloser: io.NopCloser(strings.NewReader("")), a: b}
	g.advance(20 * time.Second)
	if n, err := empty.Read(buf); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("empty Read = %d, %v, want 0 and EOF", n, err)
	}
}
