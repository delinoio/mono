// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package sandruncmd

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The wait timeout must cover a read of the saved organization settings too.
// A named pipe blocks the settings read until the released writer provides the
// saved organization.
func TestSessionWaitTimeoutBoundsSavedOrganizationRead(t *testing.T) { //nolint:paralleltest // Uses a named pipe and timing.
	f := newFixture(t)
	path := filepath.Join(f.cfg, configFile)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan result, 1)
	finished := make(chan struct{})
	t.Cleanup(func() {
		// Release a blocked settings reader before the temporary directory goes.
		if w, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_, _ = w.WriteString(`{"organization_id":"` + f.org + `"}`)
			_ = w.Close()
		}
		_ = os.Remove(path)
		select {
		case <-finished:
		case <-time.After(2 * time.Second):
		}
	})

	start := time.Now()
	go func() {
		defer close(finished)
		done <- f.run("", "session", "wait", "01990000-0000-7000-8000-000000000001", "--timeout", "300ms")
	}()
	var r result
	select {
	case r = <-done:
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("session wait exceeded its deadline while the saved organization read was blocked")
	}
	elapsed := time.Since(start)
	if elapsed > time.Second {
		t.Fatalf("session wait took %s, want it to end near the deadline", elapsed)
	}
	if r.code != ExitError || !strings.Contains(r.stderr, "deadline exceeded") {
		t.Fatalf("session wait = %d, stderr %q, want a deadline error", r.code, r.stderr)
	}
}
