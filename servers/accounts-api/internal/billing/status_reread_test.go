// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"fmt"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
)

// firingClock is the business clock of a service. It runs fire once, on its
// nth read, and returns the time after fire. It stands for a concurrent
// transaction that commits between the selection of a page and the final
// deadline check of the page: the page is selected before the nth read and
// the nth read is the first read of that final check.
//
// Reads from inside fire return the base clock and are not counted. A page
// read runs on one goroutine, so the clock needs no lock.
type firingClock struct {
	base   *testClock
	reads  int
	at     int
	fire   func()
	firing bool
	fired  bool
}

func (c *firingClock) Now() time.Time {
	if c.firing {
		return c.base.Now()
	}
	c.reads++
	if c.reads == c.at && !c.fired {
		c.fired, c.firing = true, true
		c.fire()
		c.firing = false
	}
	return c.base.Now()
}

// TestStatusPageRereadsAfterConcurrentDeadlineRefresh covers a page whose
// captured ALLOWED row crosses its deadline, a grant expiry or a confirmed
// cancellation, while a concurrent transaction commits the refreshed status
// before the final deadline check of the page. The check selects only links
// whose stored status is still stale, so it cannot see the corrected row.
// Each reader must read the same page again and return the persisted rows.
func TestStatusPageRereadsAfterConcurrentDeadlineRefresh(t *testing.T) {
	t.Parallel()
	type scene struct {
		f            *fixture
		accountA     string
		accountB     string
		orgA1, orgA2 string
		orgB         string
	}
	type reader struct {
		name string
		// reads is the 1-based number of the clock read that starts the final
		// deadline check of the page.
		reads int
		// read returns the statuses of the page, ordered as the reader orders
		// them.
		read func(t *testing.T, sc scene) []OrganizationStatus
		// wantOrgs returns the organizations of the page that the persisted
		// state selects after the refresh of account A, in page order.
		wantOrgs func(sc scene) []string
	}
	readers := []reader{
		{
			name: "current statuses", reads: 2,
			read: func(t *testing.T, sc scene) []OrganizationStatus {
				got, err := sc.f.s.CurrentStatuses(ctx(), "ownsand", []string{sc.orgA1, sc.orgB})
				if err != nil {
					t.Fatal(err)
				}
				return got
			},
			wantOrgs: func(sc scene) []string {
				orgs := []string{sc.orgA1, sc.orgB}
				if orgs[0] > orgs[1] {
					orgs[0], orgs[1] = orgs[1], orgs[0]
				}
				return orgs
			},
		},
		{
			// The captured page holds the lowest sequence, link A1. The refresh
			// gives it a sequence above account B, so the page read again holds
			// the link of account B.
			name: "status changes", reads: 3,
			read: func(t *testing.T, sc scene) []OrganizationStatus {
				got, err := sc.f.s.ListStatusChanges(ctx(), "ownsand", 0, 1)
				if err != nil {
					t.Fatal(err)
				}
				return got
			},
			wantOrgs: func(sc scene) []string { return []string{sc.orgB} },
		},
		{
			name: "linked organizations", reads: 3,
			read: func(t *testing.T, sc scene) []OrganizationStatus {
				got, err := sc.f.s.LinkedOrganizations(ctx(), sc.accountA, time.Time{}, "00000000-0000-0000-0000-000000000000", false, 1, nil)
				if err != nil {
					t.Fatal(err)
				}
				return got
			},
			wantOrgs: func(sc scene) []string { return []string{sc.orgA1} },
		},
	}
	deadlines := []struct {
		name string
		// arm moves the deadline of account A to expiresAt.
		arm func(f *fixture, accountID, grantID, subID string, expiresAt time.Time)
		// wantReason is the reason of the refreshed status.
		wantReason StatusReason
	}{
		{
			name: "credit expiry",
			arm: func(f *fixture, _, grantID, _ string, expiresAt time.Time) {
				f.mustExec(`UPDATE credit_grants SET expire_time = $2 WHERE credit_grant_id = $1`, grantID, expiresAt)
			},
			wantReason: ReasonNonPositiveBalance,
		},
		{
			name: "confirmed cancellation",
			arm: func(f *fixture, accountID, _, _ string, expiresAt time.Time) {
				f.mustExec(`UPDATE subscriptions SET cancel_at_period_end = true, current_period_end = $2
					WHERE billing_account_id = $1`, accountID, expiresAt)
			},
			wantReason: ReasonNoActiveSubscription,
		},
	}
	for _, r := range readers {
		for _, d := range deadlines {
			for _, crossed := range []bool{true, false} {
				name := r.name + "/" + d.name
				if !crossed {
					name += "/deadline not reached"
				}
				t.Run(name, func(t *testing.T) {
					f := newFixture(t)
					sc := scene{f: f, accountA: f.account(), accountB: f.account()}
					subA := f.activate(sc.accountA)
					grantA := f.grant(sc.accountA, LedgerManualTopUp, usd)
					f.activate(sc.accountB)
					f.grant(sc.accountB, LedgerManualTopUp, usd)
					sc.orgA1 = f.link(sc.accountA, "A1")
					sc.orgB = f.link(sc.accountB, "B")
					sc.orgA2 = f.link(sc.accountA, "A2")
					deadline := f.clock.Now().Add(time.Hour)
					d.arm(f, sc.accountA, grantA, subA, deadline)
					for _, org := range []string{sc.orgA1, sc.orgA2, sc.orgB} {
						f.wantStatus(org, StatusAllowed, ReasonNone)
					}

					// The refresh commits on another connection before the final
					// check of the page, as a worker or a ledger operation does.
					advance := 2 * time.Hour
					if !crossed {
						advance = 10 * time.Minute
					}
					clock := &firingClock{base: f.clock, at: r.reads, fire: func() {
						f.clock.Advance(advance)
						if err := f.s.SyncAccount(ctx(), sc.accountA); err != nil {
							t.Errorf("concurrent refresh: %v", err)
						}
					}}
					f.s.now = clock.Now
					got := r.read(t, sc)
					if !clock.fired {
						t.Fatalf("the concurrent refresh never ran: only %d clock reads", clock.reads)
					}

					wantStatus, wantReason := StatusBlocked, d.wantReason
					if !crossed {
						wantStatus, wantReason = StatusAllowed, ReasonNone
					}
					for _, org := range []string{sc.orgA1, sc.orgA2} {
						f.wantStatus(org, wantStatus, wantReason)
					}
					f.wantStatus(sc.orgB, StatusAllowed, ReasonNone)

					// The page equals the persisted rows that it selects: no
					// returned row is a copy captured before the refresh.
					wantOrgs := r.wantOrgs(sc)
					if !crossed && r.name == "status changes" {
						// Nothing changed, so the captured page still holds link A1.
						wantOrgs = []string{sc.orgA1}
					}
					if len(got) != len(wantOrgs) {
						t.Fatalf("page has %d statuses %s, want organizations %v", len(got), describeStatuses(got), wantOrgs)
					}
					for i, org := range wantOrgs {
						if got[i].OrganizationID != org {
							t.Fatalf("page[%d] is organization %s, want %s (page %s)", i, got[i].OrganizationID, org, describeStatuses(got))
						}
						persisted := f.status(org)
						if got[i].LinkID != persisted.LinkID || !proto.Equal(got[i].Proto(), persisted.Proto()) {
							t.Fatalf("page[%d] = %+v, want the persisted status %+v", i, got[i], persisted)
						}
					}
				})
			}
		}
	}
}

func (f *fixture) mustExec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Pool.Exec(ctx(), sql, args...); err != nil {
		f.t.Fatal(err)
	}
}

func describeStatuses(statuses []OrganizationStatus) string {
	out := "["
	for i, o := range statuses {
		if i > 0 {
			out += " "
		}
		out += fmt.Sprintf("%s:%s/%s@%d", o.OrganizationID, o.Status, o.Reason, o.Sequence)
	}
	return out + "]"
}
