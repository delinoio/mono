// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"github.com/delinoio/mono/servers/accounts-api/internal/db"
	"github.com/delinoio/mono/servers/accounts-api/internal/db/dbtest"
)

func discard() *slog.Logger { return slog.New(slog.NewJSONHandler(io.Discard, nil)) }

func TestOpenRejectsMalformedURLWithoutEchoingIt(t *testing.T) {
	_, err := db.Open(context.Background(), "postgres://user:hunter2@127.0.0.1:5432/x?sslmode=bogus")
	if err == nil {
		t.Fatal("Open accepted a malformed URL")
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("error %q contains the password", err)
	}
}

func TestOpenSucceedsWithUnreachableDatabase(t *testing.T) {
	// Skip pgx service lookup so the fixture does not require a local service file.
	t.Setenv("PGSERVICE", "")

	// Verify that Open creates the pool even when the loopback port refuses connections.
	d, err := db.Open(context.Background(), "postgres://user@127.0.0.1:1/none?connect_timeout=1")
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	d.Close()
}

func TestOpenRejectsNonPositiveHealthCheckPeriod(t *testing.T) {
	// Skip pgx service lookup so the fixture does not require a local service file.
	t.Setenv("PGSERVICE", "")

	const want = "DATABASE_URL pool_health_check_period must be greater than zero"
	for _, period := range []string{"0", "0s", "-1s", "-1m"} {
		t.Run(period, func(t *testing.T) {
			// pgxpool panics in a background goroutine when it starts the health
			// check with such a period, so a regression crashes the test binary.
			url := "postgres://user:hunter2@127.0.0.1:1/none?connect_timeout=1&pool_health_check_period=" + period
			d, err := db.Open(context.Background(), url)
			if d != nil {
				d.Close()
				t.Fatal("Open returned a pool for a non-positive health check period")
			}
			if err == nil || err.Error() != want {
				t.Fatalf("Open error = %v, want %q", err, want)
			}
			if errors.Unwrap(err) != nil {
				t.Error("Open error wraps the parser error")
			}
			if strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "127.0.0.1") {
				t.Errorf("error %q contains the URL", err)
			}
		})
	}
}

func TestOpenKeepsPositiveAndDefaultHealthCheckPeriod(t *testing.T) {
	t.Setenv("PGSERVICE", "")

	for _, params := range []string{"", "&pool_health_check_period=30s"} {
		d, err := db.Open(context.Background(), "postgres://user@127.0.0.1:1/none?connect_timeout=1"+params)
		if err != nil {
			t.Fatalf("Open(%q) error = %v", params, err)
		}
		d.Close()
	}
}

func TestOpenWithDirectIgnoresDirectHealthCheckPeriod(t *testing.T) {
	t.Setenv("PGSERVICE", "")

	// The direct URL opens no pool, so its pool options do not start a health check.
	d, err := db.OpenWithDirect(context.Background(), "postgres://user@127.0.0.1:1/none?connect_timeout=1",
		"postgres://user@127.0.0.1:1/none?connect_timeout=1&pool_health_check_period=0s")
	if err != nil {
		t.Fatalf("OpenWithDirect() error = %v", err)
	}
	d.Close()
}

func TestOpenWithDirectRejectsMalformedDirectURLWithoutEchoingIt(t *testing.T) {
	_, err := db.OpenWithDirect(context.Background(), "postgres://user@127.0.0.1:1/none",
		"postgres://user:hunter2@127.0.0.1:5432/x?sslmode=bogus")
	if err == nil {
		t.Fatal("OpenWithDirect accepted a malformed direct URL")
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("error %q contains the password", err)
	}
}

func TestMigrateUsesDirectURL(t *testing.T) {
	// Not parallel: the service-backed case sets PGSERVICEFILE, which
	// t.Setenv forbids in a parallel test.
	tests := []struct {
		name    string
		service bool
	}{
		{name: "explicit URL"},
		{name: "service-backed URL", service: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			explicit := dbtest.NewEmptyURL(t)
			direct := explicit
			if tc.service {
				// The service file holds the whole fixture connection and the
				// direct URL names only the service, so the migrations reach the
				// fixture database only if the service settings are preserved.
				direct = writeFixtureService(t, explicit)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()

			// The pool URL has an explicit unreachable host and port, so the
			// migrations can only succeed through the direct URL.
			d, err := db.OpenWithDirect(ctx, "postgres://user@127.0.0.1:1/none?connect_timeout=1", direct)
			if err != nil {
				t.Fatalf("OpenWithDirect() error = %v", err)
			}
			defer d.Close()
			if err := d.Migrate(ctx, discard()); err != nil {
				t.Fatalf("Migrate() error = %v", err)
			}

			// Verify through the explicit URL of the same database.
			check, err := db.Open(ctx, explicit)
			if err != nil {
				t.Fatalf("open direct database: %v", err)
			}
			defer check.Close()
			want := embeddedMigrationVersions(t)
			var applied int
			if err := check.Pool.QueryRow(ctx, "SELECT count(DISTINCT version_id) FROM goose_db_version WHERE version_id > 0 AND is_applied").Scan(&applied); err != nil {
				t.Fatalf("read applied migrations: %v", err)
			}
			if applied != len(want) {
				t.Fatalf("applied migrations = %d, want %d", applied, len(want))
			}
		})
	}
}

// sslMode reports the sslmode of a parsed fixture connection. pgx expresses
// "prefer" as a TLS attempt followed by a plaintext fallback and "allow" as the
// reverse, so the mode comes from the primary configuration and every
// fallback. Inspecting only the primary configuration turns "prefer" into
// "require", which a server without TLS refuses.
//
// A TLS-only connection is "require", "verify-ca" or "verify-full", and the
// three differ only in how pgx verifies the server certificate. A verified
// hostname leaves InsecureSkipVerify unset. A verified chain without a hostname
// check sets a VerifyPeerCertificate callback. pgx also gives a "require"
// connection that names a root certificate that callback, so it is the same as
// "verify-ca". Calling every TLS-only connection "require" would let the
// service file skip the verification that the fixture URL asks for.
func sslMode(cfg *pgconn.Config) string {
	attempts := []bool{cfg.TLSConfig != nil}
	for _, fallback := range cfg.Fallbacks {
		attempts = append(attempts, fallback.TLSConfig != nil)
	}
	switch {
	case !slices.Contains(attempts, true):
		return "disable"
	case !slices.Contains(attempts, false):
		switch {
		case !cfg.TLSConfig.InsecureSkipVerify:
			return "verify-full"
		case cfg.TLSConfig.VerifyPeerCertificate != nil:
			return "verify-ca"
		default:
			return "require"
		}
	case attempts[0]:
		return "prefer"
	default:
		return "allow"
	}
}

// fixtureEndpoints returns the comma-separated host and port lists of a parsed
// fixture connection, in connection-attempt order. pgx expresses every extra
// host and every TLS retry as a Fallbacks entry, so one endpoint can appear in
// consecutive entries (its TLS and plaintext attempts). A consecutive repeat is
// that retry, which sslMode already carries, so it is listed once.
func fixtureEndpoints(cfg *pgconn.Config) (hosts, ports string) {
	var hostList, portList []string
	last := ""
	add := func(host string, port uint16) {
		endpoint := net.JoinHostPort(host, strconv.Itoa(int(port)))
		if endpoint == last {
			return
		}
		last = endpoint
		hostList = append(hostList, host)
		portList = append(portList, strconv.Itoa(int(port)))
	}
	add(cfg.Host, cfg.Port)
	for _, fallback := range cfg.Fallbacks {
		add(fallback.Host, fallback.Port)
	}
	return strings.Join(hostList, ","), strings.Join(portList, ",")
}

// fixtureTLSKeys lists the connection settings, besides sslmode, that change
// how pgx builds the TLS configuration of a connection. A fixture URL spells
// them as query parameters.
var fixtureTLSKeys = []string{
	"sslrootcert", "sslcert", "sslkey", "sslpassword", "sslsni", "sslcertmode", "sslnegotiation",
}

// fixtureTLSSettings returns the service file lines for the TLS settings that
// the fixture URL sets in its query, in the order of fixtureTLSKeys. A setting
// that the URL omits is left out, so the service-backed connection falls back
// to the same environment and home-directory defaults as the explicit one.
// Without these lines a service file keeps only the mode: a "verify-ca" or
// "verify-full" connection would lose its root certificate and be refused or,
// worse, would skip verification.
func fixtureTLSSettings(t *testing.T, fixtureURL string) string {
	t.Helper()
	if !strings.HasPrefix(fixtureURL, "postgres://") && !strings.HasPrefix(fixtureURL, "postgresql://") {
		t.Fatal("fixture connection must be a postgres:// URL, so that its TLS settings can be copied")
	}
	_, rawQuery, _ := strings.Cut(fixtureURL, "?")
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		t.Fatal("parse fixture URL query: invalid database configuration")
	}
	var lines strings.Builder
	for _, key := range fixtureTLSKeys {
		if values := query[key]; len(values) > 0 {
			fmt.Fprintf(&lines, "%s=%s\n", key, values[len(values)-1])
		}
	}
	return lines.String()
}

// writeFixtureService writes a temporary pg_service.conf that describes the
// fixture database, selects it with PGSERVICEFILE for the test, and returns a
// URL that carries only the service name. The service keeps the TLS
// verification of the fixture URL: its sslmode and its certificate settings.
func writeFixtureService(t *testing.T, fixtureURL string) string {
	t.Helper()
	cfg, err := pgconn.ParseConfig(fixtureURL)
	if err != nil {
		t.Fatal("parse fixture URL: invalid database configuration")
	}
	file := filepath.Join(t.TempDir(), "pg_service.conf")
	hosts, ports := fixtureEndpoints(cfg)
	settings := fmt.Sprintf("host=%s\nport=%s\ndbname=%s\nuser=%s\npassword=%s\nsslmode=%s\n",
		hosts, ports, cfg.Database, cfg.User, cfg.Password, sslMode(cfg)) + fixtureTLSSettings(t, fixtureURL)
	content := "[accounts_direct]\n" + settings
	// An externally selected PGSERVICE also applies to the unreachable pool
	// URL. Redefine it here because PGSERVICEFILE now points at this file.
	if env := os.Getenv("PGSERVICE"); env != "" && env != "accounts_direct" {
		content += "[" + env + "]\n" + settings
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatalf("write service file: %v", err)
	}
	t.Setenv("PGSERVICEFILE", file)
	return "postgres:///?service=accounts_direct"
}

func TestFixtureServicePreservesSSLMode(t *testing.T) {
	// Not parallel: writeFixtureService sets PGSERVICEFILE through t.Setenv.
	// Neutralize the ambient connection environment, so the omitted-mode case
	// sees pgx's own default and the service lookup stays local.
	t.Setenv("PGSSLMODE", "")
	t.Setenv("PGSERVICE", "")

	base := "postgres://fixture:secret@127.0.0.1:5432/accounts_fixture"
	for _, tc := range []struct {
		name    string
		query   string
		want    string
		tlsOnly bool
	}{
		{name: "prefer keeps the plaintext fallback", query: "?sslmode=prefer", want: "prefer"},
		{name: "omitted mode keeps the prefer default", query: "", want: "prefer"},
		{name: "allow keeps the TLS fallback", query: "?sslmode=allow", want: "allow"},
		{name: "disable stays plaintext", query: "?sslmode=disable", want: "disable"},
		{name: "require stays TLS only", query: "?sslmode=require", want: "require", tlsOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			explicit, err := pgconn.ParseConfig(base + tc.query)
			if err != nil {
				t.Fatal("parse explicit fixture URL: invalid database configuration")
			}
			if got := sslMode(explicit); got != tc.want {
				t.Fatalf("sslMode(explicit URL) = %q, want %q", got, tc.want)
			}

			service, err := pgconn.ParseConfig(writeFixtureService(t, base+tc.query))
			if err != nil {
				t.Fatal("parse service-backed fixture URL: invalid database configuration")
			}
			// Both forms must make the same connection attempts to the same database.
			if service.Host != explicit.Host || service.Port != explicit.Port ||
				service.Database != explicit.Database || service.User != explicit.User {
				t.Fatalf("service target = %s:%d/%s as %s, want %s:%d/%s as %s",
					service.Host, service.Port, service.Database, service.User,
					explicit.Host, explicit.Port, explicit.Database, explicit.User)
			}
			if got := sslMode(service); got != tc.want {
				t.Fatalf("service-backed sslmode = %q, want %q", got, tc.want)
			}
			if len(service.Fallbacks) != len(explicit.Fallbacks) {
				t.Fatalf("service-backed fallbacks = %d, want %d", len(service.Fallbacks), len(explicit.Fallbacks))
			}
			if tc.tlsOnly && (service.TLSConfig == nil || len(service.Fallbacks) != 0) {
				t.Fatal("service-backed URL allows a plaintext connection, want TLS required")
			}
		})
	}
}

// testCertificate is a certificate and its key for the TLS verification tests.
type testCertificate struct {
	der  []byte
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

// newTestCertificate creates a certificate for name that parent signs, or a
// self-signed one when parent is nil. A CA certificate may sign others.
func newTestCertificate(t *testing.T, name string, isCA bool, parent *testCertificate) *testCertificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: name},
		DNSNames:              []string{name},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  isCA,
	}
	signer, signerKey := template, key
	if parent != nil {
		signer, signerKey = parent.cert, parent.key
	}
	der, err := x509.CreateCertificate(rand.Reader, template, signer, &key.PublicKey, signerKey)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	return &testCertificate{der: der, cert: cert, key: key}
}

// writeTestCA writes the PEM of ca to a file in a temporary directory and
// returns its path.
func writeTestCA(t *testing.T, ca *testCertificate) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "root.crt")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.der})
	if err := os.WriteFile(path, pemBytes, 0o600); err != nil {
		t.Fatalf("write CA file: %v", err)
	}
	return path
}

// TestFixtureServicePreservesTLSVerification checks that the service file of a
// fixture keeps the certificate verification of the fixture URL. The two forms
// must verify the server in the same way: the same root certificates, the same
// server name, and a verify callback that accepts and refuses the same chains.
func TestFixtureServicePreservesTLSVerification(t *testing.T) {
	// Not parallel: writeFixtureService sets PGSERVICEFILE through t.Setenv.
	// This test needs no PostgreSQL server: it only parses connection settings.
	// Hide the ambient connection environment, so that no root certificate
	// outside the test reaches either form.
	t.Setenv("PGSSLMODE", "")
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGSSLROOTCERT", "")

	const serverName = "db.accounts.test"
	ca := newTestCertificate(t, "fixture CA", true, nil)
	otherCA := newTestCertificate(t, "other CA", true, nil)
	trusted := newTestCertificate(t, serverName, false, ca)
	untrusted := newTestCertificate(t, serverName, false, otherCA)
	rootCert := url.QueryEscape(writeTestCA(t, ca))

	for _, tc := range []struct {
		name  string
		host  string
		query string
		want  string
		// verifiesHostname and verifiesChain describe the expected policy of
		// the explicit URL, so that the test does not only compare two forms
		// that could both have lost it.
		verifiesHostname bool
		verifiesChain    bool
	}{
		{name: "verify-ca", host: "127.0.0.1", query: "?sslmode=verify-ca&sslrootcert=" + rootCert, want: "verify-ca", verifiesChain: true},
		{name: "verify-full with an address", host: "127.0.0.1", query: "?sslmode=verify-full&sslrootcert=" + rootCert, want: "verify-full", verifiesHostname: true, verifiesChain: true},
		{name: "verify-full with a name", host: serverName, query: "?sslmode=verify-full&sslrootcert=" + rootCert, want: "verify-full", verifiesHostname: true, verifiesChain: true},
		{name: "require with a root certificate verifies the chain", host: "127.0.0.1", query: "?sslmode=require&sslrootcert=" + rootCert, want: "verify-ca", verifiesChain: true},
		{name: "require without a root certificate verifies nothing", host: "127.0.0.1", query: "?sslmode=require", want: "require"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixtureURL := "postgres://fixture:secret@" + tc.host + ":5432/accounts_fixture" + tc.query
			explicit, err := pgconn.ParseConfig(fixtureURL)
			if err != nil {
				t.Fatalf("parse explicit fixture URL: %v", err)
			}
			service, err := pgconn.ParseConfig(writeFixtureService(t, fixtureURL))
			if err != nil {
				t.Fatalf("parse service-backed fixture URL: %v", err)
			}

			if got := sslMode(explicit); got != tc.want {
				t.Fatalf("sslMode(explicit URL) = %q, want %q", got, tc.want)
			}
			if got := sslMode(service); got != tc.want {
				t.Fatalf("sslMode(service-backed URL) = %q, want %q", got, tc.want)
			}
			if len(service.Fallbacks) != 0 || len(explicit.Fallbacks) != 0 {
				t.Fatalf("fallbacks = %d explicit, %d service-backed, want none for a TLS-only mode",
					len(explicit.Fallbacks), len(service.Fallbacks))
			}
			want, got := explicit.TLSConfig, service.TLSConfig
			if want == nil || got == nil {
				t.Fatalf("TLS configuration: explicit %v, service-backed %v, want both set", want, got)
			}
			if want.InsecureSkipVerify != got.InsecureSkipVerify {
				t.Errorf("InsecureSkipVerify = %v, want %v", got.InsecureSkipVerify, want.InsecureSkipVerify)
			}
			if want.ServerName != got.ServerName {
				t.Errorf("ServerName = %q, want %q", got.ServerName, want.ServerName)
			}
			if (want.RootCAs == nil) != (got.RootCAs == nil) || (want.RootCAs != nil && !want.RootCAs.Equal(got.RootCAs)) {
				t.Errorf("RootCAs of the service-backed connection differ from the explicit ones")
			}
			if (want.VerifyPeerCertificate == nil) != (got.VerifyPeerCertificate == nil) {
				t.Fatalf("VerifyPeerCertificate set = %v, want %v",
					got.VerifyPeerCertificate != nil, want.VerifyPeerCertificate != nil)
			}

			// Pin the policy of the explicit URL, then require the service to match.
			if gotHostname := !want.InsecureSkipVerify; gotHostname != tc.verifiesHostname {
				t.Fatalf("explicit URL verifies the hostname = %v, want %v", gotHostname, tc.verifiesHostname)
			}
			if gotChain := want.VerifyPeerCertificate != nil || !want.InsecureSkipVerify; gotChain != tc.verifiesChain {
				t.Fatalf("explicit URL verifies the chain = %v, want %v", gotChain, tc.verifiesChain)
			}
			if want.VerifyPeerCertificate == nil {
				return
			}
			// The callback of both forms must accept the chain of the fixture CA
			// and refuse the chain of another CA.
			for _, chain := range []struct {
				name   string
				cert   *testCertificate
				accept bool
			}{
				{name: "trusted chain", cert: trusted, accept: true},
				{name: "untrusted chain", cert: untrusted},
			} {
				for form, verify := range map[string]func([][]byte, [][]*x509.Certificate) error{
					"explicit":       want.VerifyPeerCertificate,
					"service-backed": got.VerifyPeerCertificate,
				} {
					err := verify([][]byte{chain.cert.der}, nil)
					if (err == nil) != chain.accept {
						t.Errorf("%s connection, %s: error = %v, want accepted = %v", form, chain.name, err, chain.accept)
					}
				}
			}
		})
	}
}

func TestFixtureServiceKeepsFallbackHosts(t *testing.T) {
	// Not parallel: writeFixtureService sets PGSERVICEFILE through t.Setenv.
	// This test needs no PostgreSQL server: it only parses connection settings.
	t.Setenv("PGSSLMODE", "")
	t.Setenv("PGSERVICE", "")

	type endpoint struct {
		host string
		port uint16
	}
	endpointsOf := func(cfg *pgconn.Config) []endpoint {
		out := []endpoint{{cfg.Host, cfg.Port}}
		for _, fallback := range cfg.Fallbacks {
			out = append(out, endpoint{fallback.Host, fallback.Port})
		}
		return slices.Compact(out)
	}

	for _, tc := range []struct {
		name string
		url  string
		want []endpoint
	}{
		{
			name: "primary and fallback hosts keep order and ports",
			url:  "postgres://fixture:secret@db-a.example:5433,db-b.example:5434/accounts_fixture?sslmode=disable",
			want: []endpoint{{"db-a.example", 5433}, {"db-b.example", 5434}},
		},
		{
			name: "TLS retries do not duplicate hosts",
			url:  "postgres://fixture:secret@db-a.example:5433,db-b.example:5434/accounts_fixture?sslmode=prefer",
			want: []endpoint{{"db-a.example", 5433}, {"db-b.example", 5434}},
		},
		{
			name: "single host stays identical without fallbacks",
			url:  "postgres://fixture:secret@127.0.0.1:5432/accounts_fixture?sslmode=disable",
			want: []endpoint{{"127.0.0.1", 5432}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			explicit, err := pgconn.ParseConfig(tc.url)
			if err != nil {
				t.Fatal("parse explicit fixture URL: invalid database configuration")
			}
			if got := endpointsOf(explicit); !slices.Equal(got, tc.want) {
				t.Fatalf("explicit endpoints = %v, want %v", got, tc.want)
			}

			service, err := pgconn.ParseConfig(writeFixtureService(t, tc.url))
			if err != nil {
				t.Fatal("parse service-backed fixture URL: invalid database configuration")
			}
			if got := endpointsOf(service); !slices.Equal(got, tc.want) {
				t.Fatalf("service-backed endpoints = %v, want %v", got, tc.want)
			}
			if got, want := sslMode(service), sslMode(explicit); got != want {
				t.Fatalf("service-backed sslmode = %q, want %q", got, want)
			}
			if len(service.Fallbacks) != len(explicit.Fallbacks) {
				t.Fatalf("service-backed fallbacks = %d, want %d", len(service.Fallbacks), len(explicit.Fallbacks))
			}
			if len(tc.want) == 1 && (len(service.Fallbacks) != 0 || service.TLSConfig != nil) {
				t.Fatalf("single-host sslmode=disable service has fallbacks=%d tls=%v, want none",
					len(service.Fallbacks), service.TLSConfig != nil)
			}
		})
	}
}

// The accounts-api storage contract specifies this advisory lock key.
const accountsMigrationLockID int64 = 0x6163636f756e7473

func TestMigrateAppliesEveryMigrationOnceUnderConcurrency(t *testing.T) {
	url := dbtest.NewEmptyURL(t)
	want := embeddedMigrationVersions(t)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()

	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal("parse migration pool config: invalid database configuration")
	}
	holder, err := pgx.ConnectConfig(ctx, cfg.ConnConfig)
	if err != nil {
		t.Fatalf("connect migration lock holder: %v", err)
	}
	defer holder.Close(ctx)
	if _, err := holder.Exec(ctx, "SELECT pg_advisory_lock($1)", accountsMigrationLockID); err != nil {
		t.Fatalf("hold accounts migration lock: %v", err)
	}

	// Goose polls with pg_try_advisory_lock, so there is no waiting row in
	// pg_locks. A completed probe on a separate session with the same key
	// must have returned false while the holder still owns the lock.
	tracer := &migrationLockTracer{attempted: make(chan struct{})}
	cfg.ConnConfig.Tracer = tracer
	var logs [3]bytes.Buffer
	var errs [len(logs)]error
	var wg sync.WaitGroup
	defer func() {
		cancel()
		wg.Wait()
	}()
	for i := range logs {
		wg.Go(func() {
			pool, err := pgxpool.NewWithConfig(ctx, cfg.Copy())
			if err != nil {
				errs[i] = err
				return
			}
			d := &db.DB{Pool: pool}
			defer d.Close()
			errs[i] = d.Migrate(ctx, slog.New(slog.NewJSONHandler(&logs[i], nil)))
		})
	}

	select {
	case <-tracer.attempted:
		t.Log("observed a competing attempt while the accounts migration lock was held")
	case <-time.After(10 * time.Second):
		t.Fatal("no competing attempt on the accounts migration lock within 10 seconds while the holder owned it")
	}
	var released bool
	if err := holder.QueryRow(ctx, "SELECT pg_advisory_unlock($1)", accountsMigrationLockID).Scan(&released); err != nil || !released {
		t.Fatalf("release accounts migration lock: released = %t, error = %v", released, err)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Migrate() call %d: %v", i+1, err)
		}
	}

	d, err := db.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	rows, err := d.Pool.Query(ctx, "SELECT version_id FROM goose_db_version WHERE is_applied AND version_id <> 0")
	if err != nil {
		t.Fatalf("query applied migration versions: %v", err)
	}
	versions, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		t.Fatalf("read applied migration versions: %v", err)
	}
	recorded := make(map[int64]int)
	for _, version := range versions {
		recorded[version]++
	}
	assertMigrationVersions(t, "database", want, recorded)
	assertMigrationVersions(t, "logs", want, loggedMigrationVersions(t, io.MultiReader(&logs[0], &logs[1], &logs[2])))

	var again bytes.Buffer
	if err := d.Migrate(ctx, slog.New(slog.NewJSONHandler(&again, nil))); err != nil {
		t.Fatalf("subsequent Migrate() error = %v", err)
	}
	assertMigrationVersions(t, "subsequent run logs", nil, loggedMigrationVersions(t, &again))
}

func TestMigrateLogsCommittedVersionsOnPartialFailure(t *testing.T) {
	for _, tc := range []struct {
		name          string
		targetVersion int64
	}{
		{name: "all pending migrations", targetVersion: 0},
		{name: "up to version 4", targetVersion: 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 2))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(d.Close)
			if _, err := d.Pool.Exec(ctx, "CREATE TABLE pending_credit_adjustments (dummy integer)"); err != nil {
				t.Fatalf("create conflicting table: %v", err)
			}

			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			migrate := func() error {
				if tc.targetVersion == 0 {
					return d.Migrate(ctx, logger)
				}
				return d.MigrateTo(ctx, logger, tc.targetVersion)
			}

			err = migrate()
			var partial *goose.PartialError
			if !errors.As(err, &partial) || errors.Unwrap(err) != partial || !strings.HasPrefix(err.Error(), "apply migrations: ") {
				t.Fatalf("migration error = %v, want wrapped Goose partial error", err)
			}
			if got := partial.Failed.Source.Version; got != 4 {
				t.Errorf("failed migration = %d, want 4", got)
			}
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "42P07" {
				t.Errorf("migration error = %v, want PostgreSQL SQLSTATE 42P07", err)
			}
			var appliedVersion int64
			if err := d.Pool.QueryRow(ctx, "SELECT max(version_id) FROM goose_db_version WHERE is_applied").Scan(&appliedVersion); err != nil {
				t.Fatalf("read applied migration version: %v", err)
			}
			if appliedVersion != 3 {
				t.Errorf("database version after failure = %d, want 3", appliedVersion)
			}
			assertMigrationVersions(t, "failed run logs", map[int64]bool{3: true}, loggedMigrationVersions(t, &logs))

			if _, err := d.Pool.Exec(ctx, "DROP TABLE pending_credit_adjustments"); err != nil {
				t.Fatalf("drop conflicting table: %v", err)
			}
			logs.Reset()
			if err := migrate(); err != nil {
				t.Fatalf("retry migration: %v", err)
			}
			want := embeddedMigrationVersions(t)
			maps.DeleteFunc(want, func(version int64, _ bool) bool {
				return version < 4 || (tc.targetVersion != 0 && version > tc.targetVersion)
			})
			assertMigrationVersions(t, "retry logs", want, loggedMigrationVersions(t, &logs))

			logs.Reset()
			if err := migrate(); err != nil {
				t.Fatalf("rerun migrations: %v", err)
			}
			assertMigrationVersions(t, "subsequent run logs", nil, loggedMigrationVersions(t, &logs))
		})
	}
}

// wrapConnAfterNetConnect installs wrap on every connection that cfg opens,
// after pgx has negotiated TLS. The wrapper therefore sees the plaintext
// PostgreSQL protocol bytes whether the test database uses TLS or not. Setting
// DialFunc instead wraps the raw socket below the TLS layer, so a wrapper that
// matches query text never matches over TLS.
func wrapConnAfterNetConnect(cfg *pgxpool.Config, wrap func(net.Conn) net.Conn) {
	cfg.ConnConfig.AfterNetConnect = func(_ context.Context, _ *pgconn.Config, conn net.Conn) (net.Conn, error) {
		return wrap(conn), nil
	}
}

// finalReadFailureConn drops the connection when goose sends the final
// max(version_id) readback while armed. The migrations before that query have
// already committed, so it models a readback failure after a committed run.
type finalReadFailureConn struct {
	net.Conn
	armed *atomic.Bool
}

func (c *finalReadFailureConn) Write(b []byte) (int, error) {
	if bytes.Contains(b, []byte("max(version_id)")) && c.armed.CompareAndSwap(true, false) {
		_ = c.Conn.Close()
		return 0, errors.New("injected final version read failure")
	}
	return c.Conn.Write(b)
}

func TestMigrateLogsCommittedVersionsWhenFinalVersionReadFails(t *testing.T) {
	for _, tc := range []struct {
		name          string
		targetVersion int64
	}{
		{name: "all pending migrations", targetVersion: 0},
		{name: "up to version 4", targetVersion: 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			cfg, err := pgxpool.ParseConfig(dbtest.NewURLAtVersion(t, 2))
			if err != nil {
				t.Fatal("parse fixture URL: invalid database configuration")
			}
			var armed atomic.Bool
			wrapConnAfterNetConnect(cfg, func(conn net.Conn) net.Conn {
				return &finalReadFailureConn{Conn: conn, armed: &armed}
			})
			pool, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			d := &db.DB{Pool: pool}
			t.Cleanup(d.Close)

			armed.Store(true)
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			if tc.targetVersion == 0 {
				err = d.Migrate(ctx, logger)
			} else {
				err = d.MigrateTo(ctx, logger, tc.targetVersion)
			}
			if err == nil || !strings.HasPrefix(err.Error(), "apply migrations: ") {
				t.Fatalf("migration error = %v, want wrapped apply migrations error", err)
			}
			if armed.Load() {
				t.Fatal("the final version read never ran, so the failure was not injected")
			}

			want := embeddedMigrationVersions(t)
			maps.DeleteFunc(want, func(version int64, _ bool) bool {
				return version <= 2 || (tc.targetVersion != 0 && version > tc.targetVersion)
			})
			var applied []int64
			rows, err := d.Pool.Query(ctx, "SELECT version_id FROM goose_db_version WHERE is_applied AND version_id > 2")
			if err != nil {
				t.Fatalf("read applied migrations: %v", err)
			}
			for rows.Next() {
				var version int64
				if err := rows.Scan(&version); err != nil {
					t.Fatal(err)
				}
				applied = append(applied, version)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if len(applied) != len(want) {
				t.Fatalf("committed migrations = %v, want versions %v", applied, slices.Sorted(maps.Keys(want)))
			}
			assertMigrationVersions(t, "failed readback logs", want, loggedMigrationVersions(t, &logs))

			logs.Reset()
			if err := d.Migrate(ctx, logger); err != nil {
				t.Fatalf("retry migration: %v", err)
			}
			retry := embeddedMigrationVersions(t)
			maps.DeleteFunc(retry, func(version int64, _ bool) bool { return version <= 2 || want[version] })
			assertMigrationVersions(t, "retry logs", retry, loggedMigrationVersions(t, &logs))
		})
	}
}

// gatedFinalReadFailureConn drops the connection on goose's final
// max(version_id) readback, like finalReadFailureConn, and then holds the
// failing write until the test lets it return. The held write keeps the run's
// fallback read from starting, so the test controls what other runs commit
// after this run released the migration lock.
type gatedFinalReadFailureConn struct {
	net.Conn
	armed   *atomic.Bool
	dropped chan<- struct{}
	resume  <-chan struct{}
}

func (c *gatedFinalReadFailureConn) Write(b []byte) (int, error) {
	if bytes.Contains(b, []byte("max(version_id)")) && c.armed.CompareAndSwap(true, false) {
		_ = c.Conn.Close()
		close(c.dropped)
		<-c.resume
		return 0, errors.New("injected final version read failure")
	}
	return c.Conn.Write(b)
}

// cleanupRegistry is the part of testing.T that registers cleanup functions.
// The regression test for the early-exit path passes its own implementation,
// so it can run the registered cleanups while the test is still running.
type cleanupRegistry interface {
	Cleanup(func())
}

// lifoCleanups records cleanup functions and runs them in the order that
// testing.T runs them: the last registered function runs first.
type lifoCleanups struct{ fns []func() }

func (l *lifoCleanups) Cleanup(fn func()) { l.fns = append(l.fns, fn) }

func (l *lifoCleanups) run() {
	for i := len(l.fns) - 1; i >= 0; i-- {
		l.fns[i]()
	}
}

// gatedFinalReadFixture holds two pools on one fixture database. Run A uses the
// gated connection, which holds its final version read after the connection
// drop. Run B uses a plain pool.
type gatedFinalReadFixture struct {
	a, b    *db.DB
	armed   atomic.Bool
	dropped chan struct{}

	resume      chan struct{}
	releaseOnce sync.Once
}

// release lets the held final version read of run A return its injected
// error. It is idempotent, so the success path and the cleanup can both call
// it.
func (f *gatedFinalReadFixture) release() { f.releaseOnce.Do(func() { close(f.resume) }) }

// newGatedFinalReadFixture opens both pools and registers their cleanups on
// cleanups. It registers the gate release last, so cleanups run it before
// a.Close: a.Close waits for the connection that the held write keeps
// acquired, and the release is the only way to free that write when the test
// exits before it calls release itself.
func newGatedFinalReadFixture(ctx context.Context, t *testing.T, cleanups cleanupRegistry) *gatedFinalReadFixture {
	t.Helper()
	url := dbtest.NewURLAtVersion(t, 2)
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal("parse fixture URL: invalid database configuration")
	}
	f := &gatedFinalReadFixture{dropped: make(chan struct{}), resume: make(chan struct{})}
	wrapConnAfterNetConnect(cfg, func(conn net.Conn) net.Conn {
		return &gatedFinalReadFailureConn{Conn: conn, armed: &f.armed, dropped: f.dropped, resume: f.resume}
	})
	poolA, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	f.a = &db.DB{Pool: poolA}
	cleanups.Cleanup(f.a.Close)
	f.b, err = db.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	cleanups.Cleanup(f.b.Close)
	cleanups.Cleanup(f.release)
	return f
}

// startRunA arms the gate and starts MigrateTo(3) of run A in the background.
func (f *gatedFinalReadFixture) startRunA(ctx context.Context, logger *slog.Logger) <-chan error {
	f.armed.Store(true)
	errA := make(chan error, 1)
	go func() { errA <- f.a.MigrateTo(ctx, logger, 3) }()
	return errA
}

func TestMigrateDoesNotAttributeConcurrentCommitsWhenFinalVersionReadFails(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()

	f := newGatedFinalReadFixture(ctx, t, t)
	var logsA, logsB bytes.Buffer
	errA := f.startRunA(ctx, slog.New(slog.NewJSONHandler(&logsA, nil)))

	// Run A has committed version 3 and lost its connection with the
	// migration lock. Run B commits version 4 before A reads its fallback.
	select {
	case <-f.dropped:
	case <-ctx.Done():
		t.Fatal("the final version read of run A never ran")
	}
	if err := f.b.MigrateTo(ctx, slog.New(slog.NewJSONHandler(&logsB, nil)), 4); err != nil {
		t.Fatalf("run B MigrateTo(4) error = %v", err)
	}
	f.release()

	var gotA error
	select {
	case gotA = <-errA:
	case <-ctx.Done():
		t.Fatal("run A did not return")
	}
	if gotA == nil || !strings.HasPrefix(gotA.Error(), "apply migrations: ") || !strings.Contains(gotA.Error(), "failed to get latest version") {
		t.Fatalf("run A error = %v, want the lost final version read wrapped as apply migrations", gotA)
	}
	assertMigrationVersions(t, "run A logs", map[int64]bool{3: true}, loggedMigrationVersions(t, &logsA))
	assertMigrationVersions(t, "run B logs", map[int64]bool{4: true}, loggedMigrationVersions(t, &logsB))
}

// TestMigrateGateReleasesWhenRunBFailsEarly covers the early exit of the test
// above. Run B fails after run A dropped its connection, so the test never
// reaches its own release call. The cleanups must still release the gate before
// they close the pool of run A, or the pool close waits for the held write.
func TestMigrateGateReleasesWhenRunBFailsEarly(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()

	cleanups := &lifoCleanups{}
	f := newGatedFinalReadFixture(ctx, t, cleanups)
	// The emergency release is independent of the registration under test. It
	// frees the held write when that registration regressed, so the test
	// reports the failure and does not hang. It also covers an early t.Fatal
	// before the cleanups run, which would leave the held write blocked.
	t.Cleanup(f.release)

	errA := f.startRunA(ctx, discard())
	select {
	case <-f.dropped:
	case <-ctx.Done():
		t.Fatal("the final version read of run A never ran")
	}

	// Run B gets an already canceled context, so its migration fails at once.
	canceled, cancelB := context.WithCancel(ctx)
	cancelB()
	if err := f.b.MigrateTo(canceled, discard(), 4); err == nil {
		t.Fatal("run B MigrateTo(4) with a canceled context succeeded, want an error")
	}

	// Run the cleanups as testing.T runs them after an early exit.
	const deadline = 10 * time.Second
	cleanupsDone := make(chan struct{})
	go func() {
		defer close(cleanupsDone)
		cleanups.run()
	}()
	select {
	case <-cleanupsDone:
	case <-time.After(deadline):
		f.release()
		t.Errorf("cleanups did not finish within %v: the gate release does not run before the pool close of run A", deadline)
		<-cleanupsDone
	}

	select {
	case gotA := <-errA:
		if gotA == nil || !strings.Contains(gotA.Error(), "failed to get latest version") {
			t.Errorf("run A error = %v, want the lost final version read", gotA)
		}
	case <-time.After(deadline):
		t.Errorf("run A did not return within %v after the cleanups", deadline)
	}
}

// unlockFailureConn fails the release of the migration session lock once the
// migration run has read its final version, while armed. The run is complete
// and committed by then, so it models goose returning its results together
// with a plain unlock error. The earlier status read has its own lock and
// unlock, which this leaves alone.
type unlockFailureConn struct {
	net.Conn
	armed       *atomic.Bool
	readVersion *atomic.Bool
}

func (c *unlockFailureConn) Write(b []byte) (int, error) {
	if bytes.Contains(b, []byte("max(version_id)")) {
		c.readVersion.Store(true)
	}
	if c.readVersion.Load() && bytes.Contains(b, []byte("pg_advisory_unlock")) && c.armed.CompareAndSwap(true, false) {
		return 0, errors.New("injected migration unlock failure")
	}
	return c.Conn.Write(b)
}

func TestMigrateLogsEachVersionOnceWhenUnlockFails(t *testing.T) {
	for _, tc := range []struct {
		name          string
		targetVersion int64
	}{
		{name: "all pending migrations", targetVersion: 0},
		{name: "up to version 4", targetVersion: 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			cfg, err := pgxpool.ParseConfig(dbtest.NewURLAtVersion(t, 2))
			if err != nil {
				t.Fatal("parse fixture URL: invalid database configuration")
			}
			var armed, readVersion atomic.Bool
			// Send the SQL text with every statement, so that a cached
			// prepared statement cannot hide the unlock query.
			cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
			wrapConnAfterNetConnect(cfg, func(conn net.Conn) net.Conn {
				return &unlockFailureConn{Conn: conn, armed: &armed, readVersion: &readVersion}
			})
			pool, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			d := &db.DB{Pool: pool}
			t.Cleanup(d.Close)

			armed.Store(true)
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			if tc.targetVersion == 0 {
				err = d.Migrate(ctx, logger)
			} else {
				err = d.MigrateTo(ctx, logger, tc.targetVersion)
			}
			if err == nil || !strings.HasPrefix(err.Error(), "apply migrations: ") ||
				!strings.Contains(err.Error(), "injected migration unlock failure") {
				t.Fatalf("migration error = %v, want wrapped apply migrations error with the unlock failure", err)
			}
			if armed.Load() {
				t.Fatal("the unlock never ran, so the failure was not injected")
			}

			want := embeddedMigrationVersions(t)
			maps.DeleteFunc(want, func(version int64, _ bool) bool {
				return version <= 2 || (tc.targetVersion != 0 && version > tc.targetVersion)
			})
			entries := loggedMigrationEntries(t, &logs)
			counts := make(map[int64]int, len(entries))
			for version, withDuration := range entries {
				counts[version] = len(withDuration)
				for _, has := range withDuration {
					if !has {
						t.Errorf("migration version %d logged without duration_ms", version)
					}
				}
			}
			assertMigrationVersions(t, "unlock failure logs", want, counts)
		})
	}
}

// loggedMigrationEntries returns, per version, one entry for every
// db_migration_applied record that says whether it carries duration_ms.
func loggedMigrationEntries(t *testing.T, logs io.Reader) map[int64][]bool {
	t.Helper()
	entries := make(map[int64][]bool)
	decoder := json.NewDecoder(logs)
	for {
		var event struct {
			Message  string          `json:"msg"`
			Version  int64           `json:"version"`
			Duration json.RawMessage `json:"duration_ms"`
		}
		err := decoder.Decode(&event)
		if errors.Is(err, io.EOF) {
			return entries
		}
		if err != nil {
			t.Fatalf("decode structured migration log: %v", err)
		}
		if event.Message == "db_migration_applied" {
			entries[event.Version] = append(entries[event.Version], event.Duration != nil)
		}
	}
}

type migrationLockTracer struct {
	attempted chan struct{}
	once      sync.Once
}

type migrationLockProbeKey struct{}

func (*migrationLockTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	// pgx's database/sql adapter prepends a result-format option.
	if data.SQL == "SELECT pg_try_advisory_lock($1)" && len(data.Args) > 0 && data.Args[len(data.Args)-1] == accountsMigrationLockID {
		return context.WithValue(ctx, migrationLockProbeKey{}, true)
	}
	return ctx
}

func (tracer *migrationLockTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if ctx.Value(migrationLockProbeKey{}) == true && data.Err == nil && data.CommandTag.RowsAffected() == 1 {
		tracer.once.Do(func() { close(tracer.attempted) })
	}
}

func embeddedMigrationVersions(t *testing.T) map[int64]bool {
	t.Helper()
	files, err := fs.Glob(db.Migrations(), "*.sql")
	if err != nil {
		t.Fatalf("list embedded migrations: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("no embedded migrations")
	}
	versions := make(map[int64]bool, len(files))
	for _, name := range files {
		prefix, _, found := strings.Cut(name, "_")
		version, err := strconv.ParseInt(prefix, 10, 64)
		if !found || err != nil || version <= 0 {
			t.Fatalf("invalid embedded migration version in %q", name)
		}
		if versions[version] {
			t.Fatalf("duplicate embedded migration version %d in %q", version, name)
		}
		versions[version] = true
	}
	return versions
}

func loggedMigrationVersions(t *testing.T, logs io.Reader) map[int64]int {
	t.Helper()
	counts := make(map[int64]int)
	decoder := json.NewDecoder(logs)
	for {
		var event struct {
			Message string `json:"msg"`
			Version int64  `json:"version"`
		}
		err := decoder.Decode(&event)
		if errors.Is(err, io.EOF) {
			return counts
		}
		if err != nil {
			t.Fatalf("decode structured migration log: %v", err)
		}
		if event.Message == "db_migration_applied" {
			counts[event.Version]++
		}
	}
}

func assertMigrationVersions(t *testing.T, source string, want map[int64]bool, counts map[int64]int) {
	t.Helper()
	for _, version := range slices.Sorted(maps.Keys(want)) {
		if counts[version] == 0 {
			t.Errorf("%s: missing migration version %d", source, version)
		}
	}
	for _, version := range slices.Sorted(maps.Keys(counts)) {
		if !want[version] {
			t.Errorf("%s: unexpected migration version %d", source, version)
		}
		if counts[version] > 1 {
			t.Errorf("%s: duplicate migration version %d (%d entries)", source, version, counts[version])
		}
	}
}

func TestSchemaKeepsOneOwnerPerAccount(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	const account = "01900000-0000-7000-8000-000000000001"
	if _, err := d.Pool.Exec(ctx, `INSERT INTO billing_accounts (billing_account_id, name, create_time, update_time) VALUES ($1, 'a', now(), now())`, account); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, `INSERT INTO billing_account_members VALUES ($1, 'u1', 'owner', now())`, account); err != nil {
		t.Fatal(err)
	}
	_, err := d.Pool.Exec(ctx, `INSERT INTO billing_account_members VALUES ($1, 'u2', 'owner', now())`, account)
	if !db.IsUniqueViolation(err) {
		t.Fatalf("second owner error = %v, want a unique violation", err)
	}
	if err := d.Migrate(ctx, discard()); err != nil {
		t.Fatal(err)
	}
}

// insertLink inserts a link row of the account with the given status columns;
// a nil value is stored as NULL.
func insertLink(ctx context.Context, d *db.DB, id, account string, status, reason, sequence, blockedSince, suspendTime any) error {
	_, err := d.Pool.Exec(ctx, `INSERT INTO organization_links
		(organization_link_id, service, organization_id, billing_account_id, link_time,
		 billing_status, status_reason, status_sequence, blocked_since, suspend_time)
		VALUES ($1, 'ownsand', $2, $3, now(), $4, $5, $6, $7, $8)`,
		id, id, account, status, reason, sequence, blockedSince, suspendTime)
	return err
}

// isStatusCompleteViolation reports whether err is a violation of the
// organization_links_status_complete check constraint.
func isStatusCompleteViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23514" &&
		pgErr.ConstraintName == "organization_links_status_complete"
}

func TestOrganizationLinkStatusMustBeComplete(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	const account = "01900000-0000-7000-8000-000000000001"
	if _, err := d.Pool.Exec(ctx, `INSERT INTO billing_accounts (billing_account_id, name, create_time, update_time) VALUES ($1, 'a', now(), now())`, account); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	rejected := []struct {
		name                                                string
		status, reason, sequence, blockedSince, suspendTime any
	}{
		{"blocked with a NULL reason", "blocked", nil, int64(1), now, now},
		{"suspended with a NULL reason", "suspended", nil, int64(1), now, now},
		{"allowed with a NULL reason", "allowed", nil, int64(1), nil, nil},
		{"NULL status with reason none and a sequence", nil, "none", int64(1), nil, nil},
		{"NULL status with a reason and both timestamps", nil, "no_active_subscription", int64(1), now, now},
		{"NULL status with only a sequence", nil, nil, int64(1), nil, nil},
		{"NULL status with only blocked_since", nil, nil, nil, now, nil},
		{"NULL status with only suspend_time", nil, nil, nil, nil, now},
		{"blocked without a sequence", "blocked", "non_positive_balance", nil, now, now},
		{"blocked without timestamps", "blocked", "non_positive_balance", int64(1), nil, nil},
		{"allowed with a timestamp", "allowed", "none", int64(1), now, nil},
		{"blocked with reason none", "blocked", "none", int64(1), now, now},
	}
	for i, c := range rejected {
		id := fmt.Sprintf("01900000-0000-7000-8000-0000000001%02d", i)
		if err := insertLink(ctx, d, id, account, c.status, c.reason, c.sequence, c.blockedSince, c.suspendTime); !isStatusCompleteViolation(err) {
			t.Errorf("insert %s: error = %v, want a violation of organization_links_status_complete", c.name, err)
		}
	}
	accepted := []struct {
		name                                                string
		status, reason, sequence, blockedSince, suspendTime any
	}{
		{"no status", nil, nil, nil, nil, nil},
		{"allowed", "allowed", "none", int64(2), nil, nil},
		{"blocked", "blocked", "no_active_subscription", int64(3), now, now},
		{"suspended", "suspended", "non_positive_balance", int64(4), now, now},
	}
	for i, c := range accepted {
		id := fmt.Sprintf("01900000-0000-7000-8000-0000000002%02d", i)
		if err := insertLink(ctx, d, id, account, c.status, c.reason, c.sequence, c.blockedSince, c.suspendTime); err != nil {
			t.Errorf("insert %s: %v", c.name, err)
		}
	}
	// An UPDATE that leaves a complete row incomplete is rejected as well.
	_, err := d.Pool.Exec(ctx, `UPDATE organization_links SET status_reason = NULL WHERE organization_link_id = '01900000-0000-7000-8000-000000000201'`)
	if !isStatusCompleteViolation(err) {
		t.Errorf("update to a NULL reason: error = %v, want a violation of organization_links_status_complete", err)
	}
	_, err = d.Pool.Exec(ctx, `UPDATE organization_links SET billing_status = NULL WHERE organization_link_id = '01900000-0000-7000-8000-000000000201'`)
	if !isStatusCompleteViolation(err) {
		t.Errorf("update to a NULL status: error = %v, want a violation of organization_links_status_complete", err)
	}
}

func TestOrganizationLinkStatusMigrationKeepsCompleteRows(t *testing.T) {
	ctx := context.Background()
	// Migration 00004 is the last one before the stricter constraint.
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 4))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	const account = "01900000-0000-7000-8000-000000000001"
	if _, err := d.Pool.Exec(ctx, `INSERT INTO billing_accounts (billing_account_id, name, create_time, update_time) VALUES ($1, 'a', now(), now())`, account); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	// The constraint of migration 00003 accepts a blocked link without a reason.
	const incomplete = "01900000-0000-7000-8000-000000000301"
	if err := insertLink(ctx, d, incomplete, account, "blocked", nil, int64(1), now, now); err != nil {
		t.Fatalf("insert an incomplete row before migration 00005: %v", err)
	}
	if _, err := d.Pool.Exec(ctx, `DELETE FROM organization_links WHERE organization_link_id = $1`, incomplete); err != nil {
		t.Fatal(err)
	}
	const blocked = "01900000-0000-7000-8000-000000000302"
	if err := insertLink(ctx, d, blocked, account, "blocked", "no_active_subscription", int64(2), now, now.Add(72*time.Hour)); err != nil {
		t.Fatal(err)
	}
	const withoutStatus = "01900000-0000-7000-8000-000000000303"
	if err := insertLink(ctx, d, withoutStatus, account, nil, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	type linkSnapshot struct {
		Service, OrganizationID, BillingAccountID string
		Status, Reason                            pgtype.Text
		Sequence                                  pgtype.Int8
		BlockedSince, SuspendTime                 pgtype.Timestamptz
	}
	readLink := func(id, phase string) linkSnapshot {
		t.Helper()
		var link linkSnapshot
		err := d.Pool.QueryRow(ctx, `SELECT service, organization_id, billing_account_id::text,
			billing_status, status_reason, status_sequence, blocked_since, suspend_time
			FROM organization_links WHERE organization_link_id = $1`, id).Scan(
			&link.Service, &link.OrganizationID, &link.BillingAccountID,
			&link.Status, &link.Reason, &link.Sequence, &link.BlockedSince, &link.SuspendTime)
		if err != nil {
			t.Fatalf("read organization link %s %s migration: %v", id, phase, err)
		}
		link.BlockedSince.Time = link.BlockedSince.Time.UTC()
		link.SuspendTime.Time = link.SuspendTime.Time.UTC()
		return link
	}
	ids := []string{blocked, withoutStatus}
	before := make(map[string]linkSnapshot, len(ids))
	for _, id := range ids {
		before[id] = readLink(id, "before")
	}
	if err := d.Migrate(ctx, discard()); err != nil {
		t.Fatalf("migrate with complete rows: %v", err)
	}
	for _, id := range ids {
		if got, want := readLink(id, "after"), before[id]; got != want {
			t.Errorf("organization link %s changed during migration:\n got %+v\nwant %+v", id, got, want)
		}
	}
	if err := insertLink(ctx, d, incomplete, account, "blocked", nil, int64(1), now, now); !isStatusCompleteViolation(err) {
		t.Fatalf("insert an incomplete row after migration 00005: error = %v, want a violation of organization_links_status_complete", err)
	}
}

func TestTopUpCapTimeMigrationKeepsExistingRows(t *testing.T) {
	ctx := context.Background()
	// Migration 00005 is the last one before the cap time column.
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	const account = "01900000-0000-7000-8000-000000000001"
	if _, err := d.Pool.Exec(ctx, `INSERT INTO billing_accounts (billing_account_id, name, create_time, update_time) VALUES ($1, 'a', now(), now())`, account); err != nil {
		t.Fatal(err)
	}
	const pending = "01900000-0000-7000-8000-000000000401"
	if _, err := d.Pool.Exec(ctx, `INSERT INTO top_ups (top_up_id, billing_account_id, kind, amount_usd_micros, status, create_time, update_time)
		VALUES ($1, $2, 'auto', 25000000, 'pending', '2026-12-31T23:59:00Z', '2026-12-31T23:59:00Z')`, pending, account); err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(ctx, discard()); err != nil {
		t.Fatalf("migrate with an existing pending top-up: %v", err)
	}
	// The existing row has no cap time, so the month-to-date total falls back
	// to its create_time.
	var capTime *time.Time
	var effective time.Time
	if err := d.Pool.QueryRow(ctx, `SELECT cap_time, COALESCE(cap_time, create_time) FROM top_ups WHERE top_up_id = $1`, pending).Scan(&capTime, &effective); err != nil {
		t.Fatal(err)
	}
	if capTime != nil {
		t.Fatalf("cap_time = %v, want NULL for an existing row", *capTime)
	}
	if want := time.Date(2026, 12, 31, 23, 59, 0, 0, time.UTC); !effective.Equal(want) {
		t.Fatalf("effective cap time = %v, want create_time %v", effective, want)
	}
}

func TestTopUpProviderAcceptTimeMigrationKeepsExistingRows(t *testing.T) {
	ctx := context.Background()
	// Migration 00006 is the last one before the provider acceptance column.
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 6))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	const account = "01900000-0000-7000-8000-000000000001"
	if _, err := d.Pool.Exec(ctx, `INSERT INTO billing_accounts (billing_account_id, name, create_time, update_time) VALUES ($1, 'a', now(), now())`, account); err != nil {
		t.Fatal(err)
	}
	const legacy = "01900000-0000-7000-8000-000000000501"
	if _, err := d.Pool.Exec(ctx, `INSERT INTO top_ups (top_up_id, billing_account_id, kind, idempotency_key, amount_usd_micros, status, failure_reason, create_time, update_time)
		VALUES ($1, $2, 'manual', '01900000-0000-7000-8000-000000000502', 25000000, 'failed', 'timed_out', now(), now())`, legacy, account); err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(ctx, discard()); err != nil {
		t.Fatalf("migrate with an existing timed-out top-up: %v", err)
	}
	// The existing row has no evidence that Paddle accepted the charge.
	var acceptTime *time.Time
	if err := d.Pool.QueryRow(ctx, `SELECT provider_accept_time FROM top_ups WHERE top_up_id = $1`, legacy).Scan(&acceptTime); err != nil {
		t.Fatal(err)
	}
	if acceptTime != nil {
		t.Fatalf("provider_accept_time = %v, want NULL for an existing row", *acceptTime)
	}
}

func TestLedgerTimeIndexMigrationKeepsExistingRows(t *testing.T) {
	ctx := context.Background()
	// Migration 00007 is the last one before the ledger time index.
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 7))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	const account = "01900000-0000-7000-8000-000000000001"
	if _, err := d.Pool.Exec(ctx, `INSERT INTO billing_accounts (billing_account_id, name, create_time, update_time) VALUES ($1, 'a', now(), now())`, account); err != nil {
		t.Fatal(err)
	}
	const entry = "01900000-0000-7000-8000-000000000601"
	if _, err := d.Pool.Exec(ctx, `INSERT INTO ledger_entries (ledger_entry_id, billing_account_id, kind, amount_usd_micros, balance_after_usd_micros, create_time)
		VALUES ($1, $2, 'manual_top_up', 5000000, 5000000, '2026-01-02 03:04:05.678901+00')`, entry, account); err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(ctx, discard()); err != nil {
		t.Fatalf("migrate with an existing ledger entry: %v", err)
	}
	// The migration adds the index and leaves the row as it was.
	var indexes int
	if err := d.Pool.QueryRow(ctx, `SELECT count(*) FROM pg_indexes WHERE tablename = 'ledger_entries'
		AND indexname IN ('ledger_entries_by_account', 'ledger_entries_by_account_time')`).Scan(&indexes); err != nil {
		t.Fatal(err)
	}
	if indexes != 2 {
		t.Fatalf("ledger indexes = %d, want the ID index and the time index", indexes)
	}
	var amount int64
	var createTime time.Time
	if err := d.Pool.QueryRow(ctx, `SELECT amount_usd_micros, create_time FROM ledger_entries WHERE ledger_entry_id = $1`, entry).Scan(&amount, &createTime); err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 1, 2, 3, 4, 5, 678901000, time.UTC); amount != 5000000 || !createTime.Equal(want) {
		t.Fatalf("ledger entry = %d at %v, want 5000000 at %v", amount, createTime, want)
	}
}

func TestInvoiceMigrationKeepsExistingGrant(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 13))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)

	const accountID = "01900000-0000-7000-8000-000000000001"
	const grantID = "01900000-0000-7000-8000-000000000002"
	const transactionID = "txn_old"
	created := time.Date(2026, 1, 2, 3, 4, 5, 678901000, time.UTC)
	if _, err := d.Pool.Exec(ctx, `INSERT INTO billing_accounts (billing_account_id, name, create_time, update_time)
		VALUES ($1, 'Fixture', $2, $2)`, accountID, created); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, `INSERT INTO credit_grants (credit_grant_id, billing_account_id, source,
		original_usd_micros, remaining_usd_micros, paddle_transaction_id, create_time, expire_time)
		VALUES ($1, $2, 'manual_top_up', 5000000, 3000000, $3, $4, $5)`,
		grantID, accountID, transactionID, created, created.AddDate(1, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(ctx, discard()); err != nil {
		t.Fatalf("migrate with an existing credit grant: %v", err)
	}

	var id, kind string
	var amount int64
	var date time.Time
	if err := d.Pool.QueryRow(ctx, `SELECT invoice_id::text, kind, amount_usd_micros, create_time FROM billing_invoices
		WHERE billing_account_id = $1 AND paddle_transaction_id = $2`, accountID, transactionID).
		Scan(&id, &kind, &amount, &date); err != nil {
		t.Fatal(err)
	}
	if id != grantID || kind != "manual_top_up" || amount != 5000000 || !date.Equal(created) {
		t.Fatalf("migrated invoice = %s, %s, %d at %v", id, kind, amount, date)
	}
}

// TestPendingReversalMigrationMovesLegacyRows is the two-version fixture of
// migration 00018. The database is at migration 00017, whose release stores a
// pending `chargeback_reverse` in pending_credit_adjustments next to an
// ordinary pending refund. Migration 00018 moves the reversal to
// pending_credit_reversals, keeps the refund, keeps the 00017 INSERT working
// and leaves nothing for the unfiltered drain of the release before 00017.
func TestPendingReversalMigrationMovesLegacyRows(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 17))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)

	created := time.Date(2026, 1, 2, 3, 4, 5, 678901000, time.UTC)
	for _, row := range []struct {
		id, transaction, action string
		amount                  int64
		at                      time.Time
	}{
		{"adj_refund", "txn_a", "refund", 3000000, created},
		{"adj_chargeback", "txn_a", "chargeback", 4000000, created.Add(time.Second)},
		{"adj_reversal", "txn_a", "chargeback_reverse", 5000000, created.Add(2 * time.Second)},
		{"adj_reversal_other", "txn_b", "chargeback_reverse", 6000000, created.Add(3 * time.Second)},
	} {
		if _, err := d.Pool.Exec(ctx, `INSERT INTO pending_credit_adjustments (paddle_adjustment_id, paddle_transaction_id,
			action, amount_usd_micros, create_time) VALUES ($1, $2, $3, $4, $5)`,
			row.id, row.transaction, row.action, row.amount, row.at); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Migrate(ctx, discard()); err != nil {
		t.Fatalf("migrate with pending reversals: %v", err)
	}

	// The reversals moved with their transaction, amount and creation time.
	rows, err := d.Pool.Query(ctx, `SELECT paddle_adjustment_id, paddle_transaction_id, amount_usd_micros, create_time
		FROM pending_credit_reversals ORDER BY create_time`)
	if err != nil {
		t.Fatal(err)
	}
	type reversal struct {
		ID, Transaction string
		Amount          int64
		At              time.Time
	}
	got, err := pgx.CollectRows(rows, pgx.RowToStructByPos[reversal])
	if err != nil {
		t.Fatal(err)
	}
	want := []reversal{
		{"adj_reversal", "txn_a", 5000000, created.Add(2 * time.Second)},
		{"adj_reversal_other", "txn_b", 6000000, created.Add(3 * time.Second)},
	}
	if len(got) != len(want) {
		t.Fatalf("pending reversals = %v, want %v", got, want)
	}
	for i := range want {
		if got[i].ID != want[i].ID || got[i].Transaction != want[i].Transaction ||
			got[i].Amount != want[i].Amount || !got[i].At.Equal(want[i].At) {
			t.Fatalf("pending reversal %d = %v, want %v", i, got[i], want[i])
		}
	}

	// The release before 00017 drains pending_credit_adjustments with an
	// unfiltered SELECT and applies every row as a debit. It finds the refund
	// and the chargeback only, and the reversals stay.
	rows, err = d.Pool.Query(ctx, `SELECT paddle_adjustment_id FROM pending_credit_adjustments ORDER BY create_time`)
	if err != nil {
		t.Fatal(err)
	}
	drain, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if len(drain) != 2 || drain[0] != "adj_refund" || drain[1] != "adj_chargeback" {
		t.Fatalf("legacy drain sees %v, want the refund and the chargeback", drain)
	}

	// A 00017 release that still runs keeps its INSERT working, because the
	// action constraint keeps the value until no such release can run. The
	// current release reads that row from either table.
	if _, err := d.Pool.Exec(ctx, `INSERT INTO pending_credit_adjustments (paddle_adjustment_id, paddle_transaction_id,
		action, amount_usd_micros, create_time) VALUES ('adj_late', 'txn_c', 'chargeback_reverse', 1, $1)`, created); err != nil {
		t.Fatalf("00017 release INSERT after migration 00018: %v", err)
	}
	if err := d.Migrate(ctx, discard()); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
}

// stalledListener is a TCP server that accepts every connection and never
// replies. The first accepted connection is signalled once on Accepted; later
// accepts never block on that signal. Cleanup closes the listener, joins the
// accept goroutine and closes every accepted socket.
type stalledListener struct {
	Addr     string
	Accepted <-chan struct{}

	listener net.Listener
	done     chan struct{}
	mu       sync.Mutex
	conns    []net.Conn
	closed   bool
}

func newStalledListener(t *testing.T) *stalledListener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan struct{}, 1)
	s := &stalledListener{
		Addr:     listener.Addr().String(),
		Accepted: accepted,
		listener: listener,
		done:     make(chan struct{}),
	}
	go func() {
		defer close(s.done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.conns = append(s.conns, conn)
			s.mu.Unlock()
			// Non-blocking: only the first readiness signal fits in the
			// buffer, so a burst of accepts never stalls the loop.
			select {
			case accepted <- struct{}{}:
			default:
			}
		}
	}()
	t.Cleanup(s.close)
	return s
}

// close is idempotent. It closes the listener, waits for the accept loop to
// return and closes every accepted socket.
func (s *stalledListener) close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()
	_ = s.listener.Close()
	<-s.done
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, conn := range s.conns {
		_ = conn.Close()
	}
}

// TestStalledListenerCleanupHandlesManyConnections dials more connections than
// any fixed buffer holds and requires cleanup to return and close every socket.
func TestStalledListenerCleanupHandlesManyConnections(t *testing.T) {
	const dials = 20
	s := newStalledListener(t)
	clients := make([]net.Conn, 0, dials)
	for range dials {
		conn, err := net.Dial("tcp", s.Addr)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		clients = append(clients, conn)
	}
	// Wait until the server side has accepted every connection.
	deadline := time.Now().Add(10 * time.Second)
	for {
		s.mu.Lock()
		n := len(s.conns)
		s.mu.Unlock()
		if n == dials {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("accepted %d connections, want %d", n, dials)
		}
		time.Sleep(5 * time.Millisecond)
	}

	cleaned := make(chan struct{})
	go func() {
		s.close()
		close(cleaned)
	}()
	select {
	case <-cleaned:
	case <-time.After(10 * time.Second):
		t.Fatal("cleanup blocked after many accepts")
	}
	// Every accepted socket is closed, so each client sees EOF.
	for i, conn := range clients {
		if err := conn.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
			t.Fatalf("client %d read error = %v, want EOF after server cleanup", i, err)
		}
	}
}

// TestCloseDoesNotWaitForStalledPreconnect uses a TCP server that accepts
// connections and never replies. A positive pool_min_conns starts background
// connection attempts, and Close must cut them instead of waiting for
// connect_timeout.
func TestCloseDoesNotWaitForStalledPreconnect(t *testing.T) {
	t.Setenv("PGSERVICE", "")
	stalled := newStalledListener(t)
	accepted := stalled.Accepted

	url := "postgres://user@" + stalled.Addr +
		"/none?sslmode=disable&connect_timeout=20&pool_min_conns=1&pool_max_conns=2"
	d, err := db.Open(context.Background(), url)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	select {
	case <-accepted:
	case <-time.After(10 * time.Second):
		d.Close()
		t.Fatal("pool did not start a preconnect")
	}
	start := time.Now()
	closed := make(chan struct{})
	go func() {
		d.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatalf("Close still blocked %v after it started, want it to cut the stalled handshake", time.Since(start))
	}
}
