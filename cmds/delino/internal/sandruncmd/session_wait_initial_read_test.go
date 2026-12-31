// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package sandruncmd

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/internal/credstore"
)

// A wait timeout must bound the initial credential read too. A named pipe
// blocks the read until the timeout ends; without the wait deadline the command
// would wait for the store wait limit.
func TestSessionWaitTimeoutBoundsInitialCredentialRead(t *testing.T) { //nolint:paralleltest // Uses a named pipe and timing.
	f := newFixture(t)
	f.env[EnvOrganization] = f.org
	path := filepath.Join(f.dir, credstore.FileName)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	// Release the reader goroutine that remains blocked after the deadline.
	t.Cleanup(func() {
		if w, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = w.Close()
		}
	})
	done := make(chan result, 1)
	start := time.Now()
	go func() {
		done <- f.run("", "session", "wait", "01990000-0000-7000-8000-000000000001", "--timeout", "300ms")
	}()
	select {
	case r := <-done:
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("session wait took %s, want the wait timeout", elapsed)
		}
		if r.code != ExitError || !strings.Contains(r.stderr, "deadline exceeded") {
			t.Fatalf("session wait = %d, stderr %q, want a deadline error", r.code, r.stderr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("session wait did not bound the initial credential read with the timeout")
	}
}
