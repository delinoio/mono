// SPDX-License-Identifier: FSL-1.1-ALv2

// Package accountstest is an in-memory fake of the delino-accounts API for
// the control plane tests: a Logto token endpoint for the client credentials
// grant and the UsageService with billing accounts, organization links,
// billing statuses with a change sequence and usage reports. It follows the
// rules of docs/protos-delino-accounts-api-contract.md that the control
// plane depends on; it is not a second implementation of accounts-api.
package accountstest

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/ownsand/validate"
	"github.com/delinoio/mono/go/uuidv7"
	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/accounts"
)

// Credentials of the fake machine-to-machine application.
const (
	ClientID     = "fake-ownsand-m2m"
	ClientSecret = "fake-ownsand-m2m-secret"
	accessToken  = "fake-m2m-access-token"
)

// Method names for Fail and Calls.
const (
	MethodReportUsage                   = "ReportUsage"
	MethodListBillingStatusChanges      = "ListBillingStatusChanges"
	MethodLinkOrganization              = "LinkOrganization"
	MethodUnlinkOrganization            = "UnlinkOrganization"
	MethodListManageableBillingAccounts = "ListManageableBillingAccounts"
	MethodGetOrganizationBilling        = "GetOrganizationBilling"
)

type account struct {
	id, name     string
	createTime   time.Time
	members      map[string]accountsv1.BillingAccountRole
	balance      int64
	status       accountsv1.BillingStatus
	reason       accountsv1.BillingStatusReason
	blockedSince time.Time
}

type link struct {
	account    string
	name       string
	since      time.Time
	unlinkedAt *time.Time
	status     *accountsv1.OrganizationBillingStatus
}

func (l *link) suspensionDue(now time.Time) bool {
	deadline := l.status.GetSuspendTime()
	return l.status.GetStatus() == accountsv1.BillingStatus_BILLING_STATUS_BLOCKED &&
		deadline != nil && !now.Before(deadline.AsTime())
}

// usageKey identifies the usage of one organization and meter in one UTC
// calendar month. The accounts API counts a report in the month in which its
// window starts, so the month is part of the key.
type usageKey struct {
	org   string
	meter accountsv1.Meter
	month time.Time // first instant of the UTC month of the window start
}

const usageReportWindow = 5 * time.Minute

type usageReportKey struct {
	service     accountsv1.ServiceId
	org         string
	meter       accountsv1.Meter
	windowStart time.Time
}

type usageAttribution struct {
	billingAccountID string
	ledgerEntryID    string
	unattributed     bool
}

// utcMonth returns the first instant of the UTC calendar month of t.
func utcMonth(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// Server is a running fake delino-accounts API.
type Server struct {
	// URL is the API origin and TokenEndpoint the Logto token endpoint.
	URL           string
	TokenEndpoint string

	srv *httptest.Server
	now func() time.Time

	mu       sync.Mutex
	seq      int64
	accounts map[string]*account
	links    map[string]*link
	// Current links are also in the history. Unlink closes the interval in place.
	linkHistory map[string][]*link
	usage       map[usageKey][2]int64
	reported    map[usageReportKey]usageAttribution
	failures    map[string]error
	// replyFailures fail a call after it took effect: a lost response.
	replyFailures map[string]error
	// gatewayRefusals holds the methods that a gateway in front of the API
	// refuses before the handler runs.
	gatewayRefusals map[string]bool
	gates           map[string]*Gate
	linkReplyGate   *Gate
	calls           map[string]int
	// pageTokens holds the page token of the last ListManageableBillingAccounts
	// call as the fake received it.
	pageTokens map[string]string
}

// Gate holds calls of one method until Release.
type Gate struct {
	method string
	// Entered receives one value when a held call reaches the gate and can
	// notify before release. Calls that observe release skip notification.
	Entered chan struct{}
	release chan struct{}
	once    sync.Once

	// Tests can set notificationBufferFull before starting calls to observe
	// that a call passed the release check and found no space in Entered.
	notificationBufferFull chan<- struct{}
}

// Release lets the held calls, and every later call, continue.
func (g *Gate) Release() { g.once.Do(func() { close(g.release) }) }

func (g *Gate) wait() {
	if g == nil {
		return
	}
	select {
	case <-g.release:
		return
	default:
	}
	if g.notificationBufferFull != nil && len(g.Entered) == cap(g.Entered) {
		select {
		case g.notificationBufferFull <- struct{}{}:
		default:
		}
	}
	select {
	case <-g.release:
	case g.Entered <- struct{}{}:
		<-g.release
	}
}

// New starts a fake. now is its clock; nil selects time.Now.
func New(t testing.TB, now func() time.Time) *Server {
	t.Helper()
	if now == nil {
		now = time.Now
	}
	f := &Server{now: now, accounts: map[string]*account{}, links: map[string]*link{}, usage: map[usageKey][2]int64{},
		linkHistory: map[string][]*link{},
		reported:    map[usageReportKey]usageAttribution{}, failures: map[string]error{}, replyFailures: map[string]error{}, gatewayRefusals: map[string]bool{}, gates: map[string]*Gate{}, calls: map[string]int{}, pageTokens: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /oidc/token", f.token)
	prefix, h := accountsv1connect.NewUsageServiceHandler(handler{f}, connect.WithInterceptors(authCheck{}))
	mux.Handle(prefix, f.gateway(h))
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	f.URL = f.srv.URL
	f.TokenEndpoint = f.srv.URL + "/oidc/token"
	return f
}

// Client returns a UsageService client that authenticates like the control
// plane: with a client credentials token from the fake token endpoint.
func (f *Server) Client() accountsv1connect.UsageServiceClient {
	tokens := accounts.NewTokenSource(accounts.TokenConfig{Endpoint: f.TokenEndpoint, ClientID: ClientID, ClientSecret: ClientSecret, HTTPClient: f.srv.Client()})
	return accounts.NewUsageClient(f.srv.Client(), f.URL, tokens)
}

// Env returns the control plane environment variables that point usage
// reporting and billing at the fake.
func (f *Server) Env() []string {
	return []string{
		"ACCOUNTS_API_ORIGIN=" + f.URL,
		"LOGTO_TOKEN_ENDPOINT=" + f.TokenEndpoint,
		"ACCOUNTS_M2M_CLIENT_ID=" + ClientID,
		"ACCOUNTS_M2M_CLIENT_SECRET=" + ClientSecret,
	}
}

func (f *Server) token(w http.ResponseWriter, r *http.Request) {
	id, secret, ok := r.BasicAuth()
	if !ok || id != ClientID || secret != ClientSecret {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid_client"}`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": accessToken, "token_type": "Bearer", "expires_in": 3600})
}

// authCheck rejects requests without the fake access token.
type authCheck struct{}

func (authCheck) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		if req.Header().Get("Authorization") != "Bearer "+accessToken {
			return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("missing machine-to-machine token"))
		}
		return next(ctx, req)
	}
}

func (authCheck) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (authCheck) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

// AddAccount adds a billing account in good standing (ALLOWED) with the
// given member roles and a balance of $10. The fake copies members, so later
// edits to the caller's map do not change the account and one map can seed
// several accounts.
func (f *Server) AddAccount(id, name string, members map[string]accountsv1.BillingAccountRole) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.accounts[id] = &account{id: id, name: name, createTime: f.now().Truncate(time.Microsecond), members: maps.Clone(members), balance: 10_000_000,
		status: accountsv1.BillingStatus_BILLING_STATUS_ALLOWED, reason: accountsv1.BillingStatusReason_BILLING_STATUS_REASON_NONE}
}

// SetAccountStatus changes the status of a billing account and of every
// organization that is linked to it, each with a new sequence. blockedSince
// is the start of the non-payment of the account; it is ignored for
// ALLOWED.
func (f *Server) SetAccountStatus(id string, status accountsv1.BillingStatus, blockedSince time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.setAccountStatusLocked(f.accounts[id], status, blockedSince)
}

func (f *Server) setAccountStatusLocked(a *account, status accountsv1.BillingStatus, blockedSince time.Time) {
	a.status, a.blockedSince = status, blockedSince
	a.reason = accountsv1.BillingStatusReason_BILLING_STATUS_REASON_NONE
	if status != accountsv1.BillingStatus_BILLING_STATUS_ALLOWED {
		a.reason = accountsv1.BillingStatusReason_BILLING_STATUS_REASON_NON_POSITIVE_BALANCE
	}
	orgs := make([]string, 0, len(f.links))
	for org, l := range f.links {
		if l.account == a.id {
			orgs = append(orgs, org)
		}
	}
	sort.Strings(orgs)
	for _, org := range orgs {
		f.refreshLocked(org)
	}
}

// refreshLocked recomputes the status of a linked organization with a new
// sequence.
func (f *Server) refreshLocked(org string) {
	l := f.links[org]
	a := f.accounts[l.account]
	f.seq++
	st := &accountsv1.OrganizationBillingStatus{Service: accountsv1.ServiceId_SERVICE_ID_OWNSAND, OrganizationId: org, BillingAccountId: a.id,
		Status: a.status, Reason: a.reason, Sequence: f.seq, LastAllowedSequence: l.status.GetLastAllowedSequence()}
	previous := l.status.GetStatus()
	if a.status == accountsv1.BillingStatus_BILLING_STATUS_ALLOWED &&
		(previous == accountsv1.BillingStatus_BILLING_STATUS_BLOCKED || previous == accountsv1.BillingStatus_BILLING_STATUS_SUSPENDED) {
		st.LastAllowedSequence = st.Sequence
	}
	if a.status != accountsv1.BillingStatus_BILLING_STATUS_ALLOWED {
		start := a.blockedSince
		if l.since.After(start) {
			start = l.since
		}
		st.BlockedSince = timestamppb.New(start)
		st.SuspendTime = timestamppb.New(start.Add(72 * time.Hour))
	}
	l.status = st
}

// suspendDueLinksLocked updates due links of a, or of every account if a is nil.
func (f *Server) suspendDueLinksLocked(a *account, now time.Time) {
	var orgs []string
	for org, l := range f.links {
		if (a == nil || l.account == a.id) && l.suspensionDue(now) {
			orgs = append(orgs, org)
		}
	}
	slices.Sort(orgs)
	for _, org := range orgs {
		f.seq++
		status := f.links[org].status
		status.Status = accountsv1.BillingStatus_BILLING_STATUS_SUSPENDED
		status.Sequence = f.seq
	}
}

// Fail makes every later call of method fail with err; nil clears it.
func (f *Server) Fail(method string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		delete(f.failures, method)
		return
	}
	f.failures[method] = err
}

// FailReply makes every later call of method take effect and then fail with
// err, like a response that got lost; nil clears it. It applies to
// LinkOrganization and UnlinkOrganization.
func (f *Server) FailReply(method string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		delete(f.replyFailures, method)
		return
	}
	f.replyFailures[method] = err
}

// RefuseAtGateway makes every later call of method fail like a call that an
// HTTP gateway in front of the API refuses: a bare HTTP 403 response before
// the handler runs, with no RPC status in the headers or the body. The call
// has no effect and Calls does not count it. refuse false clears it.
func (f *Server) RefuseAtGateway(method string, refuse bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !refuse {
		delete(f.gatewayRefusals, method)
		return
	}
	f.gatewayRefusals[method] = true
}

// gateway answers the calls that RefuseAtGateway selected and passes every
// other request to next.
func (f *Server) gateway(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		refused := f.gatewayRefusals[path.Base(r.URL.Path)]
		f.mu.Unlock()
		if refused {
			http.Error(w, "forbidden by the gateway", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Hold makes every later call of method wait before it takes effect until
// the returned gate is released.
func (f *Server) Hold(method string) *Gate {
	g := &Gate{method: method, Entered: make(chan struct{}, 16), release: make(chan struct{})}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gates[method] = g
	return g
}

// HoldLinkReply holds successful LinkOrganization responses after the link
// takes effect and the response status is captured.
func (f *Server) HoldLinkReply() *Gate {
	g := &Gate{method: MethodLinkOrganization, Entered: make(chan struct{}, 16), release: make(chan struct{})}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.linkReplyGate = g
	return g
}

// Calls returns the number of calls of method, failed calls included.
func (f *Server) Calls(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[method]
}

// LastPageToken returns the page token that the last call of method received,
// byte for byte, or an empty string when the call had none.
func (f *Server) LastPageToken(method string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pageTokens[method]
}

// Link returns the billing account that the organization is linked to and
// the organization name that the last LinkOrganization sent.
func (f *Server) Link(org string) (accountID, orgName string, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.links[org]
	if !ok {
		return "", "", false
	}
	return l.account, l.name, true
}

// Status returns the current status of a linked organization.
func (f *Server) Status(org string) *accountsv1.OrganizationBillingStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	if l, ok := f.links[org]; ok {
		return proto.Clone(l.status).(*accountsv1.OrganizationBillingStatus)
	}
	return nil
}

// begin counts a call and returns the configured failure.
func (f *Server) begin(method string) error {
	f.mu.Lock()
	f.calls[method]++
	err := f.failures[method]
	g := f.gates[method]
	f.mu.Unlock()
	g.wait()
	return err
}

type handler struct{ f *Server }

// usageLinkLocked returns the latest nonempty link that overlaps the usage window.
func (f *Server) usageLinkLocked(org string, windowStart time.Time) *link {
	windowEnd := windowStart.Add(usageReportWindow)
	var latest *link
	for _, l := range f.linkHistory[org] {
		if !l.since.Before(windowEnd) {
			continue
		}
		if l.unlinkedAt != nil && (!l.unlinkedAt.After(windowStart) || !l.unlinkedAt.After(l.since)) {
			continue
		}
		if latest == nil || !l.since.Before(latest.since) {
			latest = l
		}
	}
	return latest
}

// addMonthlyUsage caps the sum at the largest int64, as the Accounts API does.
func addMonthlyUsage(total, increment int64) int64 {
	if increment > 0 && total > math.MaxInt64-increment {
		return math.MaxInt64
	}
	return total + increment
}

func validateUsageReport(r *accountsv1.UsageReport, now time.Time) error {
	if r == nil {
		return errors.New("is missing")
	}
	service := r.GetService()
	if _, known := accountsv1.ServiceId_name[int32(service)]; !known || service == accountsv1.ServiceId_SERVICE_ID_UNSPECIFIED {
		return errors.New("service must be a known service")
	}
	org := r.GetOrganizationId()
	if len(org) < 1 || len(org) > 128 {
		return errors.New("organization_id must have 1 to 128 bytes of printable ASCII")
	}
	for i := range len(org) {
		if org[i] < 0x20 || org[i] > 0x7e {
			return errors.New("organization_id must have 1 to 128 bytes of printable ASCII")
		}
	}
	switch r.GetMeter() {
	case accountsv1.Meter_METER_OWNSAND_RELAY_EGRESS, accountsv1.Meter_METER_OWNSAND_R2_STORAGE,
		accountsv1.Meter_METER_OWNSAND_CLASS_A_RPC, accountsv1.Meter_METER_OWNSAND_CLASS_B_RPC:
		if service != accountsv1.ServiceId_SERVICE_ID_OWNSAND {
			return errors.New("meter must belong to the service")
		}
	default:
		return errors.New("meter must be a known meter")
	}
	window := r.GetWindowStart()
	if window == nil {
		return errors.New("window_start is required")
	}
	if window.CheckValid() != nil {
		return errors.New("window_start must be a valid timestamp")
	}
	if window.GetNanos() != 0 || window.GetSeconds()%int64(usageReportWindow/time.Second) != 0 {
		return errors.New("window_start must be aligned to 5 minutes")
	}
	if window.AsTime().Add(usageReportWindow).After(now.Add(time.Minute)) {
		return errors.New("the window must not end more than 1 minute after the server time")
	}
	if r.GetQuantity() < 0 {
		return errors.New("quantity must not be negative")
	}
	if r.GetAmountUsdMicros() < 0 {
		return errors.New("amount_usd_micros must not be negative")
	}
	return nil
}

func (h handler) ReportUsage(_ context.Context, req *connect.Request[accountsv1.ReportUsageRequest]) (*connect.Response[accountsv1.ReportUsageResponse], error) {
	f := h.f
	if err := f.begin(MethodReportUsage); err != nil {
		return nil, err
	}
	reports := req.Msg.GetReports()
	if len(reports) == 0 || len(reports) > 500 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("reports must hold 1 to 500 reports"))
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now().UTC()
	for i, r := range reports {
		if err := validateUsageReport(r, now); err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("reports[%d]: %w", i, err))
		}
	}
	resp := &accountsv1.ReportUsageResponse{}
	named := map[string]bool{}
	for index, r := range reports {
		org := r.GetOrganizationId()
		windowStart := r.GetWindowStart().AsTime()
		key := usageReportKey{service: r.GetService(), org: org, meter: r.GetMeter(), windowStart: windowStart}
		attribution, duplicate := f.reported[key]
		if !duplicate {
			amount := r.GetAmountUsdMicros()
			if l := f.usageLinkLocked(org, windowStart); l != nil {
				attribution.billingAccountID = l.account
				a := f.accounts[l.account]
				previousBalance := a.balance
				if previousBalance < math.MinInt64+amount {
					// Like accounts-api: reports before this one stay applied.
					rejected := connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("reports[%d]: the balance would fall below the minimum balance", index))
					if detail, derr := connect.NewErrorDetail(&accountsv1.UsageReportRejection{
						Reason:      accountsv1.UsageReportRejectionReason_USAGE_REPORT_REJECTION_REASON_BALANCE_BELOW_MINIMUM,
						ReportIndex: int32(index),
					}); derr == nil {
						rejected.AddDetail(detail)
					}
					return nil, rejected
				}
				ledgerEntryID, err := uuidv7.NewString()
				if err != nil {
					return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("generate usage ledger entry ID: %w", err))
				}
				attribution.ledgerEntryID = ledgerEntryID
				a.balance -= amount
				if a.status == accountsv1.BillingStatus_BILLING_STATUS_ALLOWED && previousBalance > 0 && a.balance <= 0 {
					f.setAccountStatusLocked(a, accountsv1.BillingStatus_BILLING_STATUS_BLOCKED, now)
				}
			} else {
				attribution.unattributed = true
			}
			k := usageKey{org: org, meter: key.meter, month: utcMonth(windowStart)}
			u := f.usage[k]
			f.usage[k] = [2]int64{
				addMonthlyUsage(u[0], r.GetQuantity()),
				addMonthlyUsage(u[1], amount),
			}
			f.reported[key] = attribution
		}
		resp.Results = append(resp.Results, &accountsv1.UsageReportResult{
			Service: key.service, OrganizationId: org, Meter: key.meter, WindowStart: r.GetWindowStart(),
			Duplicate: duplicate, BillingAccountId: attribution.billingAccountID, Unattributed: attribution.unattributed,
			LedgerEntryId: attribution.ledgerEntryID,
		})
		named[org] = true
	}
	orgs := make([]string, 0, len(named))
	for org := range named {
		orgs = append(orgs, org)
	}
	sort.Strings(orgs)
	for _, org := range orgs {
		if l, ok := f.links[org]; ok {
			if l.suspensionDue(now) {
				f.suspendDueLinksLocked(f.accounts[l.account], now)
			}
			resp.Statuses = append(resp.Statuses, proto.Clone(l.status).(*accountsv1.OrganizationBillingStatus))
		}
	}
	return connect.NewResponse(resp), nil
}

// validateService is the service check that the handlers of accounts-api run
// before they read or change billing state. The fixture serves the Ownsand
// service only, so a missing, unknown or other service gets the same
// invalid_argument error as an unknown service gets from accounts-api.
func validateService(s accountsv1.ServiceId) error {
	if s != accountsv1.ServiceId_SERVICE_ID_OWNSAND {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("service must be a known service"))
	}
	return nil
}

func (h handler) ListBillingStatusChanges(_ context.Context, req *connect.Request[accountsv1.ListBillingStatusChangesRequest]) (*connect.Response[accountsv1.ListBillingStatusChangesResponse], error) {
	f := h.f
	if err := f.begin(MethodListBillingStatusChanges); err != nil {
		return nil, err
	}
	if err := validateService(req.Msg.GetService()); err != nil {
		return nil, err
	}
	if req.Msg.GetAfterSequence() < 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("negative after_sequence"))
	}
	size := int(req.Msg.GetPageSize())
	if size < 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("page_size must not be negative"))
	}
	if size == 0 {
		size = 50
	}
	size = min(size, 200)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.suspendDueLinksLocked(nil, f.now())
	var out []*accountsv1.OrganizationBillingStatus
	for _, l := range f.links {
		if l.status.GetSequence() > req.Msg.GetAfterSequence() {
			out = append(out, proto.Clone(l.status).(*accountsv1.OrganizationBillingStatus))
		}
	}
	slices.SortFunc(out, func(a, b *accountsv1.OrganizationBillingStatus) int { return int(a.GetSequence() - b.GetSequence()) })
	if len(out) > size {
		out = out[:size]
	}
	next := req.Msg.GetAfterSequence()
	if n := len(out); n > 0 {
		next = out[n-1].GetSequence()
	}
	return connect.NewResponse(&accountsv1.ListBillingStatusChangesResponse{Statuses: out, NextSequence: next}), nil
}

func (h handler) LinkOrganization(_ context.Context, req *connect.Request[accountsv1.LinkOrganizationRequest]) (*connect.Response[accountsv1.LinkOrganizationResponse], error) {
	f := h.f
	if err := f.begin(MethodLinkOrganization); err != nil {
		return nil, err
	}
	if err := validateService(req.Msg.GetService()); err != nil {
		return nil, err
	}
	resp, gate, err := f.linkOrganization(req.Msg)
	if err != nil {
		return nil, err
	}
	gate.wait()
	return connect.NewResponse(resp), nil
}

func (f *Server) linkOrganization(m *accountsv1.LinkOrganizationRequest) (*accountsv1.LinkOrganizationResponse, *Gate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.accounts[m.GetBillingAccountId()]
	if !ok {
		return nil, nil, connect.NewError(connect.CodeNotFound, errors.New("billing account not found"))
	}
	role, member := a.members[m.GetUserId()]
	if !member {
		return nil, nil, connect.NewError(connect.CodeNotFound, errors.New("billing account not found"))
	}
	if role != accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER && role != accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_ADMIN {
		return nil, nil, connect.NewError(connect.CodePermissionDenied, errors.New("the user must be owner or admin of the billing account"))
	}
	now := f.now().UTC()
	org := m.GetOrganizationId()
	if l, ok := f.links[org]; ok {
		if l.account != a.id {
			return nil, nil, connect.NewError(connect.CodeAlreadyExists, errors.New("the organization is linked to another billing account"))
		}
		l.name = m.GetOrganizationName()
	} else {
		l := &link{account: a.id, name: m.GetOrganizationName(), since: now.Truncate(time.Microsecond)}
		f.links[org] = l
		f.linkHistory[org] = append(f.linkHistory[org], l)
		f.refreshLocked(org)
	}
	f.suspendDueLinksLocked(a, now)
	if err := f.replyFailures[MethodLinkOrganization]; err != nil {
		return nil, nil, err
	}
	return &accountsv1.LinkOrganizationResponse{Status: proto.Clone(f.links[org].status).(*accountsv1.OrganizationBillingStatus),
		BillingAccountName: a.name}, f.linkReplyGate, nil
}

func (h handler) UnlinkOrganization(_ context.Context, req *connect.Request[accountsv1.UnlinkOrganizationRequest]) (*connect.Response[accountsv1.UnlinkOrganizationResponse], error) {
	f := h.f
	if err := f.begin(MethodUnlinkOrganization); err != nil {
		return nil, err
	}
	if err := validateService(req.Msg.GetService()); err != nil {
		return nil, err
	}
	f.mu.Lock()
	org := req.Msg.GetOrganizationId()
	if l, ok := f.links[org]; ok {
		unlinkedAt := f.now().UTC().Truncate(time.Microsecond)
		l.unlinkedAt = &unlinkedAt
		delete(f.links, org)
	}
	err := f.replyFailures[MethodUnlinkOrganization]
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&accountsv1.UnlinkOrganizationResponse{}), nil
}

// manageablePageToken binds the last returned account's sort position to the
// RPC and user. An ID-only token retains the previous fixture's ID order.
type manageablePageToken struct {
	RPC       string `json:"rpc"`
	Scope     string `json:"scope"`
	After     string `json:"after"`
	AfterTime *int64 `json:"after_time,omitempty"` // Unix microseconds
}

// errInvalidPageToken is the error of accounts-api for a page token that is
// malformed or does not belong to the request.
func errInvalidPageToken() error {
	return connect.NewError(connect.CodeInvalidArgument, errors.New("page_token is not valid for this request"))
}

func encodeManageablePageToken(token manageablePageToken) string {
	raw, _ := json.Marshal(token)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeManageablePageToken(userID, token string) (manageablePageToken, error) {
	if token == "" {
		return manageablePageToken{}, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	var t manageablePageToken
	if err != nil || json.Unmarshal(raw, &t) != nil || t.RPC != MethodListManageableBillingAccounts || t.Scope != userID || t.After == "" {
		return manageablePageToken{}, errInvalidPageToken()
	}
	return t, nil
}

func (h handler) ListManageableBillingAccounts(_ context.Context, req *connect.Request[accountsv1.ListManageableBillingAccountsRequest]) (*connect.Response[accountsv1.ListManageableBillingAccountsResponse], error) {
	f := h.f
	if err := f.begin(MethodListManageableBillingAccounts); err != nil {
		return nil, err
	}
	pageSize, err := validate.PageSize(req.Msg.GetPageSize())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("page_size must not be negative"))
	}
	size := int(pageSize)
	userID := req.Msg.GetUserId()
	f.mu.Lock()
	f.pageTokens[MethodListManageableBillingAccounts] = req.Msg.GetPageToken()
	f.mu.Unlock()
	token, err := decodeManageablePageToken(userID, req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	legacy := token.After != "" && token.AfterTime == nil
	f.mu.Lock()
	defer f.mu.Unlock()

	var manageable []*account
	for _, a := range f.accounts {
		role := a.members[userID]
		if role != accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER && role != accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_ADMIN {
			continue
		}
		if token.After != "" {
			position := cmp.Compare(a.id, token.After)
			if token.AfterTime != nil {
				position = cmp.Or(cmp.Compare(a.createTime.UnixMicro(), *token.AfterTime), position)
			}
			if position <= 0 {
				continue
			}
		}
		manageable = append(manageable, a)
	}
	slices.SortFunc(manageable, func(a, b *account) int {
		if legacy {
			return cmp.Compare(a.id, b.id)
		}
		return cmp.Or(a.createTime.Compare(b.createTime), cmp.Compare(a.id, b.id))
	})

	response := &accountsv1.ListManageableBillingAccountsResponse{}
	if len(manageable) > size {
		manageable = manageable[:size]
		last := manageable[size-1]
		next := manageablePageToken{RPC: MethodListManageableBillingAccounts, Scope: userID, After: last.id}
		if !legacy {
			afterTime := last.createTime.UnixMicro()
			next.AfterTime = &afterTime
		}
		response.NextPageToken = encodeManageablePageToken(next)
	}
	for _, a := range manageable {
		response.BillingAccounts = append(response.BillingAccounts, &accountsv1.BillingAccount{
			BillingAccountId: a.id,
			Name:             a.name,
			CallerRole:       a.members[userID],
			CreateTime:       timestamppb.New(a.createTime),
		})
	}
	return connect.NewResponse(response), nil
}

func (h handler) GetOrganizationBilling(_ context.Context, req *connect.Request[accountsv1.GetOrganizationBillingRequest]) (*connect.Response[accountsv1.GetOrganizationBillingResponse], error) {
	f := h.f
	if err := f.begin(MethodGetOrganizationBilling); err != nil {
		return nil, err
	}
	if err := validateService(req.Msg.GetService()); err != nil {
		return nil, err
	}
	org := req.Msg.GetOrganizationId()
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.links[org]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("the organization has no link"))
	}
	a := f.accounts[l.account]
	now := f.now()
	if l.suspensionDue(now) {
		f.suspendDueLinksLocked(a, now)
	}
	month := utcMonth(now)
	resp := &accountsv1.GetOrganizationBillingResponse{BillingAccountId: a.id, BillingAccountName: a.name, BalanceUsdMicros: a.balance,
		Status: proto.Clone(l.status).(*accountsv1.OrganizationBillingStatus), MonthStart: timestamppb.New(month)}
	for _, m := range []accountsv1.Meter{accountsv1.Meter_METER_OWNSAND_RELAY_EGRESS, accountsv1.Meter_METER_OWNSAND_R2_STORAGE,
		accountsv1.Meter_METER_OWNSAND_CLASS_A_RPC, accountsv1.Meter_METER_OWNSAND_CLASS_B_RPC} {
		u := f.usage[usageKey{org: org, meter: m, month: month}]
		resp.MeterUsages = append(resp.MeterUsages, &accountsv1.MeterUsage{Meter: m, Quantity: u[0], AmountUsdMicros: u[1]})
	}
	return connect.NewResponse(resp), nil
}
