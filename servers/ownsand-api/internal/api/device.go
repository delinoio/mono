// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/validate"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/authz"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
)

// DeviceHandler serves DeviceService.
type DeviceHandler struct{ *Service }

var _ ownsandv1connect.DeviceServiceHandler = DeviceHandler{}

// terminalSandboxStates are the stored states that never change again.
var (
	terminalSandboxStates = []int16{
		int16(ownsandv1.SandboxState_SANDBOX_STATE_DELETED),
		int16(ownsandv1.SandboxState_SANDBOX_STATE_FAILED),
	}
)

// Enrollment tokens.

const enrollmentTokenColumns = `enrollment_token_id::text, organization_id::text, token_prefix, created_by_kind, created_by_id,
	create_time, create_time_ns_remainder, expire_time, expire_time_ns_remainder, use_time, COALESCE(device_id::text, ''), revoke_time`

// scanEnrollmentToken derives the token state from one reading of the clock.
// A caller that scans several rows of one response uses scanEnrollmentTokenAt
// with a single cutoff instead.
func (s *Service) scanEnrollmentToken(row pgx.Row) (*ownsandv1.EnrollmentToken, error) {
	return s.scanEnrollmentTokenAt(row, s.now())
}

// scanEnrollmentTokenAt scans a token row and decides EXPIRED against cutoff:
// a token is expired when cutoff is not before its exact expiry. Rows of one
// list page share one cutoff, so tokens with equal expiry never get different
// states in the same response.
func (s *Service) scanEnrollmentTokenAt(row pgx.Row, cutoff time.Time) (*ownsandv1.EnrollmentToken, error) {
	var t ownsandv1.EnrollmentToken
	var kind int16
	var createdBy string
	var created, expires time.Time
	var createdRemainder, expiresRemainder int16
	var used, revoked *time.Time
	if err := row.Scan(&t.EnrollmentTokenId, &t.OrganizationId, &t.TokenPrefix, &kind, &createdBy,
		&created, &createdRemainder, &expires, &expiresRemainder, &used, &t.DeviceId, &revoked); err != nil {
		return nil, err
	}
	created = created.Add(time.Duration(createdRemainder))
	expires = expires.Add(time.Duration(expiresRemainder))
	t.CreatedBy = principalProto(kind, createdBy)
	t.CreateTime = ts(created)
	t.ExpireTime = ts(expires)
	t.UseTime = tsPtr(used)
	switch {
	case used != nil:
		t.State = ownsandv1.EnrollmentTokenState_ENROLLMENT_TOKEN_STATE_USED
	case revoked != nil:
		t.State = ownsandv1.EnrollmentTokenState_ENROLLMENT_TOKEN_STATE_REVOKED
	case !cutoff.Before(expires):
		t.State = ownsandv1.EnrollmentTokenState_ENROLLMENT_TOKEN_STATE_EXPIRED
	default:
		t.State = ownsandv1.EnrollmentTokenState_ENROLLMENT_TOKEN_STATE_PENDING
	}
	return &t, nil
}

func (h DeviceHandler) CreateEnrollmentToken(ctx context.Context, req *connect.Request[ownsandv1.CreateEnrollmentTokenRequest]) (*connect.Response[ownsandv1.CreateEnrollmentTokenResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	var resp *ownsandv1.CreateEnrollmentTokenResponse
	// The token and audit event IDs identify this attempt, so the outcome of
	// a COMMIT that failed is reconciled against this attempt and no other
	// creation, see resolveSecretCreateCommit.
	id, auditID := newID(), newID()
	var prepared bool
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		p, _, err := h.authorize(ctx, tx, orgID, authz.ActionManageDevices)
		if err != nil {
			return err
		}
		if err := h.checkBilling(ctx, tx, orgID, restrictWhenBlocked); err != nil {
			return err
		}
		if err := validate.EnrollmentTokenTTL(req.Msg.GetTtl()); err != nil {
			return errInvalid(err)
		}
		// A deletion in flight yields not_found, not a foreign key violation.
		if err := lockOrganizationShare(ctx, tx, orgID); err != nil {
			return err
		}
		secret, err := auth.NewSecret(auth.SecretEnrollmentToken)
		if err != nil {
			return err
		}
		// The lock is held until COMMIT or ROLLBACK finishes on the server,
		// so commit recovery can wait for a COMMIT that is still settling.
		if err := lockEnrollmentTokenCreate(ctx, tx, id); err != nil {
			return err
		}
		now := h.now()
		expires := now.Add(req.Msg.GetTtl().AsDuration())
		// PostgreSQL timestamps store whole microseconds. Store each timestamp's remaining nanoseconds separately.
		token, err := h.scanEnrollmentToken(tx.QueryRow(ctx, `INSERT INTO enrollment_tokens (enrollment_token_id, organization_id, secret_sha256, token_prefix, created_by_kind, created_by_id,
			create_time, create_time_ns_remainder, expire_time, expire_time_ns_remainder)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING `+enrollmentTokenColumns,
			id, orgID, secret.Hash, secret.DisplayPrefix, int16(p.Kind), p.ID,
			now.Truncate(time.Microsecond), int16(now.Nanosecond()%int(time.Microsecond)),
			expires.Truncate(time.Microsecond), int16(expires.Nanosecond()%int(time.Microsecond))))
		if err != nil {
			return err
		}
		if err := h.writeAudit(ctx, tx, auditEvent{
			ID: auditID, OrganizationID: orgID, Action: ownsandv1.AuditAction_AUDIT_ACTION_ENROLLMENT_TOKEN_CREATED, Actor: p,
			TargetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_ENROLLMENT_TOKEN, TargetID: id,
		}); err != nil {
			return err
		}
		resp = &ownsandv1.CreateEnrollmentTokenResponse{Token: token, EnrollmentToken: secret.Value}
		prepared = true
		return nil
	})
	if err != nil {
		// COMMIT can fail after PostgreSQL committed, for example when the
		// connection drops before the reply. The token exists only in resp,
		// so returning an error would strand a committed token that nobody
		// holds. The callback succeeds only after its last statement, so a
		// failure of any statement is a definite rollback: pgx sent no COMMIT.
		if !prepared || !db.IsCommitOutcomeUnknown(err) || !h.resolveSecretCreateCommit(ctx, secretRecordEnrollmentToken, orgID, id, auditID, err) {
			return nil, h.internal(ctx, "create enrollment token", err)
		}
	}
	return connect.NewResponse(resp), nil
}

func (h DeviceHandler) ListEnrollmentTokens(ctx context.Context, req *connect.Request[ownsandv1.ListEnrollmentTokensRequest]) (*connect.Response[ownsandv1.ListEnrollmentTokensResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	if _, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionManageDevices); err != nil {
		return nil, err
	}
	limit, after, err := pageArgs(req.Msg.GetPageSize(), req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	rows, err := h.DB.Pool.Query(ctx, `SELECT `+enrollmentTokenColumns+` FROM enrollment_tokens
		WHERE organization_id = $1 AND enrollment_token_id > $2 ORDER BY enrollment_token_id LIMIT $3`, orgID, afterKey(after), limit)
	if err != nil {
		return nil, h.internal(ctx, "list enrollment tokens", err)
	}
	// One cutoff per page; a continuation request takes its own.
	cutoff := h.now()
	resp := &ownsandv1.ListEnrollmentTokensResponse{}
	resp.Tokens, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*ownsandv1.EnrollmentToken, error) {
		return h.scanEnrollmentTokenAt(row, cutoff)
	})
	if err != nil {
		return nil, h.internal(ctx, "list enrollment tokens", err)
	}
	last := ""
	if n := len(resp.Tokens); n > 0 {
		last = resp.Tokens[n-1].GetEnrollmentTokenId()
	}
	resp.NextPageToken = nextPageToken(len(resp.Tokens), limit, last)
	return connect.NewResponse(resp), nil
}

func (h DeviceHandler) RevokeEnrollmentToken(ctx context.Context, req *connect.Request[ownsandv1.RevokeEnrollmentTokenRequest]) (*connect.Response[ownsandv1.RevokeEnrollmentTokenResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	rawTokenID := req.Msg.GetEnrollmentTokenId()
	var resp *ownsandv1.RevokeEnrollmentTokenResponse
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		p, _, err := h.authorize(ctx, tx, orgID, authz.ActionManageDevices)
		if err != nil {
			return err
		}
		tokenID, err := normalizeID("enrollment_token_id", rawTokenID)
		if err != nil {
			return err
		}
		token, err := h.scanEnrollmentToken(tx.QueryRow(ctx, "SELECT "+enrollmentTokenColumns+" FROM enrollment_tokens WHERE organization_id = $1 AND enrollment_token_id = $2 FOR UPDATE", orgID, tokenID))
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound("enrollment token")
		}
		if err != nil {
			return err
		}
		switch token.GetState() {
		case ownsandv1.EnrollmentTokenState_ENROLLMENT_TOKEN_STATE_USED:
			return errPrecondition("a used enrollment token cannot be revoked; remove the device instead")
		case ownsandv1.EnrollmentTokenState_ENROLLMENT_TOKEN_STATE_REVOKED:
			resp = &ownsandv1.RevokeEnrollmentTokenResponse{Token: token}
			return nil
		}
		token, err = h.scanEnrollmentToken(tx.QueryRow(ctx, "UPDATE enrollment_tokens SET revoke_time = $3 WHERE organization_id = $1 AND enrollment_token_id = $2 RETURNING "+enrollmentTokenColumns, orgID, tokenID, h.now()))
		if err != nil {
			return err
		}
		if err := h.writeAudit(ctx, tx, auditEvent{
			OrganizationID: orgID, Action: ownsandv1.AuditAction_AUDIT_ACTION_ENROLLMENT_TOKEN_REVOKED, Actor: p,
			TargetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_ENROLLMENT_TOKEN, TargetID: tokenID,
		}); err != nil {
			return err
		}
		resp = &ownsandv1.RevokeEnrollmentTokenResponse{Token: token}
		return nil
	})
	if err != nil {
		return nil, h.internal(ctx, "revoke enrollment token", err)
	}
	return connect.NewResponse(resp), nil
}

// Devices.

// The SQL expressions below compute what the active sandboxes of a device
// reserve. They read the device as d and the sandbox as s, and both allocation
// queries use them, so that the queries cannot drift.

// computeReservedSQL selects the sandboxes that reserve vCPUs and memory: every
// active one except a PAUSED sandbox whose memory state is saved on the device
// disk, which has no VM. A resume command in flight reserves them again.
const computeReservedSQL = `(s.agent_state <> 3 OR NOT s.memory_state_saved OR s.resume_reservation_command_ids <> '{}')`

// effectiveMemorySQL matches scheduler.EffectiveMemoryMiB, which saturates at
// MaxInt64.
const effectiveMemorySQL = `(s.memory_mib + CASE
				WHEN d.host_os = 3 /* HOST_OS_WINDOWS */
					AND mod(s.memory_mib, 2) = 1 AND s.memory_mib < 9223372036854775807
				THEN 1 ELSE 0 END)`

// memoryStateGiBSQL is the disk that the saved memory state of a sandbox takes:
// its effective memory rounded up to whole GiB. Keep it in step with
// memoryStateGiB of the agent.
const memoryStateGiBSQL = `CASE WHEN s.agent_state = 3 AND s.memory_state_saved
				THEN (` + effectiveMemorySQL + ` - 1) / 1024 + 1 ELSE 0 END`

const allocatedVCPUSQL = `COALESCE(sum(s.vcpu_count) FILTER (WHERE ` + computeReservedSQL + `), 0)::bigint`

// allocatedMemorySQL sums the effective memory. sum() over bigint values
// returns numeric, so the sum of several large legacy reservations (the server
// once admitted them) can exceed MaxInt64 and a plain ::bigint cast would fail
// with SQLSTATE 22003, breaking every device read and every placement of the
// organization. LEAST caps the sum at MaxInt64 first, which the scheduler
// treats as no remaining memory. LEAST ignores NULL, so COALESCE turns the empty
// sum of a device without reservations into 0 and not into the cap.
const allocatedMemorySQL = `LEAST(COALESCE(sum(` + effectiveMemorySQL + `) FILTER (WHERE ` + computeReservedSQL + `), 0), 9223372036854775807::numeric)::bigint`

// allocatedDiskSQL sums the sandbox disks and the saved memory states, with the
// cap of allocatedMemorySQL.
const allocatedDiskSQL = `LEAST(COALESCE(sum(s.disk_gib::numeric + ` + memoryStateGiBSQL + `), 0), 9223372036854775807::numeric)::bigint`

// deviceSelect selects a device with its allocation: the resources that its
// CREATING, RUNNING, PAUSED and DELETING sandboxes reserve, by stored agent
// state.
const deviceSelect = `SELECT d.device_id::text, d.organization_id::text, d.name, d.state, d.host_os, d.arch, d.agent_version,
	d.update_state, d.capabilities, d.limit_vcpu_count, d.limit_memory_mib, d.limit_disk_gib, d.vcpu_overcommit_percent, d.limits_revision,
	d.create_time, d.last_seen_time, d.pending_idle_since,
	COALESCE(a.vcpu, 0), COALESCE(a.memory, 0), COALESCE(a.disk, 0), COALESCE(a.macos, 0)
	FROM devices d LEFT JOIN LATERAL (
		SELECT ` + allocatedVCPUSQL + ` AS vcpu,
			` + allocatedMemorySQL + ` AS memory,
			` + allocatedDiskSQL + ` AS disk,
			count(*) FILTER (WHERE s.guest_os = 2)::int AS macos
		FROM sandboxes s WHERE s.device_id = d.device_id AND s.agent_state IN (1, 2, 3, 4)
	) a ON true`

// visibleDevice excludes tombstones whose expiry passed: every lookup
// treats them as absent.
const visibleDevice = `(d.tombstone_expire_time IS NULL OR d.tombstone_expire_time > $%d)`

func scanDevice(row pgx.Row) (*ownsandv1.Device, error) {
	var d ownsandv1.Device
	var state, hostOS, arch, update int16
	var caps []byte
	var limits ownsandv1.DeviceLimits
	var created time.Time
	var lastSeen, pendingIdle *time.Time
	var alloc ownsandv1.DeviceAllocation
	var vcpuTotal, limitsRevision int64
	if err := row.Scan(&d.DeviceId, &d.OrganizationId, &d.Name, &state, &hostOS, &arch, &d.AgentVersion, &update, &caps,
		&limits.VcpuCount, &limits.MemoryMib, &limits.DiskGib, &limits.VcpuOvercommitPercent, &limitsRevision,
		&created, &lastSeen, &pendingIdle, &vcpuTotal, &alloc.MemoryMib, &alloc.DiskGib, &alloc.MacosGuestCount); err != nil {
		return nil, err
	}
	d.State = ownsandv1.DeviceState(state)
	d.HostOs = ownsandv1.HostOs(hostOS)
	d.Arch = ownsandv1.Arch(arch)
	d.UpdateState = ownsandv1.AgentUpdateState(update)
	if len(caps) > 0 {
		d.Capabilities = &ownsandv1.DeviceCapabilities{}
		if err := proto.Unmarshal(caps, d.Capabilities); err != nil {
			return nil, fmt.Errorf("decode device capabilities: %w", err)
		}
		// The sandbox IDs pair the free-disk sample with the scheduler's disk
		// deduction; they are agent-channel state, not a device capability.
		d.Capabilities.DiskSetupCompleteSandboxIds = nil
	}
	d.Limits = &limits
	d.LimitsRevision = &limitsRevision
	// The exact value goes in the int64 field. The int32 field stays for v1
	// clients and is capped, because a plain conversion would wrap a valid
	// limit above 2147483647 to a negative number.
	effective := validate.EffectiveVCPULimit(&limits)
	d.EffectiveVcpuLimitCount = effective
	d.EffectiveVcpuLimit = int32(min(effective, math.MaxInt32))
	setAllocationVCPU(&alloc, vcpuTotal)
	d.Allocation = &alloc
	d.CreateTime = ts(created)
	d.LastSeenTime = tsPtr(lastSeen)
	d.PendingIdleSince = tsPtr(pendingIdle)
	return &d, nil
}

// setAllocationVCPU stores the exact allocated vCPUs in the int64 field. The
// int32 field stays for v1 clients and is capped, because a plain conversion
// would wrap a valid total above 2147483647 to a negative number.
func setAllocationVCPU(alloc *ownsandv1.DeviceAllocation, total int64) {
	alloc.VcpuTotalCount = &total
	alloc.VcpuCount = int32(min(total, math.MaxInt32))
}

// loadDevice reads one visible device of the organization.
func (s *Service) loadDevice(ctx context.Context, q db.Querier, orgID, deviceID string) (*ownsandv1.Device, error) {
	d, err := scanDevice(q.QueryRow(ctx, deviceSelect+` WHERE d.organization_id = $1 AND d.device_id = $2 AND `+fmt.Sprintf(visibleDevice, 3), orgID, deviceID, s.now()))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNotFound("device")
	}
	return d, err
}

func (h DeviceHandler) ListDevices(ctx context.Context, req *connect.Request[ownsandv1.ListDevicesRequest]) (*connect.Response[ownsandv1.ListDevicesResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	if _, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionReadDevices); err != nil {
		return nil, err
	}
	limit, after, err := pageArgs(req.Msg.GetPageSize(), req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	where := []string{"d.organization_id = $1", "d.device_id > $2", fmt.Sprintf(visibleDevice, 3)}
	args := []any{orgID, afterKey(after), h.now()}
	if req.Msg.State != nil {
		state := req.Msg.GetState()
		if _, ok := ownsandv1.DeviceState_name[int32(state)]; !ok || state == ownsandv1.DeviceState_DEVICE_STATE_UNSPECIFIED {
			return nil, errInvalidf("invalid state: must be a device state")
		}
		args = append(args, int16(state))
		where = append(where, fmt.Sprintf("d.state = $%d", len(args)))
	} else {
		args = append(args, int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED))
		where = append(where, fmt.Sprintf("d.state <> $%d", len(args)))
	}
	args = append(args, limit)
	rows, err := h.DB.Pool.Query(ctx, deviceSelect+" WHERE "+strings.Join(where, " AND ")+fmt.Sprintf(" ORDER BY d.device_id LIMIT $%d", len(args)), args...)
	if err != nil {
		return nil, h.internal(ctx, "list devices", err)
	}
	resp := &ownsandv1.ListDevicesResponse{}
	resp.Devices, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*ownsandv1.Device, error) {
		return scanDevice(row)
	})
	if err != nil {
		return nil, h.internal(ctx, "list devices", err)
	}
	last := ""
	if n := len(resp.Devices); n > 0 {
		last = resp.Devices[n-1].GetDeviceId()
	}
	resp.NextPageToken = nextPageToken(len(resp.Devices), limit, last)
	return connect.NewResponse(resp), nil
}

func (h DeviceHandler) GetDevice(ctx context.Context, req *connect.Request[ownsandv1.GetDeviceRequest]) (*connect.Response[ownsandv1.GetDeviceResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	if _, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionReadDevices); err != nil {
		return nil, err
	}
	deviceID, err := normalizeID("device_id", req.Msg.GetDeviceId())
	if err != nil {
		return nil, err
	}
	d, err := h.loadDevice(ctx, h.DB.Pool, orgID, deviceID)
	if err != nil {
		return nil, h.internal(ctx, "get device", err)
	}
	return connect.NewResponse(&ownsandv1.GetDeviceResponse{Device: d}), nil
}

// UpdateDeviceLimits is the legacy RPC with implicit field presence: a
// missing value reads as zero. It shares the write path with
// ReplaceDeviceLimits.
func (h DeviceHandler) UpdateDeviceLimits(ctx context.Context, req *connect.Request[ownsandv1.UpdateDeviceLimitsRequest]) (*connect.Response[ownsandv1.UpdateDeviceLimitsResponse], error) {
	limits := req.Msg.GetLimits()
	device, err := h.setDeviceLimits(ctx, req.Msg.GetOrganizationId(), req.Msg.GetDeviceId(), false, func() (*ownsandv1.DeviceLimits, error) {
		return limits, validate.DeviceLimits(limits)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&ownsandv1.UpdateDeviceLimitsResponse{Device: device}), nil
}

// ReplaceDeviceLimits replaces the capacities and either sets or preserves
// the vCPU overcommit percentage.
func (h DeviceHandler) ReplaceDeviceLimits(ctx context.Context, req *connect.Request[ownsandv1.ReplaceDeviceLimitsRequest]) (*connect.Response[ownsandv1.ReplaceDeviceLimitsResponse], error) {
	device, err := h.setDeviceLimits(ctx, req.Msg.GetOrganizationId(), req.Msg.GetDeviceId(), req.Msg.GetPreserveVcpuOvercommit(), func() (*ownsandv1.DeviceLimits, error) {
		return validate.ReplaceDeviceLimitsInput(req.Msg)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&ownsandv1.ReplaceDeviceLimitsResponse{Device: device}), nil
}

// setDeviceLimits is the shared write path of UpdateDeviceLimits and
// ReplaceDeviceLimits: authorization, device ID and limit validation, the
// update, the configuration event and the audit record in one transaction.
// The update also increments limits_revision, so the response and every later
// read carry an ordering token that tells a client which limits are newer.
// The resolve callback runs after the authorization and ID checks and before
// any write, and validates the request values.
func (h DeviceHandler) setDeviceLimits(ctx context.Context, rawOrgID, rawDeviceID string, preserveOvercommit bool, resolve func() (*ownsandv1.DeviceLimits, error)) (*ownsandv1.Device, error) {
	var device *ownsandv1.Device
	orgID, err := normalizeID("organization_id", rawOrgID)
	if err != nil {
		return nil, err
	}
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		p, _, err := h.authorize(ctx, tx, orgID, authz.ActionManageDevices)
		if err != nil {
			return err
		}
		deviceID, err := normalizeID("device_id", rawDeviceID)
		if err != nil {
			return err
		}
		limits, err := resolve()
		if err != nil {
			return errInvalid(err)
		}
		removed := int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED)
		if preserveOvercommit {
			// Read the latest percentage under the same row lock as an
			// explicit replacement, and hold it through the update.
			err := tx.QueryRow(ctx, `SELECT vcpu_overcommit_percent FROM devices
				WHERE organization_id = $1 AND device_id = $2 AND state <> $3 FOR NO KEY UPDATE`,
				orgID, deviceID, removed).Scan(&limits.VcpuOvercommitPercent)
			if errors.Is(err, pgx.ErrNoRows) {
				return errNotFound("device")
			}
			if err != nil {
				return err
			}
			if err := validate.DeviceLimits(limits); err != nil {
				return errInvalid(err)
			}
		}
		tag, err := tx.Exec(ctx, `UPDATE devices SET limit_vcpu_count = $3, limit_memory_mib = $4, limit_disk_gib = $5, vcpu_overcommit_percent = $6,
			limits_revision = limits_revision + 1
			WHERE organization_id = $1 AND device_id = $2 AND state <> $7`,
			orgID, deviceID, limits.GetVcpuCount(), limits.GetMemoryMib(), limits.GetDiskGib(), limits.GetVcpuOvercommitPercent(), removed)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errNotFound("device")
		}
		if err := events.Write(ctx, tx, events.Event{Kind: events.KindDeviceConfigChanged, OrganizationID: orgID, DeviceID: deviceID}); err != nil {
			return err
		}
		if err := h.writeAudit(ctx, tx, auditEvent{
			OrganizationID: orgID, Action: ownsandv1.AuditAction_AUDIT_ACTION_DEVICE_LIMITS_CHANGED, Actor: p,
			TargetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_DEVICE, TargetID: deviceID,
		}); err != nil {
			return err
		}
		device, err = h.loadDevice(ctx, tx, orgID, deviceID)
		return err
	})
	if err != nil {
		return nil, h.internal(ctx, "set device limits", err)
	}
	h.notify()
	return device, nil
}

func (h DeviceHandler) RemoveDevice(ctx context.Context, req *connect.Request[ownsandv1.RemoveDeviceRequest]) (*connect.Response[ownsandv1.RemoveDeviceResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	rawDeviceID := req.Msg.GetDeviceId()
	var device *ownsandv1.Device
	removed := false
	var exportFailures []snapshotExportOutcome
	var deviceID string
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		// InTx can run the function again: start from a clean state.
		removed, exportFailures = false, nil
		p, _, err := h.authorize(ctx, tx, orgID, authz.ActionManageDevices)
		if err != nil {
			return err
		}
		deviceID, err = normalizeID("device_id", rawDeviceID)
		if err != nil {
			return err
		}
		// Lock order: organization row (FOR KEY SHARE), then the device row
		// (FOR UPDATE), then the sandbox rows, as the state report takes
		// them. Concurrent removals of one device serialize on the device
		// row, and the second one finds the tombstone the first one wrote.
		// A deletion of the organization holds the organization row
		// FOR UPDATE, so a removal that waits for it finds no organization.
		// The device row lock also serializes the removal with an import
		// result (registerImportedCopy), which takes the device row
		// FOR UPDATE before it inserts a copy row: a result that waits here
		// finds the removed state and writes no row, so the copy rows that
		// removeDeviceTx deletes are not recreated.
		var locked int
		err = tx.QueryRow(ctx, "SELECT 1 FROM organizations WHERE organization_id = $1 FOR KEY SHARE", orgID).Scan(&locked)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound("organization")
		}
		if err != nil {
			return err
		}
		var state int16
		err = tx.QueryRow(ctx, `SELECT d.state FROM devices d WHERE d.organization_id = $1 AND d.device_id = $2 AND `+fmt.Sprintf(visibleDevice, 3)+` FOR UPDATE OF d`,
			orgID, deviceID, h.now()).Scan(&state)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound("device")
		}
		if err != nil {
			return err
		}
		if ownsandv1.DeviceState(state) != ownsandv1.DeviceState_DEVICE_STATE_REMOVED {
			failures, err := h.removeDeviceTx(ctx, tx, orgID, deviceID, p, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DEVICE_REMOVED, true)
			if err != nil {
				return err
			}
			exportFailures = failures
			removed = true
			// The stamp is the last write of the transaction: see
			// stampTombstonesTx.
			if err := h.stampTombstonesTx(ctx, tx, orgID, []string{deviceID}); err != nil {
				return err
			}
		}
		device, err = h.loadDevice(ctx, tx, orgID, deviceID)
		return err
	})
	if err != nil {
		return nil, h.internal(ctx, "remove device", err)
	}
	// The export failures are logged only after the commit: a rolled back
	// transaction must not leave a terminal warning for a state that was
	// never stored.
	for _, failure := range exportFailures {
		failure.log(ctx, h.Logger)
	}
	if removed {
		h.afterDeviceRemoved(ctx, deviceID)
	}
	return connect.NewResponse(&ownsandv1.RemoveDeviceResponse{Device: device}), nil
}

// removeDeviceTx marks the device removed and keeps its tombstone for one
// year, invalidates its session credentials, ends its non-terminal
// sandboxes with endReason and settles every snapshot that the device
// holds. A snapshot stays (without a local copy on the device) while an
// export holds it in R2 or another device holds a registered imported copy
// of it; the record of a snapshot that no export and no other device holds
// is deleted together with its templates. This covers the snapshots that the
// device owns and the detached snapshots (device_id NULL) whose last holder
// the device was. It returns the outcomes of the exports that it failed, in
// the order it failed them; the caller logs them after the transaction
// commits.
func (s *Service) removeDeviceTx(ctx context.Context, tx pgx.Tx, orgID, deviceID string, actor auth.Principal, endReason ownsandv1.SandboxEndReason, auditDevice bool) ([]snapshotExportOutcome, error) {
	// The state guard makes a repeated removal write nothing: callers lock
	// the device row first, so this is defensive. The statement writes only
	// the state. remove_time and tombstone_expire_time are written by the
	// caller (stampTombstonesTx) as the last statement of its transaction,
	// after every statement that can wait for a row lock or for the event
	// delivery lock, so that a lock wait does not shorten the tombstone's
	// lifetime after the removal commits.
	tag, err := tx.Exec(ctx, `UPDATE devices SET state = $3
		WHERE organization_id = $1 AND device_id = $2 AND state <> $3`,
		orgID, deviceID, int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED))
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, nil
	}
	if _, err := tx.Exec(ctx, "DELETE FROM device_sessions WHERE device_id = $1", deviceID); err != nil {
		return nil, err
	}
	if err := s.endSandboxesTx(ctx, tx, "device_id = $1", []any{deviceID}, endReason, actor); err != nil {
		return nil, err
	}
	// The snapshots that the device holds an imported copy of. A detached one
	// (device_id NULL) that no export and no other copy backs is deleted below.
	// This only reads the copy rows: the rows are deleted after the parent
	// snapshot rows are locked. The import result registers a copy row only
	// under the device row lock, which the caller holds, so no row for this
	// device appears after the read. A row that another transaction deletes
	// meanwhile (a snapshot deletion cascades to it) only makes the list a
	// superset.
	copyRows, err := tx.Query(ctx, "SELECT snapshot_id::text FROM snapshot_copies WHERE device_id = $1", deviceID)
	if err != nil {
		return nil, err
	}
	heldIDs, err := pgx.CollectRows(copyRows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	// Lock every snapshot row of the device (and every snapshot that it holds
	// a copy of) before this transaction deletes a copy row or reads any
	// export state. The lock order is parent snapshot first, then its copy
	// rows, as in DeleteSnapshot, whose deletion of a snapshot cascades to
	// the copy rows. Deleting the copy rows first made this removal hold a
	// copy row while it waited for the parent that a concurrent
	// DeleteSnapshot held while it waited for that copy row: a deadlock
	// (SQLSTATE 40P01). An export result holds its row FOR UPDATE while it
	// moves the snapshot to EXPORTED, so the lock also waits for an export
	// that is committing, and the states read below stay stable until this
	// transaction ends. Without the lock, an export that finishes between
	// the UPDATE and the SELECT below would be deleted as a local-only
	// snapshot together with its R2 objects. The rows are locked in one
	// snapshot_id order, in one statement, so that two transactions that
	// lock several snapshots (two removals of devices that hold copies of
	// each other's snapshots) cannot deadlock.
	lockRows, err := tx.Query(ctx, "SELECT snapshot_id FROM snapshots WHERE device_id = $1 OR snapshot_id = ANY($2::uuid[]) ORDER BY snapshot_id FOR UPDATE", deviceID, heldIDs)
	if err != nil {
		return nil, err
	}
	lockRows.Close()
	if err := lockRows.Err(); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, "DELETE FROM snapshot_copies WHERE device_id = $1", deviceID); err != nil {
		return nil, err
	}
	// An export that runs on an imported copy of this device cannot finish:
	// its channel ends with the device. The snapshot stays on its other
	// holders, so the attempt fails (with a clean-up job for its prefix) and
	// an explicit retry picks another holder. The original's exports are not
	// listed here when they are deleted below, but they are when an imported
	// copy keeps the snapshot: nothing else finishes or cancels that export.
	// A row without an owner device (an export that a release from before
	// export_device_id claimed and that no later claim guard repaired) is
	// owned by the device that holds the original, as in exportOwnerDevice,
	// so the owner is COALESCE(export_device_id, device_id). Without the
	// fallback the export of such a row stayed EXPORTING while the UPDATE
	// below cleared its device_id, which left it without an owner.
	// The rows are locked in ID order like the ones above.
	exportRows, err := tx.Query(ctx, `SELECT snapshot_id::text, COALESCE(export_command_id::text, '') FROM snapshots
		WHERE COALESCE(export_device_id, device_id) = $1 AND export_state = $2
		AND (device_id IS DISTINCT FROM $1 OR EXISTS (SELECT 1 FROM snapshot_copies c WHERE c.snapshot_id = snapshots.snapshot_id))
		ORDER BY snapshot_id FOR UPDATE`,
		deviceID, int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING))
	if err != nil {
		return nil, err
	}
	type copyExport struct{ snapshotID, commandID string }
	copyExports, err := pgx.CollectRows(exportRows, func(row pgx.CollectableRow) (copyExport, error) {
		var e copyExport
		return e, row.Scan(&e.snapshotID, &e.commandID)
	})
	if err != nil {
		return nil, err
	}
	var failures []snapshotExportOutcome
	for _, e := range copyExports {
		failure, err := s.failExportTx(ctx, tx, orgID, e.snapshotID, e.commandID, "owner_device_removed")
		if err != nil {
			return nil, err
		}
		failures = append(failures, *failure)
	}
	// An exported snapshot stays without a local copy. A snapshot that is not
	// exported stays, detached, only while another device holds a registered
	// copy of it (the export attempt of an EXPORT_FAILED snapshot cleared its
	// parts, so the copy is its only source). The copy rows of the removed
	// device are already deleted, so every copy that remains is usable.
	exported := int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED)
	if _, err := tx.Exec(ctx, `UPDATE snapshots SET device_id = NULL WHERE device_id = $1 AND (export_state = $2
		OR EXISTS (SELECT 1 FROM snapshot_copies c WHERE c.snapshot_id = snapshots.snapshot_id))`, deviceID, exported); err != nil {
		return nil, err
	}
	// What is left to delete: the device's own snapshots without an export or
	// another copy, and detached snapshots whose last copy was on the device.
	rows, err := tx.Query(ctx, `SELECT snapshot_id::text FROM snapshots
		WHERE export_state <> $2 AND (device_id = $1 OR (device_id IS NULL AND snapshot_id = ANY($3::uuid[])))
		AND NOT EXISTS (SELECT 1 FROM snapshot_copies c WHERE c.snapshot_id = snapshots.snapshot_id)
		ORDER BY snapshot_id`, deviceID, exported, heldIDs)
	if err != nil {
		return nil, err
	}
	snaps, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	for _, id := range snaps {
		// The copy rows of the removed device are already deleted, so a
		// detached snapshot whose last copy was on it lists no holder: the
		// device is passed as an extra recipient so that it still gets the
		// snapshot-deleted event.
		if err := s.deleteSnapshotRecordTx(ctx, tx, orgID, id, deviceID); err != nil {
			return nil, err
		}
	}
	if err := events.Write(ctx, tx, events.Event{Kind: events.KindDeviceRemoved, OrganizationID: orgID, DeviceID: deviceID}); err != nil {
		return nil, err
	}
	if auditDevice {
		if err := s.writeAudit(ctx, tx, auditEvent{
			OrganizationID: orgID, Action: ownsandv1.AuditAction_AUDIT_ACTION_DEVICE_REMOVED, Actor: actor,
			TargetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_DEVICE, TargetID: deviceID,
		}); err != nil {
			return nil, err
		}
	}
	return failures, nil
}

// stampTombstonesTx writes remove_time and the tombstone expiry
// (tombstoneLifetime after remove_time) of devices that removeDeviceTx
// marked REMOVED in the same transaction. The remove_time IS NULL guard
// keeps timestamps that an earlier removal committed.
//
// The caller calls it as the last statement of the transaction that removes
// the devices, after its last event write and its last statement that can
// wait for a row lock. The control event trigger is deferred to COMMIT and
// takes the event delivery advisory lock there, so a wait for that lock
// would run after a stamp that was written earlier. The function therefore
// fires the deferred trigger first (events.DeliveryFlush), which waits for
// the delivery lock now, and reads the clock after that wait. The lock order
// does not change: row locks first, the delivery lock last. An event that is
// written after this call takes the delivery lock at its insert, and a wait
// there would again follow the stamp: keep this call last.
func (s *Service) stampTombstonesTx(ctx context.Context, tx pgx.Tx, orgID string, deviceIDs []string) error {
	if len(deviceIDs) == 0 {
		return nil
	}
	if err := events.DeliveryFlush(ctx, tx); err != nil {
		return err
	}
	now := s.now()
	_, err := tx.Exec(ctx, `UPDATE devices SET remove_time = $4, tombstone_expire_time = $5
		WHERE organization_id = $1 AND device_id = ANY($2::uuid[]) AND state = $3 AND remove_time IS NULL`,
		orgID, deviceIDs, int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED), now, now.Add(tombstoneLifetime))
	return err
}

// deleteSnapshotRecordTx deletes a snapshot record and the templates that
// reference it. When its export had started, it also starts the R2
// clean-up job of the snapshot prefix, which cancels the export: no signed
// URL is issued for a deleted snapshot.
//
// The job is recorded after the row DELETE: the DELETE waits for every
// signing transaction that holds the row (handleSignedURLRequest takes
// FOR SHARE), so the job's final_sweep_after (now + signedURLLifetime) is
// computed after the last URL that can exist for the prefix was signed and
// is never earlier than its expiry. The export state comes from the
// deleted row (RETURNING), which is current even when the DELETE waited.
//
// extraRecipients lists device IDs that get the snapshot-deleted event in
// addition to the holders that the database lists (the device of the
// snapshot row and the devices of its copy rows). A caller passes a device
// whose copy row it already deleted, as device removal does for the last
// holder of a detached snapshot. Devices that appear twice get one event.
func (s *Service) deleteSnapshotRecordTx(ctx context.Context, tx pgx.Tx, orgID, snapshotID string, extraRecipients ...string) error {
	// Lock the row before the holders are listed: an import result registers
	// its copy under FOR SHARE on this row (registerImportedCopy), so a copy
	// row that commits before the lock is listed below, and a result that
	// arrives after the deletion commits finds no snapshot and gets its own
	// delete command. The lock is the same one that DeleteSnapshot and the
	// reconciliation already hold; a path that has no lock yet (device
	// removal) takes it here.
	var locked int
	err := tx.QueryRow(ctx, "SELECT 1 FROM snapshots WHERE organization_id = $1 AND snapshot_id = $2 FOR UPDATE", orgID, snapshotID).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // deleted meanwhile by a transaction that recorded its own job
	}
	if err != nil {
		return err
	}
	// Every device that holds a copy gets a delete-snapshot command from the
	// lease holder; the snapshot_copies rows go with the record.
	rows, err := tx.Query(ctx, `SELECT device_id::text FROM snapshots WHERE organization_id = $1 AND snapshot_id = $2 AND device_id IS NOT NULL
		UNION SELECT device_id::text FROM snapshot_copies WHERE snapshot_id = $2`, orgID, snapshotID)
	if err != nil {
		return err
	}
	devices, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, d := range extraRecipients {
		if !slices.Contains(devices, d) {
			devices = append(devices, d)
		}
	}
	var export int16
	err = tx.QueryRow(ctx, "DELETE FROM snapshots WHERE organization_id = $1 AND snapshot_id = $2 RETURNING export_state", orgID, snapshotID).Scan(&export)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // deleted meanwhile by a transaction that recorded its own job
	}
	if err != nil {
		return err
	}
	if ownsandv1.SnapshotExportState(export) != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_NOT_EXPORTED {
		if err := s.startCleanupJobTx(ctx, tx, orgID, snapshotPrefix(orgID, snapshotID)); err != nil {
			return err
		}
	}
	for _, d := range devices {
		if err := events.Write(ctx, tx, events.Event{Kind: events.KindSnapshotDeleted, OrganizationID: orgID, DeviceID: d, SnapshotID: snapshotID}); err != nil {
			return err
		}
	}
	return nil
}

// snapshotPrefix is the R2 key prefix of a snapshot's exported objects.
func snapshotPrefix(orgID, snapshotID string) string {
	return organizationKeyPrefix + orgID + snapshotObjectsSegment + snapshotID + "/"
}

// endSandboxesTx ends the non-terminal sandboxes that match where (a
// condition on sandbox columns with its arguments from $1) as DELETED with
// endReason, writes one SANDBOX_DELETED audit event for each and writes a
// sandbox revocation event for each. Sandboxes that are already DELETED or
// FAILED keep their state and end reason.
func (s *Service) endSandboxesTx(ctx context.Context, tx pgx.Tx, where string, args []any, endReason ownsandv1.SandboxEndReason, actor auth.Principal) error {
	n := len(args)
	args = append(args, int16(ownsandv1.SandboxState_SANDBOX_STATE_DELETED), int16(endReason), s.now(), terminalSandboxStates)
	rows, err := tx.Query(ctx, fmt.Sprintf(`UPDATE sandboxes SET agent_state = $%d, end_reason = $%d, end_time = $%d,
		delete_pending = false, billing_resume_command_id = NULL, caller_pause_command_id = NULL
		WHERE %s AND NOT (agent_state = ANY($%d)) RETURNING sandbox_id::text, organization_id::text`, n+1, n+2, n+3, where, n+4), args...)
	if err != nil {
		return err
	}
	type ended struct{ id, org string }
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ended, error) {
		var e ended
		if err := row.Scan(&e.id, &e.org); err != nil {
			return ended{}, err
		}
		return e, nil
	})
	if err != nil {
		return err
	}
	for _, e := range all {
		if err := s.writeAudit(ctx, tx, auditEvent{
			OrganizationID: e.org, Action: ownsandv1.AuditAction_AUDIT_ACTION_SANDBOX_DELETED, Actor: actor, EndReason: endReason,
			TargetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_SANDBOX, TargetID: e.id,
		}); err != nil {
			return err
		}
		if err := events.Write(ctx, tx, events.Event{Kind: events.KindSandboxDeleted, OrganizationID: e.org, SandboxID: e.id}); err != nil {
			return err
		}
	}
	return nil
}

// Agent version policy.

func (s *Service) loadPolicy(ctx context.Context, q db.Querier, orgID string) (*ownsandv1.AgentVersionPolicy, error) {
	var mode, kind int16
	var pinned, updatedBy string
	var updated time.Time
	var revision int64
	err := q.QueryRow(ctx, "SELECT mode, pinned_version, update_time, updated_by_kind, updated_by_id, revision FROM agent_version_policies WHERE organization_id = $1", orgID).
		Scan(&mode, &pinned, &updated, &kind, &updatedBy, &revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return &ownsandv1.AgentVersionPolicy{OrganizationId: orgID, Mode: ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_FOLLOW_DEFAULT, Revision: &revision}, nil
	}
	if err != nil {
		return nil, err
	}
	return &ownsandv1.AgentVersionPolicy{
		OrganizationId: orgID, Mode: ownsandv1.AgentVersionPolicyMode(mode), PinnedVersion: pinned,
		UpdateTime: ts(updated), UpdatedBy: principalProto(kind, updatedBy), Revision: &revision,
	}, nil
}

func (h DeviceHandler) GetAgentVersionPolicy(ctx context.Context, req *connect.Request[ownsandv1.GetAgentVersionPolicyRequest]) (*connect.Response[ownsandv1.GetAgentVersionPolicyResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	if _, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionReadDevices); err != nil {
		return nil, err
	}
	policy, err := h.loadPolicy(ctx, h.DB.Pool, orgID)
	if err != nil {
		return nil, h.internal(ctx, "get agent version policy", err)
	}
	return connect.NewResponse(&ownsandv1.GetAgentVersionPolicyResponse{Policy: policy}), nil
}

// maxVersionLength bounds a pinned version string.
const maxVersionLength = 64

func (h DeviceHandler) UpdateAgentVersionPolicy(ctx context.Context, req *connect.Request[ownsandv1.UpdateAgentVersionPolicyRequest]) (*connect.Response[ownsandv1.UpdateAgentVersionPolicyResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	mode := req.Msg.GetMode()
	pinned := req.Msg.GetPinnedVersion()
	var policy *ownsandv1.AgentVersionPolicy
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		p, _, err := h.authorize(ctx, tx, orgID, authz.ActionManageDevices)
		if err != nil {
			return err
		}
		switch mode {
		case ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_FOLLOW_DEFAULT, ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_HOLD:
			if pinned != "" {
				return errInvalidf("invalid pinned_version: must be empty unless the mode is PIN")
			}
		case ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_PIN:
			if pinned == "" || len(pinned) > maxVersionLength || strings.ContainsAny(pinned, " \t\r\n") {
				return errInvalidf("invalid pinned_version: a version is required for PIN")
			}
			// PostgreSQL text cannot store U+0000.
			if err := validate.NoNUL("pinned_version", pinned); err != nil {
				return errInvalid(err)
			}
			var revoked bool
			if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM agent_releases WHERE version = $1 AND revoked)", pinned).Scan(&revoked); err != nil {
				return err
			}
			if revoked {
				return errInvalidf("invalid pinned_version: the version is revoked")
			}
		default:
			return errInvalidf("invalid mode: must be FOLLOW_DEFAULT, PIN or HOLD")
		}
		// A deletion in flight yields not_found, not a foreign key violation,
		// with or without a stored policy row.
		if err := lockOrganizationShare(ctx, tx, orgID); err != nil {
			return err
		}
		// Serialize policy writes before reading the clock, even when the
		// organization has no policy row to lock yet.
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('ownsand.agent-version-policy:' || $1::text, 0))", orgID); err != nil {
			return err
		}
		// The advisory lock orders the writers, so the revision follows the
		// commit order.
		if _, err := tx.Exec(ctx, `INSERT INTO agent_version_policies (organization_id, mode, pinned_version, update_time, updated_by_kind, updated_by_id, revision)
			VALUES ($1, $2, $3, $4, $5, $6, 1)
			ON CONFLICT (organization_id) DO UPDATE SET mode = EXCLUDED.mode, pinned_version = EXCLUDED.pinned_version,
				update_time = GREATEST(agent_version_policies.update_time, EXCLUDED.update_time),
				updated_by_kind = EXCLUDED.updated_by_kind, updated_by_id = EXCLUDED.updated_by_id,
				revision = agent_version_policies.revision + 1`,
			orgID, int16(mode), pinned, h.now(), int16(p.Kind), p.ID); err != nil {
			return err
		}
		if err := events.Write(ctx, tx, events.Event{Kind: events.KindAgentPolicyChanged, OrganizationID: orgID}); err != nil {
			return err
		}
		if err := h.writeAudit(ctx, tx, auditEvent{
			OrganizationID: orgID, Action: ownsandv1.AuditAction_AUDIT_ACTION_AGENT_VERSION_POLICY_CHANGED, Actor: p,
			TargetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_AGENT_VERSION_POLICY, TargetID: orgID,
		}); err != nil {
			return err
		}
		policy, err = h.loadPolicy(ctx, tx, orgID)
		return err
	})
	if err != nil {
		return nil, h.internal(ctx, "update agent version policy", err)
	}
	h.notify()
	return connect.NewResponse(&ownsandv1.UpdateAgentVersionPolicyResponse{Policy: policy}), nil
}
