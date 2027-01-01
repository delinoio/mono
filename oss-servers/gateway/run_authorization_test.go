// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/oss-servers/gateway/keys"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
)

func TestPollRunAuthorization(t *testing.T) {
	t.Parallel()
	storeErr := errors.New("state unavailable")
	for _, tc := range []struct {
		name    string
		check   func(context.Context, int) error
		observe time.Duration
		cancels bool
	}{
		{
			name: "recovers after one error",
			check: func(_ context.Context, tick int) error {
				if tick == 1 {
					return storeErr
				}
				return nil
			},
			observe: 6 * time.Second,
		},
		{
			name: "revoked key",
			check: func(context.Context, int) error {
				return fmt.Errorf("authorize: %w", keys.ErrDenied)
			},
			observe: 250 * time.Millisecond,
			cancels: true,
		},
		{
			name: "removed grant during outage",
			check: func(_ context.Context, tick int) error {
				if tick == 1 {
					return storeErr
				}
				return fmt.Errorf("authorize: %w", errDenied)
			},
			observe: 500 * time.Millisecond,
			cancels: true,
		},
		{
			name:    "outage from dispatch",
			check:   func(context.Context, int) error { return storeErr },
			observe: 5 * time.Second,
			cancels: true,
		},
		{
			name: "successful check resets the deadline",
			check: func(_ context.Context, tick int) error {
				if tick == 4 {
					return nil
				}
				return storeErr
			},
			observe: 6 * time.Second,
			cancels: true,
		},
		{
			name: "stalled read reaches the deadline",
			check: func(ctx context.Context, _ int) error {
				<-ctx.Done()
				return ctx.Err()
			},
			observe: 5 * time.Second,
			cancels: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				ticks := 0
				go pollRunAuthorization(ctx, cancel, "request", time.Now(), func(ctx context.Context) error {
					ticks++
					return tc.check(ctx, ticks)
				})

				time.Sleep(tc.observe - time.Nanosecond)
				synctest.Wait()
				if ctx.Err() != nil {
					t.Fatal("request cancelled before the expected tick")
				}
				time.Sleep(time.Nanosecond)
				synctest.Wait()
				if (ctx.Err() != nil) != tc.cancels {
					t.Fatalf("request context after %d checks: %v, want cancelled = %t", ticks, ctx.Err(), tc.cancels)
				}
				if ticks == 0 {
					t.Fatal("poll never checked authorization")
				}
			})
		})
	}
}

func TestRunStopCancelsInFlightStream(t *testing.T) {
	t.Parallel()
	f := newDrainFixture(t, time.Second)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var access keys.Access
	if err := f.g.db.View(ctx, func(s *state) error {
		var err error
		access, err = s.Keys.Authenticate(f.token, "", time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	client := gatewayv1connect.NewManagementServiceClient(http.DefaultClient, f.url)
	execute := func(action, input string) string {
		t.Helper()
		req := connect.NewRequest(&v1.ExecuteRequest{Action: action, Workspace: f.person.Workspace, InputJson: input})
		req.Header().Set("Authorization", "Bearer "+f.person.Token)
		res, err := client.Execute(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.ResultJson
	}
	var run keys.Run
	if err := json.Unmarshal([]byte(execute("run.start", `{"KeyID":"`+access.KeyID+`"}`)), &run); err != nil {
		t.Fatal(err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.url+chatEndpoint, strings.NewReader(`{"model":"coding","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+f.token)
	req.Header.Set("Idempotency-Key", "run-stop")
	req.Header.Set("X-Delino-Gateway-Run", run.ID)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	stream := bufio.NewReader(res.Body)
	first, err := stream.ReadString('\n')
	if res.StatusCode != http.StatusOK || err != nil || !strings.Contains(first, `"content":"first"`) {
		t.Fatalf("first event: HTTP %d, %q, %v", res.StatusCode, first, err)
	}

	execute("run.stop", `{"RunID":"`+run.ID+`"}`)
	rest, err := io.ReadAll(stream)
	if err != nil || strings.Contains(string(rest), "[DONE]") {
		t.Fatalf("stopped stream: %q, %v", rest, err)
	}
	f.assertUncertain(t, res.Header.Get("X-Request-ID"))
}
