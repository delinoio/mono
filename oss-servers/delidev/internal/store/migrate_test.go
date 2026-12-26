// SPDX-License-Identifier: Apache-2.0

package store

import (
	"io/fs"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/oss-servers/delidev/internal/testdb"
	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

// A relay of an earlier version can already have subscriptions for checks.
func TestMigrationSchedulesExistingSubscriptions(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	url := testdb.New(t)
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	db := stdlib.OpenDB(*cfg)
	defer func() { _ = db.Close() }()
	schema, err := fs.Sub(migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, schema, goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 2); err != nil {
		t.Fatal(err)
	}
	created := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	id := func() string {
		t.Helper()
		id, err := uuidv7.NewString()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	execute := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	device := id()
	execute("INSERT INTO devices (id, platform, credential_hash, created_at, last_seen_at) VALUES ($1, 1, '\\x01', $2, $2)", device, created)
	want := map[string]*time.Time{}
	for i, e := range []Endpoint{
		{Service: delidevv1.Service_SERVICE_SEARCH_CONSOLE, Source: delidevv1.EventSource_EVENT_SOURCE_CHECK_REQUEST},
		{Service: delidevv1.Service_SERVICE_SUPABASE, Source: delidevv1.EventSource_EVENT_SOURCE_CHECK_REQUEST},
		{Service: delidevv1.Service_SERVICE_SUPABASE, Source: delidevv1.EventSource_EVENT_SOURCE_WEBHOOK},
	} {
		e.ID = id()
		execute(`INSERT INTO endpoints (id, secret_hash, subscription_secret_hash, service, connection_id, event_source, created_at)
			VALUES ($1, $2, $2, $3, $4, $5, $6)`, e.ID, []byte{byte(i)}, int(e.Service), id(), int(e.Source), created)
		execute("INSERT INTO subscriptions (device_id, endpoint_id, created_at) VALUES ($1, $2, $3)", device, e.ID, created)
		want[e.ID] = (&Store{now: func() time.Time { return created }}).firstCheck(e)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatal(err)
	}
	for endpoint, at := range want {
		var got *time.Time
		if err := db.QueryRowContext(ctx, "SELECT next_check_at FROM subscriptions WHERE endpoint_id = $1", endpoint).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if (got == nil) != (at == nil) || (got != nil && !got.Equal(*at)) {
			t.Errorf("got %v, want %v", got, at)
		}
	}
}
