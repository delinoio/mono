// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/accounts-api/internal/db"
	"github.com/delinoio/mono/servers/accounts-api/internal/db/dbtest"
)

func TestInReadSnapshotIsReadOnlyRepeatableRead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, err := db.Open(ctx, dbtest.NewURL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)

	var isolation string
	var readOnly string
	if err := d.InReadSnapshot(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT current_setting('transaction_isolation'), current_setting('transaction_read_only')`).Scan(&isolation, &readOnly)
	}); err != nil {
		t.Fatalf("InReadSnapshot: %v", err)
	}
	if isolation != "repeatable read" || readOnly != "on" {
		t.Fatalf("transaction isolation %q, read only %q, want repeatable read and on", isolation, readOnly)
	}

	// A write fails: the transaction cannot change state through a read RPC.
	err = d.InReadSnapshot(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `CREATE TEMP TABLE read_snapshot_write_probe (id int)`)
		return err
	})
	if err == nil {
		t.Fatal("InReadSnapshot allowed a write")
	}
}
