// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"strings"
	"testing"

	"github.com/delinoio/mono/servers/accounts-api/internal/api"
)

// TestAuditRecordCountIgnoresFieldOrder verifies that auditRecordCount counts
// records by their decoded msg and kind values, not by serialized adjacency.
func TestAuditRecordCountIgnoresFieldOrder(t *testing.T) {
	t.Parallel()

	logs := strings.Join([]string{
		`{"msg":"billing_audit_event","kind":"invitation_created","billing_account_id":"a"}`,
		`{"msg":"billing_audit_event","billing_account_id":"a","kind":"invitation_created"}`,
		`{"kind":"invitation_created","billing_account_id":"a","msg":"billing_audit_event"}`,
		`{"msg":"billing_audit_event","billing_account_id":"a","kind":"invitation_revoked"}`,
		`{"msg":"other_event","billing_account_id":"a","kind":"invitation_created"}`,
		`not json`,
		``,
	}, "\n")
	if got := auditRecordCount(logs, api.AuditInvitationCreated); got != 3 {
		t.Fatalf("auditRecordCount(invitation_created) = %d, want 3", got)
	}
	if got := auditRecordCount(logs, api.AuditInvitationRevoked); got != 1 {
		t.Fatalf("auditRecordCount(invitation_revoked) = %d, want 1", got)
	}
	if got := auditRecordCount(logs, api.AuditBillingAccountCreated); got != 0 {
		t.Fatalf("auditRecordCount(billing_account_created) = %d, want 0", got)
	}
}
