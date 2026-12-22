// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/accounts-api/internal/db"
)

const isolationFixtureTimeout = 15 * time.Second

// useRepeatableReadDefault sets the default isolation level of all new
// sessions in this test's database, as a deployment with a REPEATABLE READ
// default does. It resets the pool so sessions opened earlier also use it.
func (f *fixture) useRepeatableReadDefault() {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(ctx(), isolationFixtureTimeout)
	defer cancel()
	pool := f.db.Pool
	database := pgx.Identifier{pool.Config().ConnConfig.Database}.Sanitize()
	if _, err := pool.Exec(ctx, "ALTER DATABASE "+database+" SET default_transaction_isolation TO 'repeatable read'"); err != nil {
		f.t.Fatalf("set database isolation default: %v", err)
	}
	pool.Reset()

	var isolation string
	if err := pool.QueryRow(ctx, "SHOW default_transaction_isolation").Scan(&isolation); err != nil {
		f.t.Fatalf("read session isolation default: %v", err)
	}
	if isolation != "repeatable read" {
		f.t.Fatalf("session isolation default = %q, want repeatable read", isolation)
	}
}

// claimAfterSettingsUpdate runs the automatic top-up worker while a settings
// update holds the billing account lock. The claim waits for the lock, and
// the update commits only after the claim waits.
func (f *fixture) claimAfterSettingsUpdate(acct string, enabled bool) {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(ctx(), isolationFixtureTimeout)
	defer cancel()
	// The holder runs outside the pool so that the worker can use a pooled
	// connection even when pool_max_conns is 1. The settings update below
	// runs on the holder transaction, not on the pool.
	tx, holderPID := f.beginDedicatedLockHolder(ctx)
	var lockedPID int
	if err := tx.QueryRow(ctx, lockCapAccount, acct).Scan(&lockedPID); err != nil {
		f.t.Fatal(err)
	}
	if lockedPID != holderPID {
		f.t.Fatalf("lock query ran on backend %d, want the holder backend %d", lockedPID, holderPID)
	}
	if _, err := UpdateAutoTopUp(ctx, tx, acct, autoSettings(enabled, 10*usd, 25*usd, 100*usd), f.s.timestamp()); err != nil {
		f.t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() { done <- f.s.ProcessAutoTopUps(ctx) }()
	waitForClaimLock(f.t, ctx, f, holderPID, done)

	if err := tx.Commit(ctx); err != nil {
		f.t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			f.t.Fatal(err)
		}
	case <-ctx.Done():
		f.t.Fatal("claim did not finish after the settings update committed")
	}
}

// persistedConsecutiveFailures reads the failure counter from the stored
// settings row. loadSettings cannot show that a row was read: it returns the
// default settings for a missing row, so this returns pgx.ErrNoRows instead.
func persistedConsecutiveFailures(ctx context.Context, q db.Querier, acct string) (int32, error) {
	var failures int32
	err := q.QueryRow(ctx, "SELECT auto_top_up_consecutive_failures FROM credit_settings WHERE billing_account_id = $1",
		acct).Scan(&failures)
	return failures, err
}

func isolationFixture(t *testing.T) (*fixture, string) {
	t.Helper()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.grant(acct, LedgerManualTopUp, 30*usd)
	f.enableAutoTopUp(acct, 10*usd, 25*usd, 100*usd)
	if res := f.deduct(acct, 25*usd); !res.AutoTopUpQueued {
		t.Fatal("no top-up queued")
	}
	f.useRepeatableReadDefault()
	return f, acct
}

// A claim that waits for the account lock must see the settings that the
// lock holder commits, even when the database default isolation level is
// REPEATABLE READ (a snapshot from before the wait would still allow the
// top-up).
func TestAutoTopUpClaimSeesSettingsCommittedDuringLockWaitUnderRepeatableRead(t *testing.T) {
	t.Parallel()
	f, acct := isolationFixture(t)
	f.claimAfterSettingsUpdate(acct, false)

	if charges := f.paddle.Charges(); len(charges) != 0 {
		t.Fatalf("a top-up that the settings disallow called Paddle: %+v", charges)
	}
	if got := f.topUpStatuses(acct); len(got) != 1 || got[0] != "failed:settings_changed" {
		t.Fatalf("top-ups = %v, want failed:settings_changed", got)
	}
	failures, err := persistedConsecutiveFailures(ctx(), f.db.Pool, acct)
	if err != nil {
		t.Fatalf("read the persisted settings row: %v", err)
	}
	if failures != 0 {
		t.Fatalf("the obsolete top-up counted as a failure: %d consecutive failures", failures)
	}
}

// The failure counter assertion above must not pass when the stored row was
// not observed.
func TestPersistedConsecutiveFailuresRequiresStoredRow(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.enableAutoTopUp(acct, 10*usd, 25*usd, 100*usd)

	if failures, err := persistedConsecutiveFailures(ctx(), f.db.Pool, acct); err != nil || failures != 0 {
		t.Fatalf("present row: failures = %d, err = %v, want 0, nil", failures, err)
	}

	canceled, cancel := context.WithCancel(ctx())
	cancel()
	if _, err := persistedConsecutiveFailures(canceled, f.db.Pool, acct); !errors.Is(err, context.Canceled) {
		t.Fatalf("failed read: err = %v, want context.Canceled", err)
	}

	if _, err := f.db.Pool.Exec(ctx(), "DELETE FROM credit_settings WHERE billing_account_id = $1", acct); err != nil {
		t.Fatal(err)
	}
	if _, err := persistedConsecutiveFailures(ctx(), f.db.Pool, acct); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("missing row: err = %v, want pgx.ErrNoRows", err)
	}
}

func TestAutoTopUpClaimChargesOnceWhenSettingsStillAllowItUnderRepeatableRead(t *testing.T) {
	t.Parallel()
	f, acct := isolationFixture(t)
	f.claimAfterSettingsUpdate(acct, true)

	if charges := f.paddle.Charges(); len(charges) != 1 {
		t.Fatalf("charges = %d, want 1", len(charges))
	}
	if got := f.topUpStatuses(acct); len(got) != 1 || got[0] != "charged" {
		t.Fatalf("top-ups = %v, want charging", got)
	}
}
