// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestReadFixtureStartupReply covers how the supervisor fixture reports a
// startup that fails: the supervisor's own error must reach the test log, not
// only the io.EOF of its closed reply pipe.
func TestReadFixtureStartupReply(t *testing.T) {
	t.Parallel()
	const wait = 5 * time.Second

	newPipe := func(t *testing.T) (*os.File, *os.File) {
		t.Helper()
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { r.Close(); w.Close() })
		return r, w
	}

	t.Run("EOF reports the supervisor error that is stored after the pipe closes", func(t *testing.T) {
		t.Parallel()
		r, w := newPipe(t)
		done := make(chan struct{})
		var supErr atomic.Value
		want := errors.New("start the guest watcher: boom")
		go func() {
			// The supervisor closes the reply pipe first and returns later.
			w.Close()
			time.Sleep(100 * time.Millisecond)
			supErr.Store(want)
			close(done)
		}()
		_, err := readFixtureStartupReply(r, done, &supErr, wait)
		if err == nil || !errors.Is(err, want) || !strings.Contains(err.Error(), "EOF") {
			t.Fatalf("err = %v; want it to wrap the supervisor error %q and name the EOF", err, want)
		}
	})

	t.Run("EOF without a stored error keeps the missing reply diagnostic", func(t *testing.T) {
		t.Parallel()
		r, w := newPipe(t)
		done := make(chan struct{})
		close(done)
		var supErr atomic.Value
		w.Close()
		_, err := readFixtureStartupReply(r, done, &supErr, wait)
		if err == nil || !strings.Contains(err.Error(), "want a helper PID") || !strings.Contains(err.Error(), "EOF") {
			t.Fatalf("err = %v; want the missing-reply diagnostic with the EOF", err)
		}
	})

	t.Run("EOF from a supervisor that never returns stops waiting at the bound", func(t *testing.T) {
		t.Parallel()
		r, w := newPipe(t)
		var supErr atomic.Value
		w.Close()
		start := time.Now()
		_, err := readFixtureStartupReply(r, make(chan struct{}), &supErr, 50*time.Millisecond)
		if err == nil || !strings.Contains(err.Error(), "want a helper PID") {
			t.Fatalf("err = %v; want the missing-reply diagnostic", err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("waited %v; want about the 50ms bound", elapsed)
		}
	})

	t.Run("invalid PID with a live writer reports without waiting", func(t *testing.T) {
		t.Parallel()
		r, w := newPipe(t)
		// The writer stays open and the supervisor never finishes: waiting
		// for either would hit the test timeout.
		if _, err := w.WriteString(`{"PID":0,"Error":"no pid"}` + "\n"); err != nil {
			t.Fatal(err)
		}
		var supErr atomic.Value
		start := time.Now()
		reply, err := readFixtureStartupReply(r, make(chan struct{}), &supErr, wait)
		if err == nil || reply.Error != "no pid" || !strings.Contains(err.Error(), "want a helper PID") {
			t.Fatalf("reply = %+v, err = %v; want the helper PID diagnostic with the reply", reply, err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("took %v; want an immediate report", elapsed)
		}
	})

	t.Run("positive PID is usable before the supervisor completes", func(t *testing.T) {
		t.Parallel()
		r, w := newPipe(t)
		if _, err := w.WriteString(`{"PID":4242}` + "\n"); err != nil {
			t.Fatal(err)
		}
		var supErr atomic.Value
		reply, err := readFixtureStartupReply(r, make(chan struct{}), &supErr, wait)
		if err != nil || reply.PID != 4242 {
			t.Fatalf("reply = %+v, err = %v; want PID 4242", reply, err)
		}
	})
}
