// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// TestCreateOrganizationUncertainCommit loses or prevents the COMMIT of
// CreateOrganization and checks that the response matches what PostgreSQL
// stored, so a client retry cannot create a duplicate organization.
func TestCreateOrganizationUncertainCommit(t *testing.T) {
	t.Parallel()
	const marker = "create-organization-commit-fault"
	for _, tc := range []struct {
		name      string
		mode      dbtest.CommitFaultMode
		wantStore int
	}{
		{name: "lost commit reply returns the committed organization", mode: dbtest.CommitFaultLoseReply, wantStore: 1},
		{name: "connection lost before commit is retryable", mode: dbtest.CommitFaultDropBeforeCommit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fault := dbtest.NewCommitFault(marker)
			env := testenv.New(t, testenv.WithCommitFault(t, fault))
			ctx := t.Context()
			// The notice marks the CreateOrganization transaction for the fault.
			for _, stmt := range []string{
				`CREATE FUNCTION announce_organization() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE NOTICE '` + marker + `'; RETURN NEW; END $$`,
				`CREATE TRIGGER announce_organization AFTER INSERT ON organizations FOR EACH ROW EXECUTE FUNCTION announce_organization()`,
			} {
				if _, err := env.DB.Pool.Exec(ctx, stmt); err != nil {
					t.Fatal(err)
				}
			}
			alice := env.User("alice")
			fault.Arm(tc.mode)
			resp, err := alice.Organization.CreateOrganization(ctx, connect.NewRequest(&sandrunv1.CreateOrganizationRequest{Name: "Acme"}))
			if fault.Fired() != 1 {
				t.Fatalf("faults fired = %d, want 1", fault.Fired())
			}
			var stored int
			var storedID string
			if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*), coalesce(min(organization_id::text), '') FROM organizations WHERE name = 'Acme'").Scan(&stored, &storedID); err != nil {
				t.Fatal(err)
			}
			if stored != tc.wantStore {
				t.Fatalf("stored organizations = %d, want %d", stored, tc.wantStore)
			}
			if tc.wantStore == 0 {
				wantCode(t, "create organization without commit", err, connect.CodeUnavailable)
				// The retry creates exactly one organization.
				if _, err := alice.Organization.CreateOrganization(ctx, connect.NewRequest(&sandrunv1.CreateOrganizationRequest{Name: "Acme"})); err != nil {
					t.Fatalf("retry: %v", err)
				}
				if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM organizations WHERE name = 'Acme'").Scan(&stored); err != nil || stored != 1 {
					t.Fatalf("organizations after retry = %d (%v), want 1", stored, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("CreateOrganization after lost COMMIT reply: %v", err)
			}
			org := resp.Msg.GetOrganization()
			if org.GetOrganizationId() != storedID || org.GetName() != "Acme" || org.GetCallerRole() != sandrunv1.Role_ROLE_OWNER {
				t.Fatalf("response organization = %v, want stored id %q as OWNER", org, storedID)
			}
			got, err := alice.Organization.GetOrganization(ctx, connect.NewRequest(&sandrunv1.GetOrganizationRequest{OrganizationId: storedID}))
			if err != nil {
				t.Fatal(err)
			}
			if !got.Msg.GetOrganization().GetCreateTime().AsTime().Equal(org.GetCreateTime().AsTime()) {
				t.Fatalf("create_time differs: created %v, got %v", org.GetCreateTime(), got.Msg.GetOrganization().GetCreateTime())
			}
		})
	}
}

// createOrganizationLookupSQL identifies the bounded lookup that
// CreateOrganization runs after an uncertain COMMIT.
const createOrganizationLookupSQL = "JOIN memberships m ON m.organization_id = o.organization_id"

// lookupHook is a pgx query tracer that calls fn before the recovery lookup of
// CreateOrganization reaches PostgreSQL, in the request's goroutine.
type lookupHook struct {
	fn func(ctx context.Context, orgID string)
}

func (h lookupHook) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, createOrganizationLookupSQL) && len(data.Args) > 0 {
		h.fn(ctx, data.Args[0].(string))
	}
	return ctx
}

func (lookupHook) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// announceOrganizationTrigger makes the CreateOrganization transaction visible
// to the commit fault, which selects it by this notice.
func announceOrganizationTrigger(t *testing.T, env *testenv.Env, marker string) {
	t.Helper()
	for _, stmt := range []string{
		`CREATE FUNCTION announce_organization() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE NOTICE '` + marker + `'; RETURN NEW; END $$`,
		`CREATE TRIGGER announce_organization AFTER INSERT ON organizations FOR EACH ROW EXECUTE FUNCTION announce_organization()`,
	} {
		if _, err := env.DB.Pool.Exec(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
}

// TestCreateOrganizationCommittedThenDeletedBeforeLookup loses the COMMIT reply
// after PostgreSQL committed, and deletes the new organization on another
// connection before the recovery lookup runs. The lookup finds no rows, but
// PostgreSQL confirmed the commit, so the create succeeds with the original ID
// and stored timestamp and the organization stays deleted.
func TestCreateOrganizationCommittedThenDeletedBeforeLookup(t *testing.T) {
	t.Parallel()
	const marker = "create-organization-deleted-before-lookup"
	fault := dbtest.NewCommitFault(marker)
	var env *testenv.Env
	var deletedID string
	var storedCreateTime time.Time
	hook := lookupHook{fn: func(ctx context.Context, orgID string) {
		deletedID = orgID
		if err := env.DB.Pool.QueryRow(ctx, "SELECT create_time FROM organizations WHERE organization_id = $1", orgID).Scan(&storedCreateTime); err != nil {
			t.Errorf("read the committed organization: %v", err)
		}
		if _, err := env.DB.Pool.Exec(ctx, "DELETE FROM organizations WHERE organization_id = $1", orgID); err != nil {
			t.Errorf("delete the committed organization: %v", err)
		}
	}}
	env = testenv.New(t, testenv.WithCommitFault(t, fault), testenv.WithQueryTracer(t, hook))
	ctx := t.Context()
	announceOrganizationTrigger(t, env, marker)
	fault.Arm(dbtest.CommitFaultLoseReply)
	resp, err := env.User("alice").Organization.CreateOrganization(ctx, connect.NewRequest(&sandrunv1.CreateOrganizationRequest{Name: "Acme"}))
	if fault.Fired() != 1 || deletedID == "" {
		t.Fatalf("faults fired = %d, lookup hook saw %q, want 1 and an organization ID", fault.Fired(), deletedID)
	}
	if err != nil {
		t.Fatalf("CreateOrganization after a confirmed commit and a deleted row: %v", err)
	}
	org := resp.Msg.GetOrganization()
	if org.GetOrganizationId() != deletedID || org.GetName() != "Acme" || org.GetCallerRole() != sandrunv1.Role_ROLE_OWNER {
		t.Fatalf("response organization = %v, want deleted id %q as OWNER", org, deletedID)
	}
	if !org.GetCreateTime().AsTime().Equal(storedCreateTime) {
		t.Fatalf("create_time = %v, want the stored %v", org.GetCreateTime().AsTime(), storedCreateTime)
	}
	var stored int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM organizations WHERE name = 'Acme'").Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("organizations after the delete = %d (%v), want 0", stored, err)
	}
}

// TestCreateOrganizationUnsettledCommitIsNotRetryable keeps the COMMIT in
// progress after the client lost the connection, so PostgreSQL reports no final
// status within the settlement timeout and the recovery lookup finds no rows.
// The create must not tell the client to retry, because the transaction still
// commits later and a retry would create a second organization.
func TestCreateOrganizationUnsettledCommitIsNotRetryable(t *testing.T) {
	t.Parallel()
	const marker = "create-organization-unsettled-commit"
	const lockKey = 4402
	fault := dbtest.NewCommitFault(marker)
	env := testenv.New(t, testenv.WithCommitFault(t, fault))
	ctx := t.Context()
	announceOrganizationTrigger(t, env, marker)
	// A deferred trigger holds the COMMIT until the test releases the advisory
	// lock that it holds on its own connection.
	for _, stmt := range []string{
		`CREATE FUNCTION wait_for_organization_commit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_advisory_lock(4402); PERFORM pg_advisory_unlock(4402); RETURN NULL; END $$`,
		`CREATE CONSTRAINT TRIGGER wait_for_organization_commit AFTER INSERT ON organizations DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION wait_for_organization_commit()`,
	} {
		if _, err := env.DB.Pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	holder, err := env.DB.Pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Release()
	if _, err := holder.Exec(ctx, "SELECT pg_advisory_lock($1)", lockKey); err != nil {
		t.Fatal(err)
	}
	released := false
	release := func() {
		if released {
			return
		}
		released = true
		if _, err := holder.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", lockKey); err != nil {
			t.Errorf("release the COMMIT hold: %v", err)
		}
	}
	defer release()

	alice := env.User("alice")
	fault.Arm(dbtest.CommitFaultDropAfterSend)
	_, err = alice.Organization.CreateOrganization(ctx, connect.NewRequest(&sandrunv1.CreateOrganizationRequest{Name: "Acme"}))
	if fault.Fired() != 1 {
		t.Fatalf("faults fired = %d, want 1", fault.Fired())
	}
	wantCode(t, "create organization with an unsettled commit", err, connect.CodeInternal)
	var stored int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM organizations WHERE name = 'Acme'").Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("organizations while the COMMIT is held = %d (%v), want 0", stored, err)
	}

	// The held COMMIT completes: exactly one organization, its owner and its
	// audit event exist, which a client retry would have duplicated.
	release()
	var orgID string
	deadline := time.Now().Add(10 * time.Second)
	for {
		err := env.DB.Pool.QueryRow(ctx, "SELECT coalesce(min(organization_id::text), '') FROM organizations WHERE name = 'Acme'").Scan(&orgID)
		if err == nil && orgID != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the held COMMIT did not complete: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	var orgs, owners int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM organizations WHERE name = 'Acme'), (SELECT count(*) FROM memberships WHERE organization_id = $1 AND role = $2)",
		orgID, int16(sandrunv1.Role_ROLE_OWNER)).Scan(&orgs, &owners); err != nil || orgs != 1 || owners != 1 {
		t.Fatalf("organizations = %d, owners = %d (%v), want 1 and 1", orgs, owners, err)
	}
	if actions := auditActions(t, env, orgID); len(actions) != 1 || actions[0] != sandrunv1.AuditAction_AUDIT_ACTION_ORGANIZATION_CREATED {
		t.Fatalf("audit actions = %v, want one organization creation", actions)
	}
}
