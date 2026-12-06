// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/accounts-api/internal/directory"
	"github.com/delinoio/mono/servers/accounts-api/internal/email"
)

// hookSender runs before delegates to the fake and lets a test stop, fail or
// observe a send.
type hookSender struct {
	next   email.Sender
	before func(ctx context.Context, msg email.Message) error
}

func (h *hookSender) Send(ctx context.Context, msg email.Message) error {
	if h.before != nil {
		if err := h.before(ctx, msg); err != nil {
			return err
		}
	}
	return h.next.Send(ctx, msg)
}

// queueNotice queues a $5 credit expiry notice and returns its ID and key.
func (f *fixture) queueNotice(acct string) (id, key string) {
	f.t.Helper()
	grantID, id := f.queueExpiryNotice(acct, 5*usd, f.clock.Now().Add(24*time.Hour))
	return id, creditExpiryNotificationPrefix + grantID
}

func (f *fixture) queueExpiryNotice(acct string, amount int64, expiry time.Time) (grantID, noticeID string) {
	f.t.Helper()
	grantID = f.grant(acct, LedgerSubscriptionCredit, amount)
	if _, err := f.db.Pool.Exec(ctx(), `UPDATE credit_grants SET expire_time = $2 WHERE credit_grant_id = $1`, grantID, expiry); err != nil {
		f.t.Fatal(err)
	}
	if err := f.s.QueueExpiryNotices(ctx()); err != nil {
		f.t.Fatal(err)
	}
	if err := f.db.Pool.QueryRow(ctx(), `SELECT notification_id::text FROM billing_notifications WHERE dedup_key = $1`,
		creditExpiryNotificationPrefix+grantID).Scan(&noticeID); err != nil {
		f.t.Fatal(err)
	}
	return grantID, noticeID
}

type noticeState struct {
	Attempts          int
	Sent              bool
	Abandoned         bool
	Next              time.Time
	Recipients        []string
	ResumeAfterUserID *string
}

func (f *fixture) noticeState(id string) noticeState {
	f.t.Helper()
	var st noticeState
	if err := f.db.Pool.QueryRow(ctx(), `SELECT attempts, send_time IS NOT NULL, abandon_time IS NOT NULL,
		COALESCE(expiry_next_attempt_time, next_attempt_time), resume_after_user_id
		FROM billing_notifications WHERE notification_id = $1`, id).Scan(&st.Attempts, &st.Sent, &st.Abandoned, &st.Next, &st.ResumeAfterUserID); err != nil {
		f.t.Fatal(err)
	}
	rows, err := f.db.Pool.Query(ctx(), `SELECT user_id FROM billing_notification_deliveries WHERE notification_id = $1 ORDER BY user_id`, id)
	if err != nil {
		f.t.Fatal(err)
	}
	if st.Recipients, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		f.t.Fatal(err)
	}
	return st
}

func TestNotificationRechecksEligibilityAfterProfileLookup(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"demotion", "removal", "account deletion"} {
		t.Run(change, func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			admin, owner := f.resendRecipients(acct)
			id, key := f.queueNotice(acct)
			const target, noEmail = "middle-admin", "no-email-admin"
			f.execResendSQL(`INSERT INTO billing_account_members (billing_account_id, user_id, role, create_time)
				VALUES ($1, $2, 'admin', $4), ($1, $3, 'admin', $4)`, acct, target, noEmail, f.clock.Now())
			if change != "removal" {
				f.dir.Set(target, directory.User{PrimaryEmail: target + "@example.com"})
			}
			f.dir.Set(noEmail, directory.User{})

			lookupStarted, releaseLookup := make(chan struct{}), make(chan struct{})
			f.s.directory = notificationDirectoryFunc(func(ctx context.Context, userID string) (directory.User, error) {
				if userID == target {
					close(lookupStarted)
					select {
					case <-releaseLookup:
					case <-ctx.Done():
						return directory.User{}, ctx.Err()
					}
				}
				return f.dir.User(ctx, userID)
			})
			passCtx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			result, stopped := make(chan error, 1), make(chan struct{})
			go func() {
				defer close(stopped)
				result <- f.s.DeliverNotifications(passCtx)
			}()
			defer func() {
				cancel()
				<-stopped
			}()
			select {
			case <-lookupStarted:
			case err := <-result:
				t.Fatalf("worker stopped before the target lookup: %v", err)
			case <-passCtx.Done():
				t.Fatal("worker did not reach the target lookup")
			}
			if st := f.noticeState(id); !slices.Equal(st.Recipients, []string{admin}) {
				t.Fatalf("receipts before the change = %v, want [%s]", st.Recipients, admin)
			}
			switch change {
			case "demotion":
				f.execResendSQL(`UPDATE billing_account_members SET role = 'viewer' WHERE billing_account_id = $1 AND user_id = $2`, acct, target)
			case "removal":
				f.execResendSQL(`DELETE FROM billing_account_members WHERE billing_account_id = $1 AND user_id = $2`, acct, target)
			case "account deletion":
				f.tx(func(tx pgx.Tx) error {
					if _, err := tx.Exec(passCtx, `UPDATE billing_accounts SET delete_time = $2 WHERE billing_account_id = $1`, acct, f.clock.Now()); err != nil {
						return err
					}
					_, err := tx.Exec(passCtx, `DELETE FROM billing_account_members WHERE billing_account_id = $1`, acct)
					return err
				})
			}
			close(releaseLookup)
			if err := <-result; err != nil {
				t.Fatal(err)
			}

			st, msgs := f.noticeState(id), f.email.Messages()
			if change == "account deletion" {
				if !st.Abandoned || st.Sent || st.Attempts != 0 ||
					!slices.Equal(st.Recipients, []string{admin}) || len(msgs) != 1 {
					t.Fatalf("state after deletion = %+v, sends = %d", st, len(msgs))
				}
				return
			}
			if !st.Sent || st.Abandoned || st.Attempts != 1 || !slices.Equal(st.Recipients, []string{admin, noEmail, owner}) {
				t.Fatalf("state after %s = %+v", change, st)
			}
			if len(msgs) != 2 || msgs[0].IdempotencyKey != key+"/"+admin || msgs[1].IdempotencyKey != key+"/"+owner {
				t.Fatalf("expected sends to the current admin and owner with their original keys, got %v", msgs)
			}
		})
	}
}

func TestNotificationEligibilityReadFailure(t *testing.T) {
	t.Parallel()
	for _, canceled := range []bool{false, true} {
		t.Run(fmt.Sprintf("canceled=%t", canceled), func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			admin, owner := f.resendRecipients(acct)
			const key = "low_balance/test"
			f.observedTx(func(tx pgx.Tx, observations *TxObservations) error {
				return f.s.enqueue(t.Context(), tx, observations, acct, NotifyLowBalance, key, nil, f.clock.Now())
			})
			var id string
			if err := f.db.Pool.QueryRow(t.Context(), `SELECT notification_id::text FROM billing_notifications WHERE dedup_key = $1`, key).Scan(&id); err != nil {
				t.Fatal(err)
			}
			const target = "middle-admin"
			f.execResendSQL(`INSERT INTO billing_account_members (billing_account_id, user_id, role, create_time)
				VALUES ($1, $2, 'admin', $3)`, acct, target, f.clock.Now())
			f.dir.Set(target, directory.User{PrimaryEmail: target + "@example.com"})
			passCtx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f.s.directory = notificationDirectoryFunc(func(ctx context.Context, userID string) (directory.User, error) {
				// The pass has collected candidates. Hide the membership table
				// for the target's final read and restore it for the next recipient.
				switch {
				case userID == target && canceled:
					cancel()
				case userID == target:
					f.execResendSQL(`ALTER TABLE billing_account_members RENAME TO hidden_members`)
				case userID == owner:
					f.execResendSQL(`ALTER TABLE hidden_members RENAME TO billing_account_members`)
				}
				return f.dir.User(ctx, userID)
			})

			err := f.s.DeliverNotifications(passCtx)
			var wantErr error
			wantAttempts, wait, wantReceipts := 1, time.Minute, []string{admin, owner}
			if canceled {
				wantErr, wantAttempts, wait, wantReceipts = context.Canceled, 0, notificationDeferDelay, []string{admin}
			}
			if !errors.Is(err, wantErr) {
				t.Fatalf("delivery error = %v, want %v", err, wantErr)
			}
			st, msgs := f.noticeState(id), f.email.Messages()
			if st.Sent || st.Abandoned || st.Attempts != wantAttempts || !st.Next.Equal(f.clock.Now().Add(wait)) ||
				!slices.Equal(st.Recipients, wantReceipts) || len(msgs) != len(wantReceipts) {
				t.Fatalf("state after interrupted read = %+v, sends = %d", st, len(msgs))
			}

			f.s.directory = f.dir
			f.clock.Advance(wait)
			if err := f.s.DeliverNotifications(t.Context()); err != nil {
				t.Fatal(err)
			}
			st, msgs = f.noticeState(id), f.email.Messages()
			if !st.Sent || st.Abandoned || st.Attempts != wantAttempts+1 || !slices.Equal(st.Recipients, []string{admin, target, owner}) ||
				len(msgs) != 3 || msgs[len(wantReceipts)].IdempotencyKey != key+"/"+target {
				t.Fatalf("expected retry to preserve receipts and keys, got state %+v, sends = %v", st, msgs)
			}
		})
	}
}

// manualDeadlineContext expires when the test closes done.
type manualDeadlineContext struct {
	context.Context
	done chan struct{}
}

func (c *manualDeadlineContext) Done() <-chan struct{} { return c.done }

func (c *manualDeadlineContext) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// An expired pass deadline keeps the recipient that already received the
// email, defers the notification without counting an attempt, lets a newer
// due notification run first and resumes with the unfinished recipient only.
func TestNotificationDeadlineKeepsDeliveryProgress(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	interrupted, key := f.queueNotice(acct)
	_, second := f.resendRecipients(acct)

	passCtx := &manualDeadlineContext{Context: ctx(), done: make(chan struct{})}
	sends := 0
	f.s.email = &hookSender{next: f.email, before: func(ctx context.Context, _ email.Message) error {
		sends++
		if sends == 2 {
			first := f.email.Messages()
			st := f.noticeState(interrupted)
			if len(first) != 1 || len(st.Recipients) != 1 || first[0].To != st.Recipients[0]+"@example.com" {
				t.Fatalf("expected the first email and its receipt before the second send, got %d emails and receipts %v", len(first), st.Recipients)
			}
			close(passCtx.done)
			return ctx.Err()
		}
		return nil
	}}
	if err := f.s.DeliverNotifications(passCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("delivery error: %v, want %v", err, context.DeadlineExceeded)
	}
	if sends != 2 {
		t.Fatalf("send hook calls: %d, want 2", sends)
	}
	first := f.email.Messages()
	if len(first) != 1 {
		t.Fatalf("emails before the deadline: %d, want 1", len(first))
	}
	st := f.noticeState(interrupted)
	if st.Sent || st.Abandoned || st.Attempts != 0 || len(st.Recipients) != 1 ||
		st.ResumeAfterUserID == nil || *st.ResumeAfterUserID != second {
		t.Fatalf("state after the deadline: %+v, want resume ID %q", st, second)
	}
	if want := f.clock.Now().Add(notificationDeferDelay); !st.Next.Equal(want) {
		t.Fatalf("next attempt %v, want %v", st.Next, want)
	}

	// A notification that is due now runs before the deferred one.
	f.s.email = f.email
	other := f.account()
	newer, _ := f.queueNotice(other)
	if err := f.s.DeliverNotifications(ctx()); err != nil {
		t.Fatal(err)
	}
	if st := f.noticeState(newer); !st.Sent || len(st.Recipients) != 2 {
		t.Fatalf("newer notification: %+v", st)
	}
	if st := f.noticeState(interrupted); st.Sent || len(st.Recipients) != 1 {
		t.Fatalf("deferred notification ran early: %+v", st)
	}
	if got := len(f.email.Messages()); got != 3 {
		t.Fatalf("emails: %d, want 3", got)
	}

	// After the delay, only the unfinished recipient gets the email, with the
	// original idempotency key.
	f.clock.Advance(notificationDeferDelay)
	if err := f.s.DeliverNotifications(ctx()); err != nil {
		t.Fatal(err)
	}
	st = f.noticeState(interrupted)
	if !st.Sent || st.Attempts != 1 || len(st.Recipients) != 2 {
		t.Fatalf("state after the resume: %+v", st)
	}
	msgs := f.email.Messages()
	if len(msgs) != 4 {
		t.Fatalf("emails: %d, want 4", len(msgs))
	}
	got := msgs[3]
	if got.To == first[0].To {
		t.Fatalf("the first recipient received the email twice: %s", got.To)
	}
	var userID string
	for _, id := range st.Recipients {
		if got.To == id+"@example.com" {
			userID = id
		}
	}
	if userID == "" || got.IdempotencyKey != key+"/"+userID {
		t.Fatalf("resumed message %+v", got)
	}
}

func TestNotificationDeadlineResumesAfterLastStartedRecipient(t *testing.T) {
	t.Parallel()
	for _, boundary := range []string{"pending", "removed", "recorded"} {
		t.Run(boundary, func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			key := "low_balance/test"
			now := f.clock.Now()
			f.observedTx(func(tx pgx.Tx, observations *TxObservations) error {
				if _, err := tx.Exec(t.Context(), `DELETE FROM billing_account_members WHERE billing_account_id = $1`, acct); err != nil {
					return err
				}
				if _, err := tx.Exec(t.Context(), `INSERT INTO billing_account_members (billing_account_id, user_id, role, create_time)
					VALUES ($1, 'a', 'owner', $2), ($1, 'b', 'admin', $2), ($1, 'c', 'admin', $2),
						($1, 'd', 'admin', $2), ($1, 'viewer', 'viewer', $2)`, acct, now); err != nil {
					return err
				}
				return f.s.enqueue(t.Context(), tx, observations, acct, NotifyLowBalance, key, nil, now)
			})
			var id string
			if err := f.db.Pool.QueryRow(t.Context(), `SELECT notification_id::text FROM billing_notifications WHERE dedup_key = $1`, key).Scan(&id); err != nil {
				t.Fatal(err)
			}
			if st := f.noticeState(id); st.ResumeAfterUserID != nil {
				t.Fatalf("new notice has a resume ID: %q", *st.ResumeAfterUserID)
			}

			var lookedUp []string
			// The delivery deadline fires when the lookup of c is reached, not
			// after a fixed wall-clock time: under CI load a short real budget
			// could end before an earlier recipient was looked up.
			defaultDeliveryContext := f.s.notificationDeliveryContext
			var expireDelivery func()
			f.s.notificationDeliveryContext = func(parent context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
				ctx := &manualDeadlineContext{Context: parent, done: make(chan struct{})}
				expireDelivery = sync.OnceFunc(func() { close(ctx.done) })
				return ctx, expireDelivery
			}
			f.s.directory = notificationDirectoryFunc(func(ctx context.Context, userID string) (directory.User, error) {
				lookedUp = append(lookedUp, userID)
				if userID == "c" {
					expireDelivery()
					<-ctx.Done()
				}
				return directory.User{}, context.DeadlineExceeded
			})
			if err := f.s.deliverWorkerNotifications(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("delivery deadline: %v", err)
			}
			// The later controls keep the ordinary context so parent
			// cancellation still reaches the lookup.
			f.s.notificationDeliveryContext = defaultDeliveryContext
			if !slices.Equal(lookedUp, []string{"a", "b", "c"}) {
				t.Fatalf("first pass looked up %v", lookedUp)
			}
			checkDeferred := func() {
				t.Helper()
				st := f.noticeState(id)
				if st.Sent || st.Abandoned || st.Attempts != 0 || len(st.Recipients) != 0 ||
					!st.Next.Equal(f.clock.Now().Add(notificationDeferDelay)) ||
					st.ResumeAfterUserID == nil || *st.ResumeAfterUserID != "c" {
					t.Fatalf("deferred notice = %+v, want resume ID c, one minute delay, no attempts or receipts", st)
				}
			}
			checkDeferred()

			// A claim that runs out of time before any lookup keeps the saved ID.
			f.clock.Advance(notificationDeferDelay)
			n, ok, err := f.s.claimNotification(t.Context())
			if err != nil || !ok {
				t.Fatalf("claim: %v %v", ok, err)
			}
			expired, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
			defer cancel()
			if err := f.s.deliver(expired, n); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("already expired pass: %v", err)
			}
			checkDeferred()

			// Parent shutdown during d's lookup keeps c as the starting boundary.
			f.clock.Advance(notificationDeferDelay)
			parent, stop := context.WithCancel(t.Context())
			defer stop()
			lookedUp = nil
			f.s.directory = notificationDirectoryFunc(func(ctx context.Context, userID string) (directory.User, error) {
				lookedUp = append(lookedUp, userID)
				stop()
				return directory.User{}, ctx.Err()
			})
			if err := f.s.deliverWorkerNotifications(parent); !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled delivery: %v", err)
			}
			if !slices.Equal(lookedUp, []string{"d"}) {
				t.Fatalf("canceled pass looked up %v", lookedUp)
			}
			checkDeferred()

			wantOrder := []string{"d", "a", "b", "c"}
			switch boundary {
			case "removed":
				wantOrder = wantOrder[:3]
				if _, err := f.db.Pool.Exec(t.Context(), `DELETE FROM billing_account_members
					WHERE billing_account_id = $1 AND user_id = 'c'`, acct); err != nil {
					t.Fatal(err)
				}
			case "recorded":
				wantOrder = wantOrder[:3]
				if _, err := f.db.Pool.Exec(t.Context(), `INSERT INTO billing_notification_deliveries (notification_id, user_id, send_time)
					VALUES ($1, 'c', $2)`, id, f.clock.Now()); err != nil {
					t.Fatal(err)
				}
			}

			f.clock.Advance(notificationDeferDelay)
			worker := newFixtureOn(t, f.db)
			worker.clock.Set(f.clock.Now())
			lookedUp = nil
			worker.s.directory = notificationDirectoryFunc(func(_ context.Context, userID string) (directory.User, error) {
				lookedUp = append(lookedUp, userID)
				if userID == "d" {
					return directory.User{PrimaryEmail: "d@example.com"}, nil
				}
				return directory.User{}, errSendTest
			})
			if err := worker.s.deliverWorkerNotifications(t.Context()); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(lookedUp, wantOrder) {
				t.Fatalf("resumed pass looked up %v, want %v", lookedUp, wantOrder)
			}
			if msgs := worker.email.Messages(); len(msgs) != 1 || msgs[0].To != "d@example.com" || msgs[0].IdempotencyKey != key+"/d" {
				t.Fatalf("resumed pass sent %v, want one email to d with the original key", msgs)
			}
			wantRecipients := []string{"d"}
			if boundary == "recorded" {
				wantRecipients = []string{"c", "d"}
			}
			st := worker.noticeState(id)
			if st.Attempts != 1 || st.Sent || st.Abandoned || st.ResumeAfterUserID != nil ||
				!st.Next.Equal(worker.clock.Now().Add(time.Minute)) || !slices.Equal(st.Recipients, wantRecipients) {
				t.Fatalf("ordinary failure after resuming: %+v, want one attempt, one minute backoff, cleared resume ID and receipts %v", st, wantRecipients)
			}

			worker.clock.Advance(time.Minute)
			lookedUp = nil
			worker.s.directory = notificationDirectoryFunc(func(_ context.Context, userID string) (directory.User, error) {
				lookedUp = append(lookedUp, userID)
				return directory.User{PrimaryEmail: userID + "@example.com"}, nil
			})
			if err := worker.s.deliverWorkerNotifications(t.Context()); err != nil {
				t.Fatal(err)
			}
			st = worker.noticeState(id)
			if !slices.Equal(lookedUp, wantOrder[1:]) || !st.Sent || st.Attempts != 2 || len(st.Recipients) != len(wantOrder)+len(wantRecipients)-1 {
				t.Fatalf("completed retry looked up %v and saved %+v", lookedUp, st)
			}
		})
	}
}

// A pass that ends after the claim and before the first send defers the
// notification, too.
func TestNotificationCanceledPassDefers(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	id, _ := f.queueNotice(acct)
	n, ok, err := f.s.claimNotification(ctx())
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	passCtx, cancel := context.WithCancel(ctx())
	cancel()
	if err := f.s.deliver(passCtx, n); err == nil {
		t.Fatal("a canceled pass reported no error")
	}
	if got := len(f.email.Messages()); got != 0 {
		t.Fatalf("a canceled pass sent %d emails", got)
	}
	st := f.noticeState(id)
	if st.Attempts != 0 || st.Sent || len(st.Recipients) != 0 || !st.Next.Equal(f.clock.Now().Add(notificationDeferDelay)) {
		t.Fatalf("state: %+v", st)
	}
}

func TestNotificationFinalDeliverySettlement(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		failFirst     bool
		cancelPass    bool
		wantErr       error
		wantAbandoned bool
	}{
		{name: "canceled with a failure", failFirst: true, cancelPass: true, wantErr: context.Canceled},
		{name: "expired with a failure", failFirst: true, wantErr: context.DeadlineExceeded},
		{name: "live with a failure", failFirst: true, wantAbandoned: true},
		{name: "canceled after all sends succeeded", cancelPass: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			id, key := f.queueNotice(acct)
			first := fmt.Sprintf("admin-%d", f.lastAccountSeq)
			last := fmt.Sprintf("owner-%d", f.lastAccountSeq)
			if _, err := f.db.Pool.Exec(t.Context(), `UPDATE billing_notifications SET attempts = 9 WHERE notification_id = $1`, id); err != nil {
				t.Fatal(err)
			}
			if tc.failFirst {
				f.email.SetErrFor(first+"@example.com", errSendTest)
			}
			var attemptedKeys []string
			f.s.email = &hookSender{next: f.email, before: func(_ context.Context, msg email.Message) error {
				attemptedKeys = append(attemptedKeys, msg.IdempotencyKey)
				return nil
			}}

			passErr := f.deliverWithFinalReceiptBlocked(last+"@example.com", tc.cancelPass, tc.wantErr == context.DeadlineExceeded)
			st := f.noticeState(id)
			t.Logf("blocked final receipt settled with pass error %v and notice state %+v", passErr, st)
			if !errors.Is(passErr, tc.wantErr) {
				t.Fatalf("pass error: %v, want %v", passErr, tc.wantErr)
			}
			if !slices.Equal(attemptedKeys, []string{key + "/" + first, key + "/" + last}) {
				t.Fatalf("pass attempted keys %v, want one send attempt per recipient in order", attemptedKeys)
			}
			if tc.wantErr == nil {
				wantRecipients := []string{last}
				if !tc.failFirst {
					wantRecipients = []string{first, last}
				}
				if st.Attempts != 10 || st.Sent == tc.failFirst || st.Abandoned != tc.wantAbandoned || !slices.Equal(st.Recipients, wantRecipients) {
					t.Fatalf("finalized pass: %+v, want attempt ten and receipts %v", st, wantRecipients)
				}
				return
			}

			if st.Attempts != 9 || st.Sent || st.Abandoned || !slices.Equal(st.Recipients, []string{last}) {
				t.Fatalf("deferred pass: %+v, want nine attempts and only the last receipt", st)
			}
			if want := f.clock.Now().Add(time.Minute); !st.Next.Equal(want) {
				t.Fatalf("effective due time: %v, want %v", st.Next, want)
			}

			f.email.SetErrFor(first+"@example.com", nil)
			attemptedKeys = nil
			if err := f.s.DeliverNotifications(t.Context()); err != nil || len(attemptedKeys) != 0 {
				t.Fatalf("pass before the deferred time: %v, attempted keys %v", err, attemptedKeys)
			}
			f.clock.Advance(time.Minute)
			if err := f.s.DeliverNotifications(t.Context()); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(attemptedKeys, []string{key + "/" + first}) {
				t.Fatalf("retry attempted keys %v, want only the original key for the first recipient", attemptedKeys)
			}
			if st := f.noticeState(id); !st.Sent || st.Abandoned || st.Attempts != 10 || !slices.Equal(st.Recipients, []string{first, last}) {
				t.Fatalf("completed retry: %+v, want attempt ten and both receipts", st)
			}
		})
	}
}

func (f *fixture) deliverWithFinalReceiptBlocked(lastAddress string, cancelPass, expirePass bool) error {
	t := f.t
	t.Helper()
	waitCtx, stopWaiting := context.WithTimeout(t.Context(), 8*time.Second)
	defer stopWaiting()
	n, ok, err := f.s.claimNotification(waitCtx)
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	// Hold the lock on a dedicated connection. With a single-connection pool
	// (pool_max_conns=1) a pooled holder would starve the delivery worker's
	// own queries, so the pass would never reach the final send.
	conn, err := pgx.ConnectConfig(waitCtx, f.db.Pool.Config().ConnConfig)
	if err != nil {
		t.Fatalf("connect PostgreSQL receipt lock holder: %v", err)
	}
	defer func() {
		// The test may have exhausted waitCtx, so close with a fresh bound.
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := conn.Close(closeCtx); err != nil {
			t.Errorf("close PostgreSQL receipt lock holder: %v", err)
		}
	}()
	tx, err := conn.Begin(waitCtx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		// Runs before the connection closes. After a successful commit the
		// rollback only reports pgx.ErrTxClosed.
		rollbackCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := tx.Rollback(rollbackCtx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			t.Errorf("roll back PostgreSQL receipt lock holder: %v", err)
		}
	}()

	// Take a SHARE lock just before the last send succeeds. It permits reads
	// and blocks the INSERT that records this delivery.
	lockErr := make(chan error, 1)
	f.email.SetOnSend(func(msg email.Message) {
		if msg.To == lastAddress {
			_, err := tx.Exec(waitCtx, `LOCK TABLE billing_notification_deliveries IN SHARE MODE`)
			lockErr <- err
		}
	})
	defer f.email.SetOnSend(nil)
	// An expiring pass uses a deadline that the test triggers itself, so a slow
	// observation of the blocked receipt cannot end the pass early.
	var passCtx context.Context
	var expire func()
	var cancel context.CancelFunc
	if expirePass {
		manual := &manualDeadlineContext{Context: t.Context(), done: make(chan struct{})}
		passCtx, expire, cancel = manual, func() { close(manual.done) }, func() {}
	} else {
		passCtx, cancel = context.WithCancel(t.Context())
	}
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- f.s.deliver(passCtx, n) }()
	select {
	case err := <-lockErr:
		if err != nil {
			t.Fatal(err)
		}
	case err := <-done:
		t.Fatalf("pass finished before the final send: %v", err)
	case <-waitCtx.Done():
		t.Fatal("final send did not start")
	}
	f.waitForFinalReceiptLock(waitCtx, done)
	if passCtx.Err() != nil {
		t.Fatalf("pass ended before observing the blocked receipt: %v", passCtx.Err())
	}
	if cancelPass {
		cancel()
	}
	if expirePass {
		expire()
		if !errors.Is(passCtx.Err(), context.DeadlineExceeded) {
			t.Fatalf("pass error after the deadline: %v, want %v", passCtx.Err(), context.DeadlineExceeded)
		}
	}
	if err := tx.Commit(waitCtx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		return err
	case <-waitCtx.Done():
		t.Fatal("pass did not finish after releasing the receipt lock")
		return nil
	}
}

func (f *fixture) waitForFinalReceiptLock(ctx context.Context, done <-chan error) {
	t := f.t
	t.Helper()
	// The lock holder and the blocked INSERT can occupy every pooled
	// connection, so observe through a dedicated connection.
	conn, err := pgx.ConnectConfig(ctx, f.db.Pool.Config().ConnConfig)
	if err != nil {
		t.Fatalf("connect PostgreSQL receipt lock observer: %v", err)
	}
	defer func() {
		// The observation may have exhausted ctx.
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := conn.Close(closeCtx); err != nil {
			t.Errorf("close PostgreSQL receipt lock observer: %v", err)
		}
	}()
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for {
		var blocked bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_locks
			WHERE relation = 'billing_notification_deliveries'::regclass
				AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
				AND mode = 'RowExclusiveLock' AND NOT granted)`).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			return
		}
		select {
		case err := <-done:
			t.Fatalf("pass finished before the final receipt waited: %v", err)
		case <-ctx.Done():
			t.Fatal("final receipt did not wait on the lock")
		case <-poll.C:
		}
	}
}

// Two workers never process one notification at the same time: while the
// first worker is in a send, the second finds nothing due.
func TestNotificationConcurrentWorkersSkipLeased(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	id, _ := f.queueNotice(acct)

	workersCtx, cancelWorkers := context.WithTimeout(t.Context(), 15*time.Second)
	type secondWorkerKey struct{}
	secondCtx := context.WithValue(workersCtx, secondWorkerKey{}, true)
	entered := make(chan struct{})
	release := make(chan struct{})
	releaseFirst := sync.OnceFunc(func() { close(release) })
	unexpectedSend := make(chan error, 1)
	var mu sync.Mutex
	firstSendStarted := false
	inFlight, maxInFlight := 0, 0
	f.s.email = &hookSender{next: f.email, before: func(ctx context.Context, _ email.Message) error {
		secondWorker := ctx.Value(secondWorkerKey{}) == true
		mu.Lock()
		inFlight++
		maxInFlight = max(maxInFlight, inFlight)
		firstSend := !secondWorker && !firstSendStarted
		if firstSend {
			firstSendStarted = true
		}
		mu.Unlock()
		defer func() {
			mu.Lock()
			inFlight--
			mu.Unlock()
		}()
		if secondWorker {
			err := fmt.Errorf("second worker reached the sender while the first worker was held")
			select {
			case unexpectedSend <- err:
			default:
			}
			return err
		}
		if firstSend {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return ctx.Err()
	}}

	var firstResult, secondResult <-chan error
	t.Cleanup(func() {
		cancelWorkers()
		releaseFirst()
		// Notification settlement can continue after worker cancellation.
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		join := func(name string, result <-chan error) {
			if result == nil {
				return
			}
			select {
			case <-result:
			case <-cleanupCtx.Done():
				t.Errorf("timed out waiting for the %s worker to exit during cleanup", name)
			}
		}
		join("first", firstResult)
		join("second", secondResult)
	})
	startWorker := func(ctx context.Context) <-chan error {
		result := make(chan error, 1)
		go func() { result <- f.s.DeliverNotifications(ctx) }()
		return result
	}

	firstResult = startWorker(workersCtx)
	select {
	case <-entered:
	case err := <-firstResult:
		firstResult = nil
		if err != nil {
			t.Fatalf("first worker exited before reaching the sender: %v", err)
		}
		t.Fatal("first worker exited before reaching the sender")
	case <-workersCtx.Done():
		t.Fatal("timed out waiting for the first worker to reach the sender")
	}

	// The second worker runs while the first one is blocked in a send.
	secondResult = startWorker(secondCtx)
	select {
	case err := <-unexpectedSend:
		t.Fatal(err)
	case err := <-secondResult:
		secondResult = nil
		// The send signal and the result can both be ready.
		select {
		case sendErr := <-unexpectedSend:
			t.Fatal(sendErr)
		default:
		}
		if err != nil {
			t.Fatalf("second worker failed: %v", err)
		}
		if workersCtx.Err() != nil {
			t.Fatal("worker deadline expired while the first sender was held")
		}
	case <-workersCtx.Done():
		t.Fatal("timed out waiting for the second worker to exit")
	}
	if got := len(f.email.Messages()); got != 0 {
		t.Fatalf("the second worker sent %d emails for a leased notification", got)
	}
	releaseFirst()
	select {
	case err := <-firstResult:
		firstResult = nil
		if err != nil {
			t.Fatalf("first worker failed: %v", err)
		}
	case <-workersCtx.Done():
		t.Fatal("timed out waiting for the first worker to exit after release")
	}
	st := f.noticeState(id)
	if !st.Sent || st.Attempts != 1 || len(st.Recipients) != 2 {
		t.Fatalf("state: %+v", st)
	}
	if got := len(f.email.Messages()); got != 2 {
		t.Fatalf("emails: %d, want 2", got)
	}
	if maxInFlight != 1 {
		t.Fatalf("%d concurrent sends", maxInFlight)
	}
}

// When a worker stops after recording one delivery, the next worker waits for
// the lease to expire and sends only to the unfinished recipient.
func TestNotificationLeaseExpiryRetries(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	id, key := f.queueNotice(acct)
	recorded := fmt.Sprintf("admin-%d", f.lastAccountSeq)
	unfinished := fmt.Sprintf("owner-%d", f.lastAccountSeq)

	claimed, ok, err := f.s.claimNotification(t.Context())
	if err != nil || !ok || claimed.ID != id {
		t.Fatalf("claim: ID %q, want %q, found %t, error %v", claimed.ID, id, ok, err)
	}

	sentAt := f.clock.Now()
	leaseExpiry := sentAt.Add(notificationLease)
	if _, err := f.db.Pool.Exec(t.Context(), `INSERT INTO billing_notification_deliveries (notification_id, user_id, send_time)
		VALUES ($1, $2, $3)`, id, recorded, sentAt); err != nil {
		t.Fatal(err)
	}
	checkRecordedSendTime := func() {
		t.Helper()
		var got time.Time
		if err := f.db.Pool.QueryRow(t.Context(), `SELECT send_time FROM billing_notification_deliveries
			WHERE notification_id = $1 AND user_id = $2`, id, recorded).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if !got.Equal(sentAt) {
			t.Fatalf("recorded delivery time: %v, want %v", got, sentAt)
		}
	}

	f.clock.Set(leaseExpiry.Add(-time.Microsecond))
	if err := f.s.DeliverNotifications(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := len(f.email.Messages()); got != 0 {
		t.Fatalf("emails before lease expiry: %d, want 0", got)
	}
	if st := f.noticeState(id); st.Sent || st.Abandoned || st.Attempts != 0 ||
		!st.Next.Equal(leaseExpiry) || !slices.Equal(st.Recipients, []string{recorded}) {
		t.Fatalf("state before lease expiry: %+v, want pending with zero attempts, lease %v and recipient %q", st, leaseExpiry, recorded)
	}
	checkRecordedSendTime()

	f.clock.Set(leaseExpiry)
	if err := f.s.DeliverNotifications(t.Context()); err != nil {
		t.Fatal(err)
	}
	msgs := f.email.Messages()
	if len(msgs) != 1 {
		t.Fatalf("emails at lease expiry: %d, want 1", len(msgs))
	}
	wantTo, wantKey := unfinished+"@example.com", key+"/"+unfinished
	if got := msgs[0]; got.To != wantTo || got.IdempotencyKey != wantKey {
		t.Fatalf("resumed email: destination %q and key %q, want %q and %q", got.To, got.IdempotencyKey, wantTo, wantKey)
	}
	if st := f.noticeState(id); !st.Sent || st.Abandoned || st.Attempts != 1 ||
		!slices.Equal(st.Recipients, []string{recorded, unfinished}) {
		t.Fatalf("state after lease expiry: %+v, want sent with one attempt and recipients %q and %q", st, recorded, unfinished)
	}
	checkRecordedSendTime()
}

// An ordinary failure of the first recipient keeps the retry backoff and
// still sends to the later recipient with its key.
func TestNotificationOrdinaryFailureKeepsBackoff(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	id, key := f.queueNotice(acct)
	var first string
	if err := f.db.Pool.QueryRow(ctx(), `SELECT min(user_id) FROM billing_account_members
		WHERE billing_account_id = $1 AND role IN ('owner', 'admin')`, acct).Scan(&first); err != nil {
		t.Fatal(err)
	}
	f.email.SetErrFor(first+"@example.com", errSendTest)
	if err := f.s.DeliverNotifications(ctx()); err != nil {
		t.Fatal(err)
	}
	st := f.noticeState(id)
	if st.Sent || st.Attempts != 1 || len(st.Recipients) != 1 {
		t.Fatalf("state: %+v", st)
	}
	if want := f.clock.Now().Add(time.Minute); !st.Next.Equal(want) {
		t.Fatalf("next attempt %v, want %v", st.Next, want)
	}
	msgs := f.email.Messages()
	if len(msgs) != 1 || msgs[0].IdempotencyKey == "" || msgs[0].To == first+"@example.com" {
		t.Fatalf("emails %+v", msgs)
	}
	if want := key + "/" + st.Recipients[0]; msgs[0].IdempotencyKey != want {
		t.Fatalf("key %q, want %q", msgs[0].IdempotencyKey, want)
	}
}

// TestNotificationFailureLogReportsPersistedSettlement checks that the
// billing_notification_failed record reports the state of the row after the
// settlement write, including when that write fails.
func TestNotificationFailureLogReportsPersistedSettlement(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		priorAttempts int
		failSettle    bool
		wantAttempts  int
		wantAbandoned bool
		wantSettleErr bool
	}{
		{name: "non-final failure", priorAttempts: 2, wantAttempts: 3},
		{name: "final failure settles", priorAttempts: 9, wantAttempts: 10, wantAbandoned: true},
		{name: "final failure settlement fails", priorAttempts: 9, failSettle: true, wantAttempts: 9, wantSettleErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			id, _ := f.queueNotice(acct)
			if _, err := f.db.Pool.Exec(t.Context(), `UPDATE billing_notifications SET attempts = $2 WHERE notification_id = $1`, id, tc.priorAttempts); err != nil {
				t.Fatal(err)
			}
			if tc.failSettle {
				// The trigger rejects only the final-attempt write of this
				// notice, so that the delivery itself still runs.
				suffix := strings.ReplaceAll(id, "-", "")
				if _, err := f.db.Pool.Exec(t.Context(), fmt.Sprintf(`CREATE FUNCTION reject_abandon_%[1]s() RETURNS trigger AS $$
					BEGIN
						IF NEW.abandon_time IS NOT NULL THEN
							RAISE EXCEPTION 'settlement rejected';
						END IF;
						RETURN NEW;
					END $$ LANGUAGE plpgsql`, suffix)); err != nil {
					t.Fatal(err)
				}
				if _, err := f.db.Pool.Exec(t.Context(), fmt.Sprintf(`CREATE TRIGGER reject_abandon_%[1]s BEFORE UPDATE ON billing_notifications
					FOR EACH ROW WHEN (NEW.notification_id = '%[2]s') EXECUTE FUNCTION reject_abandon_%[1]s()`, suffix, id)); err != nil {
					t.Fatal(err)
				}
			}
			var first string
			if err := f.db.Pool.QueryRow(t.Context(), `SELECT min(user_id) FROM billing_account_members
				WHERE billing_account_id = $1 AND role IN ('owner', 'admin')`, acct).Scan(&first); err != nil {
				t.Fatal(err)
			}
			f.email.SetErrFor(first+"@example.com", errSendTest)
			logs := f.captureLogs()

			err := f.s.DeliverNotifications(t.Context())
			rec := failedRecord(t, logs.Bytes())
			t.Logf("pass error %v, record %v", err, rec)
			if (err != nil) != tc.failSettle {
				t.Fatalf("pass error %v, want error %v", err, tc.failSettle)
			}
			if got := int(rec["attempts"].(float64)); got != tc.wantAttempts {
				t.Fatalf("logged attempts %d, want %d", got, tc.wantAttempts)
			}
			if got := rec["abandoned"].(bool); got != tc.wantAbandoned {
				t.Fatalf("logged abandoned %v, want %v", got, tc.wantAbandoned)
			}
			if _, ok := rec["settlement_error"]; ok != tc.wantSettleErr {
				t.Fatalf("settlement_error present %v, want %v", ok, tc.wantSettleErr)
			}
			if rec["error"] == nil {
				t.Fatalf("record lacks the delivery error: %v", rec)
			}
			st := f.noticeState(id)
			if st.Attempts != tc.wantAttempts || st.Abandoned != tc.wantAbandoned || st.Sent {
				t.Fatalf("row %+v, want attempts %d abandoned %v", st, tc.wantAttempts, tc.wantAbandoned)
			}
		})
	}
}

// failedRecord returns the billing_notification_failed record of the JSON log
// lines.
func failedRecord(t *testing.T, logs []byte) map[string]any {
	t.Helper()
	var found map[string]any
	for _, line := range bytes.Split(logs, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal(line, &rec); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if rec["msg"] == "billing_notification_failed" {
			if found != nil {
				t.Fatalf("more than one billing_notification_failed record: %s", logs)
			}
			found = rec
		}
	}
	if found == nil {
		t.Fatalf("no billing_notification_failed record in %s", logs)
	}
	return found
}
