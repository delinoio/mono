// SPDX-License-Identifier: FSL-1.1-ALv2

package dbtest

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestCleanupDropsGeneratedDatabase(t *testing.T) {
	admin := URL(t)
	const applicationName = "accounts-dbtest"
	separator := "?"
	if strings.Contains(admin, "?") {
		separator = "&"
	}
	for _, tc := range []struct {
		name            string
		admin           string
		wantPoolOptions bool
	}{
		{name: "configured URL", admin: admin},
		{
			name:            "with pool and session options",
			admin:           admin + separator + "pool_max_conns=4&application_name=" + applicationName,
			wantPoolOptions: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(EnvTestDatabaseURL, tc.admin)
			var name string
			if !t.Run("create", func(t *testing.T) {
				d := New(t)
				if err := d.Pool.QueryRow(t.Context(), "SELECT current_database()").Scan(&name); err != nil {
					t.Fatalf("read the generated database name: %v", err)
				}
				if !strings.HasPrefix(name, "accounts_test_") {
					t.Fatalf("unexpected generated database name %q", name)
				}
				if !databaseExists(t, tc.admin, name) {
					t.Fatalf("database %s missing while the test runs", name)
				}
				var migrated bool
				if err := d.Pool.QueryRow(t.Context(), "SELECT to_regclass('billing_accounts') IS NOT NULL").Scan(&migrated); err != nil {
					t.Fatalf("check billing_accounts migration: %v", err)
				}
				if !migrated {
					t.Error("billing_accounts table is missing")
				}
				if tc.wantPoolOptions {
					if got := d.Pool.Stat().MaxConns(); got != 4 {
						t.Errorf("pool maximum connections = %d, want 4", got)
					}
					var got string
					if err := d.Pool.QueryRow(t.Context(), "SHOW application_name").Scan(&got); err != nil {
						t.Fatalf("read application_name: %v", err)
					}
					if got != applicationName {
						t.Errorf("application_name = %q, want %q", got, applicationName)
					}
					t.Logf("child pool MaxConns = %d, application_name = %q", d.Pool.Stat().MaxConns(), got)
				}
			}) {
				return
			}
			if databaseExists(t, tc.admin, name) {
				t.Fatalf("database %s still exists after cleanup", name)
			}
			t.Logf("migrated database %s is absent from pg_database after cleanup", name)
		})
	}
}

func databaseExists(t *testing.T, admin, name string) bool {
	t.Helper()
	ctx := context.Background()
	config, err := pgxpool.ParseConfig(admin)
	if err != nil {
		t.Fatal("parse the admin database configuration failed")
	}
	conn, err := pgx.ConnectConfig(ctx, config.ConnConfig)
	if err != nil {
		t.Fatal("connect to the admin database failed")
	}
	defer func() { _ = conn.Close(ctx) }()
	var exists bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&exists); err != nil {
		t.Fatalf("query pg_database: %v", err)
	}
	return exists
}

func TestFixtureMigrationModes(t *testing.T) {
	admin := URL(t)
	for _, tc := range []struct {
		name   string
		newURL func(testing.TB) string
		query  string
		want   bool
	}{
		{"version 1", func(t testing.TB) string { return NewURLAtVersion(t, 1) },
			"SELECT max(version_id) = 1 FROM goose_db_version WHERE is_applied", true},
		{"empty", NewEmptyURL, "SELECT to_regclass('goose_db_version') IS NOT NULL", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var name string
			if !t.Run("fixture", func(t *testing.T) {
				pool, err := pgxpool.New(t.Context(), tc.newURL(t))
				if err != nil {
					t.Fatal("open generated database failed")
				}
				defer pool.Close()
				if err := pool.QueryRow(t.Context(), "SELECT current_database()").Scan(&name); err != nil {
					t.Fatalf("read the generated database name: %v", err)
				}
				var got bool
				if err := pool.QueryRow(t.Context(), tc.query).Scan(&got); err != nil {
					t.Fatalf("check migration history in %s: %v", name, err)
				}
				if got != tc.want {
					t.Fatalf("migration check for %s = %t, want %t", name, got, tc.want)
				}
				t.Logf("database %s passed the %s migration check", name, tc.name)
			}) {
				return
			}
			if databaseExists(t, admin, name) {
				t.Fatalf("database %s still exists after cleanup", name)
			}
		})
	}
}
