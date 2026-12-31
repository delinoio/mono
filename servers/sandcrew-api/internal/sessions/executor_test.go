// SPDX-License-Identifier: FSL-1.1-ALv2

package sessions

import (
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/durationpb"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
)

func TestCreationOptions(t *testing.T) {
	t.Parallel()
	id := dbtest.ID(t)
	const a, b = pb.AgentVendor_AGENT_VENDOR_CLAUDE_CODE, pb.AgentVendor_AGENT_VENDOR_OPENAI_CODEX
	spec := &pb.SandboxSpec{GuestOs: pb.GuestOs_GUEST_OS_LINUX}
	for _, c := range []Creation{
		{}, {RunnerProfileID: id, SandboxSpec: spec}, {RunnerProfileID: id, ExistingSandboxID: id}, {SandboxSpec: spec, ExistingSandboxID: id},
		{ExistingSandboxID: "bad"}, {SandboxSpec: spec, WorkspacePath: "/w"},
		{RunnerProfileID: id, OutputSchemaJSON: "null"}, {RunnerProfileID: id, OutputSchemaJSON: "[]"},
		{RunnerProfileID: id, OutputSchemaJSON: "{"}, {RunnerProfileID: id, OutputSchemaJSON: "{}" + strings.Repeat(" ", (64<<10)-1)},
		{RunnerProfileID: id, FallbackVendors: []pb.AgentVendor{a}}, {RunnerProfileID: id, FallbackVendors: []pb.AgentVendor{b, b}},
		{RunnerProfileID: id, FallbackVendors: []pb.AgentVendor{0}}, {RunnerProfileID: id, FallbackVendors: []pb.AgentVendor{55}},
		{ExistingSandboxID: id, PermissionMode: pb.PermissionMode_PERMISSION_MODE_READ_ONLY, SecretIDs: []string{id}, OutputSchemaJSON: "{}"},
	} {
		c.ClientRequestID, c.Vendor = id, a
		if err := c.validate(); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("invalid options accepted (%v)", err)
		}
	}
	for _, c := range []Creation{{RunnerProfileID: id}, {ExistingSandboxID: id}, {SandboxSpec: spec}} {
		c.ClientRequestID, c.Vendor = id, a
		c.OutputSchemaJSON = "{}" + strings.Repeat(" ", (64<<10)-2)
		c.FallbackVendors = []pb.AgentVendor{b}
		if err := c.validate(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOwnSandRestartPromptSizeIncludesTranscriptPath(t *testing.T) {
	t.Parallel()
	id := dbtest.ID(t)
	previousPath := ".sandcrew-" + id + "/previous-session.md"
	for _, tc := range []struct {
		name    string
		request creationRequest
	}{
		{name: "direct", request: creationRequest{SandboxSpecJSON: []byte("{}")}},
		{name: "attached", request: creationRequest{ExistingSandboxID: id}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, sample, err := tc.request.firstPrompt("x", id, true)
			if err != nil {
				t.Fatal(err)
			}
			text := strings.Repeat("x", MaxInputBytes-len(sample)+1)
			inputID, raw, err := tc.request.firstPrompt(text, id, true)
			if err != nil || len(raw) != MaxInputBytes {
				t.Fatalf("encoded %d bytes at the limit, error %v", len(raw), err)
			}
			var input pb.BridgeInput
			if err := protojson.Unmarshal(raw, &input); err != nil {
				t.Fatal(err)
			}
			prompt := input.GetPrompt()
			if input.GetInputId() != inputID || prompt.GetAttachmentPath() != previousPath ||
				!strings.Contains(prompt.GetText(), previousPath) || !strings.HasSuffix(prompt.GetText(), text) {
				t.Fatal("the inbox envelope does not identify the restart prompt and its transcript")
			}
			if _, _, err := tc.request.firstPrompt(text+"x", id, true); err != errPromptSize {
				t.Fatalf("oversized prompt error = %v, want %v", err, errPromptSize)
			}
		})
	}
}

func TestSandboxValidation(t *testing.T) {
	t.Parallel()
	id := dbtest.ID(t)
	for _, change := range []func(*pb.SandboxSpec){
		func(s *pb.SandboxSpec) { s.Source = nil },
		func(s *pb.SandboxSpec) { s.Source = &pb.SandboxSpec_BaseImage{BaseImage: pb.GuestOs_GUEST_OS_MACOS} },
		func(s *pb.SandboxSpec) { s.DeviceId = new(string) },
		func(s *pb.SandboxSpec) { s.Arch = pb.Arch(100).Enum() },
		func(s *pb.SandboxSpec) { s.Priority = pb.SandboxPriority(99) },
		func(s *pb.SandboxSpec) { s.MaxQueueWait = durationpb.New(24*time.Hour + 1) },
		func(s *pb.SandboxSpec) { s.IdleTtl = durationpb.New(-1) },
		func(s *pb.SandboxSpec) { s.WorkspacePath = "relative" },
		func(s *pb.SandboxSpec) { s.MemoryMib = 0 },
	} {
		spec := &pb.SandboxSpec{Source: &pb.SandboxSpec_OwnsandSnapshotId{OwnsandSnapshotId: id}, GuestOs: pb.GuestOs_GUEST_OS_LINUX, VcpuCount: 2, MemoryMib: 2048, DiskGib: 20}
		change(spec)
		if err := (&Service{EnableOwnSandSessions: true}).prepareExecutor(t.Context(), &Creation{OrganizationID: id, SandboxSpec: spec}, new(creationRequest), id); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("invalid spec accepted: %v", spec)
		}
	}
}
