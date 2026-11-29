// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"strings"
	"testing"

	"github.com/delinoio/mono/servers/accounts-api/internal/email"
)

func TestNewestInvitationTokenRejectsMalformedNewestEmail(t *testing.T) {
	t.Parallel()

	const addr = "invitee@example.com"
	const olderToken = "bai_older"
	for _, tc := range []struct {
		name string
		link string
		want string
	}{
		{"missing link", "", "has no acceptance link"},
		{"empty token", email.InvitationLink(WebOrigin, ""), "has an empty token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sender := email.NewFake()
			invitation := email.Invitation{
				To:   addr,
				Link: email.InvitationLink(WebOrigin, olderToken),
			}
			older, err := email.InvitationMessage(invitation)
			if err != nil {
				t.Fatal(err)
			}
			if err := sender.Send(t.Context(), older); err != nil {
				t.Fatal(err)
			}
			env := Env{t: t, Email: sender}
			if got := env.InvitationToken(addr); got != olderToken {
				t.Fatalf("token before the second email = %q, want %q", got, olderToken)
			}

			invitation.Link = tc.link
			newest, err := email.InvitationMessage(invitation)
			if err != nil {
				t.Fatal(err)
			}
			if err := sender.Send(t.Context(), newest); err != nil {
				t.Fatal(err)
			}
			token, err := newestInvitationToken(sender.Messages(), addr)
			if token != "" || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("newest invitation = (%q, %v), want no token and an error containing %q", token, err, tc.want)
			}
		})
	}
}
