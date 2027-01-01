// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"crypto/ed25519"
	"errors"
	"log/slog"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/go/ownsand/validate"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/connectcode"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/internal/prototime"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/authz"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
)

// AgentHandler serves the unary AgentService RPCs. Channel is served by the
// agent channel package and is added to this handler by AgentService.
type AgentHandler struct{ *Service }

// maxDeviceNameLength bounds the reported host name.
const maxDeviceNameLength = 253

// agentLimiterKey builds a bucket key from an operation and a normalized device ID.
func agentLimiterKey(op, deviceID string) string { return op + ":" + deviceID }

// limitAgentRPC checks an enrollment bucket before the shared client bucket.
func (s *Service) limitAgentRPC(ctx context.Context, key string) error {
	if err := s.limitAgentDevice(key); err != nil {
		return err
	}
	return s.limitAgentClient(ctx)
}

func (s *Service) limitAgentDevice(key string) error {
	if ok, retry := s.Limits.PerDevice.Allow(key, 1); !ok {
		return errRateLimited(retry)
	}
	return nil
}

// The device RPCs, AcceptInvitation and failed API key validations share one
// bucket per trusted client address.
func (s *Service) limitAgentClient(ctx context.Context) error {
	if addr := clientAddr(ctx); addr != "" {
		if ok, retry := s.Limits.PerClient.Allow(addr, 1); !ok {
			return errRateLimited(retry)
		}
	}
	return nil
}

// errEnrollmentInvalid is the one answer for an unknown, expired, revoked
// or used enrollment token.
func errEnrollmentInvalid() error { return errUnauthenticated("invalid enrollment token") }

type enrollmentHost interface {
	GetPublicKey() []byte
	GetName() string
	GetHostOs() ownsandv1.HostOs
	GetArch() ownsandv1.Arch
	GetAgentVersion() string
}

func validateEnrollment(m enrollmentHost) error {
	if len(m.GetPublicKey()) != ed25519.PublicKeySize {
		return errInvalidf("invalid public_key: must be a 32-byte Ed25519 public key")
	}
	name := m.GetName()
	if strings.TrimSpace(name) == "" || len(name) > maxDeviceNameLength {
		return errInvalidf("invalid name: must be 1 to %d bytes", maxDeviceNameLength)
	}
	// PostgreSQL text cannot store U+0000; reject it before the transaction so
	// that the enrollment token stays usable and the caller gets
	// invalid_argument instead of an internal error.
	if err := validate.NoNUL("name", name); err != nil {
		return errInvalid(err)
	}
	if !validAgentEnum(int32(m.GetHostOs()), ownsandv1.HostOs_name) {
		return errInvalidf("invalid host_os: must be a host OS")
	}
	if !validAgentEnum(int32(m.GetArch()), ownsandv1.Arch_name) {
		return errInvalidf("invalid arch: must be an architecture")
	}
	if m.GetAgentVersion() == "" {
		return errInvalidf("invalid agent_version: is required")
	}
	if _, err := checkAgentVersion("agent_version", m.GetAgentVersion()); err != nil {
		return errInvalid(err)
	}
	return nil
}

func (h AgentHandler) Enroll(ctx context.Context, req *connect.Request[ownsandv1.EnrollRequest]) (*connect.Response[ownsandv1.EnrollResponse], error) {
	m := req.Msg
	token := m.GetEnrollmentToken()
	if err := h.limitAgentRPC(ctx, "enroll:"+auth.DisplayPrefix(token)); err != nil {
		return nil, err
	}
	if err := validateEnrollment(m); err != nil {
		return nil, err
	}
	name := m.GetName()
	expected := m.GetExpectedOrganizationId()
	if expected != "" {
		normalized, err := normalizeID("expected_organization_id", expected)
		if err != nil {
			return nil, err
		}
		expected = normalized
	}
	if !auth.WellFormed(auth.SecretEnrollmentToken, token) {
		return nil, errEnrollmentInvalid()
	}
	hash := auth.HashSecret(token)
	checked, err := h.readEnrollmentToken(ctx, h.DB.Pool, hash, expected, m.GetPublicKey(), false)
	if err != nil {
		return nil, h.enrollmentFailure(ctx, err)
	}
	var issuerRole ownsandv1.Role
	if h.Fixture == nil {
		id := checked.identity
		if id.member == "" {
			return nil, h.enrollmentFailure(ctx, errEnrollmentInvalid())
		}
		issuerRole, err = readDirectoryMembershipRole(ctx, h.DB.Pool, id.org, id.creator, id.member, false)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, h.enrollmentFailure(ctx, errEnrollmentInvalid())
		}
		if err != nil {
			return nil, h.enrollmentFailure(ctx, err)
		}
		if err := h.checkEnrollmentGrant(ctx, id); err != nil {
			return nil, h.enrollmentFailure(ctx, err)
		}
	}
	var resp *ownsandv1.EnrollResponse
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		// Follow the lock order of organization deletion and directory
		// cleanup. The organization lock also permits concurrent enrollments.
		err := lockOrganizationShare(ctx, tx, checked.identity.org)
		if connect.CodeOf(err) == connect.CodeNotFound {
			return errEnrollmentInvalid()
		}
		if err != nil {
			return err
		}
		locked, err := h.readEnrollmentToken(ctx, tx, hash, expected, m.GetPublicKey(), true)
		if err != nil {
			return err
		}
		if locked.identity != checked.identity {
			return errEnrollmentInvalid()
		}
		orgID, member := locked.identity.org, locked.identity.member
		if h.Fixture == nil {
			role, err := readDirectoryMembershipRole(ctx, tx, orgID, locked.identity.creator, member, true)
			if errors.Is(err, pgx.ErrNoRows) {
				return errEnrollmentInvalid()
			}
			if err != nil {
				return err
			}
			// Accounts can already grant device management to a member whose
			// local role is stale. Reject a loss of permission during enrollment.
			if authz.RoleAllowed(issuerRole, authz.ActionManageDevices) && !authz.RoleAllowed(role, authz.ActionManageDevices) {
				return errEnrollmentInvalid()
			}
		}
		now := h.now()
		if !now.Before(locked.expires) {
			return errEnrollmentInvalid()
		}
		// Billing enforcement for the token's organization; the token was
		// validated above, and no record changed yet.
		if err := h.checkBilling(ctx, tx, orgID, restrictWhenBlocked); err != nil {
			return err
		}
		if locked.retry {
			// A retry with the same token and public key gets the same device,
			// so an agent that lost the first response can continue.
			resp = &ownsandv1.EnrollResponse{DeviceId: locked.device, OrganizationId: orgID}
			return nil
		}
		var deviceID string
		if expected != "" {
			deviceID, err = recoverEnrollment(ctx, tx, orgID, m.GetPublicKey())
			if err != nil {
				return err
			}
			// Recovery can wait behind another transaction.
			now = h.now()
			if !now.Before(locked.expires) {
				return errEnrollmentInvalid()
			}
		}
		created := deviceID == ""
		if created {
			if h.Fixture == nil {
				if _, err := tx.Exec(ctx, `INSERT INTO ownsand_activations(organization_id,membership_id)
					SELECT $1,$2 WHERE NOT EXISTS (
						SELECT 1 FROM ownsand_activations WHERE organization_id=$1 AND retry_at IS NULL)
					ON CONFLICT (organization_id,membership_id) DO UPDATE SET retry_at=excluded.retry_at
					WHERE ownsand_activations.retry_at IS NOT NULL`, orgID, member); err != nil {
					return err
				}
			}
			deviceID = newID()
			if _, err := tx.Exec(ctx, `INSERT INTO devices (device_id, organization_id, public_key, name, host_os, arch, agent_version, state, create_time)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
				deviceID, orgID, m.GetPublicKey(), name, int16(m.GetHostOs()), int16(m.GetArch()), m.GetAgentVersion(),
				int16(ownsandv1.DeviceState_DEVICE_STATE_OFFLINE), now); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, "UPDATE enrollment_tokens SET use_time = $2, device_id = $3, device_public_key = $4 WHERE enrollment_token_id = $1",
			locked.identity.id, now, deviceID, m.GetPublicKey()); err != nil {
			return err
		}
		if created {
			if err := h.writeAudit(ctx, tx, auditEvent{
				OrganizationID: orgID, Action: ownsandv1.AuditAction_AUDIT_ACTION_DEVICE_ENROLLED,
				Actor:      auth.Principal{Kind: ownsandv1.PrincipalKind_PRINCIPAL_KIND_DEVICE, ID: deviceID},
				TargetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_DEVICE, TargetID: deviceID,
			}); err != nil {
				return err
			}
		}
		resp = &ownsandv1.EnrollResponse{DeviceId: deviceID, OrganizationId: orgID}
		return nil
	})
	if err != nil {
		return nil, h.enrollmentFailure(ctx, err)
	}
	h.Logger.InfoContext(ctx, "agent_enroll", slog.String("result", "ok"), slog.String("device_id", resp.GetDeviceId()), slog.String("organization_id", resp.GetOrganizationId()))
	return connect.NewResponse(resp), nil
}

type enrollmentTokenIdentity struct {
	id, org, creator, member string
}

type enrollmentTokenState struct {
	identity enrollmentTokenIdentity
	expires  time.Time
	device   string
	retry    bool
}

func (h AgentHandler) readEnrollmentToken(ctx context.Context, q db.Querier, hash []byte, expected string, publicKey []byte, lock bool) (enrollmentTokenState, error) {
	query := `SELECT enrollment_token_id::text, organization_id::text, secret_sha256, expire_time, expire_time_ns_remainder, use_time, revoke_time,
		COALESCE(device_id::text,''), device_public_key, created_by_id, COALESCE(membership_id::text,'') FROM enrollment_tokens WHERE secret_sha256=$1`
	if lock {
		query += " FOR UPDATE"
	}
	var token enrollmentTokenState
	var stored, usedKey []byte
	var expiresRemainder int16
	var used, revoked *time.Time
	err := q.QueryRow(ctx, query, hash).Scan(&token.identity.id, &token.identity.org, &stored, &token.expires, &expiresRemainder,
		&used, &revoked, &token.device, &usedKey, &token.identity.creator, &token.identity.member)
	if errors.Is(err, pgx.ErrNoRows) {
		return token, errEnrollmentInvalid()
	}
	if err != nil {
		return token, err
	}
	token.expires = token.expires.Add(time.Duration(expiresRemainder))
	if !auth.HashEqual(stored, hash) || revoked != nil || !h.now().Before(token.expires) || (expected != "" && expected != token.identity.org) {
		return token, errEnrollmentInvalid()
	}
	// Browser approval binds the unused token to the requesting device.
	if used == nil && len(usedKey) != 0 && (!auth.HashEqual(usedKey, publicKey) || expected == "") {
		return token, errEnrollmentInvalid()
	}
	setRPCOrganization(ctx, token.identity.org)
	// A used token can only retrieve its recorded device with the same public key.
	token.retry = used != nil && token.device != "" && auth.HashEqual(usedKey, publicKey)
	if used != nil && !token.retry {
		return token, errEnrollmentInvalid()
	}
	return token, nil
}

func (h AgentHandler) checkEnrollmentGrant(ctx context.Context, token enrollmentTokenIdentity) error {
	if h.Directory == nil {
		return errUnavailable("organization directory unavailable")
	}
	grant, err := h.Directory.Check(ctx, token.creator, token.org)
	if err != nil && !errors.Is(err, productaccess.ErrDenied) {
		return errUnavailable("organization directory unavailable")
	}
	if err != nil || grant.MembershipID != token.member || !authz.RoleAllowed(sharedRole(grant), authz.ActionManageDevices) {
		return errEnrollmentInvalid()
	}
	return nil
}

func (h AgentHandler) enrollmentFailure(ctx context.Context, err error) error {
	h.Logger.InfoContext(ctx, "agent_enroll", slog.String("result", connectcode.Name(err)))
	return h.internal(ctx, "enroll", err)
}

// recoverEnrollment runs only after authorization with a fresh, scoped
// token. Two replacement tokens for the same pending key may race. Under
// READ COMMITTED the lookup after the lock sees the previous transaction.
func recoverEnrollment(ctx context.Context, tx pgx.Tx, orgID string, publicKey []byte) (string, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('ownsand.enroll:' || $1::text || ':' || encode($2::bytea, 'hex'), 0))`, orgID, publicKey); err != nil {
		return "", err
	}
	rows, err := tx.Query(ctx, `SELECT device_id::text FROM devices
		WHERE organization_id = $1 AND public_key = $2 AND state <> $3
		ORDER BY device_id LIMIT 2 FOR UPDATE`, orgID, publicKey, int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED))
	if err != nil {
		return "", err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return "", err
	}
	switch len(ids) {
	case 0:
		return "", nil
	case 1:
		return ids[0], nil
	default:
		return "", errEnrollmentInvalid()
	}
}

func (h AgentHandler) CreateChallenge(ctx context.Context, req *connect.Request[ownsandv1.CreateChallengeRequest]) (*connect.Response[ownsandv1.CreateChallengeResponse], error) {
	rawID := req.Msg.GetDeviceId()
	deviceID, err := normalizeID("device_id", rawID)
	if err != nil {
		return nil, err
	}
	if err := h.limitAgentClient(ctx); err != nil {
		return nil, err
	}
	nonce, expiry, err := h.Nonces.Issue(deviceID)
	if err != nil {
		return nil, h.internal(ctx, "issue nonce", err)
	}
	return connect.NewResponse(&ownsandv1.CreateChallengeResponse{Nonce: nonce, ExpireTime: prototime.Timestamp(expiry)}), nil
}

// deviceAuthRecord is the part of a device row that Authenticate and
// ConfirmRemoval need.
type deviceAuthRecord struct {
	orgID     string
	publicKey []byte
	state     ownsandv1.DeviceState
	removed   *time.Time
}

// withVerifiedDevice prechecks the proof without a row lock. Only failed proofs
// spend tokens from the normalized device ID's bucket. The transaction must
// recheck the proof against the locked row before it can consume the nonce.
func (s *Service) withVerifiedDevice(ctx context.Context, deviceID string, nonce, signature []byte, purpose, operation string, fn func(pgx.Tx, deviceAuthRecord) error) error {
	if _, err := s.Nonces.Check(deviceID, nonce); err != nil {
		return s.limitFailedDeviceProof(operation, deviceID, errUnauthenticated("invalid or expired nonce"))
	}
	var publicKey []byte
	err := s.DB.Pool.QueryRow(ctx, `SELECT public_key FROM devices
		WHERE device_id = $1 AND (tombstone_expire_time IS NULL OR tombstone_expire_time > $2)`, deviceID, s.now()).Scan(&publicKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.limitFailedDeviceProof(operation, deviceID, errNotFound("device"))
	}
	if err != nil {
		return err
	}
	if !auth.VerifyDeviceSignature(publicKey, purpose, nonce, signature) {
		return s.limitFailedDeviceProof(operation, deviceID, errUnauthenticated("invalid signature"))
	}
	return s.DB.InTx(ctx, func(tx pgx.Tx) error {
		rec, err := s.verifySignedNonce(ctx, tx, deviceID, nonce, signature, purpose)
		if err != nil {
			return err
		}
		setRPCOrganization(ctx, rec.orgID)
		return fn(tx, rec)
	})
}

func (s *Service) limitFailedDeviceProof(operation, deviceID string, failure error) error {
	if err := s.limitAgentDevice(agentLimiterKey(operation, deviceID)); err != nil {
		return err
	}
	return failure
}

// verifySignedNonce checks the nonce and the signature of a device RPC and
// consumes the nonce. An unknown device (also one whose tombstone expired)
// fails with not_found.
func (s *Service) verifySignedNonce(ctx context.Context, tx pgx.Tx, deviceID string, nonce, signature []byte, purpose string) (deviceAuthRecord, error) {
	var rec deviceAuthRecord
	expiry, err := s.Nonces.Check(deviceID, nonce)
	if err != nil {
		return rec, errUnauthenticated("invalid or expired nonce")
	}
	var state int16
	var tombstoneExpiry *time.Time
	err = tx.QueryRow(ctx, `SELECT organization_id::text, public_key, state, remove_time, tombstone_expire_time FROM devices
		WHERE device_id = $1 AND (tombstone_expire_time IS NULL OR tombstone_expire_time > $2) FOR UPDATE`, deviceID, s.now()).
		Scan(&rec.orgID, &rec.publicKey, &state, &rec.removed, &tombstoneExpiry)
	if errors.Is(err, pgx.ErrNoRows) {
		return rec, errNotFound("device")
	}
	if err != nil {
		return rec, err
	}
	// The SQL filter used the time before the row lock wait.
	if tombstoneExpiry != nil && !s.now().Before(*tombstoneExpiry) {
		return rec, errNotFound("device")
	}
	rec.state = ownsandv1.DeviceState(state)
	if !auth.VerifyDeviceSignature(rec.publicKey, purpose, nonce, signature) {
		return rec, errUnauthenticated("invalid signature")
	}
	// Check ran before this transaction waited for the device row lock, so the
	// nonce can have expired meanwhile. Validate the deadline again at the
	// locked point, before the nonce is consumed.
	if auth.NonceExpired(s.now(), expiry) {
		return rec, errUnauthenticated("invalid or expired nonce")
	}
	tag, err := tx.Exec(ctx, "INSERT INTO consumed_nonces (nonce_sha256, expire_time) VALUES ($1, $2) ON CONFLICT DO NOTHING", auth.NonceHash(nonce), expiry)
	if err != nil {
		return rec, err
	}
	if tag.RowsAffected() == 0 {
		return rec, errUnauthenticated("nonce already used")
	}
	return rec, nil
}

func (h AgentHandler) Authenticate(ctx context.Context, req *connect.Request[ownsandv1.AuthenticateRequest]) (*connect.Response[ownsandv1.AuthenticateResponse], error) {
	m := req.Msg
	rawID := m.GetDeviceId()
	deviceID, err := normalizeID("device_id", rawID)
	if err != nil {
		return nil, err
	}
	if err := h.limitAgentClient(ctx); err != nil {
		return nil, err
	}
	if !uuidv7.Valid(m.GetStateEpoch()) {
		return nil, errInvalidf("invalid state_epoch: must be a canonical UUID v7")
	}
	var resp *ownsandv1.AuthenticateResponse
	err = h.withVerifiedDevice(ctx, deviceID, m.GetNonce(), m.GetSignature(), auth.PurposeAuthenticate, "authenticate", func(tx pgx.Tx, rec deviceAuthRecord) error {
		if rec.state == ownsandv1.DeviceState_DEVICE_STATE_REMOVED {
			resp = &ownsandv1.AuthenticateResponse{Result: &ownsandv1.AuthenticateResponse_RemovalNotice{
				RemovalNotice: &ownsandv1.RemovalNotice{RemoveTime: prototime.TimestampPtr(rec.removed)},
			}}
			return nil
		}
		secret, err := auth.NewSecret(auth.SecretDeviceSession)
		if err != nil {
			return err
		}
		now := h.now()
		expires := now.Add(deviceSessionLifetime)
		if _, err := tx.Exec(ctx, "INSERT INTO device_sessions (credential_sha256, device_id, expire_time) VALUES ($1, $2, $3)", secret.Hash, deviceID, expires); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE devices SET state_epoch = $2 WHERE device_id = $1", deviceID, m.GetStateEpoch()); err != nil {
			return err
		}
		resp = &ownsandv1.AuthenticateResponse{Result: &ownsandv1.AuthenticateResponse_Session{Session: &ownsandv1.DeviceSession{
			DeviceSessionCredential: secret.Value,
			ExpireTime:              prototime.Timestamp(expires),
			ExpiresIn:               durationpb.New(deviceSessionLifetime),
			OrganizationId:          rec.orgID,
		}}}
		return nil
	})
	if err != nil {
		h.Logger.InfoContext(ctx, "agent_authenticate", slog.String("device_id", deviceID), slog.String("result", connectcode.Name(err)))
		return nil, h.internal(ctx, "authenticate", err)
	}
	result := "session"
	if resp.GetRemovalNotice() != nil {
		result = "removal_notice"
	}
	h.Logger.InfoContext(ctx, "agent_authenticate", slog.String("device_id", deviceID), slog.String("result", result))
	return connect.NewResponse(resp), nil
}

func (h AgentHandler) ConfirmRemoval(ctx context.Context, req *connect.Request[ownsandv1.ConfirmRemovalRequest]) (*connect.Response[ownsandv1.ConfirmRemovalResponse], error) {
	m := req.Msg
	rawID := m.GetDeviceId()
	deviceID, err := normalizeID("device_id", rawID)
	if err != nil {
		return nil, err
	}
	if err := h.limitAgentClient(ctx); err != nil {
		return nil, err
	}
	err = h.withVerifiedDevice(ctx, deviceID, m.GetNonce(), m.GetSignature(), auth.PurposeConfirmRemoval, "confirm-removal", func(tx pgx.Tx, rec deviceAuthRecord) error {
		if rec.state != ownsandv1.DeviceState_DEVICE_STATE_REMOVED {
			return errPrecondition("the device is not removed")
		}
		// Deleting the tombstone also ends the macOS machine identifier
		// reservation of the device's sandboxes that ended with the removal.
		_, err := tx.Exec(ctx, "DELETE FROM devices WHERE device_id = $1", deviceID)
		return err
	})
	if err != nil {
		h.Logger.InfoContext(ctx, "agent_confirm_removal", slog.String("device_id", deviceID), slog.String("result", connectcode.Name(err)))
		return nil, h.internal(ctx, "confirm removal", err)
	}
	h.Logger.InfoContext(ctx, "agent_confirm_removal", slog.String("device_id", deviceID), slog.String("result", "ok"))
	return connect.NewResponse(&ownsandv1.ConfirmRemovalResponse{}), nil
}
