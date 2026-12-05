// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/api"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

// TestCreditMutationsTimestampAfterLockWait holds the account lock, starts a
// credit mutation that waits behind it, lets an earlier holder write a newer
// timestamp, and checks that the waiting mutation is stamped no earlier than
// that write. A clock sample taken before the lock would move the row back.
func TestCreditMutationsTimestampAfterLockWait(t *testing.T) {
	t.Parallel()

	alert := &accountsv1.AlertSettings{LowBalanceThresholdUsdMicros: 5 * usd}
	cases := []struct {
		name  string
		kind  api.AuditKind
		table string // table whose update_time the mutation sets
		call  func(ctx context.Context, env *testenv.Env, owner person, accountID string) error
	}{
		{
			name: "alert settings", kind: api.AuditAlertSettingsUpdated, table: "credit_settings",
			call: func(ctx context.Context, env *testenv.Env, owner person, accountID string) error {
				_, err := env.Credit(owner.ID).UpdateAlertSettings(ctx, connect.NewRequest(&accountsv1.UpdateAlertSettingsRequest{
					BillingAccountId: accountID, Settings: alert,
				}))
				return err
			},
		},
		{
			name: "auto top-up settings", kind: api.AuditAutoTopUpSettingsUpdated, table: "credit_settings",
			call: func(ctx context.Context, env *testenv.Env, owner person, accountID string) error {
				_, err := env.Credit(owner.ID).UpdateAutoTopUpSettings(ctx, connect.NewRequest(&accountsv1.UpdateAutoTopUpSettingsRequest{
					BillingAccountId: accountID,
					Settings: &accountsv1.AutoTopUpSettings{
						Enabled: true, ThresholdUsdMicros: 10 * usd, AmountUsdMicros: 25 * usd, MonthlyCapUsdMicros: 100 * usd,
					},
				}))
				return err
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := testenv.New(t)
			owner := newPerson(env, "owner")
			accountID := createAccount(t, owner, "Credit clock").GetBillingAccountId()

			var holderTime time.Time
			err := raceMembershipChange(t, env, accountID, func(tx pgx.Tx) {
				// The earlier holder writes a newer timestamp while the RPC waits.
				env.Clock.Advance(time.Second)
				holderTime = env.Clock.Now()
				execTx(t, tx, `INSERT INTO credit_settings (billing_account_id, low_balance_threshold_usd_micros, update_time) VALUES ($1, 0, $2)
					ON CONFLICT (billing_account_id) DO UPDATE SET update_time = EXCLUDED.update_time`, accountID, holderTime)
			}, func(ctx context.Context) error {
				return tc.call(ctx, env, owner, accountID)
			})
			wantCode(t, err, 0)

			var settingsTime, auditTime time.Time
			if err := env.DB.Pool.QueryRow(ctx(), `SELECT s.update_time, a.create_time
				FROM credit_settings s JOIN billing_audit_events a USING (billing_account_id)
				WHERE s.billing_account_id = $1 AND a.kind = $2`, accountID, tc.kind).Scan(&settingsTime, &auditTime); err != nil {
				t.Fatal(err)
			}
			// The holder already wrote holderTime to update_time, so a mutation that
			// does not write update_time leaves settingsTime equal to holderTime.
			// The test clock advances on every read: a sample taken after the lock
			// wait is strictly later, and the settings row and the audit event
			// share that one sample.
			if !settingsTime.After(holderTime) || !auditTime.After(holderTime) {
				t.Fatalf("settings time = %s, audit time = %s, want both strictly after the earlier holder time %s",
					settingsTime.UTC(), auditTime.UTC(), holderTime.UTC())
			}
			if !settingsTime.Equal(auditTime) {
				t.Fatalf("settings time = %s, audit time = %s, want the same post-lock clock sample",
					settingsTime.UTC(), auditTime.UTC())
			}
		})
	}
}

// TestSubscriptionAuditOrderAfterLockWait delays a resume behind the account
// lock while an earlier holder completes a cancellation with a newer audit
// time. The resume audit must not be stamped before that cancel audit.
func TestSubscriptionAuditOrderAfterLockWait(t *testing.T) {
	t.Parallel()

	env := testenv.New(t)
	f := newFixture(t, env)
	subscribe(t, env, f)
	credit := env.Credit(f.Owner.ID)
	if _, err := credit.CancelSubscription(ctx(), connect.NewRequest(&accountsv1.CancelSubscriptionRequest{BillingAccountId: f.AccountID})); err != nil {
		t.Fatal(err)
	}

	var cancelTime time.Time
	err := raceMembershipChange(t, env, f.AccountID, func(tx pgx.Tx) {
		// Match a cancellation that completed while the resume waited.
		env.Clock.Advance(time.Second)
		cancelTime = env.Clock.Now()
		execTx(t, tx, `INSERT INTO billing_audit_events (audit_event_id, billing_account_id, kind, actor_user_id, details, create_time)
			VALUES (gen_random_uuid(), $1, $2, $3, '{}', $4)`, f.AccountID, api.AuditSubscriptionCanceled, f.Owner.ID, cancelTime)
	}, func(ctx context.Context) error {
		_, err := credit.ResumeSubscription(ctx, connect.NewRequest(&accountsv1.ResumeSubscriptionRequest{BillingAccountId: f.AccountID}))
		return err
	})
	wantCode(t, err, 0)

	var resumeTime time.Time
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT create_time FROM billing_audit_events
		WHERE billing_account_id = $1 AND kind = $2`, f.AccountID, api.AuditSubscriptionResumed).Scan(&resumeTime); err != nil {
		t.Fatal(err)
	}
	if resumeTime.Before(cancelTime) {
		t.Fatalf("resume audit time %s is before the cancel audit time %s", resumeTime.UTC(), cancelTime.UTC())
	}
}
