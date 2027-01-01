// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package ownsandcmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/delino/internal/signin"
	"github.com/delinoio/mono/cmds/delino/internal/signin/signintest"
	"github.com/delinoio/mono/cmds/internal/credstore"
	ownsand "github.com/delinoio/mono/go/ownsand"
)

// A command ends with its context error while the read of the stored
// credentials is still pending, and it sends no request.
func TestRunEndsWhileTheCredentialReadIsPending(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		context func(context.Context) (context.Context, context.CancelFunc)
		cancel  bool
		want    error
	}{
		{"canceled", context.WithCancel, true, context.Canceled},
		{"deadline", func(parent context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(parent, 2*time.Second)
		}, false, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			delete(r.env, ownsand.EnvAPIKey)
			// The stored token needs a refresh, so a late read result must not
			// reach the issuer either.
			dir := r.env[signin.EnvConfigDir]
			signintest.Store(t, dir, "https://logto.example", "session", "refresh", []string{signin.OwnSand.Resource}, nil)
			content, err := os.ReadFile(filepath.Join(dir, credstore.FileName))
			if err != nil {
				t.Fatal(err)
			}
			waitPending := signintest.HoldCredentialRead(t, dir, string(content))
			var requests atomic.Int32
			ctx, cancel := tc.context(t.Context())
			defer cancel()
			var stderr bytes.Buffer
			done := make(chan int, 1)
			go func() {
				done <- Run(ctx, Env{
					Args:      []string{"--no-color", "device", "list"},
					Stdout:    io.Discard,
					Stderr:    &stderr,
					LookupEnv: func(k string) (string, bool) { v, ok := r.env[k]; return v, ok },
					HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
						requests.Add(1)
						return nil, errors.New("unexpected HTTP request")
					})},
				})
			}()
			waitPending()
			if tc.cancel {
				cancel()
			}
			select {
			case code := <-done:
				if got := stderr.String(); code != ExitError || !strings.Contains(got, tc.want.Error()) {
					t.Fatalf("exit = %d, stderr = %q, want exit %d and %v", code, got, ExitError, tc.want)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the command still waits for the pending read")
			}
			if n := requests.Load(); n != 0 {
				t.Fatalf("sent %d requests, want none", n)
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
