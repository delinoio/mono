// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestWarmClaimLifetime(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sb := e.create(time.Minute, 2*time.Minute)
	e.clk.Advance(30 * time.Second)
	start := e.clk.Now()
	cmd := &pb.ClaimWarmSandboxCommand{SandboxId: sb.SandboxId, ExpectedRevision: sb.Revision, CreateTime: timestamppb.New(start), IdleTtl: durationpb.New(3 * time.Minute)}
	result, err := e.m.ClaimWarmSandbox(cmd)
	if err != nil || result.Revision.Counter <= sb.Revision.Counter || !result.IdleDeadline.AsTime().Equal(start.Add(3*time.Minute)) {
		t.Fatal(result, err)
	}
	if _, err := e.m.ClaimWarmSandbox(cmd); err == nil {
		t.Fatal("accepted stale reset")
	}
	e.clk.Advance(2 * time.Minute)
	e.m.Tick(t.Context(), false)
	if state, _ := e.m.State(sb.SandboxId); state != pb.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatal(state)
	}
	e.clk.Advance(time.Minute)
	e.m.Tick(t.Context(), false)
	waitState(t, e.m, sb.SandboxId, pb.SandboxState_SANDBOX_STATE_DELETED)
	if reason := endReason(e.m, sb.SandboxId); reason != pb.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatal(reason)
	}
}
