// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// idempotentCreateClient models a control plane that creates the sandbox on
// the first attempt, loses that response, and answers a replay of the same
// idempotency key only when the replayed request equals the stored one. A
// replay with a changed request fails terminally, like the real server.
type idempotentCreateClient struct {
	scriptedCreateClient
	// afterFirst runs after the first attempt stored its request, as caller
	// code that changes its parameters during the retry backoff.
	afterFirst func()
	created    *ownsandv1.Sandbox
}

func newIdempotentCreateClient(t *testing.T, afterFirst func()) *idempotentCreateClient {
	f := &idempotentCreateClient{afterFirst: afterFirst}
	f.reply = func(_ context.Context, attempt int) (*connect.Response[ownsandv1.CreateSandboxResponse], error) {
		if attempt == 1 {
			f.created = &ownsandv1.Sandbox{
				SandboxId: mustID(t),
				State:     ownsandv1.SandboxState_SANDBOX_STATE_CREATING,
			}
			f.afterFirst()
			return nil, connect.NewError(connect.CodeUnavailable, errors.New("test response lost"))
		}
		if !proto.Equal(f.requests[0], f.requests[attempt-1]) {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("idempotency key reused with a different request"))
		}
		return connect.NewResponse(&ownsandv1.CreateSandboxResponse{Sandbox: f.created}), nil
	}
	return f
}

// TestCreateSandboxRetryIgnoresCallerMutationAfterFirstAttempt checks that a
// caller who changes the Labels map or the HostOS and Arch values after the
// first attempt does not change a retry: the retry sends the original key
// and a request equal to the first one, and returns the original sandbox.
func TestCreateSandboxRetryIgnoresCallerMutationAfterFirstAttempt(t *testing.T) {
	t.Parallel()
	hostOS := ownsandv1.HostOs_HOST_OS_LINUX
	arch := ownsandv1.Arch_ARCH_AMD64
	labels := map[string]string{"team": "a", "env": "test"}
	p := validParams()
	p.HostOS = &hostOS
	p.Arch = &arch
	p.Labels = labels

	f := newIdempotentCreateClient(t, func() {
		hostOS = ownsandv1.HostOs_HOST_OS_WINDOWS
		arch = ownsandv1.Arch_ARCH_ARM64
		labels["team"] = "changed"
		delete(labels, "env")
		labels["added"] = "late"
	})
	c := newCreateContextClient(t)
	c.sandboxes = f
	sb, err := c.CreateSandbox(context.Background(), p)
	if err != nil {
		t.Fatalf("CreateSandbox: %v", err)
	}
	f.checkRequests(t, 2)
	if sb.ID() != f.created.GetSandboxId() {
		t.Errorf("sandbox %q, want the original sandbox %q", sb.ID(), f.created.GetSandboxId())
	}
	first := f.requests[0]
	if first.GetPlacement().GetHostOs() != ownsandv1.HostOs_HOST_OS_LINUX ||
		first.GetPlacement().GetArch() != ownsandv1.Arch_ARCH_AMD64 {
		t.Errorf("placement = %v, want LINUX and AMD64", first.GetPlacement())
	}
	if got := first.GetLabels(); len(got) != 2 || got["team"] != "a" || got["env"] != "test" {
		t.Errorf("labels = %v, want the labels from before the change", got)
	}
}

// TestCreateSandboxRetryKeepsOmittedPlacementAndLabelsAbsent checks that
// copying the parameters does not turn an omitted placement, filter or label
// set into a present one.
func TestCreateSandboxRetryKeepsOmittedPlacementAndLabelsAbsent(t *testing.T) {
	t.Parallel()
	hostOS := ownsandv1.HostOs_HOST_OS_MACOS
	arch := ownsandv1.Arch_ARCH_ARM64
	for _, tc := range []struct {
		name   string
		params func(*CreateSandboxParams)
		check  func(*testing.T, *ownsandv1.CreateSandboxRequest)
	}{
		{
			name:   "nothing set",
			params: func(*CreateSandboxParams) {},
			check: func(t *testing.T, req *ownsandv1.CreateSandboxRequest) {
				if req.Placement != nil {
					t.Errorf("placement = %v, want absent", req.Placement)
				}
				if req.Labels != nil {
					t.Errorf("labels = %v, want absent", req.Labels)
				}
			},
		},
		{
			name:   "empty labels",
			params: func(p *CreateSandboxParams) { p.Labels = map[string]string{} },
			check: func(t *testing.T, req *ownsandv1.CreateSandboxRequest) {
				if len(req.GetLabels()) != 0 {
					t.Errorf("labels = %v, want none", req.GetLabels())
				}
			},
		},
		{
			name:   "host os only",
			params: func(p *CreateSandboxParams) { p.HostOS = &hostOS },
			check: func(t *testing.T, req *ownsandv1.CreateSandboxRequest) {
				pl := req.GetPlacement()
				if pl == nil || pl.HostOs == nil || pl.GetHostOs() != ownsandv1.HostOs_HOST_OS_MACOS {
					t.Errorf("placement = %v, want host_os MACOS", pl)
				}
				if pl != nil && (pl.Arch != nil || pl.DeviceId != nil) {
					t.Errorf("placement = %v, want no arch and no device", pl)
				}
			},
		},
		{
			name:   "arch only",
			params: func(p *CreateSandboxParams) { p.Arch = &arch },
			check: func(t *testing.T, req *ownsandv1.CreateSandboxRequest) {
				pl := req.GetPlacement()
				if pl == nil || pl.Arch == nil || pl.GetArch() != ownsandv1.Arch_ARCH_ARM64 {
					t.Errorf("placement = %v, want arch ARM64", pl)
				}
				if pl != nil && (pl.HostOs != nil || pl.DeviceId != nil) {
					t.Errorf("placement = %v, want no host_os and no device", pl)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := validParams()
			tc.params(&p)
			f := newIdempotentCreateClient(t, func() {})
			c := newCreateContextClient(t)
			c.sandboxes = f
			if _, err := c.CreateSandbox(context.Background(), p); err != nil {
				t.Fatalf("CreateSandbox: %v", err)
			}
			f.checkRequests(t, 2)
			for _, req := range f.requests {
				tc.check(t, req)
			}
		})
	}
}
