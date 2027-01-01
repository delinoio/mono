// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/internal/prototime"
	"github.com/delinoio/mono/servers/sandrun-api/internal/auth"
	"github.com/delinoio/mono/servers/sandrun-api/internal/authz"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
)

// MemberHandler serves MemberService.
type MemberHandler struct{ *Service }

var _ sandrunv1connect.MemberServiceHandler = MemberHandler{}

const invitationColumns = `invitation_id::text, organization_id::text, role, secret_prefix, created_by_user_id,
	create_time, expire_time, accept_time, revoke_time`

// Read the clock after scanning so revocation checks expiry after locking the row.
func scanInvitation(row pgx.Row, now func() time.Time) (*sandrunv1.Invitation, error) {
	var inv sandrunv1.Invitation
	var role int16
	var created, expires time.Time
	var accepted, revoked *time.Time
	if err := row.Scan(&inv.InvitationId, &inv.OrganizationId, &role, &inv.SecretPrefix, &inv.CreatedByUserId, &created, &expires, &accepted, &revoked); err != nil {
		return nil, err
	}
	inv.Role = sandrunv1.Role(role)
	inv.CreateTime = prototime.Timestamp(created)
	inv.ExpireTime = prototime.Timestamp(expires)
	switch {
	case accepted != nil:
		inv.State = sandrunv1.InvitationState_INVITATION_STATE_ACCEPTED
	case revoked != nil:
		inv.State = sandrunv1.InvitationState_INVITATION_STATE_REVOKED
	case !now().Before(expires):
		inv.State = sandrunv1.InvitationState_INVITATION_STATE_EXPIRED
	default:
		inv.State = sandrunv1.InvitationState_INVITATION_STATE_PENDING
	}
	return &inv, nil
}

func (h MemberHandler) CreateInvitation(ctx context.Context, req *connect.Request[sandrunv1.CreateInvitationRequest]) (*connect.Response[sandrunv1.CreateInvitationResponse], error) {
	role := req.Msg.GetRole()
	var resp *sandrunv1.CreateInvitationResponse
	// settled is the status that PostgreSQL reports for the transaction after
	// an uncertain COMMIT. It stays unknown when COMMIT succeeds or fails
	// without such a status.
	var settled db.CommitOutcome
	err := h.DB.InTx(ctx, func(tx pgx.Tx) error {
		resp = nil
		// The callback makes InTx ask PostgreSQL for the final status of an
		// uncertain COMMIT before it returns.
		db.OnCommitSettled(tx, func(outcome db.CommitOutcome) { settled = outcome })
		c, err := h.Authorize(ctx, tx, req.Msg.GetOrganizationId(), authz.ActionManageMembers)
		if err != nil {
			return err
		}
		if role != sandrunv1.Role_ROLE_ADMIN && role != sandrunv1.Role_ROLE_MEMBER {
			return ErrInvalidf("invalid role: must be ROLE_ADMIN or ROLE_MEMBER")
		}
		if err := LockOrganizationShare(ctx, tx, c.OrganizationID); err != nil {
			return err
		}
		// FOR SHARE makes creation wait for removal or a role change.
		// If creation locks the membership first, the membership change
		// waits and revokes this invitation after it commits.
		if err := h.RecheckMembershipLocked(ctx, tx, c, authz.ActionManageMembers); err != nil {
			return err
		}
		secret, err := auth.NewSecret(auth.SecretInvitation)
		if err != nil {
			return err
		}
		id := NewID()
		now := h.NowUTC()
		inv, err := scanInvitation(tx.QueryRow(ctx, `INSERT INTO invitations (invitation_id, organization_id, role, secret_sha256, secret_prefix, created_by_user_id, create_time, expire_time)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING `+invitationColumns,
			id, c.OrganizationID, int16(role), secret.Hash, secret.DisplayPrefix, c.UserID, now, now.Add(InvitationLifetime)), h.NowUTC)
		if err != nil {
			return err
		}
		if err := h.WriteAudit(ctx, tx, AuditEvent{
			OrganizationID: c.OrganizationID, Action: sandrunv1.AuditAction_AUDIT_ACTION_INVITATION_CREATED, Actor: c.Principal,
			TargetKind: sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_INVITATION, TargetID: id,
		}); err != nil {
			return err
		}
		resp = &sandrunv1.CreateInvitationResponse{Invitation: inv, InvitationSecret: secret.Value}
		return nil
	})
	if err != nil {
		// COMMIT can fail after PostgreSQL committed, for example when the
		// connection drops before the reply. The secret exists only in this
		// response, so dropping it would leave an invitation that nobody can
		// use. Return the response only when PostgreSQL reports this
		// transaction as committed; resp is set only after the body finished.
		if resp != nil && !db.CommitRejected(err) {
			attrs := []any{slog.String("organization_id", req.Msg.GetOrganizationId()),
				slog.String("invitation_id", resp.GetInvitation().GetInvitationId()), slog.Any("commit_error", err)}
			switch settled {
			case db.CommitOutcomeCommitted:
				h.Logger.WarnContext(ctx, "invitation_create_commit_recovered", attrs...)
				return connect.NewResponse(resp), nil
			case db.CommitOutcomeAborted:
				// PostgreSQL reported the transaction as aborted, so nothing
				// was or will be created and a retry is safe.
				h.Logger.WarnContext(ctx, "invitation_create_commit_aborted", attrs...)
				return nil, ErrUnavailable("invitation was not created; retry the request")
			default:
				// The transaction may still commit later. The secret is not
				// confirmed, so it is not returned, and the error is not
				// retryable because a retry could create a second invitation.
				h.Logger.ErrorContext(ctx, "invitation_create_commit_unknown", attrs...)
			}
		}
		return nil, h.Internal(ctx, "create invitation", err)
	}
	return connect.NewResponse(resp), nil
}

func (h MemberHandler) ListInvitations(ctx context.Context, req *connect.Request[sandrunv1.ListInvitationsRequest]) (*connect.Response[sandrunv1.ListInvitationsResponse], error) {
	c, err := h.Authorize(ctx, h.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionManageMembers)
	if err != nil {
		return nil, err
	}
	limit, after, err := PageArgs(req.Msg.GetPageSize(), req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	cutoff := h.NowUTC()
	rows, err := h.DB.Pool.Query(ctx, `SELECT `+invitationColumns+` FROM invitations
		WHERE organization_id = $1 AND invitation_id > $2 AND accept_time IS NULL AND revoke_time IS NULL AND expire_time > $3
		ORDER BY invitation_id LIMIT $4`, c.OrganizationID, AfterKey(after), cutoff, limit)
	if err != nil {
		return nil, h.Internal(ctx, "list invitations", err)
	}
	resp := &sandrunv1.ListInvitationsResponse{}
	resp.Invitations, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*sandrunv1.Invitation, error) {
		return scanInvitation(row, func() time.Time { return cutoff })
	})
	if err != nil {
		return nil, h.Internal(ctx, "list invitations", err)
	}
	last := ""
	if n := len(resp.Invitations); n > 0 {
		last = resp.Invitations[n-1].GetInvitationId()
	}
	resp.NextPageToken = NextPageToken(len(resp.Invitations), limit, last)
	return connect.NewResponse(resp), nil
}

func (h MemberHandler) RevokeInvitation(ctx context.Context, req *connect.Request[sandrunv1.RevokeInvitationRequest]) (*connect.Response[sandrunv1.RevokeInvitationResponse], error) {
	var resp *sandrunv1.RevokeInvitationResponse
	err := h.DB.InTx(ctx, func(tx pgx.Tx) error {
		c, err := h.Authorize(ctx, tx, req.Msg.GetOrganizationId(), authz.ActionManageMembers)
		if err != nil {
			return err
		}
		invID, err := NormalizeID("invitation_id", req.Msg.GetInvitationId())
		if err != nil {
			return err
		}
		if err := LockOrganizationShare(ctx, tx, c.OrganizationID); err != nil {
			return err
		}
		// Authorize read the membership without a lock. Recheck it under
		// FOR SHARE before the invitation row is locked, so a removal or
		// demotion that commits first denies the revocation.
		if err := h.RecheckMembershipLocked(ctx, tx, c, authz.ActionManageMembers); err != nil {
			return err
		}
		// scanInvitation reads the clock after it holds the row lock. The same
		// sample decides eligibility and is stored as revoke_time, so a recorded
		// revocation is always before expire_time.
		var revokeTime time.Time
		inv, err := scanInvitation(tx.QueryRow(ctx, "SELECT "+invitationColumns+" FROM invitations WHERE organization_id = $1 AND invitation_id = $2 FOR UPDATE", c.OrganizationID, invID), func() time.Time {
			revokeTime = h.NowUTC()
			return revokeTime
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound("invitation")
		}
		if err != nil {
			return err
		}
		if inv.GetState() != sandrunv1.InvitationState_INVITATION_STATE_PENDING {
			return ErrPrecondition("only a pending invitation can be revoked")
		}
		inv, err = scanInvitation(tx.QueryRow(ctx, "UPDATE invitations SET revoke_time = $3 WHERE organization_id = $1 AND invitation_id = $2 RETURNING "+invitationColumns, c.OrganizationID, invID, revokeTime), h.NowUTC)
		if err != nil {
			return err
		}
		if err := h.WriteAudit(ctx, tx, AuditEvent{
			OrganizationID: c.OrganizationID, Action: sandrunv1.AuditAction_AUDIT_ACTION_INVITATION_REVOKED, Actor: c.Principal,
			TargetKind: sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_INVITATION, TargetID: invID,
		}); err != nil {
			return err
		}
		resp = &sandrunv1.RevokeInvitationResponse{Invitation: inv}
		return nil
	})
	if err != nil {
		return nil, h.Internal(ctx, "revoke invitation", err)
	}
	return connect.NewResponse(resp), nil
}

// errInvitationInvalid is the one answer for an unknown, expired, revoked
// or used invitation, so the response does not show which condition failed.
func errInvitationInvalid() error { return ErrNotFound("invitation") }

// AcceptInvitation applies the rate limits of the contract before it looks
// at the secret: 10 calls per invitation display prefix and 10 per user per
// minute, and the shared per-client bucket.
func (h MemberHandler) AcceptInvitation(ctx context.Context, req *connect.Request[sandrunv1.AcceptInvitationRequest]) (*connect.Response[sandrunv1.AcceptInvitationResponse], error) {
	p, err := h.RequireUser(ctx)
	if err != nil {
		return nil, err
	}
	secret := req.Msg.GetInvitationSecret()
	if ok, retry := h.Limits.PerPrefix.Allow("invitation:"+auth.DisplayPrefix(auth.SecretInvitation, secret), 1); !ok {
		return nil, ErrRateLimited(retry)
	}
	if ok, retry := h.Limits.PerUser.Allow("accept-invitation:"+p.UserID, 1); !ok {
		return nil, ErrRateLimited(retry)
	}
	if addr := ClientAddr(ctx); addr != "" {
		if ok, retry := h.Limits.PerClient.Allow(addr, 1); !ok {
			return nil, ErrRateLimited(retry)
		}
	}
	if !auth.WellFormed(auth.SecretInvitation, secret) {
		return nil, errInvitationInvalid()
	}
	hash := auth.HashSecret(secret)
	var resp *sandrunv1.AcceptInvitationResponse
	// acceptedID names the invitation in the logs of an uncertain COMMIT, and
	// settled is the status that PostgreSQL reports for that transaction.
	var acceptedID string
	var settled db.CommitOutcome
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		resp = nil
		// The callback makes InTx ask PostgreSQL for the final status of an
		// uncertain COMMIT before it returns.
		db.OnCommitSettled(tx, func(outcome db.CommitOutcome) { settled = outcome })
		// Lock order: organization row first, invitation row second, the
		// order of DeleteOrganization. The first read takes no lock and only
		// names the organization; every condition is checked again under
		// both locks.
		var preOrgID string
		err := tx.QueryRow(ctx, `SELECT organization_id::text FROM invitations
			WHERE secret_sha256 = $1 AND accept_time IS NULL AND revoke_time IS NULL AND expire_time > $2`, hash, h.NowUTC()).Scan(&preOrgID)
		if errors.Is(err, pgx.ErrNoRows) {
			return errInvitationInvalid()
		}
		if err != nil {
			return err
		}
		if err := LockOrganizationShare(ctx, tx, preOrgID); err != nil {
			if connect.CodeOf(err) == connect.CodeNotFound {
				// A deletion removed the organization and its invitations.
				return errInvitationInvalid()
			}
			return err
		}
		var invID, orgID, orgName string
		var role int16
		var stored []byte
		var orgCreated, expireTime time.Time
		var maxDev *int32
		var settingsRevision int64
		err = tx.QueryRow(ctx, `SELECT i.invitation_id::text, i.organization_id::text, i.role, i.secret_sha256, o.name, o.create_time, o.max_dev_sessions_per_user, o.settings_revision, i.expire_time
			FROM invitations i JOIN organizations o ON o.organization_id = i.organization_id
			WHERE i.secret_sha256 = $1 AND i.accept_time IS NULL AND i.revoke_time IS NULL
			FOR UPDATE OF i`, hash).Scan(&invID, &orgID, &role, &stored, &orgName, &orgCreated, &maxDev, &settingsRevision, &expireTime)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !auth.HashEqual(stored, hash)) {
			return errInvitationInvalid()
		}
		if err != nil {
			return err
		}
		// The invitation can expire while the transaction waits for either lock.
		now := h.NowUTC()
		if !now.Before(expireTime) {
			return errInvitationInvalid()
		}
		SetRPCOrganization(ctx, orgID)
		membershipID := NewID()
		// ON CONFLICT turns a second membership of the same user (also from
		// a concurrent acceptance) into zero returned rows. RETURNING reads
		// back the stored join_time, which PostgreSQL keeps at microsecond
		// precision, so the response matches ListMembers and UpdateMemberRole.
		// The clock sample above still decides expiry and accept_time.
		var joinTime time.Time
		err = tx.QueryRow(ctx, `INSERT INTO memberships (membership_id, organization_id, user_id, role, join_time) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (organization_id, user_id) DO NOTHING RETURNING join_time`, membershipID, orgID, p.UserID, role, now).Scan(&joinTime)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrAlreadyExists("the caller is already a member of the organization")
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE invitations SET accept_time = $2, accepted_by_user_id = $3 WHERE invitation_id = $1", invID, now, p.UserID); err != nil {
			return err
		}
		if err := h.WriteAudit(ctx, tx, AuditEvent{
			OrganizationID: orgID, Action: sandrunv1.AuditAction_AUDIT_ACTION_MEMBER_JOINED, Actor: p,
			TargetKind: sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_MEMBERSHIP, TargetID: membershipID, SubjectUserID: p.UserID,
		}); err != nil {
			return err
		}
		acceptedID = invID
		resp = &sandrunv1.AcceptInvitationResponse{
			Organization: organizationProto(orgID, orgName, orgCreated, sandrunv1.Role(role), maxDev, settingsRevision),
			Member:       &sandrunv1.Member{OrganizationId: orgID, UserId: p.UserID, Role: sandrunv1.Role(role), JoinTime: prototime.Timestamp(joinTime)},
		}
		return nil
	})
	if err != nil {
		// COMMIT can fail after PostgreSQL committed, for example when the
		// connection drops before the reply. The invitation is then used, so a
		// retry would answer not_found although the caller is a member. Return
		// the response only when PostgreSQL reports this transaction as
		// committed; resp is set only after the body finished.
		if resp != nil && !db.CommitRejected(err) {
			attrs := []any{slog.String("organization_id", resp.GetOrganization().GetOrganizationId()),
				slog.String("invitation_id", acceptedID), slog.Any("commit_error", err)}
			switch settled {
			case db.CommitOutcomeCommitted:
				h.Logger.WarnContext(ctx, "invitation_accept_commit_recovered", attrs...)
				return connect.NewResponse(resp), nil
			case db.CommitOutcomeAborted:
				// Nothing was stored, so the invitation is still usable.
				h.Logger.WarnContext(ctx, "invitation_accept_commit_aborted", attrs...)
				return nil, ErrUnavailable("invitation was not accepted; retry the request")
			default:
				// The transaction may still commit later, so neither success
				// nor a retry is safe to promise.
				h.Logger.ErrorContext(ctx, "invitation_accept_commit_unknown", attrs...)
			}
		}
		return nil, h.Internal(ctx, "accept invitation", err)
	}
	return connect.NewResponse(resp), nil
}

func (h MemberHandler) ListMembers(ctx context.Context, req *connect.Request[sandrunv1.ListMembersRequest]) (*connect.Response[sandrunv1.ListMembersResponse], error) {
	c, err := h.Authorize(ctx, h.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionRead)
	if err != nil {
		return nil, err
	}
	limit, after, err := PageArgs(req.Msg.GetPageSize(), req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	rows, err := h.DB.Pool.Query(ctx, `SELECT membership_id::text, user_id, role, join_time FROM memberships
		WHERE organization_id = $1 AND membership_id > $2 ORDER BY membership_id LIMIT $3`, c.OrganizationID, AfterKey(after), limit)
	if err != nil {
		return nil, h.Internal(ctx, "list members", err)
	}
	defer rows.Close()
	resp := &sandrunv1.ListMembersResponse{}
	last := ""
	var userIDs []string
	for rows.Next() {
		m := &sandrunv1.Member{OrganizationId: c.OrganizationID}
		var role int16
		var joined time.Time
		if err := rows.Scan(&last, &m.UserId, &role, &joined); err != nil {
			return nil, h.Internal(ctx, "list members", err)
		}
		m.Role = sandrunv1.Role(role)
		m.JoinTime = prototime.Timestamp(joined)
		resp.Members = append(resp.Members, m)
		userIDs = append(userIDs, m.UserId)
	}
	if err := rows.Err(); err != nil {
		return nil, h.Internal(ctx, "list members", err)
	}
	// Display names come from Delino Accounts only for the members of this
	// page; when the API is unavailable the members are returned without
	// them.
	if h.DisplayNames != nil && len(userIDs) > 0 {
		names, err := h.DisplayNames.DisplayNames(ctx, userIDs)
		if err != nil {
			// A source may return a partial map together with an error.
			// Apply no name then, so the roster stays consistent with the
			// DisplayNameSource contract.
			h.Logger.WarnContext(ctx, "display_names_unavailable", slog.Any("error", err))
		} else {
			for _, m := range resp.Members {
				m.DisplayName = names[m.UserId]
			}
		}
	}
	resp.NextPageToken = NextPageToken(len(resp.Members), limit, last)
	return connect.NewResponse(resp), nil
}

func validateMembershipTargetUserID(userID string) error {
	if userID == "" {
		return ErrInvalidf("invalid user_id: is required")
	}
	if strings.IndexByte(userID, 0) >= 0 {
		return ErrInvalidf("invalid user_id: must not contain NUL")
	}
	return nil
}

// loadMembershipForUpdate locks and returns the membership ID and role of
// userID.
func loadMembershipForUpdate(ctx context.Context, q db.Querier, orgID, userID string) (string, sandrunv1.Role, error) {
	var id string
	var role int16
	err := q.QueryRow(ctx, "SELECT membership_id::text, role FROM memberships WHERE organization_id = $1 AND user_id = $2 FOR UPDATE", orgID, userID).Scan(&id, &role)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", 0, ErrNotFound("member")
	}
	return id, sandrunv1.Role(role), err
}

// lockMembershipTarget locks the caller and target together in user_id order
// after the organization lock. Recheck the caller's role under the lock so
// two members acting on each other cannot both commit.
// Self changes lock one row, and the handler checks its locked role.
func lockMembershipTarget(ctx context.Context, tx pgx.Tx, c Caller, target string) (string, sandrunv1.Role, error) {
	if target == c.UserID {
		return loadMembershipForUpdate(ctx, tx, c.OrganizationID, target)
	}

	rows, err := tx.Query(ctx, `SELECT user_id, membership_id::text, role FROM memberships
		WHERE organization_id = $1 AND user_id = ANY($2)
		ORDER BY user_id FOR UPDATE`, c.OrganizationID, []string{c.UserID, target})
	if err != nil {
		return "", 0, err
	}
	type membership struct {
		UserID string
		ID     string
		Role   sandrunv1.Role
	}
	memberships, err := pgx.CollectRows(rows, pgx.RowToStructByPos[membership])
	if err != nil {
		return "", 0, err
	}

	var caller, member membership
	for _, row := range memberships {
		if row.UserID == c.UserID {
			caller = row
		} else {
			member = row
		}
	}
	if caller.ID == "" {
		return "", 0, ErrNotFound("organization")
	}
	if !authz.RoleAllowed(caller.Role, authz.ActionManageMembers) {
		return "", 0, ErrPermission("the caller's role does not allow this action")
	}
	if member.ID == "" {
		return "", 0, ErrNotFound("member")
	}
	return member.ID, member.Role, nil
}

// The caller holds the creator's membership lock. Revoke before writing the
// membership row so this transaction can wait for an in-flight acceptance
// without blocking that acceptance's membership insert.
//
// Lock the candidate pending invitations in invitation ID order first. The
// lock can wait on another transaction, so read the service clock only after
// every row is locked. Then revoke and audit only the rows that are still
// unexpired. An invitation that expires during the wait keeps a NULL
// revoke_time and gets no audit event.
func (h MemberHandler) revokeInvitationsByCreatorTx(ctx context.Context, tx pgx.Tx, orgID, userID string, actor auth.Principal) (int, error) {
	rows, err := tx.Query(ctx, `SELECT invitation_id::text FROM invitations
		WHERE organization_id = $1 AND created_by_user_id = $2
			AND accept_time IS NULL AND revoke_time IS NULL AND expire_time > $3
		ORDER BY invitation_id FOR UPDATE`, orgID, userID, h.NowUTC())
	if err != nil {
		return 0, err
	}
	lockedIDs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(lockedIDs) == 0 {
		return 0, err
	}

	rows, err = tx.Query(ctx, `UPDATE invitations SET revoke_time = $2
		WHERE invitation_id = ANY($1::text[]::uuid[])
			AND accept_time IS NULL AND revoke_time IS NULL AND expire_time > $2
		RETURNING invitation_id::text`, lockedIDs, h.NowUTC())
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if err := h.WriteAudit(ctx, tx, AuditEvent{
			OrganizationID: orgID, Action: sandrunv1.AuditAction_AUDIT_ACTION_INVITATION_REVOKED, Actor: actor,
			TargetKind: sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_INVITATION, TargetID: id,
		}); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

type invitationRevocationReason string

const (
	invitationsMembershipEnded          invitationRevocationReason = "membership_ended"
	invitationsRoleLostMemberManagement invitationRevocationReason = "role_lost_member_management"
)

func (h MemberHandler) logInvitationRevocations(ctx context.Context, orgID, userID string, count int, reason invitationRevocationReason) {
	if count > 0 {
		h.Logger.InfoContext(ctx, "invitations_revoked_by_membership_change",
			slog.String("organization_id", orgID), slog.String("user_id", userID), slog.Int("count", count), slog.String("reason", string(reason)))
	}
}

func (h MemberHandler) UpdateMemberRole(ctx context.Context, req *connect.Request[sandrunv1.UpdateMemberRoleRequest]) (*connect.Response[sandrunv1.UpdateMemberRoleResponse], error) {
	target := req.Msg.GetUserId()
	role := req.Msg.GetRole()
	var resp *sandrunv1.UpdateMemberRoleResponse
	var revokedInvitations int
	err := h.DB.InTx(ctx, func(tx pgx.Tx) error {
		c, err := h.Authorize(ctx, tx, req.Msg.GetOrganizationId(), authz.ActionManageMembers)
		if err != nil {
			return err
		}
		if err := validateMembershipTargetUserID(target); err != nil {
			return err
		}
		if role != sandrunv1.Role_ROLE_ADMIN && role != sandrunv1.Role_ROLE_MEMBER {
			return ErrInvalidf("invalid role: must be ROLE_ADMIN or ROLE_MEMBER; use TransferOwnership for the owner")
		}
		if err := LockOrganizationShare(ctx, tx, c.OrganizationID); err != nil {
			return err
		}
		membershipID, current, err := lockMembershipTarget(ctx, tx, c, target)
		if err != nil {
			return err
		}
		if current == sandrunv1.Role_ROLE_OWNER {
			return ErrPermission("the owner's role changes only with TransferOwnership")
		}
		// For a self change, the locked target role is also the caller's role.
		if target == c.UserID && !authz.RoleAllowed(current, authz.ActionManageMembers) {
			return ErrPermission("the caller's role does not allow this action")
		}
		if authz.RoleAllowed(current, authz.ActionManageMembers) && !authz.RoleAllowed(role, authz.ActionManageMembers) {
			revokedInvitations, err = h.revokeInvitationsByCreatorTx(ctx, tx, c.OrganizationID, target, c.Principal)
			if err != nil {
				return err
			}
		}
		var joined time.Time
		if err := tx.QueryRow(ctx, "UPDATE memberships SET role = $3 WHERE organization_id = $1 AND user_id = $2 RETURNING join_time", c.OrganizationID, target, int16(role)).Scan(&joined); err != nil {
			return err
		}
		if current != role {
			if err := h.WriteAudit(ctx, tx, AuditEvent{
				OrganizationID: c.OrganizationID, Action: sandrunv1.AuditAction_AUDIT_ACTION_MEMBER_ROLE_CHANGED, Actor: c.Principal,
				TargetKind: sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_MEMBERSHIP, TargetID: membershipID, SubjectUserID: target,
			}); err != nil {
				return err
			}
		}
		resp = &sandrunv1.UpdateMemberRoleResponse{Member: &sandrunv1.Member{OrganizationId: c.OrganizationID, UserId: target, Role: role, JoinTime: prototime.Timestamp(joined)}}
		return nil
	})
	if err != nil {
		return nil, h.Internal(ctx, "update member role", err)
	}
	h.logInvitationRevocations(ctx, resp.Member.GetOrganizationId(), target, revokedInvitations, invitationsRoleLostMemberManagement)
	return connect.NewResponse(resp), nil
}

// membershipEndAttempts bounds the transaction attempts of membership end
// callers that run the end hooks.
const membershipEndAttempts = 3

// ownerMustTransferMessage is the failed_precondition message for an owner who
// leaves, whether RemoveMember sees the owner role before or after it locks
// the membership.
const ownerMustTransferMessage = "the owner must transfer ownership before leaving"

// RemoveMember ends a membership: removal by an owner or admin, or leaving.
// In one transaction it revokes the user's pending invitations and personal
// API keys in the organization, deletes the membership, runs the InTx
// membership end hooks and records the audit events. After the commit it
// runs the AfterCommit hooks to start sandbox cleanup.
//
// Each attempt writes its MEMBER_REMOVED event with an ID that it allocates
// before the transaction. When the body succeeds and COMMIT fails with an
// uncertain outcome (not a PostgreSQL rejection), RemoveMember looks up that
// event with ConfirmMemberRemoval and, when the attempt committed, finishes
// like an acknowledged commit: it logs the invitation revocations and runs the
// membership end callback once, without any write. Any other outcome returns
// the original error and runs no callback.
func (h MemberHandler) RemoveMember(ctx context.Context, req *connect.Request[sandrunv1.RemoveMemberRequest]) (*connect.Response[sandrunv1.RemoveMemberResponse], error) {
	target := req.Msg.GetUserId()
	var end MembershipEnd
	var revokedInvitations int
	// auditID is the MEMBER_REMOVED event ID of the current attempt and
	// bodyDone is true once every statement of that attempt succeeded, so an
	// error afterwards comes from COMMIT. Both are reset by each attempt.
	var auditID string
	bodyDone := false
	remove := func(tx pgx.Tx) error {
		auditID, bodyDone = NewID(), false
		p, err := principal(ctx)
		if err != nil {
			return err
		}
		action := authz.ActionManageMembers
		reason := MembershipRemoved
		if target != "" && target == p.UserID {
			action, reason = authz.ActionLeave, MembershipLeft
		}
		c, err := h.Authorize(ctx, tx, req.Msg.GetOrganizationId(), action)
		if err != nil {
			if action == authz.ActionLeave && c.Role == sandrunv1.Role_ROLE_OWNER {
				return ErrPrecondition(ownerMustTransferMessage)
			}
			return err
		}
		if err := validateMembershipTargetUserID(target); err != nil {
			return err
		}
		if err := LockOrganizationShare(ctx, tx, c.OrganizationID); err != nil {
			return err
		}
		membershipID, role, err := lockMembershipTarget(ctx, tx, c, target)
		if err != nil {
			return err
		}
		if role == sandrunv1.Role_ROLE_OWNER {
			// The pre-check above reads the caller's role without a lock, so a
			// concurrent TransferOwnership can make the caller the owner
			// before the locked read. A locked owner who leaves gets the same
			// error as one that the pre-check saw; removing another owner
			// stays a permission error.
			if action == authz.ActionLeave {
				return ErrPrecondition(ownerMustTransferMessage)
			}
			return ErrPermission("the owner cannot be removed")
		}
		revokedInvitations, err = h.revokeInvitationsByCreatorTx(ctx, tx, c.OrganizationID, target, c.Principal)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM memberships WHERE membership_id = $1", membershipID); err != nil {
			return err
		}
		revoked, err := h.revokeAPIKeysTx(ctx, tx, c.OrganizationID, target, c.Principal)
		if err != nil {
			return err
		}
		end = MembershipEnd{
			OrganizationID: c.OrganizationID, UserID: target, MembershipID: membershipID, Reason: reason,
			Actor: c.Principal, RevokedAPIKeyIDs: revoked,
		}
		if err := h.membershipEndInTx(ctx, tx, end); err != nil {
			return err
		}
		if err := h.WriteAudit(ctx, tx, AuditEvent{
			ID: auditID, OrganizationID: c.OrganizationID, Action: sandrunv1.AuditAction_AUDIT_ACTION_MEMBER_REMOVED, Actor: c.Principal,
			TargetKind: sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_MEMBERSHIP, TargetID: membershipID, SubjectUserID: target,
		}); err != nil {
			return err
		}
		bodyDone = true
		return nil
	}
	for range membershipEndAttempts {
		err := h.DB.InTx(ctx, remove)
		if errors.Is(err, ErrRetryMembershipEnd) {
			continue
		}
		if err != nil {
			// COMMIT can fail after PostgreSQL committed, for example when the
			// connection drops before the reply. Confirm this attempt by its
			// own audit event; the membership state cannot, because another
			// attempt or a rejoin can change it. Any other outcome keeps the
			// original error and runs no callback.
			if bodyDone && !db.CommitRejected(err) {
				committed, lookupErr := h.ConfirmMemberRemoval(ctx, auditID, end.OrganizationID, end.MembershipID)
				attrs := []any{slog.String("organization_id", end.OrganizationID), slog.String("membership_id", end.MembershipID),
					slog.String("audit_event_id", auditID), slog.Any("commit_error", err)}
				switch {
				case lookupErr != nil:
					h.Logger.ErrorContext(ctx, "member_removal_commit_lookup_failed", append(attrs, slog.Any("error", lookupErr))...)
				case committed:
					h.Logger.WarnContext(ctx, "member_removal_commit_recovered", attrs...)
					h.logInvitationRevocations(ctx, end.OrganizationID, target, revokedInvitations, invitationsMembershipEnded)
					h.membershipEndAfterCommit(ctx, end)
					return connect.NewResponse(&sandrunv1.RemoveMemberResponse{}), nil
				default:
					h.Logger.WarnContext(ctx, "member_removal_commit_not_found", attrs...)
				}
			}
			return nil, h.Internal(ctx, "remove member", err)
		}
		h.logInvitationRevocations(ctx, end.OrganizationID, target, revokedInvitations, invitationsMembershipEnded)
		h.membershipEndAfterCommit(ctx, end)
		return connect.NewResponse(&sandrunv1.RemoveMemberResponse{}), nil
	}
	return nil, ErrUnavailable("a dev session is starting; try again")
}
