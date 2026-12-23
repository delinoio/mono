// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"errors"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/servers/ownsand-api/internal/accounts/accountstest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestBillingRepeatLinkGatewayRefusalIsUnavailable checks that a repeated link
// of the linked account treats a refusal that a gateway in front of
// delino-accounts sends (an HTTP 403 with no RPC status) as a failed call and
// not as an Accounts decision, while an explicit Accounts permission_denied
// keeps its status. The cached link stays the same in both cases.
func TestBillingRepeatLinkGatewayRefusalIsUnavailable(t *testing.T) {
	t.Parallel()
	f := newLinkAttemptFixture(t, "gwen")
	if err := f.link(f.org.OwnerClient, billingAccountA); err != nil {
		t.Fatal(err)
	}
	f.wantLocalLink(t, true)
	link := accountstest.MethodLinkOrganization

	// A bare gateway refusal: Connect infers permission_denied from the HTTP
	// status, which is not an answer of Accounts.
	f.fake.RefuseAtGateway(link, true)
	err := f.link(f.org.OwnerClient, billingAccountA)
	if got := testenv.Code(err); got != connect.CodeUnavailable {
		t.Fatalf("repeat link behind a gateway refusal: %v, want unavailable", err)
	}
	if !strings.Contains(f.env.Logs.String(), `"msg":"billing_accounts_call_failed"`) {
		t.Fatalf("no billing_accounts_call_failed log after the gateway refusal; logs:\n%s", f.env.Logs.String())
	}
	f.fake.RefuseAtGateway(link, false)
	f.wantLocalLink(t, true)
	f.wantRemoteLink(t, true)
	f.wantRows(t, 0, 0)

	// An explicit Accounts rejection is a business answer.
	logsBefore := strings.Count(f.env.Logs.String(), `"msg":"billing_accounts_call_failed"`)
	f.fake.Fail(link, connect.NewError(connect.CodePermissionDenied, errExplicitRejection))
	err = f.link(f.org.OwnerClient, billingAccountA)
	if got := testenv.Code(err); got != connect.CodePermissionDenied {
		t.Fatalf("repeat link with an explicit rejection: %v, want permission_denied", err)
	}
	if !strings.Contains(err.Error(), errExplicitRejection.Error()) {
		t.Fatalf("repeat link with an explicit rejection: %v, want the message %q", err, errExplicitRejection)
	}
	if n := strings.Count(f.env.Logs.String(), `"msg":"billing_accounts_call_failed"`); n != logsBefore {
		t.Fatalf("explicit rejection wrote %d upstream failure logs, want none", n-logsBefore)
	}
	f.fake.Fail(link, nil)
	f.wantLocalLink(t, true)
	f.wantRemoteLink(t, true)
	f.wantRows(t, 0, 0)
	if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != 0 {
		t.Fatalf("UnlinkOrganization calls = %d, want none", n)
	}
}

var errExplicitRejection = errors.New("the billing account does not allow the link")
