// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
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

// OrganizationHandler serves OrganizationService.
type OrganizationHandler struct {
	*Service
	sandrunv1connect.UnimplementedOrganizationServiceHandler
}

// FixtureOrganizations drives transactions on historical projections in
// database tests. The hosted server registers only OrganizationHandler.
type FixtureOrganizations struct{ OrganizationHandler }

var _ sandrunv1connect.OrganizationServiceHandler = OrganizationHandler{}

// settingsPathMaxDevSessions is the only field mask path of
// UpdateOrganizationSettings.
const settingsPathMaxDevSessions = "max_dev_sessions_per_user"

// initialSettingsRevision is the settings_revision of a new organization. It
// matches the column default of the organizations table.
const initialSettingsRevision int64 = 1

func organizationProto(id, name string, created time.Time, role sandrunv1.Role, maxDevSessions *int32, settingsRevision int64) *sandrunv1.Organization {
	return &sandrunv1.Organization{
		OrganizationId: id, Name: name, CreateTime: prototime.Timestamp(created), CallerRole: role,
		Settings:         &sandrunv1.OrganizationSettings{MaxDevSessionsPerUser: maxDevSessions},
		SettingsRevision: settingsRevision,
	}
}

func (h FixtureOrganizations) CreateOrganization(ctx context.Context, req *connect.Request[sandrunv1.CreateOrganizationRequest]) (*connect.Response[sandrunv1.CreateOrganizationResponse], error) {
	p, err := h.RequireUser(ctx)
	if err != nil {
		return nil, err
	}
	name := req.Msg.GetName()
	if err := ValidateName("name", name, maxOrganizationNameLength); err != nil {
		return nil, err
	}
	orgID := NewID()
	now := h.NowUTC()
	SetRPCOrganization(ctx, orgID)
	// settled is the status that PostgreSQL reports for the transaction after
	// an uncertain COMMIT. It stays unknown when COMMIT succeeds or fails
	// without such a status.
	var settled db.CommitOutcome
	// createTime is the stored create_time reported in the response.
	createTime := now
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		// The callback makes InTx ask PostgreSQL for the final status of an
		// uncertain COMMIT before it returns.
		db.OnCommitSettled(tx, func(outcome db.CommitOutcome) { settled = outcome })
		// PostgreSQL stores timestamptz at microsecond precision, so read the
		// stored create_time back and report it, like every other RPC does,
		// instead of the unrounded clock value.
		var stored time.Time
		if err := tx.QueryRow(ctx, "INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, $2, $3) RETURNING create_time", orgID, name, now).Scan(&stored); err != nil {
			return err
		}
		createTime = stored
		membershipID := NewID()
		if _, err := tx.Exec(ctx, "INSERT INTO memberships (membership_id, organization_id, user_id, role, join_time) VALUES ($1, $2, $3, $4, $5)",
			membershipID, orgID, p.UserID, int16(sandrunv1.Role_ROLE_OWNER), now); err != nil {
			return err
		}
		return h.WriteAudit(ctx, tx, AuditEvent{
			OrganizationID: orgID, Action: sandrunv1.AuditAction_AUDIT_ACTION_ORGANIZATION_CREATED, Actor: p,
			TargetKind: sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_ORGANIZATION, TargetID: orgID,
		})
	})
	if err != nil {
		// COMMIT can fail after PostgreSQL committed, for example when the
		// connection drops before the reply. The generated organization ID
		// identifies this request's rows, so a client retry would create a
		// duplicate organization. Resolve the outcome by that ID.
		if db.CommitRejected(err) {
			return nil, h.Internal(ctx, "create organization", err)
		}
		settledCommitted := settled == db.CommitOutcomeCommitted
		created, status := h.resolveOrganizationCreate(ctx, orgID, p.UserID, settled, err)
		switch {
		case status == organizationCreateCommitted:
			createTime = created
		case settledCommitted:
			// PostgreSQL reported the transaction as committed, so the
			// response is correct even when the lookup failed or found no
			// rows, for example because the owner already deleted the new
			// organization. createTime holds the stored create_time.
		case status == organizationCreateAbsent && settled == db.CommitOutcomeAborted:
			// Only a transaction that PostgreSQL reported as aborted proves
			// that nothing was or will be created, so a retry is safe.
			return nil, ErrUnavailable("organization was not created; retry the request")
		default:
			// The lookup failed, or it found no rows while the transaction
			// may still commit. A retry could create a duplicate organization.
			return nil, h.Internal(ctx, "create organization", err)
		}
	}
	return connect.NewResponse(&sandrunv1.CreateOrganizationResponse{
		Organization: organizationProto(orgID, name, createTime, sandrunv1.Role_ROLE_OWNER, nil, initialSettingsRevision),
	}), nil
}

type organizationCreateStatus uint8

const (
	// organizationCreateUnknown means that the lookup itself failed.
	organizationCreateUnknown organizationCreateStatus = iota
	organizationCreateCommitted
	organizationCreateAbsent
)

// organizationCreateLookupTimeout bounds the lookup that resolves an uncertain
// CreateOrganization commit.
const organizationCreateLookupTimeout = 5 * time.Second

// resolveOrganizationCreate looks up the organization and the owner
// membership of a CreateOrganization transaction whose COMMIT outcome is
// uncertain. The lookup uses the pool and not the failed connection, and it
// ignores cancellation of the request, because a canceled context is a common
// cause of the uncertainty. It returns the stored create_time when committed.
func (s *Service) resolveOrganizationCreate(ctx context.Context, orgID, userID string, settled db.CommitOutcome, commitErr error) (time.Time, organizationCreateStatus) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), organizationCreateLookupTimeout)
	defer cancel()
	var created time.Time
	err := s.DB.Pool.QueryRow(ctx, `SELECT o.create_time FROM organizations o
		JOIN memberships m ON m.organization_id = o.organization_id
		WHERE o.organization_id = $1 AND m.user_id = $2 AND m.role = $3`,
		orgID, userID, int16(sandrunv1.Role_ROLE_OWNER)).Scan(&created)
	attrs := []any{slog.String("organization_id", orgID), slog.Bool("settled_committed", settled == db.CommitOutcomeCommitted), slog.Bool("settled_aborted", settled == db.CommitOutcomeAborted), slog.Any("commit_error", commitErr)}
	switch {
	case err == nil:
		s.Logger.WarnContext(ctx, "organization_create_commit_recovered", attrs...)
		return created, organizationCreateCommitted
	case errors.Is(err, pgx.ErrNoRows):
		s.Logger.WarnContext(ctx, "organization_create_commit_not_found", attrs...)
		return time.Time{}, organizationCreateAbsent
	default:
		s.Logger.ErrorContext(ctx, "organization_create_commit_lookup_failed", append(attrs, slog.Any("error", err))...)
		return time.Time{}, organizationCreateUnknown
	}
}

// loadOrganization reads one organization for the caller.
func (s *Service) loadOrganization(ctx context.Context, c Caller) (*sandrunv1.Organization, error) {
	var name string
	var created time.Time
	var maxDev *int32
	var revision int64
	err := s.DB.Pool.QueryRow(ctx, "SELECT name, create_time, max_dev_sessions_per_user, settings_revision FROM organizations WHERE organization_id = $1", c.OrganizationID).
		Scan(&name, &created, &maxDev, &revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound("organization")
	}
	if err != nil {
		return nil, s.Internal(ctx, "get organization", err)
	}
	return organizationProto(c.OrganizationID, name, created, c.Role, maxDev, revision), nil
}

func (h OrganizationHandler) GetOrganization(ctx context.Context, req *connect.Request[sandrunv1.GetOrganizationRequest]) (*connect.Response[sandrunv1.GetOrganizationResponse], error) {
	c, err := h.Authorize(ctx, h.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionRead)
	if err != nil {
		return nil, err
	}
	org, err := h.loadOrganization(ctx, c)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&sandrunv1.GetOrganizationResponse{Organization: org}), nil
}

func (h OrganizationHandler) ListOrganizations(ctx context.Context, req *connect.Request[sandrunv1.ListOrganizationsRequest]) (*connect.Response[sandrunv1.ListOrganizationsResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if !p.IsUser() && p.Kind != auth.PrincipalDelegated {
		return nil, ErrPermission("this credential cannot list organizations")
	}
	return h.productOrganizations(ctx, p, req.Msg)
}

func (h FixtureOrganizations) ListOrganizations(ctx context.Context, req *connect.Request[sandrunv1.ListOrganizationsRequest]) (*connect.Response[sandrunv1.ListOrganizationsResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if !p.IsUser() && p.Kind != auth.PrincipalDelegated {
		return nil, ErrPermission("this credential cannot list organizations")
	}

	limit, after, err := PageArgs(req.Msg.GetPageSize(), req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	rows, err := h.DB.Pool.Query(ctx, `SELECT o.organization_id::text, o.name, o.create_time, o.max_dev_sessions_per_user, o.settings_revision, m.role
		FROM memberships m JOIN organizations o ON o.organization_id = m.organization_id
		WHERE m.user_id = $1 AND o.organization_id > $2
		ORDER BY o.organization_id LIMIT $3`, p.UserID, AfterKey(after), limit)
	if err != nil {
		return nil, h.Internal(ctx, "list organizations", err)
	}
	defer rows.Close()
	resp := &sandrunv1.ListOrganizationsResponse{}
	last := ""
	for rows.Next() {
		var id, name string
		var created time.Time
		var maxDev *int32
		var revision int64
		var role int16
		if err := rows.Scan(&id, &name, &created, &maxDev, &revision, &role); err != nil {
			return nil, h.Internal(ctx, "list organizations", err)
		}
		resp.Organizations = append(resp.Organizations, organizationProto(id, name, created, sandrunv1.Role(role), maxDev, revision))
		last = id
	}
	if err := rows.Err(); err != nil {
		return nil, h.Internal(ctx, "list organizations", err)
	}
	resp.NextPageToken = NextPageToken(len(resp.Organizations), limit, last)
	return connect.NewResponse(resp), nil
}

// DeleteOrganization runs the organization deletion hooks of later layers
// (Prepare outside the transaction, InTx inside it), then revokes every
// personal API key of the organization, records the audit events and
// deletes the organization row, which deletes the memberships, invitations,
// API keys and every row of later layers that references it. Audit events
// stay for their retention.
func (h FixtureOrganizations) DeleteOrganization(ctx context.Context, req *connect.Request[sandrunv1.DeleteOrganizationRequest]) (*connect.Response[sandrunv1.DeleteOrganizationResponse], error) {
	pre, err := h.Authorize(ctx, h.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionOwnerOnly)
	if err != nil {
		return nil, err
	}
	if err := h.DB.CheckOwnSandTeardownAdmission(ctx); err != nil {
		return nil, h.Internal(ctx, "check OwnSand teardown admission", err)
	}
	if !h.tryOrganizationDeletionSlot() {
		h.Logger.WarnContext(ctx, "organization_deletion_busy", slog.String("organization_id", pre.OrganizationID))
		return nil, ErrUnavailable("too many organization deletions are in progress; retry later")
	}
	// Release after the connection closes, including when setup fails.
	defer func() { <-h.organizationDeletionSlots }()
	// Cleanup needs a stable Postgres session and also uses the ordinary
	// pool. Give the advisory lock its own connection to the session
	// endpoint, because a transaction pooler does not keep the session.
	conn, err := h.DB.ConnectSession(ctx)
	if err != nil {
		return nil, h.Internal(ctx, "open organization deletion session", err)
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = conn.Close(closeCtx)
	}()
	d, err := h.beginOrganizationDeletion(ctx, conn, pre.OrganizationID)
	if err != nil {
		if d.AttemptID != "" {
			h.releaseOrganizationDeletion(ctx, d, deletionIntentCommitUnconfirmed, nil)
		}
		return nil, h.Internal(ctx, "authorize organization deletion", err)
	}
	attempt := &organizationDeletionAttempt{OrganizationDeletion: d, conn: conn, request: ctx}
	committed := false
	releaseStatus := deletionIntentCommitted
	defer func() {
		if !committed {
			h.releaseOrganizationDeletion(ctx, d, releaseStatus, conn)
		}
	}()
	deletionCtx := context.WithValue(ctx, organizationDeletionContextKey{}, attempt)
	cleanupCtx, prepared, err := h.organizationDeletionPrepare(deletionCtx, d)
	if err != nil {
		return nil, h.Internal(ctx, "prepare organization deletion", err)
	}
	// Check cancellation and the lease before the transaction. The work hook
	// rechecks the claim under row locks before writing any final state.
	if err := CheckTeardown(cleanupCtx); err != nil {
		organizationDeletionAbort(cleanupCtx, prepared)
		return nil, h.Internal(ctx, "check organization deletion", err)
	}
	err = db.InTxWithContexts(cleanupCtx, deletionCtx, attempt.begin, func(tx pgx.Tx) error {
		if err := LockOrganization(cleanupCtx, tx, d.OrganizationID); err != nil {
			return err
		}
		if err := attempt.verify(cleanupCtx, tx); err != nil {
			return err
		}
		ctx := deletionCtx
		if err := organizationDeletionInTx(ctx, tx, prepared); err != nil {
			return err
		}
		if _, err := h.revokeAPIKeysTx(ctx, tx, d.OrganizationID, "", d.Actor); err != nil {
			return err
		}
		if err := h.WriteAudit(ctx, tx, AuditEvent{
			OrganizationID: d.OrganizationID, Action: sandrunv1.AuditAction_AUDIT_ACTION_ORGANIZATION_DELETED, Actor: d.Actor,
			TargetKind: sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_ORGANIZATION, TargetID: d.OrganizationID,
		}); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "DELETE FROM organizations WHERE organization_id = $1", d.OrganizationID)
		return err
	})
	if err != nil {
		// The error can be a lost COMMIT reply for a transaction that
		// PostgreSQL committed. Read the outcome on a fresh session before
		// choosing between the abort and post-commit hooks.
		switch outcome := h.confirmOrganizationDeletionOutcome(ctx, d); outcome {
		case organizationDeletionOutcomeCommitted:
			h.Logger.WarnContext(ctx, "organization_deletion_commit_reply_lost", slog.String("organization_id", d.OrganizationID), slog.Any("error", err))
			committed = true
			h.organizationDeletionAfterCommit(ctx, d, prepared)
			return connect.NewResponse(&sandrunv1.DeleteOrganizationResponse{}), nil
		case organizationDeletionOutcomeUnconfirmed:
			// The deletion may have committed, so the abort hooks could undo
			// the cleanup of a deleted organization. Skip them and release the
			// intent with the lock-waiting path. A retry finds the organization
			// gone or restarts cleanup, which the hooks support.
			releaseStatus = deletionIntentCommitUnconfirmed
			organizationDeletionUnconfirmed(ctx, prepared)
			return nil, h.Internal(ctx, "delete organization", err)
		}
		organizationDeletionAbort(cleanupCtx, prepared)
		return nil, h.Internal(ctx, "delete organization", err)
	}
	committed = true
	h.organizationDeletionAfterCommit(ctx, d, prepared)
	return connect.NewResponse(&sandrunv1.DeleteOrganizationResponse{}), nil
}

// revokeAPIKeysTx revokes the active personal API keys of the organization,
// of one user when userID is not empty, and records an API_KEY_REVOKED audit
// event for each. It returns the revoked key IDs.
func (s *Service) revokeAPIKeysTx(ctx context.Context, tx pgx.Tx, orgID, userID string, actor auth.Principal) ([]string, error) {
	rows, err := tx.Query(ctx, `UPDATE api_keys SET revoke_time = $3
		WHERE organization_id = $1 AND ($2 = '' OR user_id = $2) AND revoke_time IS NULL
		RETURNING api_key_id::text, user_id`, orgID, userID, s.NowUTC())
	if err != nil {
		return nil, err
	}
	type revoked struct{ id, user string }
	keys, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (revoked, error) {
		var k revoked
		if err := row.Scan(&k.id, &k.user); err != nil {
			return revoked{}, err
		}
		return k, nil
	})
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(keys))
	if len(keys) == 0 {
		return ids, nil
	}
	eventIDs := make([]string, len(keys))
	targetIDs := make([]string, len(keys))
	subjectUserIDs := make([]string, len(keys))
	for i, k := range keys {
		eventIDs[i] = NewID()
		targetIDs[i] = k.id
		subjectUserIDs[i] = k.user
		ids = append(ids, k.id)
	}
	var actorKey any
	if actor.APIKeyID != "" {
		actorKey = actor.APIKeyID
	}
	if _, err := tx.Exec(ctx, `INSERT INTO audit_events (audit_event_id, organization_id, action, actor_user_id, actor_api_key_id, target_kind, target_id, subject_user_id, rpc_id, create_time, actor_client_id)
		SELECT event_id, $1::uuid, $2::smallint, $3, $4::uuid, $5::smallint, target_id, subject_user_id, $6, $7::timestamptz, NULLIF($8, '')
		FROM unnest($9::uuid[], $10::text[], $11::text[]) AS revoked(event_id, target_id, subject_user_id)`,
		orgID, int16(sandrunv1.AuditAction_AUDIT_ACTION_API_KEY_REVOKED), actor.UserID, actorKey,
		int16(sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_API_KEY), RPCID(ctx), s.NowUTC(), actor.ClientID,
		eventIDs, targetIDs, subjectUserIDs); err != nil {
		return nil, err
	}
	return ids, nil
}

func (h FixtureOrganizations) TransferOwnership(ctx context.Context, req *connect.Request[sandrunv1.TransferOwnershipRequest]) (*connect.Response[sandrunv1.TransferOwnershipResponse], error) {
	target := req.Msg.GetUserId()
	// The audit event ID identifies this attempt after an uncertain COMMIT:
	// roles alone cannot, because another transfer can produce or change them.
	auditID := NewID()
	// orgID is the canonical organization ID that the transaction locked.
	var orgID string
	// bodyDone is true once every statement of the transaction succeeded, so
	// an error afterwards comes from COMMIT.
	bodyDone := false
	err := h.DB.InTx(ctx, func(tx pgx.Tx) error {
		c, err := h.authorizeOwnerLocked(ctx, tx, req.Msg.GetOrganizationId())
		if err != nil {
			return err
		}
		orgID = c.OrganizationID
		var deleting bool
		if err := tx.QueryRow(ctx, "SELECT deletion_attempt_id IS NOT NULL FROM organizations WHERE organization_id = $1", c.OrganizationID).Scan(&deleting); err != nil {
			return err
		}
		if deleting {
			return ErrPrecondition("organization deletion is in progress; try again")
		}
		if err := validateMembershipTargetUserID(target); err != nil {
			return err
		}
		if target == c.UserID {
			return ErrInvalidf("invalid user_id: the caller is already the owner")
		}
		membershipID, _, err := loadMembershipForUpdate(ctx, tx, c.OrganizationID, target)
		if err != nil {
			return err
		}
		// The old owner becomes admin first, so the one-owner index holds
		// after each statement.
		if _, err := tx.Exec(ctx, "UPDATE memberships SET role = $3 WHERE organization_id = $1 AND user_id = $2", c.OrganizationID, c.UserID, int16(sandrunv1.Role_ROLE_ADMIN)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE memberships SET role = $3 WHERE organization_id = $1 AND user_id = $2", c.OrganizationID, target, int16(sandrunv1.Role_ROLE_OWNER)); err != nil {
			return err
		}
		if err := h.WriteAudit(ctx, tx, AuditEvent{
			ID: auditID, OrganizationID: c.OrganizationID, Action: sandrunv1.AuditAction_AUDIT_ACTION_OWNERSHIP_TRANSFERRED, Actor: c.Principal,
			TargetKind: sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_MEMBERSHIP, TargetID: membershipID, SubjectUserID: target,
		}); err != nil {
			return err
		}
		bodyDone = true
		return nil
	})
	if err != nil {
		// COMMIT can fail after PostgreSQL committed, for example when the
		// connection drops before the reply. The caller is now an admin, so a
		// retry would fail with permission_denied. Confirm this attempt by its
		// own audit event. Any other outcome keeps the original error.
		if bodyDone && !db.CommitRejected(err) {
			committed, lookupErr := h.ConfirmAuditEvent(ctx, auditID, orgID, sandrunv1.AuditAction_AUDIT_ACTION_OWNERSHIP_TRANSFERRED)
			attrs := []any{slog.String("organization_id", orgID), slog.String("audit_event_id", auditID), slog.Any("commit_error", err)}
			switch {
			case lookupErr != nil:
				h.Logger.ErrorContext(ctx, "ownership_transfer_commit_lookup_failed", append(attrs, slog.Any("error", lookupErr))...)
			case committed:
				h.Logger.WarnContext(ctx, "ownership_transfer_commit_recovered", attrs...)
				return connect.NewResponse(&sandrunv1.TransferOwnershipResponse{}), nil
			default:
				h.Logger.WarnContext(ctx, "ownership_transfer_commit_not_found", attrs...)
			}
		}
		return nil, h.Internal(ctx, "transfer ownership", err)
	}
	return connect.NewResponse(&sandrunv1.TransferOwnershipResponse{}), nil
}

func (h OrganizationHandler) UpdateOrganizationSettings(ctx context.Context, req *connect.Request[sandrunv1.UpdateOrganizationSettingsRequest]) (*connect.Response[sandrunv1.UpdateOrganizationSettingsResponse], error) {
	paths := req.Msg.GetUpdateMask().GetPaths()
	var resp *sandrunv1.UpdateOrganizationSettingsResponse
	err := h.DB.InTx(ctx, func(tx pgx.Tx) error {
		c, err := h.Authorize(ctx, tx, req.Msg.GetOrganizationId(), authz.ActionManageSettings)
		if err != nil {
			return err
		}
		if len(paths) == 0 {
			return ErrInvalidf("invalid update_mask: must name at least one path")
		}
		setMax := false
		for _, p := range paths {
			if p != settingsPathMaxDevSessions {
				return ErrInvalidf("invalid update_mask: unknown path %q", p)
			}
			setMax = true
		}
		// An omitted settings message has no value for the masked path, so
		// it clears the setting like an empty message does.
		var newMax *int32
		if settings := req.Msg.GetSettings(); setMax && settings != nil && settings.MaxDevSessionsPerUser != nil {
			v := settings.GetMaxDevSessionsPerUser()
			if v <= 0 {
				return ErrInvalidf("invalid settings.max_dev_sessions_per_user: must be greater than zero, or unset for no limit")
			}
			newMax = &v
		}
		var name string
		var created time.Time
		var oldMax *int32
		var revision int64
		err = tx.QueryRow(ctx, "SELECT name, create_time, max_dev_sessions_per_user, settings_revision FROM organizations WHERE organization_id = $1 FOR UPDATE", c.OrganizationID).
			Scan(&name, &created, &oldMax, &revision)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound("organization")
		}
		if err != nil {
			return err
		}
		// The initial authorization avoids queueing callers who lack access.
		// Recheck after acquiring the organization lock so a concurrent role
		// change or membership removal takes effect before the setting write.
		c, err = h.Authorize(ctx, tx, c.OrganizationID, authz.ActionManageSettings)
		if err != nil {
			return err
		}
		// Lowering the limit ends no existing dev session; the dev session
		// layer checks it only in CreateDevSession.
		if !equalOptional(oldMax, newMax) {
			// The revision advances in the same statement as the value, under
			// the row lock, so a read never pairs a value with another
			// revision and the revisions of one organization never repeat.
			if err := tx.QueryRow(ctx, "UPDATE organizations SET max_dev_sessions_per_user = $2, settings_revision = settings_revision + 1 WHERE organization_id = $1 RETURNING settings_revision", c.OrganizationID, newMax).Scan(&revision); err != nil {
				return err
			}
			if err := h.WriteAudit(ctx, tx, AuditEvent{
				OrganizationID: c.OrganizationID, Action: sandrunv1.AuditAction_AUDIT_ACTION_ORGANIZATION_SETTINGS_CHANGED, Actor: c.Principal,
				TargetKind: sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_ORGANIZATION, TargetID: c.OrganizationID,
			}); err != nil {
				return err
			}
		}
		resp = &sandrunv1.UpdateOrganizationSettingsResponse{Organization: organizationProto(c.OrganizationID, name, created, c.Role, newMax, revision)}
		return nil
	})
	if err != nil {
		return nil, h.Internal(ctx, "update organization settings", err)
	}
	return connect.NewResponse(resp), nil
}

func equalOptional(a, b *int32) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
