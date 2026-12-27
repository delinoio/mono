// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/servers/accounts-api/internal/billing"
	"github.com/delinoio/mono/servers/accounts-api/internal/db"
)

// BillingAccountHandler implements BillingAccountService.
type BillingAccountHandler struct {
	*Service
}

var _ accountsv1connect.BillingAccountServiceHandler = (*BillingAccountHandler)(nil)

// billingAccount is a billing account row together with the caller's role.
type billingAccount struct {
	ID         string
	Name       string
	CreateTime time.Time
	Balance    int64
	CallerRole Role
}

func (a billingAccount) proto() *accountsv1.BillingAccount {
	return &accountsv1.BillingAccount{
		BillingAccountId: a.ID,
		Name:             a.Name,
		CallerRole:       a.CallerRole.Proto(),
		CreateTime:       timestamppb.New(a.CreateTime),
	}
}

// Lock modes of loadAccess.
type lockMode int

const (
	lockNone lockMode = iota
	// lockAccount locks the billing account row until the transaction ends.
	// Every change of members, invitations, the name or the deletion state
	// takes this lock first, so changes of one billing account serialize.
	lockAccount
)

const selectAccess = `SELECT a.billing_account_id::text, a.name, a.create_time, a.balance_usd_micros, m.role
	FROM billing_accounts a
	JOIN billing_account_members m ON m.billing_account_id = a.billing_account_id AND m.user_id = $2
	WHERE a.billing_account_id = $1 AND a.delete_time IS NULL`

// lockAccountRow locks the live billing account row until the transaction
// ends.
const lockAccountRow = `SELECT 1 FROM billing_accounts WHERE billing_account_id = $1 AND delete_time IS NULL FOR UPDATE`

// loadAccess returns the billing account and the caller's role. A missing or
// deleted billing account and a caller without a membership are all
// not_found, so callers cannot discover other billing accounts.
//
// With lockAccount the account row is locked in its own statement before the
// membership is read. A single statement that joins the membership and
// appends FOR UPDATE OF the account reads the unlocked membership row in the
// snapshot taken before the lock wait (READ COMMITTED does not re-read it),
// so a role changed by the transaction that held the lock would be missed.
// Every membership change takes the account lock first, so the second
// statement, which takes its snapshot after the lock is granted, sees the
// committed membership.
func loadAccess(ctx context.Context, q db.Querier, accountID, userID string, mode lockMode) (billingAccount, error) {
	if mode == lockAccount {
		var locked int
		err := q.QueryRow(ctx, lockAccountRow, accountID).Scan(&locked)
		if errors.Is(err, pgx.ErrNoRows) {
			return billingAccount{}, notFound("billing account not found")
		}
		if err != nil {
			return billingAccount{}, err
		}
	}
	var a billingAccount
	var role string
	err := q.QueryRow(ctx, selectAccess, accountID, userID).Scan(&a.ID, &a.Name, &a.CreateTime, &a.Balance, &role)
	if errors.Is(err, pgx.ErrNoRows) {
		return billingAccount{}, notFound("billing account not found")
	}
	if err != nil {
		return billingAccount{}, err
	}
	a.CallerRole = Role(role)
	return a, nil
}

// require returns permission_denied unless the role allows the action.
func require(a billingAccount, p Permission) error {
	if !a.CallerRole.Allows(p) {
		return permissionDenied("the caller's role in the billing account does not allow this action")
	}
	return nil
}

// CreateBillingAccount creates a billing account with the caller as owner.
func (h *BillingAccountHandler) CreateBillingAccount(ctx context.Context, req *connect.Request[accountsv1.CreateBillingAccountRequest]) (*connect.Response[accountsv1.CreateBillingAccountResponse], error) {
	userID, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	name, err := billingAccountName(req.Msg.GetName())
	if err != nil {
		return nil, err
	}
	id, err := newID()
	if err != nil {
		return nil, h.internal(ctx, "create_billing_account", err)
	}
	now := h.timestamp()
	audit := &auditLog{}
	// callbackDone is set after the last statement of the transaction, so an
	// error with callbackDone set comes from COMMIT and an error without it
	// is a definite rollback.
	callbackDone := false
	err = h.db.InTx(ctx, func(tx pgx.Tx) error {
		// The lock is held until COMMIT or ROLLBACK finishes on the server,
		// so commit recovery can wait for a COMMIT that is still settling.
		if err := lockBillingAccountCreate(ctx, tx, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(hashtextextended('account_delete:' || $1, 0))`, userID); err != nil {
			return err
		}
		var deleting bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM account_deletions WHERE user_id = $1)`, userID).Scan(&deleting); err != nil {
			return err
		}
		if deleting {
			return failedPrecondition("cannot create a billing account while your account is being deleted")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO billing_accounts (billing_account_id, name, create_time, update_time)
			VALUES ($1, $2, $3, $3)`, id, name, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO billing_account_members (billing_account_id, user_id, role, create_time)
			VALUES ($1, $2, $3, $4)`, id, userID, string(RoleOwner), now); err != nil {
			return err
		}
		if err := h.recordAudit(ctx, tx, audit, now, auditEvent{
			BillingAccountID: id, Kind: AuditBillingAccountCreated, ActorUserID: userID,
			Details: map[string]string{"name": auditName(name)},
		}); err != nil {
			return err
		}
		callbackDone = true
		return nil
	})
	created := now
	if err != nil {
		// COMMIT can fail after PostgreSQL committed, for example when the
		// connection drops before the reply. The generated ID identifies this
		// request's account, and the caller cannot learn it from an error, so
		// a retry would create a second account. Resolve the outcome by ID.
		var committed bool
		if callbackDone && db.IsCommitOutcomeUnknown(err) {
			created, committed = h.resolveBillingAccountCreateCommit(ctx, id, err)
		}
		if !committed {
			return nil, h.internal(ctx, "create_billing_account", err)
		}
	}
	h.flushAudit(ctx, audit)
	account := billingAccount{ID: id, Name: name, CreateTime: created, CallerRole: RoleOwner}
	return connect.NewResponse(&accountsv1.CreateBillingAccountResponse{BillingAccount: account.proto()}), nil
}

// createCommitRecoveryTimeout bounds the lookup that CreateBillingAccount runs
// after a COMMIT whose outcome is unknown. The lookup waits for a COMMIT that
// is still settling on the server, so the bound also ends that wait.
const createCommitRecoveryTimeout = 10 * time.Second

// lockBillingAccountCreate takes the transaction-scoped advisory lock that
// serializes the create of one billing account ID with the recovery of its
// commit outcome. CreateBillingAccount takes it before the first insert, and
// resolveBillingAccountCreateCommit takes it before it reads the row. The ID
// is generated for one request, so the lock never delays another create.
func lockBillingAccountCreate(ctx context.Context, tx pgx.Tx, accountID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('billing_account_create:' || $1::text, 0))`, accountID)
	return err
}

// resolveBillingAccountCreateCommit looks up the billing account that a
// CreateBillingAccount transaction inserted when its COMMIT outcome is
// unknown. The lookup ignores request cancellation, because the caller may
// have lost its connection, and is bounded by createCommitRecoveryTimeout. It
// returns the stored create time and committed=true when it reads the row,
// whatever its deletion state: PostgreSQL confirmed the commit, and a later
// deletion by another request does not undo the create. An error that ends the
// lookup transaction after that read does not change the result, because the
// transaction writes nothing. committed=false means that no row is visible or
// that the lookup failed before it read the row, and the caller reports the
// original error.
//
// The original COMMIT can still be settling on the server when the error
// reaches the caller, for example when the connection dropped before the
// reply, so a plain read could see no row although the transaction commits a
// moment later. The original transaction holds the advisory lock of the ID
// until it ends, so the lookup first takes the same lock, which waits for the
// outcome, and then reads the row in a new READ COMMITTED statement that sees
// every commit made before the lock was granted. A wait that outlasts the
// budget ends the lookup and is logged as billing_account_create_commit_lookup_failed
// with the outcome unresolved, never as a rollback.
func (s *Service) resolveBillingAccountCreateCommit(ctx context.Context, accountID string, commitErr error) (created time.Time, committed bool) {
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), createCommitRecoveryTimeout)
	defer cancel()
	attrs := []any{slog.String("billing_account_id", accountID), slog.Any("commit_error", commitErr)}
	found := false
	err := s.db.InTx(dbCtx, func(tx pgx.Tx) error {
		if err := lockBillingAccountCreate(dbCtx, tx, accountID); err != nil {
			return err
		}
		if err := tx.QueryRow(dbCtx, `SELECT create_time FROM billing_accounts WHERE billing_account_id = $1`, accountID).Scan(&created); err != nil {
			return err
		}
		found = true
		return nil
	})
	switch {
	case found:
		if err != nil {
			attrs = append(attrs, slog.Any("lookup_end_error", err))
		}
		s.logger.WarnContext(ctx, "billing_account_create_commit_recovered", attrs...)
		return created, true
	case errors.Is(err, pgx.ErrNoRows):
		s.logger.WarnContext(ctx, "billing_account_create_commit_not_found", attrs...)
		return time.Time{}, false
	default:
		s.logger.ErrorContext(ctx, "billing_account_create_commit_lookup_failed",
			append(attrs, slog.String("outcome", "unresolved"), slog.Any("error", err))...)
		return time.Time{}, false
	}
}

// GetBillingAccount reads one billing account. Every member may call it.
func (h *BillingAccountHandler) GetBillingAccount(ctx context.Context, req *connect.Request[accountsv1.GetBillingAccountRequest]) (*connect.Response[accountsv1.GetBillingAccountResponse], error) {
	userID, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	accountID, err := normalizeID("billing_account_id", req.Msg.GetBillingAccountId())
	if err != nil {
		return nil, err
	}
	account, err := loadAccess(ctx, h.db.Pool, accountID, userID, lockNone)
	if err != nil {
		return nil, h.internal(ctx, "get_billing_account", err)
	}
	if err := require(account, PermissionRead); err != nil {
		return nil, err
	}
	return connect.NewResponse(&accountsv1.GetBillingAccountResponse{BillingAccount: account.proto()}), nil
}

// ListBillingAccounts lists the caller's live billing accounts by creation
// time and then ID, both ascending.
func (h *BillingAccountHandler) ListBillingAccounts(ctx context.Context, req *connect.Request[accountsv1.ListBillingAccountsRequest]) (*connect.Response[accountsv1.ListBillingAccountsResponse], error) {
	const rpc = "ListBillingAccounts"
	userID, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	size, err := pageSize(req.Msg.GetPageSize())
	if err != nil {
		return nil, err
	}
	tok, err := decodePageToken(req.Msg.GetPageToken(), rpc, userID)
	if err != nil {
		return nil, err
	}
	if tok.After != "" {
		if tok.After, err = normalizeID("page_token", tok.After); err != nil {
			return nil, invalidArgument("page_token is not valid for this request")
		}
	}
	const liveAccounts = `SELECT a.billing_account_id::text, a.name, a.create_time, a.balance_usd_micros, m.role
		FROM billing_account_members m
		JOIN billing_accounts a ON a.billing_account_id = m.billing_account_id
		WHERE m.user_id = $1 AND a.delete_time IS NULL`
	const timeOrder = ` ORDER BY a.create_time, a.billing_account_id LIMIT $2`
	legacy := tok.After != "" && tok.AfterTime == 0
	var rows pgx.Rows
	switch {
	case tok.After == "":
		rows, err = h.db.Pool.Query(ctx, liveAccounts+timeOrder, userID, size+1)
	case legacy:
		// An ID-only token resumes the order used by the previous release.
		rows, err = h.db.Pool.Query(ctx, liveAccounts+`
			AND a.billing_account_id > $3 ORDER BY a.billing_account_id LIMIT $2`, userID, size+1, tok.After)
	default:
		rows, err = h.db.Pool.Query(ctx, liveAccounts+`
			AND (a.create_time, a.billing_account_id) > ($3, $4::uuid)`+timeOrder,
			userID, size+1, time.UnixMicro(tok.AfterTime).UTC(), tok.After)
	}
	if err != nil {
		return nil, h.internal(ctx, "list_billing_accounts", err)
	}
	accounts, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (billingAccount, error) {
		var a billingAccount
		var role string
		err := row.Scan(&a.ID, &a.Name, &a.CreateTime, &a.Balance, &role)
		a.CallerRole = Role(role)
		return a, err
	})
	if err != nil {
		return nil, h.internal(ctx, "list_billing_accounts", err)
	}
	resp := &accountsv1.ListBillingAccountsResponse{}
	if len(accounts) > size {
		accounts = accounts[:size]
		last := accounts[size-1]
		next := pageToken{RPC: rpc, Scope: userID, After: last.ID}
		if !legacy {
			next.AfterTime = last.CreateTime.UnixMicro()
		}
		resp.NextPageToken = encodePageToken(next)
	}
	for _, a := range accounts {
		resp.BillingAccounts = append(resp.BillingAccounts, a.proto())
	}
	return connect.NewResponse(resp), nil
}

// UpdateBillingAccount renames a billing account. Owner and admin only.
func (h *BillingAccountHandler) UpdateBillingAccount(ctx context.Context, req *connect.Request[accountsv1.UpdateBillingAccountRequest]) (*connect.Response[accountsv1.UpdateBillingAccountResponse], error) {
	userID, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	accountID, err := normalizeID("billing_account_id", req.Msg.GetBillingAccountId())
	if err != nil {
		return nil, err
	}
	name, err := billingAccountName(req.Msg.GetName())
	if err != nil {
		return nil, err
	}
	var account billingAccount
	audit := &auditLog{}
	err = h.db.InTx(ctx, func(tx pgx.Tx) error {
		account, err = loadAccess(ctx, tx, accountID, userID, lockAccount)
		if err != nil {
			return err
		}
		if err := require(account, PermissionManage); err != nil {
			return err
		}
		if account.Name == name {
			return nil
		}
		// Read the clock after the account lock, so a rename that waited for an
		// earlier change is not stamped before it. The account update and the
		// audit event share this time.
		now := h.timestamp()
		if _, err := tx.Exec(ctx, `UPDATE billing_accounts SET name = $2, update_time = $3 WHERE billing_account_id = $1`,
			accountID, name, now); err != nil {
			return err
		}
		oldName := account.Name
		account.Name = name
		return h.recordAudit(ctx, tx, audit, now, auditEvent{
			BillingAccountID: accountID, Kind: AuditBillingAccountRenamed, ActorUserID: userID,
			Details: map[string]string{"old_name": auditName(oldName), "new_name": auditName(name)},
		})
	})
	if err != nil {
		return nil, h.internal(ctx, "update_billing_account", err)
	}
	h.flushAudit(ctx, audit)
	return connect.NewResponse(&accountsv1.UpdateBillingAccountResponse{BillingAccount: account.proto()}), nil
}

// deletionDebtLimitUSDMicros is the debt, in micro-USD, from which the owner
// cannot delete a billing account: $0.01. Reads of a blocked organization are
// billed at fractions of a cent, so a user who only tried the product can owe
// a rounding-size amount that no self-service top-up can pay.
const deletionDebtLimitUSDMicros int64 = 10_000

// DeleteBillingAccount soft-deletes a billing account. Owner only.
func (h *BillingAccountHandler) DeleteBillingAccount(ctx context.Context, req *connect.Request[accountsv1.DeleteBillingAccountRequest]) (*connect.Response[accountsv1.DeleteBillingAccountResponse], error) {
	userID, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	accountID, err := normalizeID("billing_account_id", req.Msg.GetBillingAccountId())
	if err != nil {
		return nil, err
	}
	audit := &auditLog{}
	var closure billing.AccountClosure
	err = h.billing.InObservedTx(ctx, func(tx pgx.Tx, observations *billing.TxObservations) error {
		account, err := loadAccess(ctx, tx, accountID, userID, lockAccount)
		if err != nil {
			return err
		}
		if err := require(account, PermissionOwn); err != nil {
			return err
		}
		// A debt below the limit stays on the soft-deleted row. The account
		// gets no ledger entry for it.
		if account.Balance <= -deletionDebtLimitUSDMicros {
			return failedPrecondition("a billing account that owes $0.01 or more cannot be deleted")
		}
		var linked bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM organization_links
			WHERE billing_account_id = $1 AND unlink_time IS NULL)`, accountID).Scan(&linked); err != nil {
			return err
		}
		if linked {
			return failedPrecondition("a billing account with linked organizations cannot be deleted")
		}
		// Cancel the Polar subscription at once and forfeit the remaining
		// credit with EXPIRY entries. A Polar failure fails the deletion,
		// so nothing changes. The deletion is a soft delete: the row, the
		// ledger, the grants, the organization link history and the audit
		// events stay for the retention period.
		closure, err = h.billing.CloseAccount(ctx, tx, observations, accountID)
		if err != nil {
			return err
		}
		now := h.timestamp()
		if _, err := tx.Exec(ctx, `UPDATE billing_accounts SET delete_time = $2, update_time = $2 WHERE billing_account_id = $1`,
			accountID, now); err != nil {
			return err
		}
		// Only an invitation that is still pending at the deletion time is
		// revoked. An expired one (expire_time <= now) keeps its history: it
		// stays expired and is not turned into a revoked invitation.
		if _, err := tx.Exec(ctx, `UPDATE billing_account_invitations SET revoke_time = $2
			WHERE billing_account_id = $1 AND accept_time IS NULL AND revoke_time IS NULL AND expire_time > $2`, accountID, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM billing_account_members WHERE billing_account_id = $1`, accountID); err != nil {
			return err
		}
		return h.recordAudit(ctx, tx, audit, now, auditEvent{
			BillingAccountID: accountID, Kind: AuditBillingAccountDeleted, ActorUserID: userID,
		})
	})
	if err != nil {
		return nil, h.internal(ctx, "delete_billing_account", err)
	}
	h.logger.InfoContext(ctx, "billing_account_closed",
		slog.String("billing_account_id", accountID),
		slog.String("provider_subscription_id", closure.ProviderSubscriptionID),
		slog.Int64("forfeited_usd_micros", closure.ForfeitedUSDMicros))
	h.flushAudit(ctx, audit)
	return connect.NewResponse(&accountsv1.DeleteBillingAccountResponse{}), nil
}
