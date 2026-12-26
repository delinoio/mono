// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/ownsand/validate"
	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/authz"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
)

// maxAccountsPageToken bounds the page token that ListLinkableBillingAccounts
// passes to Delino Accounts. The token is opaque to this server, so the bound
// only has to be finite and to cover every token that Delino Accounts can
// issue for a user that it accepts.
//
// Derivation: a Delino Accounts token is base64url(JSON of the RPC name, the
// scope, the sort key and the sort time). The scope is the user ID, which
// Delino Accounts accepts with up to 256 bytes of any valid UTF-8 except NUL.
// Go's JSON encoder writes the worst-case bytes (control characters and the
// characters <, > and &) as six-byte \u00XX escapes, so the scope takes up to
// 6*256 = 1536 bytes. The RPC name, the sort key (a UUID), the sort time and
// the JSON framing take about 150 bytes; 512 bytes cover them with margin.
// Base64 then turns every 3 bytes into 4 characters.
const (
	accountsUserIDBytes    = 256
	accountsTokenJSONBytes = accountsUserIDBytes*6 + 512
	maxAccountsPageToken   = (accountsTokenJSONBytes + 2) / 3 * 4 // 2732
)

// billingLinkDBTimeout bounds each completion or cleanup of a committed attempt.
const billingLinkDBTimeout = 15 * time.Second

// billingRestriction names the enforcement list of a gated RPC
// (docs/servers-ownsand-api-foundation.md#enforcement).
type billingRestriction int

const (
	// restrictWhenBlocked: rejected while the organization is BLOCKED or
	// SUSPENDED (CreateSandbox, ResumeSandbox, CreateSnapshot,
	// ExportSnapshot, CreateTemplate, CreateEnrollmentToken and Enroll).
	restrictWhenBlocked billingRestriction = iota + 1
	// restrictWhenSuspended: rejected only while the organization is
	// SUSPENDED (Exec, AttachExec, ReadFile, WriteFile, OpenSession and
	// AuthorizeRelay).
	restrictWhenSuspended
)

// checkBilling applies billing enforcement to a gated RPC of the
// organization. It reads only the status cache and runs after
// authentication and authorization and before any record changes. A
// rejected call fails with resource_exhausted and an ErrorDetail with the
// billing reason.
func (s *Service) checkBilling(ctx context.Context, q db.Querier, orgID string, r billingRestriction) error {
	if s.Billing == nil {
		return nil
	}
	st, phase, err := s.Billing.Enforced(ctx, q, orgID)
	if errors.Is(err, billing.ErrOrganizationNotFound) {
		return errNotFound("organization")
	}
	if err != nil {
		return s.internal(ctx, "load billing status", err)
	}
	if phase == billing.PhaseSuspended || (phase == billing.PhaseBlocked && r == restrictWhenBlocked) {
		reason := billing.ReasonOf(phase, st.Linked())
		s.Logger.InfoContext(ctx, "billing_rpc_rejected", slog.String("organization_id", orgID), slog.String("phase", billing.PhaseName(phase)),
			slog.String("reason", reason.String()))
		return errBilling(reason, st.Linked())
	}
	return nil
}

// billingMessage returns the message of a billing error. linked reports
// whether the organization has a billing account link: SUSPENDED covers both
// an organization without a link and one whose linked account did not pay, and
// only the message tells them apart.
func billingMessage(reason ownsandv1.BillingReason, linked bool) string {
	switch reason {
	case ownsandv1.BillingReason_BILLING_REASON_ACCOUNT_REQUIRED:
		return "billing account required: the organization has no linked billing account; the organization owner links one in the organization settings, and billing is managed at " + billing.AccountsWebURL
	case ownsandv1.BillingReason_BILLING_REASON_BLOCKED:
		return "billing blocked: the linked billing account has no active subscription or a balance of 0 or less; manage billing at " + billing.AccountsWebURL
	case ownsandv1.BillingReason_BILLING_REASON_SUSPENDED:
		if !linked {
			// The block can start before an unlink, so the message does not say
			// that the link was missing for all 3 days.
			return "billing suspended: the organization has no linked billing account and was blocked for 3 days, so running sandboxes are paused and the data path is blocked; the organization owner links one in the organization settings, and billing is managed at " + billing.AccountsWebURL
		}
		return "billing suspended: non-payment continued for 3 days, so running sandboxes are paused and the data path is blocked; manage billing at " + billing.AccountsWebURL
	}
	return "billing restriction; manage billing at " + billing.AccountsWebURL
}

// errBilling returns the resource_exhausted error of a call that billing
// enforcement rejected. Its ErrorDetail carries the billing reason and no
// retry delay: callers must not retry it.
func errBilling(reason ownsandv1.BillingReason, linked bool) error {
	msg := billingMessage(reason, linked)
	e := connect.NewError(connect.CodeResourceExhausted, errors.New(msg))
	if d, err := connect.NewErrorDetail(&ownsandv1.ErrorDetail{
		Code:          ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED,
		Message:       msg,
		BillingReason: reason,
	}); err == nil {
		e.AddDetail(d)
	}
	return e
}

// accountsError maps a failed Delino Accounts call. The codes in pass reach
// the caller unchanged; any other failure means that Delino Accounts cannot
// serve the call now, which is unavailable.
func (s *Service) accountsError(ctx context.Context, op string, err error, pass ...connect.Code) error {
	if errors.Is(err, context.Canceled) && ctx.Err() != nil {
		return connect.NewError(connect.CodeCanceled, errors.New("request canceled"))
	}
	code := connect.CodeOf(err)
	for _, c := range pass {
		if code == c {
			msg := err.Error()
			if ce := new(connect.Error); errors.As(err, &ce) {
				msg = ce.Message()
			}
			return connect.NewError(code, errors.New(msg))
		}
	}
	s.Logger.WarnContext(ctx, "billing_accounts_call_failed", slog.String("op", op), slog.String("code", code.String()), slog.String("error", err.Error()))
	return errUnavailable("Delino Accounts is unavailable; try again later")
}

// usageClient returns the Delino Accounts client or unavailable without
// one.
func (s *Service) usageClient() (accountsClient, error) {
	if s.Billing == nil || s.Billing.Client() == nil {
		return nil, errUnavailable("Delino Accounts is not configured")
	}
	return s.Billing.Client(), nil
}

// accountsClient is the part of the UsageService client that the billing
// RPCs use.
type accountsClient interface {
	LinkOrganization(context.Context, *connect.Request[accountsv1.LinkOrganizationRequest]) (*connect.Response[accountsv1.LinkOrganizationResponse], error)
	UnlinkOrganization(context.Context, *connect.Request[accountsv1.UnlinkOrganizationRequest]) (*connect.Response[accountsv1.UnlinkOrganizationResponse], error)
	ListManageableBillingAccounts(context.Context, *connect.Request[accountsv1.ListManageableBillingAccountsRequest]) (*connect.Response[accountsv1.ListManageableBillingAccountsResponse], error)
	GetOrganizationBilling(context.Context, *connect.Request[accountsv1.GetOrganizationBillingRequest]) (*connect.Response[accountsv1.GetOrganizationBillingResponse], error)
}

// BillingHandler serves BillingService. Its RPCs are never billed and never
// rejected by billing enforcement.
type BillingHandler struct{ *Service }

var _ ownsandv1connect.BillingServiceHandler = BillingHandler{}

func (h BillingHandler) statuses() (*billing.Statuses, error) {
	if h.Billing == nil {
		return nil, errUnavailable("billing is not configured")
	}
	return h.Billing, nil
}

func (h BillingHandler) GetBillingStatus(ctx context.Context, req *connect.Request[ownsandv1.GetBillingStatusRequest]) (*connect.Response[ownsandv1.GetBillingStatusResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	_, role, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionReadBillingStatus)
	if err != nil {
		return nil, err
	}
	statuses, err := h.statuses()
	if err != nil {
		return nil, err
	}
	st, _, err := statuses.Enforced(ctx, h.DB.Pool, orgID)
	if errors.Is(err, billing.ErrOrganizationNotFound) {
		return nil, errNotFound("organization")
	}
	if err != nil {
		return nil, h.internal(ctx, "get billing status", err)
	}
	out := &ownsandv1.GetBillingStatusResponse{Billing: st.Proto(h.now())}
	if role == ownsandv1.Role_ROLE_OWNER && st.Linked() {
		out.BillingAccountId = &st.BillingAccountID
	}
	return connect.NewResponse(out), nil
}

func (h BillingHandler) GetBillingUsage(ctx context.Context, req *connect.Request[ownsandv1.GetBillingUsageRequest]) (*connect.Response[ownsandv1.GetBillingUsageResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	if _, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionReadBillingUsage); err != nil {
		return nil, err
	}
	statuses, err := h.statuses()
	if err != nil {
		return nil, err
	}
	st, err := statuses.Load(ctx, h.DB.Pool, orgID)
	if errors.Is(err, billing.ErrOrganizationNotFound) {
		return nil, errNotFound("organization")
	}
	if err != nil {
		return nil, h.internal(ctx, "get billing usage", err)
	}
	if !st.Linked() {
		return nil, errPrecondition("the organization has no linked billing account")
	}
	client, err := h.usageClient()
	if err != nil {
		return nil, err
	}
	resp, err := client.GetOrganizationBilling(ctx, connect.NewRequest(&accountsv1.GetOrganizationBillingRequest{Service: billing.ServiceID, OrganizationId: orgID}))
	if connect.CodeOf(err) == connect.CodeNotFound {
		return nil, errPrecondition("the organization has no linked billing account")
	}
	if err != nil {
		return nil, h.accountsError(ctx, "GetOrganizationBilling", err)
	}
	m := resp.Msg
	monthStart := m.GetMonthStart()
	if monthStart == nil {
		now := h.now()
		monthStart = timestamppb.New(time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC))
	}
	out := &ownsandv1.GetBillingUsageResponse{
		BillingAccountId: m.GetBillingAccountId(), BillingAccountName: m.GetBillingAccountName(),
		BalanceUsdMicros: m.GetBalanceUsdMicros(), MonthStart: monthStart,
	}
	byMeter := map[accountsv1.Meter]*accountsv1.MeterUsage{}
	for _, u := range m.GetMeterUsages() {
		byMeter[u.GetMeter()] = u
	}
	for _, meter := range billing.Meters {
		u := byMeter[billing.AccountsMeter(meter)]
		out.MeterUsages = append(out.MeterUsages, &ownsandv1.BillingMeterUsage{Meter: meter, Quantity: u.GetQuantity(), AmountUsdMicros: u.GetAmountUsdMicros()})
	}
	return connect.NewResponse(out), nil
}

// billingRole maps a Delino Accounts billing account role.
func billingRole(r accountsv1.BillingAccountRole) ownsandv1.BillingAccountRole {
	switch r {
	case accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER:
		return ownsandv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER
	case accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_ADMIN:
		return ownsandv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_ADMIN
	case accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_VIEWER:
		return ownsandv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_VIEWER
	}
	return ownsandv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_UNSPECIFIED
}

func (h BillingHandler) ListLinkableBillingAccounts(ctx context.Context, req *connect.Request[ownsandv1.ListLinkableBillingAccountsRequest]) (*connect.Response[ownsandv1.ListLinkableBillingAccountsResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	p, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionManageBilling)
	if err != nil {
		return nil, err
	}
	size, err := validate.PageSize(req.Msg.GetPageSize())
	if err != nil {
		return nil, errInvalid(err)
	}
	if len(req.Msg.GetPageToken()) > maxAccountsPageToken {
		return nil, errInvalidf("invalid page_token")
	}
	client, err := h.usageClient()
	if err != nil {
		return nil, err
	}
	resp, err := client.ListManageableBillingAccounts(ctx, connect.NewRequest(&accountsv1.ListManageableBillingAccountsRequest{
		UserId: p.ID, PageSize: size, PageToken: req.Msg.GetPageToken(),
	}))
	if err != nil {
		return nil, h.accountsError(ctx, "ListManageableBillingAccounts", err, connect.CodeInvalidArgument)
	}
	out := &ownsandv1.ListLinkableBillingAccountsResponse{NextPageToken: resp.Msg.GetNextPageToken()}
	for _, a := range resp.Msg.GetBillingAccounts() {
		out.BillingAccounts = append(out.BillingAccounts, &ownsandv1.LinkableBillingAccount{
			BillingAccountId: a.GetBillingAccountId(), Name: a.GetName(), Role: billingRole(a.GetCallerRole()),
		})
	}
	return connect.NewResponse(out), nil
}

// authorizeBillingOwnerLocked authorizes LinkBillingAccount and
// UnlinkBillingAccount: an unlocked pre-check, then the organization row
// lock FOR NO KEY UPDATE and the authoritative owner check. The lock
// serializes the link RPCs with each other, with TransferOwnership and
// DeleteOrganization (FOR UPDATE) and with the pending unlinks, while the
// creates of the organization (FOR KEY SHARE) keep running.
func (s *Service) authorizeBillingOwnerLocked(ctx context.Context, tx pgx.Tx, orgID string) (auth.Principal, error) {
	if _, _, err := s.authorize(ctx, tx, orgID, authz.ActionManageBilling); err != nil {
		return auth.Principal{}, err
	}
	var locked int
	err := tx.QueryRow(ctx, "SELECT 1 FROM organizations WHERE organization_id = $1 FOR NO KEY UPDATE", orgID).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.Principal{}, errNotFound("organization")
	}
	if err != nil {
		return auth.Principal{}, err
	}
	p, _, err := s.authorize(ctx, tx, orgID, authz.ActionManageBilling)
	return p, err
}

// pendingUnlinkError maps a failure of Statuses.UnlinkPendingTx that a
// billing RPC returns to its caller: a link attempt that can still be
// running and an unlink that Delino Accounts did not take are unavailable.
func pendingUnlinkError(err error) error {
	switch {
	case errors.Is(err, billing.ErrLinkInProgress):
		return errUnavailable("a billing link attempt for the organization is in progress; try again shortly")
	case errors.Is(err, billing.ErrUnlinkFailed), errors.Is(err, billing.ErrReportingDisabled):
		return errUnavailable("Delino Accounts is unavailable; try again later")
	}
	return err
}

// linkAttempt is a LinkOrganization call that LinkBillingAccount makes after
// it committed the link attempt record.
type linkAttempt struct {
	id        string
	accountID string
	request   *accountsv1.LinkOrganizationRequest
	// deadline is the persisted call deadline of the attempt record.
	deadline time.Time
}

// definitiveLinkFailure reports whether a failed LinkOrganization call
// proves that Delino Accounts created no link: it rejected the request. Any
// other failure (a timeout, a lost response, an unavailable server) leaves
// the outcome unknown.
func definitiveLinkFailure(err error) bool {
	if !connect.IsWireError(err) {
		return false
	}
	switch connect.CodeOf(err) {
	case connect.CodePermissionDenied, connect.CodeNotFound, connect.CodeAlreadyExists, connect.CodeInvalidArgument:
		return true
	}
	return false
}

// lockOrganizationNoKey takes the organization row lock in the mode of the link
// RPCs and the pending unlinks (FOR NO KEY UPDATE), if the organization exists.
func lockOrganizationNoKey(ctx context.Context, tx pgx.Tx, orgID string) error {
	_, err := tx.Exec(ctx, "SELECT 1 FROM organizations WHERE organization_id = $1 FOR NO KEY UPDATE", orgID)
	return err
}

// LinkBillingAccount links the organization in two local transactions around
// the LinkOrganization call, so that the call never runs inside a
// transaction that can roll back after Delino Accounts accepted it. The
// first transaction authorizes the caller, validates the request, sends a
// pending unlink first and commits a link attempt record. The call runs
// without a local transaction. The second transaction takes the attempt over
// from the record and records the link. A failure with an unknown outcome
// leaves the record for the reconciliation. A repeated link of the account
// that the organization is linked to needs no record, because the local link
// is the durable trace.
func (h BillingHandler) LinkBillingAccount(ctx context.Context, req *connect.Request[ownsandv1.LinkBillingAccountRequest]) (*connect.Response[ownsandv1.LinkBillingAccountResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	var st billing.Status
	var change, unlinkChange billing.Change
	var accountName string
	var attempt *linkAttempt
	var unlinkFailure error
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		attempt = nil
		p, err := h.authorizeBillingOwnerLocked(ctx, tx, orgID)
		if err != nil {
			return err
		}
		accountID, err := normalizeID("billing_account_id", req.Msg.GetBillingAccountId())
		if err != nil {
			return err
		}
		client, err := h.usageClient()
		if err != nil {
			return err
		}
		var name string
		if err := tx.QueryRow(ctx, "SELECT name FROM organizations WHERE organization_id = $1", orgID).Scan(&name); err != nil {
			return err
		}
		cur, resolved, err := h.Billing.ResolveOwnerUnlinkTx(ctx, tx, orgID, "")
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound("organization")
		}
		if errors.Is(err, billing.ErrUnlinkFailed) {
			unlinkFailure = pendingUnlinkError(err)
			return nil // Commit the retry schedule before returning the error.
		}
		if err != nil {
			return pendingUnlinkError(err)
		}
		unlinkChange = resolved
		if cur.Linked() && cur.BillingAccountID != accountID {
			return errAlreadyExists("the organization is linked to another billing account; unlink it first")
		}
		// An unlink that an ownership transfer or a deletion left pending, or
		// an earlier link attempt with an unknown outcome, must reach
		// Delino Accounts first, or its retry would remove this link.
		now := h.now()
		if err := h.Billing.UnlinkPendingTx(ctx, tx, orgID, now); err != nil {
			if errors.Is(err, billing.ErrUnlinkFailed) {
				unlinkFailure = pendingUnlinkError(err)
				return nil // Commit the cleanup takeover and retry schedule.
			}
			return pendingUnlinkError(err)
		}
		call := &accountsv1.LinkOrganizationRequest{
			Service: billing.ServiceID, OrganizationId: orgID, BillingAccountId: accountID, UserId: p.ID, OrganizationName: name,
		}
		if cur.Linked() {
			resp, err := client.LinkOrganization(ctx, connect.NewRequest(call))
			if err != nil {
				// Only an explicit Accounts rejection reaches the caller. A
				// code that Connect infers from an HTTP error, such as a bare
				// gateway 403, is a failed call: unavailable and logged.
				if definitiveLinkFailure(err) {
					return h.accountsError(ctx, "LinkOrganization", err, connect.CodePermissionDenied, connect.CodeNotFound, connect.CodeAlreadyExists, connect.CodeInvalidArgument)
				}
				return h.accountsError(ctx, "LinkOrganization", err)
			}
			accountName = resp.Msg.GetBillingAccountName()
			st, change, err = billing.LinkTx(ctx, tx, orgID, accountID, resp.Msg.GetStatus(), h.now())
			return err
		}
		attempt = &linkAttempt{id: newID(), accountID: accountID, request: call}
		// Read the clock again: the pending-unlink cleanup above calls
		// Delino Accounts and can take a while, and the attempt deadline must
		// start after it so a successful cleanup leaves the normal call budget.
		attempt.deadline, err = billing.BeginLinkAttemptTx(ctx, tx, orgID, attempt.id, accountID, h.now())
		return err
	})
	if err == nil {
		err = unlinkFailure
		h.Billing.Committed(ctx, unlinkChange)
	}
	if err == nil && attempt != nil {
		st, change, accountName, err = h.finishLinkAttempt(ctx, orgID, attempt)
	}
	if err != nil {
		return nil, h.internal(ctx, "link billing account", err)
	}
	h.Billing.Committed(ctx, change)
	return connect.NewResponse(&ownsandv1.LinkBillingAccountResponse{Billing: st.Proto(h.now()), BillingAccountName: accountName}), nil
}

// finishLinkAttempt makes the LinkOrganization call of a committed link
// attempt and records its result. The call and the second transaction run on
// a context that outlives the request, so that a caller that gives up cannot
// leave the attempt half-finished.
func (h BillingHandler) finishLinkAttempt(ctx context.Context, orgID string, attempt *linkAttempt) (billing.Status, billing.Change, string, error) {
	client, err := h.usageClient()
	if err != nil {
		h.releaseLinkAttempt(ctx, orgID, attempt)
		return billing.Status{}, billing.Change{}, "", err
	}
	detached := context.WithoutCancel(ctx)
	// The dispatch window includes the ownership lookup, including its pool
	// wait. Sample the context clock first so conversion cannot extend it.
	lookupStarted := time.Now()
	dispatchCtx, cancelDispatch := context.WithDeadline(detached, lookupStarted.Add(billing.LinkCallBudget(attempt.deadline, h.now())))
	defer cancelDispatch()
	if dispatchCtx.Err() != nil {
		return billing.Status{}, billing.Change{}, "", h.expireLinkAttempt(ctx, orgID, attempt)
	}
	running, err := billing.LinkAttemptRunning(dispatchCtx, h.DB.Pool, orgID, attempt.id)
	if dispatchCtx.Err() != nil {
		return billing.Status{}, billing.Change{}, "", h.expireLinkAttempt(ctx, orgID, attempt)
	}
	if err != nil {
		h.releaseLinkAttempt(ctx, orgID, attempt)
		return billing.Status{}, billing.Change{}, "", err
	}
	if !running {
		h.Logger.WarnContext(ctx, "billing_link_attempt_superseded_before_dispatch", slog.String("organization_id", orgID), slog.String("billing_account_id", attempt.accountID),
			slog.String("link_attempt_id", attempt.id))
		return billing.Status{}, billing.Change{}, "", connect.NewError(connect.CodeAborted, errors.New("the billing link was interrupted by another change to the organization; try again"))
	}
	// The ownership read can also use up the window. Sample the context
	// clock first so converting the service-clock budget cannot extend it.
	admittedAt := time.Now()
	budget := billing.LinkCallBudget(attempt.deadline, h.now())
	callCtx, cancel := context.WithDeadline(dispatchCtx, admittedAt.Add(budget))
	if callCtx.Err() != nil {
		cancel()
		return billing.Status{}, billing.Change{}, "", h.expireLinkAttempt(ctx, orgID, attempt)
	}
	resp, cerr := client.LinkOrganization(callCtx, connect.NewRequest(attempt.request))
	cancel()
	if cerr != nil {
		if definitiveLinkFailure(cerr) {
			h.abandonLinkAttempt(ctx, orgID, attempt)
			return billing.Status{}, billing.Change{}, "", h.accountsError(ctx, "LinkOrganization", cerr, connect.CodePermissionDenied, connect.CodeNotFound, connect.CodeAlreadyExists, connect.CodeInvalidArgument)
		}
		// Accounts may still commit the link after the client gives up.
		// Keep the persisted deadline and worker schedule so cleanup waits.
		h.logUnconfirmedLinkAttempt(ctx, orgID, attempt)
		return billing.Status{}, billing.Change{}, "", h.accountsError(ctx, "LinkOrganization", cerr)
	}
	var st billing.Status
	var change billing.Change
	txCtx, cancelTx := context.WithTimeout(detached, billingLinkDBTimeout)
	defer cancelTx()
	err = h.DB.InTx(txCtx, func(tx pgx.Tx) error {
		if err := lockOrganizationNoKey(txCtx, tx, orgID); err != nil {
			return err
		}
		current, err := billing.CompleteLinkAttemptTx(txCtx, tx, orgID, attempt.id)
		if err != nil {
			return err
		}
		if !current {
			return errLinkSuperseded
		}
		st, change, err = billing.LinkTx(txCtx, tx, orgID, attempt.accountID, resp.Msg.GetStatus(), h.now())
		return err
	})
	if errors.Is(err, errLinkSuperseded) {
		// An unlink, a transfer, a deletion or a newer attempt took the attempt
		// over under the organization lock and owns the cleanup of the link
		// that the call may have created.
		h.Logger.WarnContext(ctx, "billing_link_attempt_superseded", slog.String("organization_id", orgID), slog.String("billing_account_id", attempt.accountID),
			slog.String("link_attempt_id", attempt.id))
		return billing.Status{}, billing.Change{}, "", connect.NewError(connect.CodeAborted, errors.New("the billing link was interrupted by another change to the organization; try again"))
	}
	if err != nil {
		// The record stays for the reconciliation.
		h.releaseLinkAttempt(ctx, orgID, attempt)
		return billing.Status{}, billing.Change{}, "", err
	}
	return st, change, resp.Msg.GetBillingAccountName(), nil
}

// errLinkSuperseded marks a link attempt that another operation took over.
var errLinkSuperseded = errors.New("billing: the link attempt was taken over")

func (h BillingHandler) expireLinkAttempt(ctx context.Context, orgID string, attempt *linkAttempt) error {
	h.Logger.WarnContext(ctx, "billing_link_attempt_expired_before_dispatch", slog.String("organization_id", orgID), slog.String("billing_account_id", attempt.accountID),
		slog.String("link_attempt_id", attempt.id), slog.Time("link_call_deadline", attempt.deadline))
	h.abandonLinkAttempt(ctx, orgID, attempt)
	return errUnavailable("the billing link took too long to start; try again")
}

// abandonLinkAttempt deletes the record of an attempt that did not start or
// that Delino Accounts rejected. If deletion fails, reconciliation can send
// a harmless unlink after the call deadline.
func (h BillingHandler) abandonLinkAttempt(ctx context.Context, orgID string, attempt *linkAttempt) {
	txCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), billingLinkDBTimeout)
	defer cancel()
	err := h.DB.InTx(txCtx, func(tx pgx.Tx) error {
		if err := lockOrganizationNoKey(txCtx, tx, orgID); err != nil {
			return err
		}
		return h.Billing.AbandonLinkAttempt(txCtx, tx, orgID, attempt.id)
	})
	if err != nil {
		h.Logger.WarnContext(ctx, "billing_link_attempt_abandon_failed", slog.String("organization_id", orgID), slog.String("link_attempt_id", attempt.id), slog.Any("error", err))
	}
}

// releaseLinkAttempt allows early reconciliation when dispatch did not start
// or Accounts confirmed the link but the local write failed.
func (h BillingHandler) releaseLinkAttempt(ctx context.Context, orgID string, attempt *linkAttempt) {
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), billingLinkDBTimeout)
	defer cancel()
	if err := h.Billing.ReleaseLinkAttempt(releaseCtx, orgID, attempt.id); err != nil {
		h.Logger.WarnContext(ctx, "billing_link_attempt_release_failed", slog.String("organization_id", orgID), slog.String("link_attempt_id", attempt.id), slog.Any("error", err))
		return
	}
	h.logUnconfirmedLinkAttempt(ctx, orgID, attempt)
}

func (h BillingHandler) logUnconfirmedLinkAttempt(ctx context.Context, orgID string, attempt *linkAttempt) {
	h.Logger.WarnContext(ctx, "billing_link_attempt_unconfirmed", slog.String("organization_id", orgID), slog.String("billing_account_id", attempt.accountID),
		slog.String("link_attempt_id", attempt.id))
}

func (h BillingHandler) UnlinkBillingAccount(ctx context.Context, req *connect.Request[ownsandv1.UnlinkBillingAccountRequest]) (*connect.Response[ownsandv1.UnlinkBillingAccountResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	var st billing.Status
	var change billing.Change
	var intentID string
	var unlinkFailure error
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		if _, err := h.authorizeBillingOwnerLocked(ctx, tx, orgID); err != nil {
			return err
		}
		if _, err := h.statuses(); err != nil {
			return err
		}
		cur, ok, err := billing.LoadStatus(ctx, tx, orgID, true)
		if err != nil {
			return err
		}
		if !ok {
			return errNotFound("organization")
		}
		if expected := req.Msg.ExpectedBillingAccountId; expected != nil && (!cur.Linked() || !strings.EqualFold(*expected, cur.BillingAccountID)) {
			return connect.NewError(connect.CodeFailedPrecondition, errors.New("the linked billing account changed; review the current account and confirm again"))
		}
		if !cur.Linked() {
			// No local link, but a link attempt with an unknown outcome, an
			// unlink that Delino Accounts has not confirmed, or a link that
			// left no local trace at all may have left a link there. The
			// absence of a local record is not proof that Delino Accounts has
			// no link, so the call is always sent (it is idempotent) and the
			// RPC fails when Delino Accounts cannot confirm it.
			if err := h.Billing.ConfirmUnlinkedTx(ctx, tx, orgID, h.now()); err != nil {
				if errors.Is(err, billing.ErrUnlinkFailed) {
					unlinkFailure = pendingUnlinkError(err)
					return nil // Commit the cleanup takeover and retry schedule.
				}
				return pendingUnlinkError(err)
			}
			st = cur
			return nil
		}
		client, err := h.usageClient()
		if err != nil {
			return err
		}
		intentID, err = h.Billing.PrepareOwnerUnlinkTx(ctx, tx, orgID, cur.BillingAccountID, newID())
		if err != nil || intentID != "" {
			return err
		}
		// The compatibility release still serves old-style unlinks until
		// every instance can finish a durable owner unlink.
		if _, err := client.UnlinkOrganization(ctx, connect.NewRequest(&accountsv1.UnlinkOrganizationRequest{Service: billing.ServiceID, OrganizationId: orgID})); err != nil {
			return h.accountsError(ctx, "UnlinkOrganization", err)
		}
		// Delino Accounts has no link now, so an older pending unlink has
		// nothing left to remove.
		if _, err := tx.Exec(ctx, "DELETE FROM billing_pending_unlinks WHERE organization_id = $1", orgID); err != nil {
			return err
		}
		st, _, change, err = billing.UnlinkTx(ctx, tx, orgID, billing.SourceUnlink, h.now())
		return err
	})
	if err == nil {
		err = unlinkFailure
		if intentID != "" {
			st, change, err = h.finishOwnerUnlink(ctx, orgID, intentID)
		}
	}
	if err != nil {
		return nil, h.internal(ctx, "unlink billing account", err)
	}
	h.Billing.Committed(ctx, change)
	return connect.NewResponse(&ownsandv1.UnlinkBillingAccountResponse{Billing: st.Proto(h.now())}), nil
}

// finishOwnerUnlink takes the organization lock again after the intent is
// durable. A worker or a concurrent owner operation may already have
// finished the intent. Resolve only the operation this request prepared.
func (h BillingHandler) finishOwnerUnlink(ctx context.Context, orgID, intentID string) (billing.Status, billing.Change, error) {
	var st billing.Status
	var change billing.Change
	var unlinkFailure error
	err := h.DB.InTx(ctx, func(tx pgx.Tx) error {
		if _, err := h.authorizeBillingOwnerLocked(ctx, tx, orgID); err != nil {
			return err
		}
		var err error
		st, change, err = h.Billing.ResolveOwnerUnlinkTx(ctx, tx, orgID, intentID)
		switch {
		case errors.Is(err, billing.ErrOwnerUnlinkSuperseded):
			return connect.NewError(connect.CodeAborted, errors.New("the billing link changed during the unlink; review the current account"))
		case errors.Is(err, billing.ErrUnlinkFailed):
			unlinkFailure = pendingUnlinkError(err)
			return nil // Commit the retry schedule before returning the error.
		default:
			return pendingUnlinkError(err)
		}
	})
	if err == nil {
		err = unlinkFailure
	}
	return st, change, err
}

// removeBillingLinkTx removes the billing link of the organization in the
// transaction of TransferOwnership or DeleteOrganization and records a
// pending unlink for Delino Accounts. An organization without a local link
// can still have a link attempt with an unknown outcome; its record becomes
// the pending unlink. An organization with neither a link nor an attempt
// record can still be linked on Delino Accounts without any local trace, so
// the pending unlink is recorded without a billing account; only when
// Delino Accounts is not configured, nothing is recorded, because no unlink
// could be sent and the organization was never linked. It returns the change
// and whether an unlink is pending; after the commit, finishBillingUnlink
// sends it.
func (s *Service) removeBillingLinkTx(ctx context.Context, tx pgx.Tx, orgID, source string) (billing.Change, bool, error) {
	if s.Billing == nil {
		return billing.Change{}, false, nil
	}
	now := s.now()
	_, former, change, err := billing.UnlinkTx(ctx, tx, orgID, source, now)
	if err != nil {
		return billing.Change{}, false, err
	}
	if former == "" {
		taken, err := billing.TakeOverLinkAttemptTx(ctx, tx, orgID, now)
		if err != nil || taken {
			return billing.Change{}, taken, err
		}
		if s.Billing.Client() == nil {
			return billing.Change{}, false, nil
		}
		if err := billing.AddPendingUnlinkTx(ctx, tx, orgID, "", now); err != nil {
			return billing.Change{}, false, err
		}
		return billing.Change{}, true, nil
	}
	if err := billing.AddPendingUnlinkTx(ctx, tx, orgID, former, now); err != nil {
		return billing.Change{}, false, err
	}
	return change, true, nil
}

// finishBillingUnlink logs a committed link removal and sends its pending
// unlink once; when Delino Accounts is unavailable, the lease holder
// retries it.
func (s *Service) finishBillingUnlink(ctx context.Context, orgID string, change billing.Change, pending bool) {
	if s.Billing == nil || !pending {
		return
	}
	s.Billing.Committed(ctx, change)
	if s.Billing.Client() == nil {
		s.Logger.WarnContext(ctx, "billing_unlink_pending", slog.String("organization_id", orgID), slog.String("detail", "Delino Accounts is not configured"))
		return
	}
	parent := s.BillingUnlinkContext
	if parent == nil {
		parent = context.Background()
	}
	timeout := s.Timing.PostCommitUnlinkTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	attempt, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	if err := s.Billing.UnlinkPending(attempt, orgID); err != nil {
		s.Logger.WarnContext(ctx, "billing_unlink_pending", slog.String("organization_id", orgID), slog.String("error", fmt.Sprint(err)))
	}
}
