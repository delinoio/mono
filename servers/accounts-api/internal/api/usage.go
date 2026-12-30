// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/servers/accounts-api/internal/auth"
	"github.com/delinoio/mono/servers/accounts-api/internal/billing"
	"github.com/delinoio/mono/servers/accounts-api/internal/db"
	"github.com/delinoio/mono/servers/accounts-api/internal/stableid"
)

// UsageHandler implements UsageService, the service API of the consuming
// Delino services. The authentication interceptor admits only
// machine-to-machine tokens with the scope `accounts:report-usage`; the
// handler checks that the client may use the named service.
type UsageHandler struct {
	*Service
}

var _ accountsv1connect.UsageServiceHandler = (*UsageHandler)(nil)

// Limits of the usage API (docs/protos-accounts-api-contract.md).
const (
	maxReportsPerRequest      = 500
	maxOrganizationIDBytes    = 128
	maxOrganizationNameBytes  = 200
	maxWindowEndAheadOfServer = time.Minute
)

// usageClient returns the machine-to-machine client of the call and checks
// that it may use service. A client may use only the services that
// USAGE_SERVICE_CLIENTS maps it to.
func (s *Service) usageClient(ctx context.Context, services ...accountsv1.ServiceId) (string, error) {
	caller, ok := auth.CallerFrom(ctx)
	if !ok || caller.Kind != auth.TokenKindMachineToMachine || caller.Token.ClientID == "" {
		return "", connect.NewError(connect.CodeUnauthenticated, errors.New("missing access token"))
	}
	allowed := s.usageClients[caller.Token.ClientID]
	if len(allowed) == 0 {
		s.logger.LogAttrs(ctx, slog.LevelWarn, "usage_client_not_mapped", slog.String("client_id", caller.Token.ClientID))
		return "", permissionDenied("the client may not use the usage API")
	}
	for _, svc := range services {
		if !slices.Contains(allowed, svc) {
			s.logger.LogAttrs(ctx, slog.LevelWarn, "usage_client_service_denied",
				slog.String("client_id", caller.Token.ClientID), slog.String("service", svc.String()))
			return "", permissionDenied("the client may not use the service " + svc.String())
		}
	}
	return caller.Token.ClientID, nil
}

// serviceField checks a required ServiceId and returns its stable
// identifier.
func serviceField(field string, s accountsv1.ServiceId) (string, error) {
	key, ok := billing.ServiceKey(s)
	if !ok {
		return "", invalidArgument(field + " must be a known service")
	}
	return key, nil
}

// organizationIDField applies the organization ID rule: 1 to 128 bytes of
// printable ASCII.
func organizationIDField(field, value string) (string, error) {
	if value == "" || len(value) > maxOrganizationIDBytes {
		return "", invalidArgument(field + " must have 1 to 128 bytes")
	}
	for i := 0; i < len(value); i++ {
		if c := value[i]; c < 0x20 || c > 0x7e {
			return "", invalidArgument(field + " must be printable ASCII")
		}
	}
	return value, nil
}

// organizationNameField applies the organization name rule: at most 200
// bytes of UTF-8 without control characters; it may be empty.
func organizationNameField(value string) (string, error) {
	if len(value) > maxOrganizationNameBytes || !utf8.ValidString(value) {
		return "", invalidArgument("organization_name must have at most 200 bytes of UTF-8")
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return "", invalidArgument("organization_name must not contain control characters")
		}
	}
	return value, nil
}

// validateReport checks one usage report and returns it with stable
// identifiers.
func validateReport(r *accountsv1.UsageReport, now time.Time) (billing.UsageReport, error) {
	if r == nil {
		return billing.UsageReport{}, errors.New("is missing")
	}
	service, ok := billing.ServiceKey(r.GetService())
	if !ok {
		return billing.UsageReport{}, errors.New("service must be a known service")
	}
	if _, err := organizationIDField("organization_id", r.GetOrganizationId()); err != nil {
		return billing.UsageReport{}, errors.New("organization_id must have 1 to 128 bytes of printable ASCII")
	}
	meter, meterService, ok := billing.MeterKey(r.GetMeter())
	if !ok {
		return billing.UsageReport{}, errors.New("meter must be a known meter")
	}
	if meterService != r.GetService() {
		return billing.UsageReport{}, errors.New("meter must belong to the service")
	}
	ws := r.GetWindowStart()
	if ws == nil {
		return billing.UsageReport{}, errors.New("window_start is required")
	}
	if ws.CheckValid() != nil {
		return billing.UsageReport{}, errors.New("window_start must be a valid timestamp")
	}
	if ws.GetNanos() != 0 || ws.GetSeconds()%int64(billing.WindowLength/time.Second) != 0 {
		return billing.UsageReport{}, errors.New("window_start must be aligned to 5 minutes")
	}
	start := ws.AsTime().UTC()
	if start.Add(billing.WindowLength).After(now.Add(maxWindowEndAheadOfServer)) {
		return billing.UsageReport{}, errors.New("the window must not end more than 1 minute after the server time")
	}
	if r.GetQuantity() < 0 {
		return billing.UsageReport{}, errors.New("quantity must not be negative")
	}
	if r.GetAmountUsdMicros() < 0 {
		return billing.UsageReport{}, errors.New("amount_usd_micros must not be negative")
	}
	return billing.UsageReport{
		Service: service, OrganizationID: r.GetOrganizationId(), Meter: meter, WindowStart: start,
		Quantity: r.GetQuantity(), Amount: r.GetAmountUsdMicros(),
	}, nil
}

// rejectedReport returns the `failed_precondition` error of a report whose
// deduction would take the balance below the minimum, with a
// UsageReportRejection detail that names the report index.
func (h *UsageHandler) rejectedReport(ctx context.Context, index int, r billing.UsageReport, cause error) *connect.Error {
	h.logger.LogAttrs(ctx, slog.LevelWarn, "billing_usage_report_rejected",
		slog.Int("report_index", index),
		slog.String("service", r.Service),
		slog.String("organization_id", r.OrganizationID),
		slog.String("meter", r.Meter),
		slog.Time("window_start", r.WindowStart),
		slog.Int64("quantity", r.Quantity),
		slog.Int64("amount_usd_micros", r.Amount),
		slog.String("reason", accountsv1.UsageReportRejectionReason_USAGE_REPORT_REJECTION_REASON_BALANCE_BELOW_MINIMUM.String()),
		slog.Any("error", cause))
	err := connect.NewError(connect.CodeFailedPrecondition,
		fmt.Errorf("reports[%d]: the balance of the billing account would fall below the minimum balance", index))
	if detail, derr := connect.NewErrorDetail(&accountsv1.UsageReportRejection{
		Reason:      accountsv1.UsageReportRejectionReason_USAGE_REPORT_REJECTION_REASON_BALANCE_BELOW_MINIMUM,
		ReportIndex: int32(index),
	}); derr == nil {
		err.AddDetail(detail)
	}
	return err
}

// ReportUsage validates every report before it applies any, then applies
// them in request order, each in its own transaction, so a retry of a
// request that failed half-way is safe.
func (h *UsageHandler) ReportUsage(ctx context.Context, req *connect.Request[accountsv1.ReportUsageRequest]) (*connect.Response[accountsv1.ReportUsageResponse], error) {
	in := req.Msg.GetReports()
	if len(in) == 0 || len(in) > maxReportsPerRequest {
		return nil, invalidArgument("reports must hold 1 to 500 reports")
	}
	now := h.timestamp()
	reports := make([]billing.UsageReport, len(in))
	var services []accountsv1.ServiceId
	for i, r := range in {
		report, err := validateReport(r, now)
		if err != nil {
			return nil, invalidArgument(fmt.Sprintf("reports[%d]: %v", i, err))
		}
		reports[i] = report
		if !slices.Contains(services, r.GetService()) {
			services = append(services, r.GetService())
		}
	}
	if _, err := h.usageClient(ctx, services...); err != nil {
		return nil, err
	}
	resp := &accountsv1.ReportUsageResponse{Results: make([]*accountsv1.UsageReportResult, len(in))}
	named := map[string][]string{}
	// attributed holds the billing accounts that the reports of each service
	// were charged to. A sweep limited to them records the due suspensions
	// of the replay and logs the billing_suspend_due summary.
	attributed := map[string][]string{}
	for i, r := range reports {
		res, err := h.billing.ReportUsage(ctx, r)
		if errors.Is(err, billing.ErrBalanceBelowMinimum) {
			return nil, h.rejectedReport(ctx, i, r, err)
		}
		if err != nil {
			return nil, h.internal(ctx, "report_usage", err)
		}
		resp.Results[i] = &accountsv1.UsageReportResult{
			Service:          in[i].GetService(),
			OrganizationId:   r.OrganizationID,
			Meter:            in[i].GetMeter(),
			WindowStart:      timestamppb.New(r.WindowStart),
			Duplicate:        res.Duplicate,
			Unattributed:     res.Unattributed,
			BillingAccountId: res.BillingAccountID,
			LedgerEntryId:    res.LedgerEntryID,
		}
		if !slices.Contains(named[r.Service], r.OrganizationID) {
			named[r.Service] = append(named[r.Service], r.OrganizationID)
		}
		// An unattributed report has no billing account. An empty filter
		// would select every account, so it must not reach the sweep.
		if res.BillingAccountID != "" && !slices.Contains(attributed[r.Service], res.BillingAccountID) {
			attributed[r.Service] = append(attributed[r.Service], res.BillingAccountID)
		}
	}
	keys := make([]string, 0, len(named))
	for service := range named {
		keys = append(keys, service)
	}
	slices.Sort(keys)
	for _, service := range keys {
		// Record the due suspensions of the reported billing accounts through
		// the sweep, so a replay that recomputes an overdue link logs the
		// billing_suspend_due summary. CurrentStatuses then finds nothing due
		// for these accounts and reads the persisted statuses.
		if accounts := attributed[service]; len(accounts) > 0 {
			if err := h.billing.SuspendDue(ctx, billing.SuspendFilter{Service: service, BillingAccountIDs: accounts}); err != nil {
				return nil, h.internal(ctx, "report_usage", err)
			}
		}
		statuses, err := h.billing.CurrentStatuses(ctx, service, named[service])
		if err != nil {
			return nil, h.internal(ctx, "report_usage", err)
		}
		for _, st := range statuses {
			resp.Statuses = append(resp.Statuses, st.Proto())
		}
	}
	return connect.NewResponse(resp), nil
}

// ListBillingStatusChanges returns the current statuses of the service's
// linked organizations whose sequence is greater than the cursor.
func (h *UsageHandler) ListBillingStatusChanges(ctx context.Context, req *connect.Request[accountsv1.ListBillingStatusChangesRequest]) (*connect.Response[accountsv1.ListBillingStatusChangesResponse], error) {
	service, err := serviceField("service", req.Msg.GetService())
	if err != nil {
		return nil, err
	}
	after := req.Msg.GetAfterSequence()
	if after < 0 {
		return nil, invalidArgument("after_sequence must not be negative")
	}
	size, err := pageSize(req.Msg.GetPageSize())
	if err != nil {
		return nil, err
	}
	if _, err := h.usageClient(ctx, req.Msg.GetService()); err != nil {
		return nil, err
	}
	statuses, err := h.billing.ListStatusChanges(ctx, service, after, size)
	if err != nil {
		return nil, h.internal(ctx, "list_billing_status_changes", err)
	}
	resp := &accountsv1.ListBillingStatusChangesResponse{NextSequence: after}
	for _, st := range statuses {
		resp.Statuses = append(resp.Statuses, st.Proto())
		resp.NextSequence = st.Sequence
	}
	return connect.NewResponse(resp), nil
}

// LinkOrganization links an organization of the service to a billing
// account for a user who is owner or admin of it.
func (h *UsageHandler) LinkOrganization(ctx context.Context, req *connect.Request[accountsv1.LinkOrganizationRequest]) (*connect.Response[accountsv1.LinkOrganizationResponse], error) {
	m := req.Msg
	service, err := serviceField("service", m.GetService())
	if err != nil {
		return nil, err
	}
	if slices.Contains(sharedServices, service) {
		return nil, permissionDenied("use product billing in Accounts")
	}
	orgID, err := organizationIDField("organization_id", m.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	accountID, err := normalizeID("billing_account_id", m.GetBillingAccountId())
	if err != nil {
		return nil, err
	}
	userID, err := userIDField(m.GetUserId())
	if err != nil {
		return nil, err
	}
	name, err := organizationNameField(m.GetOrganizationName())
	if err != nil {
		return nil, err
	}
	if _, err := h.usageClient(ctx, m.GetService()); err != nil {
		return nil, err
	}
	var account billingAccount
	var status billing.OrganizationStatus
	var created bool
	var dueSuspension bool
	audit := &auditLog{}
	err = h.billing.InObservedTx(ctx, func(tx pgx.Tx, observations *billing.TxObservations) error {
		account, err = loadAccess(ctx, tx, accountID, userID, lockAccount)
		if err != nil {
			return err
		}
		if err := require(account, PermissionManage); err != nil {
			return err
		}
		var linkTime time.Time
		created, linkTime, err = h.link(ctx, tx, audit, service, orgID, accountID, userID, name)
		if err != nil {
			return err
		}
		// The status of a new link, or a suspension of an existing link
		// that became due, is recorded before the response reads it. A
		// non-payment that starts with a new link starts at its link time.
		syncTime := h.timestamp()
		if created {
			syncTime = linkTime
		}
		if err := h.billing.SyncStatusesAt(ctx, tx, observations, accountID, syncTime); err != nil {
			return err
		}
		st, ok, err := billing.CurrentStatus(ctx, tx, service, orgID)
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("the new link has no status")
		}
		status = st
		dueSuspension = observations.HasDueSuspension()
		return nil
	})
	if err != nil {
		return nil, h.internal(ctx, "link_organization", err)
	}
	if created {
		h.logger.LogAttrs(ctx, slog.LevelInfo, "billing_organization_linked",
			slog.String("billing_account_id", accountID), slog.String("service", service),
			slog.String("organization_id", orgID), slog.String("actor_user_id", userID))
	}
	if dueSuspension {
		// LinkOrganization recomputes the full billing account in one
		// transaction. Emit its summary only after InObservedTx has committed.
		h.logger.LogAttrs(ctx, slog.LevelInfo, "billing_suspend_due",
			slog.String("service", ""),
			slog.Int("filtered_accounts", 1),
			slog.Int("accounts", 1),
			slog.Int("batches", 1),
			slog.Bool("complete", true))
	}
	h.flushAudit(ctx, audit)
	return connect.NewResponse(&accountsv1.LinkOrganizationResponse{Status: status.Proto(), BillingAccountName: account.Name}), nil
}

// link creates the link of the organization to the billing account, which
// tx holds locked, or changes the name of an existing link to it. A link to
// another billing account is already_exists. The bool reports whether link
// inserted a new row; then the time is the link time of that row.
func (h *Service) link(ctx context.Context, tx pgx.Tx, audit *auditLog, service, orgID, accountID, userID, name string) (bool, time.Time, error) {
	var linkID, linkedAccount, oldName string
	err := tx.QueryRow(ctx, `SELECT organization_link_id::text, billing_account_id::text, organization_name
		FROM organization_links WHERE service = $1 AND organization_id = $2 AND unlink_time IS NULL FOR UPDATE`,
		service, orgID).Scan(&linkID, &linkedAccount, &oldName)
	switch {
	case err == nil && linkedAccount != accountID:
		return false, time.Time{}, alreadyExists("the organization is linked to another billing account")
	case err == nil:
		if oldName == name {
			return false, time.Time{}, nil
		}
		now := h.timestamp()
		if _, err := tx.Exec(ctx, `UPDATE organization_links SET organization_name = $2 WHERE organization_link_id = $1`,
			linkID, name); err != nil {
			return false, time.Time{}, err
		}
		return false, time.Time{}, h.recordAudit(ctx, tx, audit, now, auditEvent{
			BillingAccountID: accountID, Kind: AuditOrganizationLinkRenamed, ActorUserID: userID,
			Details: map[string]string{"service": service, "organization_id": orgID, "old_name": auditName(oldName), "new_name": auditName(name)},
		})
	case !errors.Is(err, pgx.ErrNoRows):
		return false, time.Time{}, err
	}
	if linkID, err = newID(); err != nil {
		return false, time.Time{}, err
	}
	// The billing account lock is held; take the organization lock after it
	// (see billing.LockOrganization) so an unattributed report of the
	// organization either commits before this link is inserted or finds it.
	if err := billing.LockOrganization(ctx, tx, service, orgID); err != nil {
		return false, time.Time{}, err
	}
	// Read the clock for the new link after it holds both locks. The locks
	// order this transaction after a report that committed as unattributed
	// while it waited. The locks do not order the clock against that report's
	// window end, which may be up to maxWindowEndAheadOfServer after the server
	// time. The link time can therefore still be before the window end, and
	// the stored unattributed result stands (a retry replays it and charges
	// nothing to this link). A link whose time is at or after the window end
	// (link_time < window end is false) does not overlap the half-open
	// window. The audit event of the link uses the same time.
	now := h.timestamp()
	if _, err := tx.Exec(ctx, `INSERT INTO organization_links (organization_link_id, service, organization_id,
			billing_account_id, organization_name, link_time) VALUES ($1, $2, $3, $4, $5, $6)`,
		linkID, service, orgID, accountID, name, now); err != nil {
		if db.IsUniqueViolation(err) {
			// A concurrent link of the organization to another billing
			// account committed first; links to this billing account
			// serialize on its lock.
			return false, time.Time{}, alreadyExists("the organization is linked to another billing account")
		}
		return false, time.Time{}, err
	}
	return true, now, h.recordAudit(ctx, tx, audit, now, auditEvent{
		BillingAccountID: accountID, Kind: AuditOrganizationLinked, ActorUserID: userID,
		Details: map[string]string{"service": service, "organization_id": orgID, "organization_name": auditName(name)},
	})
}

// UnlinkOrganization removes the current link of an organization. An
// organization without a link succeeds and changes nothing.
func (h *UsageHandler) UnlinkOrganization(ctx context.Context, req *connect.Request[accountsv1.UnlinkOrganizationRequest]) (*connect.Response[accountsv1.UnlinkOrganizationResponse], error) {
	service, err := serviceField("service", req.Msg.GetService())
	if err != nil {
		return nil, err
	}
	if slices.Contains(sharedServices, service) {
		return nil, permissionDenied("use product billing in Accounts")
	}
	orgID, err := organizationIDField("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	clientID, err := h.usageClient(ctx, req.Msg.GetService())
	if err != nil {
		return nil, err
	}
	current, ok, err := billing.CurrentStatus(ctx, h.db.Pool, service, orgID)
	if err != nil {
		return nil, h.internal(ctx, "unlink_organization", err)
	}
	if !ok {
		return connect.NewResponse(&accountsv1.UnlinkOrganizationResponse{}), nil
	}
	var removed bool
	audit := &auditLog{}
	err = h.db.InTx(ctx, func(tx pgx.Tx) error {
		// The billing account lock comes first, as for every change of a
		// billing account; the link row is locked after it.
		if err := billing.LockAccount(ctx, tx, current.BillingAccountID); err != nil {
			return err
		}
		// Read the clock only now: the wait for the lock can span the start
		// of a usage window, and a time from before the wait would end the
		// link before a window that began while the unlink was waiting, which
		// would then not be attributed to the account. Like a new link, the
		// unlink takes its time (and the time of its audit event) after it
		// holds the lock.
		now := h.timestamp()
		// The stored unlink time is floored at the link time, so a clock that
		// reads earlier than the link time still ends the link at the link
		// time. Read the effective time back and use it for the audit event,
		// so the event and the link row carry the same time.
		var unlinkedAt time.Time
		err := tx.QueryRow(ctx, `UPDATE organization_links SET unlink_time = GREATEST($2, link_time)
			WHERE organization_link_id = $1 AND unlink_time IS NULL
			RETURNING unlink_time`, current.LinkID, now).Scan(&unlinkedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		removed = true
		// The calling service names no user; the actor is its
		// machine-to-machine application.
		return h.recordAudit(ctx, tx, audit, unlinkedAt, auditEvent{
			BillingAccountID: current.BillingAccountID, Kind: AuditOrganizationUnlinked, ActorUserID: clientID,
			Details: map[string]string{"service": service, "organization_id": orgID, "actor_kind": "machine_to_machine"},
		})
	})
	if err != nil {
		return nil, h.internal(ctx, "unlink_organization", err)
	}
	if removed {
		h.logger.LogAttrs(ctx, slog.LevelInfo, "billing_organization_unlinked",
			slog.String("billing_account_id", current.BillingAccountID), slog.String("service", service),
			slog.String("organization_id", orgID), slog.String("client_id", clientID))
	}
	h.flushAudit(ctx, audit)
	return connect.NewResponse(&accountsv1.UnlinkOrganizationResponse{}), nil
}

// ListManageableBillingAccounts lists the billing accounts in which the user
// is owner or admin, by creation time and then billing account ID.
func (h *UsageHandler) ListManageableBillingAccounts(ctx context.Context, req *connect.Request[accountsv1.ListManageableBillingAccountsRequest]) (*connect.Response[accountsv1.ListManageableBillingAccountsResponse], error) {
	const rpc = "ListManageableBillingAccounts"
	userID, err := userIDField(req.Msg.GetUserId())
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
	if _, err := h.usageClient(ctx); err != nil {
		return nil, err
	}
	const manageableAccounts = `SELECT a.billing_account_id::text, a.name, a.create_time, a.balance_usd_micros, m.role
		FROM billing_account_members m
		JOIN billing_accounts a ON a.billing_account_id = m.billing_account_id
		WHERE m.user_id = $1 AND m.role IN ('owner', 'admin') AND a.delete_time IS NULL`
	const timeOrder = ` ORDER BY a.create_time, a.billing_account_id LIMIT $2`
	legacy := tok.After != "" && tok.AfterTime == 0
	var rows pgx.Rows
	switch {
	case tok.After == "":
		rows, err = h.db.Pool.Query(ctx, manageableAccounts+timeOrder, userID, size+1)
	case legacy:
		// An ID-only token resumes the order used by the previous release.
		rows, err = h.db.Pool.Query(ctx, manageableAccounts+`
			AND a.billing_account_id > $3 ORDER BY a.billing_account_id LIMIT $2`, userID, size+1, tok.After)
	default:
		rows, err = h.db.Pool.Query(ctx, manageableAccounts+`
			AND (a.create_time, a.billing_account_id) > ($3, $4::uuid)`+timeOrder,
			userID, size+1, time.UnixMicro(tok.AfterTime).UTC(), tok.After)
	}
	if err != nil {
		return nil, h.internal(ctx, "list_manageable_billing_accounts", err)
	}
	accounts, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (billingAccount, error) {
		var a billingAccount
		var role string
		err := row.Scan(&a.ID, &a.Name, &a.CreateTime, &a.Balance, &role)
		a.CallerRole = Role(role)
		return a, err
	})
	if err != nil {
		return nil, h.internal(ctx, "list_manageable_billing_accounts", err)
	}
	resp := &accountsv1.ListManageableBillingAccountsResponse{}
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

// GetOrganizationBilling reads the billing account, balance, status and
// current-month usage of a linked organization.
func (h *UsageHandler) GetOrganizationBilling(ctx context.Context, req *connect.Request[accountsv1.GetOrganizationBillingRequest]) (*connect.Response[accountsv1.GetOrganizationBillingResponse], error) {
	service, err := serviceField("service", req.Msg.GetService())
	if err != nil {
		return nil, err
	}
	orgID, err := organizationIDField("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	if _, err := h.usageClient(ctx, req.Msg.GetService()); err != nil {
		return nil, err
	}
	snapshot, ok, err := h.billing.ReadOrganizationBilling(ctx, service, orgID)
	if err != nil {
		return nil, h.internal(ctx, "get_organization_billing", err)
	}
	if !ok {
		return nil, notFound("the organization has no link")
	}
	resp := &accountsv1.GetOrganizationBillingResponse{
		BillingAccountId:   snapshot.Status.BillingAccountID,
		BillingAccountName: snapshot.AccountName,
		BalanceUsdMicros:   snapshot.Balance,
		Status:             snapshot.Status.Proto(),
		MonthStart:         timestamppb.New(snapshot.MonthStart),
	}
	for _, meter := range billing.ServiceMeters(req.Msg.GetService()) {
		key, _, _ := billing.MeterKey(meter)
		u := snapshot.Usage[key]
		resp.MeterUsages = append(resp.MeterUsages, &accountsv1.MeterUsage{Meter: meter, Quantity: u.Quantity, AmountUsdMicros: u.Amount})
	}
	return connect.NewResponse(resp), nil
}

// BillingUsageHandler implements BillingUsageService for the members of a
// billing account.
type BillingUsageHandler struct {
	*Service
}

var _ accountsv1connect.BillingUsageServiceHandler = (*BillingUsageHandler)(nil)

// member checks the caller's membership in the billing account; every
// member may read usage.
func (h *BillingUsageHandler) member(ctx context.Context, accountID string) error {
	userID, err := callerUserID(ctx)
	if err != nil {
		return err
	}
	return requireMember(ctx, h.db.Pool, accountID, userID)
}

// requireMember loads the caller's access to the billing account through q
// and checks that the role may read usage.
func requireMember(ctx context.Context, q db.Querier, accountID, userID string) error {
	account, err := loadAccess(ctx, q, accountID, userID, lockNone)
	if err != nil {
		return err
	}
	return require(account, PermissionRead)
}

// ListLinkedOrganizations lists the organizations that are linked to the
// billing account now, in link order. The membership and deletion check that
// authorizes the returned page and the page itself come from one read-only
// Repeatable Read snapshot, as for GetBalance: a request that overlaps the
// removal of the caller or the deletion of the billing account gets either
// the whole earlier state or not_found. An earlier membership check, before
// any status refresh, keeps a non-member from causing writes.
func (h *BillingUsageHandler) ListLinkedOrganizations(ctx context.Context, req *connect.Request[accountsv1.ListLinkedOrganizationsRequest]) (*connect.Response[accountsv1.ListLinkedOrganizationsResponse], error) {
	const rpc = "ListLinkedOrganizations"
	userID, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	accountID, err := normalizeID("billing_account_id", req.Msg.GetBillingAccountId())
	if err != nil {
		return nil, err
	}
	size, err := pageSize(req.Msg.GetPageSize())
	if err != nil {
		return nil, err
	}
	tok, err := decodePageToken(req.Msg.GetPageToken(), rpc, accountID)
	if err != nil {
		return nil, err
	}
	afterTime := time.Time{}
	afterID := "00000000-0000-0000-0000-000000000000"
	if tok.After != "" {
		if afterID, err = normalizeID("page_token", tok.After); err != nil || tok.AfterTime == 0 {
			return nil, invalidArgument("page_token is not valid for this request")
		}
		afterTime = time.UnixMicro(tok.AfterTime).UTC()
	}
	if err := h.member(ctx, accountID); err != nil {
		return nil, h.internal(ctx, "list_linked_organizations", err)
	}
	statuses, err := h.billing.LinkedOrganizations(ctx, accountID, afterTime, afterID, tok.After != "", size+1,
		func(ctx context.Context, tx pgx.Tx) error { return requireMember(ctx, tx, accountID, userID) })
	if err != nil {
		return nil, h.internal(ctx, "list_linked_organizations", err)
	}
	resp := &accountsv1.ListLinkedOrganizationsResponse{}
	if len(statuses) > size {
		statuses = statuses[:size]
		last := statuses[size-1]
		resp.NextPageToken = encodePageToken(pageToken{RPC: rpc, Scope: accountID, After: last.LinkID, AfterTime: last.LinkTime.UnixMicro()})
	}
	for _, st := range statuses {
		service, _ := stableid.ServiceFromKey(st.Service)
		resp.LinkedOrganizations = append(resp.LinkedOrganizations, &accountsv1.LinkedOrganization{
			Service:          service,
			OrganizationId:   st.OrganizationID,
			OrganizationName: st.OrganizationName,
			OrganizationSlug: st.OrganizationSlug,
			LinkTime:         timestamppb.New(st.LinkTime),
			Status:           st.Proto(),
		})
	}
	return connect.NewResponse(resp), nil
}

// Calendar limits of ListUsageSummary.
const (
	minSummaryYear = 2000
	maxSummaryYear = 9999
)

// summaryKeySeparator separates the service and organization ID from the
// meter. Only a malformed stored meter can contain it.
const summaryKeySeparator = "\n"

// ListUsageSummary summarizes the usage charged to the billing account in
// one UTC calendar month by service, organization and meter.
func (h *BillingUsageHandler) ListUsageSummary(ctx context.Context, req *connect.Request[accountsv1.ListUsageSummaryRequest]) (*connect.Response[accountsv1.ListUsageSummaryResponse], error) {
	const rpc = "ListUsageSummary"
	const invalidPosition = "page_token is not valid for this request"
	if _, err := callerUserID(ctx); err != nil {
		return nil, err
	}
	accountID, err := normalizeID("billing_account_id", req.Msg.GetBillingAccountId())
	if err != nil {
		return nil, err
	}
	year, month := req.Msg.GetYear(), req.Msg.GetMonth()
	if year < minSummaryYear || year > maxSummaryYear {
		return nil, invalidArgument("year must be 2000 to 9999")
	}
	if month < 1 || month > 12 {
		return nil, invalidArgument("month must be 1 to 12")
	}
	size, err := pageSize(req.Msg.GetPageSize())
	if err != nil {
		return nil, err
	}
	// The token is bound to the billing account and the month.
	scope := fmt.Sprintf("%s/%04d-%02d", accountID, year, month)
	tok, err := decodePageToken(req.Msg.GetPageToken(), rpc, scope)
	if err != nil {
		return nil, err
	}
	var after *billing.SummaryKey
	var checkStoredMeter bool
	if tok.After != "" {
		parts := strings.SplitN(tok.After, summaryKeySeparator, 3)
		if len(parts) != 3 {
			return nil, invalidArgument(invalidPosition)
		}
		service, ok := stableid.ServiceFromKey(parts[0])
		if !ok {
			return nil, invalidArgument(invalidPosition)
		}
		if _, err := organizationIDField("organization_id", parts[1]); err != nil {
			return nil, invalidArgument(invalidPosition)
		}
		meter, known := billing.MeterFromKey(parts[2])
		if known {
			if _, meterService, _ := billing.MeterKey(meter); meterService != service {
				return nil, invalidArgument(invalidPosition)
			}
		}
		checkStoredMeter = !known
		after = &billing.SummaryKey{Service: parts[0], OrganizationID: parts[1], Meter: parts[2]}
	}
	if err := h.member(ctx, accountID); err != nil {
		return nil, h.internal(ctx, "list_usage_summary", err)
	}
	from := time.Date(int(year), time.Month(month), 1, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 1, 0)
	if checkStoredMeter {
		// A legacy row can supply a noncanonical meter in an issued token.
		// Confirm the exact position within the authorized account and month.
		found, err := billing.HasUsageSummaryPosition(ctx, h.db.Pool, accountID, from, to, *after)
		if err != nil {
			return nil, h.internal(ctx, "list_usage_summary", err)
		}
		if !found {
			return nil, invalidArgument(invalidPosition)
		}
	}
	// A month after the current one by the business clock has no rows, even if
	// an instance with a later clock already stored usage for it. The check
	// follows the token checks, so token validation does not depend on it.
	if from.After(billing.MonthStart(h.now())) {
		return connect.NewResponse(&accountsv1.ListUsageSummaryResponse{}), nil
	}
	rows, total, err := billing.UsageSummary(ctx, h.db.Pool, accountID, from, to, after, size+1)
	if err != nil {
		return nil, h.internal(ctx, "list_usage_summary", err)
	}
	resp := &accountsv1.ListUsageSummaryResponse{TotalAmountUsdMicros: total}
	if len(rows) > size {
		rows = rows[:size]
		last := rows[size-1]
		resp.NextPageToken = encodePageToken(pageToken{RPC: rpc, Scope: scope,
			After: strings.Join([]string{last.Service, last.OrganizationID, last.Meter}, summaryKeySeparator)})
	}
	for _, r := range rows {
		service, _ := stableid.ServiceFromKey(r.Service)
		meter, _ := billing.MeterFromKey(r.Meter)
		resp.Rows = append(resp.Rows, &accountsv1.UsageSummaryRow{
			Service: service, OrganizationId: r.OrganizationID, Meter: meter, Quantity: r.Quantity, AmountUsdMicros: r.Amount,
		})
	}
	return connect.NewResponse(resp), nil
}
