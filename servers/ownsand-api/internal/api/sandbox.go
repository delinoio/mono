// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/validate"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/internal/prototime"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/authz"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/scheduler"
)

// SandboxHandler serves SandboxService.
type SandboxHandler struct{ *Service }

var _ ownsandv1connect.SandboxServiceHandler = SandboxHandler{}

// idempotencyLifetime is how long a create idempotency key is kept.
const idempotencyLifetime = 24 * time.Hour

// guestOfBaseImage maps a base image to its guest OS.
func guestOfBaseImage(b ownsandv1.BaseImage) ownsandv1.GuestOs {
	switch b {
	case ownsandv1.BaseImage_BASE_IMAGE_LINUX:
		return ownsandv1.GuestOs_GUEST_OS_LINUX
	case ownsandv1.BaseImage_BASE_IMAGE_MACOS:
		return ownsandv1.GuestOs_GUEST_OS_MACOS
	case ownsandv1.BaseImage_BASE_IMAGE_WINDOWS:
		return ownsandv1.GuestOs_GUEST_OS_WINDOWS
	}
	return ownsandv1.GuestOs_GUEST_OS_UNSPECIFIED
}

// hashCreateSandbox canonicalizes the UUIDs of a validated request in place
// before computing the digest that binds the idempotency key.
func hashCreateSandbox(m *ownsandv1.CreateSandboxRequest) ([]byte, error) {
	m.OrganizationId = canonicalID(m.GetOrganizationId())
	m.IdempotencyKey = canonicalID(m.GetIdempotencyKey())
	m.LifetimeMembershipId = canonicalID(m.LifetimeMembershipId)
	canonicalizeSource(m.Source, m.Placement)
	// Keep the original digest for requests made before priorities existed.
	if m.Priority == ownsandv1.SandboxPriority_SANDBOX_PRIORITY_NORMAL {
		m.Priority = ownsandv1.SandboxPriority_SANDBOX_PRIORITY_UNSPECIFIED
	}
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(b)
	return sum[:], nil
}

func canonicalizeSource(src *ownsandv1.SandboxSource, p *ownsandv1.Placement) {
	if src != nil {
		switch s := src.GetSource().(type) {
		case *ownsandv1.SandboxSource_SnapshotId:
			s.SnapshotId = canonicalID(s.SnapshotId)
		case *ownsandv1.SandboxSource_TemplateId:
			s.TemplateId = canonicalID(s.TemplateId)
		}
	}
	if p != nil && p.DeviceId != nil {
		p.DeviceId = proto.String(canonicalID(p.GetDeviceId()))
	}
}

// lookupIdempotent returns the sandbox of a known idempotency key, or nil.
// A known key with other parameters fails with already_exists. A key is known
// while its expire_time is after now. The caller supplies now so that a lookup
// and a later write that decide on the same key's expiry use one time sample.
func (s *Service) lookupIdempotent(ctx context.Context, q db.Querier, orgID, key string, digest []byte, now time.Time) (*sandboxRow, error) {
	var stored []byte
	var sandboxID string
	cutoff, cutoffRemainder := db.SplitTimestamp(now)
	err := q.QueryRow(ctx, `SELECT request_sha256, sandbox_id::text FROM sandbox_create_keys
		WHERE organization_id = $1 AND idempotency_key = $2 AND (expire_time, expire_time_ns_remainder) > ($3, $4)`,
		orgID, key, cutoff, cutoffRemainder).Scan(&stored, &sandboxID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sb, err := loadSandbox(ctx, q, orgID, sandboxID, false)
	if err != nil {
		return nil, err
	}
	if !auth.HashEqual(stored, digest) {
		return nil, errAlreadyExists("the idempotency_key was used with other parameters")
	}
	return sb, nil
}

// lockSandboxCreateKey serializes reservations and commit recovery for one
// organization and key. The fixed-length organization UUID makes the join
// unambiguous. Take this lock before taking any device or sandbox row lock.
func lockSandboxCreateKey(ctx context.Context, tx pgx.Tx, orgID, key string) error {
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1::text || ':' || $2::text, 0))", orgID, key)
	return err
}

func (h SandboxHandler) CreateSandbox(ctx context.Context, req *connect.Request[ownsandv1.CreateSandboxRequest]) (*connect.Response[ownsandv1.CreateSandboxResponse], error) {
	m := req.Msg
	orgID := m.GetOrganizationId()
	p, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionUseSandboxes)
	if err != nil {
		return nil, err
	}
	if member := m.GetLifetimeMembershipId(); member != "" && (p.DelegatedClient == "" || canonicalID(member) != sharedGrant(ctx).MembershipID) {
		return nil, errPermission("the lifetime must match the acting membership")
	}
	if err := h.checkBilling(ctx, h.DB.Pool, canonicalID(orgID), restrictWhenBlocked); err != nil {
		return nil, err
	}
	if err := validate.CreateSandboxRequest(m); err != nil {
		return nil, errInvalid(err)
	}
	digest, err := hashCreateSandbox(m)
	if err != nil {
		return nil, h.internal(ctx, "hash create request", err)
	}
	orgID = m.GetOrganizationId()

	// Check the idempotency key before placement or the live-channel check.
	if existing, err := h.lookupIdempotent(ctx, h.DB.Pool, orgID, m.GetIdempotencyKey(), digest, h.now()); err != nil || existing != nil {
		if err != nil {
			return nil, h.internal(ctx, "create sandbox", err)
		}
		return connect.NewResponse(&ownsandv1.CreateSandboxResponse{Sandbox: existing.proto()}), nil
	}
	sandboxID := newID()
	keyCutoff := h.now()
	var src *resolvedSource
	var capacityErr error
	var created, replayed *sandboxRow
	var placement sandboxPlacement
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		// An identical request may be reserving the same key right now.
		// Serialize on the key before any check that can reject placement.
		if err := lockSandboxCreateKey(ctx, tx, orgID, m.GetIdempotencyKey()); err != nil {
			return err
		}
		// Use the same cutoff for the locked lookup and the upsert so both
		// agree on whether an existing key has expired.
		existing, err := h.lookupIdempotent(ctx, tx, orgID, m.GetIdempotencyKey(), digest, keyCutoff)
		if err != nil || existing != nil {
			// Another request committed the key first: return its sandbox
			// without a reservation, audit event or command.
			replayed = existing
			return err
		}
		// Lock the organization row before any device row, as
		// DeleteOrganization does: the sandbox insert below takes FOR KEY
		// SHARE on it through its foreign key.
		if err := lockOrganizationShare(ctx, tx, orgID); err != nil {
			return err
		}
		if src, err = h.resolveSource(ctx, tx, orgID, m.GetSource()); err != nil {
			return err
		}
		sreq, lineage, err := h.sandboxRequest(m, src)
		if err != nil {
			return err
		}
		var claimed *sandboxRow
		if p.ManagedClient == "" {
			claimed, err = h.claimWarm(ctx, tx, m, p, sreq, src)
			if err != nil {
				return err
			}
		}
		var createdAt time.Time
		if claimed != nil {
			sandboxID, createdAt = claimed.ID, claimed.CreateTime
		} else {
			placement, err = h.placeSandbox(ctx, tx, orgID, lineage, sreq, src, false, nil)
			state := ownsandv1.SandboxState_SANDBOX_STATE_CREATING
			if err != nil {
				var refusal *scheduler.Error
				if !errors.As(err, &refusal) || refusal.Code != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
					return schedulerCode(err)
				}
				if len(placement.evict) > 0 {
					if err := h.drainWarm(ctx, tx, orgID, placement.evict, true); err != nil {
						return err
					}
					if m.MaxQueueWait == nil {
						capacityErr = schedulerCode(err)
						return nil
					}
				}
				if m.MaxQueueWait == nil {
					return schedulerCode(err)
				}
				state = ownsandv1.SandboxState_SANDBOX_STATE_QUEUED
			}
			createdAt = h.now()
			if err := insertSandbox(ctx, tx, m, p, sandboxID, "", createdAt, sreq, src, lineage, placement, state); err != nil {
				return err
			}
		}
		if m.LifetimeMembershipId != "" {
			if _, err := tx.Exec(ctx, `UPDATE sandboxes SET lifetime_membership_id=$2, access_check_after=now()
				WHERE sandbox_id=$1`, sandboxID, m.LifetimeMembershipId); err != nil {
				return err
			}
		}
		expireTime, expireRemainder := db.SplitTimestamp(createdAt.Add(idempotencyLifetime))
		replaceCutoff, replaceCutoffRemainder := db.SplitTimestamp(keyCutoff)
		tag, err := tx.Exec(ctx, `INSERT INTO sandbox_create_keys (organization_id, idempotency_key, request_sha256, sandbox_id, expire_time, expire_time_ns_remainder)
			VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (organization_id, idempotency_key) DO UPDATE
			SET request_sha256 = EXCLUDED.request_sha256, sandbox_id = EXCLUDED.sandbox_id, expire_time = EXCLUDED.expire_time,
				expire_time_ns_remainder = EXCLUDED.expire_time_ns_remainder
			WHERE (sandbox_create_keys.expire_time, sandbox_create_keys.expire_time_ns_remainder) <= ($7, $8)`,
			orgID, m.GetIdempotencyKey(), digest, sandboxID, expireTime, expireRemainder, replaceCutoff, replaceCutoffRemainder)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errIdempotencyRace
		}
		if err := h.writeAudit(ctx, tx, auditEvent{
			OrganizationID: orgID, Action: ownsandv1.AuditAction_AUDIT_ACTION_SANDBOX_CREATED, Actor: p,
			TargetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_SANDBOX, TargetID: sandboxID,
		}); err != nil {
			return err
		}
		created, err = loadSandbox(ctx, tx, orgID, sandboxID, false)
		return err
	})
	if errors.Is(err, errIdempotencyRace) {
		// A concurrent request with the same key committed first.
		// The race fallback samples the clock again: it runs after the
		// transaction ended, so it must see the committed key as of now.
		existing, lerr := h.lookupIdempotent(ctx, h.DB.Pool, orgID, m.GetIdempotencyKey(), digest, h.now())
		if lerr != nil || existing == nil {
			return nil, h.internal(ctx, "create sandbox", errors.Join(err, lerr))
		}
		return connect.NewResponse(&ownsandv1.CreateSandboxResponse{Sandbox: existing.proto()}), nil
	}
	if err != nil {
		rpcErr := h.internal(ctx, "create sandbox", err)
		if created != nil && created.AgentState == ownsandv1.SandboxState_SANDBOX_STATE_CREATING && created.DeviceID != "" && !db.CommitRejected(err) {
			h.recoverUnsentReservation(ctx, placement.conn, orgID, m.GetIdempotencyKey(), sandboxID, placement.DeviceID, err)
		}
		return nil, rpcErr
	}
	if len(placement.evict) > 0 {
		h.notify()
	}
	if capacityErr != nil {
		return nil, capacityErr
	}
	if replayed != nil {
		return connect.NewResponse(&ownsandv1.CreateSandboxResponse{Sandbox: replayed.proto()}), nil
	}
	if created.WarmPoolID != "" {
		h.Logger.InfoContext(ctx, "warm_sandbox_claimed", slog.String("warm_pool_id", created.WarmPoolID), slog.String("sandbox_id", created.ID))
		return connect.NewResponse(&ownsandv1.CreateSandboxResponse{Sandbox: created.proto()}), nil
	}
	if created.AgentState == ownsandv1.SandboxState_SANDBOX_STATE_QUEUED {
		h.Logger.InfoContext(ctx, "sandbox_queued", slog.String("sandbox_id", sandboxID), slog.String("priority", created.Priority.String()), slog.Time("queue_deadline", *created.QueueDeadline))
		return connect.NewResponse(&ownsandv1.CreateSandboxResponse{Sandbox: created.proto()}), nil
	}
	return h.dispatchCreate(ctx, created, placement, src)
}

func (h *Service) sandboxRequest(m *ownsandv1.CreateSandboxRequest, src *resolvedSource) (scheduler.Request, string, error) {
	network, _ := validate.NetworkMode(m.Network)
	sreq := scheduler.Request{
		VCPUCount: m.GetResources().GetVcpuCount(), MemoryMiB: m.GetResources().GetMemoryMib(), DiskGiB: m.GetResources().GetDiskGib(),
		NetworkMode: network, BaseImage: m.GetSource().GetBaseImage(),
		AllowTestRuntime: h.AllowTestRuntimePlacement,
		DeviceID:         m.GetPlacement().GetDeviceId(), HostOS: m.GetPlacement().GetHostOs(), Arch: m.GetPlacement().GetArch(),
	}
	lineage := ""
	if src != nil {
		sn := src.snapshot.pb
		if m.GetResources().GetDiskGib() < sn.GetResources().GetDiskGib() {
			return sreq, "", errInvalidf("invalid resources.disk_gib: must be at least the snapshot's disk size")
		}
		sreq.GuestOS = sn.GetGuestOs()
		if sn.GetGuestOs() == ownsandv1.GuestOs_GUEST_OS_MACOS {
			lineage = src.snapshot.lineage
		}
	} else {
		sreq.GuestOS = guestOfBaseImage(sreq.BaseImage)
	}

	return sreq, lineage, nil
}

// insertSandbox reserves capacity for both ordinary creates and idle inventory.
// Only caller requests acquire idempotency keys.
func insertSandbox(ctx context.Context, tx pgx.Tx, m *ownsandv1.CreateSandboxRequest, p auth.Principal, sandboxID, poolID string, createdAt time.Time, sreq scheduler.Request, src *resolvedSource, lineage string, placement sandboxPlacement, state ownsandv1.SandboxState) error {
	orgID := m.OrganizationId
	var deviceID any = placement.DeviceID
	var filters *ownsandv1.Placement
	if state == ownsandv1.SandboxState_SANDBOX_STATE_QUEUED {
		deviceID, filters = nil, m.Placement
	}
	labels, err := json.Marshal(nonNil(m.GetLabels()))
	if err != nil {
		return err
	}
	var base, srcSnapshot, srcTemplate, resolved, machine any
	if src == nil {
		base = int16(sreq.BaseImage)
		if sreq.GuestOS == ownsandv1.GuestOs_GUEST_OS_MACOS {
			machine = sandboxID
		}
	} else {
		resolved = src.snapshot.pb.GetSnapshotId()
		if src.templateID != "" {
			srcTemplate = src.templateID
		} else {
			srcSnapshot = src.snapshot.pb.GetSnapshotId()
		}
		if lineage != "" {
			machine = lineage
		}
	}
	idle := m.GetIdleTtl().AsDuration()
	noMaxTTL := m.GetMaxTtl() == nil
	maxTTL := noMaxTTLPlaceholder
	var maxTTLNs *int64
	if !noMaxTTL {
		maxTTL = m.GetMaxTtl().AsDuration()
		ns := maxTTL.Nanoseconds()
		maxTTLNs = &ns
	}

	createdTime, createdRemainder := db.SplitTimestamp(createdAt)
	idleTime, idleRemainder := db.SplitTimestamp(createdAt.Add(idle))
	idleDeadline := &idleTime
	var queueDeadline *time.Time
	var queueRemainder int16
	if state == ownsandv1.SandboxState_SANDBOX_STATE_QUEUED {
		idleDeadline, idleRemainder = nil, 0
		deadline, remainder := db.SplitTimestamp(createdAt.Add(m.MaxQueueWait.AsDuration()))
		queueDeadline, queueRemainder = &deadline, remainder
	}
	priority := m.GetPriority()
	if priority == ownsandv1.SandboxPriority_SANDBOX_PRIORITY_UNSPECIFIED {
		priority = ownsandv1.SandboxPriority_SANDBOX_PRIORITY_NORMAL
	}
	maxDeadline, maxRemainder := db.SplitTimestamp(createdAt.Add(maxTTL))
	if _, err := tx.Exec(ctx, `INSERT INTO sandboxes (sandbox_id, organization_id, device_id, agent_state, source_base_image, source_snapshot_id,
			source_template_id, resolved_snapshot_id, vcpu_count, memory_mib, disk_gib, guest_os, host_os, arch, network_mode, labels,
			idle_ttl_ms, max_ttl_ms, idle_ttl_ns, max_ttl_ns, idle_deadline, idle_deadline_ns_remainder, max_deadline, max_deadline_ns_remainder,
			machine_lineage, created_by_kind, created_by_id, create_time, create_time_ns_remainder, no_max_ttl, managed,
			priority, queue_deadline, queue_deadline_ns_remainder, requested_device_id, requested_host_os, requested_arch, warm_pool_id, warm_unclaimed)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29, $30, $31, $32, $33, $34, NULLIF($35, '')::uuid, $36, $37, NULLIF($38, '')::uuid, $39)`,
		sandboxID, orgID, deviceID, int16(state), base, srcSnapshot, srcTemplate, resolved,
		sreq.VCPUCount, sreq.MemoryMiB, sreq.DiskGiB, int16(sreq.GuestOS), int16(placement.hostOS), int16(placement.arch), int16(sreq.NetworkMode), string(labels),
		idle.Milliseconds(), maxTTL.Milliseconds(), idle.Nanoseconds(), maxTTLNs, idleDeadline, idleRemainder, maxDeadline, maxRemainder,
		machine, int16(p.Kind), p.ID, createdTime, createdRemainder, noMaxTTL, p.ManagedClient != "",
		int16(priority), queueDeadline, queueRemainder, filters.GetDeviceId(), int16(filters.GetHostOs()), int16(filters.GetArch()), poolID, poolID != ""); err != nil {
		return err
	}

	return nil
}

type sandboxPlacement struct {
	evict []warmVictim
	scheduler.Decision
	conn   *hub.Conn
	hostOS ownsandv1.HostOs
	arch   ownsandv1.Arch
	limits *ownsandv1.DeviceLimits
}

func (h *Service) placeSandbox(ctx context.Context, tx pgx.Tx, orgID, lineage string, req scheduler.Request, src *resolvedSource, warm bool, allocations queueAllocations) (sandboxPlacement, error) {
	devices, err := h.placementDevices(ctx, tx, orgID, lineage)
	if err != nil {
		return sandboxPlacement{}, err
	}
	if src != nil {
		// The device lock wait may have allowed a state report or export
		// verifier to commit. Read the copies and manifest together again.
		if err := refreshPlacement(ctx, tx, orgID, src); err != nil {
			return sandboxPlacement{}, err
		}
		req.Snapshot = placementSnapshot(src)
	}
	if warm {
		for i := range devices {
			if !h.supportsWarmClaim(devices[i].ID) {
				devices[i].LiveChannel = false
			}
		}
	}
	if allocations != nil {
		devices = allocations.candidates(devices)
	}
	decision, err := scheduler.Place(req, devices, h.now())
	if err != nil {
		var refusal *scheduler.Error
		if !warm && errors.As(err, &refusal) && refusal.Code == ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
			victims, problem := h.warmVictims(ctx, tx, orgID, lineage, req, devices)
			if problem != nil {
				return sandboxPlacement{}, problem
			}
			return sandboxPlacement{evict: victims}, err
		}
		return sandboxPlacement{}, err
	}
	for _, d := range devices {
		if d.ID == decision.DeviceID {
			// Capture the selected generation before committing the reservation.
			return sandboxPlacement{Decision: decision, conn: h.Hub.Live(d.ID), hostOS: d.HostOS, arch: d.Arch, limits: d.Limits}, nil
		}
	}
	return sandboxPlacement{}, errors.New("scheduler selected an unknown device")
}

// dispatchCreate publishes a committed reservation using its selected channel.
// Both immediate and queued creates share import, fencing and send recovery.
func (h *Service) dispatchCreate(ctx context.Context, created *sandboxRow, placement sandboxPlacement, src *resolvedSource) (*connect.Response[ownsandv1.CreateSandboxResponse], error) {
	sandboxID, orgID := created.ID, created.OrgID
	h.Logger.InfoContext(ctx, "sandbox_created", slog.String("sandbox_id", sandboxID), slog.String("device_id", placement.DeviceID),
		slog.Bool("no_max_ttl", created.MaxTTL == nil), slog.Bool("memory_restore", placement.MemoryRestore), slog.Bool("import", placement.NeedsImport))

	sb := created.proto()
	cmd := &ownsandv1.CreateSandboxCommand{
		SandboxId: sandboxID, Resources: sb.Resources, NetworkMode: created.NetworkMode, GuestOs: created.GuestOS,
		IdleTtl: sb.IdleTtl, MaxTtl: sb.MaxTtl, CreateTime: sb.CreateTime, MaxDeadline: sb.MaxDeadline,
		Limits: placement.limits, MemoryRestoreAllowed: placement.MemoryRestore,
	}
	if created.QueueDeadline != nil {
		// Agents derive the initial idle deadline from the reservation time.
		// Keep the original maximum deadline, including the time spent queued.
		cmd.CreateTime = prototime.Timestamp(created.IdleDeadline.Add(-created.IdleTTL))
	}
	if src == nil {
		cmd.Source = &ownsandv1.CreateSandboxCommand_BaseImage{BaseImage: created.SourceBaseImage}
	} else {
		cmd.Source = &ownsandv1.CreateSandboxCommand_SnapshotId{SnapshotId: created.ResolvedSnapshotID}
	}
	info := commandInfo{kind: cmdCreateSandbox, orgID: orgID, sandboxID: sandboxID}
	conn := placement.conn
	var err error
	var sendErr error
	switch {
	case conn == nil:
		sendErr = hub.ErrChannelClosed
	case placement.NeedsImport:
		sendErr = h.startSnapshotImport(conn, info, src, cmd)
	default:
		sendErr = h.sendReservedCreateCommand(ctx, conn, info,
			&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSandbox{CreateSandbox: cmd}})
	}
	switch {
	case sendErr == nil:
	case errors.Is(sendErr, errCreateReservationStale), errors.Is(sendErr, hub.ErrChannelClosed), conn != nil && conn.Context().Err() != nil:
		// If reconciliation or deletion already advanced this reservation,
		// return its current state with the original idempotency key intact.
		dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), h.createFailTimeout())
		defer cancel()
		created, err = loadSandbox(dbCtx, h.DB.Pool, orgID, sandboxID, false)
		if err != nil {
			return nil, h.internal(ctx, "reload sandbox after skipped create dispatch", err)
		}
	default:
		h.Logger.WarnContext(ctx, "agent_command_send_failed", slog.String("sandbox_id", sandboxID), slog.Any("error", sendErr))
		if failed := h.failCreateSendNotQueued(ctx, conn, info, sendErr); failed != nil {
			created = failed
		}
	}
	return connect.NewResponse(&ownsandv1.CreateSandboxResponse{Sandbox: created.proto()}), nil
}

var errCreateReservationStale = errors.New("sandbox create reservation is no longer eligible")

// sendReservedCreateCommand binds the import and create commands to the same
// reservation and channel. The sandbox lock orders publication against
// terminal updates. The hub checks the generation at publication.
func (s *Service) sendReservedCreateCommand(ctx context.Context, conn *hub.Conn, info commandInfo, cmd *ownsandv1.AgentCommand) error {
	if create := cmd.GetCreateSandbox(); create != nil && create.GetLimits() != nil {
		// Queue the newest configuration first, so a limit increase that
		// the placement used has reached the agent before the create does.
		if err := s.ensureConfigurationCurrent(ctx, conn, create.GetLimits()); err != nil {
			return err
		}
	}
	_, err := s.sendAgentCommand(ctx, conn, info, cmd, func(ctx context.Context, env *ownsandv1.AgentEnvelope) error {
		return s.Hub.SendWithAdmission(ctx, conn, env, func(publish func() error) error {
			dbCtx, cancel := context.WithTimeout(ctx, s.createFailTimeout())
			defer cancel()
			tx, err := s.DB.Pool.Begin(dbCtx)
			if err != nil {
				return err
			}
			// This transaction only locks and reads. Releasing the lock
			// cannot change whether the envelope was already published.
			defer func() { _ = tx.Rollback(dbCtx) }()
			row, err := loadSandbox(dbCtx, tx, info.orgID, info.sandboxID, true)
			if err != nil {
				return err
			}
			if row.DeviceID != conn.DeviceID || row.AgentState != ownsandv1.SandboxState_SANDBOX_STATE_CREATING || row.DeletePending {
				return errCreateReservationStale
			}
			return publish()
		})
	})
	return err
}

// recoverUnsentReservation ends the reservation after an uncertain COMMIT.
// The idempotency key stays bound to the original sandbox until it expires.
func (s *Service) recoverUnsentReservation(ctx context.Context, conn *hub.Conn, orgID, key, sandboxID, deviceID string, commitErr error) {
	attrs := []any{slog.String("sandbox_id", sandboxID), slog.String("device_id", deviceID)}
	if conn != nil {
		attrs = append(attrs, slog.String("channel_id", conn.ID))
	}
	var outcome reservationRecoveryOutcome
	attempts, channelClosed, err := s.failUnsentCreate(ctx, conn, "create_fail_transition_retry", attrs,
		func(dbCtx context.Context) error {
			var err error
			outcome, err = s.failUnsentReservation(dbCtx, orgID, key, sandboxID)
			return err
		})
	attrs = append(attrs, slog.Int("attempts", attempts), slog.Any("commit_error", commitErr))
	if err != nil {
		s.Logger.ErrorContext(ctx, "create_reservation_recovery_failed", append(attrs, slog.Bool("channel_closed", channelClosed), slog.Any("error", err))...)
		return
	}
	if outcome == reservationCreateFailed {
		s.watch.fire(sandboxID)
	}
	s.Logger.InfoContext(ctx, "create_reservation_recovered", append(attrs, slog.String("outcome", string(outcome)))...)
}

// failCreateSendNotQueued fails the create whose command send returned an
// error before the command entered the outbound queue while the device
// channel stayed connected (the request context ended first, for example
// while a full outbound queue held the send). It moves the CREATING sandbox
// to FAILED with CREATE_FAILED through the guarded rejection transition,
// which releases its reservation, and notifies watchers. It uses the bounded
// context and the retry of failUnsentCreate (Timing.CreateFailTimeout), which
// do not depend on the request, and closes conn while it is current when the
// transition stays unresolved, so the state report of the replacement channel
// ends the sandbox as LOST_ON_DEVICE. It returns the reloaded sandbox, or nil
// when nothing was failed; the caller then returns the CREATING record.
//
// A send error on a channel that is closed, including a channel that a queue
// that stayed full closed, keeps reconnect reconciliation as the owner of the
// sandbox. A command whose send returned nil is never undone here: the agent
// owns the result of a queued command.
func (s *Service) failCreateSendNotQueued(ctx context.Context, conn *hub.Conn, info commandInfo, sendErr error) *sandboxRow {
	if conn.Context().Err() != nil {
		return nil
	}
	attrs := []any{slog.String("sandbox_id", info.sandboxID), slog.String("channel_id", conn.ID), slog.Any("send_error", sendErr)}
	attempts, channelClosed, err := s.failUnsentCreate(ctx, conn, "create_fail_transition_retry", attrs[:2],
		func(dbCtx context.Context) error { return s.failCreateUnsent(dbCtx, info.sandboxID) })
	attrs = append(attrs, slog.Int("attempts", attempts))
	if err != nil {
		s.Logger.ErrorContext(ctx, "create_send_fail_transition_failed", append(attrs, slog.Bool("channel_closed", channelClosed), slog.Any("error", err))...)
		return nil
	}
	s.Logger.WarnContext(ctx, "create_send_failed", attrs...)
	s.watch.fire(info.sandboxID)
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.createFailTimeout())
	defer cancel()
	row, err := loadSandbox(dbCtx, s.DB.Pool, info.orgID, info.sandboxID, false)
	if err != nil {
		s.Logger.ErrorContext(ctx, "create_send_fail_reload_failed", append(attrs, slog.Any("error", err))...)
		return nil
	}
	return row
}

var errIdempotencyRace = errors.New("idempotency key race")

func nonNil(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

// importFlowContext returns the context that bounds the import and the create
// send that follows it: the Timing.ImportWait deadline, unless a test replaced
// it through the importContext hook.
func (s *Service) importFlowContext(parent context.Context) (context.Context, context.CancelFunc) {
	if hook := s.importContext.Load(); hook != nil {
		return (*hook)(parent)
	}
	return context.WithTimeout(parent, s.Timing.ImportWait)
}

// startSnapshotImport queues the import before the RPC responds. The result
// and the subsequent create command are handled asynchronously.
func (s *Service) startSnapshotImport(conn *hub.Conn, info commandInfo, src *resolvedSource, cmd *ownsandv1.CreateSandboxCommand) error {
	ctx, cancel := s.importFlowContext(conn.Context())
	sn := src.snapshot.pb
	importCmd := &ownsandv1.AgentCommand{CommandId: newID(), Command: &ownsandv1.AgentCommand_ImportSnapshot{ImportSnapshot: &ownsandv1.ImportSnapshotCommand{
		Snapshot: &ownsandv1.SnapshotStateEntry{
			SnapshotId: sn.GetSnapshotId(), SourceSandboxId: sn.GetSourceSandboxId(), State: sn.GetState(), GuestOs: sn.GetGuestOs(),
			Resources: sn.GetResources(), NetworkMode: sn.GetNetworkMode(), HasMemoryState: sn.GetHasMemoryState(),
			SizeBytes: sn.GetSizeBytes(), MacosHardwareModel: sn.GetMacosHardwareModel(),
		},
		Parts: src.parts,
	}}}
	wait := s.Hub.Commands.Register(importCmd.CommandId)
	// The assignment is recorded before the command is sent, so the agent's
	// first download URL request finds it. It is cleared when the import
	// ends: on a result (handleCommandResult ends it when it accepts the
	// result), a send failure, the wait timeout or a closed channel (every
	// return below). It is bound to ctx, so it also stops authorizing URLs
	// when the wait expires, before the timeout compensation runs.
	releaseImport := s.imports.register(ctx, conn, sn.GetSnapshotId(), importCmd.CommandId)
	cleanup := func() {
		releaseImport()
		s.Hub.Commands.Cancel(importCmd.CommandId)
		cancel()
	}
	if err := s.sendReservedCreateCommand(ctx, conn, commandInfo{kind: cmdImportSnapshot, orgID: info.orgID, sandboxID: info.sandboxID, snapshotID: sn.GetSnapshotId()}, importCmd); err != nil {
		cleanup()
		return err
	}
	go func() {
		defer cleanup()
		s.finishSnapshotImport(ctx, conn, info, wait, releaseImport, cmd)
	}()
	return nil
}

func (s *Service) finishSnapshotImport(ctx context.Context, conn *hub.Conn, info commandInfo, wait <-chan *ownsandv1.AgentCommandResult, releaseImport func(), cmd *ownsandv1.CreateSandboxCommand) {
	select {
	case res := <-wait:
		releaseImport()
		if res.GetError() != nil {
			// The agent rejected the import, so the create fails. A
			// transient database error is retried; a failure that remains
			// closes conn while it is current and is logged, so the state
			// report of the replacement channel settles the sandbox.
			attempts, channelClosed, err := s.failUnsentCreate(ctx, conn, "create_fail_transition_retry",
				[]any{slog.String("sandbox_id", info.sandboxID), slog.String("channel_id", conn.ID)},
				func(dbCtx context.Context) error { return s.failCreateUnsent(dbCtx, info.sandboxID) })
			if err != nil {
				s.Logger.ErrorContext(ctx, "import_rejected_fail_create_failed", slog.String("sandbox_id", info.sandboxID), slog.String("channel_id", conn.ID),
					slog.Int("attempts", attempts), slog.Bool("channel_closed", channelClosed), slog.Any("error", err))
			}
			s.watch.fire(info.sandboxID)
			return
		}
	case <-ctx.Done():
		// A closed channel keeps reconnect reconciliation as the owner of the
		// sandbox. An expired wait on a live connection would otherwise leave
		// the CREATING reservation committed forever, so fail the create.
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			s.failImportTimeout(ctx, conn, info)
		}
		return
	}
	err := s.sendReservedCreateCommand(ctx, conn, info,
		&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSandbox{CreateSandbox: cmd}})
	if err != nil && !errors.Is(err, errCreateReservationStale) && !errors.Is(err, hub.ErrChannelClosed) {
		s.Logger.WarnContext(ctx, "agent_command_send_failed", slog.String("sandbox_id", info.sandboxID), slog.Any("error", err))
		// Only the expiry of the import flow context is an import timeout.
		// The create admission bounds its own database work with
		// Timing.CreateFailTimeout, so its deadline can pass while ctx is
		// still live; that is an unsent create like any other send error.
		if errors.Is(err, context.DeadlineExceeded) && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			if conn.Context().Err() == nil {
				s.failImportTimeout(ctx, conn, info)
			}
		} else {
			s.failCreateSendNotQueued(ctx, conn, info, err)
		}
	}
}

// failImportTimeout moves a sandbox whose import wait expired to FAILED with
// CREATE_FAILED through the guarded rejection transition and notifies
// watchers. It uses the bounded context and the retry of failUnsentCreate
// (Timing.CreateFailTimeout); the expired wait context cannot be used. A
// transition that stays unresolved closes conn while it is current, so the
// state report of the replacement channel settles the sandbox. It does not
// retry the import. A late import success cannot revive the sandbox because
// the transition only acts on CREATING and the create command is never sent
// after the import goroutine returned.
func (s *Service) failImportTimeout(ctx context.Context, conn *hub.Conn, info commandInfo) {
	attrs := []any{
		slog.String("sandbox_id", info.sandboxID),
		slog.Duration("import_wait", s.Timing.ImportWait),
	}
	attempts, channelClosed, err := s.failUnsentCreate(ctx, conn, "create_fail_transition_retry", []any{slog.String("sandbox_id", info.sandboxID), slog.String("channel_id", conn.ID)},
		func(dbCtx context.Context) error { return s.failCreateUnsent(dbCtx, info.sandboxID) })
	attrs = append(attrs, slog.Int("attempts", attempts))
	if err != nil {
		s.Logger.ErrorContext(ctx, "import_timeout_fail_create_failed", append(attrs, slog.Bool("channel_closed", channelClosed), slog.Any("error", err))...)
		return
	}
	s.Logger.WarnContext(ctx, "import_timeout_create_failed", attrs...)
	s.watch.fire(info.sandboxID)
}

func (h SandboxHandler) GetSandbox(ctx context.Context, req *connect.Request[ownsandv1.GetSandboxRequest]) (*connect.Response[ownsandv1.GetSandboxResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	if _, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionUseSandboxes); err != nil {
		return nil, err
	}
	sandboxID, err := normalizeID("sandbox_id", req.Msg.GetSandboxId())
	if err != nil {
		return nil, err
	}
	sb, err := loadSandbox(ctx, h.DB.Pool, orgID, sandboxID, false)
	if err != nil {
		return nil, h.internal(ctx, "get sandbox", err)
	}
	return connect.NewResponse(&ownsandv1.GetSandboxResponse{Sandbox: sb.proto()}), nil
}

func (h SandboxHandler) GetSandboxByCreateRequest(ctx context.Context, req *connect.Request[ownsandv1.GetSandboxByCreateRequestRequest]) (*connect.Response[ownsandv1.GetSandboxByCreateRequestResponse], error) {
	m := req.Msg.GetCreateRequest()
	if _, _, err := h.authorize(ctx, h.DB.Pool, m.GetOrganizationId(), authz.ActionUseSandboxes); err != nil {
		return nil, err
	}
	if err := validate.CreateSandboxRequest(m); err != nil {
		return nil, errInvalid(err)
	}
	digest, err := hashCreateSandbox(m)
	if err != nil {
		return nil, h.internal(ctx, "hash create request", err)
	}
	sb, err := h.lookupIdempotent(ctx, h.DB.Pool, m.GetOrganizationId(), m.GetIdempotencyKey(), digest, h.now())
	if err != nil {
		return nil, h.internal(ctx, "get sandbox by create request", err)
	}
	if sb == nil {
		return nil, errNotFound("sandbox create key")
	}
	return connect.NewResponse(&ownsandv1.GetSandboxByCreateRequestResponse{Sandbox: sb.proto()}), nil
}

// shownStateSQL computes the shown state of a sandbox row in SQL, like
// sandboxRow.shownState.
const shownStateSQL = `(CASE WHEN s.agent_state IN (5, 6, 8) THEN s.agent_state WHEN COALESCE(d.state, 3) <> 1 THEN 7
	WHEN s.delete_pending THEN 4 ELSE s.agent_state END)`

func (h SandboxHandler) ListSandboxes(ctx context.Context, req *connect.Request[ownsandv1.ListSandboxesRequest]) (*connect.Response[ownsandv1.ListSandboxesResponse], error) {
	m := req.Msg
	orgID, err := normalizeID("organization_id", m.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	if _, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionUseSandboxes); err != nil {
		return nil, err
	}
	limit, after, err := pageArgs(m.GetPageSize(), m.GetPageToken())
	if err != nil {
		return nil, err
	}
	p, _ := auth.PrincipalFrom(ctx)
	where := []string{"s.organization_id = $1", "s.sandbox_id > $2", "s.managed = $3", "NOT s.warm_unclaimed"}
	args := []any{orgID, afterKey(after), p.ManagedClient != ""}
	if m.DeviceId != nil {
		deviceID, err := normalizeID("device_id", m.GetDeviceId())
		if err != nil {
			return nil, err
		}
		args = append(args, deviceID)
		where = append(where, fmt.Sprintf("s.device_id = $%d", len(args)))
	}
	if m.State != nil {
		if _, ok := ownsandv1.SandboxState_name[int32(m.GetState())]; !ok || m.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED {
			return nil, errInvalidf("invalid state: must be a sandbox state")
		}
		args = append(args, int16(m.GetState()))
		where = append(where, fmt.Sprintf("%s = $%d", shownStateSQL, len(args)))
	} else if !m.GetIncludeEnded() {
		where = append(where, "s.agent_state NOT IN (5, 6)")
	}
	args = append(args, limit)
	rows, err := h.DB.Pool.Query(ctx, sandboxSelect+" WHERE "+strings.Join(where, " AND ")+fmt.Sprintf(" ORDER BY s.sandbox_id LIMIT $%d", len(args)), args...)
	if err != nil {
		return nil, h.internal(ctx, "list sandboxes", err)
	}
	resp := &ownsandv1.ListSandboxesResponse{}
	resp.Sandboxes, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*ownsandv1.Sandbox, error) {
		sb, err := scanSandbox(row)
		if err != nil {
			return nil, err
		}
		return sb.proto(), nil
	})
	if err != nil {
		return nil, h.internal(ctx, "list sandboxes", err)
	}
	last := ""
	if n := len(resp.Sandboxes); n > 0 {
		last = resp.Sandboxes[n-1].GetSandboxId()
	}
	resp.NextPageToken = nextPageToken(len(resp.Sandboxes), limit, last)
	return connect.NewResponse(resp), nil
}

// waitSandbox uses one command wait budget for reads and notifications after
// the delete commits. Between reads it can return the last observed state.
func (s *Service) waitSandbox(ctx context.Context, orgID, sandboxID string) (*sandboxRow, error) {
	waitCtx, cancel := context.WithTimeout(ctx, s.Timing.CommandWait)
	defer cancel()
	deadline, _ := waitCtx.Deadline()
	// Other instances change sandboxes too, so poll as a fallback to the
	// in-process notification.
	poll := time.NewTicker(s.sandboxWaitPoll())
	defer poll.Stop()

	var last *sandboxRow
	for {
		// Subscribe before reading so a change between the read and wait is
		// not lost. A poll or notification can be ready at the deadline.
		changed, unregister := s.watch.watch(sandboxID)
		if waitCtx.Err() != nil || !time.Now().Before(deadline) {
			unregister()
			break
		}

		sb, err := loadSandbox(waitCtx, s.DB.Pool, orgID, sandboxID, false)
		if callerErr := ctx.Err(); callerErr != nil {
			err = callerErr
		} else if waitErr := waitCtx.Err(); waitErr != nil {
			err = waitErr
		} else if !time.Now().Before(deadline) {
			// The deadline can pass before the context timer reports it.
			err = context.DeadlineExceeded
		}
		if err != nil {
			unregister()
			return nil, err
		}
		if isTerminal(sb.AgentState) {
			unregister()
			return sb, nil
		}
		last = sb
		if hook := s.afterSandboxWaitRead.Load(); hook != nil {
			(*hook)(waitCtx, sandboxID)
		}
		select {
		case <-changed:
		case <-poll.C:
		case <-waitCtx.Done():
		}
		unregister()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if last == nil {
		return nil, context.DeadlineExceeded
	}
	return last, nil
}

func (h SandboxHandler) DeleteSandbox(ctx context.Context, req *connect.Request[ownsandv1.DeleteSandboxRequest]) (*connect.Response[ownsandv1.DeleteSandboxResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	p, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionUseSandboxes)
	if err != nil {
		return nil, h.internal(ctx, "delete sandbox", err)
	}
	sandboxID, err := normalizeID("sandbox_id", req.Msg.GetSandboxId())
	if err != nil {
		return nil, err
	}
	var sb *sandboxRow
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		var err error
		sb, err = loadSandbox(ctx, tx, orgID, sandboxID, true)
		if err != nil || isTerminal(sb.AgentState) {
			return err
		}
		return h.requestSandboxDelete(ctx, tx, sb, p)
	})
	if err != nil {
		return nil, h.internal(ctx, "delete sandbox", err)
	}
	if isTerminal(sb.AgentState) {
		return connect.NewResponse(&ownsandv1.DeleteSandboxResponse{Sandbox: sb.proto()}), nil
	}
	h.notify()
	sb, err = h.waitSandbox(ctx, orgID, sandboxID)
	if err != nil {
		return nil, h.internal(ctx, "delete sandbox", err)
	}
	return connect.NewResponse(&ownsandv1.DeleteSandboxResponse{Sandbox: sb.proto()}), nil
}

// requestSandboxDelete records the intent under the sandbox row lock.
// A queued sandbox has no agent, so cancellation completes in this transaction.
func (s *Service) requestSandboxDelete(ctx context.Context, tx pgx.Tx, sb *sandboxRow, p auth.Principal) error {
	orgID, sandboxID := sb.OrgID, sb.ID
	if sb.AgentState == ownsandv1.SandboxState_SANDBOX_STATE_QUEUED {
		return s.endSandboxTx(ctx, tx, sb, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CANCELED, p)
	}
	if !sb.DeletePending {
		if _, err := tx.Exec(ctx, `UPDATE sandboxes SET delete_pending = true, delete_end_reason = $2, delete_actor_kind = $3, delete_actor_id = $4, delete_client_id = $5
				WHERE sandbox_id = $1`, sandboxID, int16(ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER), int16(p.Kind), p.ID, p.DelegatedClient); err != nil {
			return err
		}
	}
	// Any instance can request dispatch by the lease holder. A retry
	// writes the same event and preserves the original delete intent.
	return events.Write(ctx, tx, events.Event{Kind: events.KindSandboxDeleteRequested, OrganizationID: orgID, SandboxID: sandboxID, DeviceID: sb.DeviceID})
}
