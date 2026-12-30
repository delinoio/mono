// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"context"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/db"
	"github.com/delinoio/mono/servers/accounts-api/internal/db/dbtest"
)

// Migration 00020 ends the Paddle subscriptions, checkouts and open top-ups,
// which the new release cannot manage. It keeps every other row, the credit and
// a row that already names a Polar ID.
func TestPolarMigrationEndsPaddleSubscriptions(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	d, err := db.OpenWithDirect(ctx, dbtest.NewURLAtVersion(t, 19), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	const polarID = "00000000-0000-4000-8000-000000000001"
	rows := []struct {
		id, status, subscription, checkout string
		wantStatus                         string
	}{
		{"0197f2c0-0000-7000-8000-000000000001", "active", "sub_1", "", "canceled"},
		{"0197f2c0-0000-7000-8000-000000000002", "past_due", "sub_2", "", "canceled"},
		{"0197f2c0-0000-7000-8000-000000000003", "pending", "", "txn_1", "canceled"},
		{"0197f2c0-0000-7000-8000-000000000004", "canceled", "sub_3", "", "canceled"},
		{"0197f2c0-0000-7000-8000-000000000005", "active", polarID, "", "active"},
		{"0197f2c0-0000-7000-8000-000000000006", "pending", "", polarID, "pending"},
	}
	for _, r := range rows {
		if _, err := d.Pool.Exec(ctx, `INSERT INTO billing_accounts (billing_account_id, name, balance_usd_micros, create_time, update_time)
			VALUES ($1, 'Team', 5000000, now(), now())`, r.id); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Pool.Exec(ctx, `INSERT INTO subscriptions (billing_account_id, status, paddle_subscription_id, paddle_customer_id,
				checkout_transaction_id, cancel_at_period_end, current_period_end, create_time, update_time)
			VALUES ($1, $2, NULLIF($3, ''), 'customer', NULLIF($4, ''), true, now(), now(), now())`,
			r.id, r.status, r.subscription, r.checkout); err != nil {
			t.Fatal(err)
		}
	}
	for i, r := range []struct{ status, subscription string }{
		{"pending", "sub_1"}, {"unknown", "sub_1"}, {"completed", "sub_1"}, {"pending", polarID},
	} {
		if _, err := d.Pool.Exec(ctx, `INSERT INTO top_ups (top_up_id, billing_account_id, kind, amount_usd_micros, status,
				paddle_subscription_id, create_time, update_time)
			VALUES (('0197f2c0-0000-7000-8000-0000000001' || lpad($1::int::text, 2, '0'))::uuid, $2, 'auto', 25000000, $3, $4, now(), now())`,
			i, rows[i].id, r.status, r.subscription); err != nil {
			t.Fatal(err)
		}
	}

	if err := d.MigrateTo(ctx, discard(), 20); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		var status, checkout, customer string
		var scheduled bool
		var balance int64
		if err := d.Pool.QueryRow(ctx, `SELECT s.status, COALESCE(s.checkout_transaction_id, ''), COALESCE(s.paddle_customer_id, ''),
				s.cancel_at_period_end, a.balance_usd_micros
			FROM subscriptions s JOIN billing_accounts a USING (billing_account_id) WHERE billing_account_id = $1`,
			r.id).Scan(&status, &checkout, &customer, &scheduled, &balance); err != nil {
			t.Fatal(err)
		}
		polarRow := r.subscription == polarID || r.checkout == polarID
		if status != r.wantStatus || balance != 5_000_000 || (customer != "") != polarRow || scheduled != polarRow ||
			(checkout != "") != (r.checkout == polarID) {
			t.Errorf("%s %s%s after the migration = %s, checkout %q, customer %q, scheduled %v, balance %d",
				r.status, r.subscription, r.checkout, status, checkout, customer, scheduled, balance)
		}
	}
	var got string
	if err := d.Pool.QueryRow(ctx, `SELECT string_agg(status || COALESCE(':' || failure_reason, ''), ' ' ORDER BY top_up_id) FROM top_ups`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := "failed:no_subscription failed:no_subscription completed pending"; got != want {
		t.Errorf("top-ups after the migration = %q, want %q", got, want)
	}
}

// Migration 00025 ends the Polar subscriptions, checkouts and open top-ups,
// which the new release cannot manage. It keeps every other row, the credit and
// a row that already names a Paddle ID.
func TestPaddleMigrationEndsPolarSubscriptions(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	d, err := db.OpenWithDirect(ctx, dbtest.NewURLAtVersion(t, 24), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	const polarID = "00000000-0000-4000-8000-000000000001"
	rows := []struct {
		id, status, subscription, checkout string
		wantStatus                         string
	}{
		{"0197f2c0-0000-7000-8000-000000000001", "active", "sub_1", "", "active"},
		{"0197f2c0-0000-7000-8000-000000000002", "past_due", "sub_2", "", "past_due"},
		{"0197f2c0-0000-7000-8000-000000000003", "pending", "", "txn_1", "pending"},
		{"0197f2c0-0000-7000-8000-000000000004", "canceled", "sub_3", "", "canceled"},
		{"0197f2c0-0000-7000-8000-000000000005", "active", polarID, "", "canceled"},
		{"0197f2c0-0000-7000-8000-000000000006", "pending", "", polarID, "canceled"},
	}
	for _, r := range rows {
		if _, err := d.Pool.Exec(ctx, `INSERT INTO billing_accounts (billing_account_id, name, balance_usd_micros, create_time, update_time)
			VALUES ($1, 'Team', 5000000, now(), now())`, r.id); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Pool.Exec(ctx, `INSERT INTO subscriptions (billing_account_id, status, paddle_subscription_id, paddle_customer_id,
				checkout_transaction_id, cancel_at_period_end, current_period_end, create_time, update_time)
			VALUES ($1, $2, NULLIF($3, ''), 'customer', NULLIF($4, ''), true, now(), now(), now())`,
			r.id, r.status, r.subscription, r.checkout); err != nil {
			t.Fatal(err)
		}
	}
	for i, r := range []struct{ status, subscription string }{
		{"pending", "sub_1"}, {"unknown", "sub_1"}, {"completed", "sub_1"}, {"pending", polarID},
	} {
		if _, err := d.Pool.Exec(ctx, `INSERT INTO top_ups (top_up_id, billing_account_id, kind, amount_usd_micros, status,
				paddle_subscription_id, create_time, update_time)
			VALUES (('0197f2c0-0000-7000-8000-0000000001' || lpad($1::int::text, 2, '0'))::uuid, $2, 'auto', 25000000, $3, $4, now(), now())`,
			i, rows[i].id, r.status, r.subscription); err != nil {
			t.Fatal(err)
		}
	}

	if err := d.Migrate(ctx, discard()); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		var status, checkout, customer string
		var scheduled bool
		var balance int64
		if err := d.Pool.QueryRow(ctx, `SELECT s.status, COALESCE(s.checkout_transaction_id, ''), COALESCE(s.paddle_customer_id, ''),
				s.cancel_at_period_end, a.balance_usd_micros
			FROM subscriptions s JOIN billing_accounts a USING (billing_account_id) WHERE billing_account_id = $1`,
			r.id).Scan(&status, &checkout, &customer, &scheduled, &balance); err != nil {
			t.Fatal(err)
		}
		polarRow := r.subscription == polarID || r.checkout == polarID
		if status != r.wantStatus || balance != 5_000_000 || (customer != "") == polarRow || scheduled == polarRow ||
			(checkout != "") != (r.checkout == "txn_1") {
			t.Errorf("%s %s%s after the migration = %s, checkout %q, customer %q, scheduled %v, balance %d",
				r.status, r.subscription, r.checkout, status, checkout, customer, scheduled, balance)
		}
	}
	var got string
	if err := d.Pool.QueryRow(ctx, `SELECT string_agg(status || COALESCE(':' || failure_reason, ''), ' ' ORDER BY top_up_id) FROM top_ups`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := "pending unknown completed failed:no_subscription"; got != want {
		t.Errorf("top-ups after the migration = %q, want %q", got, want)
	}
}
