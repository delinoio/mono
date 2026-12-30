// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
)

const (
	polarOwnerLockKey          = `hashtextextended('polar_owner_sync:' || $1::text, 0)`
	polarCheckoutLockTimeoutMS = 1000
	polarOwnerSyncBudget       = 20 * time.Second
	polarOwnerAttemptTimeout   = 15 * time.Second
	polarOwnerDirectoryTimeout = 4 * time.Second
	polarOwnerSettleReserve    = 2 * time.Second
	polarOwnerRetryDelay       = 30 * time.Second
)

// QueuePolarOwnerSync records a new reconciliation request under the caller's
// billing account lock. A nil removedUserID denotes an ownership transfer.
// Removal only queues when the recorded Polar owner was removed or is unknown.
func QueuePolarOwnerSync(ctx context.Context, tx pgx.Tx, accountID string, removedUserID *string) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO polar_owner_sync (billing_account_id, pending_sync_time, generation)
		VALUES ($1, statement_timestamp(), 1)
		ON CONFLICT (billing_account_id) DO UPDATE
		SET pending_sync_time = EXCLUDED.pending_sync_time, generation = polar_owner_sync.generation + 1
		WHERE $2::text IS NULL OR polar_owner_sync.owner_user_id IS NULL OR polar_owner_sync.owner_user_id = $2`,
		accountID, removedUserID)
	return tag.RowsAffected() != 0, err
}

// tryPolarOwnerLock serializes provider owner changes across instances and
// prevents a checkout creating a customer midway through a sync. The worker
// keeps the lock through settlement. Membership transactions use neither
// this lock nor row locks held across provider calls. A transaction-scoped
// lock also works through the transaction pooler.
func tryPolarOwnerLock(ctx context.Context, tx pgx.Tx, accountID string) (bool, error) {
	var locked bool
	err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(`+polarOwnerLockKey+`)`, accountID).Scan(&locked)
	return locked, err
}

func lockCheckoutPolarOwner(ctx context.Context, tx pgx.Tx, accountID string) error {
	// PostgreSQL can grant the billing account row lock while the preceding
	// checkout is still releasing its advisory lock at commit. Wait for that
	// handoff with a server-side limit so the wait ends even if PostgreSQL
	// does not receive a cancellation request from the client.
	var previousTimeoutMS int
	if err := tx.QueryRow(ctx, `SELECT setting::integer FROM pg_settings WHERE name = 'lock_timeout'`).Scan(&previousTimeoutMS); err != nil {
		return err
	}
	setTimeout := previousTimeoutMS == 0 || previousTimeoutMS > polarCheckoutLockTimeoutMS
	if setTimeout {
		if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true)`, strconv.Itoa(polarCheckoutLockTimeoutMS)); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+polarOwnerLockKey+`)`, accountID); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
			return unavailable("the payment account is being updated; try again later")
		}
		return err
	}
	if setTimeout {
		// On error the transaction rolls back, which restores the setting.
		_, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true)`, strconv.Itoa(previousTimeoutMS))
		return err
	}
	return nil
}

// ErrPolarOwnerTrackingReset asks the checkout caller to commit the reset of
// stale owner tracking and retry before creating a replacement customer.
var ErrPolarOwnerTrackingReset = errors.New("polar customer owner tracking reset")

// polarCheckoutCustomer resolves the customer and tracks a confirmed
// creation. Old tracking must be invalidated in a committed transaction
// before replacing a customer: a failed checkout could otherwise restore the
// identity of the old owner while the newly created customer stays in Polar.
func (s *Service) polarCheckoutCustomer(ctx context.Context, tx pgx.Tx, accountID string, owner CheckoutOwner, email string) (polar.Customer, error) {
	if err := lockCheckoutPolarOwner(ctx, tx, accountID); err != nil {
		return polar.Customer{}, err
	}
	var knownCustomerID string
	if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT customer_id FROM polar_owner_sync WHERE billing_account_id = $1), '')`,
		accountID).Scan(&knownCustomerID); err != nil {
		return polar.Customer{}, err
	}
	customer, created, err := s.polar.EnsureCustomer(ctx, accountID, owner.AccountName, email, knownCustomerID == "")
	if knownCustomerID != "" && (polar.IsNotFound(err) || (err == nil && customer.ID != knownCustomerID)) {
		if _, resetErr := tx.Exec(ctx, `UPDATE polar_owner_sync SET customer_id = NULL, owner_user_id = NULL
			WHERE billing_account_id = $1`, accountID); resetErr != nil {
			return polar.Customer{}, resetErr
		}
		return polar.Customer{}, ErrPolarOwnerTrackingReset
	}
	if err != nil {
		s.logger.WarnContext(ctx, "billing_provider_call_failed",
			slog.String("operation", "ensure_customer"),
			slog.String("billing_account_id", accountID),
			slog.String("provider_error_code", polar.ErrorCode(err)),
			slog.Any("error", err))
		return polar.Customer{}, providerError(err, "checkout")
	}
	if created && owner.UserID != "" {
		if _, err := tx.Exec(ctx, `INSERT INTO polar_owner_sync (billing_account_id, customer_id, owner_user_id)
			VALUES ($1, $2, $3)
			ON CONFLICT (billing_account_id) DO UPDATE
			SET customer_id = EXCLUDED.customer_id, owner_user_id = EXCLUDED.owner_user_id`,
			accountID, customer.ID, owner.UserID); err != nil {
			return polar.Customer{}, err
		}
	}
	return customer, nil
}

type polarOwnerSyncStage string

const (
	polarOwnerLookupCustomer polarOwnerSyncStage = "lookup_customer"
	polarOwnerLookupEmail    polarOwnerSyncStage = "lookup_owner_email"
	polarOwnerListMembers    polarOwnerSyncStage = "list_members"
	polarOwnerDeleteMember   polarOwnerSyncStage = "delete_member"
	polarOwnerPatchEmail     polarOwnerSyncStage = "patch_owner_email"
)

type polarOwnerSyncResult struct {
	customerID string
	stage      polarOwnerSyncStage
	errorCode  string
}

func polarOwnerProviderFailure(stage polarOwnerSyncStage, err error) polarOwnerSyncResult {
	code := "provider_unavailable"
	var apiErr *polar.APIError
	switch {
	case errors.As(err, &apiErr):
		code = strconv.Itoa(apiErr.Status)
	case errors.Is(err, polar.ErrInvalidResponse):
		code = "provider_unconfirmed"
	}
	return polarOwnerSyncResult{stage: stage, errorCode: code}
}

func (s *Service) reconcilePolarOwners(ctx context.Context) error {
	if s.polar == nil {
		return nil
	}
	runCtx, cancel := context.WithTimeout(ctx, polarOwnerSyncBudget)
	defer cancel()
	deadline, _ := runCtx.Deadline()
	rows, err := s.db.Pool.Query(runCtx, `SELECT billing_account_id::text FROM polar_owner_sync
		WHERE pending_sync_time <= statement_timestamp()
		ORDER BY last_attempt_time NULLS FIRST, pending_sync_time, billing_account_id
		LIMIT 100`)
	if err != nil {
		return err
	}
	accountIDs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	var firstErr error
	for _, accountID := range accountIDs {
		attemptBudget := min(polarOwnerAttemptTimeout, time.Until(deadline)-polarOwnerSettleReserve)
		if attemptBudget <= 0 || runCtx.Err() != nil {
			break
		}
		if err := s.reconcilePolarOwner(runCtx, accountID, attemptBudget); err != nil {
			s.logger.WarnContext(ctx, "billing_polar_owner_sync_store_failed",
				slog.String("billing_account_id", accountID), slog.String("error_code", "database_error"))
			if firstErr == nil {
				firstErr = errors.New("could not settle Polar owner reconciliation")
			}
		}
	}
	return firstErr
}

func (s *Service) reconcilePolarOwner(ctx context.Context, accountID string, attemptBudget time.Duration) error {
	return s.db.InTx(ctx, func(tx pgx.Tx) error {
		locked, err := tryPolarOwnerLock(ctx, tx, accountID)
		if err != nil || !locked {
			return err
		}
		// Read the job and current owner together after taking the lock. Do not
		// lock their rows while calling the directory or Polar.
		var generation int64
		var closed bool
		var ownerUserID string
		err = tx.QueryRow(ctx, `SELECT sync.generation, account.delete_time IS NOT NULL, COALESCE(owner.user_id, '')
			FROM polar_owner_sync sync
			JOIN billing_accounts account USING (billing_account_id)
			LEFT JOIN billing_account_members owner
				ON owner.billing_account_id = sync.billing_account_id AND owner.role = 'owner'
			WHERE sync.billing_account_id = $1 AND sync.pending_sync_time <= statement_timestamp()`, accountID).
			Scan(&generation, &closed, &ownerUserID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if closed {
			_, err := tx.Exec(ctx, `DELETE FROM polar_owner_sync WHERE billing_account_id = $1 AND generation = $2`, accountID, generation)
			return err
		}
		attemptCtx, cancel := context.WithTimeout(ctx, attemptBudget)
		defer cancel()
		result := s.syncPolarOwner(attemptCtx, accountID, ownerUserID)
		if result.errorCode != "" {
			s.logger.WarnContext(ctx, "billing_polar_owner_sync_retry",
				slog.String("billing_account_id", accountID), slog.String("operation", string(result.stage)),
				slog.String("error_code", result.errorCode))
			_, err := tx.Exec(ctx, `UPDATE polar_owner_sync SET last_attempt_time = statement_timestamp(),
				pending_sync_time = statement_timestamp() + $3::interval
				WHERE billing_account_id = $1 AND generation = $2`, accountID, generation, polarOwnerRetryDelay)
			return err
		}
		if result.customerID == "" {
			ownerUserID = ""
		}
		_, err = tx.Exec(ctx, `UPDATE polar_owner_sync SET customer_id = NULLIF($3, ''), owner_user_id = NULLIF($4, ''),
			pending_sync_time = NULL, last_attempt_time = statement_timestamp()
			WHERE billing_account_id = $1 AND generation = $2`, accountID, generation, result.customerID, ownerUserID)
		return err
	})
}

func (s *Service) syncPolarOwner(ctx context.Context, accountID, ownerUserID string) polarOwnerSyncResult {
	customer, err := s.polar.GetCustomer(ctx, accountID)
	if polar.IsNotFound(err) {
		return polarOwnerSyncResult{}
	}
	if err != nil {
		return polarOwnerProviderFailure(polarOwnerLookupCustomer, err)
	}
	email, emailFailure := s.polarOwnerEmail(ctx, ownerUserID)
	members, err := s.polar.ListCustomerMembers(ctx, customer.ID)
	if polar.IsNotFound(err) {
		return polarOwnerSyncResult{}
	}
	if err != nil {
		return polarOwnerProviderFailure(polarOwnerListMembers, err)
	}
	var owner polar.Member
	for _, member := range members {
		if member.Role != polar.MemberRoleOwner {
			continue
		}
		if owner.ID != "" {
			return polarOwnerSyncResult{stage: polarOwnerListMembers, errorCode: "multiple_owners"}
		}
		owner = member
	}
	// Polar rejects duplicate emails within a team. Remove other members
	// before patching the owner, even when the directory has no email yet.
	for _, member := range members {
		if member.Role == polar.MemberRoleOwner {
			continue
		}
		err := s.polar.DeleteCustomerMember(ctx, customer.ID, member.ID)
		if err != nil && !polar.IsNotFound(err) {
			return polarOwnerProviderFailure(polarOwnerDeleteMember, err)
		}
	}
	if owner.ID == "" {
		return polarOwnerSyncResult{}
	}
	if emailFailure != "" {
		return polarOwnerSyncResult{stage: polarOwnerLookupEmail, errorCode: emailFailure}
	}
	if !owner.HasEmail(email) {
		err := s.polar.UpdateCustomerOwnerEmail(ctx, customer.ID, owner.ID, email)
		if polar.IsNotFound(err) {
			return polarOwnerSyncResult{}
		}
		if err != nil {
			return polarOwnerProviderFailure(polarOwnerPatchEmail, err)
		}
	}
	return polarOwnerSyncResult{customerID: customer.ID}
}

func (s *Service) polarOwnerEmail(ctx context.Context, userID string) (email, failureCode string) {
	if userID == "" {
		return "", "owner_missing"
	}
	if s.directory == nil {
		return "", "directory_unavailable"
	}
	callCtx, cancel := context.WithTimeout(ctx, polarOwnerDirectoryTimeout)
	defer cancel()
	user, err := s.directory.User(callCtx, userID)
	if err != nil {
		return "", "directory_unavailable"
	}
	if user.PrimaryEmail == "" {
		return "", "owner_email_missing"
	}
	return user.PrimaryEmail, ""
}
