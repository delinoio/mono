// SPDX-License-Identifier: FSL-1.1-ALv2

package billing_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
)

// blocked, suspended and allowed shorten the account statuses of the tests.
const (
	remoteBlocked   = accountsv1.BillingStatus_BILLING_STATUS_BLOCKED
	remoteSuspended = accountsv1.BillingStatus_BILLING_STATUS_SUSPENDED
	remoteAllowed   = accountsv1.BillingStatus_BILLING_STATUS_ALLOWED
)

// equalTime reports whether got is a non-nil time equal to want.
func equalTime(got *time.Time, want time.Time) bool { return got != nil && got.Equal(want) }

// poll runs one poll of the fixture.
func (f *statusFixture) poll(t *testing.T) {
	t.Helper()
	if err := f.statuses.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// TestRecoveryAndNewBlockBetweenPollsRestartsTheClock checks that a link in
// non-payment whose account recovers and is blocked again before the next
// poll starts a new local block interval: OwnSand only sees the newest
// status (BLOCKED with the new start), and the 3-day suspension clock of the
// new interval runs from that start instead of from the earlier one.
func TestRecoveryAndNewBlockBetweenPollsRestartsTheClock(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 4, 9, 0, 0, 0, time.UTC)
	f := newStatusFixture(t, t0)
	f.addOrg(t, org1)
	f.link(t, org1, accountA)

	first := t0.Add(time.Hour)
	f.clock.Set(first)
	f.fake.SetAccountStatus(accountA, remoteBlocked, first)
	f.poll(t)
	st := f.load(t, org1)
	if st.Phase != billing.PhaseBlocked || !equalTime(st.BlockedSince, first) || !equalTime(st.RemoteBlockedSince, first) {
		t.Fatalf("first interval = %+v", st)
	}

	// The account recovers and is blocked again; no poll runs in between,
	// so the control plane never sees the ALLOWED status.
	f.clock.Set(first.Add(24 * time.Hour))
	f.fake.SetAccountStatus(accountA, remoteAllowed, time.Time{})
	second := first.Add(36 * time.Hour)
	f.clock.Set(second)
	f.fake.SetAccountStatus(accountA, remoteBlocked, second)
	f.poll(t)
	st = f.load(t, org1)
	if st.Phase != billing.PhaseBlocked || !equalTime(st.BlockedSince, second) || !equalTime(st.RemoteBlockedSince, second) {
		t.Fatalf("second interval = %+v, want the block start %v", st, second)
	}
	if got, want := st.SuspendTime(), second.Add(billing.SuspendAfter); !got.Equal(want) {
		t.Fatalf("suspend time = %v, want %v", got, want)
	}
	// The deadline of the first interval passes without a suspension.
	if got := st.Confirmed(first.Add(billing.SuspendAfter)); got != billing.PhaseBlocked {
		t.Fatalf("at the first deadline = %v, want BLOCKED", got)
	}
	if got := st.Confirmed(second.Add(billing.SuspendAfter)); got != billing.PhaseSuspended {
		t.Fatalf("at the second deadline = %v, want SUSPENDED", got)
	}
}

func TestRecoveryWithCachedRemoteBlockStart(t *testing.T) {
	t.Parallel()
	localStart := time.Date(2026, 11, 4, 9, 0, 0, 0, time.UTC)
	linkTime := localStart.Add(71*time.Hour + 59*time.Minute)
	oldDeadline := localStart.Add(72 * time.Hour)

	recoveryAt := func(delta int64) func(int64) int64 {
		return func(sequence int64) int64 { return sequence + delta }
	}
	for _, tc := range []struct {
		name           string
		cachedOffset   time.Duration
		reportedOffset time.Duration
		lastAllowed    func(int64) int64
		missingStart   bool
		remotePhase    accountsv1.BillingStatus
		wantNewStart   bool
	}{
		{name: "equal timestamp", lastAllowed: recoveryAt(2), remotePhase: remoteBlocked, wantNewStart: true},
		{name: "older timestamp", cachedOffset: 10 * time.Millisecond, lastAllowed: recoveryAt(2), remotePhase: remoteBlocked, wantNewStart: true},
		{name: "equal timestamp without recovery", remotePhase: remoteBlocked},
		{name: "recovery at cached sequence", lastAllowed: recoveryAt(0), remotePhase: remoteBlocked},
		{name: "recovery at incoming sequence", lastAllowed: recoveryAt(3), remotePhase: remoteBlocked},
		{name: "missing timestamp", lastAllowed: recoveryAt(2), missingStart: true, remotePhase: remoteBlocked},
		{name: "later timestamp without recovery", reportedOffset: time.Second, remotePhase: remoteBlocked, wantNewStart: true},
		{name: "explicit suspension after recovery", lastAllowed: recoveryAt(2), remotePhase: remoteSuspended, wantNewStart: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStatusFixture(t, localStart)
			f.addOrg(t, org1)
			f.clock.Set(linkTime)
			cachedRemote := linkTime.Add(tc.cachedOffset)
			f.fake.SetAccountStatus(accountA, remoteBlocked, cachedRemote)
			cached := f.link(t, org1, accountA)
			if cached.Sequence <= 0 || !equalTime(cached.BlockedSince, localStart) || !equalTime(cached.RemoteBlockedSince, cachedRemote) {
				t.Fatalf("first link did not preserve the local block start: %+v", cached)
			}

			next := &accountsv1.OrganizationBillingStatus{
				Service: billing.ServiceID, OrganizationId: org1, BillingAccountId: accountA,
				Status: tc.remotePhase, Sequence: cached.Sequence + 3,
			}
			if tc.lastAllowed != nil {
				next.LastAllowedSequence = tc.lastAllowed(cached.Sequence)
			}
			reportedStart := linkTime.Add(tc.reportedOffset)
			wantRemote := cachedRemote
			if !tc.missingStart {
				next.BlockedSince = timestamppb.New(reportedStart)
				wantRemote = reportedStart
			}

			wantStart, wantPhase := localStart, billing.PhaseSuspended
			if tc.wantNewStart {
				wantStart = reportedStart
				if tc.remotePhase == remoteBlocked {
					wantPhase = billing.PhaseBlocked
				}
			}
			wantDeadline := wantStart.Add(72 * time.Hour)
			check := func() billing.Status {
				t.Helper()
				st := f.load(t, org1)
				if st.Sequence != next.Sequence || st.Phase != wantPhase || !equalTime(st.BlockedSince, wantStart) ||
					!equalTime(st.RemoteBlockedSince, wantRemote) || !st.SuspendTime().Equal(wantDeadline) {
					t.Fatalf("cached status = %+v, deadline %v; want phase %v, local start %v, remote start %v, deadline %v",
						st, st.SuspendTime(), wantPhase, wantStart, wantRemote, wantDeadline)
				}
				return st
			}

			f.clock.Set(linkTime.Add(65 * time.Second))
			f.statuses.ApplyReportStatuses(t.Context(), []*accountsv1.OrganizationBillingStatus{next})
			st := check()
			if wantPhase == billing.PhaseBlocked {
				if st.Confirmed(oldDeadline) != billing.PhaseBlocked ||
					st.Confirmed(wantDeadline.Add(-time.Microsecond)) != billing.PhaseBlocked ||
					st.Confirmed(wantDeadline) != billing.PhaseSuspended {
					t.Fatal("the 72-hour grace period did not use the new block start")
				}
			}

			f.clock.Advance(time.Minute)
			f.statuses.ApplyReportStatuses(t.Context(), []*accountsv1.OrganizationBillingStatus{next})
			check()
		})
	}
}

func TestPollUsesLastAllowedSequenceForLegacyBlock(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	first := time.Date(2026, 11, 4, 9, 0, 0, 0, time.UTC)
	f := newStatusFixture(t, first)
	f.addOrg(t, org1)
	f.link(t, org1, accountA)
	f.fake.SetAccountStatus(accountA, remoteBlocked, first)
	f.poll(t)
	cachedSequence := f.load(t, org1).Sequence

	// Simulate a cached block that predates the remote block start column.
	if _, err := f.db.Pool.Exec(ctx, `UPDATE organization_billing SET remote_blocked_since = NULL
		WHERE organization_id = $1`, org1); err != nil {
		t.Fatal(err)
	}

	f.clock.Advance(time.Hour)
	f.fake.SetAccountStatus(accountA, remoteAllowed, time.Time{})
	recoverySequence := f.fake.Status(org1).GetSequence()
	f.fake.SetAccountStatus(accountA, remoteAllowed, time.Time{})
	f.clock.Advance(time.Hour)
	second := f.clock.Now()
	f.fake.SetAccountStatus(accountA, remoteBlocked, second)

	client := f.fake.Client()
	resp, err := client.ListBillingStatusChanges(ctx, connect.NewRequest(&accountsv1.ListBillingStatusChangesRequest{
		Service: billing.ServiceID, AfterSequence: cachedSequence,
	}))
	if err != nil {
		t.Fatal(err)
	}
	statuses := resp.Msg.GetStatuses()
	if len(statuses) != 1 || statuses[0].GetStatus() != remoteBlocked || statuses[0].GetLastAllowedSequence() != recoverySequence {
		t.Fatalf("latest statuses = %v, want one blocked status with recovery sequence %d", statuses, recoverySequence)
	}

	f.poll(t)
	st := f.load(t, org1)
	if st.Phase != billing.PhaseBlocked || st.Sequence != statuses[0].GetSequence() ||
		!equalTime(st.BlockedSince, second) || !st.SuspendTime().Equal(second.Add(billing.SuspendAfter)) {
		t.Fatalf("polled status = %+v, want new block interval starting at %v", st, second)
	}

	if _, err := client.UnlinkOrganization(ctx, connect.NewRequest(&accountsv1.UnlinkOrganizationRequest{
		Service: billing.ServiceID, OrganizationId: org1,
	})); err != nil {
		t.Fatal(err)
	}
	link, err := client.LinkOrganization(ctx, connect.NewRequest(&accountsv1.LinkOrganizationRequest{
		Service: billing.ServiceID, OrganizationId: org1, BillingAccountId: accountA, UserId: owner, OrganizationName: "org",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got := link.Msg.GetStatus(); got.GetStatus() != remoteBlocked || got.GetLastAllowedSequence() != 0 {
		t.Fatalf("new link status = %v, want a blocked status with no recorded recovery", got)
	}
}

// TestContinuingBlockKeepsItsStart checks that the same non-payment keeps its
// start when the account status changes from BLOCKED to SUSPENDED, when the
// same status is reported again and when a status without a block start
// arrives.
func TestContinuingBlockKeepsItsStart(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC)
	f := newStatusFixture(t, t0)
	ctx := context.Background()
	f.addOrg(t, org1)
	f.link(t, org1, accountA)
	start := t0.Add(time.Hour)
	f.clock.Set(start)
	f.fake.SetAccountStatus(accountA, remoteBlocked, start)
	f.poll(t)
	seq := f.load(t, org1).Sequence

	// The same interval changes to SUSPENDED with a new sequence.
	f.clock.Set(start.Add(billing.SuspendAfter))
	f.fake.SetAccountStatus(accountA, remoteSuspended, start)
	f.poll(t)
	st := f.load(t, org1)
	if st.Sequence <= seq || st.Phase != billing.PhaseSuspended || !equalTime(st.BlockedSince, start) || !equalTime(st.RemoteBlockedSince, start) {
		t.Fatalf("SUSPENDED of the same interval = %+v", st)
	}

	// A repeated poll and the same status with the applied sequence change
	// nothing.
	f.clock.Advance(time.Minute)
	f.poll(t)
	f.statuses.ApplyReportStatuses(ctx, []*accountsv1.OrganizationBillingStatus{f.fake.Status(org1)})
	if got := f.load(t, org1); !equalTime(got.BlockedSince, start) || got.Sequence != st.Sequence || got.Phase != billing.PhaseSuspended {
		t.Fatalf("repeated status = %+v", got)
	}

	// A later status without a block start is no new interval and keeps the
	// stored reported start.
	f.statuses.ApplyReportStatuses(ctx, []*accountsv1.OrganizationBillingStatus{{Service: billing.ServiceID, OrganizationId: org1, BillingAccountId: accountA,
		Status: remoteBlocked, Sequence: st.Sequence + 1}})
	if got := f.load(t, org1); !equalTime(got.BlockedSince, start) || !equalTime(got.RemoteBlockedSince, start) {
		t.Fatalf("status without a block start = %+v", got)
	}
}

// TestLinkAfterUnlinkKeepsEarlierStartAndLaterPollsDoNotReset checks the
// documented rule that an unlink followed by a link to a billing account in
// non-payment keeps the earlier local block start, and that neither a later
// status of the same remote interval nor a repeated poll moves it. Only a
// new remote interval after the link restarts the clock.
func TestLinkAfterUnlinkKeepsEarlierStartAndLaterPollsDoNotReset(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	f := newStatusFixture(t, t0)
	f.addOrg(t, org1)
	// Non-payment predates both links. Accounts starts its block at the
	// link time, while OwnSand keeps the organization creation time.
	f.clock.Advance(24 * time.Hour)
	firstLinkAt := f.clock.Now()
	accountBlockedSince := t0.Add(-time.Hour)
	f.fake.SetAccountStatus(accountB, remoteBlocked, accountBlockedSince)
	st := f.link(t, org1, accountB)
	if !equalTime(st.BlockedSince, t0) || !equalTime(st.RemoteBlockedSince, firstLinkAt) {
		t.Fatalf("first link = %+v, want local start %v and remote start %v", st, t0, firstLinkAt)
	}

	// Close the Accounts link so the same-account relink creates a new link.
	if _, err := f.fake.Client().UnlinkOrganization(t.Context(), connect.NewRequest(&accountsv1.UnlinkOrganizationRequest{
		Service: billing.ServiceID, OrganizationId: org1,
	})); err != nil {
		t.Fatal(err)
	}
	f.removeLink(t, org1, billing.SourceUnlink)
	if got := f.load(t, org1); got.Linked() || got.RemoteBlockedSince != nil || !equalTime(got.BlockedSince, t0) {
		t.Fatalf("after unlink = %+v", got)
	}
	f.clock.Advance(time.Hour)
	relinkedAt := f.clock.Now()
	st = f.link(t, org1, accountB)
	if st.Phase != billing.PhaseBlocked || !equalTime(st.BlockedSince, t0) || !equalTime(st.RemoteBlockedSince, relinkedAt) {
		t.Fatalf("after relink = %+v, want BLOCKED with local start %v and remote start %v", st, t0, relinkedAt)
	}

	// The same remote interval later becomes SUSPENDED, and a poll repeats:
	// the local start stays.
	f.fake.SetAccountStatus(accountB, remoteSuspended, accountBlockedSince)
	f.poll(t)
	f.poll(t)
	st = f.load(t, org1)
	if st.Phase != billing.PhaseSuspended || !equalTime(st.BlockedSince, t0) || !equalTime(st.RemoteBlockedSince, relinkedAt) {
		t.Fatalf("same interval after the relink = %+v", st)
	}

	// A recovery and a new block after the link is a new interval.
	f.fake.SetAccountStatus(accountB, remoteAllowed, time.Time{})
	f.clock.Advance(48 * time.Hour)
	next := f.clock.Now()
	f.fake.SetAccountStatus(accountB, remoteBlocked, next)
	f.poll(t)
	st = f.load(t, org1)
	if st.Phase != billing.PhaseBlocked || !equalTime(st.BlockedSince, next) || !equalTime(st.RemoteBlockedSince, next) {
		t.Fatalf("new interval after the relink = %+v, want the block start %v", st, next)
	}
}

// TestRemoteBlockStartIsForgottenWithTheLinkState checks that an ALLOWED
// status, an unlink and a link to another billing account clear the stored
// reported start, so it never classifies a status of a later link.
func TestRemoteBlockStartIsForgottenWithTheLinkState(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	f := newStatusFixture(t, t0)
	f.addOrg(t, org1)
	f.link(t, org1, accountA)
	f.fake.SetAccountStatus(accountA, remoteBlocked, t0)
	f.poll(t)
	if got := f.load(t, org1); !equalTime(got.RemoteBlockedSince, t0) {
		t.Fatalf("blocked = %+v", got)
	}

	f.fake.SetAccountStatus(accountA, remoteAllowed, time.Time{})
	f.poll(t)
	if got := f.load(t, org1); got.Phase != billing.PhaseAllowed || got.RemoteBlockedSince != nil || got.BlockedSince != nil {
		t.Fatalf("allowed = %+v", got)
	}

	f.fake.SetAccountStatus(accountA, remoteBlocked, t0.Add(time.Hour))
	f.poll(t)
	if got := f.load(t, org1); !equalTime(got.RemoteBlockedSince, t0.Add(time.Hour)) {
		t.Fatalf("blocked again = %+v", got)
	}
	f.removeLink(t, org1, billing.SourceUnlink)
	if got := f.load(t, org1); got.Linked() || got.RemoteBlockedSince != nil {
		t.Fatalf("unlinked = %+v", got)
	}
}
