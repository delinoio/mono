// SPDX-License-Identifier: Apache-2.0

package sandapi

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/go/ownsand/validate"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

func Enum[T ~int32](values map[string]int32, prefix, name string) T {
	return T(values[prefix+strings.ToUpper(strings.ReplaceAll(name, "-", "_"))])
}

func CrewVendor(name string) pb.AgentVendor {
	return Enum[pb.AgentVendor](pb.AgentVendor_value, "AGENT_VENDOR_", name)
}

type SandboxSpec struct {
	OS           string `json:"guest_os" jsonschema:"linux, macos or windows"`
	Image        string `json:"base_image,omitempty" jsonschema:"defaults to guest_os when no snapshot or template is selected"`
	Snapshot     string `json:"ownsand_snapshot_id,omitempty"`
	Template     string `json:"ownsand_template_id,omitempty"`
	VCPU         int64  `json:"vcpu_count"`
	Memory       int64  `json:"memory_mib"`
	Disk         int64  `json:"disk_gib"`
	Workspace    string `json:"workspace_path,omitempty"`
	Priority     string `json:"priority,omitempty" jsonschema:"low, normal or high"`
	MaxQueueWait string `json:"max_queue_wait,omitempty" jsonschema:"positive duration up to 24h"`
}

func (s SandboxSpec) build() (*pb.SandboxSpec, error) {
	os := Enum[pb.GuestOs](pb.GuestOs_value, "GUEST_OS_", s.OS)
	if os == 0 || s.VCPU < 1 || s.VCPU > 1<<31-1 || s.Memory < 1 || s.Disk < 1 {
		return nil, errors.New("provide --os linux|macos|windows and positive --vcpu, --memory and --disk")
	}
	if s.Workspace != "" {
		if err := validate.GuestPath(s.Workspace); err != nil {
			return nil, err
		}
	}
	spec := &pb.SandboxSpec{GuestOs: os, VcpuCount: int32(s.VCPU), MemoryMib: s.Memory, DiskGib: s.Disk, WorkspacePath: s.Workspace}
	switch {
	case s.Snapshot != "" && s.Template == "" && s.Image == "":
		spec.Source = &pb.SandboxSpec_OwnsandSnapshotId{OwnsandSnapshotId: s.Snapshot}
	case s.Template != "" && s.Snapshot == "" && s.Image == "":
		spec.Source = &pb.SandboxSpec_OwnsandTemplateId{OwnsandTemplateId: s.Template}
	case s.Template == "" && s.Snapshot == "" && (s.Image == "" || s.Image == s.OS):
		spec.Source = &pb.SandboxSpec_BaseImage{BaseImage: os}
	default:
		return nil, errors.New("select one matching base image, snapshot or template")
	}
	if s.Priority != "" {
		spec.Priority = Enum[pb.SandboxPriority](pb.SandboxPriority_value, "SANDBOX_PRIORITY_", s.Priority)
		if spec.Priority == 0 {
			return nil, errors.New("priority must be low, normal or high")
		}
	}
	if s.MaxQueueWait != "" {
		d, err := time.ParseDuration(s.MaxQueueWait)
		if err != nil || d <= 0 || d > 24*time.Hour {
			return nil, errors.New("max queue wait must be positive and at most 24h")
		}
		spec.MaxQueueWait = durationpb.New(d)
	}
	return spec, nil
}

type Session struct {
	Vendor     string       `json:"vendor" jsonschema:"claude-code or openai-codex"`
	Spec       *SandboxSpec `json:"sandbox_spec,omitempty"`
	Existing   string       `json:"existing_sandbox_id,omitempty"`
	Profile    string       `json:"runner_profile_id,omitempty"`
	Workspace  string       `json:"workspace_path,omitempty" jsonschema:"only for attachment"`
	Message    string       `json:"first_message,omitempty"`
	Permission string       `json:"permission_mode,omitempty" jsonschema:"auto-approve, ask or read-only"`
	Secrets    []string     `json:"session_secret_ids,omitempty"`
	Schema     string       `json:"output_schema_json,omitempty"`
	Fallback   []string     `json:"fallback_vendors,omitempty"`
	Label      string       `json:"label,omitempty"`
	RequestID  string       `json:"client_request_id,omitempty"`
}

func (s Session) Request(org string) (*pb.CreateSessionRequest, error) {
	m := &pb.CreateSessionRequest{OrganizationId: org, RunnerProfileId: s.Profile, ExistingSandboxId: s.Existing, WorkspacePath: s.Workspace, FirstMessage: s.Message, Vendor: CrewVendor(s.Vendor), Label: s.Label, OutputSchemaJson: s.Schema, SessionSecretIds: s.Secrets}
	if m.Vendor == 0 {
		return nil, errors.New("vendor must be claude-code or openai-codex")
	}
	var err error
	switch {
	case s.Spec != nil && s.Profile == "" && s.Existing == "" && s.Workspace == "":
		m.SandboxSpec, err = s.Spec.build()
	case s.Profile != "" && s.Existing == "" && s.Spec == nil && s.Workspace == "":
	case s.Existing != "" && s.Profile == "" && s.Spec == nil:
		if s.Workspace != "" {
			err = validate.GuestPath(s.Workspace)
		}
	default:
		return nil, errors.New("select exactly one sandbox spec, existing sandbox or profile, with a top-level workspace only for attachment")
	}
	if err != nil {
		return nil, err
	}
	if s.Permission != "" {
		m.PermissionMode = Enum[pb.PermissionMode](pb.PermissionMode_value, "PERMISSION_MODE_", s.Permission)
		if m.PermissionMode == 0 {
			return nil, errors.New("invalid permission mode")
		}
	}
	if m.PermissionMode == pb.PermissionMode_PERMISSION_MODE_READ_ONLY && len(s.Secrets) > 0 {
		return nil, errors.New("read-only sessions cannot use secrets")
	}
	for _, id := range s.Secrets {
		if id == "" {
			return nil, errors.New("empty secret ID")
		}
	}
	if s.Schema != "" {
		var object map[string]json.RawMessage
		if len(s.Schema) > 64<<10 || json.Unmarshal([]byte(s.Schema), &object) != nil || object == nil {
			return nil, errors.New("output schema must be a JSON object of at most 64 KiB")
		}
	}
	seen := map[pb.AgentVendor]bool{m.Vendor: true}
	for _, name := range s.Fallback {
		v := CrewVendor(name)
		if v == 0 || seen[v] {
			return nil, errors.New("invalid or duplicate fallback vendor")
		}
		seen[v] = true
		m.FallbackVendors = append(m.FallbackVendors, v)
	}
	m.ClientRequestId, err = RequestID(s.RequestID)
	return m, err
}
