// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

// TestGetBalanceReadsOneSnapshotAcrossDeletion pauses GetBalance after its
// access check and before its balance statement, then commits the effects of
// DeleteBillingAccount (forfeited credit, delete time, removed membership).
// The response must be wholly the state before the deletion: access from the
// live account must not be paired with the forfeited balance and grants of
// the deleted one.
func TestGetBalanceReadsOneSnapshotAcrossDeletion(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	const credit = 25 * usd
	now := time.Now().UTC()
	if _, err := env.DB.Pool.Exec(ctx(), `INSERT INTO credit_grants
		(credit_grant_id, billing_account_id, source, original_usd_micros, remaining_usd_micros,
			paddle_transaction_id, create_time, expire_time)
		VALUES ($1, $2, 'manual_top_up', $3, $3, $4, $5, $6)`,
		newKey(t), f.AccountID, credit, env.Paddle.NewID("txn"), now, now.AddDate(1, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.Pool.Exec(ctx(), `UPDATE billing_accounts SET balance_usd_micros = $2 WHERE billing_account_id = $1`,
		f.AccountID, credit); err != nil {
		t.Fatal(err)
	}

	// The holder owns the only lock that the balance statement needs. The
	// access statement does not read credit_grants, so it runs and takes the
	// snapshot, and the balance statement waits for the holder.
	rpcCtx, cancel := context.WithTimeout(t.Context(), 2*lockObservationTimeout)
	defer cancel()
	deletion := beginDedicatedHolder(t, env)
	execTx(t, deletion, `LOCK TABLE credit_grants IN ACCESS EXCLUSIVE MODE`)

	type outcome struct {
		resp *connect.Response[accountsv1.GetBalanceResponse]
		err  error
	}
	read := make(chan outcome, 1)
	go func() {
		resp, err := env.Credit(f.Owner.ID).GetBalance(rpcCtx, connect.NewRequest(&accountsv1.GetBalanceRequest{BillingAccountId: f.AccountID}))
		read <- outcome{resp: resp, err: err}
	}()
	const balanceWaiters = `SELECT count(*) FROM pg_locks l JOIN pg_stat_activity a USING (pid)
		WHERE l.relation = 'credit_grants'::regclass AND NOT l.granted AND a.query LIKE '%SUM(d.remaining_usd_micros)%'`
	waitForLockWaiterCount(t, env.DB.Pool, "balance read", 1, balanceWaiters)

	execTx(t, deletion, `UPDATE credit_grants SET remaining_usd_micros = 0 WHERE billing_account_id = $1`, f.AccountID)
	execTx(t, deletion, `UPDATE billing_accounts SET balance_usd_micros = 0, delete_time = now(), update_time = now()
		WHERE billing_account_id = $1`, f.AccountID)
	execTx(t, deletion, `DELETE FROM billing_account_members WHERE billing_account_id = $1`, f.AccountID)
	if err := deletion.Commit(rpcCtx); err != nil {
		t.Fatal(err)
	}

	var got outcome
	select {
	case got = <-read:
	case <-time.After(15 * time.Second):
		t.Fatal("GetBalance did not finish after the deletion committed")
	}
	if got.err != nil {
		// not_found is the other allowed result of an overlapping request.
		if connect.CodeOf(got.err) != connect.CodeNotFound {
			t.Fatalf("GetBalance overlapping the deletion: %v, want the pre-deletion balance or not_found", got.err)
		}
	} else if got.resp.Msg.GetBalanceUsdMicros() != credit || len(got.resp.Msg.GetCreditGrants()) != 1 ||
		got.resp.Msg.GetCreditGrants()[0].GetRemainingUsdMicros() != credit {
		t.Fatalf("GetBalance overlapping the deletion = balance %d with %d grants, want the whole pre-deletion state (balance %d, one grant of %d)",
			got.resp.Msg.GetBalanceUsdMicros(), len(got.resp.Msg.GetCreditGrants()), credit, credit)
	}

	// A request whose snapshot starts after the deletion is not_found for
	// every former member, so the response codes of the controls are
	// unchanged.
	for name, p := range map[string]person{"owner": f.Owner, "viewer": f.Viewer, "outsider": f.Outsider} {
		_, err := env.Credit(p.ID).GetBalance(ctx(), connect.NewRequest(&accountsv1.GetBalanceRequest{BillingAccountId: f.AccountID}))
		if connect.CodeOf(err) != connect.CodeNotFound {
			t.Errorf("GetBalance by %s after the deletion: %v, want not_found", name, errors.Unwrap(err))
		}
	}
}
