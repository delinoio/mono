// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/internal/dbtestslot"
)

const testPassword = "fake-password"

// setLeaseEnv gives lease a DATABASE_URL without a password, whose password
// comes from a passfile, and an empty TMPDIR, which it returns.
func setLeaseEnv(t *testing.T, admin *url.URL, password string) string {
	t.Helper()
	host, port := admin.Hostname(), admin.Port()
	if port == "" {
		port = "5432"
	}
	passfile := filepath.Join(t.TempDir(), "pgpass")
	line := strings.Join([]string{host, port, strings.TrimPrefix(admin.Path, "/"), admin.User.Username(), password}, ":")
	if err := os.WriteFile(passfile, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	withoutPassword := *admin
	withoutPassword.User = url.User(admin.User.Username())
	tmp := t.TempDir()
	t.Setenv("DATABASE_URL", withoutPassword.String())
	t.Setenv("PGPASSFILE", passfile)
	t.Setenv("PGPASSWORD", "")
	t.Setenv("TMPDIR", tmp)
	return tmp
}

func assertEmpty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("TMPDIR holds %d entries after the lease, such as %s", len(entries), entries[0].Name())
	}
}

func TestLeaseRemovesPassfileAfterFailedConnection(t *testing.T) { //nolint:paralleltest // Not parallel: setLeaseEnv changes the process environment.
	// A port that refuses connections: bind one and close it.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	admin := &url.URL{Scheme: "postgres", User: url.User("probe"), Host: address, Path: "/postgres", RawQuery: "sslmode=disable"}
	tmp := setLeaseEnv(t, admin, testPassword)

	err = lease(strings.NewReader(""), io.Discard)
	if err == nil || err.Error() != "cannot connect to the Postgres admin database" {
		t.Errorf("lease error = %v", err)
	}
	assertEmpty(t, tmp)
}

func TestLeaseRemovesPassfileAfterUse(t *testing.T) { //nolint:paralleltest // Not parallel: setLeaseEnv changes the process environment.
	// It borrows the URL of accounts-api, as the dbfixture tests do.
	raw := dbfixture.Fixture{EnvVar: "ACCOUNTS_TEST_DATABASE_URL"}.AdminURL(t)
	admin, err := url.Parse(raw)
	if err != nil || admin.User == nil {
		t.Skip("the test database URL is not a URL with a user")
	}
	password, ok := admin.User.Password()
	if !ok || password == "" || admin.Port() == "" || admin.Path == "" {
		t.Skip("the test database URL needs a password, a port and a database")
	}
	dbtestslot.Acquire(t, raw)
	tmp := setLeaseEnv(t, admin, password)

	input, closeInput := io.Pipe()
	output, childOutput := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := lease(input, childOutput)
		childOutput.CloseWithError(err)
		done <- err
	}()
	t.Cleanup(func() { _ = closeInput.Close() })

	var child string
	if err := json.NewDecoder(output).Decode(&child); err != nil {
		t.Fatal("read the child URL:", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	conn, err := dbfixture.Connect(ctx, child)
	if err != nil {
		t.Fatal("the child URL does not authenticate while the lease is open")
	}
	var one int
	if err := conn.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil || one != 1 {
		t.Errorf("SELECT 1 = %d, %v", one, err)
	}
	if err := conn.Close(ctx); err != nil {
		t.Error(err)
	}

	if err := closeInput.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Errorf("lease error = %v", err)
	}
	if _, err := dbfixture.Connect(ctx, child); err == nil {
		t.Error("the database of the child URL still accepts connections")
	}
	assertEmpty(t, tmp)
}
