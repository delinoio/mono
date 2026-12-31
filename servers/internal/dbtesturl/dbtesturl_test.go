// SPDX-License-Identifier: FSL-1.1-ALv2

package dbtesturl

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// isolatePGServiceEnv hides the ambient PostgreSQL service profile, TLS root
// certificate and port from pgx. pgx reads PGSERVICE, PGSERVICEFILE,
// PGSSLROOTCERT and PGPORT while it parses any URL, so a profile, a
// certificate path or a port list (for example PGPORT=5440,5441) in the
// caller's environment would fail these synthetic single-host fixtures that
// have no explicit port. pgx ignores an empty value. t.Setenv restores all
// four variables when the test ends.
// Callers must run serially because t.Setenv changes the process environment.
func isolatePGServiceEnv(t *testing.T) {
	t.Helper()
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGSERVICEFILE", "")
	t.Setenv("PGSSLROOTCERT", "")
	t.Setenv("PGPORT", "")
}

func TestChild(t *testing.T) { //nolint:paralleltest // Not parallel: isolatePGServiceEnv changes the process environment.
	isolatePGServiceEnv(t)
	const name = "fixture_test_0011223344556677"
	cases := []struct {
		label     string
		authority string
		path      string
		query     string
		wantHost  string
		wantPort  uint16
		wantApp   string
	}{
		{
			label: "TCP", authority: "postgres://u:p@127.0.0.1:5432",
			path: "/postgres", wantHost: "127.0.0.1", wantPort: 5432,
		},
		{
			label: "TCP without a path", authority: "postgresql://fixture@localhost",
			wantHost: "localhost",
		},
		{
			label: "TCP with database aliases", authority: "postgresql://fixture@localhost",
			path: "/", query: "dbname=x&database=y&z=1&a=b%20c+d", wantHost: "localhost",
		},
		{
			label: "socket in query", authority: "postgresql://fixture@",
			path: "/postgres", query: "host=%2Fvar%2Frun%2Fpostgresql&sslmode=disable",
			wantHost: "/var/run/postgresql",
		},
		{
			label: "socket in authority", authority: "postgresql://fixture@%2Fvar%2Frun%2Fpostgresql",
			path: "/postgres", query: "database=other&dbname=shadow&application_name=socket%20fixture&sslmode=disable",
			wantHost: "/var/run/postgresql", wantApp: "socket fixture",
		},
		{
			label: "escaped ASCII TCP host", authority: "postgresql://fixture@%6Cocalhost",
			path: "/postgres", wantHost: "localhost",
		},
		{
			label: "raw hash in a query value", authority: "postgresql://fixture@127.0.0.1:5432",
			path: "/postgres", query: "application_name=fixture#test", wantHost: "127.0.0.1", wantPort: 5432,
			wantApp: "fixture#test",
		},
		{
			label: "escaped hash in a query value", authority: "postgresql://fixture@127.0.0.1:5432",
			path: "/postgres", query: "application_name=fixture%23test", wantHost: "127.0.0.1", wantPort: 5432,
			wantApp: "fixture#test",
		},
		{
			label: "raw hash with an encoded socket", authority: "postgresql://fixture@%2Fvar%2Frun%2Fpostgresql",
			path: "/postgres", query: "application_name=fixture#test", wantHost: "/var/run/postgresql",
			wantApp: "fixture#test",
		},
		{
			label: "bracketed socket", authority: "postgres://u:p@[/var/run/postgresql]",
			path: "/postgres", query: "sslmode=disable", wantHost: "/var/run/postgresql",
		},
		{
			label: "bracketed socket without credentials", authority: "postgres://[/var/run/postgresql]",
			path: "/postgres", query: "application_name=a%20b", wantHost: "/var/run/postgresql",
			wantApp: "a b",
		},
		{
			label: "bracketed socket with a port and without a path", authority: "postgresql://u@[/var/run/postgresql]:5433",
			wantHost: "/var/run/postgresql", wantPort: 5433,
		},
		{
			label: "bracketed socket with a question mark", authority: "postgresql://u@[/run/pg?dir]",
			path: "/postgres", query: "sslmode=disable", wantHost: "/run/pg?dir",
		},
		{
			label: "socket with credentials and port", authority: "postgres://fixture:secret%2Fvalue@%2frun%2fpostgresql:5433",
			wantHost: "/run/postgresql", wantPort: 5433,
		},
	}

	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			admin := tc.authority + tc.path
			want := tc.authority + "/" + name + "?"
			if tc.query != "" {
				admin += "?" + tc.query
				want += tc.query + "&"
			}
			want += "dbname=" + name

			got, err := Child(admin, name)
			if err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Fatalf("Child() = %q, want %q", got, want)
			}
			cfg, err := pgconn.ParseConfig(got)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Database != name || cfg.Host != tc.wantHost {
				t.Fatalf("pgx selects host %q and database %q, want host %q and database %q", cfg.Host, cfg.Database, tc.wantHost, name)
			}
			if tc.wantPort != 0 && cfg.Port != tc.wantPort {
				t.Errorf("pgx selects port %d, want %d", cfg.Port, tc.wantPort)
			}
			if tc.wantApp != "" && cfg.RuntimeParams["application_name"] != tc.wantApp {
				t.Errorf("pgx selects application_name %q, want %q", cfg.RuntimeParams["application_name"], tc.wantApp)
			}
		})
	}
}

func TestChildErrorOmitsCredentials(t *testing.T) { //nolint:paralleltest // Not parallel: isolatePGServiceEnv changes the process environment.
	isolatePGServiceEnv(t)
	for _, admin := range []string{
		"postgresql://fixture:secret-pw@[::1",
		"postgresql://fixture:secret-pw@[/var/run/postgresql/postgres",
		"postgresql://fixture:secret-pw@%6Cocal%ZZhost/postgres",
		"mysql://fixture:secret-pw@localhost/postgres",
		"postgresql://fixture:secret-pw@primary.invalid:bad,standby.invalid/postgres",
		"postgresql://fixture:secret-pw@primary.invalid:5440,standby.invalid/%ZZ",
		"postgresql://fixture:secret-pw@local host:5432/%zz",
		"postgresql://fixture:secret-pw@%2Fvar%ZZrun/postgres",
		"postgresql://fixture:secret-pw@%2Fvar%2Frun/postgres?application_name=%ZZ",
	} {
		if _, err := Child(admin, "generated"); err == nil {
			t.Error("Child accepted a malformed URL")
		} else if strings.Contains(err.Error(), "secret-pw") || strings.Contains(err.Error(), "postgresql://") {
			t.Error("Child reported connection credentials or the admin URL")
		}
	}
}
