// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"testing"
	"time"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/api"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

// settingsChange saves one of the two credit settings with a value that
// identifies the change, and reads that value back.
type settingsChange struct {
	kind   api.AuditKind
	detail string // audit details key that holds the value
	save   func(t *testing.T, env *testenv.Env, userID, accountID string, value int64)
	stored string // credit_settings column that holds the value
}

var alertChange = settingsChange{
	kind: api.AuditAlertSettingsUpdated, detail: "low_balance_threshold_usd_micros",
	stored: "low_balance_threshold_usd_micros",
	save: func(t *testing.T, env *testenv.Env, userID, accountID string, value int64) {
		t.Helper()
		res, err := env.Credit(userID).UpdateAlertSettings(ctx(), connect.NewRequest(&accountsv1.UpdateAlertSettingsRequest{
			BillingAccountId: accountID,
			Settings:         &accountsv1.AlertSettings{LowBalanceThresholdUsdMicros: value},
		}))
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Msg.GetSettings().GetLowBalanceThresholdUsdMicros(); got != value {
			t.Fatalf("response threshold = %d, want %d", got, value)
		}
	},
}

var autoTopUpChange = settingsChange{
	kind: api.AuditAutoTopUpSettingsUpdated, detail: "amount_usd_micros",
	stored: "auto_top_up_amount_usd_micros",
	save: func(t *testing.T, env *testenv.Env, userID, accountID string, value int64) {
		t.Helper()
		res, err := env.Credit(userID).UpdateAutoTopUpSettings(ctx(), connect.NewRequest(&accountsv1.UpdateAutoTopUpSettingsRequest{
			BillingAccountId: accountID,
			Settings: &accountsv1.AutoTopUpSettings{
				Enabled: true, ThresholdUsdMicros: 10 * usd, AmountUsdMicros: value, MonthlyCapUsdMicros: 1000 * usd,
			},
		}))
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Msg.GetSettings().GetAmountUsdMicros(); got != value {
			t.Fatalf("response amount = %d, want %d", got, value)
		}
	},
}

// TestSettingsChangesKeepOrderAcrossClockRollback saves settings, moves the
// clock backward and saves different settings on the same account. Neither
// the settings row nor the audit event of the later change may precede the
// first change, and both records of the later change share one time.
func TestSettingsChangesKeepOrderAcrossClockRollback(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		first, second settingsChange
		// rowMovedBack stores an earlier update_time on the settings row
		// between the changes, as another writer of the row does when it
		// runs after the clock moved backward.
		rowMovedBack bool
	}{
		{name: "alert settings", first: alertChange, second: alertChange},
		{name: "auto top-up settings", first: autoTopUpChange, second: autoTopUpChange},
		{name: "alert then auto top-up", first: alertChange, second: autoTopUpChange},
		{name: "auto top-up then alert", first: autoTopUpChange, second: alertChange},
		{name: "alert settings after the row moved back", first: alertChange, second: alertChange, rowMovedBack: true},
		{name: "auto top-up settings after the row moved back", first: autoTopUpChange, second: autoTopUpChange, rowMovedBack: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := testenv.New(t)
			owner := newPerson(env, "owner")
			accountID := createAccount(t, owner, "Clock rollback").GetBillingAccountId()

			// times returns the update_time of the settings row, the stored
			// value of change and the create_time of the audit event that
			// recorded value.
			times := func(change settingsChange, value int64) (settingsTime time.Time, stored int64, auditTime time.Time) {
				t.Helper()
				if err := env.DB.Pool.QueryRow(ctx(), `SELECT s.update_time, s.`+change.stored+`, a.create_time
					FROM credit_settings s JOIN billing_audit_events a USING (billing_account_id)
					WHERE s.billing_account_id = $1 AND a.kind = $2 AND (a.details->>$3)::bigint = $4`,
					accountID, change.kind, change.detail, value).Scan(&settingsTime, &stored, &auditTime); err != nil {
					t.Fatal(err)
				}
				return settingsTime, stored, auditTime
			}

			tc.first.save(t, env, owner.ID, accountID, 30*usd)
			firstTime, _, firstAudit := times(tc.first, 30*usd)

			env.Clock.Advance(-time.Hour)
			if tc.rowMovedBack {
				if _, err := env.DB.Pool.Exec(ctx(), `UPDATE credit_settings SET update_time = $2
					WHERE billing_account_id = $1`, accountID, env.Clock.Now()); err != nil {
					t.Fatal(err)
				}
			}
			tc.second.save(t, env, owner.ID, accountID, 40*usd)
			secondTime, stored, secondAudit := times(tc.second, 40*usd)

			if stored != 40*usd {
				t.Fatalf("stored value = %d, want %d", stored, 40*usd)
			}
			if secondTime.Before(firstTime) || secondAudit.Before(firstAudit) {
				t.Fatalf("second change (settings %s, audit %s) precedes the first (settings %s, audit %s)",
					secondTime.UTC(), secondAudit.UTC(), firstTime.UTC(), firstAudit.UTC())
			}
			if !secondTime.Equal(secondAudit) {
				t.Fatalf("settings time = %s, audit time = %s, want one time for both records",
					secondTime.UTC(), secondAudit.UTC())
			}

			// Once the clock passes the stored times again, a change follows it.
			env.Clock.Advance(2 * time.Hour)
			before := env.Clock.Now()
			tc.second.save(t, env, owner.ID, accountID, 50*usd)
			lastTime, _, lastAudit := times(tc.second, 50*usd)
			if !lastTime.After(before) || !lastAudit.Equal(lastTime) {
				t.Fatalf("settings time = %s, audit time = %s, want one clock sample after %s",
					lastTime.UTC(), lastAudit.UTC(), before.UTC())
			}
		})
	}
}
