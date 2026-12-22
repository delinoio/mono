// SPDX-License-Identifier: FSL-1.1-ALv2

package dbtest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/internal/dbtesturl"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
)

func TestNewURLDropsDatabaseOnCleanup(t *testing.T) {
	admin := URL(t)
	t.Run("configured URL", func(t *testing.T) {
		checkDatabaseLifecycle(t, admin, false)
	})
	t.Run("pool options", func(t *testing.T) {
		checkDatabaseLifecycle(t, withTestPoolOptions(admin), true)
	})
}

func withTestPoolOptions(admin string) string {
	const options = "pool_max_conns=4&application_name=sandrun-dbtest"
	return dbtesturl.AppendParams(admin, options)
}

func TestWithTestPoolOptions(t *testing.T) {
	const tcpURL = "postgres://fixture@127.0.0.1:1/postgres"
	const socketURL = "postgresql://fixture@%2Fvar%2Frun%2Fpostgresql/postgres"
	const options = "pool_max_conns=4&application_name=sandrun-dbtest"
	for _, tc := range []struct {
		name           string
		admin          string
		want           string
		wantHost       string
		wantSearchPath string
	}{
		{
			name:     "no query",
			admin:    tcpURL,
			want:     tcpURL + "?" + options,
			wantHost: "127.0.0.1",
		},
		{
			name:     "empty query",
			admin:    tcpURL + "?",
			want:     tcpURL + "?" + options,
			wantHost: "127.0.0.1",
		},
		{
			name:     "trailing ampersand",
			admin:    tcpURL + "?sslmode=disable&",
			want:     tcpURL + "?sslmode=disable&" + options,
			wantHost: "127.0.0.1",
		},
		{
			name:     "populated query",
			admin:    tcpURL + "?sslmode=disable",
			want:     tcpURL + "?sslmode=disable&" + options,
			wantHost: "127.0.0.1",
		},
		{
			name:           "question mark in query value",
			admin:          tcpURL + "?search_path=fixture?",
			want:           tcpURL + "?search_path=fixture?&" + options,
			wantHost:       "127.0.0.1",
			wantSearchPath: "fixture?",
		},
		{
			name:     "encoded socket authority",
			admin:    socketURL + "?",
			want:     socketURL + "?" + options,
			wantHost: "/var/run/postgresql",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := withTestPoolOptions(tc.admin)
			if got != tc.want {
				t.Fatalf("URL = %q, want %q", got, tc.want)
			}
			config, err := pgxpool.ParseConfig(got)
			if err != nil {
				t.Fatalf("parse fixture URL: %v", err)
			}
			if config.MaxConns != 4 {
				t.Errorf("MaxConns = %d, want 4", config.MaxConns)
			}
			if host := config.ConnConfig.Host; host != tc.wantHost {
				t.Errorf("host = %q, want %q", host, tc.wantHost)
			}
			if appName := config.ConnConfig.RuntimeParams["application_name"]; appName != "sandrun-dbtest" {
				t.Errorf("application_name = %q, want sandrun-dbtest", appName)
			}
			if tc.wantSearchPath != "" {
				if searchPath := config.ConnConfig.RuntimeParams["search_path"]; searchPath != tc.wantSearchPath {
					t.Errorf("search_path = %q, want %q", searchPath, tc.wantSearchPath)
				}
			}
		})
	}
}

// Each phase of the lifecycle check owns its deadline. The fixture waits for a
// slot, creates and migrates the database, and drops it in a cleanup, all
// before the surrounding phases can run, so a deadline that starts earlier can
// expire while the fixture is still working.
const (
	childQueryTimeout  = time.Minute
	adminVerifyTimeout = 30 * time.Second
)

func checkDatabaseLifecycle(t *testing.T, admin string, checkPoolOptions bool) {
	t.Helper()
	t.Setenv(EnvTestDatabaseURL, admin)

	var name string
	if !t.Run("fixture", func(t *testing.T) {
		url := NewURL(t)
		// Start the child deadline after NewURL returns so that slot admission,
		// database creation and migration do not consume it.
		ctx, cancel := context.WithTimeout(context.Background(), childQueryTimeout)
		defer cancel()
		d, err := db.Open(ctx, url)
		if err != nil {
			t.Fatal("connect to the child database failed")
		}
		defer d.Close()
		var migrated bool
		if err := d.Pool.QueryRow(ctx, "SELECT current_database(), to_regclass('organizations') IS NOT NULL").Scan(&name, &migrated); err != nil {
			t.Fatalf("read the child database name and schema: %v", err)
		}
		if !migrated {
			t.Fatal("child database has no organizations table")
		}
		if checkPoolOptions {
			if maxConns := d.Pool.Config().MaxConns; maxConns != 4 {
				t.Errorf("child pool MaxConns = %d, want 4", maxConns)
			}
			var applicationName string
			if err := d.Pool.QueryRow(ctx, "SHOW application_name").Scan(&applicationName); err != nil {
				t.Fatalf("show application_name: %v", err)
			}
			if applicationName != "sandrun-dbtest" {
				t.Errorf("application_name = %q, want sandrun-dbtest", applicationName)
			}
			t.Logf("child pool MaxConns = %d, application_name = %q", d.Pool.Config().MaxConns, applicationName)
		}
	}) {
		return
	}
	if !strings.HasPrefix(name, "sandrun_test_") {
		t.Fatalf("unexpected generated database name %q", name)
	}

	// The child subtest and its drop cleanup have finished. Give the catalog
	// check its own deadline that is not derived from the child context.
	adminCtx, adminCancel := context.WithTimeout(context.Background(), adminVerifyTimeout)
	defer adminCancel()
	config, err := pgxpool.ParseConfig(admin)
	if err != nil {
		t.Fatal("parse the admin database configuration failed")
	}
	conn, err := pgx.ConnectConfig(adminCtx, config.ConnConfig)
	if err != nil {
		t.Fatal("connect to the admin database failed")
	}
	defer func() { _ = conn.Close(adminCtx) }()
	var exists bool
	if err := conn.QueryRow(adminCtx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&exists); err != nil {
		t.Fatal("query pg_database failed")
	}
	if exists {
		t.Fatalf("database %s still exists after cleanup", name)
	}
	t.Logf("migrated database %s is absent from pg_database after cleanup", name)
}
