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
	"github.com/delinoio/mono/servers/internal/prototime"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/authz"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
)

// OrganizationHandler serves OrganizationService.
type OrganizationHandler struct {
	*Service
	ownsandv1connect.UnimplementedOrganizationServiceHandler
}

// FixtureOrganizations drives transactions on historical projections in
// database tests. The hosted server registers only OrganizationHandler.
type FixtureOrganizations struct{ OrganizationHandler }

var _ ownsandv1connect.OrganizationServiceHandler = OrganizationHandler{}

func organizationProto(id, name string, created time.Time, role ownsandv1.Role) *ownsandv1.Organization {
	return &ownsandv1.Organization{OrganizationId: id, Name: name, CreateTime: prototime.Timestamp(created), CallerRole: role}
}

func (h FixtureOrganizations) CreateOrganization(ctx context.Context, req *connect.Request[ownsandv1.CreateOrganizationRequest]) (*connect.Response[ownsandv1.CreateOrganizationResponse], error) {
	p, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	name := req.Msg.GetName()
	if err := validateName("name", name); err != nil {
		return nil, err
	}
	orgID := newID()
	now := h.now()
	setRPCOrganization(ctx, orgID)
	// created is the create_time the database stored. The column keeps
	// microseconds, so it can differ from now by under one microsecond;
	// returning it keeps this response equal to Get and ListOrganizations.
	var created time.Time
	auditID := newID() // identifies this attempt's commit, see resolveOrganizationCreateCommit
	var prepared bool
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		// The lock is held until COMMIT or ROLLBACK finishes on the server,
		// so commit recovery can wait for a COMMIT that is still settling.
		if err := lockOrganizationCreate(ctx, tx, orgID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, "INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, $2, $3) RETURNING create_time", orgID, name, now).Scan(&created); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO memberships (membership_id, organization_id, user_id, role, join_time) VALUES ($1, $2, $3, $4, $5)",
			newID(), orgID, p.ID, int16(ownsandv1.Role_ROLE_OWNER), now); err != nil {
			return err
		}
		// A new organization has no billing link: it is blocked with
		// ACCOUNT_REQUIRED until its owner links a billing account.
		if err := billing.InsertStatus(ctx, tx, orgID, now); err != nil {
			return err
		}
		if err := h.writeAudit(ctx, tx, auditEvent{
			ID: auditID, OrganizationID: orgID, Action: ownsandv1.AuditAction_AUDIT_ACTION_ORGANIZATION_CREATED, Actor: p,
			TargetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_ORGANIZATION, TargetID: orgID,
		}); err != nil {
			return err
		}
		prepared = true
		return nil
	})
	if err != nil {
		// COMMIT can fail after PostgreSQL committed, for example when the
		// connection drops before the reply. A retry from the client would
		// then create a duplicate organization, so resolve the outcome. The
		// callback succeeds only after its last statement, so a failure of
		// any statement is a definite rollback: pgx sent no COMMIT.
		if !prepared || !db.IsCommitOutcomeUnknown(err) || !h.resolveOrganizationCreateCommit(ctx, orgID, auditID, err) {
			return nil, h.internal(ctx, "create organization", err)
		}
	}
	return connect.NewResponse(&ownsandv1.CreateOrganizationResponse{
		Organization: organizationProto(orgID, name, created, ownsandv1.Role_ROLE_OWNER),
	}), nil
}

// lockOrganizationCreate takes the transaction-scoped advisory lock that
// serializes the create of one organization ID with the recovery of its
// commit outcome. CreateOrganization takes it before the first insert, and
// resolveOrganizationCreateCommit takes it before it reads the audit event.
// The generated ID is unique to one request, so the lock never delays another
// create. orgID is a generated UUID.
func lockOrganizationCreate(ctx context.Context, tx pgx.Tx, orgID string) error {
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('ownsand.organization-create:' || $1::text, 0))", orgID)
	return err
}

// resolveOrganizationCreateCommit reports whether a CreateOrganization
// transaction whose COMMIT outcome is unknown committed. It looks up the audit
// event that the attempt wrote, by its exact audit_event_id. The organization
// row does not answer this: the owner can list and delete a committed
// organization before the lookup runs, while the audit event survives the
// deletion because audit_events has no foreign key to organizations. The
// lookup ignores request cancellation, because the caller has already lost its
// connection, and is bounded by Timing.CreateFailTimeout. It returns true only
// when the event is committed. It returns false, and the caller reports the
// original error, when the event is absent or when no lookup completed.
//
// A lookup is complete once the lock step permitted it and the scan of its
// answer succeeded. The answer then decides the outcome, even when ending the
// read-only lookup transaction fails: that failure cannot undo or create a
// committed audit event, so it is only logged as lookup_finalization_error.
// A failed lock, statement or scan, including one that left the answer
// assigned, completes nothing and follows the retry policy.
//
// The original COMMIT can still be settling on the server when the error
// reaches the caller, for example when the connection dropped before the
// reply. A plain read would then see no event although the transaction commits
// a moment later. The original transaction holds the advisory lock of the ID
// until it ends, so the lookup first takes the same lock, which waits for the
// outcome, and then reads the event in a new READ COMMITTED statement that sees
// every commit made before the lock was granted. A wait that outlasts the
// budget is logged as organization_create_commit_lookup_failed with the
// outcome unresolved, never as a rollback.
func (s *Service) resolveOrganizationCreateCommit(ctx context.Context, orgID, auditID string, commitErr error) bool {
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.createFailTimeout())
	defer cancel()
	attrs := []any{slog.String("organization_id", orgID), slog.String("audit_event_id", auditID), slog.Any("commit_error", commitErr)}
	// observed is true only after the lock step permitted the lookup and the
	// scan of the audit read succeeded; committed is then the exact answer. A
	// failed scan can leave committed assigned, so committed alone proves
	// nothing. finalErr is the error that ended the read-only lookup
	// transaction after the observation.
	var committed, observed bool
	var finalErr error
	attempts, err := s.retryTransientDB(dbCtx, "organization_create_commit_lookup_retry", attrs, func(c context.Context) error {
		committed, observed, finalErr = false, false, nil
		txErr := s.DB.InTx(c, func(tx pgx.Tx) error {
			if err := lockOrganizationCreate(c, tx, orgID); err != nil {
				return err
			}
			if err := tx.QueryRow(c, "SELECT EXISTS (SELECT 1 FROM audit_events WHERE organization_id = $1 AND audit_event_id = $2)", orgID, auditID).Scan(&committed); err != nil {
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
	case !observed:
		s.Logger.ErrorContext(ctx, "organization_create_commit_lookup_failed", append(attrs, slog.String("outcome", "unresolved"), slog.Any("error", err))...)
		return false
	case committed:
		s.Logger.WarnContext(ctx, "organization_create_commit_recovered", attrs...)
		return true
	default:
		s.Logger.WarnContext(ctx, "organization_create_commit_not_found", attrs...)
		return false
	}
}

func (h OrganizationHandler) GetOrganization(ctx context.Context, req *connect.Request[ownsandv1.GetOrganizationRequest]) (*connect.Response[ownsandv1.GetOrganizationResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	_, role, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionReadOrganization)
	if err != nil {
		return nil, err
	}
	var name string
	var created time.Time
	err = h.DB.Pool.QueryRow(ctx, "SELECT name, create_time FROM organizations WHERE organization_id = $1", orgID).Scan(&name, &created)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNotFound("organization")
	}
	if err != nil {
		return nil, h.internal(ctx, "get organization", err)
	}
	return connect.NewResponse(&ownsandv1.GetOrganizationResponse{Organization: organizationProto(orgID, name, created, role)}), nil
}

func (h OrganizationHandler) ListOrganizations(ctx context.Context, req *connect.Request[ownsandv1.ListOrganizationsRequest]) (*connect.Response[ownsandv1.ListOrganizationsResponse], error) {
	p, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	return h.listShared(ctx, p.ID, req.Msg)
}

func (h FixtureOrganizations) ListOrganizations(ctx context.Context, req *connect.Request[ownsandv1.ListOrganizationsRequest]) (*connect.Response[ownsandv1.ListOrganizationsResponse], error) {
	p, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}

	limit, after, err := pageArgs(req.Msg.GetPageSize(), req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	rows, err := h.DB.Pool.Query(ctx, `SELECT o.organization_id::text, o.name, o.create_time, m.role
		FROM memberships m JOIN organizations o ON o.organization_id = m.organization_id
		WHERE m.user_id = $1 AND o.organization_id > $2
		ORDER BY o.organization_id LIMIT $3`, p.ID, afterKey(after), limit)
	if err != nil {
		return nil, h.internal(ctx, "list organizations", err)
	}
	defer rows.Close()
	resp := &ownsandv1.ListOrganizationsResponse{}
	last := ""
	for rows.Next() {
		var id, name string
		var created time.Time
		var role int16
		if err := rows.Scan(&id, &name, &created, &role); err != nil {
			return nil, h.internal(ctx, "list organizations", err)
		}
		resp.Organizations = append(resp.Organizations, organizationProto(id, name, created, ownsandv1.Role(role)))
		last = id
	}
	if err := rows.Err(); err != nil {
		return nil, h.internal(ctx, "list organizations", err)
	}
	resp.NextPageToken = nextPageToken(len(resp.Organizations), limit, last)
	return connect.NewResponse(resp), nil
}

func (h FixtureOrganizations) DeleteOrganization(ctx context.Context, req *connect.Request[ownsandv1.DeleteOrganizationRequest]) (*connect.Response[ownsandv1.DeleteOrganizationResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	return h.deleteOrganization(ctx, orgID, false)
}

func (h OrganizationHandler) deleteOrganization(ctx context.Context, orgID string, fromDirectory bool) (*connect.Response[ownsandv1.DeleteOrganizationResponse], error) {
	var err error
	var removedDevices []string
	var exportFailures []snapshotExportOutcome
	var unlink billing.Change
	var unlinkPending bool
	// The audit event ID identifies this attempt's commit, so a lost COMMIT
	// reply is reconciled against this attempt and no other mutation.
	auditID := newID()
	var prepared bool
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		// The organization lock also serializes the deletion with concurrent
		// creates in the organization and with an ownership transfer.
		p := auth.SystemPrincipal
		var err error
		if fromDirectory {
			err = lockOrganization(ctx, tx, orgID)
		} else {
			p, _, err = h.authorizeOwnerLocked(ctx, tx, orgID)
		}
		if err != nil {
			return err
		}
		// The billing link goes with the organization; usage that is still
		// in the outbox is reported, and its debt stays on the billing
		// account.
		if unlink, unlinkPending, err = h.removeBillingLinkTx(ctx, tx, orgID, billing.SourceDelete); err != nil {
			return err
		}
		if removedDevices, exportFailures, err = h.deleteOrganizationTx(ctx, tx, orgID, p, auditID); err != nil {
			return err
		}
		prepared = true
		return nil
	})
	if err != nil {
		if !prepared || !h.organizationMutationCommitted(ctx, "delete organization", orgID, auditID, err) {
			return nil, h.internal(ctx, "delete organization", err)
		}
	}
	// The export failures are logged only after the commit, like the other
	// export terminal logs.
	for _, failure := range exportFailures {
		failure.log(ctx, h.Logger)
	}
	for _, deviceID := range removedDevices {
		h.afterDeviceRemoved(ctx, deviceID)
	}
	h.finishBillingUnlink(ctx, orgID, unlink, unlinkPending)
	return connect.NewResponse(&ownsandv1.DeleteOrganizationResponse{}), nil
}

// authorizeOwnerLocked authorizes an owner-only RPC that takes the
// organization lock: DeleteOrganization and TransferOwnership. Both mutations
// decide on the owner role, so they take the same organization row lock
// before the authoritative owner check and keep it until the transaction
// ends. A mutation that commits first is then visible to the owner check of
// the other one (read committed gives each statement a fresh snapshot):
// after a transfer, the former owner's deletion gets permission_denied, and
// after a deletion, a transfer gets not_found.
//
// The first authorize call is only a pre-check, so that API keys, non-members
// and members without the owner role fail without queueing on the lock; its
// result is not authoritative and is checked again after the lock.
func (s *Service) authorizeOwnerLocked(ctx context.Context, tx pgx.Tx, orgID string) (auth.Principal, ownsandv1.Role, error) {
	if _, _, err := s.authorize(ctx, tx, orgID, authz.ActionOwnerOnly); err != nil {
		return auth.Principal{}, 0, err
	}
	if err := lockOrganization(ctx, tx, orgID); err != nil {
		return auth.Principal{}, 0, err
	}
	return s.authorize(ctx, tx, orgID, authz.ActionOwnerOnly)
}

// lockOrganization takes the row lock of the organization (held until the
// transaction ends). The query returns a row, so an organization that a
// concurrent deletion removed while the caller waited for the lock yields
// not_found and stops the transaction. orgID must be validated.
func lockOrganization(ctx context.Context, tx pgx.Tx, orgID string) error {
	var locked int
	err := tx.QueryRow(ctx, "SELECT 1 FROM organizations WHERE organization_id = $1 FOR UPDATE", orgID).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound("organization")
	}
	return err
}

// lockOrganizationShare takes FOR KEY SHARE on the organization row (held
// until the transaction ends). DeleteOrganization takes the row FOR UPDATE
// first and then updates the devices, sandboxes and snapshots of the
// organization, and the foreign key of every row that an RPC inserts for the
// organization takes FOR KEY SHARE on it. An RPC that locks child rows
// before its insert reaches that foreign key would wait for the deletion
// while the deletion waits for those child rows: a deadlock. Such an RPC
// calls this helper before it locks any child row, which gives it the same
// order as the deletion. Callers that only insert or update child rows share
// the lock with each other, so they still run concurrently. An organization
// that a concurrent deletion removed while the caller waited yields
// not_found and stops the transaction. orgID must be validated.
func lockOrganizationShare(ctx context.Context, tx pgx.Tx, orgID string) error {
	var locked int
	err := tx.QueryRow(ctx, "SELECT 1 FROM organizations WHERE organization_id = $1 FOR KEY SHARE", orgID).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound("organization")
	}
	return err
}

// deleteOrganizationTx marks the organization deleted and deletes its
// records, except the device removal tombstones, the audit events and the
// R2 clean-up job state. It removes every device of the organization as
// RemoveDevice does, with ORGANIZATION_DELETED as the sandbox end reason,
// and, after the records are deleted, starts the R2 clean-up job of the
// organization prefix, which deletes its exported snapshots, retries until
// it succeeds and sweeps the prefix once more after every signed upload URL
// expired. Deleting the records in the same transaction stops every signed
// URL issuance for the organization. It returns the removed device IDs and
// the outcomes of the exports that the device removals failed; the caller
// logs them after the transaction commits.
func (s *Service) deleteOrganizationTx(ctx context.Context, tx pgx.Tx, orgID string, actor auth.Principal, auditID string) ([]string, []snapshotExportOutcome, error) {
	// Lock every device row before the first removal locks any snapshot
	// row, in device_id order. An import result holds its importing device
	// row FOR UPDATE while it waits for the parent snapshot row, and the
	// removal of the snapshot's device holds that snapshot row FOR UPDATE
	// until this transaction ends: removing the source device first would
	// then wait for the importer's device row while the import waits for the
	// snapshot, a deadlock (40P01). With every device row locked first, an
	// import either finished before this lock or finds its device removed.
	rows, err := tx.Query(ctx, "SELECT device_id::text FROM devices WHERE organization_id = $1 AND state <> $2 ORDER BY device_id FOR UPDATE",
		orgID, int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED))
	if err != nil {
		return nil, nil, err
	}
	devices, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, nil, err
	}
	var failures []snapshotExportOutcome
	for _, deviceID := range devices {
		removal, err := s.removeDeviceTx(ctx, tx, orgID, deviceID, actor, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_ORGANIZATION_DELETED, false)
		if err != nil {
			return nil, nil, err
		}
		failures = append(failures, removal...)
	}
	// Sandboxes on devices that were already removed are terminal; any
	// other non-terminal sandbox (none is expected) ends here too.
	if err := s.endSandboxesTx(ctx, tx, "organization_id = $1", []any{orgID}, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_ORGANIZATION_DELETED, actor); err != nil {
		return nil, nil, err
	}
	if err := s.writeAudit(ctx, tx, auditEvent{
		ID: auditID, OrganizationID: orgID, Action: ownsandv1.AuditAction_AUDIT_ACTION_ORGANIZATION_DELETED, Actor: actor,
		TargetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_ORGANIZATION, TargetID: orgID,
	}); err != nil {
		return nil, nil, err
	}
	if err := events.Write(ctx, tx, events.Event{Kind: events.KindOrganizationDeleted, OrganizationID: orgID}); err != nil {
		return nil, nil, err
	}
	// The foreign keys delete memberships, invitations, API keys, enrollment
	// tokens, sandboxes, snapshots, templates, idempotency keys and the
	// agent version policy with the organization.
	if _, err := tx.Exec(ctx, "DELETE FROM organizations WHERE organization_id = $1", orgID); err != nil {
		return nil, nil, err
	}
	// The job is recorded after the cascade: the DELETE waits for every
	// signing transaction that holds a snapshot row of the organization
	// (handleSignedURLRequest takes FOR SHARE), so final_sweep_after is
	// computed after the last URL that can exist for the prefix was signed
	// and is never earlier than its expiry.
	if err := s.startCleanupJobTx(ctx, tx, orgID, organizationKeyPrefix+orgID+"/", ""); err != nil {
		return nil, nil, err
	}
	// Keep the stamp last: it waits for the event delivery lock and reads
	// the clock after that wait, after every statement above that can wait
	// for a row lock (see stampTombstonesTx).
	if err := s.stampTombstonesTx(ctx, tx, orgID, devices); err != nil {
		return nil, nil, err
	}
	return devices, failures, nil
}

// latestUploadExpiryTx returns the latest expiry of the signed upload URLs of
// the snapshot, or of every snapshot of the organization when snapshotID is
// empty, and the zero time when none was issued. The record of a deleted
// snapshot stays until the clean-up worker prunes it (pruneUploadExpiries).
func latestUploadExpiryTx(ctx context.Context, q pgx.Tx, orgID, snapshotID string) (time.Time, error) {
	var snapshot *string
	if snapshotID != "" {
		snapshot = &snapshotID
	}
	var latest *time.Time
	if err := q.QueryRow(ctx, `SELECT max(expire_time) FROM snapshot_upload_expiries
		WHERE organization_id = $1 AND ($2::text IS NULL OR snapshot_id::text = $2)`, orgID, snapshot).Scan(&latest); err != nil {
		return time.Time{}, err
	}
	if latest == nil {
		return time.Time{}, nil
	}
	return *latest, nil
}

// startCleanupJobTx records an R2 clean-up job for prefix. The job's final
// sweep waits for the later of the signed URL lifetime from now and the
// latest upload URL expiry that the signer recorded for scope. The recorded
// expiry comes from the signer's clock, so a clock that stepped back between
// signing and this call cannot make the final sweep precede an expiry.
func (s *Service) startCleanupJobTx(ctx context.Context, q pgx.Tx, orgID, prefix, snapshotID string) error {
	now := s.now()
	finalSweep := now.Add(signedURLLifetime)
	issued, err := latestUploadExpiryTx(ctx, q, orgID, snapshotID)
	if err != nil {
		return err
	}
	if issued.After(finalSweep) {
		s.Logger.Info("cleanup_final_sweep_follows_issued_expiry", "organization_id", orgID, "prefix", prefix, "final_sweep_after", issued)
		finalSweep = issued
	}
	_, err = q.Exec(ctx, `INSERT INTO r2_cleanup_jobs (job_id, organization_id, prefix, create_time, final_sweep_after, next_attempt_time)
		VALUES ($1, $2, $3, $4, $5, $4)`, newID(), orgID, prefix, now, finalSweep)
	return err
}

func (h FixtureOrganizations) TransferOwnership(ctx context.Context, req *connect.Request[ownsandv1.TransferOwnershipRequest]) (*connect.Response[ownsandv1.TransferOwnershipResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	target := req.Msg.GetUserId()
	var unlink billing.Change
	var unlinkPending bool
	auditID := newID() // identifies this attempt's commit, see DeleteOrganization
	var prepared bool
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		p, _, err := h.authorizeOwnerLocked(ctx, tx, orgID)
		if err != nil {
			return err
		}
		// The target is checked after the owner role, like the other member
		// RPCs, so only an owner gets a field validation error.
		if target == "" {
			return errInvalidf("invalid user_id: is required")
		}
		if err := validate.NoNUL("user_id", target); err != nil {
			return errInvalid(err)
		}
		if target == p.ID {
			return errInvalidf("invalid user_id: the caller is already the owner")
		}
		var membershipID string
		err = tx.QueryRow(ctx, "SELECT membership_id::text FROM memberships WHERE organization_id = $1 AND user_id = $2 FOR UPDATE", orgID, target).Scan(&membershipID)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound("member")
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE memberships SET role = $3 WHERE organization_id = $1 AND user_id = $2", orgID, p.ID, int16(ownsandv1.Role_ROLE_ADMIN)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE memberships SET role = $3 WHERE organization_id = $1 AND user_id = $2", orgID, target, int16(ownsandv1.Role_ROLE_OWNER)); err != nil {
			return err
		}
		// The billing link belongs to the former owner's billing account:
		// the organization stays blocked until the new owner links one.
		if unlink, unlinkPending, err = h.removeBillingLinkTx(ctx, tx, orgID, billing.SourceTransfer); err != nil {
			return err
		}
		if err := h.writeAudit(ctx, tx, auditEvent{
			ID: auditID, OrganizationID: orgID, Action: ownsandv1.AuditAction_AUDIT_ACTION_OWNERSHIP_TRANSFERRED, Actor: p,
			TargetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_MEMBERSHIP, TargetID: membershipID,
		}); err != nil {
			return err
		}
		prepared = true
		return nil
	})
	if err != nil {
		if !prepared || !h.organizationMutationCommitted(ctx, "transfer ownership", orgID, auditID, err) {
			return nil, h.internal(ctx, "transfer ownership", err)
		}
	}
	h.finishBillingUnlink(ctx, orgID, unlink, unlinkPending)
	return connect.NewResponse(&ownsandv1.TransferOwnershipResponse{}), nil
}
