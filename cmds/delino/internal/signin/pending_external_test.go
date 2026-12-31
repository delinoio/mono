// SPDX-License-Identifier: Apache-2.0

package signin_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/delinoio/mono/cmds/delino/internal/signin"
	"github.com/delinoio/mono/cmds/internal/credstore"
)

// pendingDeadlineOnlyContext reports an absolute deadline while Err stays nil.
// It models the instant at which the clock reached the caller deadline but the
// context timer did not report the error yet.
type pendingDeadlineOnlyContext struct {
	deadline time.Time
}

func (c pendingDeadlineOnlyContext) Deadline() (time.Time, bool) { return c.deadline, true }
func (pendingDeadlineOnlyContext) Done() <-chan struct{}         { return nil }
func (pendingDeadlineOnlyContext) Err() error                    { return nil }
func (pendingDeadlineOnlyContext) Value(any) any                 { return nil }

// heldPendingStoreLock is a background holder of the credential store lock.
// The caller must release it so the holder goroutine ends before the test
// cleans the temporary directory.
type heldPendingStoreLock struct {
	release chan struct{}
	done    chan struct{}
	once    sync.Once
	held    bool
	err     error
}

// startHeldPendingStoreLock takes the credential store lock in the background
// and returns after the attempt finished. It takes no testing.T call so a
// refresh handler can start it on another goroutine.
func startHeldPendingStoreLock(dir string) *heldPendingStoreLock {
	h := &heldPendingStoreLock{release: make(chan struct{}), done: make(chan struct{})}
	locked := make(chan struct{})
	go func() {
		defer close(h.done)
		h.err = (credstore.Store{Dir: dir}).WithLock(func() error {
			close(locked)
			<-h.release
			return nil
		})
	}()
	select {
	case <-locked:
		h.held = true
	case <-h.done:
	}
	return h
}

func (h *heldPendingStoreLock) releaseLock(t *testing.T) {
	t.Helper()
	h.once.Do(func() {
		close(h.release)
		<-h.done
	})
	if h.err != nil {
		t.Errorf("hold credential store lock: %v", h.err)
	}
}

func storedSigninRecord(t *testing.T, dir string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, credstore.FileName))
	if err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

// Token must report the caller's absolute deadline even when ctx.Err is still
// nil and the immediate publication could not take the credential store lock.
// The lock is taken while the refresh request is in flight, after the initial
// credential read: on Windows that read also takes the store lock, and holding
// it before the call would end the call before any refresh starts.
func TestTokenReportsAbsoluteDeadlineBeforeDeferredPublication(t *testing.T) { //nolint:paralleltest // Uses a real credential store lock and timing.
	f := newFixture(t)
	f.logto.SetAccessToken("refreshed-token")
	f.logto.SetLifetime(0)
	f.logto.SignIn(t, f.dir, nil)
	c := f.client()
	src, err := c.Source(t.Context(), signin.SandRun)
	if err != nil {
		t.Fatal(err)
	}
	holdCh := make(chan *heldPendingStoreLock, 1)
	f.logto.Hold(func(string) { holdCh <- startHeldPendingStoreLock(f.dir) })
	ctx := pendingDeadlineOnlyContext{deadline: time.Now().Add(time.Second)}
	start := time.Now()
	token, err := src.Token(ctx)
	elapsed := time.Since(start)
	var hold *heldPendingStoreLock
	select {
	case hold = <-holdCh:
	default:
		t.Fatal("the refresh request did not hold the credential store lock")
	}
	if !hold.held {
		hold.releaseLock(t)
		t.Fatalf("hold credential store lock: %v", hold.err)
	}
	defer hold.releaseLock(t)
	if !errors.Is(err, context.DeadlineExceeded) || token != "" {
		t.Fatalf("token = %q, error = %v, want a deadline error without a token", token, err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("token request took %s, want the deadline", elapsed)
	}
	if n := f.logto.Refreshes(signin.SandRun.Resource); n != 1 {
		t.Fatalf("%d refreshes, want 1", n)
	}
	pending, err := (credstore.Store{Dir: f.dir}).PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Fatalf("%d pending publications remain while the lock is held, want the deferred publication", len(pending))
	}
	hold.releaseLock(t)
	if !c.Drain(5 * time.Second) {
		t.Fatal("the token request did not finish")
	}
	if f.logto.Revoked() {
		t.Fatal("refresh token was revoked")
	}
	pending, err = (credstore.Store{Dir: f.dir}).PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Fatalf("%d pending publications remain, want the deferred publication", len(pending))
	}
}

// A pending cleanup failure immediately after a refresh stored a new keychain
// entry is replayed by the next refresh without deleting the active entry.
func TestRefreshCleanupFailureReplaysKeychainPublication(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	keyring.MockInit()
	f := newFixture(t)
	delete(f.env, signin.EnvLoginStore)
	f.logto.SetLifetime(0)
	if s := f.login(t); s.Storage != signin.Keychain {
		t.Fatalf("storage %q", s.Storage)
	}
	signin.FailPendingRemoval(t, 1, errors.New("cleanup failed"))

	if token := f.token(t, signin.SandRun); token == "" {
		t.Fatal("the first refresh returned an empty token")
	}
	pending, err := (credstore.Store{Dir: f.dir}).PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Fatalf("%d pending publications remain after cleanup failure, want 1", len(pending))
	}
	firstEntry, _ := storedSigninRecord(t, f.dir)["keychain_entry"].(string)
	if firstEntry == "" {
		t.Fatal("the stored sign-in has no keychain entry")
	}
	if _, err := keyring.Get("delino", firstEntry); err != nil {
		t.Fatalf("active keychain entry after publication: %v", err)
	}

	if token := f.token(t, signin.SandRun); token == "" {
		t.Fatal("the replayed refresh returned an empty token")
	}
	pending, err = (credstore.Store{Dir: f.dir}).PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("%d pending publications remain after replay, want none", len(pending))
	}
	secondEntry, _ := storedSigninRecord(t, f.dir)["keychain_entry"].(string)
	if secondEntry == "" || secondEntry == firstEntry {
		t.Fatalf("stored keychain entry = %q, want a newer entry than %q", secondEntry, firstEntry)
	}
	if _, err := keyring.Get("delino", secondEntry); err != nil {
		t.Fatalf("new active keychain entry: %v", err)
	}
	if _, err := keyring.Get("delino", firstEntry); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("superseded keychain entry still present: %v", err)
	}
	if f.logto.Revoked() {
		t.Fatal("refresh token was revoked")
	}
}
