// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package sandruncmd

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/delino/internal/signin"
	"github.com/delinoio/mono/cmds/delino/internal/signin/signintest"
	"github.com/delinoio/mono/cmds/internal/credstore"
)

// A blocked pending-publication read must not keep a bounded wait running
// after its deadline. The refresh result is already recoverable in its own
// pending file when the scan reaches the blocked path.
func TestSessionWaitDeadlineEndsWithBlockedPendingRead(t *testing.T) { //nolint:paralleltest // Uses a named pipe and timing.
	const id = "01990000-0000-7000-8000-000000000001"
	f := newFixture(t)
	f.env[EnvOrganization] = f.org
	l := signintest.NewLogto(t)
	l.SetAccessToken(f.srv.AccessToken)
	l.SignIn(t, f.dir, nil)
	var polls atomic.Int32
	f.httpClient = runningSessionClient(t, id, f.srv.AccessToken, &polls)
	blocked := filepath.Join(f.dir, "pending-00000000000000000000-blocked.json")
	fifoErr := make(chan error, 1)
	l.Hold(func(string) {
		err := syscall.Mkfifo(blocked, 0o600)
		if errors.Is(err, fs.ErrExist) {
			err = nil
		}
		fifoErr <- err
	})
	t.Cleanup(func() {
		// Release a blocked reader before removing the named pipe.
		if w, err := os.OpenFile(blocked, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_, _ = w.WriteString("{}")
			_ = w.Close()
		}
		_ = os.Remove(blocked)
	})
	done := make(chan result, 1)
	start := time.Now()
	go func() { done <- f.run("", "session", "wait", id, "--timeout", "300ms") }()
	var r result
	select {
	case r = <-done:
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("session wait exceeded its deadline while a pending publication read was blocked")
	}
	elapsed := time.Since(start)
	if err := <-fifoErr; err != nil {
		t.Fatalf("create blocked pending file: %v", err)
	}
	l.Hold(nil)
	if elapsed > time.Second {
		t.Fatalf("session wait took %s, want it to end near the deadline", elapsed)
	}
	if r.code != ExitOK || !strings.Contains(r.stdout, "RUNNING") {
		t.Fatalf("session wait = %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	if err := os.Remove(blocked); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	pending, err := (credstore.Store{Dir: f.dir}).PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Fatalf("%d pending publications remain, want the deferred publication", len(pending))
	}
	if n := l.Refreshes(signin.SandRun.Resource); n != 1 || l.Revoked() {
		t.Fatalf("refreshes %d, revoked %v; want 1 and false", n, l.Revoked())
	}
}
