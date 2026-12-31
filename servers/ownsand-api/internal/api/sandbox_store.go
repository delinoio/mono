// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/durationpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/prototime"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
)

// sandboxRow is a stored sandbox with the state of its device.
type sandboxRow struct {
	WarmPoolID          string
	WarmUnclaimed       bool
	Managed             bool
	Priority            ownsandv1.SandboxPriority
	QueueDeadline       *time.Time
	ID, OrgID, DeviceID string
	AgentState          ownsandv1.SandboxState
	EndReason           ownsandv1.SandboxEndReason
	Epoch               string
	Counter             uint64
	DeletePending       bool
	DeleteEndReason     ownsandv1.SandboxEndReason
	DeleteActor         auth.Principal
	SourceBaseImage     ownsandv1.BaseImage
	SourceSnapshotID    string
	SourceTemplateID    string
	ResolvedSnapshotID  string
	VCPUCount           int32
	MemoryMiB, DiskGiB  int64
	GuestOS             ownsandv1.GuestOs
	HostOS              ownsandv1.HostOs
	Arch                ownsandv1.Arch
	NetworkMode         ownsandv1.NetworkMode
	Labels              map[string]string
	IdleTTL             time.Duration
	IdleDeadline        *time.Time
	// MaxTTL and MaxDeadline are nil for a sandbox without a maximum lifetime.
	MaxTTL         *time.Duration
	MaxDeadline    *time.Time
	RestorePath    ownsandv1.SandboxRestorePath
	MachineLineage string
	CreatedBy      auth.Principal
	CreateTime     time.Time
	EndTime        *time.Time
	DeviceState    ownsandv1.DeviceState
}

// sandboxSelect reads the columns of scanSandbox. Keep it short: with the
// default track_activity_query_size, pg_stat_activity shows only the first
// 1023 bytes of a statement, and operators and lock tests identify a blocked
// statement by the condition that follows this text.
const sandboxSelect = `SELECT s.sandbox_id::text, s.organization_id::text, s.device_id::text,agent_state,COALESCE(end_reason,0),
	revision_epoch,revision_counter,delete_pending,COALESCE(delete_end_reason,0),COALESCE(delete_actor_kind,0),COALESCE(delete_actor_id,''),delete_client_id,
	COALESCE(source_base_image,0),COALESCE(source_snapshot_id::text,''),COALESCE(source_template_id::text,''),COALESCE(resolved_snapshot_id::text,''),
	vcpu_count,memory_mib,disk_gib,guest_os,s.host_os,s.arch,network_mode,labels,
	COALESCE(idle_ttl_ns,idle_ttl_ms*1000000),COALESCE(max_ttl_ns,max_ttl_ms*1000000),idle_deadline,idle_deadline_ns_remainder,
	no_max_ttl,max_deadline,max_deadline_ns_remainder,restore_path,COALESCE(machine_lineage::text,''),
	created_by_kind,created_by_id,s.create_time,create_time_ns_remainder,end_time,COALESCE(d.state,3),managed,priority,queue_deadline,queue_deadline_ns_remainder,warm_pool_id::text,warm_unclaimed FROM sandboxes s LEFT JOIN devices d USING (device_id)`

// noMaxTTLPlaceholder is the maximum TTL that the NOT NULL columns max_ttl_ms
// and max_deadline of a sandbox without a maximum lifetime describe: 100 years
// of 365 days. This server never reads it. It is a workaround for the previous
// release, which cannot read NULL in these columns and can run on the same
// database after a rollback. Remove it together with the NOT NULL constraints
// when no release that ignores no_max_ttl can run (migration 0031).
const noMaxTTLPlaceholder = 100 * 365 * 24 * time.Hour

const sandboxPointLookup = sandboxSelect + " WHERE s.organization_id = $1 AND s.sandbox_id = $2"

func scanSandbox(row pgx.Row) (*sandboxRow, error) {
	var r sandboxRow
	var deviceID, poolID *string
	var queueRemainder int16
	var agentState, endReason, delReason, delKind, base, guest, host, arch, network, restore, createdKind, devState int16
	var counter int64
	var labels []byte
	var idleNs, maxNs int64
	var idleRemainder, maxRemainder, createdRemainder int16
	var noMaxTTL bool
	var maxDeadline time.Time
	if err := row.Scan(&r.ID, &r.OrgID, &deviceID, &agentState, &endReason, &r.Epoch, &counter, &r.DeletePending, &delReason, &delKind, &r.DeleteActor.ID, &r.DeleteActor.DelegatedClient,
		&base, &r.SourceSnapshotID, &r.SourceTemplateID, &r.ResolvedSnapshotID, &r.VCPUCount, &r.MemoryMiB, &r.DiskGiB, &guest, &host, &arch, &network, &labels,
		&idleNs, &maxNs, &r.IdleDeadline, &idleRemainder, &noMaxTTL, &maxDeadline, &maxRemainder, &restore, &r.MachineLineage,
		&createdKind, &r.CreatedBy.ID, &r.CreateTime, &createdRemainder, &r.EndTime, &devState, &r.Managed, &r.Priority, &r.QueueDeadline, &queueRemainder, &poolID, &r.WarmUnclaimed); err != nil {
		return nil, err
	}
	if poolID != nil {
		r.WarmPoolID = *poolID
	}
	if deviceID != nil {
		r.DeviceID = *deviceID
	}
	if r.QueueDeadline != nil {
		*r.QueueDeadline = r.QueueDeadline.Add(time.Duration(queueRemainder))
	}
	r.AgentState = ownsandv1.SandboxState(agentState)
	r.EndReason = ownsandv1.SandboxEndReason(endReason)
	r.Counter = uint64(counter)
	r.DeleteEndReason = ownsandv1.SandboxEndReason(delReason)
	r.DeleteActor.Kind = ownsandv1.PrincipalKind(delKind)
	r.SourceBaseImage = ownsandv1.BaseImage(base)
	r.GuestOS = ownsandv1.GuestOs(guest)
	r.HostOS = ownsandv1.HostOs(host)
	r.Arch = ownsandv1.Arch(arch)
	r.NetworkMode = ownsandv1.NetworkMode(network)
	r.IdleTTL = time.Duration(idleNs)
	if r.IdleDeadline != nil {
		*r.IdleDeadline = r.IdleDeadline.Add(time.Duration(idleRemainder))
	}
	// The maximum columns of a row without a maximum lifetime hold
	// placeholders for the previous release (see noMaxTTLPlaceholder).
	if !noMaxTTL {
		maxTTL := time.Duration(maxNs)
		maxDeadline = maxDeadline.Add(time.Duration(maxRemainder))
		r.MaxTTL, r.MaxDeadline = &maxTTL, &maxDeadline
	}
	r.CreateTime = r.CreateTime.Add(time.Duration(createdRemainder))
	r.RestorePath = ownsandv1.SandboxRestorePath(restore)
	r.CreatedBy.Kind = ownsandv1.PrincipalKind(createdKind)
	r.DeviceState = ownsandv1.DeviceState(devState)
	if len(labels) > 0 {
		if err := json.Unmarshal(labels, &r.Labels); err != nil {
			return nil, err
		}
	}
	return &r, nil
}

// loadSandbox reads one sandbox of the organization; lock adds FOR UPDATE
// OF the sandbox row.
func loadSandbox(ctx context.Context, q db.Querier, orgID, sandboxID string, lock bool) (*sandboxRow, error) {
	sql := sandboxPointLookup
	if lock {
		sql += " FOR UPDATE OF s"
	}
	r, err := scanSandbox(q.QueryRow(ctx, sql, orgID, sandboxID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNotFound("sandbox")
	}
	// Internal reconciliation and billing see both pools. Every caller
	// lookup, including a replay or a data path check, stays in its pool.
	if err == nil {
		if p, ok := auth.PrincipalFrom(ctx); ok && (p.IsUser() || p.IsAPIKey()) && (r.WarmUnclaimed || r.Managed != (p.ManagedClient != "")) {
			return nil, errNotFound("sandbox")
		}
	}
	return r, err
}

func isTerminal(state ownsandv1.SandboxState) bool {
	return state == ownsandv1.SandboxState_SANDBOX_STATE_DELETED || state == ownsandv1.SandboxState_SANDBOX_STATE_FAILED
}

// shownState returns the state that the API reports and, for an
// UNREACHABLE sandbox, its last known state. A pending delete shows as
// DELETING; a non-terminal sandbox on a device that is not online shows as
// UNREACHABLE.
func (r *sandboxRow) shownState() (ownsandv1.SandboxState, ownsandv1.SandboxState) {
	if isTerminal(r.AgentState) || r.AgentState == ownsandv1.SandboxState_SANDBOX_STATE_QUEUED {
		return r.AgentState, 0
	}
	state := r.AgentState
	if r.DeletePending {
		state = ownsandv1.SandboxState_SANDBOX_STATE_DELETING
	}
	if r.DeviceState != ownsandv1.DeviceState_DEVICE_STATE_ONLINE {
		return ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE, state
	}
	return state, 0
}

func (r *sandboxRow) proto() *ownsandv1.Sandbox {
	state, last := r.shownState()
	sb := &ownsandv1.Sandbox{
		SandboxId: r.ID, WarmPoolId: r.WarmPoolID,
		OrganizationId: r.OrgID,
		DeviceId:       r.DeviceID,
		State:          state,
		Priority:       r.Priority, QueueDeadline: prototime.TimestampPtr(r.QueueDeadline),
		SourceSnapshotId: r.ResolvedSnapshotID,
		Resources:        &ownsandv1.Resources{VcpuCount: r.VCPUCount, MemoryMib: r.MemoryMiB, DiskGib: r.DiskGiB},
		GuestOs:          r.GuestOS,
		HostOs:           r.HostOS,
		Arch:             r.Arch,
		Network:          &ownsandv1.Network{Mode: r.NetworkMode},
		Labels:           r.Labels,
		IdleTtl:          durationpb.New(r.IdleTTL),
		IdleDeadline:     prototime.TimestampPtr(r.IdleDeadline),
		MaxDeadline:      prototime.TimestampPtr(r.MaxDeadline),
		RestorePath:      r.RestorePath,
		CreatedBy:        r.CreatedBy.Proto(),
		CreateTime:       prototime.Timestamp(r.CreateTime),
		EndTime:          prototime.TimestampPtr(r.EndTime),
	}
	if r.MaxTTL != nil {
		sb.MaxTtl = durationpb.New(*r.MaxTTL)
	}
	if last != 0 {
		sb.LastKnownState = &last
	}
	if isTerminal(state) && r.EndReason != 0 {
		reason := r.EndReason
		sb.EndReason = &reason
	}
	switch {
	case r.SourceBaseImage != 0:
		sb.Source = &ownsandv1.SandboxSource{Source: &ownsandv1.SandboxSource_BaseImage{BaseImage: r.SourceBaseImage}}
	case r.SourceTemplateID != "":
		sb.Source = &ownsandv1.SandboxSource{Source: &ownsandv1.SandboxSource_TemplateId{TemplateId: r.SourceTemplateID}}
	case r.SourceSnapshotID != "":
		sb.Source = &ownsandv1.SandboxSource{Source: &ownsandv1.SandboxSource_SnapshotId{SnapshotId: r.SourceSnapshotID}}
	}
	return sb
}

// endSandboxTx moves one non-terminal sandbox to a terminal state, writes
// its SANDBOX_DELETED audit event and its revocation event.
func (s *Service) endSandboxTx(ctx context.Context, tx pgx.Tx, r *sandboxRow, state ownsandv1.SandboxState, reason ownsandv1.SandboxEndReason, actor auth.Principal) error {
	if isTerminal(r.AgentState) {
		return nil
	}
	now := s.now()
	if _, err := tx.Exec(ctx, `UPDATE sandboxes SET agent_state = $2, end_reason = $3, end_time = $4, delete_pending = false,
		billing_resume_command_id = NULL, caller_pause_command_id = NULL, resume_reservation_command_ids = '{}' WHERE sandbox_id = $1`,
		r.ID, int16(state), int16(reason), now); err != nil {
		return err
	}
	r.AgentState, r.EndReason, r.EndTime, r.DeletePending = state, reason, &now, false
	if err := s.writeAudit(ctx, tx, auditEvent{
		OrganizationID: r.OrgID, Action: ownsandv1.AuditAction_AUDIT_ACTION_SANDBOX_DELETED, Actor: actor, EndReason: reason,
		TargetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_SANDBOX, TargetID: r.ID,
	}); err != nil {
		return err
	}
	return events.Write(ctx, tx, events.Event{Kind: events.KindSandboxDeleted, OrganizationID: r.OrgID, SandboxID: r.ID})
}

// deleteActor returns the actor of a sandbox end: the caller of a pending
// delete, or SYSTEM.
func (r *sandboxRow) deleteActor() auth.Principal {
	if r.DeletePending && r.DeleteActor.Kind != 0 {
		return r.DeleteActor
	}
	return auth.SystemPrincipal
}

// sandboxWatch wakes RPCs that wait for a sandbox change.
type sandboxWatch struct {
	mu sync.Mutex
	m  map[string][]chan struct{}
}

// watch registers for the next change of the sandbox. The channel is closed
// by fire. The caller must call unregister when it stops waiting, whatever the
// reason; unregister is safe to call after fire and more than once.
func (w *sandboxWatch) watch(id string) (changed <-chan struct{}, unregister func()) {
	ch := make(chan struct{})
	w.mu.Lock()
	if w.m == nil {
		w.m = map[string][]chan struct{}{}
	}
	w.m[id] = append(w.m[id], ch)
	w.mu.Unlock()
	return ch, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		chans := w.m[id]
		for i, c := range chans {
			if c != ch {
				continue
			}
			// Copy so a concurrent fire that took the old slice is not affected.
			rest := make([]chan struct{}, 0, len(chans)-1)
			rest = append(rest, chans[:i]...)
			rest = append(rest, chans[i+1:]...)
			if len(rest) == 0 {
				delete(w.m, id)
			} else {
				w.m[id] = rest
			}
			return
		}
	}
}

// count reports the number of live registrations, for tests.
func (w *sandboxWatch) count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, chans := range w.m {
		n += len(chans)
	}
	return n
}

func (w *sandboxWatch) fire(id string) {
	w.mu.Lock()
	chans := w.m[id]
	delete(w.m, id)
	w.mu.Unlock()
	for _, ch := range chans {
		close(ch)
	}
}
