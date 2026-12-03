// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/directory"
	"github.com/delinoio/mono/servers/accounts-api/internal/email"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
)

func organizationNoticeFixture(t *testing.T) (*fixture, string, string) {
	t.Helper()
	f := newFixture(t)
	account := f.account()
	f.activate(account)
	f.credit(account, 1000)
	org := f.link(account, "Team")
	f.execResendSQL(`INSERT INTO credit_settings (billing_account_id, low_balance_threshold_usd_micros, update_time)
		VALUES ($1, 0, $2)`, account, f.clock.Now())
	f.deduct(account, 10*usd)
	f.wantStatus(org, StatusBlocked, ReasonNonPositiveBalance)
	return f, account, org
}

func (f *fixture) organizationNotice(account string, kind NotificationKind) (id, key string) {
	f.t.Helper()
	err := f.db.Pool.QueryRow(ctx(), `SELECT notification_id::text, dedup_key FROM billing_notifications
		WHERE billing_account_id = $1 AND kind = $2 ORDER BY create_time DESC LIMIT 1`, account, kind).Scan(&id, &key)
	if err != nil {
		f.t.Fatal(err)
	}
	return id, key
}

func TestOrganizationNoticeSuppressedAfterRecovery(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"queued block", "queued suspension", "retry", "profile lookup", "later block"} {
		t.Run(scenario, func(t *testing.T) {
			f, account, org := organizationNoticeFixture(t)
			admin, owner := f.resendRecipients(account)
			kind := NotifyOrganizationBlocked
			provider := &notificationProvider{clock: f.clock}
			var keys, receipts []string
			var attempts int
			_, firstKey := f.organizationNotice(account, kind)
			if scenario == "retry" {
				provider.responses = map[string][]providerResponse{
					firstKey + "/" + admin: {{http.StatusServiceUnavailable, `{"name":"internal_server_error"}`}},
				}
			}
			logs := f.useNotificationProvider(provider)
			deliver := func() {
				t.Helper()
				if err := f.s.DeliverNotifications(ctx()); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "queued suspension" || scenario == "retry" {
				deliver()
				keys = append(keys, firstKey+"/"+admin, firstKey+"/"+owner)
				if scenario == "queued suspension" {
					f.clock.Advance(SuspendAfter)
					if err := f.s.SuspendDue(ctx(), SuspendFilter{}); err != nil {
						t.Fatal(err)
					}
					f.wantStatus(org, StatusSuspended, ReasonNonPositiveBalance)
					kind = NotifyOrganizationSuspended
				} else {
					receipts = []string{owner}
					attempts = 1
					f.clock.Advance(time.Minute)
				}
			}
			id, key := f.organizationNotice(account, kind)
			if err := f.manualTopUp(account, topUpKey); err != nil {
				t.Fatal(err)
			}
			charges := f.paddle.Charges()
			if len(charges) != 1 {
				t.Fatalf("Paddle charges = %d, want one", len(charges))
			}
			recoverOrganization := func() {
				t.Helper()
				if code := f.webhook(paddle.EventTransactionCompleted, paddletest.Transaction(paddletest.TransactionData{
					ID: f.paddle.NewID("txn"), Origin: paddle.OriginSubscriptionCharge,
					TopUpID: paddletest.ChargeTopUpID(charges[0]), SubtotalCents: 2500,
				})); code != http.StatusOK {
					t.Fatalf("top-up webhook status = %d", code)
				}
				f.wantStatus(org, StatusAllowed, ReasonNone)
			}
			if scenario == "profile lookup" {
				f.s.directory = notificationDirectoryFunc(func(ctx context.Context, userID string) (directory.User, error) {
					recoverOrganization()
					return f.dir.User(ctx, userID)
				})
			} else {
				recoverOrganization()
			}
			var laterID string
			if scenario == "later block" {
				f.clock.Advance(time.Second)
				f.deduct(account, 25*usd)
				f.wantStatus(org, StatusBlocked, ReasonNonPositiveBalance)
				var laterKey string
				laterID, laterKey = f.organizationNotice(account, kind)
				if laterID == id || laterKey == key {
					t.Fatal("later block reused the earlier notice")
				}
				keys = append(keys, laterKey+"/"+admin, laterKey+"/"+owner)
			}
			deliver()
			provider.assertKeys(t, keys...)
			if st := f.noticeState(id); !st.Abandoned || st.Sent || st.Attempts != attempts || !slices.Equal(st.Recipients, receipts) {
				t.Fatalf("old notice = %+v, want abandoned with attempts %d and receipts %v", st, attempts, receipts)
			}
			if !strings.Contains(logs.String(), `"reason":"organization_block_not_current"`) {
				t.Fatal("missing suppression log for previous organization block")
			}
			if laterID != "" {
				if st := f.noticeState(laterID); !st.Sent || st.Abandoned || st.Attempts != 1 ||
					!slices.Equal(st.Recipients, []string{admin, owner}) {
					t.Fatalf("later notice = %+v, want one successful attempt for both recipients", st)
				}
			}
		})
	}
}

func TestOrganizationNoticeValidationFailure(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"initial read", "final read", "canceled"} {
		t.Run(scenario, func(t *testing.T) {
			f, account, _ := organizationNoticeFixture(t)
			id, key := f.organizationNotice(account, NotifyOrganizationBlocked)
			admin, owner := f.resendRecipients(account)
			provider := &notificationProvider{clock: f.clock}
			f.useNotificationProvider(provider)
			passCtx, cancel := context.WithCancel(t.Context())
			defer cancel()
			breakRead := func() {
				f.execResendSQL("ALTER TABLE organization_links RENAME COLUMN blocked_since TO unavailable_blocked_since")
			}
			if scenario == "initial read" {
				breakRead()
			} else {
				f.s.directory = notificationDirectoryFunc(func(ctx context.Context, userID string) (directory.User, error) {
					user, err := f.dir.User(ctx, userID)
					if scenario == "canceled" {
						cancel()
					} else {
						breakRead()
					}
					return user, err
				})
			}
			var wantErr error
			wantAttempts := 1
			if scenario == "canceled" {
				wantErr = context.Canceled
				wantAttempts = 0
			}
			if err := f.s.DeliverNotifications(passCtx); !errors.Is(err, wantErr) {
				t.Fatalf("delivery error = %v, want %v", err, wantErr)
			}
			provider.assertKeys(t)
			if st := f.noticeState(id); st.Sent || st.Abandoned || st.Attempts != wantAttempts || len(st.Recipients) != 0 ||
				!st.Next.Equal(f.clock.Now().Add(time.Minute)) {
				t.Fatalf("pending notice after validation failure = %+v", st)
			}
			if scenario != "canceled" {
				f.execResendSQL("ALTER TABLE organization_links RENAME COLUMN unavailable_blocked_since TO blocked_since")
			}
			f.s.directory = f.dir
			f.clock.Advance(time.Minute)
			if err := f.s.DeliverNotifications(t.Context()); err != nil {
				t.Fatal(err)
			}
			provider.assertKeys(t, key+"/"+admin, key+"/"+owner)
			if st := f.noticeState(id); !st.Sent || st.Abandoned || st.Attempts != wantAttempts+1 ||
				!slices.Equal(st.Recipients, []string{admin, owner}) {
				t.Fatalf("notice after validation recovered = %+v", st)
			}
		})
	}
}

func TestOrganizationNoticesStayEligibleDuringSameBlock(t *testing.T) {
	t.Parallel()
	f, account, org := organizationNoticeFixture(t)
	admin, owner := f.resendRecipients(account)
	_, blockKey := f.organizationNotice(account, NotifyOrganizationBlocked)
	f.clock.Advance(SuspendAfter)
	if err := f.s.SuspendDue(ctx(), SuspendFilter{}); err != nil {
		t.Fatal(err)
	}
	f.wantStatus(org, StatusSuspended, ReasonNonPositiveBalance)
	_, suspensionKey := f.organizationNotice(account, NotifyOrganizationSuspended)

	provider := &notificationProvider{clock: f.clock}
	f.useNotificationProvider(provider)
	for range 2 {
		if err := f.s.DeliverNotifications(ctx()); err != nil {
			t.Fatal(err)
		}
	}
	provider.assertKeys(t, blockKey+"/"+admin, blockKey+"/"+owner, suspensionKey+"/"+admin, suspensionKey+"/"+owner)
}

func TestOrganizationNoticeDescribesTransitionAfterRecovery(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		kind    NotificationKind
		subject string
		event   string
	}{
		{NotifyOrganizationBlocked, "A linked organization was blocked for non-payment", "was blocked because"},
		{NotifyOrganizationSuspended, "A linked organization was suspended for non-payment", "was suspended after 3 days of unpaid billing"},
	} {
		t.Run(string(test.kind), func(t *testing.T) {
			f, account, org := organizationNoticeFixture(t)
			blocked := f.wantStatus(org, StatusBlocked, ReasonNonPositiveBalance)
			if test.kind == NotifyOrganizationSuspended {
				if err := f.s.DeliverNotifications(ctx()); err != nil {
					t.Fatal(err)
				}
				f.clock.Advance(SuspendAfter)
				if err := f.s.SuspendDue(ctx(), SuspendFilter{}); err != nil {
					t.Fatal(err)
				}
				f.wantStatus(org, StatusSuspended, ReasonNonPositiveBalance)
			}

			id, key := f.organizationNotice(account, test.kind)
			admin, _ := f.resendRecipients(account)
			adminKey := key + "/" + admin
			provider := &notificationProvider{clock: f.clock}
			f.useNotificationProvider(provider)
			f.s.email = &hookSender{next: f.s.email, before: func(_ context.Context, msg email.Message) error {
				if msg.IdempotencyKey != adminKey {
					t.Fatalf("unexpected send after recovery: %s", msg.IdempotencyKey)
				}
				// The worker has completed its final eligibility read.
				f.credit(account, 2500)
				f.wantStatus(org, StatusAllowed, ReasonNone)
				return nil
			}}
			if err := f.s.DeliverNotifications(ctx()); err != nil {
				t.Fatal(err)
			}
			provider.assertKeys(t, adminKey)
			if st := f.noticeState(id); !st.Abandoned || st.Sent || st.Attempts != 0 || !slices.Equal(st.Recipients, []string{admin}) {
				t.Fatalf("notice after recovery = %+v, want abandoned with the first receipt only", st)
			}

			provider.mu.Lock()
			payload := provider.accepted[adminKey].payload
			provider.mu.Unlock()
			var msg struct {
				Subject string `json:"subject"`
				Text    string `json:"text"`
				HTML    string `json:"html"`
			}
			if err := json.Unmarshal(payload, &msg); err != nil {
				t.Fatal(err)
			}
			if msg.Subject != test.subject {
				t.Errorf("subject = %q, want %q", msg.Subject, test.subject)
			}
			for _, body := range []string{msg.Text, html.UnescapeString(msg.HTML)} {
				for _, want := range []string{`OwnSand organization "Team" (` + org + ")", test.event, "the credit balance of the billing account was $0.00 or less"} {
					if !strings.Contains(body, want) {
						t.Errorf("body lacks %q: %s", want, body)
					}
				}
				if test.kind == NotifyOrganizationBlocked {
					want := "At the time of the block, suspension was scheduled for " + blocked.SuspendTime.UTC().Format("January 2, 2006 15:04 UTC")
					if !strings.Contains(body, want) {
						t.Errorf("body lacks original schedule %q: %s", want, body)
					}
				}
			}
		})
	}
}

func TestOrganizationNoticeLegacyPayloadConflict(t *testing.T) {
	t.Parallel()
	f, account, _ := organizationNoticeFixture(t)
	id, key := f.organizationNotice(account, NotifyOrganizationBlocked)
	admin, owner := f.resendRecipients(account)
	provider := &notificationProvider{clock: f.clock}
	logs := f.useNotificationProvider(provider)

	// Simulate an accepted pre-deployment payload with no local receipt.
	legacy := email.Message{
		Kind:             email.KindOrganizationBlocked,
		To:               admin + "@example.com",
		Subject:          "A linked organization is blocked for non-payment",
		Text:             "The OwnSand organization is blocked.",
		HTML:             "<p>The OwnSand organization is blocked.</p>",
		IdempotencyKey:   key + "/" + admin,
		BillingAccountID: account,
	}
	if err := f.s.email.Send(ctx(), legacy); err != nil {
		t.Fatal(err)
	}
	if err := f.s.DeliverNotifications(ctx()); err != nil {
		t.Fatal(err)
	}
	provider.assertKeys(t, key+"/"+admin, key+"/"+admin, key+"/"+owner)
	if st := f.noticeState(id); !st.Sent || st.Abandoned || st.Attempts != 1 || !slices.Equal(st.Recipients, []string{admin, owner}) {
		t.Fatalf("notice after retry = %+v, want one completed attempt with both receipts", st)
	}
	if !strings.Contains(logs.String(), `"reason":"idempotency_payload_conflict"`) {
		t.Fatal("missing skip log for legacy payload conflict")
	}
}

// TestOrganizationNoticeValidationFailureKeepsRecipientFailure covers a final
// organization-status read that fails after an earlier recipient already
// failed: the attempt is still retried, and the failure record keeps the first
// recipient failure, the failed recipient count and the read error.
func TestOrganizationNoticeValidationFailureKeepsRecipientFailure(t *testing.T) {
	t.Parallel()
	f, account, _ := organizationNoticeFixture(t)
	id, key := f.organizationNotice(account, NotifyOrganizationBlocked)
	admin, owner := f.resendRecipients(account)
	provider := &notificationProvider{
		clock: f.clock,
		responses: map[string][]providerResponse{
			key + "/" + admin: {{http.StatusServiceUnavailable, `{"name":"internal_server_error"}`}},
		},
	}
	logs := f.useNotificationProvider(provider)
	lookups := 0
	f.s.directory = notificationDirectoryFunc(func(ctx context.Context, userID string) (directory.User, error) {
		user, err := f.dir.User(ctx, userID)
		lookups++
		if lookups == 2 {
			// Break the final read that precedes the second recipient's send.
			f.execResendSQL("ALTER TABLE organization_links RENAME COLUMN blocked_since TO unavailable_blocked_since")
		}
		return user, err
	})
	if err := f.s.DeliverNotifications(ctx()); err != nil {
		t.Fatal(err)
	}
	provider.assertKeys(t, key+"/"+admin)
	if st := f.noticeState(id); st.Sent || st.Abandoned || st.Attempts != 1 || len(st.Recipients) != 0 ||
		!st.Next.Equal(f.clock.Now().Add(time.Minute)) {
		t.Fatalf("pending notice after failures = %+v", st)
	}
	out := logs.String()
	if !strings.Contains(out, `"failed_recipients":1`) {
		t.Fatalf("log lacks the failed recipient count: %s", out)
	}
	if !strings.Contains(out, "read organization block period") {
		t.Fatalf("log lacks the validation read error: %s", out)
	}
	if !strings.Contains(out, "email acceptance could not be confirmed") {
		t.Fatalf("log lacks the first recipient failure: %s", out)
	}
	f.execResendSQL("ALTER TABLE organization_links RENAME COLUMN unavailable_blocked_since TO blocked_since")
	f.s.directory = f.dir
	f.clock.Advance(time.Minute)
	if err := f.s.DeliverNotifications(ctx()); err != nil {
		t.Fatal(err)
	}
	provider.assertKeys(t, key+"/"+admin, key+"/"+admin, key+"/"+owner)
	if st := f.noticeState(id); !st.Sent || st.Attempts != 2 || !slices.Equal(st.Recipients, []string{admin, owner}) {
		t.Fatalf("notice after recovery = %+v", st)
	}
}
