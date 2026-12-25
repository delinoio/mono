// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/ownsand/validate"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/authz"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
)

// MemberHandler serves MemberService.
type MemberHandler struct{ *Service }

var _ ownsandv1connect.MemberServiceHandler = MemberHandler{}

const invitationColumns = `invitation_id::text, organization_id::text, role, secret_prefix, created_by_kind, created_by_id,
	create_time, expire_time, accept_time, revoke_time`

type invitationRow struct {
	invitation        ownsandv1.Invitation
	expires           time.Time
	accepted, revoked *time.Time
}

func scanInvitation(row pgx.Row) (*invitationRow, error) {
	var decoded invitationRow
	inv := &decoded.invitation
	var role, kind int16
	var createdBy string
	var created time.Time
	if err := row.Scan(&inv.InvitationId, &inv.OrganizationId, &role, &inv.SecretPrefix, &kind, &createdBy, &created, &decoded.expires, &decoded.accepted, &decoded.revoked); err != nil {
		return nil, err
	}
	inv.Role = ownsandv1.Role(role)
	inv.CreatedBy = principalProto(kind, createdBy)
	inv.CreateTime = ts(created)
	inv.ExpireTime = ts(decoded.expires)
	return &decoded, nil
}

func (r *invitationRow) at(now time.Time) *ownsandv1.Invitation {
	inv := &r.invitation
	switch {
	case r.accepted != nil:
		inv.State = ownsandv1.InvitationState_INVITATION_STATE_ACCEPTED
	case r.revoked != nil:
		inv.State = ownsandv1.InvitationState_INVITATION_STATE_REVOKED
	case !now.Before(r.expires):
		inv.State = ownsandv1.InvitationState_INVITATION_STATE_EXPIRED
	default:
		inv.State = ownsandv1.InvitationState_INVITATION_STATE_PENDING
	}
	return inv
}

func scanInvitationAt(row pgx.Row, now time.Time) (*ownsandv1.Invitation, error) {
	inv, err := scanInvitation(row)
	if err != nil {
		return nil, err
	}
	return inv.at(now), nil
}

func (h MemberHandler) CreateInvitation(ctx context.Context, req *connect.Request[ownsandv1.CreateInvitationRequest]) (*connect.Response[ownsandv1.CreateInvitationResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	role := req.Msg.GetRole()
	var resp *ownsandv1.CreateInvitationResponse
	// The invitation and audit event IDs identify this attempt, so the
	// outcome of a COMMIT that failed is reconciled against this attempt and
	// no other creation, see resolveInvitationCreateCommit.
	id, auditID := newID(), newID()
	var prepared bool
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		p, _, err := h.authorize(ctx, tx, orgID, authz.ActionManageMembers)
		if err != nil {
			return err
		}
		if role != ownsandv1.Role_ROLE_ADMIN && role != ownsandv1.Role_ROLE_MEMBER {
			return errInvalidf("invalid role: must be ROLE_ADMIN or ROLE_MEMBER")
		}
		// Share the organization row with the insert below, as its foreign
		// key does, so that a deletion in flight yields not_found instead of
		// a foreign key violation (internal) once the deletion commits.
		if err := lockOrganizationShare(ctx, tx, orgID); err != nil {
			return err
		}
		// A concurrent removal or demotion either commits before this
		// check or waits for this invitation and revokes it.
		var lockedRole int16
		err = tx.QueryRow(ctx, "SELECT role FROM memberships WHERE organization_id = $1 AND user_id = $2 FOR SHARE", orgID, p.ID).Scan(&lockedRole)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound("organization")
		}
		if err != nil {
			return err
		}
		if !authz.RoleAllowed(ownsandv1.Role(lockedRole), authz.ActionManageMembers) {
			return errPermission("the caller's role does not allow this action")
		}
		secret, err := auth.NewSecret(auth.SecretInvitation)
		if err != nil {
			return err
		}
		// The lock is held until COMMIT or ROLLBACK finishes on the server,
		// so commit recovery can wait for a COMMIT that is still settling.
		if err := lockInvitationCreate(ctx, tx, id); err != nil {
			return err
		}
		now := h.now()
		row := tx.QueryRow(ctx, `INSERT INTO invitations (invitation_id, organization_id, role, secret_sha256, secret_prefix, created_by_kind, created_by_id, create_time, expire_time)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING `+invitationColumns,
			id, orgID, int16(role), secret.Hash, secret.DisplayPrefix, int16(p.Kind), p.ID, now, now.Add(invitationLifetime))
		inv, err := scanInvitationAt(row, h.now())
		if err != nil {
			return err
		}
		if err := h.writeAudit(ctx, tx, auditEvent{
			ID: auditID, OrganizationID: orgID, Action: ownsandv1.AuditAction_AUDIT_ACTION_INVITATION_CREATED, Actor: p,
			TargetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_INVITATION, TargetID: id,
		}); err != nil {
			return err
		}
		resp = &ownsandv1.CreateInvitationResponse{Invitation: inv, InvitationSecret: secret.Value}
		prepared = true
		return nil
	})
	if err != nil {
		// COMMIT can fail after PostgreSQL committed, for example when the
		// connection drops before the reply. The secret exists only in resp,
		// so returning an error would strand a committed invitation whose
		// secret nobody holds. The callback succeeds only after its last
		// statement, so a failure of any statement is a definite rollback:
		// pgx sent no COMMIT.
		if !prepared || !db.IsCommitOutcomeUnknown(err) || !h.resolveInvitationCreateCommit(ctx, orgID, id, auditID, err) {
			return nil, h.internal(ctx, "create invitation", err)
		}
	}
	return connect.NewResponse(resp), nil
}

// lockInvitationCreate takes the transaction-scoped advisory lock that
// serializes the create of one invitation ID with the recovery of its commit
// outcome. CreateInvitation takes it before the insert, and
// resolveInvitationCreateCommit takes it before it reads the audit event. The
// generated ID is unique to one request, so the lock never delays another
// create. invID is a generated UUID.
func lockInvitationCreate(ctx context.Context, tx pgx.Tx, invID string) error {
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('ownsand.invitation-create:' || $1::text, 0))", invID)
	return err
}

// resolveInvitationCreateCommit reports whether a CreateInvitation transaction
// whose COMMIT outcome is unknown committed. It looks up the audit event that
// the attempt wrote, by its exact audit_event_id, and requires it to name the
// invitation of the attempt. The invitation row does not answer this: an
// accepted, revoked or deleted invitation changes or loses its row, while the
// audit event survives because audit_events has no foreign key to
// organizations. The lookup ignores request cancellation, because the caller
// has already lost its connection, and is bounded by Timing.CreateFailTimeout.
// It returns true only when the event is committed, so that the caller returns
// the response that it holds in memory. It returns false, and the caller
// reports the original error without a secret, when the event is absent or
// when the lookup itself failed.
//
// The original COMMIT can still be settling on the server when the error
// reaches the caller. A plain read would then see no event although the
// transaction commits a moment later. The original transaction holds the
// advisory lock of the invitation ID until it ends, so the lookup first takes
// the same lock, which waits for the outcome, and then reads the event in a
// new READ COMMITTED statement that sees every commit made before the lock was
// granted. A wait that outlasts the budget is logged as
// invitation_create_commit_lookup_failed with the outcome unresolved, never as
// a rollback. The logs never hold the secret.
func (s *Service) resolveInvitationCreateCommit(ctx context.Context, orgID, invID, auditID string, commitErr error) bool {
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.createFailTimeout())
	defer cancel()
	attrs := []any{slog.String("organization_id", orgID), slog.String("invitation_id", invID), slog.String("audit_event_id", auditID), slog.Any("commit_error", commitErr)}
	// observed is true only after the lock step permitted the lookup and the
	// scan of the audit read succeeded; committed is then the exact answer. A
	// failed scan can leave committed assigned, so committed alone proves
	// nothing. finalErr is the error that ended the read-only lookup
	// transaction after the observation. It never changes the answer, because
	// ending that transaction cannot undo or create a committed audit event.
	var committed, observed bool
	var finalErr error
	attempts, err := s.retryTransientDB(dbCtx, "invitation_create_commit_lookup_retry", attrs, func(c context.Context) error {
		committed, observed, finalErr = false, false, nil
		txErr := s.DB.InTx(c, func(tx pgx.Tx) error {
			if err := lockInvitationCreate(c, tx, invID); err != nil {
				return err
			}
			if err := tx.QueryRow(c, `SELECT EXISTS (SELECT 1 FROM audit_events WHERE organization_id = $1 AND audit_event_id = $2 AND action = $3 AND target_kind = $4 AND target_id = $5)`,
				orgID, auditID, int16(ownsandv1.AuditAction_AUDIT_ACTION_INVITATION_CREATED), int16(ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_INVITATION), invID).Scan(&committed); err != nil {
				return err
			}
			observed = true
			return nil
		})
		if observed {
			// The observation is complete: stop retrying, which would reset it.
			finalErr = txErr
			return nil
		}
		return txErr
	})
	attrs = append(attrs, slog.Int("attempts", attempts))
	if finalErr != nil {
		attrs = append(attrs, slog.Any("lookup_finalization_error", finalErr))
	}
	switch {
	case err != nil:
		s.Logger.ErrorContext(ctx, "invitation_create_commit_lookup_failed", append(attrs, slog.String("outcome", "unresolved"), slog.Any("error", err))...)
		return false
	case committed:
		s.Logger.WarnContext(ctx, "invitation_create_commit_recovered", attrs...)
		return true
	default:
		s.Logger.WarnContext(ctx, "invitation_create_commit_not_found", attrs...)
		return false
	}
}

func (h MemberHandler) ListInvitations(ctx context.Context, req *connect.Request[ownsandv1.ListInvitationsRequest]) (*connect.Response[ownsandv1.ListInvitationsResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	if _, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionManageMembers); err != nil {
		return nil, err
	}
	limit, after, err := pageArgs(req.Msg.GetPageSize(), req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	// One cutoff selects the rows and derives their state, so every returned
	// invitation is pending as of the cutoff even when the clock passes an
	// expiry while the page is read.
	cutoff := h.now()
	rows, err := h.DB.Pool.Query(ctx, `SELECT `+invitationColumns+` FROM invitations
		WHERE organization_id = $1 AND invitation_id > $2 AND accept_time IS NULL AND revoke_time IS NULL AND expire_time > $3
		ORDER BY invitation_id LIMIT $4`, orgID, afterKey(after), cutoff, limit)
	if err != nil {
		return nil, h.internal(ctx, "list invitations", err)
	}
	resp := &ownsandv1.ListInvitationsResponse{}
	resp.Invitations, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*ownsandv1.Invitation, error) {
		return scanInvitationAt(row, cutoff)
	})
	if err != nil {
		return nil, h.internal(ctx, "list invitations", err)
	}
	last := ""
	if n := len(resp.Invitations); n > 0 {
		last = resp.Invitations[n-1].GetInvitationId()
	}
	resp.NextPageToken = nextPageToken(len(resp.Invitations), limit, last)
	return connect.NewResponse(resp), nil
}

func (h MemberHandler) RevokeInvitation(ctx context.Context, req *connect.Request[ownsandv1.RevokeInvitationRequest]) (*connect.Response[ownsandv1.RevokeInvitationResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	rawInvID := req.Msg.GetInvitationId()
	var resp *ownsandv1.RevokeInvitationResponse
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		p, _, err := h.authorize(ctx, tx, orgID, authz.ActionManageMembers)
		if err != nil {
			return err
		}
		invID, err := normalizeID("invitation_id", rawInvID)
		if err != nil {
			return err
		}
		// authorize read the caller's role without a lock. Take the
		// organization share and then the caller's membership FOR SHARE, as
		// CreateInvitation does, and read the role again under that lock
		// before the invitation row lock: a removal or demotion of the caller
		// that commits first rejects the revocation with the errors of
		// authorize, and one that arrives later waits for this transaction.
		// Only users reach this point, because API keys cannot manage members.
		if err := lockOrganizationShare(ctx, tx, orgID); err != nil {
			return err
		}
		if err := lockCallerMembership(ctx, tx, orgID, p.ID); err != nil {
			return err
		}
		locked, err := scanInvitation(tx.QueryRow(ctx, "SELECT "+invitationColumns+" FROM invitations WHERE organization_id = $1 AND invitation_id = $2 FOR UPDATE", orgID, invID))
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound("invitation")
		}
		if err != nil {
			return err
		}
		// Scan can wait for the locked row even after QueryRow returns.
		now := h.now()
		if locked.at(now).GetState() != ownsandv1.InvitationState_INVITATION_STATE_PENDING {
			return errPrecondition("only a pending invitation can be revoked")
		}
		inv, err := scanInvitationAt(tx.QueryRow(ctx, "UPDATE invitations SET revoke_time = $3 WHERE organization_id = $1 AND invitation_id = $2 RETURNING "+invitationColumns, orgID, invID, now), now)
		if err != nil {
			return err
		}
		if err := h.writeAudit(ctx, tx, auditEvent{
			OrganizationID: orgID, Action: ownsandv1.AuditAction_AUDIT_ACTION_INVITATION_REVOKED, Actor: p,
			TargetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_INVITATION, TargetID: invID,
		}); err != nil {
			return err
		}
		resp = &ownsandv1.RevokeInvitationResponse{Invitation: inv}
		return nil
	})
	if err != nil {
		return nil, h.internal(ctx, "revoke invitation", err)
	}
	return connect.NewResponse(resp), nil
}

// errInvitationInvalid is the one answer for an unknown, expired, revoked
// or used invitation, so the response does not show which condition failed.
func errInvitationInvalid() error { return errNotFound("invitation") }

func (h MemberHandler) AcceptInvitation(ctx context.Context, req *connect.Request[ownsandv1.AcceptInvitationRequest]) (*connect.Response[ownsandv1.AcceptInvitationResponse], error) {
	p, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	secret := req.Msg.GetInvitationSecret()
	prefix := auth.DisplayPrefix(secret)
	if ok, retry := h.Limits.PerPrefix.Allow("invitation:"+prefix, 1); !ok {
		return nil, errRateLimited(retry)
	}
	if ok, retry := h.Limits.PerDevice.Allow("invitation-user:"+p.ID, 1); !ok {
		return nil, errRateLimited(retry)
	}
	if addr := clientAddr(ctx); addr != "" {
		if ok, retry := h.Limits.PerClient.Allow(addr, 1); !ok {
			return nil, errRateLimited(retry)
		}
	}
	if !auth.WellFormed(auth.SecretInvitation, secret) {
		return nil, errInvitationInvalid()
	}
	hash := auth.HashSecret(secret)
	var resp *ownsandv1.AcceptInvitationResponse
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		// Lock order: organization row first, invitation row second, the
		// order of DeleteOrganization. The membership insert takes a share of
		// the organization row through its foreign key, so holding the
		// invitation row while waiting for that share would deadlock with a
		// deletion that holds the organization row and waits for the
		// invitation row. The first read takes no lock and only names the
		// organization; every condition is checked again under both locks.
		var preOrgID string
		err := tx.QueryRow(ctx, `SELECT organization_id::text FROM invitations
			WHERE secret_sha256 = $1 AND accept_time IS NULL AND revoke_time IS NULL AND expire_time > $2`, hash, h.now()).Scan(&preOrgID)
		if errors.Is(err, pgx.ErrNoRows) {
			return errInvitationInvalid()
		}
		if err != nil {
			return err
		}
		var locked int
		err = tx.QueryRow(ctx, "SELECT 1 FROM organizations WHERE organization_id = $1 FOR KEY SHARE", preOrgID).Scan(&locked)
		if errors.Is(err, pgx.ErrNoRows) {
			// A deletion removed the organization and its invitations.
			return errInvitationInvalid()
		}
		if err != nil {
			return err
		}
		var invID, orgID, orgName string
		var role int16
		var stored []byte
		var orgCreated, expireTime time.Time
		err = tx.QueryRow(ctx, `SELECT i.invitation_id::text, i.organization_id::text, i.role, i.secret_sha256, o.name, o.create_time, i.expire_time
			FROM invitations i JOIN organizations o ON o.organization_id = i.organization_id
			WHERE i.secret_sha256 = $1 AND i.accept_time IS NULL AND i.revoke_time IS NULL AND i.expire_time > $2
			FOR UPDATE OF i`, hash, h.now()).Scan(&invID, &orgID, &role, &stored, &orgName, &orgCreated, &expireTime)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !auth.HashEqual(stored, hash)) {
			return errInvitationInvalid()
		}
		if err != nil {
			return err
		}
		// The expiry predicate above binds a timestamp taken before the wait
		// for the row lock, so an invitation can expire while the statement
		// waits. Compare again with the time after the lock and before any
		// write.
		now := h.now()
		if !now.Before(expireTime) {
			return errInvitationInvalid()
		}
		setRPCOrganization(ctx, orgID)
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM memberships WHERE organization_id = $1 AND user_id = $2)", orgID, p.ID).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return errAlreadyExists("the caller is already a member of the organization")
		}
		membershipID := newID()
		// Two concurrent acceptances by the same user can both pass the
		// existence check above. ON CONFLICT turns the loser's unique
		// violation into no returned row, so it gets already_exists
		// instead of an internal error. Other SQL errors stay internal.
		// RETURNING reads back the stored join_time: the column keeps
		// microseconds, so the response must not carry the clock's
		// nanoseconds that ListMembers and UpdateMemberRole never return.
		var joinTime time.Time
		err = tx.QueryRow(ctx, "INSERT INTO memberships (membership_id, organization_id, user_id, role, join_time) VALUES ($1, $2, $3, $4, $5) ON CONFLICT (organization_id, user_id) DO NOTHING RETURNING join_time",
			membershipID, orgID, p.ID, role, now).Scan(&joinTime)
		if errors.Is(err, pgx.ErrNoRows) {
			return errAlreadyExists("the caller is already a member of the organization")
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE invitations SET accept_time = $2, accepted_by = $3 WHERE invitation_id = $1", invID, now, p.ID); err != nil {
			return err
		}
		if err := h.writeAudit(ctx, tx, auditEvent{
			OrganizationID: orgID, Action: ownsandv1.AuditAction_AUDIT_ACTION_MEMBER_JOINED, Actor: p,
			TargetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_MEMBERSHIP, TargetID: membershipID,
		}); err != nil {
			return err
		}
		resp = &ownsandv1.AcceptInvitationResponse{
			Organization: organizationProto(orgID, orgName, orgCreated, ownsandv1.Role(role)),
			Member:       &ownsandv1.Member{OrganizationId: orgID, UserId: p.ID, Role: ownsandv1.Role(role), JoinTime: ts(joinTime)},
		}
		return nil
	})
	if err != nil {
		return nil, h.internal(ctx, "accept invitation", err)
	}
	return connect.NewResponse(resp), nil
}

func (h MemberHandler) ListMembers(ctx context.Context, req *connect.Request[ownsandv1.ListMembersRequest]) (*connect.Response[ownsandv1.ListMembersResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	if _, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionReadOrganization); err != nil {
		return nil, err
	}
	limit, after, err := pageArgs(req.Msg.GetPageSize(), req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	rows, err := h.DB.Pool.Query(ctx, `SELECT membership_id::text, user_id, role, join_time FROM memberships
		WHERE organization_id = $1 AND membership_id > $2 ORDER BY membership_id LIMIT $3`, orgID, afterKey(after), limit)
	if err != nil {
		return nil, h.internal(ctx, "list members", err)
	}
	defer rows.Close()
	resp := &ownsandv1.ListMembersResponse{}
	last := ""
	var userIDs []string
	for rows.Next() {
		var m ownsandv1.Member
		var role int16
		var joined time.Time
		if err := rows.Scan(&last, &m.UserId, &role, &joined); err != nil {
			return nil, h.internal(ctx, "list members", err)
		}
		m.OrganizationId = orgID
		m.Role = ownsandv1.Role(role)
		m.JoinTime = ts(joined)
		resp.Members = append(resp.Members, &m)
		userIDs = append(userIDs, m.UserId)
	}
	if err := rows.Err(); err != nil {
		return nil, h.internal(ctx, "list members", err)
	}
	// Display names come from delino-accounts only for the members of this
	// page; when the API is unavailable the members are returned without
	// them.
	if h.DisplayNames != nil && len(userIDs) > 0 {
		names, err := h.DisplayNames.DisplayNames(ctx, userIDs)
		if err != nil {
			h.Logger.WarnContext(ctx, "display_names_unavailable", slog.Any("error", err))
		}
		for _, m := range resp.Members {
			m.DisplayName = names[m.UserId]
		}
	}
	resp.NextPageToken = nextPageToken(len(resp.Members), limit, last)
	return connect.NewResponse(resp), nil
}

// lockMembershipForChange locks the organization before its memberships and
// invitations, in the same order as organization deletion.
//
// callerID is the user who changes the membership of userID, or empty when
// the caller needs no membership recheck (a user who changes their own
// membership, or a credential without a membership). The caller's row is
// locked FOR SHARE and the target's FOR UPDATE, and the one with the smaller
// user ID is locked first. Two concurrent changes in which each caller
// changes the other's membership therefore lock the rows in the same order
// and cannot deadlock, while changes by the same caller still run
// concurrently. The caller's role is read again under that lock and held
// through commit, so a demotion or removal of the caller that commits first
// rejects this change, and one that arrives later waits for it.
func lockMembershipForChange(ctx context.Context, tx pgx.Tx, orgID, callerID, userID string) (membershipID string, role ownsandv1.Role, err error) {
	if err := lockOrganizationShare(ctx, tx, orgID); err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			return "", 0, errNotFound("member")
		}
		return "", 0, err
	}
	lockCaller := callerID != "" && callerID != userID
	callerFirst := lockCaller && callerID < userID
	if callerFirst {
		if err := lockCallerMembership(ctx, tx, orgID, callerID); err != nil {
			return "", 0, err
		}
	}
	var r int16
	err = tx.QueryRow(ctx, "SELECT membership_id::text, role FROM memberships WHERE organization_id = $1 AND user_id = $2 FOR UPDATE", orgID, userID).Scan(&membershipID, &r)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", 0, errNotFound("member")
	}
	if err != nil {
		return "", 0, err
	}
	if lockCaller && !callerFirst {
		if err := lockCallerMembership(ctx, tx, orgID, callerID); err != nil {
			return "", 0, err
		}
	}
	return membershipID, ownsandv1.Role(r), nil
}

// lockCallerMembership reads the caller's role under FOR SHARE and requires
// that it still allows ActionManageMembers, with the errors of authorize: the
// organization is not found when the caller's membership ended.
func lockCallerMembership(ctx context.Context, tx pgx.Tx, orgID, callerID string) error {
	var r int16
	err := tx.QueryRow(ctx, "SELECT role FROM memberships WHERE organization_id = $1 AND user_id = $2 FOR SHARE", orgID, callerID).Scan(&r)
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound("organization")
	}
	if err != nil {
		return err
	}
	if !authz.RoleAllowed(ownsandv1.Role(r), authz.ActionManageMembers) {
		return errPermission("the caller's role does not allow this action")
	}
	return nil
}

// The caller holds the creator's membership lock. Revoke before writing the
// membership row so an acceptance that already locked an invitation can
// finish its membership insert while this transaction waits.
func (h MemberHandler) revokeInvitationsByCreatorTx(ctx context.Context, tx pgx.Tx, orgID, userID string, actor auth.Principal) (int, error) {
	rows, err := tx.Query(ctx, `SELECT invitation_id::text FROM invitations
		WHERE organization_id = $1 AND created_by_kind = $2 AND created_by_id = $3
			AND accept_time IS NULL AND revoke_time IS NULL AND expire_time > $4
		ORDER BY invitations.invitation_id FOR UPDATE`, orgID, int16(ownsandv1.PrincipalKind_PRINCIPAL_KIND_USER), userID, h.now())
	if err != nil {
		return 0, err
	}
	lockedIDs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(lockedIDs) == 0 {
		return 0, err
	}

	// The locked read can wait. Recheck expiry after it has locked every row.
	now := h.now()
	rows, err = tx.Query(ctx, `UPDATE invitations SET revoke_time = $2
		WHERE invitation_id = ANY($1::text[]::uuid[])
			AND accept_time IS NULL AND revoke_time IS NULL AND expire_time > $2
		RETURNING invitation_id::text`, lockedIDs, now)
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if err := h.writeAudit(ctx, tx, auditEvent{
			OrganizationID: orgID, Action: ownsandv1.AuditAction_AUDIT_ACTION_INVITATION_REVOKED, Actor: actor,
			TargetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_INVITATION, TargetID: id,
		}); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

// memberManagerID returns the user ID whose membership authorizes a member
// management RPC, or empty for a credential without a membership.
func memberManagerID(p auth.Principal) string {
	if p.IsUser() {
		return p.ID
	}
	return ""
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

func (h MemberHandler) UpdateMemberRole(ctx context.Context, req *connect.Request[ownsandv1.UpdateMemberRoleRequest]) (*connect.Response[ownsandv1.UpdateMemberRoleResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	target := req.Msg.GetUserId()
	role := req.Msg.GetRole()
	var resp *ownsandv1.UpdateMemberRoleResponse
	var revokedInvitations int
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		p, _, err := h.authorize(ctx, tx, orgID, authz.ActionManageMembers)
		if err != nil {
			return err
		}
		if target == "" {
			return errInvalidf("invalid user_id: is required")
		}
		if err := validate.NoNUL("user_id", target); err != nil {
			return errInvalid(err)
		}
		if role != ownsandv1.Role_ROLE_ADMIN && role != ownsandv1.Role_ROLE_MEMBER {
			return errInvalidf("invalid role: must be ROLE_ADMIN or ROLE_MEMBER; use TransferOwnership for the owner")
		}
		membershipID, current, err := lockMembershipForChange(ctx, tx, orgID, memberManagerID(p), target)
		if err != nil {
			return err
		}
		if current == ownsandv1.Role_ROLE_OWNER {
			return errPermission("the owner's role changes only with TransferOwnership")
		}
		if p.IsUser() && target == p.ID && !authz.RoleAllowed(current, authz.ActionManageMembers) {
			return errPermission("the caller's role does not allow this action")
		}
		if authz.RoleAllowed(current, authz.ActionManageMembers) && !authz.RoleAllowed(role, authz.ActionManageMembers) {
			revokedInvitations, err = h.revokeInvitationsByCreatorTx(ctx, tx, orgID, target, p)
			if err != nil {
				return err
			}
		}
		var joined time.Time
		if err := tx.QueryRow(ctx, "UPDATE memberships SET role = $3 WHERE organization_id = $1 AND user_id = $2 RETURNING join_time", orgID, target, int16(role)).Scan(&joined); err != nil {
			return err
		}
		if err := h.writeAudit(ctx, tx, auditEvent{
			OrganizationID: orgID, Action: ownsandv1.AuditAction_AUDIT_ACTION_MEMBER_ROLE_CHANGED, Actor: p,
			TargetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_MEMBERSHIP, TargetID: membershipID,
		}); err != nil {
			return err
		}
		resp = &ownsandv1.UpdateMemberRoleResponse{Member: &ownsandv1.Member{OrganizationId: orgID, UserId: target, Role: role, JoinTime: ts(joined)}}
		return nil
	})
	if err != nil {
		return nil, h.internal(ctx, "update member role", err)
	}
	h.logInvitationRevocations(ctx, orgID, target, revokedInvitations, invitationsRoleLostMemberManagement)
	return connect.NewResponse(resp), nil
}

func (h MemberHandler) RemoveMember(ctx context.Context, req *connect.Request[ownsandv1.RemoveMemberRequest]) (*connect.Response[ownsandv1.RemoveMemberResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	target := req.Msg.GetUserId()
	var revokedInvitations int
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		p, err := principal(ctx)
		if err != nil {
			return err
		}
		action := authz.ActionManageMembers
		if p.IsUser() && target == p.ID {
			action = authz.ActionLeave
		}
		p, callerRole, err := h.authorize(ctx, tx, orgID, action)
		if err != nil {
			if action == authz.ActionLeave && callerRole == ownsandv1.Role_ROLE_OWNER {
				return errPrecondition("the owner must transfer ownership before leaving")
			}
			return err
		}
		if target == "" {
			return errInvalidf("invalid user_id: is required")
		}
		if err := validate.NoNUL("user_id", target); err != nil {
			return errInvalid(err)
		}
		// A self-removal needs no recheck of the caller: ActionLeave allows
		// every role but the owner, and the target lock covers the caller's
		// own row.
		callerID := ""
		if action == authz.ActionManageMembers {
			callerID = memberManagerID(p)
		}
		membershipID, role, err := lockMembershipForChange(ctx, tx, orgID, callerID, target)
		if err != nil {
			return err
		}
		if role == ownsandv1.Role_ROLE_OWNER {
			return errPermission("the owner cannot be removed")
		}
		revokedInvitations, err = h.revokeInvitationsByCreatorTx(ctx, tx, orgID, target, p)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM memberships WHERE organization_id = $1 AND user_id = $2", orgID, target); err != nil {
			return err
		}
		if err := events.Write(ctx, tx, events.Event{Kind: events.KindMembershipEnded, OrganizationID: orgID, UserID: target}); err != nil {
			return err
		}
		return h.writeAudit(ctx, tx, auditEvent{
			OrganizationID: orgID, Action: ownsandv1.AuditAction_AUDIT_ACTION_MEMBER_REMOVED, Actor: p,
			TargetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_MEMBERSHIP, TargetID: membershipID,
		})
	})
	if err != nil {
		return nil, h.internal(ctx, "remove member", err)
	}
	h.logInvitationRevocations(ctx, orgID, target, revokedInvitations, invitationsMembershipEnded)
	h.notify()
	return connect.NewResponse(&ownsandv1.RemoveMemberResponse{}), nil
}
