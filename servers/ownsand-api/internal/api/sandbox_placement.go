// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/scheduler"
)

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
		alloc.VcpuTotalCount = &vcpuTotal
		d.Limits, d.Allocation = limits, alloc
		d.UpdateState = ownsandv1.AgentUpdateState(update)
		d.MachineIdentifierReserved = reserved
		return d, nil
	})
}

// resolvedSource is the snapshot behind a snapshot or template source.
type resolvedSource struct {
	snapshotID string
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
	res.snapshotID = snapshotID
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
	if err := readSnapshotSource(ctx, q, orgID, src.snapshotID, &fresh); err != nil {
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
		Exported: sn.GetExportState() == ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED && src.snapshot.exportCommandID != "" && len(src.parts) > 0,
		HostOS:   sn.GetHostOs(), Arch: sn.GetArch(), GuestOS: sn.GetGuestOs(), VCPUCount: sn.GetResources().GetVcpuCount(),
		MemoryMiB: sn.GetResources().GetMemoryMib(), DiskGiB: sn.GetResources().GetDiskGib(), NetworkMode: sn.GetNetworkMode(), HasMemoryState: sn.GetHasMemoryState(),
		MacOSHardwareModel: sn.GetMacosHardwareModel(),
	}
}

// schedulerCode converts a placement error to the Connect error of
// CreateSandbox. An UNAVAILABLE refusal also carries NO_DEVICE_AVAILABLE, so
// a caller can tell it from a lost reply: the refusal rolls back the
// reservation transaction. Use it only for errors before the reservation.
func schedulerCode(err error) error {
	var se *scheduler.Error
	if !errors.As(err, &se) {
		return err
	}
	e := connect.NewError(connect.Code(se.Code), errors.New(se.Reason))
	if se.Code == ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		if d, err := connect.NewErrorDetail(&ownsandv1.ErrorDetail{
			Code:                   se.Code,
			Message:                se.Reason,
			PlacementFailureReason: ownsandv1.PlacementFailureReason_PLACEMENT_FAILURE_REASON_NO_DEVICE_AVAILABLE,
		}); err == nil {
			e.AddDetail(d)
		}
	}
	return e
}
