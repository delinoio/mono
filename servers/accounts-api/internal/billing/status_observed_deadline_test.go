// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"sync"
	"testing"
	"time"
)

// scriptedClock is the business clock of a service whose nth read (1-based)
// returns at(n). before runs on the nth read before it returns, and stands for
// a concurrent transaction that commits between two steps of one call. A hook
// must not touch the row of the billing account, because the recomputation
// holds its lock when it reads the clock.
type scriptedClock struct {
	mu     sync.Mutex
	reads  int
	at     func(read int) time.Time
	before func(read int)
}

func (c *scriptedClock) Now() time.Time {
	c.mu.Lock()
	c.reads++
	n := c.reads
	c.mu.Unlock()
	if c.before != nil {
		c.before(n)
	}
	return c.at(n)
}

// spikeAt returns a script whose read number high returns the deadline time
// and whose other reads return the earlier time, a clock that moves backward
// after the one read that selected the work.
func spikeAt(high int, deadline, earlier time.Time) func(int) time.Time {
	return func(n int) time.Time {
		if n == high {
			return deadline
		}
		return earlier
	}
}

// blockedByCancellation returns a billing account with one link that is
// BLOCKED because its subscription was canceled, the link and the block start.
func (f *fixture) blockedByCancellation() (acct, org string, blockedAt time.Time) {
	f.t.Helper()
	acct = f.account()
	sub := f.activate(acct)
	f.credit(acct, 1000)
	org = f.link(acct, "Acme")
	f.wantStatus(org, StatusAllowed, ReasonNone)
	f.cancelSubscription(acct, sub)
	st := f.wantStatus(org, StatusBlocked, ReasonNoActiveSubscription)
	f.s.RunOnce(ctx())
	return acct, org, *st.BlockedSince
}

// suspendedEmails counts the suspended notices that were sent.
func (f *fixture) suspendedEmails() int {
	n := 0
	for _, m := range f.orgEmails() {
		if len(m) >= len("organization_suspended") && m[:len("organization_suspended")] == "organization_suspended" {
			n++
		}
	}
	return n
}

// TestSuspendDueKeepsTheObservedDeadlineWhenTheClockMovesBack covers a link
// whose suspension deadline the sweep selected as due. The clock reads an
// earlier time in the transaction of the account. The link is suspended once,
// with one status sequence and one suspended notice.
func TestSuspendDueKeepsTheObservedDeadlineWhenTheClockMovesBack(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, org, blockedAt := f.blockedByCancellation()
	blocked := f.status(org)
	deadline := blockedAt.Add(SuspendAfter)
	if !blocked.SuspendTime.Equal(deadline) {
		t.Fatalf("suspend time %v, want %v", blocked.SuspendTime, deadline)
	}
	f.clock.Set(deadline)
	suspendedBefore := f.suspendedEmails()

	// Read 1 is the sample of the sweep. Read 2 is the sample of the account
	// transaction, an hour before the deadline and after the block.
	clock := &scriptedClock{at: spikeAt(1, deadline, blockedAt.Add(time.Hour))}
	f.s.now = clock.Now
	if err := f.s.SuspendDue(ctx(), SuspendFilter{}); err != nil {
		t.Fatal(err)
	}
	f.s.now = f.clock.Now
	if clock.reads < 2 {
		t.Fatalf("clock was read %d times, want at least 2", clock.reads)
	}

	got := f.wantStatus(org, StatusSuspended, ReasonNoActiveSubscription)
	if got.Sequence != blocked.Sequence+1 {
		t.Fatalf("sequence %d, want %d: one committed transition", got.Sequence, blocked.Sequence+1)
	}
	if !got.BlockedSince.Equal(blockedAt) || !got.SuspendTime.Equal(deadline) {
		t.Fatalf("suspension keeps blocked_since %v and suspend_time %v, got %v and %v",
			blockedAt, deadline, got.BlockedSince, got.SuspendTime)
	}
	f.s.RunOnce(ctx())
	f.s.RunOnce(ctx())
	if n := f.suspendedEmails() - suspendedBefore; n != 2 {
		t.Fatalf("%d suspended notices queued by one transition, want 2 (owner and admin): %v", n, f.orgEmails())
	}

	// Another sweep at the lower clock changes nothing.
	f.clock.Set(blockedAt.Add(time.Hour))
	if err := f.s.SuspendDue(ctx(), SuspendFilter{}); err != nil {
		t.Fatal(err)
	}
	if again := f.status(org); again.Sequence != got.Sequence {
		t.Fatalf("sequence %d after a second sweep, want %d", again.Sequence, got.Sequence)
	}
}

// TestSuspendDueAllowsAnAccountThatRecoveredBeforeTheLock covers an account
// that recovers after the sweep selected it and before its transaction takes
// the standing: the link is allowed, not suspended.
func TestSuspendDueAllowsAnAccountThatRecoveredBeforeTheLock(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct, org, blockedAt := f.blockedByCancellation()
	blocked := f.status(org)
	deadline := blockedAt.Add(SuspendAfter)
	f.clock.Set(deadline)
	suspendedBefore := f.suspendedEmails()

	clock := &scriptedClock{at: spikeAt(1, deadline, blockedAt.Add(time.Hour))}
	// The subscription becomes active again between the selection of the
	// sweep and the standing check of the account transaction.
	clock.before = func(read int) {
		if read == 2 {
			f.mustExec(`UPDATE subscriptions SET status = 'active' WHERE billing_account_id = $1`, acct)
		}
	}
	f.s.now = clock.Now
	if err := f.s.SuspendDue(ctx(), SuspendFilter{}); err != nil {
		t.Fatal(err)
	}
	f.s.now = f.clock.Now
	if clock.reads < 2 {
		t.Fatalf("clock was read %d times, want at least 2", clock.reads)
	}

	got := f.wantStatus(org, StatusAllowed, ReasonNone)
	if got.Sequence != blocked.Sequence+1 {
		t.Fatalf("sequence %d, want %d: one committed transition", got.Sequence, blocked.Sequence+1)
	}
	f.s.RunOnce(ctx())
	if n := f.suspendedEmails() - suspendedBefore; n != 0 {
		t.Fatalf("%d suspended notices for a recovered account: %v", n, f.orgEmails())
	}
}

// TestStandingRefreshKeepsTheObservedDeadlineWhenTheClockMovesBack covers a
// link whose expired credit or confirmed cancellation the standing refresh
// selected as due, and whose clock reads an earlier time in the account
// transaction. The link is blocked once, or stays allowed when the account
// recovered before the lock.
func TestStandingRefreshKeepsTheObservedDeadlineWhenTheClockMovesBack(t *testing.T) {
	t.Parallel()
	deadlines := []struct {
		name string
		// arm moves the deadline of the account to expiresAt.
		arm func(f *fixture, accountID, grantID string, expiresAt time.Time)
		// recover removes the deadline: the standing is good again.
		recover    func(f *fixture, accountID, grantID string, expiresAt time.Time)
		wantReason StatusReason
	}{
		{
			name: "credit expiry",
			arm: func(f *fixture, _, grantID string, expiresAt time.Time) {
				f.mustExec(`UPDATE credit_grants SET expire_time = $2 WHERE credit_grant_id = $1`, grantID, expiresAt)
			},
			recover: func(f *fixture, _, grantID string, expiresAt time.Time) {
				f.mustExec(`UPDATE credit_grants SET expire_time = $2 WHERE credit_grant_id = $1`, grantID, expiresAt.AddDate(1, 0, 0))
			},
			wantReason: ReasonNonPositiveBalance,
		},
		{
			name: "confirmed cancellation",
			arm: func(f *fixture, accountID, _ string, expiresAt time.Time) {
				f.mustExec(`UPDATE subscriptions SET cancel_at_period_end = true, current_period_end = $2
					WHERE billing_account_id = $1`, accountID, expiresAt)
			},
			recover: func(f *fixture, accountID, _ string, _ time.Time) {
				f.mustExec(`UPDATE subscriptions SET cancel_at_period_end = false WHERE billing_account_id = $1`, accountID)
			},
			wantReason: ReasonNoActiveSubscription,
		},
	}
	for _, d := range deadlines {
		for _, recovered := range []bool{false, true} {
			name := d.name
			if recovered {
				name += "/recovered before the lock"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				f := newFixture(t)
				acct := f.account()
				f.activate(acct)
				grant := f.grant(acct, LedgerManualTopUp, usd)
				org := f.link(acct, "Acme")
				deadline := f.clock.Now().Add(time.Hour)
				d.arm(f, acct, grant, deadline)
				allowed := f.wantStatus(org, StatusAllowed, ReasonNone)

				// Read 1 is the sample that selects the account, after the
				// deadline. Read 2 is the sample of the account transaction,
				// before it.
				later, earlier := deadline.Add(time.Hour), deadline.Add(-30*time.Minute)
				clock := &scriptedClock{at: spikeAt(1, later, earlier)}
				if recovered {
					clock.before = func(read int) {
						if read == 2 {
							d.recover(f, acct, grant, deadline)
						}
					}
				}
				f.s.now = clock.Now
				got, err := f.s.CurrentStatuses(ctx(), "ownsand", []string{org})
				f.s.now = f.clock.Now
				if err != nil {
					t.Fatal(err)
				}
				if clock.reads < 2 || len(got) != 1 {
					t.Fatalf("clock reads %d, statuses %d", clock.reads, len(got))
				}
				if recovered {
					st := f.wantStatus(org, StatusAllowed, ReasonNone)
					if st.Sequence != allowed.Sequence {
						t.Fatalf("sequence %d, want the unchanged %d", st.Sequence, allowed.Sequence)
					}
					return
				}
				st := f.wantStatus(org, StatusBlocked, d.wantReason)
				if st.Sequence != allowed.Sequence+1 {
					t.Fatalf("sequence %d, want %d: one committed transition", st.Sequence, allowed.Sequence+1)
				}
				if got[0].Sequence != st.Sequence {
					t.Fatalf("returned sequence %d, want the persisted %d", got[0].Sequence, st.Sequence)
				}
			})
		}
	}
}

// TestPageDeadlineCheckKeepsTheObservedDeadlineWhenTheClockMovesBack covers a
// page whose deadline check finds a BLOCKED link past its suspension time at
// one clock sample, and whose account transaction reads an earlier sample.
func TestPageDeadlineCheckKeepsTheObservedDeadlineWhenTheClockMovesBack(t *testing.T) {
	t.Parallel()
	type reader struct {
		name string
		// check is the number of the clock read of the deadline check of the
		// page, after the sweep and the standing refresh of the reader.
		check int
		read  func(t *testing.T, f *fixture, acct, org string) []OrganizationStatus
	}
	readers := []reader{
		{"current statuses", 2, func(t *testing.T, f *fixture, _, org string) []OrganizationStatus {
			got, err := f.s.CurrentStatuses(ctx(), "ownsand", []string{org})
			if err != nil {
				t.Fatal(err)
			}
			return got
		}},
		{"status changes", 3, func(t *testing.T, f *fixture, _, _ string) []OrganizationStatus {
			got, err := f.s.ListStatusChanges(ctx(), "ownsand", 0, 10)
			if err != nil {
				t.Fatal(err)
			}
			return got
		}},
		{"linked organizations", 3, func(t *testing.T, f *fixture, acct, _ string) []OrganizationStatus {
			got, err := f.s.LinkedOrganizations(ctx(), acct, time.Time{}, "00000000-0000-0000-0000-000000000000", false, 10, nil)
			if err != nil {
				t.Fatal(err)
			}
			return got
		}},
	}
	for _, r := range readers {
		for _, recovered := range []bool{false, true} {
			name := r.name
			if recovered {
				name += "/recovered before the lock"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				f := newFixture(t)
				acct, org, blockedAt := f.blockedByCancellation()
				blocked := f.status(org)
				deadline := blockedAt.Add(SuspendAfter)
				f.clock.Set(deadline)
				suspendedBefore := f.suspendedEmails()

				// The sweep and the standing refresh read an earlier time and
				// select nothing. The deadline check reads the deadline. The
				// account transaction reads an earlier time again.
				clock := &scriptedClock{at: spikeAt(r.check, deadline, blockedAt.Add(time.Hour))}
				if recovered {
					clock.before = func(read int) {
						if read == r.check+1 {
							f.mustExec(`UPDATE subscriptions SET status = 'active' WHERE billing_account_id = $1`, acct)
						}
					}
				}
				f.s.now = clock.Now
				got := r.read(t, f, acct, org)
				f.s.now = f.clock.Now
				if clock.reads <= r.check {
					t.Fatalf("clock was read %d times, want more than %d", clock.reads, r.check)
				}
				if len(got) != 1 {
					t.Fatalf("page has %d statuses %s, want 1", len(got), describeStatuses(got))
				}

				wantStatus, wantReason := StatusSuspended, ReasonNoActiveSubscription
				if recovered {
					wantStatus, wantReason = StatusAllowed, ReasonNone
				}
				st := f.wantStatus(org, wantStatus, wantReason)
				if st.Sequence != blocked.Sequence+1 {
					t.Fatalf("sequence %d, want %d: one committed transition", st.Sequence, blocked.Sequence+1)
				}
				if got[0].Status != wantStatus || got[0].Sequence != st.Sequence {
					t.Fatalf("page holds %s at sequence %d, want the persisted %s at %d",
						got[0].Status, got[0].Sequence, st.Status, st.Sequence)
				}
				f.s.RunOnce(ctx())
				want := 0
				if !recovered {
					want = 2
				}
				if n := f.suspendedEmails() - suspendedBefore; n != want {
					t.Fatalf("%d suspended notices, want %d: %v", n, want, f.orgEmails())
				}
			})
		}
	}
}
