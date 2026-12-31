// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/sandrun-api/internal/auth"
)

type validatedToken struct{ token logtojwt.Token }

func (v validatedToken) Validate(context.Context, string) (logtojwt.Token, error) {
	return v.token, nil
}

func TestActingUserHeader(t *testing.T) {
	t.Parallel()
	service := validatedToken{logtojwt.Token{Subject: "service", ClientID: "service"}}
	user := validatedToken{logtojwt.Token{Subject: "user", ClientID: "app"}}
	for _, tc := range []struct {
		name   string
		values []string
		valid  bool
	}{
		{"missing", nil, false},
		{"empty", []string{""}, false},
		{"blank", []string{"  "}, false},
		{"duplicate", []string{"alice", "alice"}, false},
		{"two users", []string{"alice", "bob"}, false},
		{"combined", []string{"alice, bob"}, false},
		{"NUL", []string{"a\x00b"}, false},
		{"tab", []string{"a\tb"}, false},
		{"newline", []string{"a\nb"}, false},
		{"DEL", []string{"a\x7fb"}, false},
		{"C1", []string{"a\u0085b"}, false},
		{"invalid UTF-8", []string{"a\xffb"}, false},
		{"129 bytes", []string{strings.Repeat("a", 129)}, false},
		{"multibyte over limit", []string{strings.Repeat("界", 43)}, false},
		{"128 bytes", []string{strings.Repeat("é", 64)}, true},
		{"one user", []string{"alice"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{"Authorization": {"Bearer test"}}
			for _, value := range tc.values {
				h.Add("Delino-Acting-User", value)
			}
			a := Authenticator{Logto: service}
			p, err := a.Authenticate(t.Context(), h, "")
			if tc.valid {
				if err != nil || p != (auth.Principal{Kind: auth.PrincipalDelegated, UserID: tc.values[0], ClientID: "service"}) {
					t.Errorf("delegated principal = %+v, error = %v", p, err)
				}
			} else if connect.CodeOf(err) != connect.CodeUnauthenticated {
				t.Errorf("delegated error = %v, want unauthenticated", err)
			}
			a.Logto = user
			p, err = a.Authenticate(t.Context(), h, "")
			if tc.values == nil {
				if err != nil || p != (auth.Principal{Kind: auth.PrincipalUser, UserID: "user"}) {
					t.Errorf("user principal = %+v, error = %v", p, err)
				}
			} else if connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Errorf("mixed identity error = %v, want invalid_argument", err)
			}
		})
	}
}
