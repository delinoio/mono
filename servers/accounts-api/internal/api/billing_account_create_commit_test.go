// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/api"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
	"github.com/delinoio/mono/servers/internal/dbfixture"
)

// announceBillingAccountTrigger makes the CreateBillingAccount transaction
// visible to the commit fault, which selects it by this notice. The function
// sets client_min_messages itself, because the notice would otherwise follow
// the connection's threshold and a fixture URL that starts at warning would
// hide the marker from the fault wrapper.
func announceBillingAccountTrigger(t *testing.T, env *testenv.Env, marker string) {
	t.Helper()
	for _, stmt := range []string{
		`CREATE FUNCTION announce_billing_account() RETURNS trigger LANGUAGE plpgsql SET client_min_messages TO notice AS $$ BEGIN RAISE NOTICE '` + marker + `'; RETURN NEW; END $$`,
		`CREATE TRIGGER announce_billing_account AFTER INSERT ON billing_accounts FOR EACH ROW EXECUTE FUNCTION announce_billing_account()`,
	} {
		if _, err := env.DB.Pool.Exec(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
}

// createCounts returns the number of stored billing accounts, owner
// memberships and billing_account_created audit rows for accounts that have
// the name.
func createCounts(t *testing.T, env *testenv.Env, name string) (accounts, owners, audits int, id string) {
	t.Helper()
	pool := env.DB.Pool
	if err := pool.QueryRow(ctx(), `SELECT count(*), coalesce(min(billing_account_id::text), '') FROM billing_accounts WHERE name = $1`, name).Scan(&accounts, &id); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx(), `SELECT count(*) FROM billing_account_members m JOIN billing_accounts a USING (billing_account_id)
		WHERE a.name = $1 AND m.role = 'owner'`, name).Scan(&owners); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx(), `SELECT count(*) FROM billing_audit_events e JOIN billing_accounts a USING (billing_account_id)
		WHERE a.name = $1 AND e.kind = $2`, name, string(api.AuditBillingAccountCreated)).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	return accounts, owners, audits, id
}

// TestCreateBillingAccountUncertainCommit loses or prevents the COMMIT of
// CreateBillingAccount and checks that the response matches what PostgreSQL
// stored, so a client retry cannot create a duplicate billing account. A
// lookup that read the account still returns it when ending the lookup
// transaction fails.
func TestCreateBillingAccountUncertainCommit(t *testing.T) {
	t.Parallel()
	const marker = "create-billing-account-commit-fault"
	for _, tc := range []struct {
		name      string
		mode      dbfixture.CommitFaultMode
		followUp  dbfixture.CommitFaultFollowUp
		wantFired int
		wantStore int
		wantLog   string
	}{
		{name: "lost commit reply returns the committed account", mode: dbfixture.CommitFaultLoseReply, wantFired: 1, wantStore: 1, wantLog: "billing_account_create_commit_recovered"},
		{name: "lookup that fails to end returns the account it read", mode: dbfixture.CommitFaultLoseReply, followUp: dbfixture.CommitFaultFollowUpDropCommit, wantFired: 2, wantStore: 1, wantLog: "billing_account_create_commit_recovered"},
		{name: "connection lost before commit reports the failure", mode: dbfixture.CommitFaultDropBeforeCommit, wantFired: 1, wantLog: "billing_account_create_commit_not_found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fault := dbfixture.NewCommitFault(marker)
			env := testenv.New(t, testenv.WithCommitFault(fault))
			announceBillingAccountTrigger(t, env, marker)
			owner := newPerson(env, "owner")
			fault.Arm(tc.mode)
			fault.ArmFollowUp(tc.followUp)
			resp, err := owner.Client.CreateBillingAccount(ctx(), connect.NewRequest(&accountsv1.CreateBillingAccountRequest{Name: "Acme"}))
			if fault.Fired() != tc.wantFired {
				t.Fatalf("faults fired = %d, want %d", fault.Fired(), tc.wantFired)
			}
			stored, owners, audits, storedID := createCounts(t, env, "Acme")
			if stored != tc.wantStore || owners != tc.wantStore || audits != tc.wantStore {
				t.Fatalf("stored accounts/owners/audit rows = %d/%d/%d, want %d each", stored, owners, audits, tc.wantStore)
			}
			logs := env.Logs.String()
			if !strings.Contains(logs, `"msg":"`+tc.wantLog+`"`) {
				t.Fatalf("missing %s log record:\n%s", tc.wantLog, logs)
			}
			if tc.wantStore == 0 {
				wantCode(t, err, connect.CodeInternal)
				if n := auditRecordCount(logs, api.AuditBillingAccountCreated); n != 0 {
					t.Fatalf("%d billing_account_created log records after a rollback, want 0", n)
				}
				// The retry creates exactly one account.
				createAccount(t, owner, "Acme")
				if stored, _, _, _ = createCounts(t, env, "Acme"); stored != 1 {
					t.Fatalf("accounts after the retry = %d, want 1", stored)
				}
				return
			}
			if err != nil {
				t.Fatalf("CreateBillingAccount after a lost COMMIT reply: %v", err)
			}
			wantEndError := tc.followUp == dbfixture.CommitFaultFollowUpDropCommit
			if got := strings.Contains(logs, `"lookup_end_error":`); got != wantEndError {
				t.Fatalf("recovery record has lookup_end_error = %t, want %t:\n%s", got, wantEndError, logs)
			}
			account := resp.Msg.GetBillingAccount()
			if account.GetBillingAccountId() != storedID || account.GetName() != "Acme" || account.GetCallerRole() != roleOwner {
				t.Fatalf("response account = %v, want stored ID %q as owner", account, storedID)
			}
			got, err := owner.Client.GetBillingAccount(ctx(), connect.NewRequest(&accountsv1.GetBillingAccountRequest{BillingAccountId: storedID}))
			if err != nil {
				t.Fatal(err)
			}
			if !got.Msg.GetBillingAccount().GetCreateTime().AsTime().Equal(account.GetCreateTime().AsTime()) {
				t.Fatalf("create_time differs: created %v, got %v", account.GetCreateTime(), got.Msg.GetBillingAccount().GetCreateTime())
			}
			listed, err := owner.Client.ListBillingAccounts(ctx(), connect.NewRequest(&accountsv1.ListBillingAccountsRequest{}))
			if err != nil {
				t.Fatal(err)
			}
			if accounts := listed.Msg.GetBillingAccounts(); len(accounts) != 1 || accounts[0].GetBillingAccountId() != storedID {
				t.Fatalf("listed accounts = %v, want only %s", accounts, storedID)
			}
			// The one stored audit event is logged exactly once, after the
			// recovery confirmed the commit.
			if n := auditRecordCount(logs, api.AuditBillingAccountCreated); n != 1 {
				t.Fatalf("%d billing_account_created log records, want 1", n)
			}
		})
	}
}

// TestCreateBillingAccountUnreadCommit loses the COMMIT reply and then fails
// the recovery lookup before it reads the account. The outcome stays
// unresolved although PostgreSQL stored the account.
func TestCreateBillingAccountUnreadCommit(t *testing.T) {
	t.Parallel()
	const marker = "create-billing-account-unread-commit"
	fault := dbfixture.NewCommitFault(marker)
	env := testenv.New(t, testenv.WithCommitFault(fault))
	announceBillingAccountTrigger(t, env, marker)
	owner := newPerson(env, "owner")
	fault.Arm(dbfixture.CommitFaultLoseReply)
	fault.ArmFollowUp(dbfixture.CommitFaultFollowUpDropBegin)
	_, err := owner.Client.CreateBillingAccount(ctx(), connect.NewRequest(&accountsv1.CreateBillingAccountRequest{Name: "Acme"}))
	wantCode(t, err, connect.CodeInternal)
	if fault.Fired() != 2 {
		t.Fatalf("faults fired = %d, want 2", fault.Fired())
	}
	if stored, owners, audits, _ := createCounts(t, env, "Acme"); stored != 1 || owners != 1 || audits != 1 {
		t.Fatalf("stored accounts/owners/audit rows = %d/%d/%d, want 1 each", stored, owners, audits)
	}
	logs := env.Logs.String()
	if !strings.Contains(logs, `"msg":"billing_account_create_commit_lookup_failed"`) || !strings.Contains(logs, `"outcome":"unresolved"`) {
		t.Fatalf("missing the unresolved lookup record:\n%s", logs)
	}
	if strings.Contains(logs, "billing_account_create_commit_recovered") || strings.Contains(logs, "billing_account_create_commit_not_found") {
		t.Fatalf("a failed lookup reported an outcome:\n%s", logs)
	}
	if n := auditRecordCount(logs, api.AuditBillingAccountCreated); n != 0 {
		t.Fatalf("%d billing_account_created log records for an unresolved create, want 0", n)
	}
}

// TestCreateBillingAccountRejectedCommit makes PostgreSQL reject COMMIT with a
// statement error. That outcome is definite, so the call fails without a
// lookup, and nothing is stored or logged as an audit event.
func TestCreateBillingAccountRejectedCommit(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	// A constraint trigger that fires at commit fails the transaction after
	// every statement of the handler succeeded.
	for _, stmt := range []string{
		`CREATE FUNCTION reject_billing_account_commit() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN RAISE EXCEPTION 'forced commit failure'; END $$`,
		`CREATE CONSTRAINT TRIGGER reject_billing_account_commit AFTER INSERT ON billing_accounts
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_billing_account_commit()`,
	} {
		if _, err := env.DB.Pool.Exec(ctx(), stmt); err != nil {
			t.Fatalf("install the failing trigger: %v", err)
		}
	}
	owner := newPerson(env, "owner")
	_, err := owner.Client.CreateBillingAccount(ctx(), connect.NewRequest(&accountsv1.CreateBillingAccountRequest{Name: "Acme"}))
	wantCode(t, err, connect.CodeInternal)
	if stored, owners, audits, _ := createCounts(t, env, "Acme"); stored+owners+audits != 0 {
		t.Fatalf("stored accounts/owners/audit rows = %d/%d/%d, want none", stored, owners, audits)
	}
	logs := env.Logs.String()
	if strings.Contains(logs, "billing_account_create_commit_") {
		t.Fatalf("a rejected COMMIT started a recovery lookup:\n%s", logs)
	}
	if n := auditRecordCount(logs, api.AuditBillingAccountCreated); n != 0 {
		t.Fatalf("%d billing_account_created log records after a rejected commit, want 0", n)
	}
}

// TestCreateBillingAccountSettlingCommit drops the connection after PostgreSQL
// received COMMIT while that COMMIT still waits for a lock, so the transaction
// is in flight when the recovery lookup starts. The lookup must wait for the
// outcome through the advisory lock of the ID and return the committed
// account, not report that no row exists. The gate is held outside the fixture
// pool, so a pool with one connection (pool_max_conns=1) still serves the
// observation.
func TestCreateBillingAccountSettlingCommit(t *testing.T) {
	t.Parallel()
	const marker = "create-billing-account-settling-commit"
	const gate = 424242
	fault := dbfixture.NewCommitFault(marker)
	env := testenv.New(t, testenv.WithCommitFault(fault))
	announceBillingAccountTrigger(t, env, marker)
	// The deferred trigger takes an advisory lock at COMMIT, which the test
	// holds on another connection, so the COMMIT waits.
	for _, stmt := range []string{
		`CREATE FUNCTION gate_billing_account_commit() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN PERFORM pg_advisory_xact_lock(424242); RETURN NULL; END $$`,
		`CREATE CONSTRAINT TRIGGER gate_billing_account_commit AFTER INSERT ON billing_accounts
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION gate_billing_account_commit()`,
	} {
		if _, err := env.DB.Pool.Exec(ctx(), stmt); err != nil {
			t.Fatalf("install the gate trigger: %v", err)
		}
	}
	// beginDedicatedHolder rolls the transaction back, which releases the gate,
	// when the test fails before the commit below.
	holder := beginDedicatedHolder(t, env)
	lockCtx, cancelLock := context.WithTimeout(t.Context(), lockObservationTimeout)
	defer cancelLock()
	if _, err := holder.Exec(lockCtx, "SELECT pg_advisory_xact_lock($1)", gate); err != nil {
		t.Fatalf("hold the commit gate: %v", err)
	}

	owner := newPerson(env, "owner")
	type result struct {
		resp *connect.Response[accountsv1.CreateBillingAccountResponse]
		err  error
	}
	done := make(chan result, 1)
	fault.Arm(dbfixture.CommitFaultDropAfterSend)
	go func() {
		resp, err := owner.Client.CreateBillingAccount(ctx(), connect.NewRequest(&accountsv1.CreateBillingAccountRequest{Name: "Acme"}))
		done <- result{resp, err}
	}()
	// Wait for both lock requests of this test database: the COMMIT of the
	// original transaction on the gate, and the recovery lookup on an advisory
	// lock that the backend of that COMMIT holds, which is the lock of the
	// account ID. pg_locks covers the whole server, so a count of advisory
	// waiters would also accept the waiters of other tests.
	const waits = `WITH gate AS (
			SELECT pid, database FROM pg_locks
			WHERE locktype = 'advisory' AND NOT granted
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
			AND classid::bigint = 0 AND objid::bigint = $1 AND objsubid = 1
		)
		SELECT (SELECT count(*) FROM gate),
			(SELECT count(*) FROM gate
			JOIN pg_locks held ON held.pid = gate.pid AND held.locktype = 'advisory'
				AND held.granted AND held.database = gate.database
			JOIN pg_locks recovery ON recovery.locktype = 'advisory' AND NOT recovery.granted
				AND recovery.database = held.database AND recovery.classid = held.classid
				AND recovery.objid = held.objid AND recovery.objsubid = held.objsubid)`
	// The query context also bounds the wait for a pool connection. It is longer
	// than the deadline, so a missing lock wait ends with the message below.
	observeCtx, cancelObserve := context.WithTimeout(t.Context(), lockObservationTimeout)
	defer cancelObserve()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var commitWaits, recoveryWaits int
		if err := env.DB.Pool.QueryRow(observeCtx, waits, gate).Scan(&commitWaits, &recoveryWaits); err != nil {
			t.Fatal(err)
		}
		if commitWaits == 1 && recoveryWaits == 1 {
			break
		}
		select {
		case got := <-done:
			t.Fatalf("CreateBillingAccount returned before the settling COMMIT was released: %v", got.err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("recovery did not wait for the settling COMMIT (%d COMMIT waits on the gate, %d recovery waits on the account ID lock)",
				commitWaits, recoveryWaits)
		}
		time.Sleep(10 * time.Millisecond)
	}
	releaseCtx, cancelRelease := context.WithTimeout(t.Context(), lockObservationTimeout)
	defer cancelRelease()
	if err := holder.Commit(releaseCtx); err != nil {
		t.Fatalf("release the commit gate: %v", err)
	}
	var got result
	select {
	case got = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("CreateBillingAccount did not return")
	}
	if fault.Fired() != 1 {
		t.Fatalf("faults fired = %d, want 1", fault.Fired())
	}
	if got.err != nil {
		t.Fatalf("CreateBillingAccount with a settling COMMIT: %v", got.err)
	}
	stored, owners, audits, storedID := createCounts(t, env, "Acme")
	if stored != 1 || owners != 1 || audits != 1 {
		t.Fatalf("stored accounts/owners/audit rows = %d/%d/%d, want 1 each", stored, owners, audits)
	}
	if id := got.resp.Msg.GetBillingAccount().GetBillingAccountId(); id != storedID {
		t.Fatalf("response ID = %s, want stored ID %s", id, storedID)
	}
	logs := env.Logs.String()
	if !strings.Contains(logs, `"msg":"billing_account_create_commit_recovered"`) || strings.Contains(logs, "billing_account_create_commit_not_found") {
		t.Fatalf("settling COMMIT was not logged as recovered:\n%s", logs)
	}
	if n := auditRecordCount(logs, api.AuditBillingAccountCreated); n != 1 {
		t.Fatalf("%d billing_account_created log records, want 1", n)
	}
}

// TestCreateBillingAccountEqualNames keeps the existing behavior: the name is
// not unique, so two creates with one name make two accounts, each with its
// own owner membership and audit event.
func TestCreateBillingAccountEqualNames(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	first := createAccount(t, owner, "Team")
	second := createAccount(t, owner, "Team")
	if first.GetBillingAccountId() == second.GetBillingAccountId() {
		t.Fatalf("two creates returned the same ID %s", first.GetBillingAccountId())
	}
	stored, owners, audits, _ := createCounts(t, env, "Team")
	if stored != 2 || owners != 2 || audits != 2 {
		t.Fatalf("stored accounts/owners/audit rows = %d/%d/%d, want 2 each", stored, owners, audits)
	}
	if n := auditRecordCount(env.Logs.String(), api.AuditBillingAccountCreated); n != 2 {
		t.Fatalf("%d billing_account_created log records, want 2", n)
	}
}
