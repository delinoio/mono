// SPDX-License-Identifier: Apache-2.0

package sandrun_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/go/sandrun"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWaitDevSessionRoundUpTimeout(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		roundUp bool
		budget  time.Duration
		want    string
	}{
		{name: "default rounds down", budget: 1500 * time.Microsecond, want: "1"},
		{name: "rounds up", roundUp: true, budget: 1500 * time.Microsecond, want: "2"},
		{name: "keeps whole milliseconds", roundUp: true, budget: 2 * time.Millisecond, want: "2"},
		{name: "rounds up below one millisecond", roundUp: true, budget: time.Microsecond, want: "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var got string
				c, err := sandrun.New(sandrun.Options{BaseURL: "http://sandrun.test", APIKey: "test-key", HTTPClient: &http.Client{
					Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
						got = r.Header.Get("Connect-Timeout-Ms")
						<-r.Context().Done()
						return nil, r.Context().Err()
					}),
				}})
				if err != nil {
					t.Fatal(err)
				}
				start := time.Now()
				ctx, cancel := context.WithTimeout(t.Context(), tc.budget)
				defer cancel()
				_, err = c.WaitDevSession(ctx, sandrun.WaitDevSessionParams{OrganizationID: "org", DevSessionID: "session", RoundUpTimeout: tc.roundUp})
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("WaitDevSession error = %v, want the context deadline", err)
				}
				if got != tc.want {
					t.Errorf("Connect-Timeout-Ms = %q, want %q", got, tc.want)
				}
				if elapsed := time.Since(start); elapsed != tc.budget {
					t.Errorf("WaitDevSession used %v, want the unchanged deadline %v", elapsed, tc.budget)
				}
			})
		})
	}
}
