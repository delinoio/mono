// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar/polartest"
)

func wantChargeAcceptance(t *testing.T, f *fixture, acct string, want bool) {
	t.Helper()
	var accepted *time.Time
	if err := f.db.Pool.QueryRow(ctx(), `SELECT provider_accept_time FROM top_ups WHERE billing_account_id = $1`, acct).Scan(&accepted); err != nil {
		t.Fatal(err)
	}
	if (accepted != nil) != want {
		t.Fatalf("provider_accept_time = %v, want acceptance recorded: %v", accepted, want)
	}
}

// unconfirmCharges answers the charge of a draft order with body, in which
// %ID% stands for the order ID, and makes the later lookup of the order fail,
// so the result of the charge stays unknown.
func (f *fixture) unconfirmCharges(body string, next http.RoundTripper) {
	f.t.Helper()
	f.s.polar = polar.New(polar.Config{
		BaseURL:     f.polar.URL,
		AccessToken: polartest.AccessToken,
		Client: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			resp, err := next.RoundTrip(req)
			if err != nil || !strings.HasSuffix(req.URL.Path, "/finalize") {
				return resp, err
			}
			_ = resp.Body.Close()
			id := strings.TrimSuffix(strings.TrimPrefix(req.URL.Path, "/v1/orders/"), "/finalize")
			resp.Body = io.NopCloser(strings.NewReader(strings.ReplaceAll(body, "%ID%", id)))
			resp.ContentLength = -1
			return resp, nil
		})},
	})
	f.polar.Fail("GET /v1/orders/", &polartest.Failure{Status: http.StatusServiceUnavailable, Code: "unavailable"})
}

func TestManualTopUpRecordsUnknownForUnconfirmedChargeResponse(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, body string }{
		{"null entity", `null`},
		{"omitted ID", `{}`},
		{"still a draft", `{"id":"%ID%","status":"draft"}`},
		{"different ID", `{"id":"order_other","status":"paid"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			f.activate(acct)
			f.unconfirmCharges(tc.body, http.DefaultTransport)
			key, err := uuidv7.NewString()
			if err != nil {
				t.Fatal(err)
			}

			wantConnectCode(t, "first CreateTopUp", f.manualTopUp(acct, key), connect.CodeUnavailable)
			wantStatuses(t, "after the unconfirmed response", f.topUpStatuses(acct), "unknown")
			wantChargeAcceptance(t, f, acct, false)
			wantConnectCode(t, "retry before timeout", f.manualTopUp(acct, key), connect.CodeUnavailable)

			f.timeOutTopUps()
			wantStatuses(t, "after timeout", f.topUpStatuses(acct), "failed:timed_out")
			wantChargeAcceptance(t, f, acct, false)
			wantConnectCode(t, "retry after timeout", f.manualTopUp(acct, key), connect.CodeUnavailable)
			f.wantCredit(acct, 0, 0)

			charges := f.polar.Charges()
			if len(charges) != 1 {
				t.Fatalf("charges = %d, want 1", len(charges))
			}
			now := f.clock.Now()
			body := polartest.Event("evt_late_top_up", polar.EventOrderPaid, now,
				polartest.Order(polartest.OrderData{
					ID: f.polar.NewID(), BillingReason: polar.BillingReasonPurchase, ProductID: topUpProductID,
					TopUpID: polartest.ChargeTopUpID(charges[0]), SubtotalCents: 2500,
				}))
			signature := polartest.SignatureHeaders(whSecret, now, body)
			for range 2 {
				if code := f.deliver(body, signature); code != http.StatusOK {
					t.Fatalf("webhook status = %d, want 200", code)
				}
			}
			wantStatuses(t, "after the late webhook", f.topUpStatuses(acct), "completed")
			f.wantCredit(acct, 1, 1)
			if got := f.balance(acct); got != 25*usd {
				t.Fatalf("balance = %d, want one $25 credit", got)
			}
		})
	}
}

func TestManualTopUpRecordsAcceptanceForMatchingOrder(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	if err := f.manualTopUp(acct, topUpKey); err != nil {
		t.Fatalf("CreateTopUp: %v", err)
	}
	wantStatuses(t, "after the confirmed response", f.topUpStatuses(acct), "charged")
	wantChargeAcceptance(t, f, acct, true)
	f.wantCredit(acct, 0, 0)
}

func TestAutoTopUpKeepsUnknownForMismatchedOrder(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.grant(acct, LedgerManualTopUp, 30*usd)
	f.enableAutoTopUp(acct, 10*usd, 25*usd, 100*usd)
	if res := f.deduct(acct, 25*usd); !res.AutoTopUpQueued {
		t.Fatal("a deduction below the threshold queued no top-up")
	}
	f.unconfirmCharges(`{"id":"order_other","status":"paid"}`, http.DefaultTransport)

	for range 2 {
		if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
			t.Fatalf("ProcessAutoTopUps: %v", err)
		}
		wantStatuses(t, "after the worker run", f.topUpStatuses(acct), "unknown")
		wantChargeAcceptance(t, f, acct, false)
	}
	if n := len(f.polar.Charges()); n != 1 {
		t.Fatalf("charges = %d, want 1", n)
	}
}

func TestTopUpOutcomeKeepsFinalizedTopUpForUnconfirmedChargeResponse(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, body string }{
		{"null entity", `null`},
		{"different ID", `{"id":"order_other","status":"paid"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, acct, lock := outcomeFixture(t, outcomeTestLockHold, outcomeTestOutcomeBudget, string(TopUpCompleted))
			f.polar.FailCharges(nil)
			f.unconfirmCharges(tc.body, lock)

			wantConnectCode(t, "CreateTopUp", f.manualTopUp(acct, topUpKey), connect.CodeUnavailable)
			wantStatuses(t, "after the finalization", f.topUpStatuses(acct), "completed")
			wantChargeAcceptance(t, f, acct, false)
		})
	}
}
