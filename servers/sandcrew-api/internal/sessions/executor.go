// SPDX-License-Identifier: FSL-1.1-ALv2

package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/delinoio/mono/go/ownsand/validate"
	"github.com/delinoio/mono/go/uuidv7"
	os "github.com/delinoio/mono/protos/delino/ownsand/v1"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	run "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/ownsand"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
)

const (
	legacy = pb.ExecutorKind_EXECUTOR_KIND_SANDRUN
	direct = pb.ExecutorKind_EXECUTOR_KIND_OWNSAND_DIRECT
	attach = pb.ExecutorKind_EXECUTOR_KIND_OWNSAND_ATTACH
)

// Executor normalizes lifecycle and stream events to the existing dev session
// protocol. The bridge sees whole files independent of transport chunking.
type Executor interface {
	GetDevSession(context.Context, string, string, string) (*run.DevSession, error)
	DeleteDevSession(context.Context, string, string, string) (*run.DevSession, error)
	PauseDevSession(context.Context, string, string, string) (*run.DevSession, error)
	ResumeDevSession(context.Context, string, string, string) (*run.DevSession, error)
	ExecDevSession(context.Context, string, *run.ExecDevSessionRequest) (sandrun.ExecStream, error)
	AttachDevSessionExec(context.Context, string, *run.AttachDevSessionExecRequest) (sandrun.ExecStream, error)
	ReadFile(context.Context, sandrun.Dev, string, int64, func([]byte) error) error
	WriteFile(context.Context, sandrun.Dev, string, []byte, uint32) error
}

type runner struct{ sandrun.API }

func (r runner) ReadFile(ctx context.Context, d sandrun.Dev, path string, offset int64, chunk func([]byte) error) error {
	return sandrun.ReadFile(ctx, r.API, d, path, offset, chunk)
}
func (r runner) WriteFile(ctx context.Context, d sandrun.Dev, path string, data []byte, mode uint32) error {
	return sandrun.WriteFile(ctx, r.API, d, path, data, mode)
}
func (s *Service) Executor(cur *Session) Executor { return s.executor(cur.ExecutorKind) }
func (s *Service) executor(kind pb.ExecutorKind) Executor {
	if kind == direct || kind == attach {
		return s.OwnSand
	}
	return runner{s.SandRun}
}

func (r *creationRequest) kind() pb.ExecutorKind {
	if r.ExistingSandboxID != "" {
		return attach
	}
	if len(r.SandboxSpecJSON) > 0 {
		return direct
	}
	return legacy
}

func (c *Creation) validateOptions() error {
	n := 0
	for _, set := range []bool{c.RunnerProfileID != "", c.SandboxSpec != nil, c.ExistingSandboxID != ""} {
		if set {
			n++
		}
	}
	if n != 1 {
		return invalid("Specify exactly one of runner_profile_id, sandbox_spec or existing_sandbox_id.")
	}
	if c.ExistingSandboxID != "" {
		if !uuidv7.Valid(c.ExistingSandboxID) {
			return invalid("invalid existing_sandbox_id")
		}
		c.ExistingSandboxID = strings.ToLower(c.ExistingSandboxID)
	} else if c.WorkspacePath != "" {
		return invalid("workspace_path requires existing_sandbox_id")
	}
	if c.OutputSchemaJSON != "" {
		var object map[string]json.RawMessage
		if len(c.OutputSchemaJSON) > 64<<10 || json.Unmarshal([]byte(c.OutputSchemaJSON), &object) != nil || object == nil {
			return invalid("output_schema_json must be a JSON object of at most 64 KiB")
		}
	}
	seen := map[pb.AgentVendor]bool{c.Vendor: true}
	for _, v := range c.FallbackVendors {
		if seen[v] || v != pb.AgentVendor_AGENT_VENDOR_CLAUDE_CODE && v != pb.AgentVendor_AGENT_VENDOR_OPENAI_CODEX {
			return invalid("invalid fallback_vendors")
		}
		seen[v] = true
	}
	return nil
}

func (r *creationRequest) firstPrompt(text, id string, restart bool) (string, []byte, error) {
	if text != "" && r.OutputSchemaJSON != "" {
		text = "Respond with a JSON value matching this JSON Schema:\n" + r.OutputSchemaJSON + "\n\n" + text
	}
	previous := ""
	if restart {
		previous = stateDir(r.kind(), id) + "/previous-session.md"
	}
	return encodePrompt(text, previous)
}

func (s *Service) prepareExecutor(ctx context.Context, c *Creation, r *creationRequest, id string) error {
	if c.SandboxSpec != nil {
		data, err := protojson.Marshal(c.SandboxSpec)
		if err != nil {
			return invalid("invalid sandbox_spec")
		}
		r.SandboxSpecJSON = data
	}
	// The release before executor-aware readers cannot scan nullable IDs.
	// Remove this gate once every rollback target supports OwnSand rows.
	// Idempotent reads and recovery of prior intents bypass preparation.
	if r.kind() != legacy && !s.EnableOwnSandSessions {
		return precondition("OwnSand session creation is not enabled.")
	}
	switch r.kind() {
	case legacy:
		return s.checkProfile(ctx, c, r)
	case direct:
		spec := new(pb.SandboxSpec)
		if err := protojson.Unmarshal(r.SandboxSpecJSON, spec); err != nil {
			return err
		}
		if _, err := ownsand.Request(c.OrganizationID, id, c.MembershipID, spec); err != nil {
			return invalid("invalid sandbox_spec: " + err.Error())
		}
		r.GuestOS, r.WorkspacePath = spec.GuestOs, spec.WorkspacePath
	case attach:
		dev, err := s.OwnSand.GetDevSession(ctx, c.UserID, c.OrganizationID, r.ExistingSandboxID)
		if err != nil {
			return ownError(err)
		}
		if !running(dev) {
			return precondition("The existing sandbox must be running.")
		}
		r.GuestOS = pb.GuestOs(dev.GuestOs)
	}
	switch r.GuestOS {
	case pb.GuestOs_GUEST_OS_LINUX, pb.GuestOs_GUEST_OS_MACOS:
		if r.WorkspacePath == "" {
			r.WorkspacePath = "/workspace"
		}
		if !strings.HasPrefix(r.WorkspacePath, "/") {
			return invalid("invalid workspace_path")
		}
	case pb.GuestOs_GUEST_OS_WINDOWS:
		if r.WorkspacePath == "" {
			r.WorkspacePath = `C:\workspace`
		}
		if strings.HasPrefix(r.WorkspacePath, "/") && !strings.HasPrefix(r.WorkspacePath, "//") {
			return invalid("invalid workspace_path")
		}
	default:
		return invalid("invalid guest_os")
	}
	if validate.GuestPath(r.WorkspacePath) != nil || !ValidText(r.WorkspacePath, 4096) {
		return invalid("invalid workspace_path")
	}
	return nil
}

func running(d *run.DevSession) bool {
	return d.State == run.RequestState_REQUEST_STATE_RUNNING && d.DeviceState != run.DeviceState_DEVICE_STATE_OFFLINE
}

func ownError(err error) error {
	switch connect.CodeOf(err) {
	case connect.CodeInvalidArgument, connect.CodeNotFound, connect.CodePermissionDenied, connect.CodeFailedPrecondition, connect.CodeResourceExhausted:
		return connect.NewError(connect.CodeOf(err), errors.New("OwnSand rejected the sandbox request"))
	}
	return unavailable("OwnSand is unavailable. Try again in a moment.")
}

func (i *intent) sandboxRequest() (*os.CreateSandboxRequest, error) {
	spec := new(pb.SandboxSpec)
	if err := protojson.Unmarshal(i.Request.SandboxSpecJSON, spec); err != nil {
		return nil, err
	}
	return ownsand.Request(i.OrganizationID, i.SessionID, i.Request.MembershipID, spec)
}

func (s *Service) createExecutor(ctx context.Context, i *intent) (*run.DevSession, error) {
	switch i.Request.kind() {
	case direct:
		req, err := i.sandboxRequest()
		if err != nil {
			return nil, err
		}
		return s.OwnSand.Create(ctx, i.UserID, req)
	case attach:
		// Recheck after acquiring the intent lock. No allocation needs recovery.
		dev, err := s.OwnSand.GetDevSession(ctx, i.UserID, i.OrganizationID, i.Request.ExistingSandboxID)
		if err != nil {
			return nil, err
		}
		if !running(dev) || pb.GuestOs(dev.GuestOs) != i.Request.GuestOS {
			return nil, precondition("The existing sandbox must be running.")
		}
		return dev, nil
	default:
		return s.SandRun.CreateDevSession(ctx, i.UserID, &run.CreateDevSessionRequest{OrganizationId: i.OrganizationID, RunnerProfileId: i.Request.RunnerProfileID, Label: devLabel(i.SessionID), ClientRequestId: i.SessionID})
	}
}

func (s *Service) findSandbox(ctx context.Context, i *intent) (*run.DevSession, error) {
	req, err := i.sandboxRequest()
	if err != nil {
		return nil, err
	}
	return s.OwnSand.Lookup(ctx, i.UserID, req)
}
