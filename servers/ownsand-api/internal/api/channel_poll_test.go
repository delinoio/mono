// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

const channelPollTimeout = 10 * time.Second

func pollChannel(parent context.Context, timeout time.Duration, probe func(context.Context) (bool, error)) error {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	checkDeadline := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		// The context timer can still be waiting to run when a probe returns.
		if !time.Now().Before(deadline) {
			return context.DeadlineExceeded
		}
		return nil
	}
	ticks := time.NewTicker(10 * time.Millisecond)
	defer ticks.Stop()
	for {
		if err := checkDeadline(); err != nil {
			return err
		}
		ready, err := probe(ctx)
		if deadlineErr := checkDeadline(); deadlineErr != nil {
			return deadlineErr
		}
		if ready || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticks.C:
		}
	}
}

func eventuallyChannel(t *testing.T, what string, probe func(context.Context) (bool, error)) {
	t.Helper()
	if err := pollChannel(t.Context(), channelPollTimeout, probe); err != nil {
		t.Fatalf("waiting for %s: %v", what, err)
	}
}

func readSandbox(ctx context.Context, client ownsandv1connect.SandboxServiceClient, orgID, id string) (*ownsandv1.Sandbox, error) {
	resp, err := client.GetSandbox(ctx, connect.NewRequest(&ownsandv1.GetSandboxRequest{OrganizationId: orgID, SandboxId: id}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetSandbox(), nil
}

func pollSandboxState(parent context.Context, timeout time.Duration, client ownsandv1connect.SandboxServiceClient, orgID, id string, want ownsandv1.SandboxState) (*ownsandv1.Sandbox, error) {
	var sb *ownsandv1.Sandbox
	err := pollChannel(parent, timeout, func(ctx context.Context) (bool, error) {
		var err error
		sb, err = readSandbox(ctx, client, orgID, id)
		return sb.GetState() == want, err
	})
	if err != nil {
		return nil, err
	}
	return sb, nil
}

func waitDeviceOffline(t *testing.T, org *testenv.Org, deviceID string) {
	t.Helper()
	eventuallyChannel(t, "device offline", func(ctx context.Context) (bool, error) {
		resp, err := org.OwnerClient.Device.GetDevice(ctx, connect.NewRequest(&ownsandv1.GetDeviceRequest{
			OrganizationId: org.ID, DeviceId: deviceID,
		}))
		if err != nil {
			return false, err
		}
		return resp.Msg.GetDevice().GetState() == ownsandv1.DeviceState_DEVICE_STATE_OFFLINE, nil
	})
}

// sandboxPollService serves GetSandbox over Connect and also lets the clock
// tests call the same probe without opening a network connection.
type sandboxPollService struct {
	ownsandv1connect.UnimplementedSandboxServiceHandler
	get func(context.Context) (*connect.Response[ownsandv1.GetSandboxResponse], error)
}

func (s sandboxPollService) GetSandbox(ctx context.Context, _ *connect.Request[ownsandv1.GetSandboxRequest]) (*connect.Response[ownsandv1.GetSandboxResponse], error) {
	return s.get(ctx)
}

func TestSandboxStatePollCancelsHeldRPC(t *testing.T) {
	t.Parallel()
	canceled := make(chan struct{})
	svc := sandboxPollService{get: func(ctx context.Context) (*connect.Response[ownsandv1.GetSandboxResponse], error) {
		select {
		case <-ctx.Done():
			close(canceled)
			return nil, ctx.Err()
		case <-time.After(5 * time.Second):
			return nil, errors.New("GetSandbox request outlasted the test bound")
		}
	}}
	_, handler := ownsandv1connect.NewSandboxServiceHandler(svc)
	server := httptest.NewServer(handler)
	defer server.Close()
	client := ownsandv1connect.NewSandboxServiceClient(server.Client(), server.URL)

	_, err := pollSandboxState(t.Context(), time.Second, client, "org", "sandbox", ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("poll returned %v, want deadline exceeded", err)
	}
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("GetSandbox request was not canceled")
	}
}

func TestSandboxStatePollDeadline(t *testing.T) {
	t.Parallel()
	const timeout = time.Second
	const want = ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
	for _, tc := range []struct {
		name  string
		delay time.Duration
		err   error
	}{
		{name: "timely transition", delay: timeout / 2},
		{name: "match at deadline", delay: timeout - 10*time.Millisecond, err: context.DeadlineExceeded},
		{name: "late match", delay: 2 * timeout, err: context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				attempts := 0
				var deadline time.Time
				client := sandboxPollService{get: func(ctx context.Context) (*connect.Response[ownsandv1.GetSandboxResponse], error) {
					attempts++
					got, ok := ctx.Deadline()
					if !ok {
						t.Error("GetSandbox has no deadline")
					}
					if attempts == 1 {
						deadline = got
						return connect.NewResponse(&ownsandv1.GetSandboxResponse{Sandbox: &ownsandv1.Sandbox{
							State: ownsandv1.SandboxState_SANDBOX_STATE_CREATING,
						}}), nil
					}
					if !got.Equal(deadline) {
						t.Errorf("GetSandbox deadline moved from %v to %v", deadline, got)
					}
					time.Sleep(tc.delay)
					return connect.NewResponse(&ownsandv1.GetSandboxResponse{Sandbox: &ownsandv1.Sandbox{State: want}}), nil
				}}
				sb, err := pollSandboxState(t.Context(), timeout, client, "org", "sandbox", want)
				if !errors.Is(err, tc.err) || attempts != 2 {
					t.Fatalf("poll returned %v after %d attempts, want %v after 2 attempts", err, attempts, tc.err)
				}
				if tc.err == nil && sb.GetState() != want {
					t.Fatalf("sandbox state = %v, want %v", sb.GetState(), want)
				}
				if tc.err != nil && sb != nil {
					t.Fatalf("poll returned a sandbox after the deadline: %v", sb)
				}
			})
		})
	}
}
