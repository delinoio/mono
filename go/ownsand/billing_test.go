// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// fakeBilling serves BillingService for the wrapper tests.
type fakeBilling struct {
	ownsandv1connect.UnimplementedBillingServiceHandler
	cp *fakeCP
}

func (f *fakeBilling) GetBillingStatus(_ context.Context, req *connect.Request[ownsandv1.GetBillingStatusRequest]) (*connect.Response[ownsandv1.GetBillingStatusResponse], error) {
	if req.Msg.GetOrganizationId() != f.cp.orgID {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("organization not found"))
	}
	return connect.NewResponse(&ownsandv1.GetBillingStatusResponse{Billing: &ownsandv1.OrganizationBilling{
		Phase:  ownsandv1.BillingPhase_BILLING_PHASE_ALLOWED,
		Linked: true,
	}}), nil
}

func (f *fakeBilling) GetBillingUsage(_ context.Context, req *connect.Request[ownsandv1.GetBillingUsageRequest]) (*connect.Response[ownsandv1.GetBillingUsageResponse], error) {
	if req.Msg.GetOrganizationId() != f.cp.orgID {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("organization not found"))
	}
	return connect.NewResponse(&ownsandv1.GetBillingUsageResponse{BillingAccountName: "Acme", BalanceUsdMicros: -1}), nil
}

func TestBillingServiceFillsOrganization(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	c := cp.client(t, TransportRelay)
	st, err := c.Billing().GetStatus(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.GetBilling().GetPhase() != ownsandv1.BillingPhase_BILLING_PHASE_ALLOWED || !st.GetBilling().GetLinked() {
		t.Fatalf("status %v", st)
	}
	usage, err := c.Billing().GetUsage(context.Background(), &ownsandv1.GetBillingUsageRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if usage.GetBillingAccountName() != "Acme" || usage.GetBalanceUsdMicros() != -1 {
		t.Fatalf("usage %v", usage)
	}
	if _, err := c.Billing().GetStatus(context.Background(), &ownsandv1.GetBillingStatusRequest{OrganizationId: mustID(t)}); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("an explicit organization must override the default, got %v", err)
	}
}

var billingReasons = []ownsandv1.BillingReason{
	ownsandv1.BillingReason_BILLING_REASON_ACCOUNT_REQUIRED,
	ownsandv1.BillingReason_BILLING_REASON_BLOCKED,
	ownsandv1.BillingReason_BILLING_REASON_SUSPENDED,
}

const billingAccountsURL = "https://accounts.delino.io"

// genericBillingMessage is a reason-independent message for fixtures that do
// not exercise reason-specific text.
const genericBillingMessage = "the organization is blocked for billing; manage billing at " + billingAccountsURL

// billingMessageFor returns the message that billing enforcement of the
// control plane sends for the reason. The literals copy
// servers/ownsand-api/internal/api/billing.go because that package is
// internal and cannot be imported. Each reason has distinct text, so a
// dropped or rewritten message fails checkBillingErr.
func billingMessageFor(reason ownsandv1.BillingReason) string {
	switch reason {
	case ownsandv1.BillingReason_BILLING_REASON_ACCOUNT_REQUIRED:
		return "billing account required: the organization has no linked billing account; the organization owner links one in the organization settings, and billing is managed at " + billingAccountsURL
	case ownsandv1.BillingReason_BILLING_REASON_BLOCKED:
		return "billing blocked: the linked billing account has no active subscription or a balance of 0 or less; manage billing at " + billingAccountsURL
	case ownsandv1.BillingReason_BILLING_REASON_SUSPENDED:
		return "billing suspended: non-payment continued for 3 days, so running sandboxes are paused and the data path is blocked; manage billing at " + billingAccountsURL
	}
	return "billing restriction; manage billing at " + billingAccountsURL
}

// billingErr returns a billing error as billing enforcement of the control
// plane sends it: resource_exhausted with an ErrorDetail that carries the
// reason and no retry_after.
func billingErr(reason ownsandv1.BillingReason) error {
	return detailErr(connect.CodeResourceExhausted, billingMessageFor(reason), &ownsandv1.ErrorDetail{
		Code:          ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED,
		Message:       billingMessageFor(reason),
		BillingReason: reason,
	})
}

func checkBillingErr(t *testing.T, err error, reason ownsandv1.BillingReason, wantDataPath bool) {
	t.Helper()
	if err == nil {
		t.Fatal("want a billing error, got nil")
	}
	if got := BillingReasonOf(err); got != reason {
		t.Fatalf("BillingReasonOf = %v, want %v (err %v)", got, reason, err)
	}
	if !IsBillingError(err) {
		t.Fatalf("IsBillingError(%v) = false", err)
	}
	var ce *connect.Error
	if !errors.As(err, &ce) {
		t.Fatalf("want a connect error in the chain, got %v", err)
	}
	want := billingMessageFor(reason)
	if ce.Message() != want {
		t.Fatalf("the full server message must reach the caller: got %q, want %q", ce.Message(), want)
	}
	var detail *ownsandv1.ErrorDetail
	for _, d := range ce.Details() {
		msg, verr := d.Value()
		if verr != nil {
			t.Fatalf("decode error detail: %v", verr)
		}
		if ed, ok := msg.(*ownsandv1.ErrorDetail); ok {
			detail = ed
			break
		}
	}
	if detail == nil {
		t.Fatalf("the typed ErrorDetail must be preserved, got %v", err)
	}
	if detail.GetBillingReason() != reason || detail.GetMessage() != want {
		t.Fatalf("ErrorDetail reason %v message %q, want %v %q", detail.GetBillingReason(), detail.GetMessage(), reason, want)
	}
	var dp *DataPathError
	if wantDataPath != errors.As(err, &dp) {
		t.Fatalf("DataPathError = %v, want %v (err %v)", errors.As(err, &dp), wantDataPath, err)
	}
}

// TestBillingReasonsHaveDistinctMessages keeps the fixture able to detect a
// URL-only replacement or the message of another reason.
func TestBillingReasonsHaveDistinctMessages(t *testing.T) {
	t.Parallel()
	seen := map[string]ownsandv1.BillingReason{}
	for _, reason := range billingReasons {
		msg := billingMessageFor(reason)
		if msg == billingAccountsURL || !strings.HasSuffix(msg, billingAccountsURL) {
			t.Fatalf("%v message %q must end with the accounts URL and carry reason text", reason, msg)
		}
		if other, dup := seen[msg]; dup {
			t.Fatalf("%v and %v share a message", reason, other)
		}
		seen[msg] = reason
	}
}

func TestBillingReasonOf(t *testing.T) {
	t.Parallel()
	for _, reason := range billingReasons {
		err := billingErr(reason)
		if got := BillingReasonOf(err); got != reason {
			t.Fatalf("BillingReasonOf = %v, want %v", got, reason)
		}
		wrapped := &DataPathError{Operation: "exec", OperationID: "x", Err: err}
		if got := BillingReasonOf(wrapped); got != reason || !IsBillingError(wrapped) {
			t.Fatalf("wrapped: BillingReasonOf = %v, want %v", got, reason)
		}
		if got := BillingReasonOf(errorFromDetail(&ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, BillingReason: reason})); got != reason {
			t.Fatalf("frame error: BillingReasonOf = %v, want %v", got, reason)
		}
	}
	notBilling := map[string]error{
		"nil":                     nil,
		"plain error":             errors.New("x"),
		"capacity":                connect.NewError(connect.CodeResourceExhausted, errors.New("agent at capacity")),
		"rate limit":              detailErr(connect.CodeResourceExhausted, "slow down", &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, RetryAfter: durationpb.New(time.Second)}),
		"other code with reason":  detailErr(connect.CodePermissionDenied, "no", &ownsandv1.ErrorDetail{BillingReason: ownsandv1.BillingReason_BILLING_REASON_BLOCKED}),
		"unspecified reason only": detailErr(connect.CodeResourceExhausted, "x", &ownsandv1.ErrorDetail{}),
	}
	for name, err := range notBilling {
		if BillingReasonOf(err) != ownsandv1.BillingReason_BILLING_REASON_UNSPECIFIED || IsBillingError(err) {
			t.Fatalf("%s: reported as a billing error", name)
		}
	}
}

// detailsErr returns a Connect error with one ErrorDetail for each reason, in
// order.
func detailsErr(t *testing.T, code connect.Code, reasons ...ownsandv1.BillingReason) error {
	t.Helper()
	err := connect.NewError(code, errors.New(genericBillingMessage))
	for _, reason := range reasons {
		d, derr := connect.NewErrorDetail(&ownsandv1.ErrorDetail{BillingReason: reason})
		if derr != nil {
			t.Fatal(derr)
		}
		err.AddDetail(d)
	}
	return err
}

func TestBillingReasonOfReadsEveryDetail(t *testing.T) {
	t.Parallel()
	const none = ownsandv1.BillingReason_BILLING_REASON_UNSPECIFIED
	const blocked = ownsandv1.BillingReason_BILLING_REASON_BLOCKED
	const suspended = ownsandv1.BillingReason_BILLING_REASON_SUSPENDED
	// A value that a newer server can add.
	const future = ownsandv1.BillingReason(99)
	for name, tc := range map[string]struct {
		code    connect.Code
		reasons []ownsandv1.BillingReason
		want    ownsandv1.BillingReason
	}{
		"reason after unspecified":  {connect.CodeResourceExhausted, []ownsandv1.BillingReason{none, blocked}, blocked},
		"reason before unspecified": {connect.CodeResourceExhausted, []ownsandv1.BillingReason{blocked, none}, blocked},
		"first specified reason":    {connect.CodeResourceExhausted, []ownsandv1.BillingReason{none, suspended, blocked}, suspended},
		"future reason":             {connect.CodeResourceExhausted, []ownsandv1.BillingReason{none, future}, future},
		"unspecified only":          {connect.CodeResourceExhausted, []ownsandv1.BillingReason{none, none}, none},
		"other code":                {connect.CodePermissionDenied, []ownsandv1.BillingReason{none, blocked}, none},
	} {
		err := detailsErr(t, tc.code, tc.reasons...)
		wrapped := &DataPathError{Operation: "exec", OperationID: "x", Err: err}
		for form, e := range map[string]error{"direct": err, "wrapped": wrapped} {
			if got := BillingReasonOf(e); got != tc.want {
				t.Errorf("%s (%s): BillingReasonOf = %v, want %v", name, form, got, tc.want)
			}
			if got := IsBillingError(e); got != (tc.want != none) {
				t.Errorf("%s (%s): IsBillingError = %v", name, form, got)
			}
		}
	}
}

func TestCreateSandboxBillingErrorIsNotRetried(t *testing.T) {
	t.Parallel()
	for _, reason := range billingReasons {
		t.Run(reason.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			cp.mu.Lock()
			cp.createErr = func(int) error { return billingErr(reason) }
			cp.mu.Unlock()
			c := cp.client(t, TransportRelay)
			_, err := c.CreateSandbox(context.Background(), validParams())
			checkBillingErr(t, err, reason, false)
			cp.mu.Lock()
			calls := cp.createCalls
			cp.mu.Unlock()
			if calls != 1 {
				t.Fatalf("%d CreateSandbox attempts, want 1", calls)
			}
		})
	}
}

func TestCreateSandboxRateLimitIsStillRetried(t *testing.T) {
	t.Parallel()
	// The hint is larger than the test base backoff (testTiming.backoffMin), so
	// an SDK that ignores the hint would retry sooner and fail the spacing check.
	const retryAfter = 50 * time.Millisecond
	cp := newFakeCP(t)
	cp.mu.Lock()
	// createErr runs while cp.mu is held, so stamps needs no extra lock.
	var stamps []time.Time
	cp.createErr = func(n int) error {
		stamps = append(stamps, time.Now())
		if n == 1 {
			return detailErr(connect.CodeResourceExhausted, "rate limited", &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, RetryAfter: durationpb.New(retryAfter)})
		}
		return nil
	}
	cp.mu.Unlock()
	c := cp.client(t, TransportRelay)
	if _, err := c.CreateSandbox(context.Background(), validParams()); err != nil {
		t.Fatal(err)
	}
	cp.mu.Lock()
	calls := cp.createCalls
	got := append([]time.Time(nil), stamps...)
	cp.mu.Unlock()
	if calls != 2 || len(got) != 2 {
		t.Fatalf("%d CreateSandbox attempts (%d stamped), want 2", calls, len(got))
	}
	// Lower bound only: a slow runner can lengthen the gap but never shorten it.
	if gap := got[1].Sub(got[0]); gap < retryAfter {
		t.Fatalf("second CreateSandbox attempt started %v after the first, want at least the server hint %v", gap, retryAfter)
	}
}

func TestAuthorizeRelayBillingErrorIsNotRetried(t *testing.T) {
	t.Parallel()
	for _, reason := range billingReasons {
		t.Run(reason.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(1, 0)
			cp.authScript = func(int, *ownsandv1.AuthorizeRelayRequest) authAction {
				return authAction{err: billingErr(reason)}
			}
			s := cp.handle(t, cp.client(t, TransportRelay))
			_, err := s.Exec(context.Background(), ExecParams{Command: []string{"run"}})
			checkBillingErr(t, err, reason, true)
			if n := len(cp.authRequests()); n != 1 {
				t.Fatalf("%d AuthorizeRelay attempts, want 1", n)
			}
			if n := cp.relayCount("Exec") + cp.relayCount("AttachExec"); n != 0 {
				t.Fatalf("%d relay streams after a billing error", n)
			}
		})
	}
}

func TestRelayRPCBillingErrorIsNotRetried(t *testing.T) {
	t.Parallel()
	reason := ownsandv1.BillingReason_BILLING_REASON_SUSPENDED
	ops := map[string]struct {
		methods []string
		run     func(s *Sandbox) error
	}{
		"exec": {[]string{"Exec", "AttachExec"}, func(s *Sandbox) error {
			_, err := s.Exec(context.Background(), ExecParams{Command: []string{"run"}})
			return err
		}},
		"read file": {[]string{"ReadFile"}, func(s *Sandbox) error {
			_, err := s.ReadFileBytes(context.Background(), "/r")
			return err
		}},
		"write file": {[]string{"WriteFile"}, func(s *Sandbox) error {
			return s.WriteFileBytes(context.Background(), "/w", []byte("data"), WriteOptions{})
		}},
	}
	for name, op := range ops {
		t.Run(name, func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(1, 0)
			cp.agent.setFile("/r", []byte("content"))
			cp.relayScript = func(string, int) relayAction { return relayAction{err: billingErr(reason)} }
			s := cp.handle(t, cp.client(t, TransportRelay))
			checkBillingErr(t, op.run(s), reason, true)
			calls := 0
			for _, m := range op.methods {
				calls += cp.relayCount(m)
			}
			if calls != 1 {
				t.Fatalf("%d relay calls, want 1", calls)
			}
			if n := len(cp.authRequests()); n != 1 {
				t.Fatalf("%d AuthorizeRelay calls, want 1 (no renewal for a retry)", n)
			}
		})
	}
}

// A billing error inside relay recovery ends the operation at once, both from
// the AuthorizeRelay renewal and from the continuation stream.
func TestBillingErrorInRelayRecoveryIsNotRetried(t *testing.T) {
	t.Parallel()
	reason := ownsandv1.BillingReason_BILLING_REASON_SUSPENDED
	t.Run("authorize renewal", func(t *testing.T) {
		cp := newFakeCP(t)
		cp.agent.run = lineRun(3, 20*time.Millisecond)
		cp.relayScript = func(_ string, n int) relayAction {
			if n == 1 {
				return relayAction{abortAfter: 1}
			}
			return relayAction{}
		}
		cp.authScript = func(n int, _ *ownsandv1.AuthorizeRelayRequest) authAction {
			if n >= 2 {
				return authAction{err: billingErr(reason)}
			}
			return authAction{}
		}
		s := cp.handle(t, cp.client(t, TransportRelay))
		_, err := s.Exec(context.Background(), ExecParams{Command: []string{"run"}})
		checkBillingErr(t, err, reason, true)
		if n := len(cp.authRequests()); n != 2 {
			t.Fatalf("%d AuthorizeRelay calls, want 2 (the first grant and one renewal)", n)
		}
		if n := cp.relayCount("Exec") + cp.relayCount("AttachExec"); n != 1 {
			t.Fatalf("%d relay streams, want 1", n)
		}
	})
	t.Run("continuation", func(t *testing.T) {
		cp := newFakeCP(t)
		cp.agent.run = lineRun(3, 20*time.Millisecond)
		cp.relayScript = func(method string, _ int) relayAction {
			if method == "Exec" {
				return relayAction{abortAfter: 1}
			}
			return relayAction{err: billingErr(reason)}
		}
		s := cp.handle(t, cp.client(t, TransportRelay))
		_, err := s.Exec(context.Background(), ExecParams{Command: []string{"run"}})
		checkBillingErr(t, err, reason, true)
		if n := cp.relayCount("Exec") + cp.relayCount("AttachExec"); n != 2 {
			t.Fatalf("%d relay streams, want 2 (the interrupted stream and one continuation)", n)
		}
	})
}

func TestOpenSessionBillingErrorEndsOperation(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportAuto, TransportPeerToPeer} {
		t.Run(tr.String(), func(t *testing.T) {
			reason := ownsandv1.BillingReason_BILLING_REASON_SUSPENDED
			cp := newFakeCP(t)
			cp.agent.run = lineRun(1, 0)
			cp.mu.Lock()
			cp.openErr = billingErr(reason)
			cp.mu.Unlock()
			s := cp.handle(t, cp.client(t, tr))
			_, err := s.Exec(context.Background(), ExecParams{Command: []string{"run"}})
			checkBillingErr(t, err, reason, true)
			if n := cp.openSessionCount(); n != 1 {
				t.Fatalf("%d OpenSession calls, want 1", n)
			}
			if n := len(cp.authRequests()); n != 0 {
				t.Fatalf("%d AuthorizeRelay calls; a billing error must not fall back to the relay", n)
			}
		})
	}
}
