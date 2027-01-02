// SPDX-License-Identifier: FSL-1.1-ALv2

package email

import (
	"strings"
	"testing"
)

func TestNoticeMessage(t *testing.T) {
	t.Parallel()
	msg, err := NoticeMessage(Notice{
		Kind:               KindLowBalance,
		BillingAccountID:   "acct-1",
		BillingAccountName: `<b>Team</b>`,
		To:                 "owner@example.com",
		Link:               BillingAccountPath("https://accounts.example.test/", "acct-1"),
		Lines:              []string{"Your recorded balance fell to $5.00, below the alert threshold of $10.00."},
		IdempotencyKey:     "low_balance/acct-1/1/owner",
	})
	if err != nil {
		t.Fatal(err)
	}
	if msg.Kind != KindLowBalance || msg.IdempotencyKey != "low_balance/acct-1/1/owner" || msg.BillingAccountID != "acct-1" {
		t.Fatalf("message = %+v", msg)
	}
	if msg.Subject != "Your Delino credit balance fell below its alert threshold" {
		t.Fatalf("subject = %q", msg.Subject)
	}
	if !strings.Contains(msg.Text, "https://accounts.example.test/billing/acct-1") || !strings.Contains(msg.Text, "$5.00") {
		t.Fatalf("text = %s", msg.Text)
	}
	const reason = "You are receiving this email because you are an owner or admin of the billing account."
	if !strings.Contains(msg.Text, reason) || !strings.Contains(msg.HTML, reason) {
		t.Fatalf("bodies miss the reason for the email:\n%s\n%s", msg.Text, msg.HTML)
	}
	if strings.Contains(msg.HTML, "<b>Team</b>") || !strings.Contains(msg.HTML, "&lt;b&gt;Team&lt;/b&gt;") {
		t.Fatalf("html does not escape the name: %s", msg.HTML)
	}
	if _, err := NoticeMessage(Notice{Kind: KindInvitation}); err == nil {
		t.Fatal("invitation kind accepted as a notice")
	}
	override, err := NoticeMessage(Notice{
		Kind:               KindOrganizationSuspended,
		BillingAccountID:   "acct-1",
		BillingAccountName: "Team",
		To:                 "owner@example.com",
		Subject:            "A linked organization was suspended for a payment dispute",
		Link:               BillingAccountPath("https://accounts.example.test", "acct-1"),
		Lines:              []string{"Suspended immediately."},
		IdempotencyKey:     "org/key/owner",
	})
	if err != nil {
		t.Fatal(err)
	}
	if override.Subject != "A linked organization was suspended for a payment dispute" {
		t.Fatalf("override subject = %q", override.Subject)
	}
	if _, err := NoticeMessage(Notice{Kind: KindInvitation, Subject: "custom"}); err == nil {
		t.Fatal("unknown kind with subject override accepted")
	}
}
