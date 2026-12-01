// SPDX-License-Identifier: FSL-1.1-ALv2

package cursorfake

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestHeldClaim(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		wantStatus int
		wantError  error
		wantCount  int
	}{
		{name: "close", wantStatus: http.StatusServiceUnavailable},
		{name: "resume", wantStatus: http.StatusOK, wantCount: 1},
		{name: "cancel", wantError: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := New(t, "test-key", "test-pool")
			const id = "held"
			f.AddRequest(id, false)
			resume := make(chan struct{})
			canceled := f.HoldClaim(id, resume)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			waitCtx, stopWaiting := context.WithTimeout(t.Context(), 3*time.Second)
			defer stopWaiting()

			req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.Server.URL+"/v0/private-workers/claim",
				strings.NewReader(`{"id":"held","workerId":"worker"}`))
			if err != nil {
				t.Fatal(err)
			}
			req.SetBasicAuth(f.Key, "")
			type claimResult struct {
				status int
				err    error
			}
			result := make(chan claimResult, 1)
			go func() {
				resp, err := f.Server.Client().Do(req)
				if err != nil {
					result <- claimResult{err: err}
					return
				}
				defer resp.Body.Close()
				_, err = io.Copy(io.Discard, resp.Body)
				result <- claimResult{status: resp.StatusCode, err: err}
			}()

			waitForHeldClaim(t, waitCtx, f)
			switch tc.name {
			case "close":
				closed := make(chan struct{})
				go func() {
					f.close()
					close(closed)
				}()
				// Keep both the client and the resume gate open during shutdown.
				waitForSignal(t, waitCtx, closed, "fake cleanup with the claim held")
			case "resume":
				close(resume)
			case "cancel":
				cancel()
				waitForSignal(t, waitCtx, canceled, "the fake to observe client cancellation")
			}

			select {
			case got := <-result:
				if got.status != tc.wantStatus || !errors.Is(got.err, tc.wantError) {
					t.Fatalf("claim response = (HTTP %d, %v), want (HTTP %d, %v)", got.status, got.err, tc.wantStatus, tc.wantError)
				}
			case <-waitCtx.Done():
				t.Fatal("timed out waiting for the claim response")
			}
			count := f.ClaimCount(id)
			if count != tc.wantCount {
				t.Fatalf("claim count = %d, want %d", count, tc.wantCount)
			}
			t.Logf("held POST %s: HTTP %d, client error %v, successful claims %d", tc.name, tc.wantStatus, tc.wantError, count)
		})
	}
}

func waitForHeldClaim(t *testing.T, ctx context.Context, f *Fake) {
	t.Helper()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		f.mu.Lock()
		accepted := f.blockedClaim == nil
		f.mu.Unlock()
		if accepted {
			return
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatal("timed out waiting for the POST handler to take the claim gate")
		}
	}
}
