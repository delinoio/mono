// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
)

// loggedEvents decodes the JSON log records of buf that carry the message.
func loggedEvents(t *testing.T, buf *bytes.Buffer, message string) []map[string]any {
	t.Helper()
	var events []map[string]any
	decoder := json.NewDecoder(bytes.NewReader(buf.Bytes()))
	for decoder.More() {
		var event map[string]any
		if err := decoder.Decode(&event); err != nil {
			t.Fatal(err)
		}
		if event["msg"] == message {
			events = append(events, event)
		}
	}
	return events
}

// A confirmed cancellation of the deletion rolls back after a later write
// fails. The local subscription stays ACTIVE, so the transition log must not
// appear; the retry commits the transition and logs it once.
func TestCloseAccountLogsStatusChangeAfterCommit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	subID := f.activate(acct)
	logs := f.captureLogs()

	err := f.s.InObservedTx(ctx(), func(tx pgx.Tx, observations *TxObservations) error {
		if _, err := f.s.CloseAccount(ctx(), tx, observations, acct); err != nil {
			return err
		}
		return errLaterWrite
	})
	if !errors.Is(err, errLaterWrite) {
		t.Fatalf("first attempt = %v", err)
	}
	if got := loggedEvents(t, logs, "billing_subscription_status_changed"); len(got) != 0 {
		t.Fatalf("status events after rollback = %+v, want none", got)
	}

	if err := f.closeAccount(acct); err != nil {
		t.Fatalf("retry = %v", err)
	}
	got := loggedEvents(t, logs, "billing_subscription_status_changed")
	if len(got) != 1 {
		t.Fatalf("status events after commit = %+v, want 1", got)
	}
	event := got[0]
	if event["billing_account_id"] != acct || event["provider_subscription_id"] != subID ||
		event["from"] != string(SubscriptionActive) || event["to"] != string(SubscriptionCanceled) {
		t.Fatalf("status event = %+v", event)
	}
}

// The checkout created log describes a committed checkout row. A rollback
// after StartSubscription leaves none; the retry commits and logs one.
func TestStartSubscriptionLogsCheckoutAfterCommit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	logs := f.captureLogs()

	err := f.s.InObservedTx(ctx(), func(tx pgx.Tx, observations *TxObservations) error {
		if _, _, _, err := f.s.StartSubscription(ctx(), tx, observations, acct, testOwner, f.s.timestamp()); err != nil {
			return err
		}
		return errLaterWrite
	})
	if !errors.Is(err, errLaterWrite) {
		t.Fatalf("first attempt = %v", err)
	}
	if got := loggedEvents(t, logs, "billing_subscription_checkout_created"); len(got) != 0 {
		t.Fatalf("checkout events after rollback = %+v, want none", got)
	}
	if n := f.checkoutRows(acct); n != 0 {
		t.Fatalf("checkout rows after rollback = %d, want 0", n)
	}

	var checkout polar.Checkout
	err = f.s.InObservedTx(ctx(), func(tx pgx.Tx, observations *TxObservations) error {
		var err error
		checkout, _, _, err = f.s.StartSubscription(ctx(), tx, observations, acct, testOwner, f.s.timestamp())
		return err
	})
	if err != nil {
		t.Fatalf("retry = %v", err)
	}
	got := loggedEvents(t, logs, "billing_subscription_checkout_created")
	if len(got) != 1 || got[0]["billing_account_id"] != acct || got[0]["checkout_id"] != checkout.ID {
		t.Fatalf("checkout events after commit = %+v, want one for %s", got, checkout.ID)
	}
}
