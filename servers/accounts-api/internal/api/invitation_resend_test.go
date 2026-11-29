// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/api"
	"github.com/delinoio/mono/servers/accounts-api/internal/email"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

func TestInvitationResendRecovery(t *testing.T) {
	t.Parallel()

	const (
		address         = "resend-guest@example.com"
		providerDetails = "provider-only-text"
		pending         = accountsv1.InvitationState_INVITATION_STATE_PENDING
		accepted        = accountsv1.InvitationState_INVITATION_STATE_ACCEPTED
	)
	type attempt struct {
		key  string
		body []byte
	}
	for _, tc := range []struct {
		name         string
		replies      []int // Zero closes the connection without a response.
		acceptDuring int   // One-based attempt number.
		revoke       bool
		expire       bool
		wantResponse accountsv1.InvitationState
		wantPending  bool
	}{
		{name: "lost response then acknowledged", replies: []int{0, http.StatusOK}, wantResponse: pending, wantPending: true},
		{name: "accepted before replay", replies: []int{0}, acceptDuring: 1, wantResponse: accepted},
		{name: "accepted while replay loses response", replies: []int{0, 0}, acceptDuring: 2, wantResponse: accepted},
		{name: "both responses lost", replies: []int{0, 0}, wantPending: true},
		{name: "replay rejected after lost response", replies: []int{0, http.StatusUnprocessableEntity}, wantPending: true},
		{name: "acknowledgements lack ID", replies: []int{http.StatusNoContent, http.StatusNoContent}, wantPending: true},
		{name: "manually revoked before replay", replies: []int{0}, revoke: true},
		{name: "expired before replay", replies: []int{0}, expire: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var attempts []attempt
			logical := make(map[string][]byte)
			var duringSend func(int, string, string)
			ready := make(chan struct{})
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				<-ready
				if r.Method != http.MethodPost || r.URL.Path != "/emails" {
					t.Errorf("unexpected provider request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read provider request: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				key := r.Header.Get("Idempotency-Key")
				mu.Lock()
				attempts = append(attempts, attempt{key, body})
				n := len(attempts)
				original, seen := logical[key]
				if !seen {
					logical[key] = body
				}
				mu.Unlock()
				if n > len(tc.replies) || n > 1 && (!seen || !bytes.Equal(original, body)) {
					t.Error("unexpected provider attempt or a replay with a different key or body")
					w.WriteHeader(http.StatusConflict)
					return
				}

				if n == tc.acceptDuring || n == 1 && (tc.revoke || tc.expire) {
					duringSend(n, key, resendInvitationText(t, body))
				}
				switch status := tc.replies[n-1]; status {
				case 0:
					conn, _, err := http.NewResponseController(w).Hijack()
					if err != nil {
						t.Errorf("drop provider response: %v", err)
						return
					}
					_ = conn.Close()
				case http.StatusOK:
					_, _ = io.WriteString(w, `{"id":"original-email"}`)
				case http.StatusUnprocessableEntity:
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(status)
					_, _ = io.WriteString(w, `{"name":"validation_error","message":"`+providerDetails+`"}`)
				default:
					w.WriteHeader(status)
				}
			}))
			t.Cleanup(provider.Close)
			env := testenv.NewWithResend(t, provider.URL)
			owner := newPerson(env, "resend-owner")
			guest := newPerson(env, "resend-guest")
			env.Directory.Set(guest.ID, directoryUser(address))
			accountID := createAccount(t, owner, "Resend Recovery").GetBillingAccountId()
			duringSend = func(n int, key, text string) {
				switch {
				case n == tc.acceptDuring:
					token, err := tokenOf(email.Message{Text: text})
					if err != nil {
						t.Error(err)
						return
					}
					if _, err := accept(guest, token); err != nil {
						t.Errorf("accept during provider attempt: %v", err)
					}
				case tc.revoke:
					_, err := owner.Client.RevokeInvitation(ctx(), connect.NewRequest(&accountsv1.RevokeInvitationRequest{
						BillingAccountId: accountID, InvitationId: strings.TrimPrefix(key, "invitation/"),
					}))
					if err != nil {
						t.Errorf("revoke during provider attempt: %v", err)
					}
				case tc.expire:
					env.Clock.Advance(api.InvitationLifetime)
				}
			}
			close(ready)

			request := &accountsv1.CreateInvitationRequest{BillingAccountId: accountID, Email: address, Role: roleViewer}
			resp, err := owner.Client.CreateInvitation(ctx(), connect.NewRequest(request))
			mu.Lock()
			captures, logicalCount := append([]attempt(nil), attempts...), len(logical)
			mu.Unlock()
			if len(captures) != len(tc.replies) || logicalCount != 1 {
				t.Fatalf("provider attempts = %d, logical sends = %d, want %d attempts and one logical send", len(captures), logicalCount, len(tc.replies))
			}
			invitationID, ok := strings.CutPrefix(captures[0].key, "invitation/")
			if !ok || invitationID == "" {
				t.Fatal("provider key did not contain an invitation ID")
			}
			token, tokenErr := tokenOf(email.Message{Text: resendInvitationText(t, captures[0].body)})
			if tokenErr != nil {
				t.Fatal(tokenErr)
			}

			if tc.wantResponse != 0 {
				if err != nil {
					t.Fatalf("CreateInvitation: %v", err)
				}
				if inv := resp.Msg.GetInvitation(); inv.GetInvitationId() != invitationID || inv.GetState() != tc.wantResponse {
					t.Errorf("CreateInvitation did not return the original %s invitation", tc.wantResponse)
				}
			} else {
				wantCode(t, err, connect.CodeUnavailable)
				if !strings.Contains(err.Error(), "could not be confirmed") ||
					strings.Contains(err.Error(), "remains pending") != tc.wantPending {
					t.Errorf("unexpected CreateInvitation message: %v", err)
				}
			}

			if tc.wantPending {
				list, err := owner.Client.ListInvitations(ctx(), connect.NewRequest(&accountsv1.ListInvitationsRequest{BillingAccountId: accountID}))
				if err != nil {
					t.Fatal(err)
				}
				if invitations := list.Msg.GetInvitations(); len(invitations) != 1 || invitations[0].GetInvitationId() != invitationID {
					t.Error("ListInvitations did not return only the original invitation")
				}
				_, err = owner.Client.CreateInvitation(ctx(), connect.NewRequest(request))
				wantCode(t, err, connect.CodeAlreadyExists)
				if _, err := accept(guest, token); err != nil {
					t.Fatalf("accept the original invitation: %v", err)
				}
			} else if tc.revoke || tc.expire {
				_, err := accept(guest, token)
				wantCode(t, err, connect.CodeFailedPrecondition)
			}

			wantMembers, wantAccepted, wantRevoked := 1, 0, 0
			if tc.wantPending || tc.acceptDuring != 0 {
				wantMembers, wantAccepted = 2, 1
			}
			if tc.revoke {
				wantRevoked = 1
			}
			if got := memberRowCount(t, env, accountID); got != wantMembers {
				t.Errorf("member rows = %d, want %d", got, wantMembers)
			}
			if rows := invitationRows(t, env, accountID); len(rows) != 1 {
				t.Errorf("invitation rows = %d, want 1", len(rows))
			}
			for kind, want := range map[api.AuditKind]int{
				api.AuditInvitationCreated: 1, api.AuditInvitationAccepted: wantAccepted, api.AuditInvitationRevoked: wantRevoked,
			} {
				if got := auditRowCount(t, env, accountID, kind); got != want {
					t.Errorf("%s audit rows = %d, want %d", kind, got, want)
				}
			}
			logs := env.Logs.String()
			for _, private := range []string{address, token, providerDetails, "Resend Recovery", "delivery_failed"} {
				if strings.Contains(logs, private) {
					t.Error("logs contain private data or a delivery_failed audit")
				}
			}
			t.Logf("provider attempts=%d logical emails=%d invitation rows=1 creation audits=1 acceptances=%d manual revocations=%d", len(captures), logicalCount, wantAccepted, wantRevoked)
		})
	}
}

func resendInvitationText(t *testing.T, body []byte) string {
	t.Helper()
	var msg struct {
		Text string
	}
	if err := json.Unmarshal(body, &msg); err != nil || msg.Text == "" {
		t.Error("provider request did not contain invitation text")
	}
	return msg.Text
}
