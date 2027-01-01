// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/internal/prototime"
	"github.com/delinoio/mono/servers/ownsand-api/internal/authz"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
)

// SnapshotHandler serves SnapshotService.
type SnapshotHandler struct{ *Service }

var _ ownsandv1connect.SnapshotServiceHandler = SnapshotHandler{}

const snapshotColumns = `snapshot_id::text, organization_id::text, source_sandbox_id::text, COALESCE(device_id::text, ''), state, export_state,
	guest_os, host_os, arch, vcpu_count, memory_mib, disk_gib, network_mode, has_memory_state, size_bytes, COALESCE(macos_hardware_model, ''::bytea),
	COALESCE(machine_lineage::text, ''), created_by_kind, created_by_id, create_time,
	COALESCE(export_command_id::text, ''), COALESCE(export_channel_id::text, ''), COALESCE(export_device_id::text, ''), export_started_at`

type snapshotRow struct {
	pb      *ownsandv1.Snapshot
	lineage string
	// exportCommandID is the command ID of the latest export attempt; it is
	// also the attempt ID in the part keys. An empty ID cannot address exported parts.
	exportCommandID string
	// exportChannelID is the ID of the agent channel that received the
	// command of the latest export attempt.
	exportChannelID string
	// exportDeviceID is the device whose agent channel exportChannelID is:
	// the device that runs the latest export attempt. It differs from the
	// original device (pb.DeviceId) when the attempt runs on an imported
	// copy. It is empty for rows that no attempt named an owner device for.
	exportDeviceID  string
	exportStartedAt *time.Time
}

func scanSnapshot(row pgx.Row, extraDest ...any) (*snapshotRow, error) {
	var sn ownsandv1.Snapshot
	var state, export, guest, host, arch, network, kind int16
	var createdBy, lineage, exportCommand, exportChannel, exportDevice string
	var created time.Time
	var started *time.Time
	var res ownsandv1.Resources
	dest := []any{&sn.SnapshotId, &sn.OrganizationId, &sn.SourceSandboxId, &sn.DeviceId, &state, &export, &guest, &host, &arch,
		&res.VcpuCount, &res.MemoryMib, &res.DiskGib, &network, &sn.HasMemoryState, &sn.SizeBytes, &sn.MacosHardwareModel, &lineage,
		&kind, &createdBy, &created, &exportCommand, &exportChannel, &exportDevice, &started}
	if err := row.Scan(append(dest, extraDest...)...); err != nil {
		return nil, err
	}
	sn.State = ownsandv1.SnapshotState(state)
	sn.ExportState = ownsandv1.SnapshotExportState(export)
	sn.GuestOs = ownsandv1.GuestOs(guest)
	sn.HostOs = ownsandv1.HostOs(host)
	sn.Arch = ownsandv1.Arch(arch)
	sn.Resources = &res
	sn.NetworkMode = ownsandv1.NetworkMode(network)
	sn.CreatedBy = principalProto(kind, createdBy)
	sn.CreateTime = prototime.Timestamp(created)
	if len(sn.MacosHardwareModel) == 0 {
		sn.MacosHardwareModel = nil
	}
	return &snapshotRow{pb: &sn, lineage: lineage, exportCommandID: exportCommand, exportChannelID: exportChannel, exportDeviceID: exportDevice, exportStartedAt: started}, nil
}

func loadSnapshot(ctx context.Context, q db.Querier, orgID, snapshotID string, lock bool) (*snapshotRow, error) {
	if lock {
		return loadSnapshotLocked(ctx, q, orgID, snapshotID, " FOR UPDATE")
	}
	return loadSnapshotLocked(ctx, q, orgID, snapshotID, "")
}

// loadSnapshotShared loads a snapshot row with FOR SHARE: the row cannot be
// deleted or updated until the transaction ends, while other FOR SHARE
// readers proceed.
func loadSnapshotShared(ctx context.Context, q db.Querier, orgID, snapshotID string) (*snapshotRow, error) {
	return loadSnapshotLocked(ctx, q, orgID, snapshotID, " FOR SHARE")
}

func loadSnapshotLocked(ctx context.Context, q db.Querier, orgID, snapshotID, lockClause string) (*snapshotRow, error) {
	sql := "SELECT " + snapshotColumns + " FROM snapshots WHERE organization_id = $1 AND snapshot_id = $2" + lockClause
	sn, err := scanSnapshot(q.QueryRow(ctx, sql, orgID, snapshotID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNotFound("snapshot")
	}
	return sn, err
}

// stateErr applies the sandbox state rule of a table row: unavailable for
// UNREACHABLE and failed_precondition for the other states.
func stateErr(state ownsandv1.SandboxState, rpc string) error {
	if state == ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE {
		return errUnavailable("the sandbox's device is offline")
	}
	return errPrecondition(fmt.Sprintf("%s is not allowed in state %s", rpc, state))
}

// snapshotFailTimeout bounds the database update that ends a snapshot or
// export attempt whose command could not be queued. The request context
// cannot be used for it because its end is a common cause of the failure.
const snapshotFailTimeout = 5 * time.Second

func (h SnapshotHandler) CreateSnapshot(ctx context.Context, req *connect.Request[ownsandv1.CreateSnapshotRequest]) (*connect.Response[ownsandv1.CreateSnapshotResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	p, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionUseSandboxes)
	if err != nil {
		return nil, err
	}
	if err := h.checkBilling(ctx, h.DB.Pool, orgID, restrictWhenBlocked); err != nil {
		return nil, err
	}
	sandboxID, err := normalizeID("sandbox_id", req.Msg.GetSandboxId())
	if err != nil {
		return nil, err
	}
	var snap *snapshotRow
	var conn *hub.Conn
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		// Lock the organization row before the sandbox row, as
		// DeleteOrganization does: the snapshot insert takes FOR KEY SHARE
		// on it through its foreign key.
		if err := lockOrganizationShare(ctx, tx, orgID); err != nil {
			return err
		}
		sb, err := loadSandbox(ctx, tx, orgID, sandboxID, true)
		if err != nil {
			return err
		}
		state, _ := sb.shownState()
		if state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING && state != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
			return stateErr(state, "CreateSnapshot")
		}
		conn = h.Hub.Live(sb.DeviceID)
		if conn == nil {
			return errUnavailable("the sandbox's device has no live agent channel")
		}
		id := newID()
		lineage := any(nil)
		if sb.GuestOS == ownsandv1.GuestOs_GUEST_OS_MACOS {
			lineage = sb.ID
			if sb.MachineLineage != "" {
				lineage = sb.MachineLineage
			}
		}
		snap, err = scanSnapshot(tx.QueryRow(ctx, `INSERT INTO snapshots (snapshot_id, organization_id, source_sandbox_id, device_id, state, export_state,
			guest_os, host_os, arch, vcpu_count, memory_mib, disk_gib, network_mode, machine_lineage, created_by_kind, created_by_id, create_time)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17) RETURNING `+snapshotColumns,
			id, orgID, sb.ID, sb.DeviceID, int16(ownsandv1.SnapshotState_SNAPSHOT_STATE_CREATING), int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_NOT_EXPORTED),
			int16(sb.GuestOS), int16(sb.HostOS), int16(sb.Arch), sb.VCPUCount, sb.MemoryMiB, sb.DiskGiB, int16(sb.NetworkMode), lineage, int16(p.Kind), p.ID, h.now()))
		return err
	})
	if err != nil {
		// A returned snapshot means the INSERT callback succeeded and the
		// error came from COMMIT. Recover before returning the original error.
		if snap != nil && db.IsCommitOutcomeUnknown(err) {
			h.recoverSnapshotCreateCommit(ctx, conn, orgID, sandboxID, snap.pb.GetSnapshotId(), err)
		}
		return nil, h.internal(ctx, "create snapshot", err)
	}
	if _, err := h.sendCommand(ctx, conn, commandInfo{kind: cmdCreateSnapshot, orgID: orgID, sandboxID: snap.pb.GetSourceSandboxId(), snapshotID: snap.pb.GetSnapshotId()},
		&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSnapshot{CreateSnapshot: &ownsandv1.CreateSnapshotCommand{
			SnapshotId: snap.pb.GetSnapshotId(), SandboxId: snap.pb.GetSourceSandboxId(),
		}}}); err != nil {
		// The send failed before the command was queued, often because the
		// request context ended, so the failure transition must not use it.
		// It acts only while the record is still CREATING, so it never
		// overwrites a state that another writer set. A transient database
		// error is retried inside Timing.CreateFailTimeout; a failure that
		// remains closes conn while it is the current channel, so that the
		// state report of the replacement channel settles the CREATING
		// record. The response stays unavailable either way.
		var applied bool
		attempts, channelClosed, execErr := h.failUnsentCreate(ctx, conn, "snapshot_create_fail_transition_retry",
			[]any{slog.String("snapshot_id", snap.pb.GetSnapshotId()), slog.String("channel_id", conn.ID)},
			func(dbCtx context.Context) error {
				tag, err := h.DB.Pool.Exec(dbCtx, "UPDATE snapshots SET state = $2 WHERE snapshot_id = $1 AND state = $3", snap.pb.GetSnapshotId(),
					int16(ownsandv1.SnapshotState_SNAPSHOT_STATE_FAILED), int16(ownsandv1.SnapshotState_SNAPSHOT_STATE_CREATING))
				applied = err == nil && tag.RowsAffected() > 0
				return err
			})
		attrs := []any{slog.String("snapshot_id", snap.pb.GetSnapshotId()), slog.String("channel_id", conn.ID), slog.Any("send_error", err),
			slog.Bool("applied", applied), slog.Int("attempts", attempts)}
		if execErr != nil {
			h.Logger.ErrorContext(ctx, "snapshot_create_fail_transition_failed", append(attrs, slog.Bool("channel_closed", channelClosed), slog.Any("error", execErr))...)
		} else {
			h.Logger.WarnContext(ctx, "snapshot_create_send_failed", attrs...)
		}
		return nil, errUnavailable("the agent channel closed")
	}
	return connect.NewResponse(&ownsandv1.CreateSnapshotResponse{Snapshot: snap.pb}), nil
}

// recoverSnapshotCreateCommit settles a possibly committed insert whose
// command was never sent. A missing or already settled record is resolved.
func (s *Service) recoverSnapshotCreateCommit(ctx context.Context, conn *hub.Conn, orgID, sandboxID, snapshotID string, commitErr error) {
	attrs := []any{slog.String("snapshot_id", snapshotID), slog.String("channel_id", conn.ID)}
	var applied bool
	attempts, channelClosed, err := s.failUnsentCreate(ctx, conn, "snapshot_create_fail_transition_retry", attrs, func(dbCtx context.Context) error {
		applied = false
		return s.DB.InTx(dbCtx, func(tx pgx.Tx) error {
			if err := lockOrganizationShare(dbCtx, tx, orgID); err != nil {
				if connect.CodeOf(err) == connect.CodeNotFound {
					return nil // Deleting the organization also deletes its snapshots.
				}
				return err
			}
			// Wait on the same source row as the INSERT transaction. A
			// snapshot lookup could miss that transaction's uncommitted row.
			var locked int
			err := tx.QueryRow(dbCtx, "SELECT 1 FROM sandboxes WHERE organization_id = $1 AND sandbox_id = $2 FOR UPDATE", orgID, sandboxID).Scan(&locked)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			// A snapshot can outlive its source sandbox. This statement gets
			// a fresh read-committed view after the source lock wait.
			tag, err := tx.Exec(dbCtx, "UPDATE snapshots SET state = $3 WHERE organization_id = $1 AND snapshot_id = $2 AND state = $4",
				orgID, snapshotID, int16(ownsandv1.SnapshotState_SNAPSHOT_STATE_FAILED), int16(ownsandv1.SnapshotState_SNAPSHOT_STATE_CREATING))
			applied = tag.RowsAffected() > 0
			return err
		})
	})
	attrs = append(attrs, slog.Any("commit_error", commitErr), slog.Bool("applied", err == nil && applied),
		slog.Int("attempts", attempts), slog.Bool("channel_closed", channelClosed))
	if err != nil {
		s.Logger.ErrorContext(ctx, "snapshot_create_fail_transition_failed", append(attrs, slog.Any("error", err))...)
	} else {
		s.Logger.WarnContext(ctx, "snapshot_create_commit_failed", attrs...)
	}
}

// applySnapshotResult retries database errors because the agent sends the
// result once and the server already removed the command record. Both writes
// act only on a CREATING row. A successful result for a missing row triggers
// local copy deletion after the transaction commits. If the result stays
// unapplied, the server closes the current channel so the replacement
// channel's state report can reconcile the snapshot.
func (s *Service) applySnapshotResult(ctx context.Context, conn *hub.Conn, info commandInfo, res *ownsandv1.AgentCommandResult) error {
	var missing bool
	err := s.applyResultWithRetry(ctx, conn, resultApplyEvents{
		retry:     "snapshot_result_apply_retry",
		recovered: "snapshot_result_apply_recovered",
		abandoned: "snapshot_result_apply_abandoned",
	}, errSnapshotResultNotApplied, []any{slog.String("snapshot_id", info.snapshotID), slog.String("command_id", res.GetCommandId())},
		func(dbCtx context.Context) error {
			var err error
			missing, err = s.applySnapshotResultOnce(dbCtx, info, res)
			return err
		})
	if err == nil && missing {
		s.Logger.InfoContext(ctx, "snapshot_create_result_late", slog.String("snapshot_id", info.snapshotID),
			slog.String("device_id", conn.DeviceID), slog.String("channel_id", conn.ID), slog.String("command_id", res.GetCommandId()))
		s.sendDeleteSnapshot(ctx, conn, info.orgID, info.snapshotID)
	}
	return err
}

// errSnapshotResultNotApplied is the cause that closes a channel whose
// create-snapshot result could not be applied.
var errSnapshotResultNotApplied = errors.New("the create-snapshot result could not be applied")

// applySnapshotResultOnce reports whether a successful create has no snapshot row.
func (s *Service) applySnapshotResultOnce(ctx context.Context, info commandInfo, res *ownsandv1.AgentCommandResult) (bool, error) {
	entry := res.GetCreateSnapshot().GetSnapshot()
	if res.GetError() != nil || entry == nil {
		_, err := s.DB.Pool.Exec(ctx, "UPDATE snapshots SET state = $2 WHERE snapshot_id = $1 AND state = $3", info.snapshotID,
			int16(ownsandv1.SnapshotState_SNAPSHOT_STATE_FAILED), int16(ownsandv1.SnapshotState_SNAPSHOT_STATE_CREATING))
		return false, err
	}
	var missing bool
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		applied, err := s.applySnapshotEntryTx(ctx, tx, info.snapshotID, entry)
		if err != nil || applied {
			return err
		}
		// The guarded update also skips rows that another writer settled
		// and results with an unrecognized state.
		return tx.QueryRow(ctx, "SELECT NOT EXISTS (SELECT 1 FROM snapshots WHERE snapshot_id = $1)", info.snapshotID).Scan(&missing)
	})
	return missing, err
}

func (h SnapshotHandler) GetSnapshot(ctx context.Context, req *connect.Request[ownsandv1.GetSnapshotRequest]) (*connect.Response[ownsandv1.GetSnapshotResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	if _, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionUseSandboxes); err != nil {
		return nil, err
	}
	snapshotID, err := normalizeID("snapshot_id", req.Msg.GetSnapshotId())
	if err != nil {
		return nil, err
	}
	sn, err := loadSnapshot(ctx, h.DB.Pool, orgID, snapshotID, false)
	if err != nil {
		return nil, h.internal(ctx, "get snapshot", err)
	}
	return connect.NewResponse(&ownsandv1.GetSnapshotResponse{Snapshot: sn.pb}), nil
}

func (h SnapshotHandler) ListSnapshots(ctx context.Context, req *connect.Request[ownsandv1.ListSnapshotsRequest]) (*connect.Response[ownsandv1.ListSnapshotsResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	if _, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionUseSandboxes); err != nil {
		return nil, err
	}
	limit, after, err := pageArgs(req.Msg.GetPageSize(), req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	where := []string{"organization_id = $1", "snapshot_id > $2"}
	args := []any{orgID, afterKey(after)}
	if req.Msg.SandboxId != nil {
		sandboxID, err := normalizeID("sandbox_id", req.Msg.GetSandboxId())
		if err != nil {
			return nil, err
		}
		args = append(args, sandboxID)
		where = append(where, fmt.Sprintf("source_sandbox_id = $%d", len(args)))
	}
	if req.Msg.DeviceId != nil {
		deviceID, err := normalizeID("device_id", req.Msg.GetDeviceId())
		if err != nil {
			return nil, err
		}
		args = append(args, deviceID)
		where = append(where, fmt.Sprintf("device_id = $%d", len(args)))
	}
	args = append(args, limit)
	rows, err := h.DB.Pool.Query(ctx, "SELECT "+snapshotColumns+" FROM snapshots WHERE "+strings.Join(where, " AND ")+fmt.Sprintf(" ORDER BY snapshot_id LIMIT $%d", len(args)), args...)
	if err != nil {
		return nil, h.internal(ctx, "list snapshots", err)
	}
	resp := &ownsandv1.ListSnapshotsResponse{}
	resp.Snapshots, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*ownsandv1.Snapshot, error) {
		sn, err := scanSnapshot(row)
		if err != nil {
			return nil, err
		}
		return sn.pb, nil
	})
	if err != nil {
		return nil, h.internal(ctx, "list snapshots", err)
	}
	last := ""
	if n := len(resp.Snapshots); n > 0 {
		last = resp.Snapshots[n-1].GetSnapshotId()
	}
	resp.NextPageToken = nextPageToken(len(resp.Snapshots), limit, last)
	return connect.NewResponse(resp), nil
}

func (h SnapshotHandler) DeleteSnapshot(ctx context.Context, req *connect.Request[ownsandv1.DeleteSnapshotRequest]) (*connect.Response[ownsandv1.DeleteSnapshotResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	if _, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionUseSandboxes); err != nil {
		return nil, h.internal(ctx, "delete snapshot", err)
	}
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		snapshotID, err := normalizeID("snapshot_id", req.Msg.GetSnapshotId())
		if err != nil {
			return err
		}
		if err := lockOrganizationShare(ctx, tx, orgID); err != nil {
			return err
		}
		sn, err := loadSnapshot(ctx, tx, orgID, snapshotID, true)
		if err != nil {
			return err
		}
		var templates bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM templates WHERE snapshot_id = $1)", sn.pb.GetSnapshotId()).Scan(&templates); err != nil {
			return err
		}
		if templates {
			return errPrecondition("a template references the snapshot")
		}
		if err := checkPoolReferences(ctx, tx, orgID, snapshotID, ""); err != nil {
			return err
		}
		return h.deleteSnapshotRecordTx(ctx, tx, orgID, sn.pb.GetSnapshotId())
	})
	if err != nil {
		return nil, h.internal(ctx, "delete snapshot", err)
	}
	h.notify()
	return connect.NewResponse(&ownsandv1.DeleteSnapshotResponse{}), nil
}

const templateColumns = `template_id::text, organization_id::text, name, snapshot_id::text, created_by_kind, created_by_id, create_time`

func scanTemplate(row pgx.Row) (*ownsandv1.Template, error) {
	var t ownsandv1.Template
	var kind int16
	var createdBy string
	var created time.Time
	if err := row.Scan(&t.TemplateId, &t.OrganizationId, &t.Name, &t.SnapshotId, &kind, &createdBy, &created); err != nil {
		return nil, err
	}
	t.CreatedBy = principalProto(kind, createdBy)
	t.CreateTime = prototime.Timestamp(created)
	return &t, nil
}

func (h SnapshotHandler) CreateTemplate(ctx context.Context, req *connect.Request[ownsandv1.CreateTemplateRequest]) (*connect.Response[ownsandv1.CreateTemplateResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	p, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionUseSandboxes)
	if err != nil {
		return nil, h.internal(ctx, "create template", err)
	}
	var t *ownsandv1.Template
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := h.checkBilling(ctx, tx, orgID, restrictWhenBlocked); err != nil {
			return err
		}
		snapshotID, err := normalizeID("snapshot_id", req.Msg.GetSnapshotId())
		if err != nil {
			return err
		}
		if err := validateName("name", req.Msg.GetName()); err != nil {
			return err
		}
		// Lock the organization row before the snapshot row, as
		// DeleteOrganization does: the template insert takes FOR KEY SHARE
		// on it through its foreign key.
		if err := lockOrganizationShare(ctx, tx, orgID); err != nil {
			return err
		}
		sn, err := loadSnapshot(ctx, tx, orgID, snapshotID, true)
		if err != nil {
			return err
		}
		if sn.pb.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
			return errPrecondition("only a ready snapshot can back a template")
		}
		t, err = scanTemplate(tx.QueryRow(ctx, `INSERT INTO templates (template_id, organization_id, name, snapshot_id, created_by_kind, created_by_id, create_time)
			VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING `+templateColumns, newID(), orgID, req.Msg.GetName(), sn.pb.GetSnapshotId(), int16(p.Kind), p.ID, h.now()))
		if db.IsUniqueViolation(err) {
			return errAlreadyExists("a template with this name already exists")
		}
		return err
	})
	if err != nil {
		return nil, h.internal(ctx, "create template", err)
	}
	return connect.NewResponse(&ownsandv1.CreateTemplateResponse{Template: t}), nil
}

func (h SnapshotHandler) ListTemplates(ctx context.Context, req *connect.Request[ownsandv1.ListTemplatesRequest]) (*connect.Response[ownsandv1.ListTemplatesResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	if _, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionUseSandboxes); err != nil {
		return nil, err
	}
	limit, after, err := pageArgs(req.Msg.GetPageSize(), req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	rows, err := h.DB.Pool.Query(ctx, "SELECT "+templateColumns+" FROM templates WHERE organization_id = $1 AND template_id > $2 ORDER BY template_id LIMIT $3", orgID, afterKey(after), limit)
	if err != nil {
		return nil, h.internal(ctx, "list templates", err)
	}
	resp := &ownsandv1.ListTemplatesResponse{}
	resp.Templates, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*ownsandv1.Template, error) {
		return scanTemplate(row)
	})
	if err != nil {
		return nil, h.internal(ctx, "list templates", err)
	}
	last := ""
	if n := len(resp.Templates); n > 0 {
		last = resp.Templates[n-1].GetTemplateId()
	}
	resp.NextPageToken = nextPageToken(len(resp.Templates), limit, last)
	return connect.NewResponse(resp), nil
}

func (h SnapshotHandler) DeleteTemplate(ctx context.Context, req *connect.Request[ownsandv1.DeleteTemplateRequest]) (*connect.Response[ownsandv1.DeleteTemplateResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	if _, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionUseSandboxes); err != nil {
		return nil, err
	}
	templateID, err := normalizeID("template_id", req.Msg.GetTemplateId())
	if err != nil {
		return nil, err
	}
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		var locked int
		err := tx.QueryRow(ctx, "SELECT 1 FROM templates WHERE organization_id=$1 AND template_id=$2 FOR UPDATE", orgID, templateID).Scan(&locked)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound("template")
		}
		if err != nil {
			return err
		}
		if err := checkPoolReferences(ctx, tx, orgID, "", templateID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "DELETE FROM templates WHERE organization_id = $1 AND template_id = $2", orgID, templateID)
		return err
	})
	if err != nil {
		return nil, h.internal(ctx, "delete template", err)
	}

	return connect.NewResponse(&ownsandv1.DeleteTemplateResponse{}), nil
}
