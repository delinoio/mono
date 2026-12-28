// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/servers/accounts-api/internal/billing"
	"github.com/delinoio/mono/servers/accounts-api/internal/db"
)

// CreditHandler implements CreditService. The billing package owns the
// credit rules; the handler checks the request fields, the membership and
// the role, in that order, and records billing audit events.
type CreditHandler struct {
	*Service
}

var _ accountsv1connect.CreditServiceHandler = (*CreditHandler)(nil)

// read checks a read RPC: the billing account ID and the membership.
func (h *CreditHandler) read(ctx context.Context, rawID string, p Permission) (string, error) {
	userID, err := callerUserID(ctx)
	if err != nil {
		return "", err
	}
	accountID, err := normalizeID("billing_account_id", rawID)
	if err != nil {
		return "", err
	}
	return accountID, h.requireAccess(ctx, h.db.Pool, accountID, userID, p)
}

// requireAccess loads the caller's access to the billing account through q
// and checks that the role allows p.
func (h *CreditHandler) requireAccess(ctx context.Context, q db.Querier, accountID, userID string, p Permission) error {
	account, err := loadAccess(ctx, q, accountID, userID, lockNone)
	if err != nil {
		return err
	}
	return require(account, p)
}

// change runs fn in a transaction after the membership and owner-or-admin
// role checks, which lock the billing account row. Callers check the request
// fields before, as the contract orders the checks.
func (h *CreditHandler) change(ctx context.Context, op, rawID string, fn func(tx pgx.Tx, observations *billing.TxObservations, audit *auditLog, accountID, userID string, now time.Time) error) error {
	userID, err := callerUserID(ctx)
	if err != nil {
		return err
	}
	accountID, err := normalizeID("billing_account_id", rawID)
	if err != nil {
		return err
	}
	audit := &auditLog{}
	err = h.billing.InObservedTx(ctx, func(tx pgx.Tx, observations *billing.TxObservations) error {
		account, err := loadAccess(ctx, tx, accountID, userID, lockAccount)
		if err != nil {
			return err
		}
		if err := require(account, PermissionManage); err != nil {
			return err
		}
		// Sample the clock only now that the account row lock is held, so a
		// mutation that waited behind an earlier holder is never stamped
		// before that holder's own timestamp.
		return fn(tx, observations, audit, accountID, userID, h.timestamp())
	})
	if err != nil {
		return h.internal(ctx, op, err)
	}
	h.flushAudit(ctx, audit)
	return nil
}

// settingsChangeTime returns the one time that a settings mutation writes to
// the settings row and to its audit event: now, raised to the row's
// update_time and to the newest settings audit time of the account. A clock
// that moved backward between two changes then cannot order the later one
// before the earlier one. The audit time counts too, because other writers of
// the row store their own clock reading and can move update_time back. The
// caller holds the billing account lock.
func settingsChangeTime(ctx context.Context, tx pgx.Tx, accountID string, now time.Time) (time.Time, error) {
	var at time.Time
	err := tx.QueryRow(ctx, `SELECT GREATEST($2::timestamptz,
			(SELECT update_time FROM credit_settings WHERE billing_account_id = $1),
			(SELECT MAX(create_time) FROM billing_audit_events
				WHERE billing_account_id = $1 AND kind = ANY($3::text[])))`,
		accountID, now, []string{string(AuditAutoTopUpSettingsUpdated), string(AuditAlertSettingsUpdated)}).Scan(&at)
	return at.UTC(), err
}

// GetBalance reads the balance and the usable grants. Every member may call
// it. The membership and deletion check, the balance and the grants come from
// one read-only Repeatable Read snapshot: DeleteBillingAccount forfeits the
// credit and marks the account deleted in one transaction, so separate
// statements could grant access through the live account and then return the
// balance of the deleted one. A request whose snapshot starts after the
// deletion gets not_found; a request that overlaps the deletion gets either
// the whole pre-deletion state or not_found.
func (h *CreditHandler) GetBalance(ctx context.Context, req *connect.Request[accountsv1.GetBalanceRequest]) (*connect.Response[accountsv1.GetBalanceResponse], error) {
	userID, err := callerUserID(ctx)
	if err != nil {
		return nil, h.internal(ctx, "get_balance", err)
	}
	accountID, err := normalizeID("billing_account_id", req.Msg.GetBillingAccountId())
	if err != nil {
		return nil, h.internal(ctx, "get_balance", err)
	}
	var (
		balance int64
		grants  []billing.CreditGrant
	)
	err = h.db.InReadSnapshot(ctx, func(tx pgx.Tx) error {
		if err := h.requireAccess(ctx, tx, accountID, userID, PermissionRead); err != nil {
			return err
		}
		var err error
		balance, grants, err = billing.Balance(ctx, tx, accountID, h.timestamp())
		return err
	})
	if err != nil {
		return nil, h.internal(ctx, "get_balance", err)
	}
	resp := &accountsv1.GetBalanceResponse{BalanceUsdMicros: balance}
	for _, g := range grants {
		resp.CreditGrants = append(resp.CreditGrants, g.Proto())
	}
	return connect.NewResponse(resp), nil
}

// ListLedgerEntries lists ledger entries, newest first by create_time and
// then by descending ID. Every member may call it. The membership and deletion
// check and the page come from one read-only Repeatable Read snapshot, for the
// reason that GetBalance states: DeleteBillingAccount writes the forfeiture
// entries in the transaction that marks the account deleted.
func (h *CreditHandler) ListLedgerEntries(ctx context.Context, req *connect.Request[accountsv1.ListLedgerEntriesRequest]) (*connect.Response[accountsv1.ListLedgerEntriesResponse], error) {
	const rpc = "ListLedgerEntries"
	size, err := pageSize(req.Msg.GetPageSize())
	if err != nil {
		return nil, err
	}
	accountID, err := normalizeID("billing_account_id", req.Msg.GetBillingAccountId())
	if err != nil {
		return nil, err
	}
	tok, err := decodePageToken(req.Msg.GetPageToken(), rpc, accountID)
	if err != nil {
		return nil, err
	}
	if tok.After != "" {
		if tok.After, err = normalizeID("page_token", tok.After); err != nil {
			return nil, invalidArgument("page_token is not valid for this request")
		}
	}
	userID, err := callerUserID(ctx)
	if err != nil {
		return nil, h.internal(ctx, "list_ledger_entries", err)
	}
	var entries []billing.LedgerEntry
	err = h.db.InReadSnapshot(ctx, func(tx pgx.Tx) error {
		if err := h.requireAccess(ctx, tx, accountID, userID, PermissionRead); err != nil {
			return err
		}
		var err error
		if tok.After != "" && tok.AfterTime == 0 {
			// A token issued before ledger entries were ordered by
			// create_time carries only an ID. It resumes the legacy
			// descending-ID traversal with its original index and its next
			// tokens stay ID-only, so a traversal started by the previous
			// release finishes in one order.
			entries, err = billing.ListLedger(ctx, tx, accountID, tok.After, size+1)
			return err
		}
		var afterTime time.Time
		if tok.After != "" {
			afterTime = time.UnixMicro(tok.AfterTime).UTC()
		}
		entries, err = billing.ListLedgerByTime(ctx, tx, accountID, afterTime, tok.After, size+1)
		return err
	})
	if err != nil {
		return nil, h.internal(ctx, "list_ledger_entries", err)
	}
	resp := &accountsv1.ListLedgerEntriesResponse{}
	if len(entries) > size {
		entries = entries[:size]
		last := entries[size-1]
		next := pageToken{RPC: rpc, Scope: accountID, After: last.ID}
		if tok.After == "" || tok.AfterTime != 0 {
			next.AfterTime = last.CreateTime.UnixMicro()
		}
		resp.NextPageToken = encodePageToken(next)
	}
	for _, e := range entries {
		resp.LedgerEntries = append(resp.LedgerEntries, e.Proto())
	}
	return connect.NewResponse(resp), nil
}

// GetSubscription reads the subscription. Every member may call it.
func (h *CreditHandler) GetSubscription(ctx context.Context, req *connect.Request[accountsv1.GetSubscriptionRequest]) (*connect.Response[accountsv1.GetSubscriptionResponse], error) {
	accountID, err := h.read(ctx, req.Msg.GetBillingAccountId(), PermissionRead)
	if err != nil {
		return nil, h.internal(ctx, "get_subscription", err)
	}
	sub, err := billing.LoadSubscription(ctx, h.db.Pool, accountID, false)
	if err != nil {
		return nil, h.internal(ctx, "get_subscription", err)
	}
	return connect.NewResponse(&accountsv1.GetSubscriptionResponse{Subscription: sub.Proto()}), nil
}

// StartSubscription returns the Polar checkout of the subscription. Owner and
// admin only. The checkout URL is never logged.
func (h *CreditHandler) StartSubscription(ctx context.Context, req *connect.Request[accountsv1.StartSubscriptionRequest]) (*connect.Response[accountsv1.StartSubscriptionResponse], error) {
	resp := &accountsv1.StartSubscriptionResponse{}
	var retry bool
	start := func() error {
		retry = false
		return h.change(ctx, "start_subscription", req.Msg.GetBillingAccountId(), func(tx pgx.Tx, observations *billing.TxObservations, audit *auditLog, accountID, userID string, now time.Time) error {
			var name string
			if err := tx.QueryRow(ctx, `SELECT name FROM billing_accounts WHERE billing_account_id = $1`, accountID).Scan(&name); err != nil {
				return err
			}
			checkout, sub, created, err := h.billing.StartSubscription(ctx, tx, observations, accountID, billing.CheckoutOwner{
				AccountName: name,
				UserID:      userID,
				Email:       func(ctx context.Context) (string, error) { return h.receiptEmail(ctx, userID) },
			}, now)
			if errors.Is(err, billing.ErrPolarOwnerTrackingReset) {
				retry = true
				return nil
			}
			if err != nil {
				return err
			}
			resp.PaddleTransactionId = checkout.ID
			resp.CheckoutUrl = checkout.URL
			resp.Subscription = sub.Proto()
			if !created {
				return nil
			}
			return h.recordAudit(ctx, tx, audit, now, auditEvent{
				BillingAccountID: accountID, Kind: AuditSubscriptionStarted, ActorUserID: userID,
				Details: map[string]string{"checkout_id": checkout.ID},
			})
		})
	}
	err := start()
	if err == nil && retry {
		err = start()
	}
	if err == nil && retry {
		err = connect.NewError(connect.CodeUnavailable, errors.New("the payment account changed; try again later"))
	}
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

// receiptEmail returns the primary email address of the user, which receives
// the receipts of the payment provider.
func (h *CreditHandler) receiptEmail(ctx context.Context, userID string) (string, error) {
	user, err := h.directory.User(ctx, userID)
	if err != nil {
		h.logger.WarnContext(ctx, "billing_receipt_email_unavailable", slog.String("user_id", userID), slog.Any("error", err))
		return "", connect.NewError(connect.CodeUnavailable, errors.New("the user profile is unavailable; try again later"))
	}
	if user.PrimaryEmail == "" {
		return "", connect.NewError(connect.CodeFailedPrecondition, errors.New("add an email address to your Delino account before you start a subscription"))
	}
	return user.PrimaryEmail, nil
}

// CancelSubscription cancels at the end of the paid period. Owner and admin
// only.
func (h *CreditHandler) CancelSubscription(ctx context.Context, req *connect.Request[accountsv1.CancelSubscriptionRequest]) (*connect.Response[accountsv1.CancelSubscriptionResponse], error) {
	resp := &accountsv1.CancelSubscriptionResponse{}
	err := h.change(ctx, "cancel_subscription", req.Msg.GetBillingAccountId(), func(tx pgx.Tx, observations *billing.TxObservations, audit *auditLog, accountID, userID string, now time.Time) error {
		sub, changed, err := h.billing.CancelSubscription(ctx, tx, observations, accountID, now)
		if err != nil {
			return err
		}
		resp.Subscription = sub.Proto()
		if !changed {
			return nil
		}
		return h.recordAudit(ctx, tx, audit, now, auditEvent{BillingAccountID: accountID, Kind: AuditSubscriptionCanceled, ActorUserID: userID})
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

// ResumeSubscription removes a scheduled cancellation. Owner and admin only.
func (h *CreditHandler) ResumeSubscription(ctx context.Context, req *connect.Request[accountsv1.ResumeSubscriptionRequest]) (*connect.Response[accountsv1.ResumeSubscriptionResponse], error) {
	resp := &accountsv1.ResumeSubscriptionResponse{}
	err := h.change(ctx, "resume_subscription", req.Msg.GetBillingAccountId(), func(tx pgx.Tx, observations *billing.TxObservations, audit *auditLog, accountID, userID string, now time.Time) error {
		sub, changed, err := h.billing.ResumeSubscription(ctx, tx, observations, accountID, now)
		if err != nil {
			return err
		}
		resp.Subscription = sub.Proto()
		if !changed {
			return nil
		}
		return h.recordAudit(ctx, tx, audit, now, auditEvent{BillingAccountID: accountID, Kind: AuditSubscriptionResumed, ActorUserID: userID})
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

// CreateTopUp buys credit with a one-time charge. Owner and admin only. The
// credit arrives later with the verified payment webhook.
func (h *CreditHandler) CreateTopUp(ctx context.Context, req *connect.Request[accountsv1.CreateTopUpRequest]) (*connect.Response[accountsv1.CreateTopUpResponse], error) {
	userID, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	accountID, err := normalizeID("billing_account_id", req.Msg.GetBillingAccountId())
	if err != nil {
		return nil, err
	}
	key, err := normalizeID("idempotency_key", req.Msg.GetIdempotencyKey())
	if err != nil {
		return nil, err
	}
	amount := req.Msg.GetAmountUsdMicros()
	if err := billing.ValidateTopUpAmount(amount); err != nil {
		return nil, err
	}
	authorize := func(tx pgx.Tx) error {
		account, err := loadAccess(ctx, tx, accountID, userID, lockAccount)
		if err != nil {
			return err
		}
		return require(account, PermissionManage)
	}
	audit := &auditLog{}
	created := func(tx pgx.Tx, topUpID string) error {
		return h.recordAudit(ctx, tx, audit, h.timestamp(), auditEvent{
			BillingAccountID: accountID, Kind: AuditTopUpRequested, ActorUserID: userID,
			Details: map[string]string{"top_up_id": topUpID, "amount_usd_micros": strconv.FormatInt(amount, 10)},
		})
	}
	intent := billing.TopUpNewCharge
	if req.Msg.GetReplayOnly() {
		intent = billing.TopUpReplayOnly
	}
	paymentURL, err := h.billing.CreateTopUp(ctx, accountID, userID, key, amount, intent, authorize, created, func() { h.flushAudit(ctx, audit) })
	if err != nil {
		return nil, h.internal(ctx, "create_top_up", err)
	}
	return connect.NewResponse(&accountsv1.CreateTopUpResponse{PaymentUrl: paymentURL}), nil
}

// GetAutoTopUpSettings reads the automatic top-up settings. Every member may
// call it.
func (h *CreditHandler) GetAutoTopUpSettings(ctx context.Context, req *connect.Request[accountsv1.GetAutoTopUpSettingsRequest]) (*connect.Response[accountsv1.GetAutoTopUpSettingsResponse], error) {
	accountID, err := h.read(ctx, req.Msg.GetBillingAccountId(), PermissionRead)
	if err != nil {
		return nil, h.internal(ctx, "get_auto_top_up_settings", err)
	}
	settings, err := billing.LoadAutoTopUpSettings(ctx, h.db.Pool, accountID, h.timestamp())
	if err != nil {
		return nil, h.internal(ctx, "get_auto_top_up_settings", err)
	}
	return connect.NewResponse(&accountsv1.GetAutoTopUpSettingsResponse{Settings: settings}), nil
}

// UpdateAutoTopUpSettings replaces the automatic top-up settings. Owner and
// admin only.
func (h *CreditHandler) UpdateAutoTopUpSettings(ctx context.Context, req *connect.Request[accountsv1.UpdateAutoTopUpSettingsRequest]) (*connect.Response[accountsv1.UpdateAutoTopUpSettingsResponse], error) {
	if _, err := normalizeID("billing_account_id", req.Msg.GetBillingAccountId()); err != nil {
		return nil, err
	}
	if err := billing.ValidateAutoTopUp(req.Msg.GetSettings()); err != nil {
		return nil, err
	}
	// The response is built inside the transaction, while it holds the
	// billing account lock, from the settings this request wrote. Reading
	// it after the commit could return a later writer's settings, and a read
	// error after the commit would report a saved change as failed.
	var settings *accountsv1.AutoTopUpSettings
	err := h.change(ctx, "update_auto_top_up_settings", req.Msg.GetBillingAccountId(), func(tx pgx.Tx, _ *billing.TxObservations, audit *auditLog, id, userID string, now time.Time) error {
		in := req.Msg.GetSettings()
		at, err := settingsChangeTime(ctx, tx, id, now)
		if err != nil {
			return err
		}
		st, err := billing.UpdateAutoTopUp(ctx, tx, id, in, at)
		if err != nil {
			return err
		}
		// The lock wait can cross a UTC month boundary.
		mtd, err := billing.MonthToDate(ctx, tx, id, h.timestamp())
		if err != nil {
			return err
		}
		settings = st.AutoTopUpProto(mtd)
		return h.recordAudit(ctx, tx, audit, at, auditEvent{
			BillingAccountID: id, Kind: AuditAutoTopUpSettingsUpdated, ActorUserID: userID,
			Details: map[string]string{
				"enabled":                strconv.FormatBool(in.GetEnabled()),
				"threshold_usd_micros":   strconv.FormatInt(in.GetThresholdUsdMicros(), 10),
				"amount_usd_micros":      strconv.FormatInt(in.GetAmountUsdMicros(), 10),
				"monthly_cap_usd_micros": strconv.FormatInt(in.GetMonthlyCapUsdMicros(), 10),
			},
		})
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&accountsv1.UpdateAutoTopUpSettingsResponse{Settings: settings}), nil
}

// GetAlertSettings reads the low-balance alert threshold. Every member may
// call it.
func (h *CreditHandler) GetAlertSettings(ctx context.Context, req *connect.Request[accountsv1.GetAlertSettingsRequest]) (*connect.Response[accountsv1.GetAlertSettingsResponse], error) {
	accountID, err := h.read(ctx, req.Msg.GetBillingAccountId(), PermissionRead)
	if err != nil {
		return nil, h.internal(ctx, "get_alert_settings", err)
	}
	st, err := billing.LoadSettings(ctx, h.db.Pool, accountID)
	if err != nil {
		return nil, h.internal(ctx, "get_alert_settings", err)
	}
	return connect.NewResponse(&accountsv1.GetAlertSettingsResponse{Settings: st.AlertProto()}), nil
}

// UpdateAlertSettings replaces the low-balance alert threshold. Owner and
// admin only.
func (h *CreditHandler) UpdateAlertSettings(ctx context.Context, req *connect.Request[accountsv1.UpdateAlertSettingsRequest]) (*connect.Response[accountsv1.UpdateAlertSettingsResponse], error) {
	if _, err := normalizeID("billing_account_id", req.Msg.GetBillingAccountId()); err != nil {
		return nil, err
	}
	in := req.Msg.GetSettings()
	if in == nil {
		return nil, invalidArgument("settings is required")
	}
	if v := in.GetLowBalanceThresholdUsdMicros(); v < 0 || !billing.WholeCents(v) {
		return nil, invalidArgument("low_balance_threshold_usd_micros must be non-negative whole cents")
	}
	var st billing.Settings
	err := h.change(ctx, "update_alert_settings", req.Msg.GetBillingAccountId(), func(tx pgx.Tx, _ *billing.TxObservations, audit *auditLog, accountID, userID string, now time.Time) error {
		at, err := settingsChangeTime(ctx, tx, accountID, now)
		if err != nil {
			return err
		}
		if st, err = billing.UpdateAlert(ctx, tx, accountID, in, at); err != nil {
			return err
		}
		return h.recordAudit(ctx, tx, audit, at, auditEvent{
			BillingAccountID: accountID, Kind: AuditAlertSettingsUpdated, ActorUserID: userID,
			Details: map[string]string{"low_balance_threshold_usd_micros": strconv.FormatInt(in.GetLowBalanceThresholdUsdMicros(), 10)},
		})
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&accountsv1.UpdateAlertSettingsResponse{Settings: st.AlertProto()}), nil
}

// ListInvoices lists the completed Polar transactions, newest first. Owner
// and admin only, because invoices carry the payer's address.
func (h *CreditHandler) ListInvoices(ctx context.Context, req *connect.Request[accountsv1.ListInvoicesRequest]) (*connect.Response[accountsv1.ListInvoicesResponse], error) {
	const rpc = "ListInvoices"
	size, err := pageSize(req.Msg.GetPageSize())
	if err != nil {
		return nil, err
	}
	accountID, err := normalizeID("billing_account_id", req.Msg.GetBillingAccountId())
	if err != nil {
		return nil, err
	}
	tok, err := decodePageToken(req.Msg.GetPageToken(), rpc, accountID)
	if err != nil {
		return nil, err
	}
	var afterTime time.Time
	if tok.After != "" {
		if tok.After, err = normalizeID("page_token", tok.After); err != nil || tok.AfterTime == 0 {
			return nil, invalidArgument("page_token is not valid for this request")
		}
		afterTime = time.UnixMicro(tok.AfterTime).UTC()
	}
	if _, err := h.read(ctx, accountID, PermissionManage); err != nil {
		return nil, h.internal(ctx, "list_invoices", err)
	}
	invoices, err := billing.ListInvoices(ctx, h.db.Pool, accountID, afterTime, tok.After, size+1)
	if err != nil {
		return nil, h.internal(ctx, "list_invoices", err)
	}
	resp := &accountsv1.ListInvoicesResponse{}
	if len(invoices) > size {
		invoices = invoices[:size]
		last := invoices[size-1]
		resp.NextPageToken = encodePageToken(pageToken{RPC: rpc, Scope: accountID, After: last.ID, AfterTime: last.CreateTime.UnixMicro()})
	}
	for _, i := range invoices {
		resp.Invoices = append(resp.Invoices, i.Proto())
	}
	return connect.NewResponse(resp), nil
}

// providerTransactionID checks the ID of a purchase: a Polar order ID, which is
// a UUID.
func providerTransactionID(value string) (string, error) {
	id, err := uuid.Parse(value)
	if err != nil || id.String() != value {
		return "", invalidArgument("paddle_transaction_id must be a lowercase UUID")
	}
	return value, nil
}

// GetInvoiceUrl returns a short-lived link to the Polar invoice PDF of one
// transaction. Owner and admin only. The link is never logged.
func (h *CreditHandler) GetInvoiceUrl(ctx context.Context, req *connect.Request[accountsv1.GetInvoiceUrlRequest]) (*connect.Response[accountsv1.GetInvoiceUrlResponse], error) {
	accountID, err := normalizeID("billing_account_id", req.Msg.GetBillingAccountId())
	if err != nil {
		return nil, err
	}
	txnID, err := providerTransactionID(req.Msg.GetPaddleTransactionId())
	if err != nil {
		return nil, err
	}
	if _, err := h.read(ctx, accountID, PermissionManage); err != nil {
		return nil, h.internal(ctx, "get_invoice_url", err)
	}
	link, err := h.billing.InvoiceURL(ctx, h.db.Pool, accountID, txnID)
	if err != nil {
		return nil, h.internal(ctx, "get_invoice_url", err)
	}
	return connect.NewResponse(&accountsv1.GetInvoiceUrlResponse{InvoiceUrl: link}), nil
}
