// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/accounts-api/internal/email"
)

// expiryNoticeState returns the number of credit expiry notifications of a
// grant and whether the grant has an expiry notice time.
func (f *fixture) expiryNoticeState(grantID string) (notices int, marked bool) {
	f.t.Helper()
	if err := f.db.Pool.QueryRow(ctx(), `SELECT count(*) FROM billing_notifications WHERE dedup_key = $1`,
		"credit_expiry/"+grantID).Scan(&notices); err != nil {
		f.t.Fatal(err)
	}
	if err := f.db.Pool.QueryRow(ctx(), `SELECT expiry_notice_time IS NOT NULL FROM credit_grants WHERE credit_grant_id = $1`,
		grantID).Scan(&marked); err != nil {
		f.t.Fatal(err)
	}
	return notices, marked
}

// TestQueueExpiryNoticesSkipsGrantThatExpiresWhileWaitingForLocks checks that
// a notice job that selected a grant before its expiry and waits for the
// billing account lock queues no expiry notice when the grant
// expires during the wait, and does not mark the grant as noticed.
func TestQueueExpiryNoticesSkipsGrantThatExpiresWhileWaitingForLocks(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	grantID := f.grant(acct, LedgerSubscriptionCredit, 10*usd)
	expire := GrantExpireTime(f.clock.Now())
	f.clock.Set(expire.Add(-time.Hour))

	holderPID, release := f.holdAccountLock(acct)
	result := startWorker(t, ctx(), release, f.s.QueueExpiryNotices)
	f.waitForAccountLockWait(holderPID)
	f.clock.Set(expire.Add(time.Second))
	release()
	if err := <-result; err != nil {
		t.Fatal(err)
	}

	if notices, marked := f.expiryNoticeState(grantID); notices != 0 || marked {
		t.Fatalf("expired grant: %d notices, marked %v; want none", notices, marked)
	}
	// The expiry job still removes the credit and later runs queue nothing.
	if err := f.s.ExpireGrants(ctx()); err != nil {
		t.Fatal(err)
	}
	if err := f.s.QueueExpiryNotices(ctx()); err != nil {
		t.Fatal(err)
	}
	if f.remaining(grantID) != 0 {
		t.Fatalf("remaining %d after the expiry, want 0", f.remaining(grantID))
	}
	if notices, marked := f.expiryNoticeState(grantID); notices != 0 || marked {
		t.Fatalf("after the expiry: %d notices, marked %v; want none", notices, marked)
	}
}

// TestQueueExpiryNoticesQueuesOneNoticeForFutureExpiry is the control: a
// grant that still expires in the future after the lock wait gets exactly one
// notice, and a second run adds none.
func TestQueueExpiryNoticesQueuesOneNoticeForFutureExpiry(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	grantID := f.grant(acct, LedgerSubscriptionCredit, 10*usd)
	expire := GrantExpireTime(f.clock.Now())
	f.clock.Set(expire.Add(-time.Hour))

	holderPID, release := f.holdAccountLock(acct)
	result := startWorker(t, ctx(), release, f.s.QueueExpiryNotices)
	f.waitForAccountLockWait(holderPID)
	f.clock.Set(expire.Add(-time.Minute))
	release()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if notices, marked := f.expiryNoticeState(grantID); notices != 1 || !marked {
		t.Fatalf("after the lock-waiting run: got %d notices and marked=%v, want 1 notice and marked=true", notices, marked)
	}

	if err := f.s.QueueExpiryNotices(ctx()); err != nil {
		t.Fatal(err)
	}
	if notices, marked := f.expiryNoticeState(grantID); notices != 1 || !marked {
		t.Fatalf("after the second run: got %d notices and marked=%v, want 1 notice and marked=true", notices, marked)
	}
}

// TestExpireGrantsUsesPostLockTime checks the expiry cutoff and the stored
// organization status when the account lock delays an expiry pass.
func TestExpireGrantsUsesPostLockTime(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		offset         time.Duration
		secondGrantDue bool
	}{
		{name: "before second expiry", offset: -time.Second},
		{name: "at second expiry", secondGrantDue: true},
		{name: "after second expiry", offset: time.Second, secondGrantDue: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			f.activate(acct)
			firstExpiry := GrantExpireTime(f.clock.Now())
			first := f.grant(acct, LedgerSubscriptionCredit, 5*usd)
			f.clock.Advance(2 * time.Second)
			secondExpiry := GrantExpireTime(f.clock.Now())
			second := f.grant(acct, LedgerManualTopUp, 10*usd)
			org := f.link(acct, "Expiry lock wait")
			allowed := f.wantStatus(org, StatusAllowed, ReasonNone)

			// Only the first grant is due when the worker selects the account.
			f.clock.Set(firstExpiry.Add(time.Second))
			holderPID, release := f.holdAccountLock(acct)
			workerCtx, cancel := context.WithTimeout(ctx(), 30*time.Second)
			defer cancel()
			result := startWorker(t, workerCtx, release, f.s.ExpireGrants)
			f.waitForAccountLockWait(holderPID)
			postLockTime := secondExpiry.Add(tc.offset)
			f.clock.Set(postLockTime)
			release()
			if err := <-result; err != nil {
				t.Fatal(err)
			}

			wantBalance := int64(10 * usd)
			wantStatus, wantReason, wantSequence := StatusAllowed, ReasonNone, allowed.Sequence
			wantDebits := map[string]int64{first: -5 * usd}
			if tc.secondGrantDue {
				wantBalance = 0
				wantStatus, wantReason, wantSequence = StatusBlocked, ReasonNonPositiveBalance, allowed.Sequence+1
				wantDebits[second] = -10 * usd
			}

			// The helpers read stored rows without recomputing standing.
			for _, phase := range []string{"first pass", "replay"} {
				if phase == "replay" {
					if err := f.s.ExpireGrants(workerCtx); err != nil {
						t.Fatal(err)
					}
				}
				if a, b, balance := f.remaining(first), f.remaining(second), f.balance(acct); a != 0 || b != wantBalance || balance != wantBalance {
					t.Errorf("%s: remaining grants = (%d, %d), balance = %d; want (0, %d), balance %d", phase, a, b, balance, wantBalance, wantBalance)
				}
				debits := make(map[string]int64)
				expiryEntries := 0
				for _, e := range f.ledger(acct) {
					if e.Kind != LedgerExpiry {
						continue
					}
					expiryEntries++
					if e.CreditGrantID == nil || !e.CreateTime.Equal(postLockTime) {
						t.Errorf("%s: expiry entry = %+v, want grant ID and create time %v", phase, e, postLockTime)
					}
					if e.CreditGrantID != nil {
						debits[*e.CreditGrantID] += e.Amount
					}
				}
				if expiryEntries != len(wantDebits) || !maps.Equal(debits, wantDebits) {
					t.Errorf("%s: %d expiry entries with debits %v, want %d with %v", phase, expiryEntries, debits, len(wantDebits), wantDebits)
				}

				st := f.wantStatus(org, wantStatus, wantReason)
				if st.Sequence != wantSequence {
					t.Errorf("%s: status sequence = %d, want %d", phase, st.Sequence, wantSequence)
				}
				if tc.secondGrantDue && (st.BlockedSince == nil || !st.BlockedSince.Equal(postLockTime)) {
					t.Errorf("%s: blocked_since = %v, want %v", phase, st.BlockedSince, postLockTime)
				}
			}
		})
	}
}

// expiryNoticeAmount returns the amount in the queued expiry notification of a
// grant.
func (f *fixture) expiryNoticeAmount(grantID string) string {
	f.t.Helper()
	var amount string
	if err := f.db.Pool.QueryRow(ctx(), `SELECT details->>$2 FROM billing_notifications WHERE dedup_key = $1`,
		"credit_expiry/"+grantID, notifyDetailAmount).Scan(&amount); err != nil {
		f.t.Fatal(err)
	}
	return amount
}

// TestQueueExpiryNoticesKeepsConsumedGrantEligibleForRestoredCredit checks that
// a notice job that selected a grant and finds its credit consumed after the
// lock wait queues no notice and sets no marker. When a reversal then restores
// credit before the expiry, two later runs queue exactly one notice with the
// restored amount.
func TestQueueExpiryNoticesKeepsConsumedGrantEligibleForRestoredCredit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	grantID := f.grant(acct, LedgerSubscriptionCredit, 10*usd)
	expire := GrantExpireTime(f.clock.Now())
	f.clock.Set(expire.Add(-time.Hour))

	holderPID, release := f.holdAccountLock(acct)
	result := startWorker(t, ctx(), release, f.s.QueueExpiryNotices)
	f.waitForAccountLockWait(holderPID)
	// Usage consumes the credit after the job selected the grant. The grant
	// row is not locked yet, because the job waits for the account lock. The
	// balance changes after the job, because the holder locks the account row.
	if _, err := f.db.Pool.Exec(ctx(), `UPDATE credit_grants SET remaining_usd_micros = 0 WHERE credit_grant_id = $1`,
		grantID); err != nil {
		t.Fatal(err)
	}
	release()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Pool.Exec(ctx(), `UPDATE billing_accounts SET balance_usd_micros = 0 WHERE billing_account_id = $1`,
		acct); err != nil {
		t.Fatal(err)
	}
	if notices, marked := f.expiryNoticeState(grantID); notices != 0 || marked {
		t.Fatalf("consumed grant: %d notices, marked %v; want none", notices, marked)
	}

	// A reversal restores part of the credit before the expiry.
	f.clock.Set(expire.Add(-time.Minute))
	err := f.s.InObservedTx(ctx(), func(tx pgx.Tx, observations *TxObservations) error {
		a, err := lockAccount(ctx(), tx, acct)
		if err != nil {
			return err
		}
		_, err = f.s.restoreCredit(ctx(), tx, observations, a, grantID, "txn_restore", 4*usd, f.clock.Now())
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range []string{"first run", "second run"} {
		if err := f.s.QueueExpiryNotices(ctx()); err != nil {
			t.Fatal(err)
		}
		if notices, marked := f.expiryNoticeState(grantID); notices != 1 || !marked {
			t.Fatalf("%s: got %d notices and marked=%v, want 1 notice and marked=true", run, notices, marked)
		}
		if got, want := f.expiryNoticeAmount(grantID), fmt.Sprint(4*usd); got != want {
			t.Fatalf("%s: notice amount %s, want %s", run, got, want)
		}
	}
}

// expiryEmails returns the credit expiry emails sent so far. Other billing
// events of a test, such as a low balance, send their own emails.
func (f *fixture) expiryEmails() []email.Message {
	f.t.Helper()
	var msgs []email.Message
	for _, msg := range f.email.Messages() {
		if msg.Kind == email.Kind(NotifyCreditExpiry) {
			msgs = append(msgs, msg)
		}
	}
	return msgs
}

// restoreGrantCredit applies a chargeback reversal of amount to a grant.
func (f *fixture) restoreGrantCredit(acct, grantID string, amount int64) {
	f.t.Helper()
	err := f.s.InObservedTx(ctx(), func(tx pgx.Tx, observations *TxObservations) error {
		a, err := lockAccount(ctx(), tx, acct)
		if err != nil {
			return err
		}
		_, err = f.s.restoreCredit(ctx(), tx, observations, a, grantID, "txn_restore", amount, f.s.timestamp())
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

// abandonedExpiryNotice queues the notice of a grant with $10 of credit that
// expires in 6 days, lets usage spend spent of it and runs the worker, which
// abandons the notice.
func abandonedExpiryNotice(t *testing.T, spent int64) (f *fixture, acct, grant, id string, expire time.Time) {
	t.Helper()
	f = newFixture(t)
	acct = f.account()
	expire = f.clock.Now().Add(6 * 24 * time.Hour)
	grant, id = f.queueExpiryNotice(acct, 10*usd, expire)
	f.deduct(acct, spent)
	if err := f.s.DeliverNotifications(ctx()); err != nil {
		t.Fatal(err)
	}
	if st := f.noticeState(id); !st.Abandoned || st.Sent || len(st.Recipients) != 0 || len(f.expiryEmails()) != 0 {
		t.Fatalf("after the spend: state %+v, %d sends; want an abandoned notice with no delivery", st, len(f.expiryEmails()))
	}
	return f, acct, grant, id, expire
}

// TestCreditExpiryNoticeResumesAfterReversalRestoresCredit checks that a
// notice that the worker abandoned for a spent grant, before any recipient
// got it, reaches the owner and the admin after a reversal restores credit
// before the expiry. The grant keeps its expiry and the notice, its key and
// the Resend idempotency keys stay the same.
func TestCreditExpiryNoticeResumesAfterReversalRestoresCredit(t *testing.T) {
	t.Parallel()
	f, acct, grant, id, expire := abandonedExpiryNotice(t, 10*usd)
	f.clock.Advance(time.Hour)
	f.restoreGrantCredit(acct, grant, 4*usd)

	if st := f.noticeState(id); st.Abandoned || st.Sent || st.Attempts != 0 {
		t.Fatalf("after the reversal: state %+v, want a pending notice", st)
	}
	for range 2 {
		if err := f.s.QueueExpiryNotices(ctx()); err != nil {
			t.Fatal(err)
		}
		if err := f.s.DeliverNotifications(ctx()); err != nil {
			t.Fatal(err)
		}
	}
	first, second := f.resendRecipients(acct)
	st, msgs := f.noticeState(id), f.expiryEmails()
	if !st.Sent || st.Abandoned || !slices.Equal(st.Recipients, []string{first, second}) || len(msgs) != 2 {
		t.Fatalf("after delivery: state %+v, %d sends; want a sent notice for the owner and the admin", st, len(msgs))
	}
	for _, msg := range msgs {
		if !strings.Contains(msg.Text, "4,000 credits") || strings.HasPrefix(msg.To, "viewer-") {
			t.Fatalf("unexpected expiry email to %q: %s", msg.To, msg.Text)
		}
		wantKey := creditExpiryNotificationPrefix + grant + "/"
		if !strings.HasPrefix(msg.IdempotencyKey, wantKey) {
			t.Fatalf("idempotency key %q, want prefix %q", msg.IdempotencyKey, wantKey)
		}
	}
	var gotExpire time.Time
	if err := f.db.Pool.QueryRow(ctx(), `SELECT expire_time FROM credit_grants WHERE credit_grant_id = $1`, grant).Scan(&gotExpire); err != nil {
		t.Fatal(err)
	}
	if !gotExpire.Equal(expire) {
		t.Fatalf("grant expiry %v, want %v", gotExpire, expire)
	}
	if notices, marked := f.expiryNoticeState(grant); notices != 1 || !marked {
		t.Fatalf("got %d notices and marked=%v, want 1 notice and marked=true", notices, marked)
	}
}

// TestCreditExpiryNoticeStaysAbandonedWithoutUsableCredit checks that a
// reversal that only repays debt, or that comes after the grant expired,
// sends no reminder.
func TestCreditExpiryNoticeStaysAbandonedWithoutUsableCredit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		spent   int64
		restore int64
		after   time.Duration
	}{
		{name: "debt repayment only", spent: 15 * usd, restore: 4 * usd, after: time.Hour},
		{name: "after the expiry", spent: 10 * usd, restore: 4 * usd, after: 7 * 24 * time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, acct, grant, id, _ := abandonedExpiryNotice(t, tc.spent)
			f.clock.Advance(tc.after)
			f.restoreGrantCredit(acct, grant, tc.restore)
			if err := f.s.DeliverNotifications(ctx()); err != nil {
				t.Fatal(err)
			}
			if st := f.noticeState(id); !st.Abandoned || st.Sent || len(st.Recipients) != 0 || len(f.expiryEmails()) != 0 {
				t.Fatalf("state %+v, %d sends; want an abandoned notice and no email", st, len(f.expiryEmails()))
			}
		})
	}
}

// TestCreditExpiryNoticeDeliveredToSomeRecipientsIsNotResumed checks that a
// notice that already reached a recipient stays final after a reversal.
func TestCreditExpiryNoticeDeliveredToSomeRecipientsIsNotResumed(t *testing.T) {
	t.Parallel()
	f, acct, grant, id, _ := abandonedExpiryNotice(t, 10*usd)
	first, _ := f.resendRecipients(acct)
	f.execResendSQL(`INSERT INTO billing_notification_deliveries (notification_id, user_id, send_time) VALUES ($1, $2, $3)`,
		id, first, f.clock.Now())
	f.restoreGrantCredit(acct, grant, 4*usd)
	if err := f.s.DeliverNotifications(ctx()); err != nil {
		t.Fatal(err)
	}
	if st := f.noticeState(id); !st.Abandoned || st.Sent || !slices.Equal(st.Recipients, []string{first}) || len(f.expiryEmails()) != 0 {
		t.Fatalf("state %+v, %d sends; want an abandoned notice and no email", st, len(f.expiryEmails()))
	}
}

func TestCreditExpiryResumeSetsBothScheduleColumns(t *testing.T) {
	t.Parallel()
	f, acct, grant, id, _ := abandonedExpiryNotice(t, 10*usd)
	if _, err := f.db.Pool.Exec(ctx(), `UPDATE billing_notifications
		SET next_attempt_time = $2, expiry_next_attempt_time = NULL WHERE notification_id = $1`, id, f.clock.Now()); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Hour)
	f.restoreGrantCredit(acct, grant, 4*usd)
	var due bool
	if err := f.db.Pool.QueryRow(ctx(), `SELECT next_attempt_time = 'infinity'
		AND expiry_next_attempt_time = $2 AND abandon_time IS NULL
		FROM billing_notifications WHERE notification_id = $1`, id, f.clock.Now()).Scan(&due); err != nil {
		t.Fatal(err)
	}
	if !due || f.balance(acct) != 4*usd {
		t.Fatalf("resumed schedule due = %v, balance = %d", due, f.balance(acct))
	}
}
