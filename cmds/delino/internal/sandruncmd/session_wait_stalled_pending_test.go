// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package sandruncmd

import (
	"encoding/json"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/delino/internal/signin"
	"github.com/delinoio/mono/cmds/delino/internal/signin/signintest"
	"github.com/delinoio/mono/cmds/internal/credstore"
)

// A stalled read of a regular pending file must end a bounded session wait at
// its deadline without polling, while the rotated credential stays recoverable.
func TestSessionWaitDeadlineEndsWithStalledRegularPendingRead(t *testing.T) { //nolint:paralleltest // Uses the pending read hook and timing.
	const id = "01990000-0000-7000-8000-000000000001"
	f := newFixture(t)
	f.env[EnvOrganization] = f.org
	l := signintest.NewLogto(t)
	l.SetAccessToken(f.srv.AccessToken)
	l.SignIn(t, f.dir, nil)
	var polls atomic.Int32
	f.httpClient = runningSessionClient(t, id, f.srv.AccessToken, &polls)

	started := make(chan struct{}, 1)
	stalledDone := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseRead := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseRead)
	restore := credstore.SetPendingFileReadHookForTest(func(path string) ([]byte, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		b, err := os.ReadFile(path)
		select {
		case stalledDone <- struct{}{}:
		default:
		}
		return b, err
	})
	t.Cleanup(restore)
	created := make(chan error, 1)
	l.Hold(func(string) {
		_, err := (credstore.Store{Dir: f.dir}).SavePending([]byte("{}"))
		created <- err
	})
	done := make(chan result, 1)
	start := time.Now()
	go func() { done <- f.run("", "session", "wait", id, "--timeout", "300ms") }()
	var r result
	select {
	case r = <-done:
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("session wait exceeded its deadline while a regular pending read stalled")
	}
	elapsed := time.Since(start)
	if err := <-created; err != nil {
		t.Fatalf("create regular pending file: %v", err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("regular pending read did not stall")
	}
	l.Hold(nil)
	if elapsed > time.Second {
		t.Fatalf("session wait took %s, want it to end near the deadline", elapsed)
	}
	if r.code != ExitError || r.stdout != "" || !strings.Contains(r.stderr, "deadline exceeded") {
		t.Fatalf("session wait = %d, stdout %q, stderr %q, want a deadline error", r.code, r.stdout, r.stderr)
	}
	if got := polls.Load(); got != 0 {
		t.Fatalf("%d polls, want none", got)
	}
	releaseRead()
	select {
	case <-stalledDone:
	case <-time.After(time.Second):
		t.Fatal("stalled pending read did not finish after release")
	}
	st := credstore.Store{Dir: f.dir}
	pending, err := st.PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 2 {
		t.Fatalf("%d pending publications remain, want the stalled file and the rotated credential", len(pending))
	}
	rotated := false
	for _, p := range pending {
		var pub struct {
			Record struct {
				RefreshID string `json:"refresh_id"`
			} `json:"record"`
		}
		if json.Unmarshal(p.Content, &pub) == nil && pub.Record.RefreshID != "" {
			rotated = true
			break
		}
	}
	if !rotated {
		t.Fatal("the rotated credential is not in the retained pending publications")
	}
	if n := l.Refreshes(signin.SandRun.Resource); n != 1 || l.Revoked() {
		t.Fatalf("refreshes %d, revoked %v; want 1 and false", n, l.Revoked())
	}
}
