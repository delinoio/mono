// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// The owner can list and delete a committed organization before its create
// RPC has resolved a lost COMMIT reply. The create still succeeded.
func TestCreateOrganizationCommitRecoveryAfterDeletion(t *testing.T) {
	t.Parallel()
	fault := newCommitReplyFault(t, func(query string) bool {
		return strings.HasPrefix(query, "INSERT INTO organizations (")
	}, false, false)
	env := testenv.New(t, createFailTiming(8*time.Second, 20*time.Millisecond), func(o *app.Options) { fault.install(t, o) })
	ctx := t.Context()
	alice := env.User("alice")

	done := startCreateOrganization(ctx, alice)
	// PostgreSQL committed, and the proxy still holds the reply.
	fault.wantOutcome(t, "COMMIT")
	listed, err := alice.Organization.ListOrganizations(ctx, connect.NewRequest(&ownsandv1.ListOrganizationsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Msg.GetOrganizations()) != 1 {
		t.Fatalf("organizations = %v, want the committed one", listed.Msg.GetOrganizations())
	}
	org := listed.Msg.GetOrganizations()[0]
	if _, err := alice.Organization.DeleteOrganization(ctx, connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: org.GetOrganizationId()})); err != nil {
		t.Fatal(err)
	}
	fault.release()

	got := waitForCreateOrganization(t, done)
	if got.err != nil {
		t.Fatalf("CreateOrganization after a concurrent deletion: %v", got.err)
	}
	created := got.resp.Msg.GetOrganization()
	if created.GetOrganizationId() != org.GetOrganizationId() || created.GetName() != "Acme" ||
		created.GetCallerRole() != ownsandv1.Role_ROLE_OWNER || !created.GetCreateTime().AsTime().Equal(org.GetCreateTime().AsTime()) {
		t.Fatalf("response organization = %v, want %v", created, org)
	}
	var stored, createdAudits, deletedAudits int
	if err := env.DB.Pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM organizations WHERE organization_id = $1),
		(SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2),
		(SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $3)`,
		org.GetOrganizationId(), int16(ownsandv1.AuditAction_AUDIT_ACTION_ORGANIZATION_CREATED),
		int16(ownsandv1.AuditAction_AUDIT_ACTION_ORGANIZATION_DELETED)).Scan(&stored, &createdAudits, &deletedAudits); err != nil {
		t.Fatal(err)
	}
	if stored != 0 || createdAudits != 1 || deletedAudits != 1 {
		t.Fatalf("organizations/created audits/deleted audits = %d/%d/%d, want 0/1/1", stored, createdAudits, deletedAudits)
	}
	if logs := env.Logs.String(); !strings.Contains(logs, `"msg":"organization_create_commit_recovered"`) {
		t.Fatalf("recovery was not logged:\n%s", logs)
	}
}
