// SPDX-License-Identifier: FSL-1.1-ALv2

package dbtest

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/internal/dbtesturl"
)

// isolatePGEnv hides the ambient PostgreSQL service profile and TLS root
// certificate from pgx. pgx reads PGSERVICE, PGSERVICEFILE and PGSSLROOTCERT
// while it parses even a fixture URL that names no service and sets
// sslmode=disable, so a developer or CI shell that points them at a missing
// profile or CA file would otherwise fail the parse and hide what the test
// checks. An empty value counts as unset for pgx. t.Setenv restores all three
// variables when the test ends.
// Not parallel: t.Setenv clears these variables for the whole process, and Go
// rejects t.Setenv in a parallel test or subtest. The parse needs no network
// or database.
func isolatePGEnv(t *testing.T) {
	t.Helper()
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGSERVICEFILE", "")
	t.Setenv("PGSSLROOTCERT", "")
}

// Not parallel: isolatePGEnv uses t.Setenv.
func TestPoolOptionQuerySeparators(t *testing.T) { //nolint:paralleltest // Not parallel: t.Setenv, see isolatePGEnv.
	isolatePGEnv(t)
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

// databaseProbeTimeout bounds the connection and the query of one existence
// check together. databaseProbeCloseTimeout bounds the connection cleanup.
const (
	databaseProbeTimeout      = 30 * time.Second
	databaseProbeCloseTimeout = 5 * time.Second
)

func databaseExists(t *testing.T, admin, name string) bool {
	t.Helper()
	config, err := pgxpool.ParseConfig(admin)
	if err != nil {
		t.Fatal("parse the admin database configuration failed")
	}
	exists, err := probeDatabase(t.Context(), config.ConnConfig, name, databaseProbeTimeout)
	if err != nil {
		t.Fatal(err)
	}
	return exists
}

// probeDatabase reports whether pg_database lists name, within budget.
func probeDatabase(ctx context.Context, config *pgx.ConnConfig, name string, budget time.Duration) (bool, error) {
	probeCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	conn, err := pgx.ConnectConfig(probeCtx, config)
	if err != nil {
		return false, probeError("connect to the admin database", err)
	}
	defer func() {
		closeCtx, cancelClose := context.WithTimeout(context.WithoutCancel(ctx), databaseProbeCloseTimeout)
		defer cancelClose()
		_ = conn.Close(closeCtx)
	}()
	var exists bool
	if err := conn.QueryRow(probeCtx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&exists); err != nil {
		return false, probeError("query pg_database", err)
	}
	return exists, nil
}

// probeError names the failed operation. It omits the driver text, which can
// hold the URL, the user or the host.
func probeError(operation string, err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s: %w", operation, context.DeadlineExceeded)
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return fmt.Errorf("%s failed with SQLSTATE %s", operation, pgErr.Code)
	}
	return fmt.Errorf("%s failed", operation)
}

// Not parallel: isolatePGEnv uses t.Setenv. The synthetic server needs no
// database.
func TestProbeDatabaseStalledServer(t *testing.T) { //nolint:paralleltest // Not parallel: t.Setenv, see isolatePGEnv.
	isolatePGEnv(t)
	for _, tc := range []struct {
		name string
		// ready makes the server complete the startup, so that the query
		// stalls instead of the connection.
		ready     bool
		operation string
	}{
		{name: "connect", operation: "connect to the admin database"},
		{name: "query", ready: true, operation: "query pg_database"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			address := stalledPostgres(t, tc.ready)
			config, err := pgx.ParseConfig("postgres://probe-user:probe-secret@" + address + "/db?sslmode=disable")
			if err != nil {
				t.Fatal("parse the synthetic database configuration failed")
			}
			// The outer deadline keeps a probe without its own budget from
			// hanging the package.
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			start := time.Now()
			_, err = probeDatabase(ctx, config, "accounts_test_stalled", time.Second)
			if elapsed := time.Since(start); elapsed > 10*time.Second {
				t.Errorf("probe took %v, want about its one second budget", elapsed)
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("probe error = %v, want context.DeadlineExceeded", err)
			}
			if want := tc.operation + ": " + context.DeadlineExceeded.Error(); err.Error() != want {
				t.Errorf("probe error = %q, want %q", err, want)
			}
		})
	}
}

// stalledPostgres listens on loopback and never answers. With ready, it first
// accepts the startup of a connection and then answers no query.
func stalledPostgres(t *testing.T, ready bool) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen for the synthetic server: %v", err)
	}
	done := make(chan struct{})
	var conns []net.Conn
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			conns = append(conns, conn)
			if !ready || len(conns) > 1 {
				continue
			}
			backend := pgproto3.NewBackend(conn, conn)
			if _, err := backend.ReceiveStartupMessage(); err != nil {
				continue
			}
			backend.Send(&pgproto3.AuthenticationOk{})
			backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
			_ = backend.Flush()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
		for _, conn := range conns {
			_ = conn.Close()
		}
	})
	return listener.Addr().String()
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

// Not parallel: isolatePGEnv uses t.Setenv. The parse needs no network or
// database.
func TestWithMinPoolConns(t *testing.T) { //nolint:paralleltest // Not parallel: t.Setenv, see isolatePGEnv.
	isolatePGEnv(t)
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
