// SPDX-License-Identifier: FSL-1.1-ALv2

package billing_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
)

// TestLinkCallBudget checks the dispatch admission rule: a call is admitted
// only when it, and the time that delino-accounts can still need after the
// client gave up, end before the persisted call deadline.
func TestLinkCallBudget(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	deadline := t0.Add(billing.LinkCallTimeout + 15*time.Second)
	for _, tc := range []struct {
		name string
		now  time.Time
		want time.Duration
	}{
		{"prompt", t0, billing.LinkCallTimeout},
		{"slightly late", t0.Add(10 * time.Second), 5 * time.Second},
		{"exactly out of budget", t0.Add(billing.LinkCallTimeout), 0},
		{"expired", t0.Add(time.Minute), -45 * time.Second},
		{"before the persisted time", t0.Add(-time.Hour), billing.LinkCallTimeout},
	} {
		if got := billing.LinkCallBudget(deadline, tc.now); got != tc.want {
			t.Errorf("%s: budget = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestLinkAttemptRunning checks that only an attempt that still owns its row
// with a running call is admitted for dispatch: an ownership transfer and a
// missing row end it (TestLinkAttemptRunningAfterRelease covers the release).
func TestLinkAttemptRunning(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := dbtest.New(t)
	const orgID, attempt = "0190f3a4-0000-7000-8000-0000000000d1", "0190f3a4-0000-7000-8000-0000000000e1"
	now := time.Date(2026, 11, 1, 12, 0, 0, 123456789, time.UTC)
	running := func() bool {
		t.Helper()
		ok, err := billing.LinkAttemptRunning(ctx, d.Pool, orgID, attempt)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if running() {
		t.Fatal("an attempt without a row is running")
	}
	var deadline time.Time
	if err := d.InTx(ctx, func(tx pgx.Tx) (err error) {
		deadline, err = billing.BeginLinkAttemptTx(ctx, tx, orgID, attempt, accountA, now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if want := now.Add(billing.LinkCallTimeout + 15*time.Second).Truncate(time.Microsecond); !deadline.Equal(want) {
		t.Fatalf("deadline = %v, want %v", deadline, want)
	}
	if !running() {
		t.Fatal("a recorded attempt is not running")
	}
	if ok, err := billing.LinkAttemptRunning(ctx, d.Pool, orgID, "0190f3a4-0000-7000-8000-0000000000e2"); err != nil || ok {
		t.Fatalf("another attempt ID is running: %v, %v", ok, err)
	}
	var taken bool
	if err := d.InTx(ctx, func(tx pgx.Tx) (err error) {
		taken, err = billing.TakeOverLinkAttemptTx(ctx, tx, orgID, now.Add(time.Second))
		return err
	}); err != nil || !taken {
		t.Fatalf("takeover = %v, %v", taken, err)
	}
	if running() {
		t.Fatal("a taken-over attempt is running")
	}
	var guard *time.Time
	if err := d.Pool.QueryRow(ctx, "SELECT unlink_not_before FROM billing_pending_unlinks WHERE organization_id = $1", orgID).Scan(&guard); err != nil {
		t.Fatal(err)
	}
	if guard == nil || !guard.Equal(deadline) {
		t.Fatalf("unlink_not_before = %v, want the call deadline %v", guard, deadline)
	}
}

// TestLinkAttemptRunningAfterRelease checks that a released attempt is not
// running: ReleaseLinkAttempt clears the call deadline but keeps the attempt
// ID for reconciliation, so a check on the ID alone would admit a call that
// must not start.
func TestLinkAttemptRunningAfterRelease(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := dbtest.New(t)
	const orgID, attempt = "0190f3a4-0000-7000-8000-0000000000d2", "0190f3a4-0000-7000-8000-0000000000e3"
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	if err := d.InTx(ctx, func(tx pgx.Tx) error {
		_, err := billing.BeginLinkAttemptTx(ctx, tx, orgID, attempt, accountA, now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	running := func() bool {
		t.Helper()
		ok, err := billing.LinkAttemptRunning(ctx, d.Pool, orgID, attempt)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !running() {
		t.Fatal("a recorded attempt is not running")
	}
	statuses := billing.NewStatuses(billing.StatusOptions{DB: d, Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return now.Add(time.Second) }})
	if err := statuses.ReleaseLinkAttempt(ctx, orgID, attempt); err != nil {
		t.Fatal(err)
	}
	var storedAttempt *string
	var storedDeadline *time.Time
	if err := d.Pool.QueryRow(ctx, "SELECT link_attempt_id, link_call_deadline FROM billing_pending_unlinks WHERE organization_id = $1", orgID).Scan(&storedAttempt, &storedDeadline); err != nil {
		t.Fatal(err)
	}
	if storedAttempt == nil || *storedAttempt != attempt || storedDeadline != nil {
		t.Fatalf("released row = attempt %v, deadline %v, want the attempt ID kept and no deadline", storedAttempt, storedDeadline)
	}
	if running() {
		t.Fatal("a released attempt whose ID still matches is running")
	}
}
