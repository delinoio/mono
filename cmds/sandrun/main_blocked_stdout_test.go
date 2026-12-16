// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// blockedStdoutTimeout bounds the wait for a full stdout pipe.
	blockedStdoutTimeout = 10 * time.Second
	// minBlockedPipeBytes is the smallest pipe buffer on the supported hosts
	// (16 KiB on macOS). A smaller unread count cannot be a full pipe.
	minBlockedPipeBytes = 16 << 10
	// blockedPipeStableFor is how long the unread count must stay unchanged
	// before the writer counts as blocked. A writer that still makes progress
	// changes the count.
	blockedPipeStableFor = 300 * time.Millisecond
	blockedPipePoll      = 20 * time.Millisecond
)

// unreadBytes returns the bytes that sit unread in the pipe (FIONREAD works
// on Linux and macOS).
func unreadBytes(f *os.File) (int, error) {
	conn, err := f.SyscallConn()
	if err != nil {
		return 0, err
	}
	var n int
	var ioctlErr error
	if err := conn.Control(func(fd uintptr) {
		n, ioctlErr = unix.IoctlGetInt(int(fd), fionread)
	}); err != nil {
		return 0, err
	}
	return n, ioctlErr
}

// awaitBlockedPipe waits until a writer has filled the pipe behind readEnd and
// is blocked on it: the unread count reaches at least minBlockedPipeBytes and
// stays unchanged for blockedPipeStableFor. The fixture writes far more than
// any pipe holds, so a count that no longer grows means a pending write. The
// count is not compared with the pipe capacity: Linux stores writes in
// page-sized slots, so a full pipe can hold fewer unread bytes than its
// capacity (about 50 KB of a 64 KiB pipe in the interrupt test). abort reports
// a reason to stop early, such as a child that already exited. The wait fails
// after timeout, so a child that never writes cannot hang the test.
func awaitBlockedPipe(readEnd *os.File, timeout time.Duration, abort func() error) error {
	need := minBlockedPipeBytes
	deadline := time.Now().Add(timeout)
	last, stableSince := -1, time.Now()
	for time.Now().Before(deadline) {
		if abort != nil {
			if err := abort(); err != nil {
				return err
			}
		}
		n, err := unreadBytes(readEnd)
		if err != nil {
			return fmt.Errorf("count unread stdout bytes: %w", err)
		}
		if n != last {
			last, stableSince = n, time.Now()
		}
		if last >= need && time.Since(stableSince) >= blockedPipeStableFor {
			return nil
		}
		time.Sleep(blockedPipePoll)
	}
	return fmt.Errorf("stdout never filled: %d unread bytes after %v, want at least %d and no further progress",
		max(last, 0), timeout, need)
}

// TestAwaitBlockedPipeFailsWithinBound proves the readiness check fails with a
// clear message when the child never fills the pipe, and does not hang.
func TestAwaitBlockedPipeFailsWithinBound(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"never writes":                "0 unread bytes",
		"stops before the pipe fills": "100 unread bytes",
	}
	for name, want := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			readEnd, writeEnd, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = readEnd.Close(); _ = writeEnd.Close() })
			if strings.Contains(want, "100") {
				if _, err := writeEnd.Write(make([]byte, 100)); err != nil {
					t.Fatal(err)
				}
			}
			start := time.Now()
			err = awaitBlockedPipe(readEnd, 500*time.Millisecond, nil)
			if err == nil || !strings.Contains(err.Error(), "stdout never filled") || !strings.Contains(err.Error(), want) {
				t.Fatalf("awaitBlockedPipe = %v, want a stdout-never-filled error with %q", err, want)
			}
			if elapsed := time.Since(start); elapsed > 5*time.Second {
				t.Fatalf("awaitBlockedPipe took %v, want it bounded by its timeout", elapsed)
			}
		})
	}
}

// TestAwaitBlockedPipeReportsAbort proves an early child exit ends the wait.
func TestAwaitBlockedPipeReportsAbort(t *testing.T) {
	t.Parallel()
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = readEnd.Close(); _ = writeEnd.Close() })
	exited := errors.New("child exited")
	if err := awaitBlockedPipe(readEnd, 5*time.Second, func() error { return exited }); !errors.Is(err, exited) {
		t.Fatalf("awaitBlockedPipe = %v, want the abort error", err)
	}
}

// TestAwaitBlockedPipeAcceptsFullPipe proves a writer blocked on a full pipe is
// reported as ready.
func TestAwaitBlockedPipeAcceptsFullPipe(t *testing.T) {
	t.Parallel()
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = readEnd.Close(); _ = writeEnd.Close() })
	go func() {
		// Blocks once the pipe is full; the closed pipe releases it.
		_, _ = writeEnd.Write(make([]byte, 1<<20))
	}()
	if err := awaitBlockedPipe(readEnd, blockedStdoutTimeout, nil); err != nil {
		t.Fatal(err)
	}
}
