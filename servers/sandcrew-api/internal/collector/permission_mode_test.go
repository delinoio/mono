// SPDX-License-Identifier: FSL-1.1-ALv2

package collector

import (
	"testing"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sessions"
)

func TestUnrequestedModeReportPreservesPermissionMode(t *testing.T) {
	t.Parallel()
	c := new(Collector)
	tx := &sessions.Tx{Session: &sessions.Session{
		PermissionMode: pb.PermissionMode_PERMISSION_MODE_ASK,
		Runtime:        sessions.Runtime{FirstEvent: true},
	}}
	_, err := c.apply(t.Context(), tx, &pb.BridgeEvent{Event: &pb.BridgeEvent_ModeChanged{ModeChanged: &pb.ModeChanged{
		CurrentModeId:  "default",
		PermissionMode: pb.PermissionMode_PERMISSION_MODE_AUTO_APPROVE,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if tx.PermissionMode != pb.PermissionMode_PERMISSION_MODE_ASK || tx.Agent.GetCurrentModeId() != "default" {
		t.Fatalf("stored permission mode %s, agent mode %q", tx.PermissionMode, tx.Agent.GetCurrentModeId())
	}
}
