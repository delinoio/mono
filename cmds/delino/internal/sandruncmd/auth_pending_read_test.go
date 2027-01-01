// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package sandruncmd

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/delino/internal/signin/signintest"
	"github.com/delinoio/mono/cmds/internal/credstore"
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
			f := newFixture(t)
			content, err := os.ReadFile(filepath.Join(f.dir, credstore.FileName))
			if err != nil {
				t.Fatal(err)
			}
			waitPending := signintest.HoldCredentialRead(t, f.dir, string(content))
			var requests atomic.Int32
			f.httpClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				requests.Add(1)
				return nil, errors.New("unexpected HTTP request")
			})}
			ctx, cancel := tc.context(t.Context())
			defer cancel()
			done := make(chan result, 1)
			go func() { done <- f.runContext(ctx, "", "org", "list") }()
			waitPending()
			if tc.cancel {
				cancel()
			}
			select {
			case r := <-done:
				if r.code == 0 || !strings.Contains(r.stderr, tc.want.Error()) {
					t.Fatalf("exit = %d, stderr = %q, want a failure with %v", r.code, r.stderr, tc.want)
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
