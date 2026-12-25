// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// countNotices counts the queued notifications of the kind for the billing
// account.
func (f *fixture) countNotices(acct string, kind NotificationKind) int {
	f.t.Helper()
	return f.count(`SELECT count(*) FROM billing_notifications WHERE billing_account_id = $1 AND kind = $2`, acct, string(kind))
}

// noticeKeys returns the notification IDs and deduplication keys of the kind
// for the billing account, the shortest key (the earliest block period) first.
func (f *fixture) noticeKeys(acct string, kind NotificationKind) (ids, keys []string) {
	f.t.Helper()
	rows, err := f.db.Pool.Query(ctx(), `SELECT notification_id::text, dedup_key FROM billing_notifications
		WHERE billing_account_id = $1 AND kind = $2 ORDER BY length(dedup_key), dedup_key`, acct, string(kind))
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, key string
		if err := rows.Scan(&id, &key); err != nil {
			f.t.Fatal(err)
		}
		ids, keys = append(ids, id), append(keys, key)
	}
	if err := rows.Err(); err != nil {
		f.t.Fatal(err)
	}
	return ids, keys
}

// TestStatusNoticesDistinguishBlocksWithSameStart checks that two block
// periods of one link, separated by a genuine recovery, queue separate notices
// when the clock stays below the recorded decision time and both blocks start
// at that time, while a retry or a recompute of one block queues none.
func TestStatusNoticesDistinguishBlocksWithSameStart(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.credit(acct, 1000)
	org := f.link(acct, "Acme")
	f.wantStatus(org, StatusAllowed, ReasonNone)

	f.clock.Advance(time.Hour)
	blockedAt := f.s.timestamp()
	f.deduct(acct, 10*usd)
	first := f.wantStatus(org, StatusBlocked, ReasonNonPositiveBalance)
	if !first.BlockedSince.Equal(blockedAt) || first.LastAllowedSequence != 0 {
		t.Fatalf("first block = %+v, want blocked_since %v and no recovery", first, blockedAt)
	}
	for range 3 {
		if err := f.s.SyncAccount(ctx(), acct); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.countNotices(acct, NotifyOrganizationBlocked); n != 1 {
		t.Fatalf("blocked notices after retries of the first block = %d, want 1", n)
	}
	ids, keys := f.noticeKeys(acct, NotifyOrganizationBlocked)
	firstID, firstKey := ids[0], keys[0]
	// The first block period keeps the key without a recovery sequence, so a
	// notice that was queued before the sequence joined the key stays valid.
	if want := string(NotifyOrganizationBlocked) + "/" + first.LinkID + "/" + microsText(blockedAt); firstKey != want {
		t.Fatalf("first notice key = %q, want %q", firstKey, want)
	}

	// A genuine recovery at a clock sample below the recorded decision time.
	f.clock.Set(blockedAt.Add(-time.Hour))
	f.credit(acct, 2500)
	recovered := f.wantStatus(org, StatusAllowed, ReasonNone)

	// The clock stays below the recorded decision time, so the next block
	// starts at the same time as the first.
	f.deduct(acct, 25*usd)
	second := f.wantStatus(org, StatusBlocked, ReasonNonPositiveBalance)
	if !second.BlockedSince.Equal(blockedAt) {
		t.Fatalf("second block starts at %v, want the first block start %v", second.BlockedSince, blockedAt)
	}
	if second.LastAllowedSequence != recovered.Sequence {
		t.Fatalf("second block recovery sequence = %d, want %d", second.LastAllowedSequence, recovered.Sequence)
	}
	if n := f.countNotices(acct, NotifyOrganizationBlocked); n != 2 {
		t.Fatalf("blocked notices after the second block = %d, want 2", n)
	}
	// A recompute during the second block queues no third notice.
	for range 3 {
		if err := f.s.SyncAccount(ctx(), acct); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.countNotices(acct, NotifyOrganizationBlocked); n != 2 {
		t.Fatalf("blocked notices after recomputes of the second block = %d, want 2", n)
	}
	ids, keys = f.noticeKeys(acct, NotifyOrganizationBlocked)
	secondID, secondKey := ids[1], keys[1]
	if ids[0] != firstID || keys[0] != firstKey || secondKey != firstKey+"/"+strconv.FormatInt(recovered.Sequence, 10) {
		t.Fatalf("second notice %s %q does not extend the first %s %q", secondID, secondKey, firstID, firstKey)
	}

	// The worker suppresses the notice of the earlier block, which is no
	// longer current although the block start is the same, and sends the
	// notice of the current block.
	// Both notices became due at the recorded decision time.
	f.clock.Set(blockedAt.Add(time.Minute))
	logs := f.captureLogs()
	if err := f.s.DeliverNotifications(ctx()); err != nil {
		t.Fatal(err)
	}
	if st := f.noticeState(firstID); !st.Abandoned || st.Sent || len(st.Recipients) != 0 {
		t.Fatalf("first notice = %+v, want abandoned without a send", st)
	}
	if st := f.noticeState(secondID); st.Abandoned || !st.Sent || len(st.Recipients) != 2 {
		t.Fatalf("second notice = %+v, want sent to the owner and the admin", st)
	}
	if !strings.Contains(logs.String(), `"reason":"organization_block_not_current"`) {
		t.Fatalf("missing suppression log for the earlier block:\n%s", logs)
	}
	if got := f.orgEmails(); len(got) != 2 {
		t.Fatalf("organization emails = %v, want one blocked notice to the owner and the admin", got)
	}
}

// TestStatusSuspensionNoticeOfLaterBlockIsDelivered checks that the suspended
// notice of a block that follows a recovery carries the recovery sequence in
// its key, stays deduplicated and is sent by the worker. A recovery after a
// suspension raises the next block start above the earlier one, so only a
// block that was not suspended can share its start with a later block.
func TestStatusSuspensionNoticeOfLaterBlockIsDelivered(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.credit(acct, 1000)
	org := f.link(acct, "Acme")

	f.clock.Advance(time.Hour)
	blockedAt := f.s.timestamp()
	f.deduct(acct, 10*usd)
	f.wantStatus(org, StatusBlocked, ReasonNonPositiveBalance)
	f.clock.Set(blockedAt.Add(-time.Hour))
	f.credit(acct, 2500)
	recovered := f.wantStatus(org, StatusAllowed, ReasonNone)
	f.deduct(acct, 25*usd)
	second := f.wantStatus(org, StatusBlocked, ReasonNonPositiveBalance)
	if !second.BlockedSince.Equal(blockedAt) || second.LastAllowedSequence != recovered.Sequence {
		t.Fatalf("second block = %+v, want blocked_since %v and recovery sequence %d", second, blockedAt, recovered.Sequence)
	}

	f.clock.Set(blockedAt.Add(SuspendAfter))
	f.s.RunOnce(ctx())
	f.wantStatus(org, StatusSuspended, ReasonNonPositiveBalance)
	for range 3 {
		if err := f.s.SyncAccount(ctx(), acct); err != nil {
			t.Fatal(err)
		}
		f.s.RunOnce(ctx())
	}
	ids, keys := f.noticeKeys(acct, NotifyOrganizationSuspended)
	want := string(NotifyOrganizationSuspended) + "/" + second.LinkID + "/" + microsText(blockedAt) + "/" + strconv.FormatInt(recovered.Sequence, 10)
	if len(keys) != 1 || keys[0] != want {
		t.Fatalf("suspended notice keys = %v, want [%s]", keys, want)
	}
	if err := f.s.DeliverNotifications(ctx()); err != nil {
		t.Fatal(err)
	}
	if st := f.noticeState(ids[0]); st.Abandoned || !st.Sent || len(st.Recipients) != 2 {
		t.Fatalf("suspended notice = %+v, want sent to the owner and the admin", st)
	}
}

func microsText(t time.Time) string { return strconv.FormatInt(t.UnixMicro(), 10) }

func TestParseOrganizationNoticeKey(t *testing.T) {
	t.Parallel()
	const link = "0198a8f0-7b1c-7000-8000-000000000001"
	tests := []struct {
		name         string
		kind         NotificationKind
		key          string
		wantStart    int64
		wantRecovery int64
		wantOK       bool
	}{
		{"first block", NotifyOrganizationBlocked, "organization_blocked/" + link + "/1700000000000001", 1700000000000001, 0, true},
		{"later block", NotifyOrganizationBlocked, "organization_blocked/" + link + "/1700000000000001/42", 1700000000000001, 42, true},
		{"later suspension", NotifyOrganizationSuspended, "organization_suspended/" + link + "/5/7", 5, 7, true},
		{"wrong kind", NotifyOrganizationSuspended, "organization_blocked/" + link + "/5", 0, 0, false},
		{"zero recovery", NotifyOrganizationBlocked, "organization_blocked/" + link + "/5/0", 0, 0, false},
		{"leading zero recovery", NotifyOrganizationBlocked, "organization_blocked/" + link + "/5/07", 0, 0, false},
		{"negative recovery", NotifyOrganizationBlocked, "organization_blocked/" + link + "/5/-1", 0, 0, false},
		{"text recovery", NotifyOrganizationBlocked, "organization_blocked/" + link + "/5/x", 0, 0, false},
		{"extra segment", NotifyOrganizationBlocked, "organization_blocked/" + link + "/5/7/9", 0, 0, false},
		{"leading zero start", NotifyOrganizationBlocked, "organization_blocked/" + link + "/05", 0, 0, false},
		{"missing start", NotifyOrganizationBlocked, "organization_blocked/" + link, 0, 0, false},
		{"invalid link", NotifyOrganizationBlocked, "organization_blocked/link/5", 0, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gotLink, start, recovery, ok := parseOrganizationNoticeKey(tt.kind, tt.key)
			if ok != tt.wantOK || start != tt.wantStart || recovery != tt.wantRecovery || (ok && gotLink != link) {
				t.Fatalf("parseOrganizationNoticeKey(%q) = %q, %d, %d, %v", tt.key, gotLink, start, recovery, ok)
			}
			// Every valid key is the canonical output of organizationNoticeKey.
			if ok {
				if got := organizationNoticeKey(tt.kind, link, time.UnixMicro(start), recovery); got != tt.key {
					t.Fatalf("organizationNoticeKey = %q, want %q", got, tt.key)
				}
			}
		})
	}
}

// TestLegacyNoticeOfLaterBlockIsDelivered checks that a notice that an older
// version queued for a block after a recovery (its key has no recovery
// sequence) is still delivered while the block is current, including the
// recipients that earlier attempts did not reach, and that it is suppressed
// once the block is over.
func TestLegacyNoticeOfLaterBlockIsDelivered(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.credit(acct, 1000)
	org := f.link(acct, "Acme")

	f.clock.Advance(time.Hour)
	f.deduct(acct, 10*usd)
	f.wantStatus(org, StatusBlocked, ReasonNonPositiveBalance)
	f.credit(acct, 2500)
	recovered := f.wantStatus(org, StatusAllowed, ReasonNone)
	f.clock.Advance(time.Hour)
	f.deduct(acct, 25*usd)
	second := f.wantStatus(org, StatusBlocked, ReasonNonPositiveBalance)
	if second.LastAllowedSequence != recovered.Sequence || second.LastAllowedSequence == 0 {
		t.Fatalf("second block = %+v, want a recovery sequence %d", second, recovered.Sequence)
	}
	ids, keys := f.noticeKeys(acct, NotifyOrganizationBlocked)
	if len(ids) != 2 {
		t.Fatalf("blocked notices = %v, want one per block", keys)
	}
	// An older version queued the notice of the second block without the
	// recovery sequence. The first notice is of the ended block and stays out.
	legacyID := ids[1]
	legacyKey := string(NotifyOrganizationBlocked) + "/" + second.LinkID + "/" + microsText(*second.BlockedSince)
	if _, err := f.db.Pool.Exec(ctx(), `UPDATE billing_notifications SET dedup_key = $1 WHERE notification_id = $2`, legacyKey, legacyID); err != nil {
		t.Fatal(err)
	}

	f.clock.Advance(time.Minute)
	logs := f.captureLogs()
	if err := f.s.DeliverNotifications(ctx()); err != nil {
		t.Fatal(err)
	}
	if st := f.noticeState(ids[0]); !st.Abandoned || st.Sent {
		t.Fatalf("notice of the ended block = %+v, want abandoned without a send", st)
	}
	if st := f.noticeState(legacyID); st.Abandoned || !st.Sent || len(st.Recipients) != 2 {
		t.Fatalf("notice without a sequence = %+v, want sent to the owner and the admin", st)
	}
	if n := strings.Count(logs.String(), `"reason":"organization_block_not_current"`); n != 1 {
		t.Fatalf("%d suppressions, want only the ended block:\n%s", n, logs)
	}
}

// TestLegacyNoticeOfEndedBlockIsSuppressed checks that a notice without a
// recovery sequence whose block ended is not delivered. The same-start case is
// covered by TestStatusNoticesDistinguishBlocksWithSameStart.
func TestLegacyNoticeOfEndedBlockIsSuppressed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.credit(acct, 1000)
	org := f.link(acct, "Acme")

	f.clock.Advance(time.Hour)
	f.deduct(acct, 10*usd)
	f.wantStatus(org, StatusBlocked, ReasonNonPositiveBalance)
	f.credit(acct, 2500)
	f.wantStatus(org, StatusAllowed, ReasonNone)
	f.clock.Advance(time.Hour)
	f.deduct(acct, 25*usd)
	second := f.wantStatus(org, StatusBlocked, ReasonNonPositiveBalance)
	ids, _ := f.noticeKeys(acct, NotifyOrganizationBlocked)
	legacyKey := string(NotifyOrganizationBlocked) + "/" + second.LinkID + "/" + microsText(*second.BlockedSince)
	if _, err := f.db.Pool.Exec(ctx(), `UPDATE billing_notifications SET dedup_key = $1 WHERE notification_id = $2`, legacyKey, ids[1]); err != nil {
		t.Fatal(err)
	}
	// The link recovers again before the worker runs: the block of the notice
	// is over.
	f.credit(acct, 2500)
	f.wantStatus(org, StatusAllowed, ReasonNone)

	if err := f.s.DeliverNotifications(ctx()); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if st := f.noticeState(id); !st.Abandoned || st.Sent {
			t.Fatalf("notice %s = %+v, want abandoned without a send", id, st)
		}
	}
}
