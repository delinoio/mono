// SPDX-License-Identifier: FSL-1.1-ALv2

package dbtest

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestNewURLDropsDatabaseOnCleanup runs against Postgres. The generated
// database exists while the subtest runs and is gone once its cleanup ran.
func TestNewURLDropsDatabaseOnCleanup(t *testing.T) {
	admin := URL(t)
	ctx := context.Background()
	var name string
	connect := func(t *testing.T, url string) *pgx.Conn {
		t.Helper()
		cfg, err := pgxpool.ParseConfig(url)
		if err != nil {
			t.Fatal("parse database configuration failed")
		}
		conn, err := pgx.ConnectConfig(ctx, cfg.ConnConfig)
		if err != nil {
			t.Fatal("connect to the database failed")
		}
		t.Cleanup(func() { _ = conn.Close(ctx) })
		return conn
	}
	t.Run("fixture", func(t *testing.T) {
		conn := connect(t, NewURL(t))
		if err := conn.QueryRow(ctx, "SELECT current_database()").Scan(&name); err != nil {
			t.Fatal("read the generated database name failed")
		}
	})
	if !strings.HasPrefix(name, "ownsand_test_") {
		t.Fatalf("generated database name = %q", name)
	}
	conn := connect(t, admin)
	var exists bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&exists); err != nil {
		t.Fatal("query pg_database failed")
	}
	if exists {
		t.Fatalf("database %s still exists after the cleanup", name)
	}
	t.Logf("migrated database %s is absent from pg_database after cleanup", name)
}

func TestNewHonorsPoolAndSessionOptions(t *testing.T) {
	admin := URL(t)
	separator := "?"
	if strings.Contains(admin, "?") {
		separator = "&"
	}
	t.Setenv(EnvTestDatabaseURL, admin+separator+"pool_max_conns=4&application_name=ownsand-dbtest")
	d := New(t)
	if maxConns := d.Pool.Stat().MaxConns(); maxConns != 4 {
		t.Errorf("child pool MaxConns = %d, want 4", maxConns)
	}
	var appName string
	if err := d.Pool.QueryRow(t.Context(), "SHOW application_name").Scan(&appName); err != nil {
		t.Fatal("read application_name failed")
	}
	if appName != "ownsand-dbtest" {
		t.Errorf("application_name = %q, want ownsand-dbtest", appName)
	}
	t.Logf("child pool MaxConns = %d, application_name = %q", d.Pool.Stat().MaxConns(), appName)
}
