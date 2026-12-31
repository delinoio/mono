// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"time"

	"github.com/delinoio/mono/go/ownsand/validate"
	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// ClaimWarmSandbox persists the caller's lifetime before the control plane
// publishes the VM. A delayed command cannot reset a newer claim's clock.
func (m *Manager) ClaimWarmSandbox(cmd *pb.ClaimWarmSandboxCommand) (*pb.SandboxStateEntry, error) {
	if !cmd.GetCreateTime().IsValid() || validate.TTL(cmd.GetIdleTtl(), cmd.GetMaxTtl()) != nil {
		return nil, cmdErr(pb.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "invalid warm claim lifetime")
	}
	m.mu.Lock()
	sb, gate := m.sandboxes[cmd.SandboxId], m.gate
	m.mu.Unlock()
	if sb == nil {
		return nil, cmdErr(pb.ErrorCode_ERROR_CODE_NOT_FOUND, "unknown warm sandbox")
	}
	// The last heartbeat can predate a local pause or version revocation.
	if gate != nil {
		release, err := gate.BeginCreate()
		if err != nil {
			return nil, err
		}
		defer release()
	}
	sb.cmdMu.Lock()
	defer sb.cmdMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	rev := cmd.GetExpectedRevision()
	now := m.now()
	if rev.GetEpoch() != m.epoch || rev.GetCounter() != sb.rec.Revision || sb.rec.State != pb.SandboxState_SANDBOX_STATE_RUNNING ||
		sb.vm == nil || vmExited(sb.vm) || sb.runtimeStateUncertain || !m.canPublishPauseResumeLocked(sb, now) {
		return nil, cmdErr(pb.ErrorCode_ERROR_CODE_ABORTED, "warm sandbox is no longer ready")
	}
	next := sb.rec
	next.CreateTime = cmd.CreateTime.AsTime()
	next.IdleTTL = cmd.IdleTtl.AsDuration()
	next.IdleDeadline = next.CreateTime.Add(next.IdleTTL)
	next.MaxDeadline = time.Time{}
	if cmd.MaxTtl != nil {
		next.MaxDeadline = next.CreateTime.Add(cmd.MaxTtl.AsDuration())
	}
	if !now.Before(next.IdleDeadline) {
		return nil, cmdErr(pb.ErrorCode_ERROR_CODE_ABORTED, "warm claim already expired")
	}
	if err := m.commitLocked(&next, func(*Record) {}); err != nil {
		return nil, err
	}
	sb.rec = next
	return next.Entry(m.epoch), nil
}
