// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/accounts-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/accounts-api/internal/email"
)

func TestNewestInvitationTokenRejectsMalformedNewestEmail(t *testing.T) {
	t.Parallel()

	const addr = "invitee@example.com"
	const olderToken = "bai_older"
	for _, tc := range []struct {
		name string
		link string
		want string
	}{
		{"missing link", "", "has no acceptance link"},
		{"empty token", email.InvitationLink(WebOrigin, ""), "has an empty token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sender := email.NewFake()
			invitation := email.Invitation{
				To:   addr,
				Link: email.InvitationLink(WebOrigin, olderToken),
			}
			older, err := email.InvitationMessage(invitation)
			if err != nil {
				t.Fatal(err)
			}
			if err := sender.Send(t.Context(), older); err != nil {
				t.Fatal(err)
			}
			env := Env{t: t, Email: sender}
			if got := env.InvitationToken(addr); got != olderToken {
				t.Fatalf("token before the second email = %q, want %q", got, olderToken)
			}

			invitation.Link = tc.link
			newest, err := email.InvitationMessage(invitation)
			if err != nil {
				t.Fatal(err)
			}
			if err := sender.Send(t.Context(), newest); err != nil {
				t.Fatal(err)
			}
			token, err := newestInvitationToken(sender.Messages(), addr)
			if token != "" || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("newest invitation = (%q, %v), want no token and an error containing %q", token, err, tc.want)
			}
		})
	}
}

func TestPostWebhookStatusReportsTransportErrors(t *testing.T) {
	t.Parallel()

	// Start and close a server so its address refuses connections.
	closed := httptest.NewServer(http.NotFoundHandler())
	url := closed.URL
	closed.Close()

	env := Env{t: t, URL: url}
	// PostWebhookStatus must return the error instead of failing the test, so
	// it is safe to call from a goroutine other than the test goroutine.
	done := make(chan error, 1)
	go func() {
		_, err := env.PostWebhookStatus([]byte("{}"), "")
		done <- err
	}()
	if err := <-done; err == nil {
		t.Fatal("PostWebhookStatus error = nil; want a transport error")
	}
	if code, err := (&Env{t: t, URL: "://bad"}).PostWebhookStatus(nil, ""); err == nil || code != 0 {
		t.Fatalf("PostWebhookStatus with invalid URL = %d, %v; want a request construction error", code, err)
	}
}

func TestPostWebhookStatusStopsBlockedDeliveries(t *testing.T) {
	t.Parallel()

	// A handler that answers only when its request context ends, with a long
	// safety release so a regression fails the assertions instead of hanging.
	const safetyRelease = 20 * time.Second
	// blockingHandler returns a handler that signals ready, when it is not
	// nil, once it consumed the request body and before it waits.
	blockingHandler := func(ready chan<- struct{}) http.Handler {
		return http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			// Read the body first: the server notices a client disconnect, and
			// ends the request context, only after the body is consumed.
			_, _ = io.Copy(io.Discard, r.Body)
			if ready != nil {
				// The channel is buffered for every request this handler can
				// receive, so the signal never blocks the handler.
				ready <- struct{}{}
			}
			select {
			case <-r.Context().Done():
			case <-time.After(safetyRelease):
			}
		})
	}
	blocking := blockingHandler(nil)

	t.Run("deadline", func(t *testing.T) {
		t.Parallel()

		srv := httptest.NewServer(blocking)
		t.Cleanup(srv.Close)
		env := Env{t: t, URL: srv.URL, webhookTimeout: 100 * time.Millisecond}
		start := time.Now()
		if _, err := env.PostWebhookStatus([]byte("{}"), ""); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("PostWebhookStatus error = %v; want a deadline error", err)
		}
		if elapsed := time.Since(start); elapsed >= safetyRelease {
			t.Fatalf("PostWebhookStatus took %v; want it bounded by the delivery timeout", elapsed)
		}
	})

	t.Run("teardown", func(t *testing.T) {
		t.Parallel()

		// handlerReadyTimeout bounds the wait for the request to reach the
		// handler, so a delayed or failed start fails the test promptly.
		const handlerReadyTimeout = 5 * time.Second
		result := make(chan error, 1)
		ready := make(chan struct{}, 1)
		start := time.Now()
		t.Run("fixture", func(t *testing.T) {
			// The server cleanup waits for active handlers, as the
			// fixture's does; it is registered first so it runs last.
			srv := httptest.NewServer(blockingHandler(ready))
			t.Cleanup(srv.Close)
			// The default timeout is far longer than the safety release, so
			// only the test context can end this delivery.
			env := Env{t: t, URL: srv.URL}
			go func() {
				_, err := env.PostWebhookStatus([]byte("{}"), "")
				result <- err
			}()
			// Return only after the handler consumed the request body, then
			// abandon the delivery so that the cleanup runs with it in flight.
			select {
			case <-ready:
			case err := <-result:
				t.Fatalf("delivery ended before the handler was ready: %v", err)
			case <-time.After(handlerReadyTimeout):
				t.Fatalf("handler was not ready within %v", handlerReadyTimeout)
			}
		})
		// The subtest returned, so its cleanup, including srv.Close, finished.
		select {
		case err := <-result:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("abandoned delivery error = %v; want a canceled error", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("abandoned delivery did not end after teardown")
		}
		if elapsed := time.Since(start); elapsed >= safetyRelease {
			t.Fatalf("teardown took %v; want it to end the delivery", elapsed)
		}
	})
}

func TestPostWebhookStatusWithinUsesExplicitTimeout(t *testing.T) {
	t.Parallel()

	// A handler that answers after a delay, which is longer than the short
	// timeout of the Env and far shorter than the explicit budget.
	const answerDelay = 300 * time.Millisecond
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-time.After(answerDelay):
			w.WriteHeader(http.StatusOK)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	env := Env{t: t, URL: srv.URL, webhookTimeout: 100 * time.Millisecond}

	// The Env timeout ends the delivery before the handler answers.
	if _, err := env.PostWebhookStatus([]byte("{}"), ""); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("PostWebhookStatus error = %v; want a deadline error", err)
	}
	// An explicit budget replaces the Env timeout and lets the answer arrive.
	if code, err := env.PostWebhookStatusWithin([]byte("{}"), "", 30*time.Second); err != nil || code != http.StatusOK {
		t.Fatalf("PostWebhookStatusWithin = %d, %v; want 200 within the explicit budget", code, err)
	}
	// An explicit budget still bounds the delivery.
	if _, err := env.PostWebhookStatusWithin([]byte("{}"), "", 50*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("PostWebhookStatusWithin short budget error = %v; want a deadline error", err)
	}
	// A timeout that is not positive is a caller error, not an unbounded delivery.
	if code, err := env.PostWebhookStatusWithin([]byte("{}"), "", 0); err == nil || code != 0 {
		t.Fatalf("PostWebhookStatusWithin zero budget = %d, %v; want an error", code, err)
	}
}

// failureRecorder is a testing.TB whose Fatal records the message and ends the
// calling goroutine, like the real Fatal, without failing any real test.
type failureRecorder struct {
	testing.TB
	fatal string
}

func (r *failureRecorder) Helper() {}

func (r *failureRecorder) Fatal(args ...any) {
	r.fatal = fmt.Sprint(args...)
	runtime.Goexit()
}

func TestInvitationTokenTReportsFailureOnPassedTB(t *testing.T) {
	t.Parallel()

	// The Env holds the parent test's t. A failure must reach the TB passed to
	// InvitationTokenT, so the parent test and its sibling subtests keep running.
	env := Env{t: t, Email: email.NewFake()}
	recorder := &failureRecorder{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		env.InvitationTokenT(recorder, "missing@example.com")
		t.Error("InvitationTokenT returned instead of failing the passed TB")
	}()
	<-done
	if !strings.Contains(recorder.fatal, "no invitation email to missing@example.com") {
		t.Fatalf("failure reported on the passed TB = %q, want the missing invitation error", recorder.fatal)
	}
	if t.Failed() {
		t.Fatal("InvitationTokenT failed the Env's TB instead of the passed one")
	}
}

// TestWithMinPoolConns checks the opt-in pool capacity against the configured
// test database: the option raises a pool below the minimum, never lowers a
// higher limit, and the default environment keeps the configured limit.
func TestWithMinPoolConns(t *testing.T) {
	t.Parallel()

	configured := dbtest.URL(t)
	config, err := pgxpool.ParseConfig(configured)
	if err != nil {
		t.Fatalf("parse ACCOUNTS_TEST_DATABASE_URL failed: %v", err)
	}
	limit := config.MaxConns

	if got := New(t).DB.Pool.Config().MaxConns; got != limit {
		t.Errorf("default pool MaxConns = %d, want the configured %d", got, limit)
	}
	want := max(limit, 2)
	if got := New(t, WithMinPoolConns(2)).DB.Pool.Config().MaxConns; got != want {
		t.Errorf("opt-in pool MaxConns = %d, want %d (configured %d)", got, want, limit)
	}
}
