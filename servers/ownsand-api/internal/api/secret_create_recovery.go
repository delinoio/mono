// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// secretRecordKind names a record whose one-time secret only the response of
// its creating call holds.
type secretRecordKind int

const (
	secretRecordInvitation secretRecordKind = iota
	secretRecordEnrollmentToken
	secretRecordAPIKey
)

// secretCreateRecovery is what resolveSecretCreateCommit needs to know about
// one kind of record.
type secretCreateRecovery struct {
	// lock is the transaction-scoped advisory lock of the generated record ID
	// that the create transaction takes before its insert.
	lock       func(context.Context, pgx.Tx, string) error
	action     ownsandv1.AuditAction
	targetKind ownsandv1.AuditTargetKind
	// event prefixes the names of the log events.
	event string
	// idKey is the log attribute of the record ID.
	idKey string
}

func (k secretRecordKind) recovery() secretCreateRecovery {
	switch k {
	case secretRecordInvitation:
		return secretCreateRecovery{
			lock:       lockInvitationCreate,
			action:     ownsandv1.AuditAction_AUDIT_ACTION_INVITATION_CREATED,
			targetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_INVITATION,
			event:      "invitation_create_commit",
			idKey:      "invitation_id",
		}
	case secretRecordEnrollmentToken:
		return secretCreateRecovery{
			lock:       lockEnrollmentTokenCreate,
			action:     ownsandv1.AuditAction_AUDIT_ACTION_ENROLLMENT_TOKEN_CREATED,
			targetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_ENROLLMENT_TOKEN,
			event:      "enrollment_token_create_commit",
			idKey:      "enrollment_token_id",
		}
	case secretRecordAPIKey:
		return secretCreateRecovery{
			lock:       lockAPIKeyCreate,
			action:     ownsandv1.AuditAction_AUDIT_ACTION_API_KEY_CREATED,
			targetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_API_KEY,
			event:      "api_key_create_commit",
			idKey:      "api_key_id",
		}
	default:
		// Callers pass the constants above.
		panic("api: unknown secret record kind")
	}
}

// lockEnrollmentTokenCreate takes the transaction-scoped advisory lock that
// serializes the create of one enrollment token ID with the recovery of its
// commit outcome. CreateEnrollmentToken takes it before the insert, and
// resolveSecretCreateCommit takes it before it reads the audit event. The
// generated ID is unique to one request, so the lock never delays another
// create. tokenID is a generated UUID.
func lockEnrollmentTokenCreate(ctx context.Context, tx pgx.Tx, tokenID string) error {
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('ownsand.enrollment-token-create:' || $1::text, 0))", tokenID)
	return err
}

// lockAPIKeyCreate takes the transaction-scoped advisory lock that serializes
// the create of one API key ID with the recovery of its commit outcome.
// CreateApiKey takes it before the insert, and resolveSecretCreateCommit takes
// it before it reads the audit event. The generated ID is unique to one
// request, so the lock never delays another create. keyID is a generated UUID.
func lockAPIKeyCreate(ctx context.Context, tx pgx.Tx, keyID string) error {
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('ownsand.api-key-create:' || $1::text, 0))", keyID)
	return err
}

// resolveSecretCreateCommit reports whether a create transaction of a record
// with a one-time secret, whose COMMIT outcome is unknown, committed. It looks
// up the audit event that the attempt wrote, by its exact audit_event_id, and
// requires it to name the record of the attempt. The record row does not
// answer this: a used, revoked or deleted record changes or loses its row,
// while the audit event survives because audit_events has no foreign key to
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
// advisory lock of the record ID until it ends, so the lookup first takes the
// same lock, which waits for the outcome, and then reads the event in a new
// READ COMMITTED statement that sees every commit made before the lock was
// granted. A wait that outlasts the budget is logged as
// <event>_lookup_failed with the outcome unresolved, never as a rollback. The
// logs never hold the secret.
func (s *Service) resolveSecretCreateCommit(ctx context.Context, kind secretRecordKind, orgID, recordID, auditID string, commitErr error) bool {
	r := kind.recovery()
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.createFailTimeout())
	defer cancel()
	attrs := []any{slog.String("organization_id", orgID), slog.String(r.idKey, recordID), slog.String("audit_event_id", auditID), slog.Any("commit_error", commitErr)}
	// observed is true only after the lock step permitted the lookup and the
	// scan of the audit read succeeded; committed is then the exact answer. A
	// failed scan can leave committed assigned, so committed alone proves
	// nothing. finalErr is the error that ended the read-only lookup
	// transaction after the observation. It never changes the answer, because
	// ending that transaction cannot undo or create a committed audit event.
	var committed, observed bool
	var finalErr error
	attempts, err := s.retryTransientDB(dbCtx, r.event+"_lookup_retry", attrs, func(c context.Context) error {
		committed, observed, finalErr = false, false, nil
		txErr := s.DB.InTx(c, func(tx pgx.Tx) error {
			if err := r.lock(c, tx, recordID); err != nil {
				return err
			}
			if err := tx.QueryRow(c, `SELECT EXISTS (SELECT 1 FROM audit_events WHERE organization_id = $1 AND audit_event_id = $2 AND action = $3 AND target_kind = $4 AND target_id = $5)`,
				orgID, auditID, int16(r.action), int16(r.targetKind), recordID).Scan(&committed); err != nil {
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
		s.Logger.ErrorContext(ctx, r.event+"_lookup_failed", append(attrs, slog.String("outcome", "unresolved"), slog.Any("error", err))...)
		return false
	case committed:
		s.Logger.WarnContext(ctx, r.event+"_recovered", attrs...)
		return true
	default:
		s.Logger.WarnContext(ctx, r.event+"_not_found", attrs...)
		return false
	}
}
