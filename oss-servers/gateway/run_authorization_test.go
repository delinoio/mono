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
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/oss-servers/gateway/keys"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
	"github.com/jackc/pgx/v5"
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

func TestPollRunAuthorizationCancelsBlockedRead(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		release := make(chan struct{})
		defer func() {
			cancel()
			close(release)
			synctest.Wait()
		}()
		checks := 0
		go pollRunAuthorization(ctx, cancel, "request", time.Now(), func(context.Context) error {
			checks++
			<-release
			return nil
		})

		time.Sleep(5*time.Second - time.Nanosecond)
		synctest.Wait()
		if ctx.Err() != nil || checks != 1 {
			t.Fatalf("before deadline: context %v, %d checks, want one outstanding read", ctx.Err(), checks)
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if ctx.Err() == nil {
			t.Fatal("deadline did not cancel the request while the read was blocked")
		}
	})
}

func TestRunAuthorizationCancelsInFlightStream(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, action, input string
	}{
		{"run stop", "run.stop", `{"RunID":%q}`},
		{"model removed", "key.update", `{"KeyID":%q,"Models":["another-model"]}`},
		{"provider removed", "key.update", `{"KeyID":%q,"Providers":[]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newDrainFixture(t, time.Second)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			stream := startRunStream(t, ctx, f)
			id := stream.keyID
			if tc.action == "run.stop" {
				id = stream.runID
			}

			executeRunAction(t, ctx, f, tc.action, fmt.Sprintf(tc.input, id))
			rest, err := io.ReadAll(stream.body)
			if err != nil || strings.Contains(string(rest), "[DONE]") {
				t.Fatalf("stopped stream: %q, %v", rest, err)
			}
			f.assertUncertain(t, stream.requestID)
		})
	}
}

type runReadObserver struct {
	installationStore
	results chan error
}

func (s *runReadObserver) View(ctx context.Context, check func(*state) error) error {
	err := s.installationStore.View(ctx, check)
	select {
	case s.results <- err:
	default:
	}
	return err
}

func TestRunAuthorizationStreamRecoversFromStateReadFailure(t *testing.T) {
	t.Parallel()
	results := make(chan error, 1)
	f := newDrainFixtureWithStore(t, time.Second, func(db installationStore) installationStore {
		return &runReadObserver{installationStore: db, results: results}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stream := startRunStream(t, ctx, f)
	conn, err := pgx.Connect(ctx, os.Getenv("DELINO_GATEWAY_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)

	// Remove only this installation's row until a poll observes the failed read.
	var payload []byte
	if err := conn.QueryRow(ctx, "DELETE FROM delino_gateway_state WHERE installation=$1 RETURNING payload", f.installation).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	waitForRunRead(t, ctx, results, pgx.ErrNoRows)
	if _, err := conn.Exec(ctx, "INSERT INTO delino_gateway_state (installation, schema_version, payload) VALUES ($1, 1, $2)", f.installation, payload); err != nil {
		t.Fatal(err)
	}
	waitForRunRead(t, ctx, results, nil)

	close(f.release)
	rest, err := io.ReadAll(stream.body)
	if err != nil || !strings.Contains(string(rest), `"content":"last"`) || !strings.HasSuffix(string(rest), "data: [DONE]\n\n") {
		t.Fatalf("completed stream: %q, %v", rest, err)
	}
	f.assertSettled(t, stream.requestID)
}

func waitForRunRead(t *testing.T, ctx context.Context, results <-chan error, want error) {
	t.Helper()
	for {
		select {
		case err := <-results:
			if errors.Is(err, want) {
				return
			}
		case <-ctx.Done():
			t.Fatalf("state read with result %v was not observed: %v", want, ctx.Err())
		}
	}
}

type runStream struct {
	keyID, runID, requestID string
	body                    *bufio.Reader
}

func startRunStream(t *testing.T, ctx context.Context, f *drainFixture) runStream {
	t.Helper()
	var access keys.Access
	if err := f.g.db.View(ctx, func(s *state) error {
		var err error
		access, err = s.Keys.CheckToken(f.token, "", time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	executeRunAction(t, ctx, f, "key.update", fmt.Sprintf(`{"KeyID":%q,"Models":["model-actual"],"Providers":["loop"]}`, access.KeyID))
	var run keys.Run
	if err := json.Unmarshal([]byte(executeRunAction(t, ctx, f, "run.start", fmt.Sprintf(`{"KeyID":%q}`, access.KeyID))), &run); err != nil {
		t.Fatal(err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.url+chatEndpoint, strings.NewReader(`{"model":"coding","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+f.token)
	req.Header.Set("Idempotency-Key", "run-stream")
	req.Header.Set("X-Delino-Gateway-Run", run.ID)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	stream := bufio.NewReader(res.Body)
	first, err := stream.ReadString('\n')
	if res.StatusCode != http.StatusOK || err != nil || !strings.Contains(first, `"content":"first"`) {
		t.Fatalf("first event: HTTP %d, %q, %v", res.StatusCode, first, err)
	}
	return runStream{keyID: access.KeyID, runID: run.ID, requestID: res.Header.Get("X-Request-ID"), body: stream}
}

func executeRunAction(t *testing.T, ctx context.Context, f *drainFixture, action, input string) string {
	t.Helper()
	client := gatewayv1connect.NewManagementServiceClient(http.DefaultClient, f.url)
	req := connect.NewRequest(&v1.ExecuteRequest{Action: action, Workspace: f.person.Workspace, InputJson: input})
	req.Header().Set("Authorization", "Bearer "+f.person.Token)
	res, err := client.Execute(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	return res.Msg.ResultJson
}
