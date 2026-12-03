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
