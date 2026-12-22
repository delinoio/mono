// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/billing"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

// TestLinkOrganizationWithLaggingClockStartsBlocked links an organization to an
// unpaid account on an instance whose clock is behind the recorded decision.
// The new link gets the whole grace period from the decision time, keeps it on
// later recomputations and keeps its sampled link time.
func TestLinkOrganizationWithLaggingClockStartsBlocked(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	start := time.Date(2026, time.March, 2, 12, 0, 0, 0, time.UTC)
	env.Clock.Set(start)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Unpaid").GetBillingAccountId()
	first, second := newOrg(t), newOrg(t)
	link(t, env, accountID, first, owner.ID, "First")

	current := func(org string) billing.OrganizationStatus {
		t.Helper()
		st, ok, err := billing.CurrentStatus(ctx(), env.DB.Pool, "ownsand", org)
		if err != nil || !ok {
			t.Fatalf("CurrentStatus = %v, %v", ok, err)
		}
		return st
	}
	syncAt := func(at time.Time) {
		t.Helper()
		env.Clock.Set(at)
		if err := env.Billing.SyncAccount(ctx(), accountID); err != nil {
			t.Fatal(err)
		}
	}
	notices := func(kind billing.NotificationKind, linkID string) int {
		t.Helper()
		var n int
		if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM billing_notifications
			WHERE billing_account_id = $1 AND kind = $2 AND strpos(dedup_key, $3) > 0`,
			accountID, string(kind), linkID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// The first link is suspended 5 days later, which records the decision.
	syncAt(start.Add(5 * 24 * time.Hour))
	suspended := current(first)
	if suspended.Status != billing.StatusSuspended {
		t.Fatalf("first link = %+v, want suspended", suspended)
	}
	var decision time.Time
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT status_update_time FROM organization_links
		WHERE organization_link_id = $1`, suspended.LinkID).Scan(&decision); err != nil {
		t.Fatal(err)
	}

	// The instance that creates the second link reads a time 4 days before
	// the recorded decision.
	lagging := start.Add(24 * time.Hour)
	env.Clock.Set(lagging)
	resp := link(t, env, accountID, second, owner.ID, "Second")
	wantSuspend := decision.Add(billing.SuspendAfter)
	if got := resp.GetStatus(); got.GetStatus() != blocked || !got.GetBlockedSince().AsTime().Equal(decision) ||
		!got.GetSuspendTime().AsTime().Equal(wantSuspend) {
		t.Fatalf("new link = %v from %v to %v, want blocked from %v to %v", got.GetStatus(),
			got.GetBlockedSince().AsTime(), got.GetSuspendTime().AsTime(), decision, wantSuspend)
	}
	created := current(second)
	if n, m := notices(billing.NotifyOrganizationBlocked, created.LinkID),
		notices(billing.NotifyOrganizationSuspended, created.LinkID); n != 1 || m != 0 {
		t.Fatalf("notices of the new link = %d blocked and %d suspended, want 1 and 0", n, m)
	}

	// The link time, which attributes usage, and the audit time stay the
	// sample of the lagging clock.
	var auditTime time.Time
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT create_time FROM billing_audit_events
		WHERE billing_account_id = $1 AND kind = 'organization_linked' AND details->>'organization_id' = $2`,
		accountID, second).Scan(&auditTime); err != nil {
		t.Fatal(err)
	}
	if created.LinkTime.Before(lagging) || created.LinkTime.After(lagging.Add(time.Minute)) || !auditTime.Equal(created.LinkTime) {
		t.Fatalf("link time = %v, audit time = %v, want the sample at %v", created.LinkTime, auditTime, lagging)
	}

	// Recomputations at unchanged billing state, on the lagging and on a
	// correct clock, change nothing until the deadline passes.
	for _, at := range []time.Time{lagging, decision.Add(time.Hour), wantSuspend.Add(-time.Second)} {
		syncAt(at)
		if st := current(second); st.Status != billing.StatusBlocked || st.Sequence != created.Sequence ||
			!st.BlockedSince.Equal(decision) || !st.SuspendTime.Equal(wantSuspend) {
			t.Fatalf("new link at %v = %+v, want unchanged %+v", at, st, created)
		}
		if st := current(first); st.Status != billing.StatusSuspended || st.Sequence != suspended.Sequence {
			t.Fatalf("first link at %v = %+v, want unchanged %+v", at, st, suspended)
		}
	}
	syncAt(wantSuspend)
	syncAt(wantSuspend.Add(time.Hour))
	if st := current(second); st.Status != billing.StatusSuspended || !st.BlockedSince.Equal(decision) ||
		!st.SuspendTime.Equal(wantSuspend) {
		t.Fatalf("new link after the deadline = %+v, want suspended from %v", st, decision)
	}
	if n, m := notices(billing.NotifyOrganizationBlocked, created.LinkID),
		notices(billing.NotifyOrganizationSuspended, created.LinkID); n != 1 || m != 1 {
		t.Fatalf("notices of the new link = %d blocked and %d suspended, want 1 and 1", n, m)
	}
}
