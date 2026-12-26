// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

// TestListLedgerEntriesReadsOneSnapshotAcrossDeletion pauses ListLedgerEntries
// after its access check and before its ledger statement, then commits the
// effects of DeleteBillingAccount (forfeiture entry, delete time, removed
// membership). The response must be not_found or a page from before the
// deletion: access from the live account must not be paired with the
// forfeiture entry of the deleted one.
func TestListLedgerEntriesReadsOneSnapshotAcrossDeletion(t *testing.T) {
	t.Parallel()
	const forfeiture = "22222222-0000-7000-8000-000000000001"
	for _, tc := range []struct {
		name string
		// token returns the page token of the request. Each token resumes
		// above the forfeiture entry, so its page can hold that entry.
		token func(t *testing.T, accountID string) string
	}{
		{name: "first page", token: func(*testing.T, string) string { return "" }},
		{name: "time token", token: func(t *testing.T, accountID string) string {
			return forgedPageToken(t, "ListLedgerEntries", accountID, ledgerOldest, time.Now().Add(time.Hour).UnixMicro())
		}},
		{name: "ID-only token", token: func(t *testing.T, accountID string) string {
			return legacyLedgerToken(t, "ListLedgerEntries", accountID, ledgerOldest)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := testenv.New(t)
			f := newFixture(t, env)
			seedLedgerEntry(t, env, f.AccountID, ledgerMiddle, time.Now().UTC().Add(-time.Hour))
			req := &accountsv1.ListLedgerEntriesRequest{BillingAccountId: f.AccountID, PageToken: tc.token(t, f.AccountID)}

			// The holder owns the only lock that the ledger statement needs.
			// The access statement does not read ledger_entries, so it runs
			// and takes the snapshot, and the ledger statement waits.
			rpcCtx, cancel := context.WithTimeout(t.Context(), 2*lockObservationTimeout)
			defer cancel()
			deletion := beginDedicatedHolder(t, env)
			execTx(t, deletion, `LOCK TABLE ledger_entries IN ACCESS EXCLUSIVE MODE`)

			type outcome struct {
				resp *connect.Response[accountsv1.ListLedgerEntriesResponse]
				err  error
			}
			read := make(chan outcome, 1)
			go func() {
				resp, err := env.Credit(f.Owner.ID).ListLedgerEntries(rpcCtx, connect.NewRequest(req))
				read <- outcome{resp: resp, err: err}
			}()
			const ledgerWaiters = `SELECT count(*) FROM pg_locks l JOIN pg_stat_activity a USING (pid)
				WHERE l.relation = 'ledger_entries'::regclass AND NOT l.granted
					AND a.query LIKE '%FROM ledger_entries WHERE billing_account_id%'`
			waitForLockWaiterCount(t, env.DB.Pool, "ledger read", 1, ledgerWaiters)

			execTx(t, deletion, `INSERT INTO ledger_entries (ledger_entry_id, billing_account_id, kind,
					amount_usd_micros, balance_after_usd_micros, create_time)
				VALUES ($1, $2, 'expiry', -1000000, 0, now())`, forfeiture, f.AccountID)
			execTx(t, deletion, `UPDATE billing_accounts SET delete_time = now(), update_time = now()
				WHERE billing_account_id = $1`, f.AccountID)
			execTx(t, deletion, `DELETE FROM billing_account_members WHERE billing_account_id = $1`, f.AccountID)
			if err := deletion.Commit(rpcCtx); err != nil {
				t.Fatal(err)
			}

			var got outcome
			select {
			case got = <-read:
			case <-time.After(15 * time.Second):
				t.Fatal("ListLedgerEntries did not finish after the deletion committed")
			}
			if got.err != nil {
				// not_found is the other allowed result of an overlapping
				// request.
				wantCode(t, got.err, connect.CodeNotFound)
			} else {
				var ids []string
				for _, e := range got.resp.Msg.GetLedgerEntries() {
					ids = append(ids, e.GetLedgerEntryId())
				}
				if want := []string{ledgerMiddle}; !slices.Equal(ids, want) {
					t.Fatalf("ListLedgerEntries overlapping the deletion = %v, want the entries before it %v", ids, want)
				}
			}

			// A request after the deletion is not_found.
			_, err := env.Credit(f.Owner.ID).ListLedgerEntries(ctx(), connect.NewRequest(req))
			wantCode(t, err, connect.CodeNotFound)
		})
	}
}
