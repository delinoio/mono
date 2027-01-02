// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/uuidv7"
	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/servers/accounts-api/internal/api"
	"github.com/delinoio/mono/servers/accounts-api/internal/billing"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

const usd int64 = 1_000_000

func newKey(t *testing.T) string {
	t.Helper()
	key, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// subscribe starts the subscription as the owner and confirms its payment
// with a verified webhook. It returns the Paddle subscription ID.
func subscribe(t *testing.T, env *testenv.Env, f fixture) string {
	t.Helper()
	owner := env.Credit(f.Owner.ID)
	resp, err := owner.StartSubscription(ctx(), connect.NewRequest(&accountsv1.StartSubscriptionRequest{BillingAccountId: f.AccountID}))
	if err != nil {
		t.Fatalf("StartSubscription: %v", err)
	}
	subID := env.Paddle.NewID("sub")
	end := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
	env.Paddle.SetSubscription(paddle.Subscription{ID: subID, Status: paddle.SubscriptionStatusActive,
		CurrentBillingPeriod: &paddle.Period{StartsAt: end.AddDate(0, -1, 0), EndsAt: end}})
	if code := env.Webhook(paddle.EventTransactionCompleted, paddletest.Transaction(paddletest.TransactionData{
		ID: resp.Msg.GetPaddleTransactionId(), SubscriptionID: subID, Origin: paddle.OriginWeb,
		PriceID: testenv.PaddlePriceID, SubtotalCents: 1000, TaxCents: 100, PeriodEnd: end,
	})); code != http.StatusOK {
		t.Fatalf("payment webhook status %d", code)
	}
	return subID
}

func balanceOf(t *testing.T, env *testenv.Env, userID, accountID string) *accountsv1.GetBalanceResponse {
	t.Helper()
	resp, err := env.Credit(userID).GetBalance(ctx(), connect.NewRequest(&accountsv1.GetBalanceRequest{BillingAccountId: accountID}))
	if err != nil {
		t.Fatalf("GetBalance: %v", err)
	}
	return resp.Msg
}

func ledgerKinds(t *testing.T, env *testenv.Env, userID, accountID string) []string {
	t.Helper()
	resp, err := env.Credit(userID).ListLedgerEntries(ctx(), connect.NewRequest(&accountsv1.ListLedgerEntriesRequest{BillingAccountId: accountID}))
	if err != nil {
		t.Fatalf("ListLedgerEntries: %v", err)
	}
	var out []string
	for _, e := range resp.Msg.GetLedgerEntries() {
		out = append(out, strings.TrimPrefix(e.GetKind().String(), "LEDGER_ENTRY_KIND_"))
	}
	return out
}

func TestCreditRoles(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	id := f.AccountID
	const (
		ok   = connect.Code(0)
		perm = connect.CodePermissionDenied
		nf   = connect.CodeNotFound
		fp   = connect.CodeFailedPrecondition
	)
	type call func(c accountsv1connect.CreditServiceClient) error
	calls := []struct {
		name string
		fn   call
		want map[string]connect.Code
	}{
		{"GetBalance", func(c accountsv1connect.CreditServiceClient) error {
			_, err := c.GetBalance(ctx(), connect.NewRequest(&accountsv1.GetBalanceRequest{BillingAccountId: id}))
			return err
		}, map[string]connect.Code{"owner": ok, "admin": ok, "viewer": ok, "outsider": nf}},
		{"ListLedgerEntries", func(c accountsv1connect.CreditServiceClient) error {
			_, err := c.ListLedgerEntries(ctx(), connect.NewRequest(&accountsv1.ListLedgerEntriesRequest{BillingAccountId: id}))
			return err
		}, map[string]connect.Code{"owner": ok, "admin": ok, "viewer": ok, "outsider": nf}},
		{"GetSubscription", func(c accountsv1connect.CreditServiceClient) error {
			_, err := c.GetSubscription(ctx(), connect.NewRequest(&accountsv1.GetSubscriptionRequest{BillingAccountId: id}))
			return err
		}, map[string]connect.Code{"owner": ok, "admin": ok, "viewer": ok, "outsider": nf}},
		{"GetAutoTopUpSettings", func(c accountsv1connect.CreditServiceClient) error {
			_, err := c.GetAutoTopUpSettings(ctx(), connect.NewRequest(&accountsv1.GetAutoTopUpSettingsRequest{BillingAccountId: id}))
			return err
		}, map[string]connect.Code{"owner": ok, "admin": ok, "viewer": ok, "outsider": nf}},
		{"GetAlertSettings", func(c accountsv1connect.CreditServiceClient) error {
			_, err := c.GetAlertSettings(ctx(), connect.NewRequest(&accountsv1.GetAlertSettingsRequest{BillingAccountId: id}))
			return err
		}, map[string]connect.Code{"owner": ok, "admin": ok, "viewer": ok, "outsider": nf}},
		{"UpdateAlertSettings", func(c accountsv1connect.CreditServiceClient) error {
			_, err := c.UpdateAlertSettings(ctx(), connect.NewRequest(&accountsv1.UpdateAlertSettingsRequest{
				BillingAccountId: id, Settings: &accountsv1.AlertSettings{LowBalanceThresholdUsdMicros: 5 * usd}}))
			return err
		}, map[string]connect.Code{"owner": ok, "admin": ok, "viewer": perm, "outsider": nf}},
		{"UpdateAutoTopUpSettings", func(c accountsv1connect.CreditServiceClient) error {
			_, err := c.UpdateAutoTopUpSettings(ctx(), connect.NewRequest(&accountsv1.UpdateAutoTopUpSettingsRequest{
				BillingAccountId: id, Settings: &accountsv1.AutoTopUpSettings{Enabled: false}}))
			return err
		}, map[string]connect.Code{"owner": ok, "admin": ok, "viewer": perm, "outsider": nf}},
		{"ListInvoices", func(c accountsv1connect.CreditServiceClient) error {
			_, err := c.ListInvoices(ctx(), connect.NewRequest(&accountsv1.ListInvoicesRequest{BillingAccountId: id}))
			return err
		}, map[string]connect.Code{"owner": ok, "admin": ok, "viewer": perm, "outsider": nf}},
		{"GetInvoiceUrl", func(c accountsv1connect.CreditServiceClient) error {
			_, err := c.GetInvoiceUrl(ctx(), connect.NewRequest(&accountsv1.GetInvoiceUrlRequest{BillingAccountId: id, PaddleTransactionId: "txn_none"}))
			return err
		}, map[string]connect.Code{"owner": nf, "admin": nf, "viewer": perm, "outsider": nf}},
		{"CancelSubscription", func(c accountsv1connect.CreditServiceClient) error {
			_, err := c.CancelSubscription(ctx(), connect.NewRequest(&accountsv1.CancelSubscriptionRequest{BillingAccountId: id}))
			return err
		}, map[string]connect.Code{"owner": fp, "admin": fp, "viewer": perm, "outsider": nf}},
		{"ResumeSubscription", func(c accountsv1connect.CreditServiceClient) error {
			_, err := c.ResumeSubscription(ctx(), connect.NewRequest(&accountsv1.ResumeSubscriptionRequest{BillingAccountId: id}))
			return err
		}, map[string]connect.Code{"owner": fp, "admin": fp, "viewer": perm, "outsider": nf}},
		{"CreateTopUp", func(c accountsv1connect.CreditServiceClient) error {
			_, err := c.CreateTopUp(ctx(), connect.NewRequest(&accountsv1.CreateTopUpRequest{
				BillingAccountId: id, IdempotencyKey: newKey(t), AmountUsdMicros: 25 * usd}))
			return err
		}, map[string]connect.Code{"owner": fp, "admin": fp, "viewer": perm, "outsider": nf}},
		{"StartSubscription", func(c accountsv1connect.CreditServiceClient) error {
			_, err := c.StartSubscription(ctx(), connect.NewRequest(&accountsv1.StartSubscriptionRequest{BillingAccountId: id}))
			return err
		}, map[string]connect.Code{"viewer": perm, "outsider": nf, "owner": ok, "admin": ok}},
	}
	for _, c := range calls {
		for _, role := range []string{"viewer", "outsider", "owner", "admin"} {
			want, ok := c.want[role]
			if !ok {
				continue
			}
			t.Run(c.name+"/"+role, func(t *testing.T) {
				wantCode(t, c.fn(env.Credit(f.person(role).ID)), want)
			})
		}
	}
	// A deleted or unknown billing account is not_found, and a malformed ID
	// is invalid_argument.
	_, err := env.Credit(f.Owner.ID).GetBalance(ctx(), connect.NewRequest(&accountsv1.GetBalanceRequest{BillingAccountId: newKey(t)}))
	wantCode(t, err, nf)
	_, err = env.Credit(f.Owner.ID).GetBalance(ctx(), connect.NewRequest(&accountsv1.GetBalanceRequest{BillingAccountId: "x"}))
	wantCode(t, err, connect.CodeInvalidArgument)
}

func TestStartSubscriptionAuditsOnlyPayableCheckoutCreates(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	client := env.Credit(owner.ID)
	for _, tc := range []struct {
		status         string
		collectionMode string
		payable        bool
	}{
		{paddle.TransactionStatusCanceled, paddle.CollectionModeAutomatic, false},
		{paddle.TransactionStatusDraft, "manual", false},
		{paddle.TransactionStatusDraft, paddle.CollectionModeAutomatic, true},
		{paddle.TransactionStatusReady, paddle.CollectionModeAutomatic, true},
		{paddle.TransactionStatusBilled, paddle.CollectionModeAutomatic, true},
	} {
		t.Run(tc.status+"/"+tc.collectionMode, func(t *testing.T) {
			accountID := createAccount(t, owner, "Checkout").GetBillingAccountId()
			transactionID := env.Paddle.NewID("txn")
			body := fmt.Sprintf(`{"data":{"id":%q,"status":%q,"collection_mode":%q}}`, transactionID, tc.status, tc.collectionMode)
			env.Paddle.Respond("POST /transactions", http.StatusCreated, body)

			resp, err := client.StartSubscription(ctx(), connect.NewRequest(&accountsv1.StartSubscriptionRequest{BillingAccountId: accountID}))
			wantAuditRows := 0
			if tc.payable {
				if err != nil || resp.Msg.GetPaddleTransactionId() != transactionID ||
					resp.Msg.GetSubscription().GetStatus() != accountsv1.SubscriptionStatus_SUBSCRIPTION_STATUS_PENDING {
					t.Fatalf("StartSubscription = %v, %v; want pending checkout %q", resp, err, transactionID)
				}
				sub, err := billing.LoadSubscription(ctx(), env.DB.Pool, accountID, false)
				if err != nil || sub.Status != billing.SubscriptionPending || sub.CheckoutTransactionID != transactionID {
					t.Fatalf("stored subscription = %+v, %v; want pending checkout %q", sub, err, transactionID)
				}
				wantAuditRows = 1
			} else if resp != nil || connect.CodeOf(err) != connect.CodeUnavailable {
				t.Fatalf("StartSubscription = %v, %v; want no response and unavailable", resp, err)
			}

			var auditRows, checkoutRows int
			err = env.DB.Pool.QueryRow(ctx(), `SELECT
				(SELECT count(*) FROM billing_audit_events WHERE billing_account_id = $1 AND kind = $2),
				(SELECT count(*) FROM paddle_checkouts WHERE billing_account_id = $1)`,
				accountID, api.AuditSubscriptionStarted).Scan(&auditRows, &checkoutRows)
			if err != nil || auditRows != wantAuditRows || checkoutRows != wantAuditRows {
				t.Fatalf("audit rows = %d, checkout rows = %d, error = %v; want %d rows each", auditRows, checkoutRows, err, wantAuditRows)
			}
		})
	}
}

func TestSubscriptionLifecycle(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	owner := env.Credit(f.Owner.ID)
	get := func() *accountsv1.Subscription {
		resp, err := env.Credit(f.Viewer.ID).GetSubscription(ctx(), connect.NewRequest(&accountsv1.GetSubscriptionRequest{BillingAccountId: f.AccountID}))
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg.GetSubscription()
	}
	if s := get(); s.GetStatus() != accountsv1.SubscriptionStatus_SUBSCRIPTION_STATUS_NONE || s.GetPriceUsdMicros() != 10*usd {
		t.Fatalf("new subscription = %v", s)
	}
	first, err := owner.StartSubscription(ctx(), connect.NewRequest(&accountsv1.StartSubscriptionRequest{BillingAccountId: f.AccountID}))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := first.Msg.GetCheckoutUrl(), testenv.WebOrigin+"/checkout?_ptxn="+first.Msg.GetPaddleTransactionId()+"&account="+f.AccountID; got != want {
		t.Fatalf("checkout URL %q, want %q", got, want)
	}
	second, err := env.Credit(f.Admin.ID).StartSubscription(ctx(), connect.NewRequest(&accountsv1.StartSubscriptionRequest{BillingAccountId: f.AccountID}))
	if err != nil || second.Msg.GetPaddleTransactionId() != first.Msg.GetPaddleTransactionId() {
		t.Fatalf("retry returned %v, %v", second, err)
	}
	if s := get(); s.GetStatus() != accountsv1.SubscriptionStatus_SUBSCRIPTION_STATUS_PENDING || s.GetCurrentPeriodEnd() != nil {
		t.Fatalf("pending subscription = %v", s)
	}
	checkout := env.Paddle.Requests()[0]
	if checkout.Path != "/transactions" || checkout.Body["custom_data"].(map[string]any)["billing_account_id"] != f.AccountID {
		t.Fatalf("checkout request = %+v", checkout)
	}

	// An unsigned or wrongly signed payment adds nothing.
	data := paddletest.Transaction(paddletest.TransactionData{
		ID: first.Msg.GetPaddleTransactionId(), SubscriptionID: "sub_x", Origin: paddle.OriginWeb,
		PriceID: testenv.PaddlePriceID, SubtotalCents: 1000,
	})
	body := paddletest.Event("evt_unsigned", paddle.EventTransactionCompleted, time.Now(), data)
	if code := env.PostWebhook(body, ""); code != http.StatusUnauthorized {
		t.Fatalf("unsigned status %d", code)
	}
	if code := env.PostWebhook(body, paddle.SignatureHeaderValue("wrong", time.Now(), body)); code != http.StatusUnauthorized {
		t.Fatalf("wrong secret status %d", code)
	}
	if b := balanceOf(t, env, f.Owner.ID, f.AccountID); b.GetBalanceUsdMicros() != 0 {
		t.Fatalf("balance after rejected webhooks = %d", b.GetBalanceUsdMicros())
	}
	// A replayed signed delivery adds the credit once.
	sig := paddle.SignatureHeaderValue(testenv.PaddleWebhookSecret, time.Now(), body)
	for range 2 {
		if code := env.PostWebhook(body, sig); code != http.StatusOK {
			t.Fatalf("signed status %d", code)
		}
	}
	b := balanceOf(t, env, f.Viewer.ID, f.AccountID)
	if b.GetBalanceUsdMicros() != 10*usd || len(b.GetCreditGrants()) != 1 ||
		b.GetCreditGrants()[0].GetSource() != accountsv1.LedgerEntryKind_LEDGER_ENTRY_KIND_SUBSCRIPTION_CREDIT {
		t.Fatalf("balance = %v", b)
	}
	if s := get(); s.GetStatus() != accountsv1.SubscriptionStatus_SUBSCRIPTION_STATUS_ACTIVE {
		t.Fatalf("subscription after the payment = %v", s)
	}
	_, err = owner.StartSubscription(ctx(), connect.NewRequest(&accountsv1.StartSubscriptionRequest{BillingAccountId: f.AccountID}))
	wantCode(t, err, connect.CodeAlreadyExists)

	end := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
	env.Paddle.SetSubscription(paddle.Subscription{ID: "sub_x", Status: paddle.SubscriptionStatusActive,
		CurrentBillingPeriod: &paddle.Period{StartsAt: end.AddDate(0, -1, 0), EndsAt: end}, UpdatedAt: time.Now()})
	cancel, err := env.Credit(f.Admin.ID).CancelSubscription(ctx(), connect.NewRequest(&accountsv1.CancelSubscriptionRequest{BillingAccountId: f.AccountID}))
	if err != nil {
		t.Fatal(err)
	}
	s := cancel.Msg.GetSubscription()
	if !s.GetCancelAtPeriodEnd() || s.GetStatus() != accountsv1.SubscriptionStatus_SUBSCRIPTION_STATUS_ACTIVE ||
		!s.GetCurrentPeriodEnd().AsTime().Equal(end) {
		t.Fatalf("canceled subscription = %v", s)
	}
	calls := len(env.Paddle.Requests())
	if _, err := owner.CancelSubscription(ctx(), connect.NewRequest(&accountsv1.CancelSubscriptionRequest{BillingAccountId: f.AccountID})); err != nil {
		t.Fatal(err)
	}
	if len(env.Paddle.Requests()) != calls {
		t.Fatal("a repeated cancel called Paddle")
	}
	resume, err := owner.ResumeSubscription(ctx(), connect.NewRequest(&accountsv1.ResumeSubscriptionRequest{BillingAccountId: f.AccountID}))
	if err != nil || resume.Msg.GetSubscription().GetCancelAtPeriodEnd() {
		t.Fatalf("resume = %v, %v", resume, err)
	}

	// Deleting the billing account cancels the Paddle subscription at once.
	if _, err := f.Owner.Client.DeleteBillingAccount(ctx(), connect.NewRequest(&accountsv1.DeleteBillingAccountRequest{BillingAccountId: f.AccountID})); err != nil {
		t.Fatal(err)
	}
	if sub, _ := env.Paddle.Subscription("sub_x"); sub.Status != paddle.SubscriptionStatusCanceled {
		t.Fatalf("Paddle subscription after the deletion = %s", sub.Status)
	}
}

func TestCancelPastDueSubscription(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	subID := subscribe(t, env, f)
	current, ok := env.Paddle.Subscription(subID)
	if !ok {
		t.Fatal("missing Paddle subscription")
	}
	current.Status = paddle.SubscriptionStatusPastDue
	current.UpdatedAt = time.Now().UTC().Truncate(time.Second)
	env.Paddle.SetSubscription(current)
	if code := env.Webhook("subscription.past_due", current); code != http.StatusOK {
		t.Fatalf("past-due webhook status = %d, want %d", code, http.StatusOK)
	}

	owner := env.Credit(f.Owner.ID)
	prior, err := owner.GetSubscription(ctx(), connect.NewRequest(&accountsv1.GetSubscriptionRequest{BillingAccountId: f.AccountID}))
	if err != nil {
		t.Fatal(err)
	}
	const pastDue = accountsv1.SubscriptionStatus_SUBSCRIPTION_STATUS_PAST_DUE
	if sub := prior.Msg.GetSubscription(); sub.GetStatus() != pastDue || sub.GetCancelAtPeriodEnd() {
		t.Fatalf("initial subscription = %v, want PAST_DUE without scheduled cancellation", sub)
	}

	req := connect.NewRequest(&accountsv1.CancelSubscriptionRequest{BillingAccountId: f.AccountID})
	resp, err := owner.CancelSubscription(ctx(), req)
	if err != nil {
		t.Fatal(err)
	}
	sub := resp.Msg.GetSubscription()
	if !sub.GetCancelAtPeriodEnd() || sub.GetStatus() != pastDue {
		t.Fatalf("subscription = %v, want scheduled cancellation and PAST_DUE", sub)
	}
}

// Deleting a billing account whose first checkout is still open cancels the
// checkout transaction at Paddle, so a late payment cannot create a
// subscription for the deleted account. A Paddle failure fails the deletion
// and leaves the account and its open checkout.
func TestSubscriptionChangeRequiresPaddleConfirmation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		paddleCall string
		auditKind  api.AuditKind
		wantCancel bool
	}{
		{"cancel", "POST /subscriptions/", api.AuditSubscriptionCanceled, true},
		{"resume", "PATCH /subscriptions/", api.AuditSubscriptionResumed, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testenv.New(t)
			f := newFixture(t, env)
			subID := subscribe(t, env, f)
			observedAt := time.Now().UTC().Truncate(time.Second)
			end := observedAt.AddDate(0, 1, 0)
			cancel := &paddle.ScheduledChange{Action: "cancel", EffectiveAt: &end}
			current := paddle.Subscription{
				ID: subID, Status: paddle.SubscriptionStatusActive, UpdatedAt: observedAt,
				CurrentBillingPeriod: &paddle.Period{StartsAt: observedAt, EndsAt: end},
			}
			if !tc.wantCancel {
				current.ScheduledChange = cancel
			}
			if code := env.Webhook("subscription.updated", current); code != http.StatusOK {
				t.Fatalf("subscription webhook status = %d, want 200", code)
			}
			client := env.Credit(f.Owner.ID)
			change := func() (*accountsv1.Subscription, error) {
				if tc.wantCancel {
					r, err := client.CancelSubscription(ctx(), connect.NewRequest(&accountsv1.CancelSubscriptionRequest{BillingAccountId: f.AccountID}))
					if err != nil {
						return nil, err
					}
					return r.Msg.GetSubscription(), nil
				}
				r, err := client.ResumeSubscription(ctx(), connect.NewRequest(&accountsv1.ResumeSubscriptionRequest{BillingAccountId: f.AccountID}))
				if err != nil {
					return nil, err
				}
				return r.Msg.GetSubscription(), nil
			}
			readStored := func(t *testing.T) (string, bool) {
				t.Helper()
				var row string
				var cancel bool
				if err := env.DB.Pool.QueryRow(ctx(), `SELECT to_jsonb(s)::text, cancel_at_period_end
					FROM subscriptions s WHERE billing_account_id = $1`, f.AccountID).Scan(&row, &cancel); err != nil {
					t.Fatal(err)
				}
				return row, cancel
			}
			before, initialCancel := readStored(t)
			if initialCancel == tc.wantCancel {
				t.Fatalf("initial cancel_at_period_end = %v, want %v", initialCancel, !tc.wantCancel)
			}
			entity := func(id, status string, at time.Time, schedule string) string {
				return fmt.Sprintf(`{"data":{"id":%q,"status":%q,"updated_at":%q,"current_billing_period":{"starts_at":%q,"ends_at":%q}%s}}`,
					id, status, at.Format(time.RFC3339), observedAt.Format(time.RFC3339), end.Format(time.RFC3339), schedule)
			}
			fresh := observedAt.Add(time.Minute)
			cancelSchedule := fmt.Sprintf(`,"scheduled_change":{"action":"cancel","effective_at":%q}`, end.Format(time.RFC3339))
			nullSchedule := `,"scheduled_change":null`
			confirmed, unchanged := cancelSchedule, nullSchedule
			if !tc.wantCancel {
				confirmed, unchanged = nullSchedule, cancelSchedule
			}
			type invalidResponse struct{ name, body string }
			invalids := []invalidResponse{
				{"blank body", " "},
				{"null entity", `{"data":null}`},
				{"empty entity", `{"data":{}}`},
				{"other subscription", entity("sub_other", current.Status, fresh, confirmed)},
				{"stale response", entity(subID, current.Status, observedAt.Add(-time.Minute), confirmed)},
				{"zero provider timestamp", entity(subID, current.Status, time.Time{}, confirmed)},
				{"unmanageable subscription", entity(subID, paddle.SubscriptionStatusCanceled, fresh, confirmed)},
				{"missing schedule", entity(subID, current.Status, fresh, "")},
				{"unchanged schedule", entity(subID, current.Status, fresh, unchanged)},
				{"wrong action", entity(subID, current.Status, fresh, `,"scheduled_change":{"action":"pause"}`)},
			}
			if tc.wantCancel {
				// The effective date of the scheduled cancellation must be
				// present and equal to the end of the billing period.
				invalids = append(invalids,
					invalidResponse{"omitted effective date", entity(subID, current.Status, fresh, `,"scheduled_change":{"action":"cancel"}`)},
					invalidResponse{"null effective date", entity(subID, current.Status, fresh, `,"scheduled_change":{"action":"cancel","effective_at":null}`)},
					invalidResponse{"later effective date", entity(subID, current.Status, fresh,
						fmt.Sprintf(`,"scheduled_change":{"action":"cancel","effective_at":%q}`, end.Add(time.Hour).Format(time.RFC3339)))},
				)
			}
			for _, invalid := range invalids {
				t.Run(invalid.name, func(t *testing.T) {
					env.Paddle.Respond(tc.paddleCall, http.StatusOK, invalid.body)
					calls := len(env.Paddle.Requests())
					_, err := change()
					wantCode(t, err, connect.CodeUnavailable)
					if count := len(env.Paddle.Requests()); count != calls+1 {
						t.Fatalf("unconfirmed change sent %d Paddle requests, want 1", count-calls)
					}
					if row, _ := readStored(t); row != before {
						t.Fatalf("subscription row changed: %s", row)
					}
					if count := auditRowCount(t, env, f.AccountID, tc.auditKind); count != 0 {
						t.Fatalf("audit rows = %d, want 0", count)
					}
					var mappings int
					if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM paddle_subscriptions
						WHERE billing_account_id = $1`, f.AccountID).Scan(&mappings); err != nil || mappings != 1 {
						t.Fatalf("subscription mappings = %d, %v, want one", mappings, err)
					}
				})
			}

			env.Paddle.Respond(tc.paddleCall, http.StatusOK, entity(subID, current.Status, fresh, confirmed))
			got, err := change()
			if err != nil || got.GetCancelAtPeriodEnd() != tc.wantCancel || !got.GetCurrentPeriodEnd().AsTime().Equal(end) {
				t.Fatalf("confirmed change = %v, %v, want cancel_at_period_end = %v", got, err, tc.wantCancel)
			}
			after, storedCancel := readStored(t)
			if storedCancel != tc.wantCancel {
				t.Fatalf("stored cancel_at_period_end = %v, want %v", storedCancel, tc.wantCancel)
			}
			if count := auditRowCount(t, env, f.AccountID, tc.auditKind); count != 1 {
				t.Fatalf("audit rows after confirmed change = %d, want 1", count)
			}
			calls := len(env.Paddle.Requests())
			got, err = change()
			if err != nil || got.GetCancelAtPeriodEnd() != tc.wantCancel {
				t.Fatalf("repeated change = %v, %v", got, err)
			}
			if count := len(env.Paddle.Requests()); count != calls {
				t.Fatalf("repeated change sent %d Paddle requests, want 0", count-calls)
			}
			if row, _ := readStored(t); row != after {
				t.Fatalf("repeated change modified subscription row: %s", row)
			}
			if count := auditRowCount(t, env, f.AccountID, tc.auditKind); count != 1 {
				t.Fatalf("audit rows after repeated change = %d, want 1", count)
			}
		})
	}
}

func TestDeleteBillingAccountCancelsPendingCheckout(t *testing.T) {
	t.Parallel()
	t.Run("ambiguous initial 404", func(t *testing.T) {
		testDeleteBillingAccountCancelsPendingCheckout(t, false)
	})
	t.Run("fallback after rollback", func(t *testing.T) {
		testDeleteBillingAccountCancelsPendingCheckout(t, true)
	})
}

func testDeleteBillingAccountCancelsPendingCheckout(t *testing.T, reconcile bool) {
	t.Helper()
	env := testenv.New(t)
	f := newFixture(t, env)
	started, err := env.Credit(f.Owner.ID).StartSubscription(ctx(), connect.NewRequest(&accountsv1.StartSubscriptionRequest{BillingAccountId: f.AccountID}))
	if err != nil {
		t.Fatal(err)
	}
	txnID := started.Msg.GetPaddleTransactionId()
	grantID := newKey(t)
	const remaining = 25 * usd
	now := time.Now().UTC()
	if _, err := env.DB.Pool.Exec(ctx(), `INSERT INTO credit_grants
		(credit_grant_id, billing_account_id, source, original_usd_micros, remaining_usd_micros,
			paddle_transaction_id, create_time, expire_time)
		VALUES ($1, $2, 'manual_top_up', $3, $3, $4, $5, $6)`,
		grantID, f.AccountID, remaining, env.Paddle.NewID("txn"), now, now.AddDate(1, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.Pool.Exec(ctx(), `UPDATE billing_accounts SET balance_usd_micros = $2 WHERE billing_account_id = $1`,
		f.AccountID, remaining); err != nil {
		t.Fatal(err)
	}
	del := func() error {
		_, err := f.Owner.Client.DeleteBillingAccount(ctx(), connect.NewRequest(&accountsv1.DeleteBillingAccountRequest{BillingAccountId: f.AccountID}))
		return err
	}

	get := func() error {
		_, err := f.Owner.Client.GetBillingAccount(ctx(), connect.NewRequest(&accountsv1.GetBillingAccountRequest{BillingAccountId: f.AccountID}))
		return err
	}
	wantIntact := func(t *testing.T) {
		t.Helper()
		if err := get(); err != nil {
			t.Fatalf("billing account after the failed deletion: %v", err)
		}
		var checkouts int
		sub, err := billing.LoadSubscription(ctx(), env.DB.Pool, f.AccountID, false)
		if err != nil || sub.Status != billing.SubscriptionPending || sub.CheckoutTransactionID != txnID {
			t.Fatalf("local subscription = %+v, %v, want pending checkout %q", sub, err, txnID)
		}
		if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM paddle_checkouts WHERE billing_account_id = $1 AND paddle_transaction_id = $2`,
			f.AccountID, txnID).Scan(&checkouts); err != nil || checkouts != 1 {
			t.Fatalf("checkout records after the failed deletion = %d, %v", checkouts, err)
		}
		balance := balanceOf(t, env, f.Owner.ID, f.AccountID)
		grants := balance.GetCreditGrants()
		if balance.GetBalanceUsdMicros() != remaining || len(grants) != 1 || grants[0].GetRemainingUsdMicros() != remaining {
			t.Fatalf("balance after the failed deletion = %v, want one untouched grant", balance)
		}
		if n := auditRowCount(t, env, f.AccountID, api.AuditBillingAccountDeleted); n != 0 {
			t.Fatalf("deletion audits after the failed deletion = %d, want 0", n)
		}
		if entries := ledgerKinds(t, env, f.Owner.ID, f.AccountID); len(entries) != 0 {
			t.Fatalf("ledger after the failed deletion = %v, want no entries", entries)
		}
	}
	path := "/transactions/" + txnID
	if reconcile {
		env.Paddle.Fail("PATCH "+path, &paddletest.Failure{Status: http.StatusServiceUnavailable, Code: "unavailable"})
		wantCode(t, del(), connect.CodeUnavailable)
		wantIntact(t)
		if txn, _ := env.Paddle.Transaction(txnID); txn.Status != paddle.TransactionStatusDraft {
			t.Fatalf("Paddle transaction after the failed deletion = %s", txn.Status)
		}

		env.Paddle.Fail("PATCH "+path, nil)
		injectMemberDeleteFailure(t, env)
		wantCode(t, del(), connect.CodeInternal)
		if txn, _ := env.Paddle.Transaction(txnID); txn.Status != paddle.TransactionStatusCanceled {
			t.Fatalf("Paddle transaction after the rollback = %s, want canceled", txn.Status)
		}
		if _, err := env.DB.Pool.Exec(ctx(), `DROP TRIGGER fail_member_delete ON billing_account_members`); err != nil {
			t.Fatal(err)
		}

		env.Paddle.Fail("PATCH "+path, &paddletest.Failure{Status: http.StatusConflict, Code: "transaction_immutable"})
		for _, failure := range []paddletest.Failure{
			{Status: http.StatusServiceUnavailable, Code: paddle.CodeNotFound},
			{Status: http.StatusNotFound, Code: "unknown"},
		} {
			env.Paddle.Fail("GET "+path, &failure)
			logOffset := len(env.Logs.String())
			wantCode(t, del(), connect.CodeUnavailable)
			wantCancellationLookupLog(t, env, logOffset, "get_checkout_transaction", f.AccountID, "paddle_transaction_id", txnID)
			wantIntact(t)
		}
		env.Paddle.Fail("GET "+path, nil)
		for _, tc := range []struct {
			name string
			body string
			want connect.Code
		}{
			{"empty checkout", `{"data":{}}`, connect.CodeUnavailable},
			{"wrong checkout", `{"data":{"id":"txn_other","status":"canceled"}}`, connect.CodeUnavailable},
			{"wrong checkout paid", `{"data":{"id":"txn_other","status":"paid"}}`, connect.CodeUnavailable},
			{"checkout missing status", fmt.Sprintf(`{"data":{"id":%q}}`, txnID), connect.CodeUnavailable},
			{"checkout unknown status", fmt.Sprintf(`{"data":{"id":%q,"status":"unknown"}}`, txnID), connect.CodeUnavailable},
			{"matching paid checkout", fmt.Sprintf(`{"data":{"id":%q,"status":"paid"}}`, txnID), connect.CodeFailedPrecondition},
			{"matching ready checkout", fmt.Sprintf(`{"data":{"id":%q,"status":"ready"}}`, txnID), connect.CodeFailedPrecondition},
		} {
			t.Run(tc.name, func(t *testing.T) {
				env.Paddle.Respond("GET "+path, http.StatusOK, tc.body)
				defer env.Paddle.Respond("GET "+path, 0, "")

				wantCode(t, del(), tc.want)
				wantIntact(t)
			})
		}
		env.Paddle.Fail("GET "+path, &paddletest.Failure{Status: http.StatusNotFound, Code: paddle.CodeNotFound})
	} else {
		for _, tc := range []struct {
			name     string
			body     string
			truncate bool
		}{
			{name: "empty body"},
			{name: "plain-text body", body: "Not Found"},
			{name: "different code", body: `{"error":{"code":"route_not_found"}}`},
			{name: "unreadable body", truncate: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				patch := "PATCH " + path
				env.Paddle.Respond(patch, http.StatusNotFound, tc.body)
				if tc.truncate {
					env.Paddle.Fail(patch, &paddletest.Failure{Status: http.StatusNotFound, Truncate: true})
				}
				defer env.Paddle.Respond(patch, 0, "")
				defer env.Paddle.Fail(patch, nil)

				before := len(env.Paddle.Requests())
				logOffset := len(env.Logs.String())
				wantCode(t, del(), connect.CodeUnavailable)
				wantCancellationLookupLog(t, env, logOffset, "cancel_checkout_transaction", f.AccountID, "paddle_transaction_id", txnID)
				wantIntact(t)
				if txn, _ := env.Paddle.Transaction(txnID); txn.Status != paddle.TransactionStatusDraft {
					t.Fatalf("Paddle transaction after the failed deletion = %s, want draft", txn.Status)
				}
				requests := env.Paddle.Requests()[before:]
				if len(requests) != 1 || requests[0].Method != http.MethodPatch || requests[0].Path != path {
					t.Fatalf("Paddle requests = %+v, want only the checkout cancellation", requests)
				}
			})
		}
	}

	before := len(env.Paddle.Requests())
	wantCode(t, del(), 0)
	wantCode(t, get(), connect.CodeNotFound)
	wantCode(t, del(), connect.CodeNotFound)
	requests := env.Paddle.Requests()[before:]
	wantRequests := 1
	if reconcile {
		wantRequests = 2
	}
	if len(requests) != wantRequests || requests[0].Method != http.MethodPatch || requests[0].Path != path ||
		requests[0].Body["status"] != string(paddle.TransactionStatusCanceled) {
		t.Fatalf("Paddle requests = %+v, want cancellation for %s and %d total requests", requests, path, wantRequests)
	}
	if reconcile && (requests[1].Method != http.MethodGet || requests[1].Path != path) {
		t.Fatalf("Paddle request after cancellation = %+v, want lookup for %s", requests[1], path)
	}
	if txn, _ := env.Paddle.Transaction(txnID); txn.Status != paddle.TransactionStatusCanceled {
		t.Fatalf("Paddle transaction after the retry = %s, want canceled", txn.Status)
	}
	sub, err := billing.LoadSubscription(ctx(), env.DB.Pool, f.AccountID, false)
	if err != nil || sub.Status != billing.SubscriptionCanceled || sub.CheckoutTransactionID != "" {
		t.Fatalf("local subscription = %+v, %v, want canceled with no checkout reference", sub, err)
	}
	var deleted bool
	var balance int64
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT delete_time IS NOT NULL, balance_usd_micros
		FROM billing_accounts WHERE billing_account_id = $1`, f.AccountID).Scan(&deleted, &balance); err != nil || !deleted || balance != 0 {
		t.Fatalf("billing account after the retry = deleted %t with balance %d, %v; want a soft delete with zero balance", deleted, balance, err)
	}
	wantBillingAccountClosedLogs(t, env, f.AccountID, 1, "", remaining)
	if n := auditRowCount(t, env, f.AccountID, api.AuditBillingAccountDeleted); n != 1 {
		t.Fatalf("deletion audits after the retry = %d, want 1", n)
	}
	var expiries int
	var forfeited int64
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*), COALESCE(sum(amount_usd_micros), 0) FROM ledger_entries
		WHERE billing_account_id = $1 AND credit_grant_id = $2 AND kind = 'expiry'`,
		f.AccountID, grantID).Scan(&expiries, &forfeited); err != nil || expiries != 1 || forfeited != -remaining {
		t.Fatalf("credit forfeiture = %d entries totaling %d, %v; want one entry for %d", expiries, forfeited, err, -remaining)
	}
}

// wantCancellationLookupLog requires a billing_paddle_call_failed warning that was written after
// offset (a len(env.Logs.String()) value recorded before the request) with the exact operation,
// billing account and Paddle identifier, so a record from an earlier case cannot satisfy this one.
func wantCancellationLookupLog(t *testing.T, env *testenv.Env, offset int, operation, accountID, paddleIDField, paddleID string) {
	t.Helper()
	logs := env.Logs.String()
	if offset < 0 || offset > len(logs) {
		t.Fatalf("log offset %d is outside the %d bytes written so far", offset, len(logs))
	}
	if err := checkCancellationLookupLog(logs[offset:], operation, accountID, paddleIDField, paddleID); err != nil {
		t.Fatal(err)
	}
}

// checkCancellationLookupLog parses every JSON log line in logs and succeeds when one is the
// expected record at the WARN level. No record with the same fields, at any level, may hold
// Paddle response detail or credentials.
func checkCancellationLookupLog(logs, operation, accountID, paddleIDField, paddleID string) error {
	found := false
	for line := range strings.SplitSeq(logs, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			continue
		}
		if record["msg"] != "billing_paddle_call_failed" || record["operation"] != operation ||
			record["billing_account_id"] != accountID || record[paddleIDField] != paddleID {
			continue
		}
		if strings.Contains(line, "fake failure") || strings.Contains(line, paddletest.APIKey) {
			return fmt.Errorf("lookup failure log for %s includes Paddle response detail or credentials", operation)
		}
		if record["level"] != "WARN" {
			continue
		}
		found = true
	}
	if !found {
		return fmt.Errorf("no new Paddle failure log for %s", operation)
	}
	return nil
}

func wantBillingAccountClosedLogs(t *testing.T, env *testenv.Env, accountID string, wantCount int, subscriptionID string, forfeited int64) {
	t.Helper()
	count := 0
	for line := range strings.SplitSeq(env.Logs.String(), "\n") {
		if line == "" {
			continue
		}
		var event struct {
			Message              string  `json:"msg"`
			Level                string  `json:"level"`
			BillingAccountID     string  `json:"billing_account_id"`
			PaddleSubscriptionID *string `json:"paddle_subscription_id"`
			ForfeitedUSDMicros   *int64  `json:"forfeited_usd_micros"`
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("decode log record: %v", err)
		}
		if event.Message != "billing_account_closed" || event.BillingAccountID != accountID {
			continue
		}
		count++
		if wantCount > 0 && (event.Level != "INFO" ||
			event.PaddleSubscriptionID == nil || *event.PaddleSubscriptionID != subscriptionID ||
			event.ForfeitedUSDMicros == nil || *event.ForfeitedUSDMicros != forfeited) {
			t.Errorf("close event = %s, want INFO with subscription %q and forfeiture %d", line, subscriptionID, forfeited)
		}
	}
	if count != wantCount {
		t.Fatalf("close events for %s = %d, want %d", accountID, count, wantCount)
	}
}

func wantCancellationReconciledLogs(t *testing.T, env *testenv.Env, accountID, subscriptionID string, wantCount int) {
	t.Helper()
	const message = `"msg":"billing_subscription_cancellation_reconciled"`
	account := fmt.Sprintf(`"billing_account_id":%q`, accountID)
	subscription := fmt.Sprintf(`"paddle_subscription_id":%q`, subscriptionID)
	count := 0
	for line := range strings.SplitSeq(env.Logs.String(), "\n") {
		if !strings.Contains(line, message) || !strings.Contains(line, account) {
			continue
		}
		count++
		if !strings.Contains(line, `"level":"INFO"`) || !strings.Contains(line, subscription) ||
			!strings.Contains(line, `"paddle_error_code":"subscription_update_when_canceled"`) {
			t.Errorf("reconciliation event = %s, want INFO with subscription %q and Paddle rejection code", line, subscriptionID)
		}
	}
	if count != wantCount {
		t.Fatalf("reconciliation events for %s = %d, want %d", accountID, count, wantCount)
	}
}

func injectMemberDeleteFailure(t *testing.T, env *testenv.Env) {
	t.Helper()
	// The member rows are deleted after the cancellation: fail that write.
	for _, stmt := range []string{
		`CREATE FUNCTION fail_member_delete() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected failure'; END $$`,
		`CREATE TRIGGER fail_member_delete BEFORE DELETE ON billing_account_members FOR EACH ROW EXECUTE FUNCTION fail_member_delete()`,
	} {
		if _, err := env.DB.Pool.Exec(ctx(), stmt); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStartSubscriptionReplacesCanceledCheckoutAfterDeleteRollback(t *testing.T) {
	t.Parallel()
	// Both concurrent starts wait for the billing account row lock at once.
	env := testenv.New(t, testenv.WithMinPoolConns(stagedRequestConns))
	f := newFixture(t, env)
	owner := env.Credit(f.Owner.ID)
	admin := env.Credit(f.Admin.ID)
	start := func(ctx context.Context, client accountsv1connect.CreditServiceClient) (string, error) {
		resp, err := client.StartSubscription(ctx, connect.NewRequest(&accountsv1.StartSubscriptionRequest{BillingAccountId: f.AccountID}))
		if err != nil {
			return "", err
		}
		if resp.Msg.GetSubscription().GetStatus() != accountsv1.SubscriptionStatus_SUBSCRIPTION_STATUS_PENDING {
			return "", fmt.Errorf("StartSubscription returned %v, want pending", resp.Msg.GetSubscription())
		}
		return resp.Msg.GetPaddleTransactionId(), nil
	}
	original, err := start(ctx(), owner)
	if err != nil || original == "" {
		t.Fatalf("first start = %q, %v", original, err)
	}

	// Queue both RPCs at the billing account lock before allowing either to proceed.
	concurrentStarts := func() string {
		release := holdAccountRow(t, env, f.AccountID)
		type result struct {
			id  string
			err error
		}
		clients := []accountsv1connect.CreditServiceClient{owner, admin}
		ids := make([]string, len(clients))
		dones := make([]<-chan error, len(clients))
		for i, client := range clients {
			// Each call runs under a fixture-owned context. The deferred stop
			// cancels it and joins the call, also when waitRowLockWaiters
			// fails the test. The holder is released by its own cleanup.
			done, stop := startFixtureRPC(t, lockRPCTimeout, func(ctx context.Context) error {
				id, err := start(ctx, client)
				ids[i] = id
				return err
			})
			defer stop()
			dones[i] = done
		}
		waitRowLockWaiters(t, env, 2)
		release()

		var results []result
		timeout := time.After(lockRPCTimeout)
		for i, done := range dones {
			select {
			case err := <-done:
				results = append(results, result{ids[i], err})
			case <-timeout:
				t.Fatalf("concurrent start %d did not finish within %s after the lock holder committed", i, lockRPCTimeout)
			}
		}
		first, second := results[0], results[1]
		if first.err != nil || second.err != nil || first.id == "" || first.id != second.id {
			t.Fatalf("concurrent starts = (%q, %v), (%q, %v), want the same pending checkout", first.id, first.err, second.id, second.err)
		}
		return first.id
	}
	if got := concurrentStarts(); got != original {
		t.Fatalf("concurrent starts with a payable checkout = %q, want %q", got, original)
	}

	injectMemberDeleteFailure(t, env)
	_, err = f.Owner.Client.DeleteBillingAccount(ctx(), connect.NewRequest(&accountsv1.DeleteBillingAccountRequest{BillingAccountId: f.AccountID}))
	wantCode(t, err, connect.CodeInternal)
	if _, err := f.Owner.Client.GetBillingAccount(ctx(), connect.NewRequest(&accountsv1.GetBillingAccountRequest{BillingAccountId: f.AccountID})); err != nil {
		t.Fatalf("billing account after rollback: %v", err)
	}
	if txn, _ := env.Paddle.Transaction(original); txn.Status != paddle.TransactionStatusCanceled {
		t.Fatalf("Paddle transaction after rollback = %q, want canceled", txn.Status)
	}
	requirePending := func(id string) {
		t.Helper()
		sub, err := billing.LoadSubscription(ctx(), env.DB.Pool, f.AccountID, false)
		if err != nil || sub.Status != billing.SubscriptionPending || sub.CheckoutTransactionID != id {
			t.Fatalf("local subscription = %+v, %v, want pending checkout %q", sub, err, id)
		}
	}
	requirePending(original)
	if _, err := env.DB.Pool.Exec(ctx(), `DROP TRIGGER fail_member_delete ON billing_account_members`); err != nil {
		t.Fatal(err)
	}

	replacement := concurrentStarts()
	if replacement == original {
		t.Fatalf("StartSubscription reused canceled checkout %q", original)
	}
	if txn, _ := env.Paddle.Transaction(replacement); txn.Status != paddle.TransactionStatusDraft {
		t.Fatalf("replacement transaction at Paddle = %q, want draft", txn.Status)
	}
	requirePending(replacement)
	var mappings int
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM paddle_checkouts
		WHERE billing_account_id = $1 AND paddle_transaction_id IN ($2, $3)`, f.AccountID, original, replacement).Scan(&mappings); err != nil || mappings != 2 {
		t.Fatalf("checkout mappings = %d, %v, want both original and replacement", mappings, err)
	}
	if id, err := start(ctx(), owner); err != nil || id != replacement {
		t.Fatalf("repeat start = %q, %v, want %q", id, err, replacement)
	}
	var creates int
	for _, req := range env.Paddle.Requests() {
		if req.Method == http.MethodPost && req.Path == "/transactions" {
			creates++
		}
	}
	if creates != 2 {
		t.Fatalf("Paddle create requests = %d, want one original and one replacement", creates)
	}

	if code := env.Webhook(paddle.EventTransactionCompleted, paddletest.Transaction(paddletest.TransactionData{
		ID: replacement, SubscriptionID: env.Paddle.NewID("sub"), Origin: paddle.OriginWeb,
		PriceID: testenv.PaddlePriceID, SubtotalCents: 1000,
	})); code != http.StatusOK {
		t.Fatalf("replacement payment webhook status = %d, want 200", code)
	}
	sub, err := billing.LoadSubscription(ctx(), env.DB.Pool, f.AccountID, false)
	if err != nil || sub.Status != billing.SubscriptionActive {
		t.Fatalf("local subscription after verified payment = %+v, %v, want active", sub, err)
	}
}

// Paddle cancels the subscription, then a later write of DeleteBillingAccount
// fails and the transaction rolls back. The account stays, and the retry
// completes the deletion after it reads the canceled subscription at Paddle,
// with one cancellation request that Paddle accepted and one forfeiture.
func TestDeleteBillingAccountRetryAfterRollback(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	subID := subscribe(t, env, f)
	del := func() error {
		_, err := f.Owner.Client.DeleteBillingAccount(ctx(), connect.NewRequest(&accountsv1.DeleteBillingAccountRequest{BillingAccountId: f.AccountID}))
		return err
	}
	injectMemberDeleteFailure(t, env)
	wantCode(t, del(), connect.CodeInternal)
	wantBillingAccountClosedLogs(t, env, f.AccountID, 0, "", 0)
	wantCancellationReconciledLogs(t, env, f.AccountID, subID, 0)
	if sub, _ := env.Paddle.Subscription(subID); sub.Status != paddle.SubscriptionStatusCanceled {
		t.Fatalf("Paddle subscription after the failed deletion = %s, want canceled", sub.Status)
	}
	if _, err := f.Owner.Client.GetBillingAccount(ctx(), connect.NewRequest(&accountsv1.GetBillingAccountRequest{BillingAccountId: f.AccountID})); err != nil {
		t.Fatalf("the billing account is gone after the rolled-back deletion: %v", err)
	}
	var status string
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT status FROM subscriptions WHERE billing_account_id = $1`, f.AccountID).Scan(&status); err != nil || status == "canceled" {
		t.Fatalf("local subscription after the rollback = %q, %v; want it unchanged", status, err)
	}
	var expiries int
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM ledger_entries WHERE billing_account_id = $1 AND kind = 'expiry'`, f.AccountID).Scan(&expiries); err != nil || expiries != 0 {
		t.Fatalf("EXPIRY entries after the rollback = %d, %v", expiries, err)
	}

	wantIntact := func(t *testing.T) {
		t.Helper()
		if _, err := f.Owner.Client.GetBillingAccount(ctx(), connect.NewRequest(&accountsv1.GetBillingAccountRequest{BillingAccountId: f.AccountID})); err != nil {
			t.Fatalf("billing account after the failed deletion: %v", err)
		}
		wantBillingAccountClosedLogs(t, env, f.AccountID, 0, "", 0)
		wantCancellationReconciledLogs(t, env, f.AccountID, subID, 0)
		if got := balanceOf(t, env, f.Owner.ID, f.AccountID).GetBalanceUsdMicros(); got != 10*usd {
			t.Fatalf("balance after the failed deletion = %d, want %d", got, 10*usd)
		}
		sub, err := billing.LoadSubscription(ctx(), env.DB.Pool, f.AccountID, false)
		if err != nil || sub.Status != billing.SubscriptionActive || sub.PaddleSubscriptionID != subID {
			t.Fatalf("local subscription = %+v, %v, want active subscription %q", sub, err, subID)
		}
		if n := auditRowCount(t, env, f.AccountID, api.AuditBillingAccountDeleted); n != 0 {
			t.Fatalf("deletion audits after the failed deletion = %d, want 0", n)
		}
	}

	env.Paddle.Fail("GET /subscriptions/", &paddletest.Failure{Status: http.StatusBadRequest, Code: "bad_request"})
	logOffset := len(env.Logs.String())
	wantCode(t, del(), connect.CodeUnavailable)
	wantCancellationLookupLog(t, env, logOffset, "get_subscription", f.AccountID, "paddle_subscription_id", subID)
	wantIntact(t)
	env.Paddle.Fail("GET /subscriptions/", nil)

	for _, tc := range []struct {
		name string
		body string
		want connect.Code
	}{
		{"empty subscription", `{"data":{}}`, connect.CodeUnavailable},
		{"wrong subscription", `{"data":{"id":"sub_other","status":"canceled"}}`, connect.CodeUnavailable},
		{"wrong active subscription", `{"data":{"id":"sub_other","status":"active"}}`, connect.CodeUnavailable},
		{"subscription missing status", fmt.Sprintf(`{"data":{"id":%q}}`, subID), connect.CodeUnavailable},
		{"subscription unknown status", fmt.Sprintf(`{"data":{"id":%q,"status":"unknown"}}`, subID), connect.CodeUnavailable},
		{"matching active subscription", fmt.Sprintf(`{"data":{"id":%q,"status":"active"}}`, subID), connect.CodeFailedPrecondition},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := "GET /subscriptions/" + subID
			env.Paddle.Respond(path, http.StatusOK, tc.body)
			defer env.Paddle.Respond(path, 0, "")

			wantCode(t, del(), tc.want)
			wantIntact(t)
		})
	}

	wantCode(t, del(), connect.CodeInternal)
	wantBillingAccountClosedLogs(t, env, f.AccountID, 0, "", 0)
	wantCancellationReconciledLogs(t, env, f.AccountID, subID, 0)
	if got := balanceOf(t, env, f.Owner.ID, f.AccountID).GetBalanceUsdMicros(); got != 10*usd {
		t.Fatalf("balance after reconciliation rolled back = %d, want %d", got, 10*usd)
	}
	if n := auditRowCount(t, env, f.AccountID, api.AuditBillingAccountDeleted); n != 0 {
		t.Fatalf("deletion audits after reconciliation rolled back = %d, want 0", n)
	}
	if _, err := env.DB.Pool.Exec(ctx(), `DROP TRIGGER fail_member_delete ON billing_account_members`); err != nil {
		t.Fatal(err)
	}

	wantCode(t, del(), 0)
	wantCode(t, del(), connect.CodeNotFound)
	wantBillingAccountClosedLogs(t, env, f.AccountID, 1, subID, 10*usd)
	wantCancellationReconciledLogs(t, env, f.AccountID, subID, 1)
	if n := auditRowCount(t, env, f.AccountID, api.AuditBillingAccountDeleted); n != 1 {
		t.Fatalf("deletion audits after the retry = %d, want 1", n)
	}
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT status FROM subscriptions WHERE billing_account_id = $1`, f.AccountID).Scan(&status); err != nil || status != "canceled" {
		t.Fatalf("local subscription after the retry = %q, %v", status, err)
	}
	var forfeited int64
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*), COALESCE(sum(amount_usd_micros), 0) FROM ledger_entries
		WHERE billing_account_id = $1 AND kind = 'expiry'`, f.AccountID).Scan(&expiries, &forfeited); err != nil || expiries != 1 || forfeited != -10*usd {
		t.Fatalf("EXPIRY entries after the retry = %d totaling %d, %v; want one entry for %d", expiries, forfeited, err, -10*usd)
	}
}

func TestDeleteBillingAccountWaitsForTopUpSettlement(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		timedOut  bool
		eventType string
	}{
		{name: "accepted", eventType: paddle.EventTransactionCompleted},
		{name: "accepted then timed out", timedOut: true, eventType: paddle.EventTransactionCompleted},
		{name: "verified failure after timeout", timedOut: true, eventType: paddle.EventTransactionPaymentFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := testenv.New(t)
			f := newFixture(t, env)
			subID := subscribe(t, env, f)
			del := func() error {
				_, err := f.Owner.Client.DeleteBillingAccount(ctx(), connect.NewRequest(&accountsv1.DeleteBillingAccountRequest{BillingAccountId: f.AccountID}))
				return err
			}
			_, err := env.Credit(f.Owner.ID).CreateTopUp(ctx(), connect.NewRequest(&accountsv1.CreateTopUpRequest{
				BillingAccountId: f.AccountID, IdempotencyKey: newKey(t), AmountUsdMicros: 25 * usd,
			}))
			wantCode(t, err, 0)
			charges := env.Paddle.Charges()
			if len(charges) != 1 {
				t.Fatalf("Paddle charge requests = %d, want 1", len(charges))
			}
			topUpID := paddletest.ChargeTopUpID(charges[0])
			if tc.timedOut {
				// Deletion is blocked by an open charged top-up and later settlement replaces
				// the row, so assert the timeout transition itself before relying on them.
				type topUpRow struct {
					status       billing.TopUpStatus
					reason       billing.FailureReason
					acceptedTime *time.Time
				}
				readRow := func() topUpRow {
					var row topUpRow
					if err := env.DB.Pool.QueryRow(ctx(), `SELECT status, COALESCE(failure_reason, ''), provider_accept_time
						FROM top_ups WHERE billing_account_id = $1 AND top_up_id = $2`, f.AccountID, topUpID).Scan(&row.status, &row.reason, &row.acceptedTime); err != nil {
						t.Fatal(err)
					}
					return row
				}
				before := readRow()
				if before.status != billing.TopUpCharged || before.acceptedTime == nil {
					t.Fatalf("top-up before the timeout = %s accepted at %v, want %s with an accept time", before.status, before.acceptedTime, billing.TopUpCharged)
				}
				env.Clock.Advance(billing.TopUpTimeout + time.Minute)
				if err := env.Billing.TimeOutTopUps(ctx()); err != nil {
					t.Fatal(err)
				}
				after := readRow()
				if after.status != billing.TopUpFailed || after.reason != billing.FailureTimedOut {
					t.Fatalf("top-up after the timeout = %s/%q, want %s/%q", after.status, after.reason, billing.TopUpFailed, billing.FailureTimedOut)
				}
				if after.acceptedTime == nil || !after.acceptedTime.Equal(*before.acceptedTime) {
					t.Fatalf("provider accept time after the timeout = %v, want unchanged %v", after.acceptedTime, *before.acceptedTime)
				}
			}

			wantCode(t, del(), connect.CodeFailedPrecondition)
			if sub, _ := env.Paddle.Subscription(subID); sub.Status != paddle.SubscriptionStatusActive {
				t.Fatalf("Paddle subscription before settlement = %s, want active", sub.Status)
			}
			if got := balanceOf(t, env, f.Owner.ID, f.AccountID).GetBalanceUsdMicros(); got != 10*usd {
				t.Fatalf("balance before settlement = %d, want %d", got, 10*usd)
			}
			wantBillingAccountClosedLogs(t, env, f.AccountID, 0, "", 0)

			txnID := env.Paddle.NewID("txn")
			event := paddletest.Transaction(paddletest.TransactionData{
				ID: txnID, SubscriptionID: subID, Origin: paddle.OriginSubscriptionCharge,
				TopUpID: topUpID, SubtotalCents: 2500,
			})
			// Use separate event IDs for the same transaction to exercise financial deduplication.
			for range 2 {
				if code := env.Webhook(tc.eventType, event); code != http.StatusOK {
					t.Fatalf("%s webhook status = %d, want 200", tc.eventType, code)
				}
			}

			wantStatus, wantReason := billing.TopUpCompleted, billing.FailureReason("")
			wantTransactionID := txnID
			wantCredits := 1
			wantBalance := 35 * usd
			if tc.eventType == paddle.EventTransactionPaymentFailed {
				wantStatus, wantReason = billing.TopUpFailed, billing.FailurePaymentFailed
				wantTransactionID = ""
				wantCredits = 0
				wantBalance = 10 * usd
			}
			if got := balanceOf(t, env, f.Owner.ID, f.AccountID).GetBalanceUsdMicros(); got != wantBalance {
				t.Fatalf("balance after settlement = %d, want %d", got, wantBalance)
			}

			wantCode(t, del(), 0)
			wantCode(t, del(), connect.CodeNotFound)
			wantBillingAccountClosedLogs(t, env, f.AccountID, 1, subID, wantBalance)
			var status billing.TopUpStatus
			var reason billing.FailureReason
			var transactionID string
			if err := env.DB.Pool.QueryRow(ctx(), `SELECT status, COALESCE(failure_reason, ''), COALESCE(paddle_transaction_id, '')
				FROM top_ups WHERE billing_account_id = $1 AND top_up_id = $2`, f.AccountID, topUpID).Scan(&status, &reason, &transactionID); err != nil ||
				status != wantStatus || reason != wantReason || transactionID != wantTransactionID {
				t.Fatalf("retained top-up = %s/%q/%q, %v, want %s/%q/%q", status, reason, transactionID, err, wantStatus, wantReason, wantTransactionID)
			}
			var grants, entries int
			if err := env.DB.Pool.QueryRow(ctx(), `SELECT
				(SELECT count(*) FROM credit_grants WHERE billing_account_id = $1 AND paddle_transaction_id = $2),
				(SELECT count(*) FROM ledger_entries WHERE billing_account_id = $1 AND paddle_transaction_id = $2 AND kind = 'manual_top_up')`,
				f.AccountID, txnID).Scan(&grants, &entries); err != nil || grants != wantCredits || entries != wantCredits {
				t.Fatalf("retained grants/entries = %d/%d, %v, want %d each", grants, entries, err, wantCredits)
			}
			if got := len(env.Paddle.Charges()); got != 1 {
				t.Fatalf("Paddle charge requests after deletion = %d, want 1", got)
			}
		})
	}
}

func TestDeleteBillingAccountTopUpStates(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		status  billing.TopUpStatus
		reason  billing.FailureReason
		timeout bool
		want    connect.Code
	}{
		{name: "queued automatic", status: billing.TopUpPending},
		{name: "charging", status: billing.TopUpCharging, want: connect.CodeFailedPrecondition},
		{name: "unknown", status: billing.TopUpUnknown, want: connect.CodeFailedPrecondition},
		{name: "charged automatic", status: billing.TopUpCharged, want: connect.CodeFailedPrecondition},
		{name: "charged automatic timed out by current worker", status: billing.TopUpCharged, timeout: true, want: connect.CodeFailedPrecondition},
		{name: "timed out automatic without acceptance", status: billing.TopUpFailed, reason: billing.FailureTimedOut},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := testenv.New(t)
			f := newFixture(t, env)
			now := env.Clock.Now()
			topUpID := newKey(t)
			if _, err := env.DB.Pool.Exec(ctx(), `INSERT INTO top_ups
				(top_up_id, billing_account_id, kind, amount_usd_micros, status, failure_reason, create_time, update_time, cap_time, provider_accept_time)
				VALUES ($1, $2, 'auto', $3, $4, NULLIF($5, ''), $6, $6, $6, CASE WHEN $4 = 'charged' THEN $6::timestamptz END)`,
				topUpID, f.AccountID, 25*usd, tc.status, tc.reason, now); err != nil {
				t.Fatal(err)
			}
			if tc.timeout {
				env.Clock.Advance(billing.TopUpTimeout + time.Minute)
				if err := env.Billing.TimeOutTopUps(ctx()); err != nil {
					t.Fatal(err)
				}
				// The delete code alone cannot tell a timed out row from a row the
				// worker skipped, because a charged row also blocks the delete.
				// Verify that the timeout kept the recorded acceptance time.
				var (
					status   billing.TopUpStatus
					reason   *billing.FailureReason
					accepted *time.Time
				)
				if err := env.DB.Pool.QueryRow(ctx(), `SELECT status, failure_reason, provider_accept_time FROM top_ups WHERE top_up_id = $1`,
					topUpID).Scan(&status, &reason, &accepted); err != nil {
					t.Fatal(err)
				}
				if status != billing.TopUpFailed || reason == nil || *reason != billing.FailureTimedOut || accepted == nil || !accepted.Equal(now) {
					t.Fatalf("top-up after timeout = status %q, reason %v, provider_accept_time %v; want failed, %q, %v",
						status, reason, accepted, billing.FailureTimedOut, now)
				}
			}
			_, err := f.Owner.Client.DeleteBillingAccount(ctx(), connect.NewRequest(&accountsv1.DeleteBillingAccountRequest{BillingAccountId: f.AccountID}))
			wantCode(t, err, tc.want)
		})
	}
}

func TestDeleteBillingAccountLogsClosureWithoutSubscriptionOrCredit(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)

	_, err := f.Owner.Client.DeleteBillingAccount(ctx(), connect.NewRequest(&accountsv1.DeleteBillingAccountRequest{BillingAccountId: f.AccountID}))
	wantCode(t, err, 0)
	wantBillingAccountClosedLogs(t, env, f.AccountID, 1, "", 0)
}

// A 2xx answer of Paddle that does not confirm the cancellation (here an empty
// entity and another subscription) fails DeleteBillingAccount with unavailable
// and leaves the account, the subscription and the credit as they were. The
// retry after a confirmed answer completes the deletion.
func TestDeleteBillingAccountRequiresConfirmedCancellation(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	subID := subscribe(t, env, f)
	before := balanceOf(t, env, f.Owner.ID, f.AccountID).GetBalanceUsdMicros()
	del := func() error {
		_, err := f.Owner.Client.DeleteBillingAccount(ctx(), connect.NewRequest(&accountsv1.DeleteBillingAccountRequest{BillingAccountId: f.AccountID}))
		return err
	}
	subscriptionStatus := func() billing.SubscriptionStatus {
		t.Helper()
		var status billing.SubscriptionStatus
		if err := env.DB.Pool.QueryRow(ctx(), `SELECT status FROM subscriptions WHERE billing_account_id = $1`, f.AccountID).Scan(&status); err != nil {
			t.Fatalf("read local subscription: %v", err)
		}
		return status
	}
	statusBefore := subscriptionStatus()
	for name, body := range map[string]string{
		"empty entity":       `{"data":{}}`,
		"other subscription": `{"data":{"id":"sub_other","status":"canceled"}}`,
		"not canceled":       `{"data":{"id":"` + subID + `","status":"active"}}`,
	} {
		env.Paddle.Respond("POST /subscriptions/", http.StatusOK, body)
		wantCode(t, del(), connect.CodeUnavailable)
		if _, err := f.Owner.Client.GetBillingAccount(ctx(), connect.NewRequest(&accountsv1.GetBillingAccountRequest{BillingAccountId: f.AccountID})); err != nil {
			t.Fatalf("%s: the billing account is gone after a failed deletion: %v", name, err)
		}
		if got := balanceOf(t, env, f.Owner.ID, f.AccountID).GetBalanceUsdMicros(); got != before || before == 0 {
			t.Fatalf("%s: balance = %d, want %d (non-zero)", name, got, before)
		}
		if got := subscriptionStatus(); got != statusBefore {
			t.Fatalf("%s: local subscription = %q, want %q (unchanged)", name, got, statusBefore)
		}
	}
	env.Paddle.Respond("POST /subscriptions/", 0, "")
	wantCode(t, del(), 0)
	wantBillingAccountClosedLogs(t, env, f.AccountID, 1, subID, before)
	wantCancellationReconciledLogs(t, env, f.AccountID, subID, 0)
	if sub, _ := env.Paddle.Subscription(subID); sub.Status != paddle.SubscriptionStatusCanceled {
		t.Fatalf("Paddle subscription after the deletion = %s", sub.Status)
	}
}

func TestManualTopUpReplayWindowAcrossAccountLockWaits(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	subscribe(t, env, f)
	admin := env.Credit(f.Admin.ID)
	key := newKey(t)
	topUp := func(ctx context.Context) error {
		_, err := admin.CreateTopUp(ctx, connect.NewRequest(&accountsv1.CreateTopUpRequest{
			BillingAccountId: f.AccountID, IdempotencyKey: key, AmountUsdMicros: 25 * usd,
		}))
		return err
	}
	waitForLock := func(change func(pgx.Tx)) {
		t.Helper()
		if err := raceMembershipChange(t, env, f.AccountID, change, topUp); err != nil {
			t.Fatal(err)
		}
	}
	var lockReleaseTime time.Time
	waitForLock(func(pgx.Tx) {
		env.Clock.Advance(10 * time.Second)
		lockReleaseTime = env.Clock.Now()
	})
	charges := env.Paddle.Charges()
	if len(charges) != 1 {
		t.Fatalf("initial charge count = %d, want 1", len(charges))
	}
	originalID := paddletest.ChargeTopUpID(charges[0])
	var recordedAt time.Time
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT create_time FROM top_ups WHERE top_up_id = $1`, originalID).
		Scan(&recordedAt); err != nil {
		t.Fatal(err)
	}
	wantOneCharge := func() {
		t.Helper()
		charges := env.Paddle.Charges()
		if len(charges) != 1 {
			t.Fatalf("charge count after replay = %d, want 1", len(charges))
		}
		var count int
		var id string
		if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*), min(top_up_id::text) FROM top_ups
			WHERE billing_account_id = $1 AND idempotency_key = $2`, f.AccountID, key).Scan(&count, &id); err != nil {
			t.Fatal(err)
		}
		if count != 1 || id != originalID {
			t.Fatalf("top-ups after replay = %d, first ID = %q, want 1 top-up with original ID %q", count, id, originalID)
		}
	}

	// A retry five seconds before the recording-based deadline still replays.
	// Use at least the lock release time so a backdated row exposes a duplicate charge.
	windowStart := recordedAt
	if windowStart.Before(lockReleaseTime) {
		windowStart = lockReleaseTime
	}
	deadline := windowStart.Add(24 * time.Hour)
	now := env.Clock.Now() // This read advances the clock one tick.
	env.Clock.Advance(deadline.Add(-5*time.Second).Sub(now) - time.Millisecond)
	if err := topUp(ctx()); err != nil {
		t.Fatal(err)
	}
	wantOneCharge()
	if recordedAt.Before(lockReleaseTime) {
		t.Fatalf("recorded time %v predates lock release at %v", recordedAt, lockReleaseTime)
	}
	t.Log("retry near the deadline kept the original top-up and one Paddle call")

	// The same retry still replays when the lock wait crosses the deadline.
	waitForLock(func(pgx.Tx) { env.Clock.Advance(10 * time.Second) })
	wantOneCharge()
	t.Log("retry that waited past the deadline kept the original top-up and one Paddle call")

	// A request that starts after the deadline creates and charges a new top-up.
	if err := topUp(ctx()); err != nil {
		t.Fatal(err)
	}
	charges = env.Paddle.Charges()
	if len(charges) != 2 || paddletest.ChargeTopUpID(charges[1]) == originalID {
		t.Fatalf("expected two charges with distinct top-up IDs, got %+v", charges)
	}
	t.Log("request after the deadline used a different top-up ID and added a second Paddle call")
}

func TestManualTopUp(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	admin := env.Credit(f.Admin.ID)
	topUp := func(key string, amount int64) error {
		_, err := admin.CreateTopUp(ctx(), connect.NewRequest(&accountsv1.CreateTopUpRequest{
			BillingAccountId: f.AccountID, IdempotencyKey: key, AmountUsdMicros: amount,
		}))
		return err
	}
	for name, amount := range map[string]int64{
		"below the minimum": 25*usd - 10_000,
		"above the maximum": 10_000*usd + 10_000,
		"sub-cent":          25*usd + 1,
		"zero":              0,
	} {
		t.Run(name, func(t *testing.T) { wantCode(t, topUp(newKey(t), amount), connect.CodeInvalidArgument) })
	}
	wantCode(t, topUp("not-a-uuid", 25*usd), connect.CodeInvalidArgument)
	wantCode(t, topUp(newKey(t), 25*usd), connect.CodeFailedPrecondition)

	subscribe(t, env, f)
	key := newKey(t)
	if err := topUp(key, 25*usd); err != nil {
		t.Fatal(err)
	}
	if err := topUp(key, 25*usd); err != nil {
		t.Fatalf("retry: %v", err)
	}
	wantCode(t, topUp(key, 30*usd), connect.CodeInvalidArgument)
	// A replay-only retry returns the stored outcome. Without one it is
	// not_found with a detail, which a missing billing account does not have.
	replay := func(accountID, key string) error {
		_, err := admin.CreateTopUp(ctx(), connect.NewRequest(&accountsv1.CreateTopUpRequest{
			BillingAccountId: accountID, IdempotencyKey: key, AmountUsdMicros: 25 * usd, ReplayOnly: true,
		}))
		return err
	}
	if err := replay(f.AccountID, key); err != nil {
		t.Fatalf("replay-only retry: %v", err)
	}
	for name, c := range map[string]struct {
		err     error
		details int
	}{
		"unknown key":             {replay(f.AccountID, newKey(t)), 1},
		"unknown billing account": {replay(newKey(t), key), 0},
	} {
		wantCode(t, c.err, connect.CodeNotFound)
		var connectErr *connect.Error
		if !errors.As(c.err, &connectErr) || len(connectErr.Details()) != c.details {
			t.Fatalf("%s: error = %v, want %d details", name, c.err, c.details)
		}
		if c.details == 0 {
			continue
		}
		value, err := connectErr.Details()[0].Value()
		if err != nil {
			t.Fatal(err)
		}
		detail, ok := value.(*accountsv1.TopUpReplayRejection)
		if !ok || detail.GetReason() != accountsv1.TopUpReplayRejectionReason_TOP_UP_REPLAY_REJECTION_REASON_NOT_AVAILABLE {
			t.Fatalf("%s: detail = %v", name, value)
		}
	}
	charges := env.Paddle.Charges()
	if len(charges) != 1 || paddletest.ChargeAmountCents(charges[0]) != "2500" || charges[0].Body["effective_from"] != "immediately" {
		t.Fatalf("charges = %+v", charges)
	}
	// The credit arrives only with the verified webhook.
	if b := balanceOf(t, env, f.Owner.ID, f.AccountID); b.GetBalanceUsdMicros() != 10*usd {
		t.Fatalf("balance before the webhook = %d", b.GetBalanceUsdMicros())
	}
	txnID := env.Paddle.NewID("txn")
	if code := env.Webhook(paddle.EventTransactionCompleted, paddletest.Transaction(paddletest.TransactionData{
		ID: txnID, Origin: paddle.OriginSubscriptionCharge, TopUpID: paddletest.ChargeTopUpID(charges[0]),
		SubtotalCents: 2500, TaxCents: 250,
	})); code != http.StatusOK {
		t.Fatal(code)
	}
	if b := balanceOf(t, env, f.Owner.ID, f.AccountID); b.GetBalanceUsdMicros() != 35*usd {
		t.Fatalf("balance after the webhook = %d", b.GetBalanceUsdMicros())
	}
	if kinds := ledgerKinds(t, env, f.Viewer.ID, f.AccountID); strings.Join(kinds, ",") != "MANUAL_TOP_UP,SUBSCRIPTION_CREDIT" {
		t.Fatalf("ledger = %v", kinds)
	}

	// Paddle rejects the charge: failed_precondition; Paddle fails:
	// unavailable.
	env.Paddle.FailCharges(&paddletest.Failure{Status: http.StatusBadRequest, Code: paddle.CodePaymentDeclined})
	declined := newKey(t)
	wantCode(t, topUp(declined, 25*usd), connect.CodeFailedPrecondition)
	env.Paddle.FailCharges(nil)
	wantCode(t, topUp(declined, 25*usd), connect.CodeFailedPrecondition)
	env.Paddle.FailCharges(&paddletest.Failure{Status: http.StatusServiceUnavailable, Code: "service_unavailable"})
	wantCode(t, topUp(newKey(t), 25*usd), connect.CodeUnavailable)
	env.Paddle.FailCharges(&paddletest.Failure{Status: http.StatusTooManyRequests, Code: "too_many_requests"})
	limited := newKey(t)
	wantCode(t, topUp(limited, 25*usd), connect.CodeUnavailable)
	// Nothing was charged, so the same key may charge again.
	env.Paddle.FailCharges(nil)
	if err := topUp(limited, 25*usd); err != nil {
		t.Fatalf("retry after a rate limit: %v", err)
	}

	// Invoices list the purchases, newest first, and link to Paddle.
	owner := env.Credit(f.Owner.ID)
	inv, err := owner.ListInvoices(ctx(), connect.NewRequest(&accountsv1.ListInvoicesRequest{BillingAccountId: f.AccountID, PageSize: 1}))
	if err != nil || len(inv.Msg.GetInvoices()) != 1 || inv.Msg.GetInvoices()[0].GetPaddleTransactionId() != txnID ||
		inv.Msg.GetInvoices()[0].GetAmountUsdMicros() != 25*usd || inv.Msg.GetNextPageToken() == "" {
		t.Fatalf("ListInvoices = %v, %v", inv, err)
	}
	next, err := owner.ListInvoices(ctx(), connect.NewRequest(&accountsv1.ListInvoicesRequest{
		BillingAccountId: f.AccountID, PageSize: 1, PageToken: inv.Msg.GetNextPageToken()}))
	if err != nil || len(next.Msg.GetInvoices()) != 1 ||
		next.Msg.GetInvoices()[0].GetKind() != accountsv1.LedgerEntryKind_LEDGER_ENTRY_KIND_SUBSCRIPTION_CREDIT || next.Msg.GetNextPageToken() != "" {
		t.Fatalf("second page = %v, %v", next, err)
	}
	// The fake Paddle API gives an invoice link only for a stored, completed
	// transaction with a total.
	env.Paddle.SetTransaction(paddletest.InvoiceableTransaction(txnID))
	link, err := owner.GetInvoiceUrl(ctx(), connect.NewRequest(&accountsv1.GetInvoiceUrlRequest{BillingAccountId: f.AccountID, PaddleTransactionId: txnID}))
	if err != nil || !strings.Contains(link.Msg.GetInvoiceUrl(), txnID) {
		t.Fatalf("GetInvoiceUrl = %v, %v", link, err)
	}
	_, err = owner.GetInvoiceUrl(ctx(), connect.NewRequest(&accountsv1.GetInvoiceUrlRequest{BillingAccountId: f.AccountID, PaddleTransactionId: "TXN-1"}))
	wantCode(t, err, connect.CodeInvalidArgument)
	other := createAccount(t, f.Outsider, "Other")
	_, err = env.Credit(f.Outsider.ID).GetInvoiceUrl(ctx(), connect.NewRequest(&accountsv1.GetInvoiceUrlRequest{
		BillingAccountId: other.GetBillingAccountId(), PaddleTransactionId: txnID}))
	wantCode(t, err, connect.CodeNotFound)
	env.Paddle.Fail("GET /transactions/", &paddletest.Failure{Status: http.StatusServiceUnavailable, Code: "unavailable"})
	_, err = owner.GetInvoiceUrl(ctx(), connect.NewRequest(&accountsv1.GetInvoiceUrlRequest{BillingAccountId: f.AccountID, PaddleTransactionId: txnID}))
	wantCode(t, err, connect.CodeUnavailable)

	// The invoice link and the Paddle API key never reach the logs.
	logs := env.Logs.String()
	if strings.Contains(logs, "token=secret") || strings.Contains(logs, paddletest.APIKey) || strings.Contains(logs, testenv.PaddleWebhookSecret) {
		t.Fatal("logs hold the invoice link or a Paddle secret")
	}
}

func TestRefundAndSettings(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	subscribe(t, env, f)
	owner := env.Credit(f.Owner.ID)

	auto, err := owner.GetAutoTopUpSettings(ctx(), connect.NewRequest(&accountsv1.GetAutoTopUpSettingsRequest{BillingAccountId: f.AccountID}))
	if err != nil || auto.Msg.GetSettings().GetEnabled() {
		t.Fatalf("default automatic top-up = %v, %v", auto, err)
	}
	for name, s := range map[string]*accountsv1.AutoTopUpSettings{
		"missing":       nil,
		"low threshold": {Enabled: true, ThresholdUsdMicros: 9 * usd, AmountUsdMicros: 25 * usd, MonthlyCapUsdMicros: 25 * usd},
		"low amount":    {Enabled: true, ThresholdUsdMicros: 10 * usd, AmountUsdMicros: 24 * usd, MonthlyCapUsdMicros: 25 * usd},
		"missing cap":   {Enabled: true, ThresholdUsdMicros: 10 * usd, AmountUsdMicros: 25 * usd},
		"high amount":   {Enabled: true, ThresholdUsdMicros: 10 * usd, AmountUsdMicros: 10_000*usd + 10_000, MonthlyCapUsdMicros: 20_000 * usd},
	} {
		_, err := owner.UpdateAutoTopUpSettings(ctx(), connect.NewRequest(&accountsv1.UpdateAutoTopUpSettingsRequest{BillingAccountId: f.AccountID, Settings: s}))
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
	updated, err := owner.UpdateAutoTopUpSettings(ctx(), connect.NewRequest(&accountsv1.UpdateAutoTopUpSettingsRequest{
		BillingAccountId: f.AccountID,
		Settings: &accountsv1.AutoTopUpSettings{Enabled: true, ThresholdUsdMicros: 10 * usd, AmountUsdMicros: 25 * usd,
			MonthlyCapUsdMicros: 100 * usd, ConsecutiveFailures: 7, MonthToDateUsdMicros: 9},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if s := updated.Msg.GetSettings(); !s.GetEnabled() || s.GetMonthlyCapUsdMicros() != 100*usd || s.GetConsecutiveFailures() != 0 || s.GetMonthToDateUsdMicros() != 0 {
		t.Fatalf("updated settings = %v", s)
	}
	// Before 14 days of paid history, enabling an automatic top-up above the
	// new-account limits fails with failed_precondition, while a larger
	// whole-cent amount is still accepted when disabled.
	for name, in := range map[string]*accountsv1.AutoTopUpSettings{
		"new account amount above limit": {Enabled: true, ThresholdUsdMicros: 10 * usd, AmountUsdMicros: 10_000 * usd, MonthlyCapUsdMicros: 20_000 * usd},
		"new account cap above limit":    {Enabled: true, ThresholdUsdMicros: 10 * usd, AmountUsdMicros: 100 * usd, MonthlyCapUsdMicros: 250 * usd},
	} {
		_, err := owner.UpdateAutoTopUpSettings(ctx(), connect.NewRequest(&accountsv1.UpdateAutoTopUpSettingsRequest{BillingAccountId: f.AccountID, Settings: in}))
		if connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Errorf("%s: %v, want failed_precondition", name, err)
		}
	}
	disabledLarge := &accountsv1.AutoTopUpSettings{Enabled: false, ThresholdUsdMicros: 10 * usd, AmountUsdMicros: 15_000 * usd, MonthlyCapUsdMicros: 20_000 * usd}
	if res, err := owner.UpdateAutoTopUpSettings(ctx(), connect.NewRequest(&accountsv1.UpdateAutoTopUpSettingsRequest{BillingAccountId: f.AccountID, Settings: disabledLarge})); err != nil || res.Msg.GetSettings().GetEnabled() || res.Msg.GetSettings().GetAmountUsdMicros() != disabledLarge.GetAmountUsdMicros() {
		t.Errorf("disabled large amount before maturity: %v, %v", res, err)
	}
	// After 14 days from the first recorded paid grant, exactly 10,000 USD is
	// accepted when enabled; a larger whole-cent amount is kept while the
	// setting is disabled.
	env.Clock.Advance(billing.NewAccountMaturityAge)
	for _, tc := range []struct {
		name string
		in   *accountsv1.AutoTopUpSettings
	}{
		{"maximum amount", &accountsv1.AutoTopUpSettings{Enabled: true, ThresholdUsdMicros: 10 * usd, AmountUsdMicros: 10_000 * usd, MonthlyCapUsdMicros: 20_000 * usd}},
		{"disabled large amount", disabledLarge},
	} {
		res, err := owner.UpdateAutoTopUpSettings(ctx(), connect.NewRequest(&accountsv1.UpdateAutoTopUpSettingsRequest{BillingAccountId: f.AccountID, Settings: tc.in}))
		if err != nil || res.Msg.GetSettings().GetEnabled() != tc.in.GetEnabled() || res.Msg.GetSettings().GetAmountUsdMicros() != tc.in.GetAmountUsdMicros() {
			t.Errorf("%s: %v, %v", tc.name, res, err)
		}
	}

	alert, err := owner.GetAlertSettings(ctx(), connect.NewRequest(&accountsv1.GetAlertSettingsRequest{BillingAccountId: f.AccountID}))
	if err != nil || alert.Msg.GetSettings().GetLowBalanceThresholdUsdMicros() != 10*usd {
		t.Fatalf("default alert = %v, %v", alert, err)
	}
	_, err = owner.UpdateAlertSettings(ctx(), connect.NewRequest(&accountsv1.UpdateAlertSettingsRequest{
		BillingAccountId: f.AccountID, Settings: &accountsv1.AlertSettings{LowBalanceThresholdUsdMicros: -10_000}}))
	wantCode(t, err, connect.CodeInvalidArgument)

	// A refund in the Paddle dashboard removes the credit; the balance can
	// go negative, which blocks the deletion.
	var txnID string
	for _, e := range mustLedger(t, env, f) {
		txnID = e.GetPaddleTransactionId()
	}
	// The usage-report API deducts through billing.Deduct.
	if err := env.Billing.InObservedTx(ctx(), func(tx pgx.Tx, observations *billing.TxObservations) error {
		_, err := env.Billing.Deduct(ctx(), tx, observations, billing.Deduction{BillingAccountID: f.AccountID, AmountUSDMicros: 4 * usd})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// The refund of 15 USD is capped at the 10 USD credit of the purchase.
	if code := env.Webhook(paddle.EventAdjustmentCreated, paddletest.Adjustment("adj_1", "refund", "approved", txnID, 1500)); code != http.StatusOK {
		t.Fatal(code)
	}
	if b := balanceOf(t, env, f.Owner.ID, f.AccountID); b.GetBalanceUsdMicros() != -4*usd || len(b.GetCreditGrants()) != 0 {
		t.Fatalf("balance after the refund = %v", b)
	}
	entries := mustLedger(t, env, f)
	if entries[0].GetKind() != accountsv1.LedgerEntryKind_LEDGER_ENTRY_KIND_REFUND || entries[0].GetAmountUsdMicros() != -10*usd ||
		entries[0].GetBalanceAfterUsdMicros() != -4*usd || entries[0].GetPaddleTransactionId() != txnID {
		t.Fatalf("refund entry = %v", entries[0])
	}
	_, err = f.Owner.Client.DeleteBillingAccount(ctx(), connect.NewRequest(&accountsv1.DeleteBillingAccountRequest{BillingAccountId: f.AccountID}))
	wantCode(t, err, connect.CodeFailedPrecondition)
}

func mustLedger(t *testing.T, env *testenv.Env, f fixture) []*accountsv1.LedgerEntry {
	t.Helper()
	resp, err := env.Credit(f.Owner.ID).ListLedgerEntries(ctx(), connect.NewRequest(&accountsv1.ListLedgerEntriesRequest{BillingAccountId: f.AccountID}))
	if err != nil {
		t.Fatal(err)
	}
	return resp.Msg.GetLedgerEntries()
}

// TestListLedgerEntriesExposesChargebackReversal checks that a Paddle
// chargeback reversal restores the credit and that the ledger RPC returns the
// CHARGEBACK_REVERSAL kind.
func TestListLedgerEntriesExposesChargebackReversal(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	subscribe(t, env, f)
	var txnID, grantID string
	for _, e := range mustLedger(t, env, f) {
		txnID = e.GetPaddleTransactionId()
		grantID = e.GetCreditGrantId()
	}
	if txnID == "" || grantID == "" {
		t.Fatalf("purchase entry has no references: txn %q, grant %q", txnID, grantID)
	}
	for _, adj := range []struct{ id, action string }{{"adj_cb", "chargeback"}, {"adj_rev", "chargeback_reverse"}} {
		if code := env.Webhook(paddle.EventAdjustmentCreated, paddletest.Adjustment(adj.id, adj.action, "approved", txnID, 1000)); code != http.StatusOK {
			t.Fatal(code)
		}
	}
	entries := mustLedger(t, env, f)
	if entries[0].GetKind() != accountsv1.LedgerEntryKind_LEDGER_ENTRY_KIND_CHARGEBACK_REVERSAL || entries[0].GetAmountUsdMicros() != 10*usd {
		t.Fatalf("newest entry = %v", entries[0])
	}
	if entries[0].GetPaddleTransactionId() != txnID || entries[0].GetCreditGrantId() != grantID {
		t.Fatalf("reversal references = txn %q, grant %q; want purchase txn %q and grant %q", entries[0].GetPaddleTransactionId(), entries[0].GetCreditGrantId(), txnID, grantID)
	}
}
