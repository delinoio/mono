// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
)

func TestSubscriptionChangeUsesStandingAtConfirmation(t *testing.T) {
	t.Parallel()
	for _, operation := range []struct {
		name       string
		method     string
		pathSuffix string
		wantCancel bool
		change     func(*Service, context.Context, pgx.Tx, *TxObservations, string, time.Time) (Subscription, bool, error)
	}{
		{"cancel", http.MethodPost, "/cancel", true, (*Service).CancelSubscription},
		{"resume", http.MethodPatch, "", false, (*Service).ResumeSubscription},
	} {
		for _, scenario := range []struct {
			name       string
			expiresIn  time.Duration
			wantStatus LinkStatus
			wantReason StatusReason
		}{
			{"credit expires in flight", time.Minute, StatusBlocked, ReasonNonPositiveBalance},
			{"credit remains usable", 2 * time.Minute, StatusAllowed, ReasonNone},
		} {
			t.Run(operation.name+"/"+scenario.name, func(t *testing.T) {
				f := newFixture(t)
				acct := f.account()
				org := f.link(acct, "Subscription standing")
				subID := f.activate(acct)
				grantID := f.grant(acct, LedgerManualTopUp, usd)
				if err := f.s.SyncAccount(t.Context(), acct); err != nil {
					t.Fatal(err)
				}
				allowed := f.wantStatus(org, StatusAllowed, ReasonNone)
				if allowed.LastAllowedSequence != allowed.Sequence || allowed.Sequence == 0 {
					t.Fatalf("initial recovery sequence = %+v", allowed)
				}

				startedAt := f.clock.Now()
				confirmedAt := startedAt.Add(time.Minute)
				expiresAt := startedAt.Add(scenario.expiresIn)
				periodEnd := startedAt.AddDate(0, 1, 0)
				cancel := &paddle.ScheduledChange{Action: "cancel", EffectiveAt: &periodEnd}
				entity := paddle.Subscription{
					ID: subID, Status: paddle.SubscriptionStatusPastDue, UpdatedAt: startedAt,
					CurrentBillingPeriod: &paddle.Period{StartsAt: startedAt, EndsAt: periodEnd},
				}
				if !operation.wantCancel {
					entity.ScheduledChange = cancel
				}
				if code := f.webhook("subscription.updated", entity); code != http.StatusOK {
					t.Fatalf("past-due webhook status = %d", code)
				}
				before := f.wantStatus(org, StatusBlocked, ReasonNoActiveSubscription)
				if _, err := f.db.Pool.Exec(t.Context(), `UPDATE credit_grants SET expire_time = $2 WHERE credit_grant_id = $1`, grantID, expiresAt); err != nil {
					t.Fatal(err)
				}
				// Provider event time and the local standing decision time are distinct.
				entity.Status = paddle.SubscriptionStatusActive
				entity.UpdatedAt = startedAt.Add(time.Second)
				entity.ScheduledChange = nil
				if operation.wantCancel {
					entity.ScheduledChange = cancel
				}
				provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != operation.method || r.URL.Path != "/subscriptions/"+subID+operation.pathSuffix {
						http.NotFound(w, r)
						return
					}
					f.clock.Set(confirmedAt)
					_ = json.NewEncoder(w).Encode(map[string]paddle.Subscription{"data": entity})
				}))
				t.Cleanup(provider.Close)
				f.s.paddle = paddle.New(paddle.Config{BaseURL: provider.URL, APIKey: paddletest.APIKey})

				var sub Subscription
				var changed bool
				f.observedTx(func(tx pgx.Tx, observations *TxObservations) error {
					if err := LockAccount(t.Context(), tx, acct); err != nil {
						return err
					}
					var err error
					sub, changed, err = operation.change(f.s, t.Context(), tx, observations, acct, f.s.timestamp())
					return err
				})
				if !changed || sub.Status != SubscriptionActive || sub.CancelAtPeriodEnd != operation.wantCancel ||
					sub.PaddleUpdateTime == nil || !sub.PaddleUpdateTime.Equal(entity.UpdatedAt) {
					t.Fatalf("confirmed subscription = %+v, changed = %t", sub, changed)
				}
				after := f.wantStatus(org, scenario.wantStatus, scenario.wantReason)
				wantLastAllowed := before.LastAllowedSequence
				if scenario.wantStatus == StatusAllowed {
					wantLastAllowed = after.Sequence
				}
				if after.Sequence != before.Sequence+1 || after.LastAllowedSequence != wantLastAllowed {
					t.Fatalf("committed sequence = %d, last allowed = %d, want %d and %d", after.Sequence, after.LastAllowedSequence, before.Sequence+1, wantLastAllowed)
				}
				if after.BlockedSince != nil && !after.BlockedSince.Equal(*before.BlockedSince) {
					t.Fatalf("block started at %v, want %v", after.BlockedSince, before.BlockedSince)
				}
			})
		}
	}
}
