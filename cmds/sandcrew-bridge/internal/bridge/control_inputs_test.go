// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"crypto/ed25519"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/delinoio/mono/go/uuidv7"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

func TestApprovalInputsRequireControlPlaneSignature(t *testing.T) {
	h := newHarness(t, askMode)
	h.run()
	idle := h.waitIdle()
	h.write(prompt("permission"))
	request := h.waitKind(idle, "permission_request")
	waiting := h.waitState(request, pb.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION)
	requestID := h.events()[request].GetPermissionRequest().GetPermissionRequestId()
	answer := func(option string) *pb.BridgeInput {
		return &pb.BridgeInput{Input: &pb.BridgeInput_PermissionAnswer{PermissionAnswer: &pb.PermissionAnswerInput{
			PermissionRequestId: requestID, OptionId: option,
		}}}
	}
	const auto = pb.PermissionMode_PERMISSION_MODE_AUTO_APPROVE
	_, previousKey, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	var untrusted []string
	for _, input := range []*pb.BridgeInput{permissionInput(auto), answer("once")} {
		id, err := uuidv7.NewString()
		if err != nil {
			t.Fatal(err)
		}
		input.InputId = id
		data, err := protojson.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		h.writeRaw(id+".json", data)
		h.writeRaw(id+"."+pb.BridgeControlSignature(previousKey, data)+".json", data)
		untrusted = append(untrusted, id)
	}
	answerID := h.write(answer("reject"))
	accepted := h.waitAccepted(waiting, answerID)
	response := h.waitKind(accepted, "permission_response")
	if got := h.events()[response].GetPermissionResponse(); got.GetAutoApproved() || got.GetOptionId() != "reject" || got.GetPermissionRequestId() != requestID {
		t.Fatalf("authorized answer produced %v", got)
	}
	end := h.waitKind(response, "turn_ended")
	modeID := h.write(permissionInput(auto))
	modeAccepted := h.waitAccepted(end, modeID)
	h.waitFor(modeAccepted, "the authorized permission-mode change", func(event *pb.BridgeEvent) bool {
		mode := event.GetModeChanged()
		return mode.GetPermissionMode() == auto && mode.GetPermissionInputId() == modeID
	})
	for _, ev := range h.events()[waiting:accepted] {
		if ev.GetPermissionResponse() != nil || ev.GetModeChanged() != nil {
			t.Fatalf("untrusted control input affected approvals: %v", ev)
		}
		for _, id := range untrusted {
			if ev.GetInputAccepted().GetInputId() == id || ev.GetInputRejected().GetInputId() == id {
				t.Fatalf("untrusted control input settled %s", id)
			}
		}
	}
}

func TestStartConfigurationMustMatchControlPlane(t *testing.T) {
	h := newHarness(t, askMode)
	path := filepath.Join(h.stateDir, StartFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var start pb.BridgeStartConfig
	if err := protojson.Unmarshal(data, &start); err != nil {
		t.Fatal(err)
	}
	start.PermissionMode = pb.PermissionMode_PERMISSION_MODE_AUTO_APPROVE
	data, err = protojson.Marshal(&start)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := Run(t.Context(), h.cfg); code != ExitStartFailed || len(h.launches) != 0 {
		t.Fatalf("workspace start configuration changed policy, exit %d, launches %d", code, len(h.launches))
	}
}
