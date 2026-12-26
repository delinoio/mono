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
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/authz"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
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

// requestHash is the SHA-256 of the deterministic encoding of a create
// request, which the idempotency key binds.
func requestHash(req *ownsandv1.CreateSandboxRequest) ([]byte, error) {
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(b)
	return sum[:], nil
}

// createRequestHashes holds the canonical hash for new reservations and the
// original hash for matching reservations written before UUID canonicalization.
type createRequestHashes struct {
	canonical []byte
	legacy    []byte
}

// canonicalizeCreateSandbox rewrites the identifiers of a validated request
// in place and reports whether any spelling changed.
func canonicalizeCreateSandbox(m *ownsandv1.CreateSandboxRequest) bool {
	changed := false
	canonicalize := func(id string) string {
		canonical := canonicalID(id)
		changed = changed || canonical != id
		return canonical
	}
	m.OrganizationId = canonicalize(m.GetOrganizationId())
	m.IdempotencyKey = canonicalize(m.GetIdempotencyKey())
	if src := m.GetSource(); src != nil {
		switch s := src.GetSource().(type) {
		case *ownsandv1.SandboxSource_SnapshotId:
			s.SnapshotId = canonicalize(s.SnapshotId)
		case *ownsandv1.SandboxSource_TemplateId:
			s.TemplateId = canonicalize(s.TemplateId)
		}
	}
	if p := m.GetPlacement(); p != nil && p.DeviceId != nil {
		p.DeviceId = proto.String(canonicalize(p.GetDeviceId()))
	}
	return changed
}

func hashCreateSandbox(m *ownsandv1.CreateSandboxRequest) (createRequestHashes, error) {
	// Preserve the exact wire values for retries of still-valid reservations
	// after an upgrade. This fallback is needed while deployments can still
	// upgrade from a server that stored pre-canonicalization hashes.
	original, err := requestHash(m)
	if err != nil {
		return createRequestHashes{}, err
	}
	if !canonicalizeCreateSandbox(m) {
		return createRequestHashes{canonical: original}, nil
	}
	canonical, err := requestHash(m)
	return createRequestHashes{canonical: canonical, legacy: original}, err
}

// lookupIdempotent returns the sandbox of a known idempotency key, or nil.
// A known key with other parameters fails with already_exists. A key is known
// while its expire_time is after now. The caller supplies now so that a lookup
// and a later write that decide on the same key's expiry use one time sample.
func (s *Service) lookupIdempotent(ctx context.Context, q db.Querier, orgID, key string, hashes createRequestHashes, now time.Time) (*sandboxRow, error) {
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
	if !auth.HashEqual(stored, hashes.canonical) && (hashes.legacy == nil || !auth.HashEqual(stored, hashes.legacy)) {
		return nil, errAlreadyExists("the idempotency_key was used with other parameters")
	}
	return loadSandbox(ctx, q, orgID, sandboxID, false)
}

// placementDevices locks every non-removed device of the organization in
// ascending device_id order so concurrent placements acquire the same locks in
// the same order. It then loads the devices for the scheduler.
func (s *Service) placementDevices(ctx context.Context, tx pgx.Tx, orgID string, lineage string) ([]scheduler.Device, error) {
	if _, err := tx.Exec(ctx, "SELECT 1 FROM devices WHERE organization_id = $1 AND state <> $2 ORDER BY device_id FOR UPDATE",
		orgID, int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED)); err != nil {
		return nil, err
	}
	reserved := false
	if lineage != "" {
		// The identifier is reserved while any sandbox that uses it may still
		// run: a sandbox in an active stored state, or one that ended because
		// its device was removed while the removal is unconfirmed, until its
		// max_ttl deadline. Without a maximum lifetime, only the end of the
		// sandbox or of the device tombstone releases the identifier.
		cutoff, cutoffRemainder := db.SplitTimestamp(s.now())
		err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sandboxes s WHERE s.machine_lineage = $1
			AND (s.no_max_ttl OR (s.max_deadline, s.max_deadline_ns_remainder) > ($2, $3)) AND (
			s.agent_state IN (1, 2, 3, 4)
			OR (s.end_reason IN (4, 5) AND EXISTS (SELECT 1 FROM devices d WHERE d.device_id = s.device_id AND d.state = 3
				AND (d.tombstone_expire_time IS NULL OR d.tombstone_expire_time > $2)))))`,
			lineage, cutoff, cutoffRemainder).Scan(&reserved)
		if err != nil {
			return nil, err
		}
	}
	rows, err := tx.Query(ctx, `SELECT d.device_id::text, d.state, d.host_os, d.arch, d.capabilities, d.limit_vcpu_count, d.limit_memory_mib, d.limit_disk_gib,
		d.vcpu_overcommit_percent, d.update_state, d.pending_idle_since, `+versionRevokedQuery()+`,
		COALESCE(a.vcpu, 0), COALESCE(a.memory, 0), COALESCE(a.disk, 0), COALESCE(a.macos, 0), COALESCE(a.unreported, 0),
		COALESCE(a.pending_ids, '{}'), COALESCE(a.pending_disks, '{}')
		FROM devices d LEFT JOIN LATERAL (
			SELECT `+allocatedVCPUSQL+` AS vcpu,
				`+allocatedMemorySQL+` AS memory,
				`+allocatedDiskSQL+` AS disk,
				count(*) FILTER (WHERE s.guest_os = 2)::int AS macos,
				-- A create from a snapshot or template keeps the earlier rule: its
				-- disk is deducted until the agent reports its first update.
				COALESCE(sum(s.disk_gib) FILTER (WHERE s.agent_state = 1 AND s.revision_epoch = ''
					AND s.source_base_image IS NULL), 0)::bigint AS unreported,
				-- A base-image create is deducted until the stored free-disk sample
				-- lists it as set up (see scheduler.Device.PendingBaseImageCreates),
				-- whatever its lifecycle reports said. Both arrays use one order.
				array_agg(s.sandbox_id::text ORDER BY s.sandbox_id)
					FILTER (WHERE s.agent_state = 1 AND s.source_base_image IS NOT NULL) AS pending_ids,
				array_agg(s.disk_gib ORDER BY s.sandbox_id)
					FILTER (WHERE s.agent_state = 1 AND s.source_base_image IS NOT NULL) AS pending_disks
			FROM sandboxes s WHERE s.device_id = d.device_id AND s.agent_state IN (1, 2, 3, 4)
		) a ON true
		WHERE d.organization_id = $1 AND d.state <> $2 ORDER BY d.device_id`, orgID, int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (scheduler.Device, error) {
		var d scheduler.Device
		var state, host, arch, update int16
		var caps []byte
		limits := &ownsandv1.DeviceLimits{}
		alloc := &ownsandv1.DeviceAllocation{}
		var vcpuTotal int64
		var pendingIDs []string
		var pendingDisks []int64
		if err := row.Scan(&d.ID, &state, &host, &arch, &caps, &limits.VcpuCount, &limits.MemoryMib, &limits.DiskGib, &limits.VcpuOvercommitPercent,
			&update, &d.PendingIdleSince, &d.VersionRevoked, &vcpuTotal, &alloc.MemoryMib, &alloc.DiskGib, &alloc.MacosGuestCount, &d.UnreportedCreatingDiskGiB,
			&pendingIDs, &pendingDisks); err != nil {
			return scheduler.Device{}, err
		}
		if len(pendingIDs) != len(pendingDisks) {
			return scheduler.Device{}, fmt.Errorf("device %s: %d pending create IDs and %d disks", d.ID, len(pendingIDs), len(pendingDisks))
		}
		for i, id := range pendingIDs {
			d.PendingBaseImageCreates = append(d.PendingBaseImageCreates, scheduler.PendingCreate{SandboxID: id, DiskGiB: pendingDisks[i]})
		}
		d.Online = ownsandv1.DeviceState(state) == ownsandv1.DeviceState_DEVICE_STATE_ONLINE
		if s.Hub != nil {
			if live := s.Hub.Live(d.ID); live != nil {
				d.LiveChannel = true
				reading, _ := live.Value(placementKey{}).(placementReading)
				d.HostLoad, d.LoadTime, d.NewWorkPaused = reading.load, reading.at, reading.paused
			}
		}
		d.HostOS, d.Arch = ownsandv1.HostOs(host), ownsandv1.Arch(arch)
		if len(caps) > 0 {
			d.Capabilities = &ownsandv1.DeviceCapabilities{}
			if err := proto.Unmarshal(caps, d.Capabilities); err != nil {
				return scheduler.Device{}, err
			}
		}
		setAllocationVCPU(alloc, vcpuTotal)
		d.Limits, d.Allocation = limits, alloc
		d.UpdateState = ownsandv1.AgentUpdateState(update)
		d.MachineIdentifierReserved = reserved
		return d, nil
	})
}

// resolvedSource is the snapshot behind a snapshot or template source.
type resolvedSource struct {
	snapshot   *snapshotRow
	templateID string
	copies     []string
	parts      []*ownsandv1.SnapshotPart
}

func (s *Service) resolveSource(ctx context.Context, q db.Querier, orgID string, src *ownsandv1.SandboxSource) (*resolvedSource, error) {
	var res resolvedSource
	snapshotID := src.GetSnapshotId()
	if src.GetTemplateId() != "" {
		res.templateID = src.GetTemplateId()
		err := q.QueryRow(ctx, "SELECT snapshot_id::text FROM templates WHERE organization_id = $1 AND template_id = $2", orgID, res.templateID).Scan(&snapshotID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errNotFound("template")
		}
		if err != nil {
			return nil, err
		}
	}
	if snapshotID == "" {
		return nil, nil
	}
	if err := readSnapshotSource(ctx, q, orgID, snapshotID, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// readSnapshotSource reads the state, the export state, the original device,
// the copy list and the export manifest of one snapshot into res, in one
// statement snapshot. The verifier can change the export state and delete
// the manifest in one commit, and a state report can detach a copy in
// another, so one placement must use values that one committed read
// returned. The query takes no snapshot row lock, which keeps the rule that
// device locks come before snapshot locks. It returns a precondition error
// when the snapshot is not READY.
func readSnapshotSource(ctx context.Context, q db.Querier, orgID, snapshotID string, res *resolvedSource) error {
	const query = `SELECT ` + snapshotColumns + `,
		ARRAY(SELECT device_id::text FROM snapshot_copies WHERE snapshot_id = snapshots.snapshot_id),
		manifest.numbers, manifest.sizes, manifest.hashes
	FROM snapshots
	CROSS JOIN LATERAL (
		SELECT array_agg(part_number ORDER BY part_number) AS numbers,
			array_agg(size_bytes ORDER BY part_number) AS sizes,
			array_agg(sha256 ORDER BY part_number) AS hashes
		FROM snapshot_parts WHERE snapshot_id = snapshots.snapshot_id
	) AS manifest
	WHERE organization_id = $1 AND snapshot_id = $2`
	var copies []string
	var numbers []int32
	var sizes []int64
	var hashes [][]byte
	sn, err := scanSnapshot(q.QueryRow(ctx, query, orgID, snapshotID), &copies, &numbers, &sizes, &hashes)
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound("snapshot")
	}
	if err != nil {
		return err
	}
	if sn.pb.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		return errPrecondition("the snapshot is not ready")
	}
	var parts []*ownsandv1.SnapshotPart
	for i, number := range numbers {
		parts = append(parts, &ownsandv1.SnapshotPart{
			PartNumber: number, SizeBytes: sizes[i], Sha256: hashes[i],
		})
	}
	res.snapshot, res.copies, res.parts = sn, copies, parts
	return nil
}

// refreshPlacement re-reads the source snapshot after placementDevices has
// locked the device rows. A state report that was reconciling a device holds
// its device row and can detach the original or an imported copy
// (snapshots.device_id, snapshot_copies) before it commits, and the verifier
// can fail the export and delete its manifest. The placement view read before
// the wait can therefore name a copy that the device no longer has and an
// export that no longer exists. It replaces the snapshot, the copy list and
// the manifest of src with one committed read (readSnapshotSource), so the
// placement and the import command never mix an old export state or manifest
// with a new copy list.
func refreshPlacement(ctx context.Context, q db.Querier, orgID string, src *resolvedSource) error {
	var fresh resolvedSource
	if err := readSnapshotSource(ctx, q, orgID, src.snapshot.pb.GetSnapshotId(), &fresh); err != nil {
		return err
	}
	src.snapshot, src.copies, src.parts = fresh.snapshot, fresh.copies, fresh.parts
	return nil
}

// placementSnapshot is the scheduler view of the source snapshot. Build it
// again after refreshPlacement.
func placementSnapshot(src *resolvedSource) *scheduler.Snapshot {
	sn := src.snapshot.pb
	return &scheduler.Snapshot{
		ID: sn.GetSnapshotId(), DeviceID: sn.GetDeviceId(), CopyDeviceIDs: src.copies,
		Exported: sn.GetExportState() == ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED && len(src.parts) > 0,
		HostOS:   sn.GetHostOs(), Arch: sn.GetArch(), GuestOS: sn.GetGuestOs(), VCPUCount: sn.GetResources().GetVcpuCount(),
		MemoryMiB: sn.GetResources().GetMemoryMib(), DiskGiB: sn.GetResources().GetDiskGib(), NetworkMode: sn.GetNetworkMode(), HasMemoryState: sn.GetHasMemoryState(),
		MacOSHardwareModel: sn.GetMacosHardwareModel(),
	}
}

func schedulerCode(err error) error {
	var se *scheduler.Error
	if !errors.As(err, &se) {
		return err
	}
	return connect.NewError(connect.Code(se.Code), errors.New(se.Reason))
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
	if err := h.checkBilling(ctx, h.DB.Pool, canonicalID(orgID), restrictWhenBlocked); err != nil {
		return nil, err
	}
	if err := validate.CreateSandboxRequest(m); err != nil {
		return nil, errInvalid(err)
	}
	hashes, err := hashCreateSandbox(m)
	if err != nil {
		return nil, h.internal(ctx, "hash create request", err)
	}
	orgID = m.GetOrganizationId()
	network, _ := validate.NetworkMode(m.GetNetwork())
	// Check the idempotency key before placement or the live-channel check.
	if existing, err := h.lookupIdempotent(ctx, h.DB.Pool, orgID, m.GetIdempotencyKey(), hashes, h.now()); err != nil || existing != nil {
		if err != nil {
			return nil, h.internal(ctx, "create sandbox", err)
		}
		return connect.NewResponse(&ownsandv1.CreateSandboxResponse{Sandbox: existing.proto()}), nil
	}
	sandboxID := newID()
	keyCutoff := h.now()
	var src *resolvedSource
	var sreq scheduler.Request
	var created, replayed *sandboxRow
	var decision scheduler.Decision
	var limits *ownsandv1.DeviceLimits
	var reservationConn *hub.Conn
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		// An identical request may be reserving the same key right now.
		// Serialize on the key before any check that can reject placement.
		if err := lockSandboxCreateKey(ctx, tx, orgID, m.GetIdempotencyKey()); err != nil {
			return err
		}
		// Use the same cutoff for the locked lookup and the upsert so both
		// agree on whether an existing key has expired.
		existing, err := h.lookupIdempotent(ctx, tx, orgID, m.GetIdempotencyKey(), hashes, keyCutoff)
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
		sreq = scheduler.Request{
			VCPUCount: m.GetResources().GetVcpuCount(), MemoryMiB: m.GetResources().GetMemoryMib(), DiskGiB: m.GetResources().GetDiskGib(),
			NetworkMode: network, BaseImage: m.GetSource().GetBaseImage(),
			NoMaxTTL: m.GetMaxTtl() == nil, AllowTestRuntime: h.AllowTestRuntimePlacement,
			DeviceID: m.GetPlacement().GetDeviceId(), HostOS: m.GetPlacement().GetHostOs(), Arch: m.GetPlacement().GetArch(),
		}
		lineage := ""
		if src != nil {
			sn := src.snapshot.pb
			if m.GetResources().GetDiskGib() < sn.GetResources().GetDiskGib() {
				return errInvalidf("invalid resources.disk_gib: must be at least the snapshot's disk size")
			}
			sreq.GuestOS = sn.GetGuestOs()
			sreq.Snapshot = placementSnapshot(src)
			if sn.GetGuestOs() == ownsandv1.GuestOs_GUEST_OS_MACOS {
				lineage = src.snapshot.lineage
			}
		} else {
			sreq.GuestOS = guestOfBaseImage(sreq.BaseImage)
		}
		devices, err := h.placementDevices(ctx, tx, orgID, lineage)
		if err != nil {
			return err
		}
		if src != nil {
			// The wait for the device locks lets a concurrent state report
			// or the export verifier commit; place against one committed
			// read of the copy list, the export state and the manifest.
			if err := refreshPlacement(ctx, tx, orgID, src); err != nil {
				return err
			}
			sreq.Snapshot = placementSnapshot(src)
		}
		// Measure pending-idle age after the wait for the device locks.
		decision, err = scheduler.Place(sreq, devices, h.now())
		if err != nil {
			return schedulerCode(err)
		}
		// Capture the generation selected for this reservation before COMMIT.
		// A replacement channel owns its own state report.
		reservationConn = h.Hub.Live(decision.DeviceID)
		var hostOS ownsandv1.HostOs
		var arch ownsandv1.Arch
		for _, d := range devices {
			if d.ID == decision.DeviceID {
				limits, hostOS, arch = d.Limits, d.HostOS, d.Arch
			}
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
		createdAt := h.now()
		createdTime, createdRemainder := db.SplitTimestamp(createdAt)
		idleDeadline, idleRemainder := db.SplitTimestamp(createdAt.Add(idle))
		maxDeadline, maxRemainder := db.SplitTimestamp(createdAt.Add(maxTTL))
		if _, err := tx.Exec(ctx, `INSERT INTO sandboxes (sandbox_id, organization_id, device_id, agent_state, source_base_image, source_snapshot_id,
			source_template_id, resolved_snapshot_id, vcpu_count, memory_mib, disk_gib, guest_os, host_os, arch, network_mode, labels,
			idle_ttl_ms, max_ttl_ms, idle_ttl_ns, max_ttl_ns, idle_deadline, idle_deadline_ns_remainder, max_deadline, max_deadline_ns_remainder,
			machine_lineage, created_by_kind, created_by_id, create_time, create_time_ns_remainder, no_max_ttl)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29, $30)`,
			sandboxID, orgID, decision.DeviceID, int16(ownsandv1.SandboxState_SANDBOX_STATE_CREATING), base, srcSnapshot, srcTemplate, resolved,
			sreq.VCPUCount, sreq.MemoryMiB, sreq.DiskGiB, int16(sreq.GuestOS), int16(hostOS), int16(arch), int16(network), string(labels),
			idle.Milliseconds(), maxTTL.Milliseconds(), idle.Nanoseconds(), maxTTLNs, idleDeadline, idleRemainder, maxDeadline, maxRemainder,
			machine, int16(p.Kind), p.ID, createdTime, createdRemainder, noMaxTTL); err != nil {
			return err
		}
		expireTime, expireRemainder := db.SplitTimestamp(createdAt.Add(idempotencyLifetime))
		replaceCutoff, replaceCutoffRemainder := db.SplitTimestamp(keyCutoff)
		tag, err := tx.Exec(ctx, `INSERT INTO sandbox_create_keys (organization_id, idempotency_key, request_sha256, sandbox_id, expire_time, expire_time_ns_remainder)
			VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (organization_id, idempotency_key) DO UPDATE
			SET request_sha256 = EXCLUDED.request_sha256, sandbox_id = EXCLUDED.sandbox_id, expire_time = EXCLUDED.expire_time,
				expire_time_ns_remainder = EXCLUDED.expire_time_ns_remainder
			WHERE (sandbox_create_keys.expire_time, sandbox_create_keys.expire_time_ns_remainder) <= ($7, $8)`,
			orgID, m.GetIdempotencyKey(), hashes.canonical, sandboxID, expireTime, expireRemainder, replaceCutoff, replaceCutoffRemainder)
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
		existing, lerr := h.lookupIdempotent(ctx, h.DB.Pool, orgID, m.GetIdempotencyKey(), hashes, h.now())
		if lerr != nil || existing == nil {
			return nil, h.internal(ctx, "create sandbox", errors.Join(err, lerr))
		}
		return connect.NewResponse(&ownsandv1.CreateSandboxResponse{Sandbox: existing.proto()}), nil
	}
	if err != nil {
		rpcErr := h.internal(ctx, "create sandbox", err)
		if created != nil && !db.CommitRejected(err) {
			h.recoverUnsentReservation(ctx, reservationConn, orgID, m.GetIdempotencyKey(), sandboxID, decision.DeviceID, err)
		}
		return nil, rpcErr
	}
	if replayed != nil {
		return connect.NewResponse(&ownsandv1.CreateSandboxResponse{Sandbox: replayed.proto()}), nil
	}
	h.Logger.InfoContext(ctx, "sandbox_created", slog.String("sandbox_id", sandboxID), slog.String("device_id", decision.DeviceID),
		slog.Bool("no_max_ttl", m.GetMaxTtl() == nil), slog.Bool("memory_restore", decision.MemoryRestore), slog.Bool("import", decision.NeedsImport))

	cmd := &ownsandv1.CreateSandboxCommand{
		SandboxId:            sandboxID,
		Resources:            &ownsandv1.Resources{VcpuCount: sreq.VCPUCount, MemoryMib: sreq.MemoryMiB, DiskGib: sreq.DiskGiB},
		NetworkMode:          network,
		GuestOs:              sreq.GuestOS,
		IdleTtl:              m.GetIdleTtl(),
		MaxTtl:               m.GetMaxTtl(),
		CreateTime:           ts(created.CreateTime),
		MaxDeadline:          tsPtr(created.MaxDeadline),
		Limits:               limits,
		MemoryRestoreAllowed: decision.MemoryRestore,
	}
	if src == nil {
		cmd.Source = &ownsandv1.CreateSandboxCommand_BaseImage{BaseImage: sreq.BaseImage}
	} else {
		cmd.Source = &ownsandv1.CreateSandboxCommand_SnapshotId{SnapshotId: src.snapshot.pb.GetSnapshotId()}
	}
	info := commandInfo{kind: cmdCreateSandbox, orgID: orgID, sandboxID: sandboxID}
	conn := reservationConn
	var sendErr error
	switch {
	case conn == nil:
		sendErr = hub.ErrChannelClosed
	case decision.NeedsImport:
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
	hashes, err := hashCreateSandbox(m)
	if err != nil {
		return nil, h.internal(ctx, "hash create request", err)
	}
	sb, err := h.lookupIdempotent(ctx, h.DB.Pool, m.GetOrganizationId(), m.GetIdempotencyKey(), hashes, h.now())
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
const shownStateSQL = `(CASE WHEN s.agent_state IN (5, 6) THEN s.agent_state WHEN COALESCE(d.state, 3) <> 1 THEN 7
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
	where := []string{"s.organization_id = $1", "s.sandbox_id > $2"}
	args := []any{orgID, afterKey(after)}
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
	rawSandboxID := req.Msg.GetSandboxId()
	var sb *sandboxRow
	var sandboxID string
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		p, _, err := h.authorize(ctx, tx, orgID, authz.ActionUseSandboxes)
		if err != nil {
			return err
		}
		sandboxID, err = normalizeID("sandbox_id", rawSandboxID)
		if err != nil {
			return err
		}
		sb, err = loadSandbox(ctx, tx, orgID, sandboxID, true)
		if err != nil || isTerminal(sb.AgentState) {
			return err
		}
		if !sb.DeletePending {
			if _, err := tx.Exec(ctx, `UPDATE sandboxes SET delete_pending = true, delete_end_reason = $2, delete_actor_kind = $3, delete_actor_id = $4
				WHERE sandbox_id = $1`, sandboxID, int16(ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER), int16(p.Kind), p.ID); err != nil {
				return err
			}
		}
		// Any instance can request dispatch by the lease holder. A retry
		// writes the same event and preserves the original delete intent.
		return events.Write(ctx, tx, events.Event{Kind: events.KindSandboxDeleteRequested, OrganizationID: orgID, SandboxID: sandboxID, DeviceID: sb.DeviceID})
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

// pauseOrResume runs PauseSandbox (pause true) or ResumeSandbox.
// ResumeSandbox is rejected while billing blocks the organization.
//
// A caller's pause removes the billing pause mark, so a sandbox that a caller
// paused stays paused after a billing recovery. It is the only way to take the
// ownership from billing, which otherwise keeps its mark until the sandbox
// ends (see BillingEnforcer.resume). The ordering lock serializes caller
// pauses with automatic resume dispatch on all instances. Even after the
// command wait expires, an unresolved resume prevents caller adoption and
// an unresolved caller pause prevents automatic billing actions.
func (h SandboxHandler) pauseOrResume(ctx context.Context, rawOrgID, rawSandboxID string, pause bool) (*ownsandv1.Sandbox, error) {
	orgID, err := normalizeID("organization_id", rawOrgID)
	if err != nil {
		return nil, err
	}
	if _, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionUseSandboxes); err != nil {
		return nil, err
	}
	if !pause {
		if err := h.checkBilling(ctx, h.DB.Pool, orgID, restrictWhenBlocked); err != nil {
			return nil, err
		}
	}
	sandboxID, err := normalizeID("sandbox_id", rawSandboxID)
	if err != nil {
		return nil, err
	}
	if !pause {
		sb, err := h.pauseOrResumeSandbox(ctx, orgID, sandboxID, false, pauseOrResumeHooks{})
		if err != nil {
			return nil, err
		}
		return sb.proto(), nil
	}
	// The ordering lock is only taken for a sandbox of the caller's
	// organization, so a caller cannot make another organization's pause or
	// resume wait.
	if _, err := loadSandbox(ctx, h.DB.Pool, orgID, sandboxID, false); err != nil {
		return nil, h.internal(ctx, "load sandbox", err)
	}
	var sb *sandboxRow
	err = h.withSandboxOrderCaller(ctx, orgID, sandboxID, func(conn *pgx.Conn) error {
		_, pending, err := pendingSandboxCommands(ctx, conn, orgID, sandboxID)
		if err != nil {
			return h.internal(ctx, "check pending billing resume", err)
		}
		if pending != "" {
			return errUnavailable("an automatic billing resume is still unresolved; retry the pause")
		}
		sb, err = h.pauseOrResumeSandbox(ctx, orgID, sandboxID, true, pauseOrResumeHooks{
			enqueue: func(commandID string, send func() error) error {
				return h.enqueueCallerPause(ctx, conn, orgID, sandboxID, commandID, send)
			},
		})
		return err
	})
	var lockErr *orderLockError
	if errors.As(err, &lockErr) {
		return nil, h.internal(ctx, "order pause sandbox", lockErr.err)
	}
	if err != nil {
		return nil, err
	}
	return sb.proto(), nil
}

const callerPauseFinishTimeout = 5 * time.Second

var errSandboxCommandUnconfirmed = errors.New("the agent did not confirm the sandbox command")

type pauseOrResumeHooks struct {
	// billingPeriod guards dispatch for a scheduled billing pass.
	billingPeriod *lease.Period
	// beforeSend rechecks billing eligibility. errBillingStale drops obsolete
	// work and passes through to the worker.
	beforeSend func() error
	// enqueue wraps the send for durable billing ownership and resume tracking.
	enqueue func(commandID string, send func() error) error
}

// pauseOrResumeCommandWait returns how long pauseOrResumeSandbox waits for the
// agent result: Timing.CommandWait, unless a test set a one-shot override with
// nextCommandWait, which this call consumes.
func (s *Service) pauseOrResumeCommandWait() time.Duration {
	if d := s.nextCommandWait.Swap(nil); d != nil {
		return *d
	}
	return s.Timing.CommandWait
}

// commandConfirmationWait is the confirmation deadline of one pause or resume
// command.
type commandConfirmationWait struct {
	// expired reports whether the deadline passed.
	expired func() bool
	// timer receives when the deadline passed.
	timer <-chan time.Time
	// observe runs before the waiter looks at the result and the timer.
	observe func()
}

// startCommandConfirmationWait starts the confirmation deadline of one command.
// The caller runs stop when it no longer needs the wait.
func (s *Service) startCommandConfirmationWait() (wait commandConfirmationWait, stop func()) {
	if w := s.nextConfirmationWait.Swap(nil); w != nil {
		return *w, func() {}
	}
	d := s.pauseOrResumeCommandWait()
	deadline := time.Now().Add(d)
	timer := time.NewTimer(d)
	return commandConfirmationWait{
		expired: func() bool { return !time.Now().Before(deadline) },
		timer:   timer.C,
		observe: func() {},
	}, func() { timer.Stop() }
}

// pauseOrResumeSandbox pauses (pause true) or resumes an authorized sandbox
// through its device's agent channel and waits up to the command wait for
// the result. orgID and sandboxID must be canonical. A resume first reserves the
// vCPUs and memory of the sandbox; see withResumeReservation.
func (s *Service) pauseOrResumeSandbox(ctx context.Context, orgID, sandboxID string, pause bool, hooks pauseOrResumeHooks) (*sandboxRow, error) {
	sb, err := loadSandbox(ctx, s.DB.Pool, orgID, sandboxID, false)
	if err != nil {
		return nil, s.internal(ctx, "load sandbox", err)
	}
	from, to, rpc := ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, "PauseSandbox"
	info := commandInfo{kind: cmdPauseSandbox, orgID: orgID, sandboxID: sandboxID}
	cmd := &ownsandv1.AgentCommand{CommandId: newID(), Command: &ownsandv1.AgentCommand_PauseSandbox{PauseSandbox: &ownsandv1.PauseSandboxCommand{SandboxId: sandboxID}}}
	if !pause {
		from, to, rpc = to, from, "ResumeSandbox"
		info.kind = cmdResumeSandbox
		cmd.Command = &ownsandv1.AgentCommand_ResumeSandbox{ResumeSandbox: &ownsandv1.ResumeSandboxCommand{SandboxId: sandboxID}}
	}
	state, _ := sb.shownState()
	// The stored state can still match the target after a failed runtime
	// rollback. Even a same-state request needs confirmation from the agent.
	if state != from && state != to {
		return nil, stateErr(state, rpc)
	}
	conn := s.Hub.Live(sb.DeviceID)
	if conn == nil {
		return nil, errUnavailable("the sandbox's device has no live agent channel")
	}
	if hooks.beforeSend != nil {
		if err := hooks.beforeSend(); err != nil {
			if errors.Is(err, errBillingStale) {
				return nil, err
			}
			return nil, s.internal(ctx, "prepare "+rpc, err)
		}
	}
	wait := s.Hub.Commands.Register(cmd.CommandId)
	defer s.Hub.Commands.Cancel(cmd.CommandId)
	send := func() error {
		if _, err := s.sendBillingCommand(ctx, conn, hooks.billingPeriod, info, cmd); err != nil {
			// A caller whose context ended while the send waited for queue
			// space did not lose the channel: report the caller's error, like
			// the result wait below, and leave the channel open.
			if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) && !errors.Is(err, hub.ErrChannelClosed) {
				return ctxErr
			}
			return errUnavailable("the agent channel closed")
		}
		return nil
	}
	enqueue := send
	if hooks.enqueue != nil {
		enqueue = func() error { return hooks.enqueue(cmd.CommandId, send) }
	}
	if !pause {
		queue := enqueue
		enqueue = func() error { return s.withResumeReservation(ctx, conn, orgID, sandboxID, cmd.CommandId, queue) }
	}
	if err := enqueue(); err != nil {
		return nil, err
	}
	confirmation, stop := s.startCommandConfirmationWait()
	defer stop()
	// The deadline applies to the delivery of the result, not to the time at
	// which this goroutine sees it.
	s.Hub.Commands.LimitDelivery(cmd.CommandId, confirmation.expired)
	confirmation.observe()
	var res *ownsandv1.AgentCommandResult
	select {
	case res = <-wait:
	case <-confirmation.timer:
		// A result that was delivered in time can be ready together with the
		// timer. Cancel orders this read after any delivery in progress.
		s.Hub.Commands.Cancel(cmd.CommandId)
		select {
		case res = <-wait:
		default:
			return nil, connect.NewError(connect.CodeUnavailable, fmt.Errorf("%s timed out: %w", rpc, errSandboxCommandUnconfirmed))
		}
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-conn.Done():
		return nil, connect.NewError(connect.CodeUnavailable, fmt.Errorf("%s channel closed: %w", rpc, errSandboxCommandUnconfirmed))
	}
	if e := res.GetError(); e != nil {
		code := connect.Code(e.GetCode())
		if code < connect.CodeCanceled || code > connect.CodeUnauthenticated {
			code = connect.CodeInternal
		}
		return nil, connect.NewError(code, fmt.Errorf("%s: %s", rpc, e.GetMessage()))
	}
	entry := res.GetSandbox().GetSandbox()
	rev := entry.GetRevision()
	if canonicalUUID(entry.GetSandboxId()) != sandboxID || entry.GetState() != to || !uuidv7.Valid(rev.GetEpoch()) {
		return nil, errUnavailable("the agent did not confirm the requested sandbox state")
	}
	sb, err = loadSandbox(ctx, s.DB.Pool, orgID, sandboxID, false)
	if err != nil {
		return nil, s.internal(ctx, "load sandbox", err)
	}
	state, _ = sb.shownState()
	if state != to && state != from {
		return nil, stateErr(state, rpc)
	}
	if state != to || compareRevision(canonicalUUID(sb.Epoch), sb.Counter, canonicalUUID(rev.GetEpoch()), rev.GetCounter()) < 0 {
		return nil, errUnavailable("the requested sandbox state is no longer current or has not been recorded")
	}
	return sb, nil
}

func (h SandboxHandler) PauseSandbox(ctx context.Context, req *connect.Request[ownsandv1.PauseSandboxRequest]) (*connect.Response[ownsandv1.PauseSandboxResponse], error) {
	sb, err := h.pauseOrResume(ctx, req.Msg.GetOrganizationId(), req.Msg.GetSandboxId(), true)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&ownsandv1.PauseSandboxResponse{Sandbox: sb}), nil
}

func (h SandboxHandler) ResumeSandbox(ctx context.Context, req *connect.Request[ownsandv1.ResumeSandboxRequest]) (*connect.Response[ownsandv1.ResumeSandboxResponse], error) {
	sb, err := h.pauseOrResume(ctx, req.Msg.GetOrganizationId(), req.Msg.GetSandboxId(), false)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&ownsandv1.ResumeSandboxResponse{Sandbox: sb}), nil
}
