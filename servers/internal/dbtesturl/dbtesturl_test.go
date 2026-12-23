// SPDX-License-Identifier: FSL-1.1-ALv2

package dbtesturl

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// isolatePGServiceEnv hides the ambient PostgreSQL service profile, TLS root
// certificate and port from pgx. pgx reads PGSERVICE, PGSERVICEFILE,
// PGSSLROOTCERT and PGPORT while it parses any URL, so a profile, a
// certificate path or a port list (for example PGPORT=5440,5441) in the
// caller's environment would fail these synthetic single-host fixtures that
// have no explicit port. pgx ignores an empty value. t.Setenv restores all
// four variables when the test ends.
// Not parallel: t.Setenv forbids t.Parallel, and this package is outside the
// paralleltest list in .golangci.yml.
func isolatePGServiceEnv(t *testing.T) {
	t.Helper()
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGSERVICEFILE", "")
	t.Setenv("PGSSLROOTCERT", "")
	t.Setenv("PGPORT", "")
}

func TestChild(t *testing.T) {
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

// TestChildBracketedSocket checks that the original socket host, the generated
// database and the original sslmode all reach pgx. It opens no connection.
func TestChildBracketedSocket(t *testing.T) {
	isolatePGServiceEnv(t)
	const name = "fixture_test_0011223344556677"
	got, err := Child("postgres://u:p@[/var/run/postgresql]/postgres?sslmode=disable", name)
	if err != nil {
		t.Fatal(err)
	}
	want := "postgres://u:p@[/var/run/postgresql]/" + name + "?sslmode=disable&dbname=" + name
	if got != want {
		t.Fatalf("Child() = %q, want %q", got, want)
	}
	cfg, err := pgconn.ParseConfig(got)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host != "/var/run/postgresql" || cfg.Database != name || cfg.TLSConfig != nil {
		t.Fatalf("pgx selects host %q, database %q and TLS %v, want /var/run/postgresql, %q and no TLS", cfg.Host, cfg.Database, cfg.TLSConfig != nil, name)
	}
}

func TestChildBracketedHostList(t *testing.T) {
	isolatePGServiceEnv(t)
	const name = "fixture_test_0011223344556677"
	got, err := Child("postgresql://u:p@[/var/run/postgresql]:5433,standby.invalid:5434/postgres?sslmode=disable", name)
	if err != nil {
		t.Fatal(err)
	}
	want := "postgresql://u:p@[/var/run/postgresql]:5433,standby.invalid:5434/" + name + "?sslmode=disable&dbname=" + name
	if got != want {
		t.Fatalf("Child() = %q, want %q", got, want)
	}
	cfg, err := pgconn.ParseConfig(got)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host != "/var/run/postgresql" || cfg.Port != 5433 || len(cfg.Fallbacks) != 1 || cfg.Fallbacks[0].Host != "standby.invalid" || cfg.Database != name {
		t.Fatalf("pgx selects %s:%d with %d fallbacks and database %q", cfg.Host, cfg.Port, len(cfg.Fallbacks), cfg.Database)
	}
}

func TestChildQuerySeparators(t *testing.T) {
	isolatePGServiceEnv(t)
	const name = "fixture_test_0011223344556677"
	for _, transport := range []struct {
		label     string
		authority string
		host      string
	}{
		{"TCP", "postgresql://fixture@127.0.0.1:5432", "127.0.0.1"},
		{"encoded socket", "postgresql://fixture@%2Fvar%2Frun%2Fpostgresql", "/var/run/postgresql"},
	} {
		t.Run(transport.label, func(t *testing.T) {
			for _, tc := range []struct {
				label     string
				suffix    string
				wantQuery string
				wantApp   string
			}{
				{
					label:     "trailing separator",
					suffix:    "?dbname=first&database=second&sslmode=disable&application_name=a%26b&",
					wantQuery: "dbname=first&database=second&sslmode=disable&application_name=a%26b&",
					wantApp:   "a&b",
				},
				{
					label:     "trailing encoded ampersand",
					suffix:    "?application_name=a%26",
					wantQuery: "application_name=a%26&",
					wantApp:   "a&",
				},
				{label: "no query"},
				{label: "bare question mark", suffix: "?"},
			} {
				t.Run(tc.label, func(t *testing.T) {
					admin := transport.authority + "/postgres" + tc.suffix
					if _, err := pgconn.ParseConfig(admin); err != nil {
						t.Fatalf("pgx rejected the admin URL: %v", err)
					}
					child, err := Child(admin, name)
					if err != nil {
						t.Fatal(err)
					}
					want := transport.authority + "/" + name + "?" + tc.wantQuery + "dbname=" + name
					if child != want {
						t.Fatalf("Child() = %q, want %q", child, want)
					}
					cfg, err := pgconn.ParseConfig(child)
					if err != nil {
						t.Fatalf("pgx rejected the child URL: %v", err)
					}
					if cfg.Host != transport.host || cfg.Database != name {
						t.Errorf("pgx selects host %q and database %q, want host %q and database %q", cfg.Host, cfg.Database, transport.host, name)
					}
					if app := cfg.RuntimeParams["application_name"]; tc.wantApp != "" && app != tc.wantApp {
						t.Errorf("pgx selects application_name %q, want %q", app, tc.wantApp)
					}
				})
			}
		})
	}
}

func TestChildHostList(t *testing.T) {
	isolatePGServiceEnv(t)
	const name = "fixture_test_0011223344556677"
	const settings = "sslmode=require&target_session_attrs=read-write&connect_timeout=5&pool_max_conns=4&application_name=fixture%20test"
	for _, tc := range []struct {
		label       string
		authority   string
		database    string
		standbyPort uint16
	}{
		{"mixed ports with a path database", "primary.invalid:5440,standby.invalid", "", 5432},
		{"mixed ports with query database aliases", "primary.invalid:5440,standby.invalid", "&dbname=shadow&database=other", 5432},
		{"explicit ports", "primary.invalid:5440,standby.invalid:5441", "", 5441},
	} {
		t.Run(tc.label, func(t *testing.T) {
			authority := "postgresql://fixture:secret%2Fvalue@" + tc.authority
			query := settings + tc.database
			got, err := Child(authority+"/postgres?"+query, name)
			if err != nil {
				t.Fatal(err)
			}
			want := authority + "/" + name + "?" + query + "&dbname=" + name
			if got != want {
				t.Fatalf("Child() = %q, want %q", got, want)
			}

			pool, err := pgxpool.ParseConfig(got)
			if err != nil {
				t.Fatal(err)
			}
			cfg := pool.ConnConfig
			if cfg.Database != name || cfg.Host != "primary.invalid" || cfg.Port != 5440 {
				t.Fatalf("pgx selects %s:%d/%s, want primary.invalid:5440/%s", cfg.Host, cfg.Port, cfg.Database, name)
			}
			if len(cfg.Fallbacks) != 1 || cfg.Fallbacks[0].Host != "standby.invalid" || cfg.Fallbacks[0].Port != tc.standbyPort {
				t.Fatalf("pgx does not select standby.invalid:%d as its only fallback", tc.standbyPort)
			}
			if cfg.TLSConfig == nil || cfg.Fallbacks[0].TLSConfig == nil {
				t.Error("pgx does not require TLS for both hosts")
			}
			if cfg.ValidateConnect == nil || reflect.ValueOf(cfg.ValidateConnect).Pointer() != reflect.ValueOf(pgconn.ValidateConnectTargetSessionAttrsReadWrite).Pointer() {
				t.Error("pgx does not require a read-write session")
			}
			if cfg.ConnectTimeout != 5*time.Second || pool.MaxConns != 4 || cfg.RuntimeParams["application_name"] != "fixture test" {
				t.Errorf("pgx selects connect_timeout=%s, pool_max_conns=%d, application_name=%q", cfg.ConnectTimeout, pool.MaxConns, cfg.RuntimeParams["application_name"])
			}
		})
	}
}

func TestChildErrorOmitsCredentials(t *testing.T) {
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

func TestAppendParams(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, in, want string }{
		{"no query", "postgres://h/db", "postgres://h/db?a=1"},
		{"empty query", "postgres://h/db?", "postgres://h/db?a=1"},
		{"populated query", "postgres://h/db?x=y", "postgres://h/db?x=y&a=1"},
		{"trailing ampersand", "postgres://h/db?x=y&", "postgres://h/db?x=y&a=1"},
		{"bracketed socket without a query", "postgres://u:p@[/var/run/postgresql]/db", "postgres://u:p@[/var/run/postgresql]/db?a=1"},
		{"bracketed socket without a path", "postgres://[/var/run/postgresql]", "postgres://[/var/run/postgresql]?a=1"},
		{"bracketed socket with a question mark", "postgres://[/run/pg?dir]/db", "postgres://[/run/pg?dir]/db?a=1"},
		{"bracketed socket with a query", "postgres://[/run/pg]/db?x=y", "postgres://[/run/pg]/db?x=y&a=1"},
		{
			"userinfo question mark without a query",
			"postgres://fixture_user:fake?fixture@localhost:5432/fixture_db",
			"postgres://fixture_user:fake?fixture@localhost:5432/fixture_db?a=1",
		},
		{
			"userinfo question mark with an empty query",
			"postgres://fixture_user:fake?fixture@localhost:5432/fixture_db?",
			"postgres://fixture_user:fake?fixture@localhost:5432/fixture_db?a=1",
		},
		{
			"userinfo question mark with a populated query",
			"postgres://fixture_user:fake?fixture@localhost:5432/fixture_db?x=y",
			"postgres://fixture_user:fake?fixture@localhost:5432/fixture_db?x=y&a=1",
		},
		{
			"userinfo question mark with a trailing ampersand",
			"postgres://fixture_user:fake?fixture@localhost:5432/fixture_db?x=y&",
			"postgres://fixture_user:fake?fixture@localhost:5432/fixture_db?x=y&a=1",
		},
		{
			"userinfo question mark without a path",
			"postgresql://fixture_user:fake?fixture@localhost",
			"postgresql://fixture_user:fake?fixture@localhost?a=1",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := AppendParams(tc.in, "a=1"); got != tc.want {
				t.Errorf("AppendParams(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestAppendParamsKeepsUserinfoQuestionMark parses the result with pgx to prove
// the requested settings reach the connection config and the '?' stays in the
// synthetic password. It opens no database connection.
func TestAppendParamsKeepsUserinfoQuestionMark(t *testing.T) {
	isolatePGServiceEnv(t)
	const base = "postgres://fixture_user:fake?fixture@localhost:5432/fixture_db"
	for _, in := range []string{base, base + "?", base + "?sslmode=disable", base + "?sslmode=disable&"} {
		got := AppendParams(in, "pool_max_conns=4&application_name=fixture-app")
		if !strings.HasPrefix(got, in) {
			t.Errorf("AppendParams(%q) changed the existing bytes: %q", in, got)
		}
		config, err := pgxpool.ParseConfig(got)
		if err != nil {
			t.Fatalf("parse %q failed: %v", got, err)
		}
		if config.ConnConfig.Database != "fixture_db" {
			t.Errorf("%q database = %q, want fixture_db", got, config.ConnConfig.Database)
		}
		if config.ConnConfig.Password != "fake?fixture" {
			t.Errorf("%q password changed", got)
		}
		if config.MaxConns != 4 {
			t.Errorf("%q pool_max_conns = %d, want 4", got, config.MaxConns)
		}
		if app := config.ConnConfig.RuntimeParams["application_name"]; app != "fixture-app" {
			t.Errorf("%q application_name = %q, want fixture-app", got, app)
		}
	}
}

func TestSplitQuery(t *testing.T) {
	cases := []struct {
		url, base, query string
		hasQuery         bool
	}{
		{url: "postgres://u@localhost/db", base: "postgres://u@localhost/db"},
		{url: "postgres://u@localhost/db?", base: "postgres://u@localhost/db", hasQuery: true},
		{url: "postgres://u@localhost?a=1&b=?#", base: "postgres://u@localhost", query: "a=1&b=?#", hasQuery: true},
		{url: "postgres://u:fake?pw=1&x@localhost/db?a=1", base: "postgres://u:fake?pw=1&x@localhost/db", query: "a=1", hasQuery: true},
		{url: "postgres://u:fake?pw@localhost/db", base: "postgres://u:fake?pw@localhost/db"},
		{url: "postgres://u@[/run/pg?dir]/db?a=%20+", base: "postgres://u@[/run/pg?dir]/db", query: "a=%20+", hasQuery: true},
		{url: "postgres://u@[/run/pg?dir],other:5433/db", base: "postgres://u@[/run/pg?dir],other:5433/db"},
	}
	for _, tc := range cases {
		base, query, hasQuery := SplitQuery(tc.url)
		if base != tc.base || query != tc.query || hasQuery != tc.hasQuery {
			t.Errorf("SplitQuery(%q) = %q, %q, %t; want %q, %q, %t",
				tc.url, base, query, hasQuery, tc.base, tc.query, tc.hasQuery)
		}
	}
}
