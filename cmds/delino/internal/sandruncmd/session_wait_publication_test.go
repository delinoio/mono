// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/delino/internal/signin"
	"github.com/delinoio/mono/cmds/delino/internal/signin/signintest"
	"github.com/delinoio/mono/cmds/internal/credstore"
	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// heldStoreLock holds the credential-store lock until the test releases it.
type heldStoreLock struct {
	release chan struct{}
	done    chan struct{}
	once    sync.Once
	err     error
}

// startHeldStoreLock takes the credential-store lock in the background and
// returns after it is held.
func startHeldStoreLock(dir string) *heldStoreLock {
	h := &heldStoreLock{release: make(chan struct{}), done: make(chan struct{})}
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
	case <-h.done:
	}
	return h
}

func (h *heldStoreLock) releaseLock(t *testing.T) {
	t.Helper()
	h.once.Do(func() { close(h.release) })
	<-h.done
	if h.err != nil {
		t.Fatalf("hold credential store lock: %v", h.err)
	}
}

func receiveHeldLock(t *testing.T, holdCh <-chan *heldStoreLock) *heldStoreLock {
	t.Helper()
	select {
	case hold := <-holdCh:
		return hold
	case <-time.After(5 * time.Second):
		t.Fatal("no credential refresh took the store lock")
		return nil
	}
}

func waitPendingPublication(t *testing.T, dir string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		pending, err := (credstore.Store{Dir: dir}).PendingPublications()
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) != 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no pending credential publication appeared")
		}
		time.Sleep(time.Millisecond)
	}
}

func credentialRecord(t *testing.T, dir string) map[string]any {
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

func writeCredentialRecord(t *testing.T, dir string, rec map[string]any) {
	t.Helper()
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, credstore.FileName), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertNoPending(t *testing.T, dir string) {
	t.Helper()
	pending, err := (credstore.Store{Dir: dir}).PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("%d pending credential publications remain", len(pending))
	}
}

// A session wait with a deadline returns at its deadline while the credential
// store lock is held, sends no session lookup, and the rotated credential is
// published by a later command.
func TestSessionWaitDeadlineIgnoresHeldCredentialLock(t *testing.T) { //nolint:paralleltest // Uses a real credential store lock and timing.
	const getSession = sandrunv1connect.DevSessionServiceGetDevSessionProcedure
	f := newFixture(t)
	f.env[EnvOrganization] = f.org
	l := signintest.NewLogto(t)
	l.SetAccessToken(f.srv.AccessToken)
	l.SignIn(t, f.dir, nil)
	holdCh := make(chan *heldStoreLock, 1)
	var once sync.Once
	l.Hold(func(string) {
		once.Do(func() { holdCh <- startHeldStoreLock(f.dir) })
	})
	const id = "01990000-0000-7000-8000-000000000001"
	start := time.Now()
	r := f.run("", "session", "wait", id, "--timeout", "500ms")
	elapsed := time.Since(start)
	hold := receiveHeldLock(t, holdCh)
	if elapsed > 2*time.Second {
		t.Fatalf("session wait took %s while the credential store lock was held", elapsed)
	}
	if r.code != ExitError || !strings.Contains(r.stderr, "deadline exceeded") {
		t.Fatalf("session wait = %d, stderr %q, want a deadline error", r.code, r.stderr)
	}
	if n := f.srv.Calls(getSession); n != 0 {
		t.Fatalf("session wait sent %d session lookups, want none", n)
	}
	hold.releaseLock(t)
	l.Hold(nil)
	if r := f.ok("", "org", "list"); r.code != ExitOK {
		t.Fatalf("later command failed: %d %s", r.code, r.stderr)
	}
	if got := f.srv.LastCredential(); got != sandruntest.CredentialAccessToken {
		t.Fatalf("later command used credential %v, want the refreshed access token", got)
	}
	if n := l.Refreshes(signin.SandRun.Resource); n != 1 || l.Revoked() {
		t.Fatalf("refreshes %d, revoked %v; want 1 and false", n, l.Revoked())
	}
	assertNoPending(t, f.dir)
}

// A session create --wait with a deadline reports the queued create response
// while the credential store lock is held, creates the session once and sends
// no session lookup.
func TestSessionCreateWaitDeadlineIgnoresHeldCredentialLock(t *testing.T) { //nolint:paralleltest // Uses a real credential store lock and timing.
	const getSession = sandrunv1connect.DevSessionServiceGetDevSessionProcedure
	const createSession = sandrunv1connect.DevSessionServiceCreateDevSessionProcedure
	f := newFixture(t)
	f.env[EnvOrganization] = f.org
	f.srv.AddDevSessionProfile(f.org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, f.wd)
	f.srv.NewSessionState = sandrunv1.RequestState_REQUEST_STATE_QUEUED
	l := signintest.NewLogto(t)
	l.SetAccessToken(f.srv.AccessToken)
	l.SetLifetime(0)
	l.SignIn(t, f.dir, nil)
	holdCh := make(chan *heldStoreLock, 1)
	var refreshes atomic.Int32
	l.Hold(func(string) {
		// The profile lookup and creation each refresh the access token before
		// the first poll because the fake tenant issues tokens that are
		// already in the refresh window; the third refresh is the poll.
		if refreshes.Add(1) == 3 {
			holdCh <- startHeldStoreLock(f.dir)
		}
	})
	start := time.Now()
	r := f.run("", "--output", "json", "session", "create", "linux", "--wait", "500ms")
	elapsed := time.Since(start)
	hold := <-holdCh
	if elapsed > 2*time.Second {
		t.Fatalf("session create --wait took %s while the credential store lock was held", elapsed)
	}
	if r.code != ExitError || !strings.Contains(r.stderr, "still queued after 500ms") {
		t.Fatalf("create --wait = %d, stderr %q", r.code, r.stderr)
	}
	var session struct {
		DevSessionID string `json:"dev_session_id"`
		State        string `json:"state"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &session); err != nil {
		t.Fatalf("create --wait output %q: %v", r.stdout, err)
	}
	if session.DevSessionID == "" || session.State != sandrunv1.RequestState_REQUEST_STATE_QUEUED.String() {
		t.Fatalf("create --wait output %+v, want the queued create response", session)
	}
	if n := f.srv.Calls(createSession); n != 1 {
		t.Fatalf("create sent %d create requests, want 1", n)
	}
	if n := f.srv.Calls(getSession); n != 0 {
		t.Fatalf("create --wait sent %d session lookups, want none", n)
	}
	hold.releaseLock(t)
	l.Hold(nil)
	if r := f.ok("", "org", "list"); r.code != ExitOK {
		t.Fatalf("later command failed: %d %s", r.code, r.stderr)
	}
	if l.Revoked() {
		t.Fatal("later command reused a revoked refresh token")
	}
	assertNoPending(t, f.dir)
}

// runningSessionClient answers GetDevSession with a RUNNING session and
// counts the calls. Other requests use the default transport.
func runningSessionClient(t *testing.T, id, wantAccess string, polls *atomic.Int32) *http.Client {
	t.Helper()
	return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != sandrunv1connect.DevSessionServiceGetDevSessionProcedure {
			return http.DefaultTransport.RoundTrip(r)
		}
		polls.Add(1)
		if got := r.Header.Get("Authorization"); got != "Bearer "+wantAccess {
			return nil, &unexpectedAuthorization{got: got}
		}
		body, err := proto.Marshal(&sandrunv1.GetDevSessionResponse{DevSession: &sandrunv1.DevSession{
			DevSessionId: id, State: sandrunv1.RequestState_REQUEST_STATE_RUNNING,
		}})
		if err != nil {
			return nil, err
		}
		return &http.Response{
			StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/proto"}},
			Body: io.NopCloser(bytes.NewReader(body)), Request: r,
		}, nil
	})}
}

type unexpectedAuthorization struct{ got string }

func (e *unexpectedAuthorization) Error() string { return "unexpected Authorization header: " + e.got }

// Releasing the store lock before the deadline lets the poll return a running
// session and publishes the rotation.
func TestSessionWaitPublishesRotationAfterLockRelease(t *testing.T) { //nolint:paralleltest // Uses a real credential store lock and timing.
	const id = "01990000-0000-7000-8000-000000000001"
	f := newFixture(t)
	f.env[EnvOrganization] = f.org
	l := signintest.NewLogto(t)
	l.SetAccessToken(f.srv.AccessToken)
	l.SignIn(t, f.dir, nil)
	before := credentialRecord(t, f.dir)["refresh_token"]
	var polls atomic.Int32
	f.httpClient = runningSessionClient(t, id, f.srv.AccessToken, &polls)
	holdCh := make(chan *heldStoreLock, 1)
	l.Hold(func(string) { holdCh <- startHeldStoreLock(f.dir) })
	done := make(chan result, 1)
	go func() { done <- f.run("", "session", "wait", id, "--timeout", "2s") }()
	hold := <-holdCh
	waitPendingPublication(t, f.dir)
	select {
	case r := <-done:
		t.Fatalf("session wait finished before the store lock was released: %+v", r)
	default:
	}
	hold.releaseLock(t)
	var r result
	select {
	case r = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("session wait did not finish after the store lock was released")
	}
	l.Hold(nil)
	if r.code != ExitOK || !strings.Contains(r.stdout, "RUNNING") {
		t.Fatalf("session wait = %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	if polls.Load() != 1 {
		t.Fatalf("got %d session lookups, want 1", polls.Load())
	}
	after := credentialRecord(t, f.dir)["refresh_token"]
	if after == "" || after == before {
		t.Fatalf("stored refresh token = %v, want the rotated token (previous %v)", after, before)
	}
	if n := l.Refreshes(signin.SandRun.Resource); n != 1 || l.Revoked() {
		t.Fatalf("refreshes %d, revoked %v; want 1 and false", n, l.Revoked())
	}
	assertNoPending(t, f.dir)
}

// A session wait must not poll with a rotated credential that is only in a
// pending publication. When the store wait limit expires before the command
// deadline, it keeps retrying publication; while the store lock is held there
// are no polls, and after publication the wait polls with the refreshed token.
func TestSessionWaitRetriesUnpublishedRotationBeforePoll(t *testing.T) { //nolint:paralleltest // Uses a real credential store lock and timing.
	const id = "01990000-0000-7000-8000-000000000001"
	f := newFixture(t)
	f.env[EnvOrganization] = f.org
	l := signintest.NewLogto(t)
	l.SetAccessToken(f.srv.AccessToken)
	l.SignIn(t, f.dir, nil)
	var polls atomic.Int32
	f.httpClient = runningSessionClient(t, id, f.srv.AccessToken, &polls)
	f.signInPublicationWait = 150 * time.Millisecond
	holdCh := make(chan *heldStoreLock, 1)
	var once sync.Once
	l.Hold(func(string) {
		once.Do(func() { holdCh <- startHeldStoreLock(f.dir) })
	})
	done := make(chan result, 1)
	go func() { done <- f.run("", "session", "wait", id, "--timeout", "5s") }()
	hold := receiveHeldLock(t, holdCh)
	waitPendingPublication(t, f.dir)
	select {
	case r := <-done:
		hold.releaseLock(t)
		l.Hold(nil)
		t.Fatalf("session wait finished while the store lock was held: %+v", r)
	case <-time.After(600 * time.Millisecond):
	}
	if got := polls.Load(); got != 0 {
		hold.releaseLock(t)
		l.Hold(nil)
		t.Fatalf("session wait sent %d session lookups while the rotation was unpublished", got)
	}
	hold.releaseLock(t)
	var r result
	select {
	case r = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("session wait did not finish after the store lock was released")
	}
	l.Hold(nil)
	if r.code != ExitOK || !strings.Contains(r.stdout, "RUNNING") {
		t.Fatalf("session wait = %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	if got := polls.Load(); got != 1 {
		t.Fatalf("got %d session lookups, want 1", got)
	}
	if n := l.Refreshes(signin.SandRun.Resource); n != 1 || l.Revoked() {
		t.Fatalf("refreshes %d, revoked %v; want 1 and false", n, l.Revoked())
	}
	assertNoPending(t, f.dir)
}

// A delayed publication leaves a removed or newer stored sign-in intact and
// never sends a session lookup for the discarded refresh result.
func TestSessionWaitDelayedPublicationKeepsStoredState(t *testing.T) { //nolint:paralleltest // Subtests use a real credential store lock.
	const id = "01990000-0000-7000-8000-000000000001"
	for _, tc := range []struct {
		name       string
		change     func(t *testing.T, dir string)
		check      func(t *testing.T, dir string)
		wantCode   int
		wantStderr string
		wantPolls  int32
		pollToken  string
	}{
		{
			name: "removed session",
			change: func(t *testing.T, dir string) {
				t.Helper()
				if err := os.Remove(filepath.Join(dir, credstore.FileName)); err != nil {
					t.Fatal(err)
				}
			},
			check: func(t *testing.T, dir string) {
				t.Helper()
				if _, err := os.Stat(filepath.Join(dir, credstore.FileName)); !os.IsNotExist(err) {
					t.Fatalf("credential file exists after delayed publication: %v", err)
				}
			},
			wantCode:   ExitError,
			wantStderr: "the stored credentials were removed (signed out)",
		},
		{
			name: "replaced session",
			change: func(t *testing.T, dir string) {
				t.Helper()
				rec := credentialRecord(t, dir)
				rec["session_id"] = "other-session"
				writeCredentialRecord(t, dir, rec)
			},
			check: func(t *testing.T, dir string) {
				t.Helper()
				if got := credentialRecord(t, dir)["session_id"]; got != "other-session" {
					t.Fatalf("stored session id = %v, want other-session", got)
				}
			},
			wantCode:   ExitError,
			wantStderr: "the stored credentials were replaced (signed in again)",
		},
		{
			name: "newer refresh token",
			change: func(t *testing.T, dir string) {
				t.Helper()
				rec := credentialRecord(t, dir)
				rec["refresh_token"] = "refresh-replaced"
				rec["access_tokens"] = map[string]any{
					signin.SandRun.Resource: map[string]any{
						"token":  "stored-token",
						"expiry": time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano),
					},
				}
				writeCredentialRecord(t, dir, rec)
			},
			check: func(t *testing.T, dir string) {
				t.Helper()
				if got := credentialRecord(t, dir)["refresh_token"]; got != "refresh-replaced" {
					t.Fatalf("stored refresh token = %v, want refresh-replaced", got)
				}
			},
			wantCode:  ExitOK,
			wantPolls: 1,
			pollToken: "stored-token",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.env[EnvOrganization] = f.org
			l := signintest.NewLogto(t)
			l.SetAccessToken("refreshed-token")
			l.SignIn(t, f.dir, nil)
			var polls atomic.Int32
			pollToken := tc.pollToken
			if pollToken == "" {
				pollToken = "unused-token"
			}
			f.httpClient = runningSessionClient(t, id, pollToken, &polls)
			holdCh := make(chan *heldStoreLock, 1)
			l.Hold(func(string) { holdCh <- startHeldStoreLock(f.dir) })
			done := make(chan result, 1)
			go func() { done <- f.run("", "session", "wait", id, "--timeout", "2s") }()
			hold := receiveHeldLock(t, holdCh)
			waitPendingPublication(t, f.dir)
			tc.change(t, f.dir)
			hold.releaseLock(t)
			var r result
			select {
			case r = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("session wait did not finish after the store lock was released")
			}
			l.Hold(nil)
			if r.code != tc.wantCode || !strings.Contains(r.stderr, tc.wantStderr) {
				t.Fatalf("session wait = %d, stderr %q, want %d with %q", r.code, r.stderr, tc.wantCode, tc.wantStderr)
			}
			if got := polls.Load(); got != tc.wantPolls {
				t.Fatalf("got %d session lookups, want %d", got, tc.wantPolls)
			}
			tc.check(t, f.dir)
			if l.Revoked() {
				t.Fatal("refresh token was revoked")
			}
			assertNoPending(t, f.dir)
		})
	}
}
