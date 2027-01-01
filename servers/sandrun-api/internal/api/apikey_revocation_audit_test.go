// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// sharedDirectory grants one member of one organization and reports a new
// membership ID once removed is set, as a directory does after a re-invite.
type sharedDirectory struct {
	org         string
	membership  map[string]string
	replacement string
	removed     map[string]bool
}

func (d *sharedDirectory) Check(_ context.Context, user, org string) (productaccess.Grant, error) {
	membershipID, ok := d.membership[user]
	if !ok || org != d.org || d.removed[user] {
		return productaccess.Grant{}, productaccess.ErrDenied
	}
	return productaccess.Grant{
		OrganizationID: d.org, MembershipID: membershipID, Name: "studio", Created: time.Now(),
		Role: accounts.ProductRole_PRODUCT_ROLE_MEMBER,
	}, nil
}

func (d *sharedDirectory) CheckDelegated(context.Context, string, string, string) (productaccess.Grant, error) {
	return productaccess.Grant{}, productaccess.ErrDenied
}

func (d *sharedDirectory) List(context.Context, string, int32, string) ([]productaccess.Grant, string, error) {
	return nil, "", nil
}

func (d *sharedDirectory) Membership(_ context.Context, user, org string) (productaccess.Membership, error) {
	membershipID, ok := d.membership[user]
	if !ok || org != d.org {
		return productaccess.Membership{}, productaccess.ErrDenied
	}
	if d.removed[user] {
		membershipID = d.replacement
	}
	return productaccess.Membership{ID: membershipID}, nil
}

func (d *sharedDirectory) Activate(context.Context, string, string) error { return nil }

type revokedKeyAudit struct {
	id, actorUser, actorKey, actorClient, targetID, subjectUser, rpcID string
	targetKind                                                         int16
}

func revokedKeyAudits(t *testing.T, env *testenv.Env, orgID string) []revokedKeyAudit {
	t.Helper()
	rows, err := env.DB.Pool.Query(t.Context(), `SELECT audit_event_id::text, actor_user_id,
		COALESCE(actor_api_key_id::text, ''), COALESCE(actor_client_id, ''), target_kind, target_id, subject_user_id, rpc_id
		FROM audit_events WHERE organization_id = $1 AND action = $2 ORDER BY target_id`,
		orgID, int16(sandrunv1.AuditAction_AUDIT_ACTION_API_KEY_REVOKED))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var events []revokedKeyAudit
	for rows.Next() {
		var e revokedKeyAudit
		if err := rows.Scan(&e.id, &e.actorUser, &e.actorKey, &e.actorClient, &e.targetKind, &e.targetID, &e.subjectUser, &e.rpcID); err != nil {
			t.Fatal(err)
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return events
}

func installAuditInsertCounter(t *testing.T, env *testenv.Env) {
	t.Helper()
	for _, stmt := range []string{
		`CREATE TABLE audit_insert_statements (action smallint NOT NULL, row_count integer NOT NULL)`,
		`CREATE FUNCTION count_audit_insert_statements() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			INSERT INTO audit_insert_statements (action, row_count)
			SELECT new_rows.action, count(*) FROM new_rows GROUP BY new_rows.action;
			RETURN NULL;
		END $$`,
		`CREATE TRIGGER count_audit_insert_statements AFTER INSERT ON audit_events
			REFERENCING NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION count_audit_insert_statements()`,
	} {
		if _, err := env.DB.Pool.Exec(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDirectoryRemovalRevokesManyKeysWithOneAuditStatement(t *testing.T) {
	t.Parallel()
	directory := &sharedDirectory{
		org:         api.NewID(),
		membership:  map[string]string{"member": api.NewID()},
		replacement: api.NewID(),
		removed:     map[string]bool{},
	}
	env := testenv.New(t, func(options *app.Options) { options.Directory = directory })
	env.StopBackground()
	ctx := t.Context()
	orgID := directory.org

	keys := make(map[string]bool)
	for range 50 {
		id, _ := env.NewAPIKey(orgID, "member")
		keys[id] = true
	}
	installAuditInsertCounter(t, env)
	result, err := env.DB.Pool.Exec(ctx, "UPDATE memberships SET check_after = now() - interval '1 minute' WHERE organization_id = $1 AND user_id = $2", orgID, "member")
	if err != nil || result.RowsAffected() != 1 {
		t.Fatalf("schedule membership check: %v rows=%d", err, result.RowsAffected())
	}
	directory.removed["member"] = true
	workerCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- env.App.Service.DirectoryWorker(workerCtx) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var remaining int
		if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM memberships WHERE organization_id = $1", orgID).Scan(&remaining); err != nil {
			t.Fatal(err)
		}
		if remaining == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("directory worker did not remove the membership")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("directory worker: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("directory worker did not stop")
	}

	var active int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM api_keys WHERE organization_id = $1 AND revoke_time IS NULL", orgID).Scan(&active); err != nil || active != 0 {
		t.Fatalf("active keys after removal = %d (%v), want 0", active, err)
	}
	events := revokedKeyAudits(t, env, orgID)
	if len(events) != len(keys) {
		t.Fatalf("API_KEY_REVOKED events = %d, want %d", len(events), len(keys))
	}
	seen := make(map[string]bool, len(events))
	seenIDs := make(map[string]bool, len(events))
	for _, e := range events {
		if !keys[e.targetID] || seen[e.targetID] {
			t.Fatalf("event %+v does not belong to exactly one revoked key", e)
		}
		if seenIDs[e.id] {
			t.Fatalf("duplicate audit event ID %s", e.id)
		}
		seen[e.targetID], seenIDs[e.id] = true, true
		if e.actorUser != "" || e.actorKey != "" || e.actorClient != "" || e.subjectUser != "member" ||
			e.targetKind != int16(sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_API_KEY) || e.rpcID != "" {
			t.Fatalf("unexpected revocation event %+v", e)
		}
	}
	var statements, rows int
	if err := env.DB.Pool.QueryRow(ctx, `SELECT count(*), COALESCE(sum(row_count), 0) FROM audit_insert_statements WHERE action = $1`,
		int16(sandrunv1.AuditAction_AUDIT_ACTION_API_KEY_REVOKED)).Scan(&statements, &rows); err != nil {
		t.Fatal(err)
	}
	if statements != 1 || rows != len(keys) {
		t.Fatalf("API_KEY_REVOKED INSERT statements = %d with %d rows, want 1 with %d", statements, rows, len(keys))
	}
}

func TestDeleteOrganizationRevokesEachKeyAudit(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	env.StopBackground()
	ctx := t.Context()
	org := env.NewOrg("alice")
	keys := make(map[string]string)
	for user, count := range map[string]int{org.Admin: 3, org.Member: 2} {
		for range count {
			id, _ := env.NewAPIKey(org.ID, user)
			keys[id] = user
		}
	}
	if _, err := env.User(org.Owner).Organization.DeleteOrganization(ctx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: org.ID})); err != nil {
		t.Fatal(err)
	}
	events := revokedKeyAudits(t, env, org.ID)
	if len(events) != len(keys) {
		t.Fatalf("API_KEY_REVOKED events = %d, want %d", len(events), len(keys))
	}
	seen := make(map[string]bool, len(events))
	seenIDs := make(map[string]bool, len(events))
	for _, e := range events {
		user, ok := keys[e.targetID]
		if !ok || seen[e.targetID] {
			t.Fatalf("event %+v does not belong to exactly one revoked key", e)
		}
		if seenIDs[e.id] {
			t.Fatalf("duplicate audit event ID %s", e.id)
		}
		seen[e.targetID], seenIDs[e.id] = true, true
		if e.actorUser != org.Owner || e.actorKey != "" || e.actorClient != "" || e.subjectUser != user ||
			e.targetKind != int16(sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_API_KEY) || e.rpcID == "" {
			t.Fatalf("unexpected revocation event %+v, want actor %q and subject %q", e, org.Owner, user)
		}
	}
}

func TestRemoveMemberWithoutKeysWritesNoKeyAudit(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	env.StopBackground()
	ctx := t.Context()
	org := env.NewOrg("alice")
	if _, err := env.User(org.Owner).Member.RemoveMember(ctx, connect.NewRequest(&sandrunv1.RemoveMemberRequest{
		OrganizationId: org.ID, UserId: org.Member,
	})); err != nil {
		t.Fatal(err)
	}
	actions := auditActions(t, env, org.ID)
	if got := countAction(actions, sandrunv1.AuditAction_AUDIT_ACTION_API_KEY_REVOKED); got != 0 {
		t.Fatalf("API_KEY_REVOKED events = %d, want 0", got)
	}
	if got := countAction(actions, sandrunv1.AuditAction_AUDIT_ACTION_MEMBER_REMOVED); got != 1 {
		t.Fatalf("MEMBER_REMOVED events = %d, want 1", got)
	}
}
