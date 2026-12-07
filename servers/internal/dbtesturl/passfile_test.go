// SPDX-License-Identifier: FSL-1.1-ALv2

package dbtesturl

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

const passfileChildName = "fixture_test_0011223344556677"

// writeAdminPassfile writes a synthetic passfile for the ambient PGPASSFILE of
// the test and hides the other ambient authentication settings.
func writeAdminPassfile(t *testing.T, content string) string {
	t.Helper()
	isolatePGServiceEnv(t)
	t.Setenv("PGPASSWORD", "")
	path := filepath.Join(t.TempDir(), "admin-pgpass")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal("write the admin passfile failed")
	}
	t.Setenv("PGPASSFILE", path)
	return path
}

func TestChildWithPassfile(t *testing.T) {
	const secret = "fake-admin-secret"
	cases := []struct {
		label        string
		admin        string
		passfile     string
		wantPassword string
		wantFile     bool
		wantHost     string
		wantPort     uint16
		wantApp      string
	}{
		{
			label:        "passfile scoped to the admin database",
			admin:        "postgres://fixture@127.0.0.1:5433/postgres?application_name=fixture%20app&sslmode=disable",
			passfile:     "127.0.0.1:5433:postgres:fixture:" + secret + "\n",
			wantPassword: secret, wantFile: true,
			wantHost: "127.0.0.1", wantPort: 5433, wantApp: "fixture app",
		},
		{
			label:        "wildcard line with another credential",
			admin:        "postgres://fixture@127.0.0.1:5433/postgres",
			passfile:     "127.0.0.1:5433:postgres:fixture:" + secret + "\n*:*:*:*:fake-wildcard-secret\n",
			wantPassword: secret, wantFile: true,
			wantHost: "127.0.0.1", wantPort: 5433,
		},
		{
			label:        "empty admin password with a wildcard credential",
			admin:        "postgres://fixture@127.0.0.1:5433/postgres",
			passfile:     "127.0.0.1:5433:postgres:fixture:\n*:*:*:*:fake-wildcard-secret\n",
			wantPassword: "", wantFile: true,
			wantHost: "127.0.0.1", wantPort: 5433,
		},
		{
			label:        "separator and escape characters in the password",
			admin:        "postgres://fixture@127.0.0.1:5433/postgres",
			passfile:     `127.0.0.1:5433:postgres:fixture:fake\:pass\\word` + "\n",
			wantPassword: `fake:pass\word`, wantFile: true,
			wantHost: "127.0.0.1", wantPort: 5433,
		},
		{
			label:        "Unix socket host",
			admin:        "postgres://fixture@%2Fvar%2Frun%2Fpostgresql/postgres?sslmode=disable",
			passfile:     "localhost:5432:postgres:fixture:" + secret + "\n",
			wantPassword: secret, wantFile: true,
			wantHost: "/var/run/postgresql", wantPort: 5432,
		},
		{
			label:        "explicit password",
			admin:        "postgres://fixture:fake-explicit@127.0.0.1:5433/postgres",
			passfile:     "127.0.0.1:5433:postgres:fixture:" + secret + "\n",
			wantPassword: "fake-explicit",
			wantHost:     "127.0.0.1", wantPort: 5433,
		},
		{
			label:    "no credential",
			admin:    "postgres://fixture@127.0.0.1:5433/postgres",
			passfile: "",
			wantHost: "127.0.0.1", wantPort: 5433,
		},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			writeAdminPassfile(t, tc.passfile)
			dir := t.TempDir()
			got, err := ChildWithPassfile(tc.admin, passfileChildName, dir)
			if err != nil {
				t.Fatalf("ChildWithPassfile failed: %v", err)
			}
			cfg, err := pgconn.ParseConfig(got)
			if err != nil {
				t.Fatal("the child URL is not a valid PostgreSQL URL")
			}
			if cfg.Database != passfileChildName || cfg.Host != tc.wantHost || cfg.Port != tc.wantPort ||
				cfg.User != "fixture" || cfg.RuntimeParams["application_name"] != tc.wantApp {
				t.Error("the child URL changed more than the database name")
			}
			if cfg.Password != tc.wantPassword {
				t.Error("the child URL does not resolve the password of the admin URL")
			}
			if tc.wantFile && tc.wantPassword != "" && strings.Contains(got, tc.wantPassword) {
				t.Error("the child URL contains the password")
			}
			files, err := filepath.Glob(filepath.Join(dir, "*"))
			if err != nil {
				t.Fatal("list the passfile directory failed")
			}
			if !tc.wantFile {
				if len(files) != 0 {
					t.Error("a passfile was written although the child URL resolves the password")
				}
				want, err := Child(tc.admin, passfileChildName)
				if err != nil || got != want {
					t.Error("the child URL differs from Child without a passfile")
				}
				return
			}
			if len(files) != 1 || !strings.Contains(got, "passfile=") {
				t.Fatal("expected exactly one passfile that the child URL references")
			}
			if runtime.GOOS != "windows" {
				info, err := os.Stat(files[0])
				if err != nil || info.Mode().Perm() != 0o600 {
					t.Error("the passfile is not private")
				}
			}
			// The directory owns the file: removing it removes the secret.
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal("remove the passfile directory failed")
			}
			if _, err := os.Stat(files[0]); !os.IsNotExist(err) {
				t.Error("the passfile outlived its directory")
			}
		})
	}
}

func TestChildWithPassfileKeepsPrimaryAndFallbackHosts(t *testing.T) {
	const secret = "fake-admin-secret"
	writeAdminPassfile(t, "db1.example.test:5433:postgres:fixture:"+secret+"\n")
	admin := "postgres://fixture@db1.example.test:5433,db2.example.test:5434/postgres?sslmode=require&target_session_attrs=read-write"
	got, err := ChildWithPassfile(admin, passfileChildName, t.TempDir())
	if err != nil {
		t.Fatalf("ChildWithPassfile failed: %v", err)
	}
	cfg, err := pgconn.ParseConfig(got)
	if err != nil {
		t.Fatal("the child URL is not a valid PostgreSQL URL")
	}
	if cfg.Password != secret || cfg.Host != "db1.example.test" || cfg.Port != 5433 ||
		len(cfg.Fallbacks) != 1 || cfg.Fallbacks[0].Host != "db2.example.test" || cfg.Fallbacks[0].Port != 5434 ||
		cfg.TLSConfig == nil || cfg.Fallbacks[0].TLSConfig == nil || cfg.ValidateConnect == nil {
		t.Error("the child URL changed the hosts, the ports, TLS or the session attributes")
	}
}

func TestChildWithPassfileOverridesTheAdminPassfileParameter(t *testing.T) {
	const secret = "fake-admin-secret"
	writeAdminPassfile(t, "")
	own := filepath.Join(t.TempDir(), "own-pgpass")
	if err := os.WriteFile(own, []byte("127.0.0.1:5433:postgres:fixture:"+secret+"\n*:*:*:*:fake-wildcard-secret\n"), 0o600); err != nil {
		t.Fatal("write the passfile failed")
	}
	admin := "postgres://fixture@127.0.0.1:5433/postgres?passfile=" + escapeQueryValue(own)
	got, err := ChildWithPassfile(admin, passfileChildName, t.TempDir())
	if err != nil {
		t.Fatalf("ChildWithPassfile failed: %v", err)
	}
	cfg, err := pgconn.ParseConfig(got)
	if err != nil || cfg.Password != secret {
		t.Error("the child URL does not resolve the password of the admin URL")
	}
}

func TestChildWithPassfileErrorsOmitSecrets(t *testing.T) {
	const secret = "fake-admin-secret"
	writeAdminPassfile(t, "127.0.0.1:5433:postgres:fixture:"+secret+"\n")
	admin := "postgres://fixture@127.0.0.1:5433/postgres"

	// A directory that does not exist makes the passfile write fail.
	_, err := ChildWithPassfile(admin, passfileChildName, filepath.Join(t.TempDir(), "missing"))
	if err == nil || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "127.0.0.1") || strings.Contains(err.Error(), "fixture@") {
		t.Errorf("want an error without credentials or hosts, got %v", err)
	}
	if _, err := ChildWithPassfile("mysql://fixture@127.0.0.1/x", passfileChildName, t.TempDir()); err == nil {
		t.Error("want an error for a URL that is not a PostgreSQL URL")
	}
}

func TestEscapeQueryValue(t *testing.T) {
	const raw = "/tmp/a b/c%d&e=f+g#h:i\\j"
	const want = "/tmp/a%20b/c%25d%26e%3Df%2Bg%23h%3Ai%5Cj"
	if got := escapeQueryValue(raw); got != want {
		t.Errorf("escapeQueryValue = %q, want %q", got, want)
	}
}

func TestChildWithPassfileHandlesPathsNeedingEscapes(t *testing.T) {
	const secret = "fake-admin-secret"
	writeAdminPassfile(t, "127.0.0.1:5433:postgres:fixture:"+secret+"\n")
	dir := filepath.Join(t.TempDir(), "dir with space & percent%")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Skip("the filesystem does not support this directory name")
	}
	got, err := ChildWithPassfile("postgres://fixture@127.0.0.1:5433/postgres", passfileChildName, dir)
	if err != nil {
		t.Fatalf("ChildWithPassfile failed: %v", err)
	}
	cfg, err := pgconn.ParseConfig(got)
	if err != nil || cfg.Password != secret {
		t.Error("the child URL does not resolve the password through an escaped passfile path")
	}
}
