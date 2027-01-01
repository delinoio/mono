// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/ownsand/validate"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/prototime"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/authz"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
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
	t.CreateTime = prototime.Timestamp(created)
	t.ExpireTime = prototime.Timestamp(expires)
	t.UseTime = prototime.TimestampPtr(used)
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
	return h.issueEnrollmentToken(ctx, req.Msg, nil)
}

func (h DeviceHandler) issueEnrollmentToken(ctx context.Context, msg *ownsandv1.CreateEnrollmentTokenRequest, session *enrollmentSession) (*connect.Response[ownsandv1.CreateEnrollmentTokenResponse], error) {
	orgID, err := normalizeID("organization_id", msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	p, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionManageDevices)
	if err != nil {
		return nil, h.internal(ctx, "create enrollment token", err)
	}
	if err := h.checkBilling(ctx, h.DB.Pool, orgID, restrictWhenBlocked); err != nil {
		return nil, err
	}
	if err := validate.EnrollmentTokenTTL(msg.GetTtl()); err != nil {
		return nil, errInvalid(err)
	}
	issuerErr := h.checkIssuer(ctx, orgID, p.ID, authz.ActionManageDevices)
	var resp *ownsandv1.CreateEnrollmentTokenResponse
	// The token and audit event IDs identify this attempt, so the outcome of
	// a COMMIT that failed is reconciled against this attempt and no other
	// creation, see resolveSecretCreateCommit.
	id, auditID := newID(), newID()
	var prepared bool
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		// The billing state can change while the directory check is in flight.
		if err := h.checkBilling(ctx, tx, orgID, restrictWhenBlocked); err != nil {
			return err
		}
		// A deletion in flight yields not_found, not a foreign key violation.
		if err := lockOrganizationShare(ctx, tx, orgID); err != nil {
			return err
		}
		if err := h.lockIssuer(ctx, tx, orgID, p.ID); err != nil {
			return err
		}
		if issuerErr != nil {
			return issuerErr
		}
		var secret auth.Secret
		var publicKey []byte
		if session == nil {
			var err error
			secret, err = auth.NewSecret(auth.SecretEnrollmentToken)
			if err != nil {
				return err
			}
		} else {
			secret = session.secret
			publicKey = session.host.GetPublicKey()
		}
		// The lock is held until COMMIT or ROLLBACK finishes on the server,
		// so commit recovery can wait for a COMMIT that is still settling.
		if err := lockEnrollmentTokenCreate(ctx, tx, id); err != nil {
			return err
		}
		now := h.now()
		expires := now.Add(msg.GetTtl().AsDuration())
		if session != nil {
			expires = session.expires
			if !now.Before(expires) {
				return errNotFound("enrollment session")
			}
		}
		// PostgreSQL timestamps store whole microseconds. Store each timestamp's remaining nanoseconds separately.
		token, err := h.scanEnrollmentToken(tx.QueryRow(ctx, `INSERT INTO enrollment_tokens (enrollment_token_id, organization_id, secret_sha256, token_prefix, created_by_kind, created_by_id,
			create_time, create_time_ns_remainder, expire_time, expire_time_ns_remainder,membership_id,device_public_key)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10,NULLIF($11,'')::uuid,$12) RETURNING `+enrollmentTokenColumns,
			id, orgID, secret.Hash, secret.DisplayPrefix, int16(p.Kind), p.ID,
			now.Truncate(time.Microsecond), int16(now.Nanosecond()%int(time.Microsecond)),
			expires.Truncate(time.Microsecond), int16(expires.Nanosecond()%int(time.Microsecond)), sharedGrant(ctx).MembershipID, publicKey))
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
