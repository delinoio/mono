// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"errors"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"testing"
)

func TestSchema(t *testing.T) {
	t.Parallel()
	d := dbtest.New(t)
	ctx := t.Context()
	if err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := d.Pool.QueryRow(ctx, "select count(*) from pg_tables where schemaname = current_schema() and tablename <> 'goose_db_version'").Scan(&count); err != nil || count != 20 {
		t.Fatalf("tables %d, %v", count, err)
	}
	org, id := dbtest.Session(t, d)
	check := func(code, sql string, args ...any) {
		t.Helper()
		_, err := d.Pool.Exec(ctx, sql, args...)
		if code == "" && err == nil {
			return
		}
		var e *pgconn.PgError
		if !errors.As(err, &e) || e.Code != code {
			t.Fatalf("want SQLSTATE %q, got %v", code, err)
		}
	}
	const credential = `insert into vendor_credentials(vendor_credential_id,organization_id,scope,owner_user_id,vendor,kind,ciphertext,key_id,updated_by_user_id)
 values($1,$2,$3,$4,1,$5,'sealed','key','user')`
	check("", credential, dbtest.ID(t), org, 1, nil, 1)
	check("23505", credential, dbtest.ID(t), org, 1, nil, 1)
	check("23514", credential, dbtest.ID(t), org, 2, nil, 1)
	check("23514", credential, dbtest.ID(t), org, 1, "owner", 1)
	check("23514", credential, dbtest.ID(t), org, 2, "owner", 3)
	check("", credential, dbtest.ID(t), org, 2, "owner", 1)
	check("23505", credential, dbtest.ID(t), org, 2, "owner", 2)
	check("23514", "insert into organization_settings(organization_id,updated_by,pause_delay_seconds) values ($1,'owner',59)", org)
	check("23514", "update sessions set state=10 where session_id=$1", id)
	check("23514", "insert into session_secrets(session_secret_id,organization_id,owner_user_id,name,key_id,ciphertext) values ($1,$2,'user','SANDCREW_PRIVATE','key','sealed')", dbtest.ID(t), org)
	check("", "insert into pending_inputs(input_id,session_id,encoded_input) values ($1,$2,'prompt')", dbtest.ID(t), id)
	const controlKey = "insert into bridge_control_keys(exec_id,session_id,key_id,ciphertext) values ($1,$2,'key','sealed')"
	check("", controlKey, dbtest.ID(t), id)
	check("23505", controlKey, dbtest.ID(t), id)
	check("", "delete from sessions where session_id=$1", id)
	check("23503", "insert into pending_inputs(input_id,session_id,encoded_input) values ($1,$2,'prompt')", dbtest.ID(t), id)
	if err := d.Pool.QueryRow(ctx, "select count(*) from pending_inputs").Scan(&count); err != nil || count != 0 {
		t.Fatalf("pending inputs %d, %v", count, err)
	}
	if err := d.Pool.QueryRow(ctx, "select count(*) from bridge_control_keys").Scan(&count); err != nil || count != 0 {
		t.Fatalf("bridge approval keys %d, %v", count, err)
	}
}
func TestSessionLock(t *testing.T) {
	t.Parallel()
	d := dbtest.New(t)
	ctx := t.Context()
	id := dbtest.ID(t)
	noop := func(*pgx.Conn) error { return nil }
	acquired, err := d.WithSessionLock(ctx, id, func(*pgx.Conn) error {
		if ok, err := d.WithSessionLock(ctx, id, noop); err != nil || ok {
			t.Fatalf("contender %v %v", ok, err)
		}
		return nil
	})
	if !acquired || err != nil {
		t.Fatal(acquired, err)
	}
	if ok, err := d.WithSessionLock(ctx, id, noop); err != nil || !ok {
		t.Fatal(ok, err)
	}
}
