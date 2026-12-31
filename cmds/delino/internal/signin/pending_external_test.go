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

func writeStoredSigninRecord(t *testing.T, dir string, rec map[string]any) {
	t.Helper()
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := (credstore.Store{Dir: dir}).Save(b); err != nil {
		t.Fatal(err)
	}
}

func waitForPendingTestPublications(t *testing.T, dir string, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		pending, err := (credstore.Store{Dir: dir}).PendingPublications()
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d pending publications remain, want %d", len(pending), want)
		}
		time.Sleep(time.Millisecond)
	}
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
	signin.MockKeychain(t)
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
	signin.WaitForBackgroundCleanup()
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
	if _, err := signin.KeychainGet("delino", firstEntry); err != nil {
		t.Fatalf("active keychain entry after publication: %v", err)
	}

	if token := f.token(t, signin.SandRun); token == "" {
		t.Fatal("the replayed refresh returned an empty token")
	}
	signin.WaitForBackgroundCleanup()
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
	if _, err := signin.KeychainGet("delino", secondEntry); err != nil {
		t.Fatalf("new active keychain entry: %v", err)
	}
	if _, err := signin.KeychainGet("delino", firstEntry); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("superseded keychain entry still present: %v", err)
	}
	if f.logto.Revoked() {
		t.Fatal("refresh token was revoked")
	}
}

// A refresh response can keep the refresh token and still issue a new access
// token. The stored credential must record the new access token so the next
// command does not refresh again.
func TestRefreshKeepingRefreshTokenStoresAccessToken(t *testing.T) { //nolint:paralleltest // Uses timing and credential storage.
	f := newFixture(t)
	f.logto.SetAccessToken("rotated-access")
	f.logto.SignIn(t, f.dir, nil)
	f.logto.SetKeepRefreshToken(true)

	if token := f.token(t, signin.SandRun); token != "rotated-access" {
		t.Fatalf("first token = %q, want rotated-access", token)
	}
	if token := f.token(t, signin.SandRun); token != "rotated-access" {
		t.Fatalf("second token = %q, want stored rotated-access", token)
	}
	if n := f.logto.Refreshes(signin.SandRun.Resource); n != 1 {
		t.Fatalf("%d refreshes, want 1", n)
	}
	if f.logto.Revoked() {
		t.Fatal("refresh token was revoked")
	}
	pending, err := (credstore.Store{Dir: f.dir}).PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("%d pending publications remain, want none", len(pending))
	}
}

// A publication error must not authorize a token for a removed or replaced
// sign-in. The stored session and generation are checked even when the pending
// scan fails, and the pending result stays for recovery.
func TestRefreshPublicationErrorChecksStoredSession(t *testing.T) { //nolint:paralleltest // Uses real credential storage and timing.
	for _, tc := range []struct {
		name    string
		mutate  func(dir string) error
		wantErr error
		want    string
	}{
		{
			name:   "unchanged",
			mutate: func(string) error { return nil },
			want:   "refreshed-token",
		},
		{
			name: "removed",
			mutate: func(dir string) error {
				return os.Remove(filepath.Join(dir, credstore.FileName))
			},
			wantErr: signin.ErrRemoved,
		},
		{
			name: "replaced",
			mutate: func(dir string) error {
				path := filepath.Join(dir, credstore.FileName)
				b, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				var rec map[string]any
				if err := json.Unmarshal(b, &rec); err != nil {
					return err
				}
				rec["session_id"] = "other-session"
				b, err = json.Marshal(rec)
				if err != nil {
					return err
				}
				return (credstore.Store{Dir: dir}).Save(b)
			},
			wantErr: signin.ErrReplaced,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.logto.SetAccessToken("refreshed-token")
			f.logto.SignIn(t, f.dir, nil)
			c := f.client()
			src, err := c.Source(t.Context(), signin.SandRun)
			if err != nil {
				t.Fatal(err)
			}
			signin.FailPendingScanAfter(t, 1, errors.New("pending scan failed"))
			holdErr := make(chan error, 1)
			f.logto.Hold(func(string) { holdErr <- tc.mutate(f.dir) })

			token, err := src.Token(t.Context())
			if gotErr := <-holdErr; gotErr != nil {
				t.Fatalf("change stored sign-in during refresh: %v", gotErr)
			}
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) || token != "" {
					t.Fatalf("token = %q, error = %v, want %v without a token", token, err, tc.wantErr)
				}
			} else if err != nil || token != tc.want {
				t.Fatalf("token = %q, error = %v, want %q", token, err, tc.want)
			}
			if n := f.logto.Refreshes(signin.SandRun.Resource); n != 1 {
				t.Fatalf("%d refreshes, want 1", n)
			}
			pending, err := (credstore.Store{Dir: f.dir}).PendingPublications()
			if err != nil {
				t.Fatal(err)
			}
			if len(pending) != 1 {
				t.Fatalf("%d pending publications remain, want the recoverable result", len(pending))
			}
			if !c.Drain(5 * time.Second) {
				t.Fatal("the token request did not finish")
			}
			if f.logto.Revoked() {
				t.Fatal("refresh token was revoked")
			}
			f.logto.Hold(nil)
		})
	}
}

// Drain returns once the rotated credential is in a pending publication, even
// while its immediate publication waits for a held store lock.
func TestDrainReturnsOncePendingPublicationIsSaved(t *testing.T) { //nolint:paralleltest // Uses a real credential store lock and timing.
	f := newFixture(t)
	f.logto.SetAccessToken("refreshed-token")
	f.logto.SignIn(t, f.dir, nil)
	c := f.client()
	src, err := c.Source(t.Context(), signin.SandRun)
	if err != nil {
		t.Fatal(err)
	}
	holdCh := make(chan *heldPendingStoreLock, 1)
	f.logto.Hold(func(string) { holdCh <- startHeldPendingStoreLock(f.dir) })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := src.Token(ctx)
		done <- err
	}()
	hold := <-holdCh
	if !hold.held {
		hold.releaseLock(t)
		t.Fatalf("hold credential store lock: %v", hold.err)
	}
	defer hold.releaseLock(t)
	waitForPendingTestPublications(t, f.dir, 1)

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("token error = %v, want canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("token call did not return after cancellation")
	}
	f.logto.Hold(nil)
	if !c.Drain(2 * time.Second) {
		t.Fatal("Drain waited for publication cleanup after the pending result was saved")
	}

	hold.releaseLock(t)
	signin.WaitForTokenRequests(c)
	pending, err := (credstore.Store{Dir: f.dir}).PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) > 1 {
		t.Fatalf("%d pending publications remain, want at most the deferred result", len(pending))
	}
	if n := f.logto.Refreshes(signin.SandRun.Resource); n != 1 {
		t.Fatalf("%d refreshes, want 1", n)
	}
	if f.logto.Revoked() {
		t.Fatal("refresh token was revoked")
	}
}

// Drain must not declare a safe exit while a canceled token request can still
// start a refresh. The request is held between its last cancellation check and
// the transition into spending.
func TestDrainStopsRefreshBeforeSpend(t *testing.T) { //nolint:paralleltest // Uses timing and credential storage.
	f := newFixture(t)
	f.logto.SignIn(t, f.dir, nil)
	c := f.client()
	src, err := c.Source(t.Context(), signin.SandRun)
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	releaseOnce := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseOnce)
	signin.BeforeClientSpend(t, c, func() {
		close(entered)
		<-release
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := src.Token(ctx)
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("token request did not reach the spend transition")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error %v, want canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("token call did not return after cancellation")
	}
	if !c.Drain(5 * time.Second) {
		t.Fatal("Drain reported no pending token request")
	}
	releaseOnce()
	signin.WaitForTokenRequests(c)
	if n := f.logto.Refreshes(signin.SandRun.Resource); n != 0 {
		t.Fatalf("%d refreshes started after Drain reported a safe exit, want 0", n)
	}
	if f.logto.Revoked() {
		t.Fatal("refresh token was revoked")
	}
}
