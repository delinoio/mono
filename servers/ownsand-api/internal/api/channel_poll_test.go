// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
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
