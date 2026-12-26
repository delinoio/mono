// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestCreateOrganizationCommitRecovery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		rollback bool
		// early drops the API connection first and holds COMMIT, so the
		// original transaction is still settling when recovery starts.
		early bool
		// stayHeld keeps COMMIT held until the RPC has returned, so the
		// recovery wait outlasts its budget.
		stayHeld  bool
		budget    time.Duration
		wantStore int
	}{
		// PostgreSQL commits, but the COMMIT reply never reaches the API.
		{name: "lost commit reply returns the committed organization", wantStore: 1},
		// PostgreSQL confirms that COMMIT rolled the transaction back.
		{name: "acknowledged rollback fails", rollback: true},
		// The connection drops while COMMIT is still settling. Recovery
		// waits for it and returns the original organization.
		{name: "delayed commit returns the committed organization", early: true, wantStore: 1},
		// The same wait ends in a rollback: the original error, no records.
		{name: "delayed rollback fails", early: true, rollback: true},
		// COMMIT settles after the recovery budget: the outcome is
		// unresolved and reported as an error, with a distinct log.
		{name: "settlement beyond the budget is unresolved", early: true, stayHeld: true, budget: 400 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fault := newCommitReplyFault(t, func(query string) bool {
				return strings.HasPrefix(query, "INSERT INTO organizations (")
			}, tc.early, tc.rollback)
			fault.deliverReply = tc.rollback && !tc.early
			budget := tc.budget
			if budget == 0 {
				budget = 8 * time.Second
			}
			env := testenv.New(t, createFailTiming(budget, 20*time.Millisecond), func(o *app.Options) { fault.install(t, o) })
			ctx := t.Context()
			alice := env.User("alice")

			type result struct {
				resp *connect.Response[ownsandv1.CreateOrganizationResponse]
				err  error
			}
			done := make(chan result, 1)
			go func() {
				resp, err := alice.Organization.CreateOrganization(ctx, connect.NewRequest(&ownsandv1.CreateOrganizationRequest{Name: "Acme"}))
				done <- result{resp, err}
			}()
			if tc.early && !tc.stayHeld {
				// Release the held COMMIT only after the recovery waits
				// for the lock of the original transaction.
				waitForCreateKeyLock(t, env)
				fault.release()
			}
			if tc.stayHeld {
				var got result
				select {
				case got = <-done:
				case <-time.After(10 * time.Second):
					t.Fatal("CreateOrganization did not return")
				}
				if connect.CodeOf(got.err) != connect.CodeInternal {
					t.Fatalf("CreateOrganization error = %v, want internal", got.err)
				}
				logs := env.Logs.String()
				if !strings.Contains(logs, `"msg":"organization_create_commit_lookup_failed"`) || !strings.Contains(logs, `"outcome":"unresolved"`) ||
					strings.Contains(logs, "organization_create_commit_not_found") {
					t.Fatalf("unresolved settlement was not logged as lookup_failed:\n%s", logs)
				}
				fault.release()
				fault.wantOutcome(t, "COMMIT")
				return
			}
			if tc.rollback {
				fault.wantOutcome(t, "ROLLBACK")
			} else {
				fault.wantOutcome(t, "COMMIT")
				fault.release()
			}
			var got result
			select {
			case got = <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("CreateOrganization did not return")
			}

			var stored, memberships, audits int
			var storedID string
			if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*), coalesce(min(organization_id::text), '') FROM organizations WHERE name = 'Acme'").Scan(&stored, &storedID); err != nil {
				t.Fatal(err)
			}
			if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM memberships m JOIN organizations o USING (organization_id) WHERE o.name = 'Acme'").Scan(&memberships); err != nil {
				t.Fatal(err)
			}
			if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_events a JOIN organizations o USING (organization_id) WHERE o.name = 'Acme'").Scan(&audits); err != nil {
				t.Fatal(err)
			}
			if stored != tc.wantStore || memberships != tc.wantStore || audits != tc.wantStore {
				t.Fatalf("stored organizations/memberships/audits = %d/%d/%d, want %d each", stored, memberships, audits, tc.wantStore)
			}
			if tc.rollback {
				if connect.CodeOf(got.err) != connect.CodeInternal {
					t.Fatalf("CreateOrganization error = %v, want internal", got.err)
				}
				return
			}
			if got.err != nil {
				t.Fatalf("CreateOrganization after lost COMMIT reply: %v", got.err)
			}
			org := got.resp.Msg.GetOrganization()
			if org.GetOrganizationId() != storedID || org.GetName() != "Acme" || org.GetCallerRole() != ownsandv1.Role_ROLE_OWNER {
				t.Fatalf("response organization = %v, want stored id %q as OWNER", org, storedID)
			}
			listed, err := alice.Organization.GetOrganization(ctx, connect.NewRequest(&ownsandv1.GetOrganizationRequest{OrganizationId: storedID}))
			if err != nil {
				t.Fatal(err)
			}
			if !listed.Msg.GetOrganization().GetCreateTime().AsTime().Equal(org.GetCreateTime().AsTime()) {
				t.Fatalf("create_time differs: created %v, got %v", org.GetCreateTime(), listed.Msg.GetOrganization().GetCreateTime())
			}
		})
	}
}

// createLookupLog names the record that ends the lookup of one create whose
// COMMIT outcome was unknown.
type createLookupLog int

const (
	createLookupRecovered createLookupLog = iota
	createLookupNotFound
	createLookupUnresolved
)

func (l createLookupLog) message() string {
	return [...]string{
		"organization_create_commit_recovered",
		"organization_create_commit_not_found",
		"organization_create_commit_lookup_failed",
	}[l]
}

// TestCreateOrganizationCommitLookupObservation checks that a completed audit
// lookup decides the create even when ending the lookup transaction fails, and
// that a lookup that did not complete never decides it.
func TestCreateOrganizationCommitLookupObservation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// rollback makes PostgreSQL roll the create back while the API loses
		// the reply.
		rollback bool
		fault    recoveryFault
		limit    int32 // lookup statements that fail; negative fails every one
		budget   time.Duration
		want     createLookupLog
		// wantAttempts is the number of lookup transactions. An unresolved
		// lookup needs at least this number.
		wantAttempts int
	}{
		{name: "lookup succeeds", want: createLookupRecovered, wantAttempts: 1},
		{name: "committed then finalization fails", fault: recoveryFaultFinalizeError, limit: -1, want: createLookupRecovered, wantAttempts: 1},
		{name: "rolled back then finalization fails", rollback: true, fault: recoveryFaultFinalizeError, limit: -1, want: createLookupNotFound, wantAttempts: 1},
		{name: "scan assigns then fails once", fault: recoveryFaultScanError, limit: 1, want: createLookupRecovered, wantAttempts: 2},
		{name: "scan keeps failing after it assigns", fault: recoveryFaultScanError, limit: -1, budget: time.Second, want: createLookupUnresolved, wantAttempts: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fault := newCommitReplyFault(t, func(query string) bool {
				return strings.HasPrefix(query, "INSERT INTO organizations (")
			}, false, tc.rollback)
			budget := tc.budget
			if budget == 0 {
				budget = 8 * time.Second
			}
			env := testenv.New(t, createFailTiming(budget, 20*time.Millisecond), func(o *app.Options) { fault.install(t, o) })
			alice := env.User("alice")

			type result struct {
				resp *connect.Response[ownsandv1.CreateOrganizationResponse]
				err  error
			}
			done := make(chan result, 1)
			go func() {
				resp, err := alice.Organization.CreateOrganization(t.Context(), connect.NewRequest(&ownsandv1.CreateOrganizationRequest{Name: "Acme"}))
				done <- result{resp, err}
			}()
			select {
			case <-fault.intercepted:
			case <-time.After(10 * time.Second):
				t.Fatal("CreateOrganization did not reach the commit fault proxy")
			}
			wantStore := 1
			if tc.rollback {
				wantStore = 0
				fault.wantOutcome(t, "ROLLBACK")
			} else {
				fault.wantOutcome(t, "COMMIT")
			}
			if tc.fault != recoveryFaultNone {
				fault.armRecovery(tc.fault, tc.limit)
			}
			fault.release()
			var got result
			select {
			case got = <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("CreateOrganization did not return")
			}
			logs := env.Logs.String()

			var stored int
			var storedID string
			if err := env.DB.Pool.QueryRow(t.Context(), "SELECT count(*), coalesce(min(organization_id::text), '') FROM organizations WHERE name = 'Acme'").Scan(&stored, &storedID); err != nil {
				t.Fatal(err)
			}
			if stored != wantStore {
				t.Fatalf("stored organizations = %d, want %d", stored, wantStore)
			}
			if tc.want == createLookupRecovered {
				if got.err != nil {
					t.Fatalf("CreateOrganization after a recovered commit: %v", got.err)
				}
				org := got.resp.Msg.GetOrganization()
				if org.GetOrganizationId() != storedID || org.GetName() != "Acme" || org.GetCallerRole() != ownsandv1.Role_ROLE_OWNER {
					t.Fatalf("response organization = %v, want stored id %q as OWNER", org, storedID)
				}
			} else if connect.CodeOf(got.err) != connect.CodeInternal || got.resp != nil {
				t.Fatalf("CreateOrganization = %v, %v, want internal and no organization", got.resp, got.err)
			}

			var rec map[string]any
			for line := range strings.Lines(logs) {
				var r map[string]any
				if json.Unmarshal([]byte(line), &r) == nil && r["msg"] == tc.want.message() {
					rec = r
				}
			}
			if rec == nil {
				t.Fatalf("no %s record was logged:\n%s", tc.want.message(), logs)
			}
			for _, other := range []createLookupLog{createLookupRecovered, createLookupNotFound, createLookupUnresolved} {
				if other != tc.want && strings.Contains(logs, `"msg":"`+other.message()+`"`) {
					t.Fatalf("logged %s, want only %s", other.message(), tc.want.message())
				}
			}
			attempts, _ := rec["attempts"].(float64)
			unresolved := tc.want == createLookupUnresolved
			if unresolved && int(attempts) < tc.wantAttempts || !unresolved && int(attempts) != tc.wantAttempts {
				t.Fatalf("lookup attempts = %v, want %d (at least when unresolved: %t)", attempts, tc.wantAttempts, unresolved)
			}
			if unresolved && rec["outcome"] != "unresolved" {
				t.Fatalf("outcome = %v, want unresolved", rec["outcome"])
			}
			finalizeFault := tc.fault == recoveryFaultFinalizeError
			if _, ok := rec["lookup_finalization_error"]; ok != finalizeFault {
				t.Fatalf("lookup_finalization_error logged = %t, want %t", ok, finalizeFault)
			}
			if finalizeFault {
				if got := fault.recoveryAuditReads.Load(); got != 1 {
					t.Fatalf("audit reads = %d, want 1: a completed read was repeated", got)
				}
			}
		})
	}
}
