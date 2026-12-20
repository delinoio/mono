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

// Not parallel: t.Setenv clears the libpq service variables for the whole
// process, and Go rejects t.Setenv in a parallel test or subtest. pgx reads
// PGSERVICE and PGSERVICEFILE while it parses even a fixture URL that names
// no service, so a developer or CI shell that sets them to a missing profile
// would otherwise fail the parse and hide what this test checks. An empty
// value counts as unset for pgx. The parse needs no network or database.
func TestPoolOptionQuerySeparators(t *testing.T) { //nolint:paralleltest // Not parallel: t.Setenv, see the comment above.
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGSERVICEFILE", "")
	const options = "pool_max_conns=4&application_name=accounts-dbtest"
	for _, tc := range []struct {
		name string
		base string
	}{
		{"no query", "postgres://u:p@localhost:5432/db"},
		{"empty query", "postgres://u:p@localhost:5432/db?"},
		{"populated query", "postgres://u:p@localhost:5432/db?sslmode=disable"},
		{"trailing ampersand", "postgres://u:p@localhost:5432/db?sslmode=disable&"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := dbtesturl.AppendParams(tc.base, options)
			if !strings.HasPrefix(got, tc.base) {
				t.Errorf("AppendParams changed the existing bytes: %q", got)
			}
			if strings.Contains(got, "&&") || strings.Contains(got, "?&") {
				t.Errorf("AppendParams produced an empty query pair: %q", got)
			}
			config, err := pgxpool.ParseConfig(got)
			if err != nil {
				t.Fatalf("parse the URL failed: %v", err)
			}
			if config.MaxConns != 4 {
				t.Errorf("MaxConns = %d, want 4", config.MaxConns)
			}
			if got := config.ConnConfig.RuntimeParams["application_name"]; got != "accounts-dbtest" {
				t.Errorf("application_name = %q, want accounts-dbtest", got)
			}
		})
	}
}

func TestCleanupDropsGeneratedDatabase(t *testing.T) {
	admin := URL(t)
	const applicationName = "accounts-dbtest"
	for _, tc := range []struct {
		name            string
		admin           string
		wantPoolOptions bool
	}{
		{name: "configured URL", admin: admin},
		{
			name:            "with pool and session options",
			admin:           dbtesturl.AppendParams(admin, "pool_max_conns=4&application_name="+applicationName),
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

// Not parallel: t.Setenv, see TestPoolOptionQuerySeparators. The parse needs no
// network or database.
func TestWithMinPoolConns(t *testing.T) { //nolint:paralleltest // Not parallel: t.Setenv, see the comment above.
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGSERVICEFILE", "")
	const base = "postgres://u:p@localhost:5432/db?sslmode=disable"
	// pgx derives the default pool limit from the CPU count (at least four), so
	// the expectation reads it from the parsed default instead of hard-coding a
	// value that only holds on one machine.
	defaultConfig, err := pgxpool.ParseConfig(base)
	if err != nil {
		t.Fatalf("parse the default URL failed: %v", err)
	}
	defaultMaxConns := defaultConfig.MaxConns
	for _, tc := range []struct {
		name string
		url  string
		min  int
		want int32
	}{
		{"one connection rises to two", base + "&pool_max_conns=1", 2, 2},
		{"higher limit stays", base + "&pool_max_conns=4", 2, 4},
		{"equal limit stays", base + "&pool_max_conns=2", 2, 2},
		{"unset limit keeps the pgx default", base, 2, defaultMaxConns},
		{"zero minimum keeps one connection", base + "&pool_max_conns=1", 0, 1},
		{"a later pool_max_conns of the URL is overridden", base + "&pool_max_conns=1&application_name=a", 3, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := WithMinPoolConns(tc.url, tc.min)
			if err != nil {
				t.Fatalf("WithMinPoolConns failed: %v", err)
			}
			if !strings.HasPrefix(got, tc.url) {
				t.Errorf("WithMinPoolConns changed the existing bytes: %q", got)
			}
			config, err := pgxpool.ParseConfig(got)
			if err != nil {
				t.Fatalf("parse the URL failed: %v", err)
			}
			if config.MaxConns != tc.want {
				t.Errorf("MaxConns = %d, want %d", config.MaxConns, tc.want)
			}
			if got := config.ConnConfig.RuntimeParams["application_name"]; strings.Contains(tc.url, "application_name") && got != "a" {
				t.Errorf("application_name = %q, want a", got)
			}
		})
	}
	t.Run("invalid URL error omits the URL", func(t *testing.T) {
		const secret = "hunter2"
		_, err := WithMinPoolConns("postgres://u:"+secret+"@localhost:5432/db?pool_max_conns=notanumber", 2)
		if err == nil {
			t.Fatal("WithMinPoolConns accepted an invalid pool_max_conns")
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error leaks the URL: %v", err)
		}
	})
}
