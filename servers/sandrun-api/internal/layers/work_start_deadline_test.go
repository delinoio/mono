// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestStartFailureSandboxStatusOverHTTP2(t *testing.T) {
	t.Parallel()
	timing := testenv.FastWorkTiming()
	for _, tc := range []struct {
		name            string
		holdStatus      bool
		cancelLease     bool
		elapsedAtCreate time.Duration
		failureCause    string
	}{
		{name: "stalled", holdStatus: true, elapsedAtCreate: timing.StartTimeout - time.Second, failureCause: "sandbox_start_timeout"},
		{name: "expired before polling", elapsedAtCreate: timing.StartTimeout, failureCause: "sandbox_start_timeout"},
		{name: "running"},
		{name: "not found", failureCause: "sandbox_not_found"},
		{name: "lease canceled", holdStatus: true, cancelLease: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := ownsandfake.New()
			var statusCalls, creates atomic.Int32
			canceled := make(chan struct{}, 1)
			handler := connect.NewUnaryHandler(ownsandv1connect.SandboxServiceGetSandboxProcedure,
				func(ctx context.Context, req *connect.Request[ownsandv1.GetSandboxRequest]) (*connect.Response[ownsandv1.GetSandboxResponse], error) {
					statusCalls.Add(1)
					if tc.holdStatus {
						<-ctx.Done()
						canceled <- struct{}{}
						return nil, ctx.Err()
					}
					if tc.failureCause == "sandbox_not_found" {
						return nil, connect.NewError(connect.CodeNotFound, errors.New("sandbox not found"))
					}
					client, err := fake.New(req.Msg.GetOrganizationId(), ownsandKey('a'))
					if err != nil {
						return nil, err
					}
					sb, err := client.GetSandbox(ctx, req.Msg.GetSandboxId())
					if err != nil {
						return nil, err
					}
					return connect.NewResponse(&ownsandv1.GetSandboxResponse{Sandbox: sb}), nil
				})
			server := httptest.NewUnstartedServer(handler)
			server.Config.Protocols = new(http.Protocols)
			server.Config.Protocols.SetUnencryptedHTTP2(true)
			server.Start()
			t.Cleanup(server.Close)

			provider := statusPollFactory{Fake: fake, sdk: ownsandclient.SDKFactory{BaseURL: server.URL}}
			w := newWorkWorldWithOptions(t, fake, layers.Options{OwnSand: provider, WorkTiming: &timing})
			fake.SetCreateHook(func(context.Context) error {
				// Prevent replacement sandboxes while checking the first attempt.
				if creates.Add(1) > 1 {
					return connect.NewWireError(connect.CodeUnavailable, errors.New("fixture allows one sandbox"))
				}
				w.env.Clock.Advance(tc.elapsedAtCreate)
				return nil
			})

			profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
			session := w.createSession(t, w.env.User(w.org.Member), profileID)
			requestID := session.GetDevSessionId()

			if tc.holdStatus {
				eventually(t, "status RPC reached the h2c endpoint", func() bool { return statusCalls.Load() > 0 })
				if tc.cancelLease {
					w.env.StopBackground()
				}
				select {
				case <-canceled:
				case <-time.After(5 * time.Second):
					t.Fatal("the OwnSand endpoint did not observe status RPC cancellation")
				}
			}
			if tc.cancelLease {
				starting := w.session(t, requestID)
				if starting.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING {
					t.Fatalf("request state after lease cancellation = %s, want STARTING", starting.GetState())
				}
				runner := w.runner(t, starting.GetRunnerId())
				if runner.GetState() != sandrunv1.RunnerState_RUNNER_STATE_CREATING || fake.Active(w.osOrg) != 1 {
					t.Fatalf("after lease cancellation: runner state %s and %d active sandboxes, want CREATING and one sandbox",
						runner.GetState(), fake.Active(w.osOrg))
				}
				return
			}
			if tc.failureCause == "" {
				w.waitState(t, requestID, sandrunv1.RequestState_REQUEST_STATE_RUNNING)
				if statusCalls.Load() == 0 {
					t.Fatal("runner started without a status RPC")
				}
				return
			}

			var runnerID string
			eventually(t, "runner failed with START_FAILED", func() bool {
				return w.env.DB.Pool.QueryRow(t.Context(), `SELECT runner_id FROM runners
					WHERE organization_id = $1 AND state = $2 AND end_reason = $3`, w.org.ID,
					int16(sandrunv1.RunnerState_RUNNER_STATE_FAILED),
					int16(sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED)).Scan(&runnerID) == nil
			})
			eventually(t, "sandbox deleted and cleanup mark cleared", func() bool {
				var pending bool
				if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT sandbox_cleanup FROM runners WHERE runner_id = $1", runnerID).Scan(&pending); err != nil {
					t.Fatal(err)
				}
				return !pending && fake.Active(w.osOrg) == 0
			})
			w.waitState(t, requestID, sandrunv1.RequestState_REQUEST_STATE_QUEUED)
			if cause := `"cause":"` + tc.failureCause + `"`; !strings.Contains(w.env.Logs.String(), cause) {
				t.Fatalf("runner failure log is missing cause %q", tc.failureCause)
			}
			if tc.elapsedAtCreate == timing.StartTimeout && statusCalls.Load() != 0 {
				t.Fatalf("expired runner issued %d status RPCs", statusCalls.Load())
			}
		})
	}
}

type statusPollFactory struct {
	*ownsandfake.Fake
	sdk ownsandclient.SDKFactory
}

func (f statusPollFactory) New(orgID, key string) (ownsandclient.Client, error) {
	fakeClient, err := f.Fake.New(orgID, key)
	if err != nil {
		return nil, err
	}
	sdkClient, err := f.sdk.New(orgID, key)
	if err != nil {
		return nil, err
	}
	return statusPollClient{Client: fakeClient, sdk: sdkClient}, nil
}

type statusPollClient struct {
	ownsandclient.Client
	sdk ownsandclient.Client
}

func (c statusPollClient) GetSandbox(ctx context.Context, id string) (*ownsandv1.Sandbox, error) {
	return c.sdk.GetSandbox(ctx, id)
}
