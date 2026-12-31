// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/prototime"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/scheduler"
)

type warmClaimKey struct{}

func (s *Service) supportsWarmClaim(device string) bool {
	conn := s.Hub.Live(device)
	return conn != nil && conn.Value(warmClaimKey{}) == true
}

// Serialize claims and drains without blocking agent updates. Holding the
// sandbox row lock across the round trip would stall the channel on an
// earlier update and prevent it from processing the claim result.
const tryWarmLock = "pg_try_advisory_xact_lock(hashtextextended('ownsand.warm:' || sandbox_id::text, 0))"

// claimWarm runs after the key lookup and before cold placement. The
// revision prevents a late reset after a rollback.
func (s *Service) claimWarm(ctx context.Context, tx pgx.Tx, m *pb.CreateSandboxRequest, p auth.Principal, req scheduler.Request, src *resolvedSource) (*sandboxRow, error) {
	var snapshot, template string
	if src != nil {
		snapshot, template = src.snapshotID, src.templateID
	}
	var candidates []string
	for _, conn := range s.Hub.All() {
		if conn.OrganizationID != m.OrganizationId || conn.Value(warmClaimKey{}) != true || s.Hub.Live(conn.DeviceID) != conn {
			continue
		}
		reading, _ := conn.Value(placementKey{}).(placementReading)
		if !reading.paused {
			candidates = append(candidates, conn.DeviceID)
		}
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	var id, device, epoch string
	var revision int64
	// Try locks after sorting so the first available candidate ends the scan.
	err := tx.QueryRow(ctx, `SELECT * FROM (
 SELECT s.sandbox_id::text,s.device_id::text,s.revision_epoch,s.revision_counter
 FROM sandboxes s JOIN devices d USING(device_id) JOIN warm_pools p ON p.warm_pool_id=s.warm_pool_id
 WHERE s.organization_id=$1 AND s.warm_unclaimed AND s.agent_state=2 AND NOT s.delete_pending
 AND p.deleted_at IS NULL AND d.state=1 AND NOT (`+versionRevokedQuery()+`)
 AND d.update_state NOT IN ($2,$3) AND (d.update_state<>$4 OR d.pending_idle_since IS NULL OR d.pending_idle_since>=$5)
 AND s.vcpu_count=$6 AND s.memory_mib=$7 AND s.disk_gib=$8 AND s.network_mode=$9
 AND COALESCE(s.source_base_image,0)=$10 AND s.resolved_snapshot_id IS NOT DISTINCT FROM NULLIF($11,'')::uuid
 AND ($12='' OR s.device_id=NULLIF($12,'')::uuid) AND ($13::smallint=0 OR s.host_os=$13) AND ($14::smallint=0 OR s.arch=$14)
 AND s.device_id::text=ANY($15) AND NOT s.paused_by_billing AND s.billing_resume_command_id IS NULL
 ORDER BY s.sandbox_id FOR SHARE OF p SKIP LOCKED
 ) candidates WHERE `+tryWarmLock+` LIMIT 1`,
		m.OrganizationId, int16(pb.AgentUpdateState_AGENT_UPDATE_STATE_INSTALLING), int16(pb.AgentUpdateState_AGENT_UPDATE_STATE_REVOKED_PENDING_IDLE),
		int16(pb.AgentUpdateState_AGENT_UPDATE_STATE_PENDING_IDLE), s.now().Add(-scheduler.MaxPendingIdle),
		req.VCPUCount, req.MemoryMiB, req.DiskGiB, int16(req.NetworkMode), int16(req.BaseImage), snapshot, req.DeviceID, int16(req.HostOS), int16(req.Arch), candidates).Scan(&id, &device, &epoch, &revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	conn := s.Hub.Live(device)
	if conn == nil || conn.Value(warmClaimKey{}) != true {
		return nil, errUnavailable("warm sandbox agent is unavailable")
	}
	if reading, _ := conn.Value(placementKey{}).(placementReading); reading.paused {
		return nil, errUnavailable("the device paused new work")
	}
	now := s.now()
	cmd := &pb.AgentCommand{CommandId: newID(), Command: &pb.AgentCommand_ClaimWarmSandbox{ClaimWarmSandbox: &pb.ClaimWarmSandboxCommand{
		SandboxId: id, ExpectedRevision: &pb.SandboxRevision{Epoch: epoch, Counter: uint64(revision)}, CreateTime: prototime.Timestamp(now), IdleTtl: m.IdleTtl, MaxTtl: m.MaxTtl,
	}}}
	wait := s.Hub.Commands.Register(cmd.CommandId)
	defer s.Hub.Commands.Cancel(cmd.CommandId)
	ack, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := s.sendCommand(ack, conn, commandInfo{kind: cmdClaimWarmSandbox, orgID: m.OrganizationId, sandboxID: id}, cmd); err != nil {
		return nil, errUnavailable("could not send warm claim")
	}
	defer s.commands.remove(cmd.CommandId)
	idle := m.IdleTtl.AsDuration()
	var entry *pb.SandboxStateEntry
	select {
	case res := <-wait:
		if res.GetError() == nil {
			entry = res.GetSandbox().GetSandbox()
		}
	case <-ack.Done():
	case <-conn.Context().Done():
	}
	rev := entry.GetRevision()
	if entry.GetSandboxId() != id || entry.GetState() != pb.SandboxState_SANDBOX_STATE_RUNNING ||
		rev.GetEpoch() != epoch || rev.GetCounter() <= uint64(revision) || !entry.GetIdleDeadline().AsTime().Equal(now.Add(idle)) ||
		s.Hub.Live(device) != conn || !s.now().Before(now.Add(idle)) {
		return nil, errUnavailable("the agent did not confirm the running warm sandbox")
	}
	if err := s.checkBilling(ctx, tx, m.OrganizationId, restrictWhenBlocked); err != nil {
		return nil, err
	}
	labels, err := json.Marshal(nonNil(m.Labels))
	if err != nil {
		return nil, err
	}
	maxTTL := noMaxTTLPlaceholder
	var maxNS *int64
	if m.MaxTtl != nil {
		maxTTL = m.MaxTtl.AsDuration()
		ns := maxTTL.Nanoseconds()
		maxNS = &ns
	}
	created, cns := db.SplitTimestamp(now)
	idleTime, ins := db.SplitTimestamp(now.Add(idle))
	maximum, mns := db.SplitTimestamp(now.Add(maxTTL))
	priority := m.Priority
	if priority == pb.SandboxPriority_SANDBOX_PRIORITY_UNSPECIFIED {
		priority = pb.SandboxPriority_SANDBOX_PRIORITY_NORMAL
	}
	// The channel may already have applied the confirmed revision. Never
	// overwrite a newer update or publish a VM that stopped while we waited.
	tag, err := tx.Exec(ctx, `UPDATE sandboxes SET warm_unclaimed=false,created_by_kind=$2,created_by_id=$3,labels=$4,
 priority=$5,idle_ttl_ms=$6,idle_ttl_ns=$7,max_ttl_ms=$8,max_ttl_ns=$9,no_max_ttl=$10,
 create_time=$11,create_time_ns_remainder=$12,idle_deadline=$13,idle_deadline_ns_remainder=$14,
 idle_deadline_precision_write=NOT idle_deadline_precision_write,max_deadline=$15,max_deadline_ns_remainder=$16,
 source_snapshot_id=NULLIF($17,'')::uuid,source_template_id=NULLIF($18,'')::uuid,revision_counter=$19
 WHERE sandbox_id=$1 AND warm_unclaimed AND agent_state=2 AND NOT delete_pending
 AND NOT paused_by_billing AND billing_resume_command_id IS NULL
 AND revision_epoch=$20 AND revision_counter <= $19`, id, int16(p.Kind), p.ID, string(labels), int16(priority), idle.Milliseconds(), idle.Nanoseconds(), maxTTL.Milliseconds(), maxNS, m.MaxTtl == nil,
		created, cns, idleTime, ins, maximum, mns, m.Source.GetSnapshotId(), template, rev.Counter, epoch)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, errUnavailable("the warm sandbox is no longer ready")
	}
	return loadSandbox(ctx, tx, m.OrganizationId, id, false)
}
