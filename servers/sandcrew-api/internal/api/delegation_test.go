// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"strings"
	"testing"

	"connectrpc.com/connect"

	rpc "github.com/delinoio/mono/protos/delino/sandcrew/v1/sandcrewv1connect"
	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/auth"
)

func TestActingUserHeader(t *testing.T) {
	t.Parallel()
	token := logtojwt.Token{Subject: "machine", ClientID: "machine", Scopes: []string{auth.DelegatedScope}}
	actor := caller{procedure: rpc.SessionServiceGetSessionProcedure}
	for _, users := range [][]string{nil, {""}, {" "}, {"alice, bob"}, {"alice", "alice"}, {"a\nb"}, {"a\u0080b"}, {"a\xffb"}, {strings.Repeat("a", 129)}} {
		if err := actor.bind(token, users); connect.CodeOf(err) != connect.CodeUnauthenticated {
			t.Errorf("acting users %q: %v", users, err)
		}
	}
	if err := actor.bind(token, []string{strings.Repeat("a", 128)}); err != nil {
		t.Fatal(err)
	}
}

func TestDelegatedProcedures(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		procedure          string
		workflow, readOnly bool
	}{
		{rpc.SessionServiceCreateSessionProcedure, true, true},
		{rpc.SessionServiceGetSessionProcedure, true, true},
		{rpc.SessionServiceListSessionEventsProcedure, true, true},
		{rpc.SessionServiceSendMessageProcedure, true, false},
		{rpc.SessionServicePauseSessionProcedure, true, false},
		{rpc.SessionServiceDeleteSessionProcedure, true, true},
		{rpc.SessionServiceResumeSessionProcedure, false, false},
		{rpc.SessionServiceAnswerPermissionProcedure, false, false},
		{rpc.SessionServiceSetSessionModeProcedure, false, false},
		{rpc.SessionServiceWatchSessionProcedure, false, false},
		{rpc.CredentialServiceListVendorCredentialsProcedure, false, false},
		{"/delino.sandcrew.v1.SessionService/FutureMethod", false, false},
	} {
		for scope, allowed := range map[string]bool{auth.DelegatedScope: tc.workflow, auth.ReadOnlyScope: tc.readOnly} {
			token := logtojwt.Token{Subject: "machine", ClientID: "machine", Scopes: []string{scope}}
			actor := caller{procedure: tc.procedure}
			err := actor.bind(token, []string{"alice"})
			if allowed && err != nil || !allowed && connect.CodeOf(err) != connect.CodePermissionDenied {
				t.Errorf("%s with %s: %v", tc.procedure, scope, err)
			}
		}
	}
}
