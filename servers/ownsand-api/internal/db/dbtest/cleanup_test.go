// SPDX-License-Identifier: FSL-1.1-ALv2

package dbtest

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/internal/dbtesturl"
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

// withSessionOptions adds the options that
// TestNewHonorsPoolAndSessionOptions expects to the admin URL.
func withSessionOptions(admin string) string {
	return dbtesturl.AppendParams(admin, "pool_max_conns=4&application_name=ownsand-dbtest")
}

func TestWithSessionOptions(t *testing.T) {
	// Skip service lookup so parsing does not read the shell defaults.
	t.Setenv("PGSERVICE", "")

	for _, tc := range []struct{ admin, want string }{
		{
			admin: "postgresql://fixture:fake?pw@localhost/fixture",
			want:  "postgresql://fixture:fake?pw@localhost/fixture?",
		},
		{
			admin: "postgresql://fixture@[/run/pg?dir]/fixture",
			want:  "postgresql://fixture@[/run/pg?dir]/fixture?",
		},
		{
			admin: "postgresql://fixture@localhost/fixture?sslmode=disable&connect_timeout=1",
			want:  "postgresql://fixture@localhost/fixture?sslmode=disable&connect_timeout=1&",
		},
	} {
		got := withSessionOptions(tc.admin)
		if want := tc.want + "pool_max_conns=4&application_name=ownsand-dbtest"; got != want {
			t.Errorf("withSessionOptions(%q) = %q, want %q", tc.admin, got, want)
		}
		cfg, err := pgxpool.ParseConfig(got)
		if err != nil {
			t.Fatalf("pgxpool.ParseConfig(%q) error = %v", got, err)
		}
		if cfg.ConnConfig.Database != "fixture" {
			t.Errorf("%q: database = %q, want fixture", got, cfg.ConnConfig.Database)
		}
		if cfg.MaxConns != 4 {
			t.Errorf("%q: MaxConns = %d, want 4", got, cfg.MaxConns)
		}
		if name := cfg.ConnConfig.RuntimeParams["application_name"]; name != "ownsand-dbtest" {
			t.Errorf("%q: application_name = %q, want ownsand-dbtest", got, name)
		}
	}
}

func TestNewHonorsPoolAndSessionOptions(t *testing.T) {
	t.Setenv(EnvTestDatabaseURL, withSessionOptions(URL(t)))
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
