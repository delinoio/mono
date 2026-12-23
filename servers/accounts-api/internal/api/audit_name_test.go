// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"encoding/json"
	"testing"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

// redactedEmail is the audit placeholder of an email-shaped name token (see
// api.auditName).
const redactedEmail = "[redacted-email]"

// auditDetails returns the details of every audit event of kind in creation
// order. It also requires that the account has that many events of the kind.
func auditDetails(t *testing.T, env *testenv.Env, accountID, kind string, want int) []map[string]string {
	t.Helper()
	rows, err := env.DB.Pool.Query(ctx(), `SELECT actor_user_id, details::text FROM billing_audit_events
		WHERE billing_account_id = $1 AND kind = $2 ORDER BY audit_event_id`, accountID, kind)
	if err != nil {
		t.Fatalf("read %s events: %v", kind, err)
	}
	defer rows.Close()
	var all []map[string]string
	for rows.Next() {
		var actor, raw string
		if err := rows.Scan(&actor, &raw); err != nil {
			t.Fatal(err)
		}
		var details map[string]string
		if err := json.Unmarshal([]byte(raw), &details); err != nil {
			t.Fatalf("decode %s details %s: %v", kind, raw, err)
		}
		details["actor_user_id"] = actor
		all = append(all, details)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(all) != want {
		t.Fatalf("%d %s events, want %d: %v", len(all), kind, want, all)
	}
	return all
}

func TestBillingAccountNameAudit(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")

	// A name with an email address is a valid display name: the account keeps
	// it, and only the audit details omit the address.
	const created, renamed = "ops@example.com", "Team team@example.org"
	account := createAccount(t, owner, created)
	if got := account.GetName(); got != created {
		t.Fatalf("created name = %q, want %q", got, created)
	}
	resp, err := owner.Client.UpdateBillingAccount(ctx(), connect.NewRequest(&accountsv1.UpdateBillingAccountRequest{
		BillingAccountId: account.GetBillingAccountId(), Name: renamed,
	}))
	if err != nil {
		t.Fatalf("UpdateBillingAccount: %v", err)
	}
	if got := resp.Msg.GetBillingAccount().GetName(); got != renamed {
		t.Fatalf("renamed name = %q, want %q", got, renamed)
	}
	var stored string
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT name FROM billing_accounts WHERE billing_account_id = $1`,
		account.GetBillingAccountId()).Scan(&stored); err != nil || stored != renamed {
		t.Fatalf("stored name = %q (%v), want %q", stored, err, renamed)
	}

	createEvents := auditDetails(t, env, account.GetBillingAccountId(), "billing_account_created", 1)
	if got := createEvents[0]["name"]; got != redactedEmail {
		t.Errorf("billing_account_created name = %q, want %q", got, redactedEmail)
	}
	if got := createEvents[0]["actor_user_id"]; got != owner.ID {
		t.Errorf("billing_account_created actor = %q, want %q", got, owner.ID)
	}
	renameEvents := auditDetails(t, env, account.GetBillingAccountId(), "billing_account_renamed", 1)
	if got := renameEvents[0]["old_name"]; got != redactedEmail {
		t.Errorf("billing_account_renamed old_name = %q, want %q", got, redactedEmail)
	}
	if got := renameEvents[0]["new_name"]; got != "Team "+redactedEmail {
		t.Errorf("billing_account_renamed new_name = %q, want %q", got, "Team "+redactedEmail)
	}
	if got := renameEvents[0]["actor_user_id"]; got != owner.ID {
		t.Errorf("billing_account_renamed actor = %q, want %q", got, owner.ID)
	}
	var atSigns int
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM billing_audit_events
		WHERE billing_account_id = $1 AND details::text LIKE '%@%'`, account.GetBillingAccountId()).Scan(&atSigns); err != nil {
		t.Fatal(err)
	}
	if atSigns != 0 {
		t.Errorf("%d audit events of the account contain an at sign", atSigns)
	}
}

func TestBillingAccountNameAuditOrdinaryName(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	account := createAccount(t, owner, "Platform team")
	if _, err := owner.Client.UpdateBillingAccount(ctx(), connect.NewRequest(&accountsv1.UpdateBillingAccountRequest{
		BillingAccountId: account.GetBillingAccountId(), Name: "Platform team 2",
	})); err != nil {
		t.Fatalf("UpdateBillingAccount: %v", err)
	}
	created := auditDetails(t, env, account.GetBillingAccountId(), "billing_account_created", 1)
	if got := created[0]["name"]; got != "Platform team" {
		t.Errorf("billing_account_created name = %q, want it unchanged", got)
	}
	renamed := auditDetails(t, env, account.GetBillingAccountId(), "billing_account_renamed", 1)
	if renamed[0]["old_name"] != "Platform team" || renamed[0]["new_name"] != "Platform team 2" {
		t.Errorf("billing_account_renamed details = %v, want both names unchanged", renamed[0])
	}
}

func TestLinkAuditName(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)

	readLinkName := func(org string) string {
		t.Helper()
		var name string
		if err := env.DB.Pool.QueryRow(ctx(), `SELECT organization_name FROM organization_links
			WHERE service = 'ownsand' AND organization_id = $1 AND unlink_time IS NULL`, org).Scan(&name); err != nil {
			t.Fatalf("read the link name: %v", err)
		}
		return name
	}

	// An email-bearing name is stored on the link, and the events omit it.
	emailOrg := newOrg(t)
	link(t, env, f.AccountID, emailOrg, f.Owner.ID, "ops@example.com")
	link(t, env, f.AccountID, emailOrg, f.Owner.ID, "Ops team@example.org")
	if got := readLinkName(emailOrg); got != "Ops team@example.org" {
		t.Fatalf("link name = %q, want the accepted name", got)
	}
	// An ordinary name is kept in the event details.
	plainOrg := newOrg(t)
	link(t, env, f.AccountID, plainOrg, f.Owner.ID, "Plain org")
	link(t, env, f.AccountID, plainOrg, f.Owner.ID, "Plain org 2")
	if got := readLinkName(plainOrg); got != "Plain org 2" {
		t.Fatalf("link name = %q, want the accepted name", got)
	}

	linked := auditDetails(t, env, f.AccountID, "organization_linked", 2)
	renamed := auditDetails(t, env, f.AccountID, "organization_link_renamed", 2)
	for _, ev := range append(append([]map[string]string{}, linked...), renamed...) {
		if got := ev["actor_user_id"]; got != f.Owner.ID {
			t.Errorf("event actor = %q, want %q: %v", got, f.Owner.ID, ev)
		}
		if ev["service"] != "ownsand" {
			t.Errorf("event service = %q, want ownsand: %v", ev["service"], ev)
		}
		if ev["organization_id"] != emailOrg && ev["organization_id"] != plainOrg {
			t.Errorf("event organization_id = %q, want a linked organization: %v", ev["organization_id"], ev)
		}
	}
	byOrg := func(events []map[string]string, org string) map[string]string {
		t.Helper()
		for _, ev := range events {
			if ev["organization_id"] == org {
				return ev
			}
		}
		t.Fatalf("no event of organization %s in %v", org, events)
		return nil
	}
	if got := byOrg(linked, emailOrg)["organization_name"]; got != redactedEmail {
		t.Errorf("organization_linked organization_name = %q, want %q", got, redactedEmail)
	}
	rename := byOrg(renamed, emailOrg)
	if rename["old_name"] != redactedEmail || rename["new_name"] != "Ops "+redactedEmail {
		t.Errorf("organization_link_renamed names = %q and %q, want %q and %q", rename["old_name"], rename["new_name"], redactedEmail, "Ops "+redactedEmail)
	}
	if got := byOrg(linked, plainOrg)["organization_name"]; got != "Plain org" {
		t.Errorf("organization_linked organization_name = %q, want it unchanged", got)
	}
	rename = byOrg(renamed, plainOrg)
	if rename["old_name"] != "Plain org" || rename["new_name"] != "Plain org 2" {
		t.Errorf("organization_link_renamed names = %q and %q, want both unchanged", rename["old_name"], rename["new_name"])
	}
	var atSigns int
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM billing_audit_events
		WHERE billing_account_id = $1 AND kind IN ('organization_linked', 'organization_link_renamed')
		AND details::text LIKE '%@%'`, f.AccountID).Scan(&atSigns); err != nil || atSigns != 0 {
		t.Errorf("%d link audit events contain an at sign (%v)", atSigns, err)
	}
}
