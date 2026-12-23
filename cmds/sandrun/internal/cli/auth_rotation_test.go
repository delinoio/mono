// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/cmds/internal/credstore"
	"github.com/delinoio/mono/go/sandrun"
)

type rotationFixture struct {
	t     *testing.T
	store credstore.Store
	url   string
	mu    sync.Mutex
	calls []string
	// onRotationWait becomes the app's adoption-wait checkpoint. Set it
	// before it creates a source.
	onRotationWait func()
}

const rejectedRefresh = `{"error":"invalid_grant"}`

func newRotationFixture(t *testing.T, respond func(*rotationFixture, string, int) string) *rotationFixture {
	t.Helper()
	f := &rotationFixture{t: t, store: credstore.Store{Dir: t.TempDir(), Program: "sandrun"}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oidc/token" || r.FormValue("grant_type") != "refresh_token" {
			t.Errorf("unexpected issuer request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		refresh := r.FormValue("refresh_token")
		f.mu.Lock()
		f.calls = append(f.calls, refresh)
		attempt := len(f.calls)
		f.mu.Unlock()

		body := respond(f, refresh, attempt)
		w.Header().Set("Content-Type", "application/json")
		if body == rejectedRefresh {
			w.WriteHeader(http.StatusBadRequest)
		}
		fmt.Fprint(w, body)
	}))
	t.Cleanup(server.Close)
	f.url = server.URL
	if err := f.save("session", "rt-0", "expired", -time.Hour); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *rotationFixture) save(session, refresh, access string, lifetime time.Duration) error {
	return f.store.Save(&credstore.Credentials{
		SessionID: session, LogtoEndpoint: f.url, AppID: "app", Resource: DefaultLogtoResource,
		RefreshToken: refresh, AccessToken: access, AccessTokenExpiry: time.Now().Add(lifetime),
	})
}

func (f *rotationFixture) app(logs io.Writer) *app {
	return &app{
		env: Env{LookupEnv: func(k string) (string, bool) {
			if k == EnvConfigDir {
				return f.store.Dir, true
			}
			return "", false
		}},
		logger:         slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		onRotationWait: f.onRotationWait,
	}
}

func (f *rotationFixture) source(logs io.Writer) sandrun.TokenSource {
	f.t.Helper()
	source, err := f.app(logs).tokenSource()
	if err != nil {
		f.t.Fatal(err)
	}
	return source
}

func (f *rotationFixture) assertCalls(want ...string) {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.Equal(f.calls, want) {
		f.t.Fatalf("issuer refreshes = %v, want %v", f.calls, want)
	}
}

func (f *rotationFixture) assertStored(refresh, access string) {
	f.t.Helper()
	got, err := f.store.Load()
	if err != nil {
		f.t.Fatal(err)
	}
	if got.SessionID != "session" || got.RefreshToken != refresh || got.AccessToken != access {
		f.t.Fatalf("stored session, refresh and access = %q, %q, %q, want session, %q, %q",
			got.SessionID, got.RefreshToken, got.AccessToken, refresh, access)
	}
}

func tokenResponse(access, refresh string, seconds int) string {
	return fmt.Sprintf(`{"access_token":%q,"refresh_token":%q,"expires_in":%d}`, access, refresh, seconds)
}

func assertAccessToken(t *testing.T, source sandrun.TokenSource, want string) {
	t.Helper()
	if got, err := source(t.Context()); err != nil || got != want {
		t.Fatalf("access token = %q, error = %v, want %q", got, err, want)
	}
}

func TestTokenSourceRejectsInvalidTokenLifetime(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source func(*app) (sandrun.TokenSource, error)
	}{
		{"CLI", (*app).tokenSource},
		{"MCP", func(a *app) (sandrun.TokenSource, error) {
			source, err := a.tokenSource()
			if err != nil {
				return nil, err
			}
			return cancelableMCPTokenSource(source), nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRotationFixture(t, func(_ *rotationFixture, _ string, attempt int) string {
				if attempt == 1 {
					return `{"access_token":"bad-access","refresh_token":"bad-rotation","expires_in":9223372037}`
				}
				return tokenResponse("jwt-1", "rt-1", 3600)
			})
			before, err := os.ReadFile(f.store.Path())
			if err != nil {
				t.Fatal(err)
			}
			source, err := tc.source(f.app(io.Discard))
			if err != nil {
				t.Fatal(err)
			}
			const want = "refresh the Logto token (run 'sandrun login' again if it was revoked): " +
				"logto: invalid token response: expires_in must be an integer in the supported duration range"
			if got, err := source(t.Context()); got != "" || err == nil || err.Error() != want {
				t.Errorf("source() = %q, %v, want an empty token and %q", got, err, want)
			}
			after, err := os.ReadFile(f.store.Path())
			if err != nil || !bytes.Equal(after, before) {
				t.Errorf("refresh changed the existing credential file: %v", err)
			}
			f.assertCalls("rt-0")
			assertAccessToken(t, source, "jwt-1")
			f.assertCalls("rt-0", "rt-0")
			f.assertStored("rt-1", "jwt-1")
		})
	}
}

func TestTokenSourceAdoptsStoredRotation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		lifetime int
		want     string
		refresh  string
		calls    []string
	}{
		{"access token is fresh", 3600, "jwt-1", "rt-1", []string{"rt-0"}},
		{"access token needs refresh", 1, "jwt-2", "rt-2", []string{"rt-0", "rt-1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRotationFixture(t, func(_ *rotationFixture, refresh string, attempt int) string {
				switch {
				case refresh == "rt-0" && attempt == 1:
					return tokenResponse("jwt-1", "rt-1", tc.lifetime)
				case refresh == "rt-1" && attempt == 2:
					return tokenResponse("jwt-2", "rt-2", 3600)
				default:
					return rejectedRefresh
				}
			})
			a, b := f.source(io.Discard), f.source(io.Discard)
			assertAccessToken(t, a, "jwt-1")
			assertAccessToken(t, b, tc.want)
			f.assertCalls(tc.calls...)
			f.assertStored(tc.refresh, tc.want)
		})
	}
}

func TestTokenSourceDiscardsSupersededRefresh(t *testing.T) {
	f := newRotationFixture(t, func(f *rotationFixture, _ string, _ int) string {
		// Another process publishes while the original request is in flight.
		if err := f.save("session", "rt-newer", "jwt-newer", time.Hour); err != nil {
			t.Error(err)
		}
		return tokenResponse("jwt-stale", "rt-stale", 3600)
	})
	assertAccessToken(t, f.source(io.Discard), "jwt-newer")
	f.assertStored("rt-newer", "jwt-newer")
	f.assertCalls("rt-0")
}

func TestTokenSourceRetriesInvalidGrant(t *testing.T) {
	for _, timing := range []string{"before rejection", "after rejection"} {
		t.Run(timing, func(t *testing.T) {
			publish := func(f *rotationFixture) {
				if err := f.save("session", "rt-other", "expired", -time.Hour); err != nil {
					t.Error(err)
				}
			}
			f := newRotationFixture(t, func(f *rotationFixture, refresh string, attempt int) string {
				switch {
				case refresh == "rt-other" && attempt == 2:
					return tokenResponse("jwt-newer", "rt-newer", 3600)
				case timing == "before rejection":
					publish(f)
				}
				return rejectedRefresh
			})
			f.onRotationWait = func() {
				if timing == "after rejection" {
					publish(f)
				}
			}
			assertAccessToken(t, f.source(io.Discard), "jwt-newer")
			f.assertCalls("rt-0", "rt-other")
			f.assertStored("rt-newer", "jwt-newer")
		})
	}
}

func TestTokenSourceInvalidGrantWithUnchangedStore(t *testing.T) {
	for _, tc := range []struct {
		name        string
		rejectAfter time.Duration
	}{
		{"immediate rejection", 0},
		// A slow issuer response must not count towards the adoption wait.
		{"delayed rejection", 750 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newRotationFixture(t, func(*rotationFixture, string, int) string {
				time.Sleep(tc.rejectAfter)
				return rejectedRefresh
			})
			var waits int
			var waitStart time.Time
			f.onRotationWait = func() {
				waits++
				waitStart = time.Now()
			}
			source := f.source(io.Discard)
			ctx, cancel := context.WithTimeout(t.Context(), tc.rejectAfter+refreshAdoptWait+2*time.Second)
			defer cancel()

			start := time.Now()
			_, err := source(ctx)
			end := time.Now()
			if err == nil || !strings.Contains(err.Error(), "invalid_grant") || !strings.Contains(err.Error(), "sandrun login") {
				t.Fatalf("got %v, want invalid_grant with sandrun login guidance", err)
			}
			if waits != 1 {
				t.Fatalf("adoption wait checkpoint reached %d times, want 1", waits)
			}
			// The interval starts after the rejection, so the issuer delay
			// before the checkpoint must not satisfy the lower bound.
			if before := waitStart.Sub(start); before < tc.rejectAfter {
				t.Fatalf("adoption wait started %v after the call, before the %v issuer delay", before, tc.rejectAfter)
			}
			if waited := end.Sub(waitStart); waited < refreshAdoptWait {
				t.Fatalf("returned %v after the adoption wait started, before waiting %v", waited, refreshAdoptWait)
			}
			f.assertCalls("rt-0")
		})
	}
}

// The checkpoint, not the diagnostic text, drives the fixtures: with the
// wait message suppressed, the source still reaches the checkpoint after the
// rejection and adopts the rotation that the checkpoint publishes.
func TestTokenSourceCheckpointIgnoresDiagnosticText(t *testing.T) {
	f := newRotationFixture(t, func(_ *rotationFixture, refresh string, attempt int) string {
		if refresh == "rt-other" && attempt == 2 {
			return tokenResponse("jwt-newer", "rt-newer", 3600)
		}
		return rejectedRefresh
	})
	var logs bytes.Buffer
	var waits int
	f.onRotationWait = func() {
		waits++
		if err := f.save("session", "rt-other", "expired", -time.Hour); err != nil {
			t.Error(err)
		}
	}
	a := f.app(&logs)
	a.logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelError}))
	source, err := a.tokenSource()
	if err != nil {
		t.Fatal(err)
	}
	assertAccessToken(t, source, "jwt-newer")
	if waits != 1 || logs.Len() != 0 {
		t.Fatalf("checkpoint reached %d times with log output %q, want 1 and none", waits, logs.String())
	}
	f.assertCalls("rt-0", "rt-other")
	f.assertStored("rt-newer", "jwt-newer")
}

func TestTokenSourceStopsWaitingOnCancel(t *testing.T) {
	f := newRotationFixture(t, func(*rotationFixture, string, int) string { return rejectedRefresh })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.onRotationWait = cancel

	_, err := f.source(io.Discard)(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context cancellation", err)
	}
	f.assertCalls("rt-0")
}

func TestAwaitRefreshRotationStopsAfterPollOnCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		firstPoll := make(chan struct{})
		type rotationResult struct {
			rotated bool
			err     error
		}
		done := make(chan rotationResult, 1)
		// canceled is set before cancel() so that a load after cancellation is
		// reported and ends the waiter instead of leaving a runnable goroutine
		// that keeps the synctest bubble from becoming idle.
		var canceled atomic.Bool
		var polls atomic.Int32
		errUnexpectedLoad := errors.New("unexpected load after cancellation")
		go func() {
			defer close(done)
			rotated, err := awaitRefreshRotation(ctx, func(context.Context, time.Time) (*credstore.Credentials, error) {
				if canceled.Load() {
					t.Errorf("waiter loaded credentials after cancellation (poll %d)", polls.Add(1))
					return nil, errUnexpectedLoad
				}
				if polls.Add(1) == 1 {
					close(firstPoll)
				}
				return nil, nil
			}, func(_ *credstore.Credentials, err error) (bool, error) {
				return false, err
			})
			done <- rotationResult{rotated: rotated, err: err}
		}()
		defer func() {
			cancel()
			// Let the waiter reach its deadline if it missed cancellation.
			<-done
		}()

		timeout := time.NewTimer(refreshAdoptWait)
		defer timeout.Stop()
		select {
		case <-firstPoll:
		case result := <-done:
			t.Fatalf("waiter returned before its first poll: rotated = %v, error = %v", result.rotated, result.err)
		case <-timeout.C:
			t.Fatal("waiter did not poll before the refresh wait deadline")
		}

		synctest.Wait()
		select {
		case result := <-done:
			t.Fatalf("waiter returned before cancellation: rotated = %v, error = %v", result.rotated, result.err)
		default:
		}
		if err := ctx.Err(); err != nil {
			t.Fatalf("context ended before cancellation: %v", err)
		}

		canceled.Store(true)
		cancel()
		synctest.Wait()
		select {
		case result := <-done:
			if result.rotated || !errors.Is(result.err, context.Canceled) {
				t.Fatalf("waiter returned rotated = %v, error = %v, want false and context.Canceled", result.rotated, result.err)
			}
		default:
			t.Fatal("waiter did not return after cancellation before the next poll")
		}
		if got := polls.Load(); got != 1 {
			t.Fatalf("waiter polled %d times, want 1", got)
		}
	})
}

func TestAwaitRefreshRotationFinalRead(t *testing.T) {
	sharingErr := errors.New("credential file sharing violation")
	for _, finalErr := range []error{nil, sharingErr} {
		name := "rotation"
		if finalErr != nil {
			name = "sharing violation"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				deadline := time.Now().Add(refreshAdoptWait)
				finalReads := 0
				rotated, err := awaitRefreshRotation(t.Context(),
					func(_ context.Context, retryDeadline time.Time) (*credstore.Credentials, error) {
						if !time.Now().Before(deadline) {
							if !retryDeadline.IsZero() {
								t.Fatalf("final read can retry until %v", retryDeadline)
							}
							finalReads++
							return &credstore.Credentials{RefreshToken: "new"}, finalErr
						}
						if !retryDeadline.Equal(deadline) {
							t.Fatalf("polling retry deadline = %v, want %v", retryDeadline, deadline)
						}
						return &credstore.Credentials{RefreshToken: "old"}, nil
					},
					func(stored *credstore.Credentials, err error) (bool, error) {
						return err == nil && stored.RefreshToken == "new", err
					},
				)
				if rotated != (finalErr == nil) || err != finalErr || finalReads != 1 {
					t.Fatalf("rotation = %v, error = %v, final reads = %d", rotated, err, finalReads)
				}
			})
		})
	}
}

func TestAwaitRefreshRotationDropsLatePollResult(t *testing.T) {
	sharingErr := errors.New("credential file sharing violation")
	for _, tc := range []struct {
		name    string
		timeout time.Duration
		readErr error
		wantErr error
	}{
		{"caller deadline", 2 * refreshAdoptPoll, sharingErr, context.DeadlineExceeded},
		{"rotation on final read", 0, nil, nil},
		{"sign-out on final read", 0, nil, credstore.ErrNotFound},
		{"sharing violation at adoption deadline", 0, sharingErr, sharingErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				if tc.timeout != 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, tc.timeout)
					defer cancel()
				}
				wantFinal := tc.readErr == nil
				wantReads := 1
				if wantFinal {
					wantReads++
				}
				late := &credstore.Credentials{RefreshToken: "late"}
				final := &credstore.Credentials{RefreshToken: "final"}
				reads := 0
				rotated, err := awaitRefreshRotation(ctx,
					func(ctx context.Context, retryDeadline time.Time) (*credstore.Credentials, error) {
						reads++
						if reads == 2 && wantFinal {
							if !retryDeadline.IsZero() {
								t.Fatalf("final read can retry until %v", retryDeadline)
							}
							if tc.wantErr != nil {
								return nil, tc.wantErr
							}
							return final, nil
						}
						if reads != 1 || retryDeadline.IsZero() {
							t.Fatal("expected one polling read before any final read")
						}
						if tc.timeout != 0 {
							<-ctx.Done()
						} else {
							time.Sleep(time.Until(retryDeadline) + time.Millisecond)
						}
						return late, tc.readErr
					},
					func(stored *credstore.Credentials, err error) (bool, error) {
						if stored == late && err == nil {
							t.Fatal("adopted credentials from the late polling read")
						}
						if tc.timeout != 0 {
							t.Fatal("processed a read result after caller cancellation")
						}
						return stored == final, err
					},
				)
				wantRotated := wantFinal && tc.wantErr == nil
				if rotated != wantRotated || !errors.Is(err, tc.wantErr) || reads != wantReads {
					t.Fatalf("rotation = %v, error = %v, reads = %d; want %v, %v, %d",
						rotated, err, reads, wantRotated, tc.wantErr, wantReads)
				}
			})
		})
	}
}

// unpublishedDeadlineContext reports an elapsed absolute deadline while Err is
// still nil and Done never closes, like a context whose timer has not run yet.
type unpublishedDeadlineContext struct {
	context.Context
	deadline time.Time
}

func (c unpublishedDeadlineContext) Deadline() (time.Time, bool) { return c.deadline, true }
func (c unpublishedDeadlineContext) Err() error                  { return nil }
func (c unpublishedDeadlineContext) Done() <-chan struct{}       { return nil }

func TestAwaitRefreshRotationDiscardsReadAfterUnpublishedCallerDeadline(t *testing.T) {
	for _, tc := range []struct {
		name    string
		stored  *credstore.Credentials
		readErr error
	}{
		{"newer rotation", &credstore.Credentials{RefreshToken: "new"}, nil},
		{"read error", nil, errors.New("credential file sharing violation")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				callerDeadline := time.Now().Add(refreshAdoptPoll + refreshAdoptPoll/2)
				ctx := unpublishedDeadlineContext{Context: t.Context(), deadline: callerDeadline}
				rotated, err := awaitRefreshRotation(ctx,
					func(context.Context, time.Time) (*credstore.Credentials, error) {
						time.Sleep(time.Until(callerDeadline) + time.Millisecond)
						return tc.stored, tc.readErr
					},
					func(*credstore.Credentials, error) (bool, error) {
						t.Fatal("adopted a read that returned after the caller deadline")
						return false, nil
					},
				)
				if rotated || !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("rotation = %v, error = %v, want false and context.DeadlineExceeded", rotated, err)
				}
			})
		})
	}
}

func TestTokenSourceRejectsChangedSession(t *testing.T) {
	for _, change := range []struct {
		name  string
		apply func(f *rotationFixture) error
		want  string
	}{
		{"logout", func(f *rotationFixture) error { return f.store.Delete() },
			"the stored credentials were removed while the Logto token refreshed (signed out); run 'sandrun login' to sign in again"},
		{"login", func(f *rotationFixture) error { return f.save("new-session", "rt-new", "jwt-new", time.Hour) },
			"the stored credentials were replaced while the Logto token refreshed (signed in again); run the command again to load them"},
	} {
		t.Run(change.name, func(t *testing.T) {
			f := newRotationFixture(t, func(f *rotationFixture, _ string, _ int) string {
				if err := change.apply(f); err != nil {
					t.Error(err)
				}
				return tokenResponse("jwt-stale", "rt-stale", 3600)
			})
			source := f.source(io.Discard)
			for range 2 {
				if _, err := source(t.Context()); err == nil || err.Error() != change.want {
					t.Fatalf("got %v, want %q", err, change.want)
				}
			}
			f.assertCalls("rt-0")
			stored, err := f.store.Load()
			if change.name == "logout" && !errors.Is(err, credstore.ErrNotFound) {
				t.Fatalf("after logout, store load error = %v, want missing credentials", err)
			}
			if change.name == "login" && (err != nil || stored.SessionID != "new-session" || stored.RefreshToken != "rt-new") {
				t.Fatalf("new session was lost: credentials = %+v, error = %v", stored, err)
			}
		})
	}
}

func TestTokenSourceLimitsRefreshAttempts(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"rejected refreshes", rejectedRefresh},
		{"superseded responses", tokenResponse("jwt-stale", "rt-stale", 3600)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRotationFixture(t, func(f *rotationFixture, _ string, attempt int) string {
				if attempt > 3 {
					t.Errorf("unexpected issuer refresh request %d (limit is 3)", attempt)
					// A response with no access token ends the refresh loop.
					return `{}`
				}
				if err := f.save("session", fmt.Sprintf("rt-%d", attempt), "expired", -time.Hour); err != nil {
					t.Error(err)
				}
				return tc.body
			})
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if _, err := f.source(io.Discard)(ctx); err == nil {
				t.Fatal("refresh succeeded despite every result being superseded")
			}
			f.assertStored("rt-3", "expired")
			f.assertCalls("rt-0", "rt-1", "rt-2")
		})
	}
}

func TestRequestLoadDeadline(t *testing.T) {
	t.Parallel()
	now := time.Now()
	if got, want := requestLoadDeadline(t.Context(), now), now.Add(credstore.WaitLimit); !got.Equal(want) {
		t.Fatalf("no caller deadline: got %v, want %v", got, want)
	}
	short, cancelShort := context.WithDeadline(t.Context(), now.Add(time.Second))
	defer cancelShort()
	if got, want := requestLoadDeadline(short, now), now.Add(time.Second); !got.Equal(want) {
		t.Fatalf("short caller deadline: got %v, want %v", got, want)
	}
	long, cancelLong := context.WithDeadline(t.Context(), now.Add(time.Hour))
	defer cancelLong()
	if got, want := requestLoadDeadline(long, now), now.Add(credstore.WaitLimit); !got.Equal(want) {
		t.Fatalf("long caller deadline: got %v, want %v", got, want)
	}
}

func TestTokenSourceReturnsCancellationBeforeReload(t *testing.T) {
	f := newRotationFixture(t, func(*rotationFixture, string, int) string { return tokenResponse("jwt", "rt-1", 3600) })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.source(io.Discard)(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context cancellation", err)
	}
	f.assertCalls()
}
