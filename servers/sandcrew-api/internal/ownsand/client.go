// SPDX-License-Identifier: FSL-1.1-ALv2

// Package ownsand adapts the OwnSand SDK to the session executor contract.
package ownsand

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	sdk "github.com/delinoio/mono/go/ownsand"
	"github.com/delinoio/mono/go/ownsand/validate"
	"github.com/delinoio/mono/go/uuidv7"
	os "github.com/delinoio/mono/protos/delino/ownsand/v1"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	run "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
)

type Client struct{ sdk *sdk.Client }
type actingUser struct{}
type delegatedTransport struct{}

// Include the same user on lifecycle, relay authorization and data requests.
// Never send a machine-only request if a context lost its user.
func (delegatedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	user, _ := req.Context().Value(actingUser{}).(string)
	if user == "" {
		return nil, errors.New("missing OwnSand acting user")
	}
	r := req.Clone(req.Context())
	r.Header.Set(sandrun.ActingUserHeader, user)
	return http.DefaultTransport.RoundTrip(r)
}

func New(origin string, tokens sandrun.TokenSource, log *slog.Logger) (*Client, error) {
	client, err := sdk.New(sdk.Options{BaseURL: origin, TokenSource: tokens.Token, Logger: log,
		Transport: sdk.TransportRelay, HTTPClient: &http.Client{Transport: delegatedTransport{}}})
	if err != nil {
		return nil, err
	}
	return &Client{sdk: client}, nil
}

// Request also reconstructs the exact lookup for an interrupted creation.
func Request(org, id, membership string, s *pb.SandboxSpec) (*os.CreateSandboxRequest, error) {
	r := &os.CreateSandboxRequest{OrganizationId: org, IdempotencyKey: id, LifetimeMembershipId: membership,
		Resources: &os.Resources{VcpuCount: s.VcpuCount, MemoryMib: s.MemoryMib, DiskGib: s.DiskGib},
		Source:    &os.SandboxSource{}, Network: &os.Network{Mode: os.NetworkMode_NETWORK_MODE_OUTBOUND},
		Priority: os.SandboxPriority(s.Priority), MaxQueueWait: s.MaxQueueWait, IdleTtl: s.IdleTtl, MaxTtl: s.MaxTtl, Labels: s.Labels}
	if r.Priority == os.SandboxPriority_SANDBOX_PRIORITY_UNSPECIFIED {
		r.Priority = os.SandboxPriority_SANDBOX_PRIORITY_NORMAL
	}
	if r.MaxQueueWait == nil {
		r.MaxQueueWait = durationpb.New(15 * time.Minute)
	}
	if r.IdleTtl == nil {
		r.IdleTtl = durationpb.New(24 * time.Hour)
	}
	if s.DeviceId != nil || s.Arch != nil {
		r.Placement = &os.Placement{DeviceId: s.DeviceId}
		if s.Arch != nil {
			if s.GetArch() != pb.Arch_ARCH_AMD64 && s.GetArch() != pb.Arch_ARCH_ARM64 {
				return nil, errors.New("invalid arch")
			}
			r.Placement.Arch = os.Arch(s.GetArch()).Enum()
		}
	}
	switch v := s.Source.(type) {
	case *pb.SandboxSpec_BaseImage:
		if v.BaseImage != s.GuestOs {
			return nil, errors.New("base_image must match guest_os")
		}
		r.Source.Source = &os.SandboxSource_BaseImage{BaseImage: os.BaseImage(v.BaseImage)}
	case *pb.SandboxSpec_OwnsandSnapshotId:
		r.Source.Source = &os.SandboxSource_SnapshotId{SnapshotId: v.OwnsandSnapshotId}
	case *pb.SandboxSpec_OwnsandTemplateId:
		r.Source.Source = &os.SandboxSource_TemplateId{TemplateId: v.OwnsandTemplateId}
	}
	return r, validate.CreateSandboxRequest(r)
}

func unary(ctx context.Context, user string) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithValue(ctx, actingUser{}, user), 30*time.Second)
}

func (c *Client) Create(ctx context.Context, user string, r *os.CreateSandboxRequest) (*run.DevSession, error) {
	ctx, cancel := unary(ctx, user)
	defer cancel()
	res, err := c.sdk.Sandboxes().Create(ctx, r)
	return view(res.GetSandbox(), r.OrganizationId, "", err)
}

func (c *Client) Lookup(ctx context.Context, user string, r *os.CreateSandboxRequest) (*run.DevSession, error) {
	ctx, cancel := unary(ctx, user)
	defer cancel()
	res, err := c.sdk.Sandboxes().GetByCreateRequest(ctx, r)
	if connect.CodeOf(err) == connect.CodeNotFound {
		return nil, nil
	}
	return view(res.GetSandbox(), r.OrganizationId, "", err)
}

func (c *Client) GetDevSession(ctx context.Context, user, org, id string) (*run.DevSession, error) {
	ctx, cancel := unary(ctx, user)
	defer cancel()
	res, err := c.sdk.Sandboxes().Get(ctx, &os.GetSandboxRequest{OrganizationId: org, SandboxId: id})
	return view(res.GetSandbox(), org, id, err)
}

func (c *Client) DeleteDevSession(ctx context.Context, user, org, id string) (*run.DevSession, error) {
	ctx, cancel := unary(ctx, user)
	defer cancel()
	res, err := c.sdk.Sandboxes().Delete(ctx, &os.DeleteSandboxRequest{OrganizationId: org, SandboxId: id})
	return view(res.GetSandbox(), org, id, err)
}

func (c *Client) PauseDevSession(ctx context.Context, user, org, id string) (*run.DevSession, error) {
	ctx, cancel := unary(ctx, user)
	defer cancel()
	res, err := c.sdk.Sandboxes().Pause(ctx, &os.PauseSandboxRequest{OrganizationId: org, SandboxId: id})
	return view(res.GetSandbox(), org, id, err)
}

func (c *Client) ResumeDevSession(ctx context.Context, user, org, id string) (*run.DevSession, error) {
	ctx, cancel := unary(ctx, user)
	defer cancel()
	res, err := c.sdk.Sandboxes().Resume(ctx, &os.ResumeSandboxRequest{OrganizationId: org, SandboxId: id})
	return view(res.GetSandbox(), org, id, err)
}

// Use the same state vocabulary as the existing session state machine.
func view(sb *os.Sandbox, org, id string, err error) (*run.DevSession, error) {
	if err != nil {
		return nil, err
	}
	if sb == nil || !uuidv7.Valid(sb.SandboxId) || sb.OrganizationId != org || id != "" && sb.SandboxId != id {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("invalid OwnSand sandbox response"))
	}
	d := &run.DevSession{DevSessionId: sb.SandboxId, OrganizationId: org, OwnsandDeviceId: sb.DeviceId, GuestOs: run.GuestOs(sb.GuestOs)}
	state := sb.State
	if state == os.SandboxState_SANDBOX_STATE_UNREACHABLE {
		d.DeviceState = run.DeviceState_DEVICE_STATE_OFFLINE
		state = sb.GetLastKnownState()
	}
	switch state {
	case os.SandboxState_SANDBOX_STATE_QUEUED:
		d.State = run.RequestState_REQUEST_STATE_QUEUED
	case os.SandboxState_SANDBOX_STATE_CREATING:
		d.State = run.RequestState_REQUEST_STATE_STARTING
	case os.SandboxState_SANDBOX_STATE_RUNNING:
		d.State = run.RequestState_REQUEST_STATE_RUNNING
	case os.SandboxState_SANDBOX_STATE_PAUSED:
		d.State = run.RequestState_REQUEST_STATE_PAUSED
	case os.SandboxState_SANDBOX_STATE_DELETING, os.SandboxState_SANDBOX_STATE_DELETED, os.SandboxState_SANDBOX_STATE_FAILED:
		d.State = run.RequestState_REQUEST_STATE_ENDED
		switch sb.GetEndReason() {
		case os.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED:
			d.EndReason = run.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED
		case os.SandboxEndReason_SANDBOX_END_REASON_QUEUE_EXPIRED:
			d.EndReason = run.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT
		case os.SandboxEndReason_SANDBOX_END_REASON_DEVICE_REMOVED, os.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE:
			d.EndReason = run.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST
		case os.SandboxEndReason_SANDBOX_END_REASON_RESTORE_FAILED:
			d.EndReason = run.RequestEndReason_REQUEST_END_REASON_RESTORE_FAILED
		}
	default:
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("unknown OwnSand sandbox state"))
	}
	return d, nil
}
