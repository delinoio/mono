// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"strings"
	"testing"

	"github.com/delinoio/mono/servers/accounts-api/internal/email"
)

func TestOrganizationLinesRenderNameLiterally(t *testing.T) {
	t.Parallel()
	const name = `Team "A" \ <b>x</b>`
	for _, kind := range []NotificationKind{NotifyOrganizationBlocked, NotifyOrganizationSuspended} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			n := notification{
				BillingAccountID: "acct-1",
				Kind:             kind,
				DedupKey:         "organization/key",
				Details: map[string]string{
					notifyDetailService:          "ownsand",
					notifyDetailOrganizationName: name,
					notifyDetailOrganizationID:   "org-1",
					notifyDetailReason:           string(ReasonNonPositiveBalance),
					notifyDetailSuspendTime:      "2026-01-02T03:04:05Z",
				},
			}
			msg, err := email.NoticeMessage(email.Notice{
				Kind:               email.Kind(kind),
				BillingAccountID:   "acct-1",
				BillingAccountName: "Account",
				To:                 "owner@example.com",
				Link:               email.BillingAccountPath("https://accounts.example.test", "acct-1"),
				Lines:              noticeLines(n),
				IdempotencyKey:     n.DedupKey + "/user",
			})
			if err != nil {
				t.Fatal(err)
			}
			if want := ` "` + name + `" (org-1)`; !strings.Contains(msg.Text, want) {
				t.Errorf("text lacks literal name %q: %s", want, msg.Text)
			}
			if strings.Contains(msg.Text, `\"`) || strings.Contains(msg.Text, `\\`) {
				t.Errorf("text has Go escapes: %s", msg.Text)
			}
			if !strings.Contains(msg.HTML, `&lt;b&gt;x&lt;/b&gt;`) || strings.Contains(msg.HTML, "<b>x</b>") {
				t.Errorf("html does not escape markup: %s", msg.HTML)
			}
			if msg.IdempotencyKey != "organization/key/user" {
				t.Errorf("idempotency key = %q", msg.IdempotencyKey)
			}
		})
	}
}

func TestOrganizationSuspendedLinesReflectSuspensionCause(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		reason      StatusReason
		cause       SuspensionCause
		wantSubject string
		wantAll     []string
		forbidAll   []string
	}{
		{
			name:        "open_dispute_with_positive_balance_reason",
			reason:      ReasonNonPositiveBalance,
			cause:       SuspensionCauseOpenDispute,
			wantSubject: "A linked organization was suspended for a payment dispute",
			wantAll: []string{
				`The OwnSand organization "Acme" (org-1) was suspended immediately because of an open payment dispute.`,
				"At the time of suspension, a recorded purchase on the billing account had an open payment dispute.",
				"Access remains suspended until the payment dispute is resolved, the billing account has an active subscription, and its credit balance is positive.",
			},
			forbidAll: []string{
				"after 3 days of non-payment",
				"0 credits or less",
			},
		},
		{
			name:        "open_dispute_with_inactive_subscription",
			reason:      ReasonNoActiveSubscription,
			cause:       SuspensionCauseOpenDispute,
			wantSubject: "A linked organization was suspended for a payment dispute",
			wantAll: []string{
				`The OwnSand organization "Acme" (org-1) was suspended immediately because of an open payment dispute.`,
				"At the time of suspension, a recorded purchase on the billing account had an open payment dispute and the billing account had no active subscription.",
				"Access remains suspended until the payment dispute is resolved, the billing account has an active subscription, and its credit balance is positive.",
			},
			forbidAll: []string{
				"after 3 days of non-payment",
				"0 credits or less",
			},
		},
		{
			name:        "unreversed_chargeback_non_positive_balance",
			reason:      ReasonNonPositiveBalance,
			cause:       SuspensionCauseUnreversedChargeback,
			wantSubject: "A linked organization was suspended for non-payment",
			wantAll: []string{
				`The OwnSand organization "Acme" (org-1) was suspended immediately because of an unreversed chargeback.`,
				"At the time of suspension, the billing account's credit balance was 0 credits or less and a recorded purchase had an unreversed chargeback.",
				"If the suspension is still active, check the subscription and credit balance to restore access.",
			},
			forbidAll: []string{
				"after 3 days of non-payment",
			},
		},
		{
			name:        "ordinary_non_payment",
			reason:      ReasonNonPositiveBalance,
			cause:       SuspensionCauseNone,
			wantSubject: "A linked organization was suspended for non-payment",
			wantAll: []string{
				`The OwnSand organization "Acme" (org-1) was suspended after 3 days of non-payment.`,
				"At the time of suspension, the billing account's credit balance was 0 credits or less.",
				"If the suspension is still active, check the subscription and credit balance to restore access.",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			details := map[string]string{
				notifyDetailService:          "ownsand",
				notifyDetailOrganizationName: "Acme",
				notifyDetailOrganizationID:   "org-1",
				notifyDetailReason:           string(tc.reason),
				notifyDetailSuspendTime:      "2026-01-02T03:04:05Z",
			}
			if tc.cause != SuspensionCauseNone {
				details[notifyDetailSuspensionCause] = string(tc.cause)
			}
			n := notification{
				BillingAccountID: "acct-1",
				Kind:             NotifyOrganizationSuspended,
				DedupKey:         "organization_suspended/key",
				Details:          details,
			}
			msg, err := email.NoticeMessage(email.Notice{
				Kind:               email.Kind(n.Kind),
				BillingAccountID:   n.BillingAccountID,
				BillingAccountName: "Account",
				To:                 "owner@example.com",
				Subject:            noticeSubject(n),
				Link:               email.BillingAccountPath("https://accounts.example.test", n.BillingAccountID),
				Lines:              noticeLines(n),
				IdempotencyKey:     n.DedupKey + "/user",
			})
			if err != nil {
				t.Fatal(err)
			}
			if msg.Subject != tc.wantSubject {
				t.Errorf("subject = %q, want %q", msg.Subject, tc.wantSubject)
			}
			for _, want := range tc.wantAll {
				if !strings.Contains(msg.Text, want) {
					t.Errorf("text lacks %q:\n%s", want, msg.Text)
				}
			}
			for _, forbid := range tc.forbidAll {
				if strings.Contains(msg.Text, forbid) || strings.Contains(msg.HTML, forbid) {
					t.Errorf("body unexpectedly contains %q:\n%s", forbid, msg.Text)
				}
			}
		})
	}
}
