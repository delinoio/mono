// SPDX-License-Identifier: FSL-1.1-ALv2

package db

import (
	"io/fs"
	"testing"

	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

func TestReceiptCountBackfill(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	url := dbfixture.Fixture{EnvVar: "GATEWAY_API_TEST_DATABASE_URL", NamePrefix: "gateway_db_"}.NewEmptyURL(t)
	before, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer before.Close()
	sqlDB := stdlib.OpenDBFromPool(before)
	defer sqlDB.Close()
	schema, err := fs.Sub(migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, schema, goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 1); err != nil {
		t.Fatal(err)
	}
	const full, empty = "019b0000-0000-7000-8000-000000000001", "019b0000-0000-7000-8000-000000000002"
	// Events that the previous schema accepted, without a counter.
	for _, statement := range []string{
		`INSERT INTO hybrid_installations (id,owner_subject,name) VALUES ('` + full + `','a','full'),('` + empty + `','a','empty')`,
		`INSERT INTO hybrid_receipts VALUES ('` + full + `','one','\\x01'),('` + full + `','two','\\x02')`,
	} {
		if _, err := before.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}

	pool, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	// A replica of the previous release inserts receipts in the same way.
	if _, err := before.Exec(ctx, `INSERT INTO hybrid_receipts VALUES ('`+full+`','three','\\x03'),('`+full+`','one','\\x01') ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]int64{full: 3, empty: 0} {
		var count int64
		if err := pool.QueryRow(ctx, `SELECT receipt_count FROM hybrid_installations WHERE id=$1`, id).Scan(&count); err != nil || count != want {
			t.Errorf("receipt count of %s is %d, want %d: %v", id, count, want, err)
		}
	}
}
