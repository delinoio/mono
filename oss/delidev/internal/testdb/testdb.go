// SPDX-License-Identifier: Apache-2.0

// Package testdb gives each test a PostgreSQL database of its own.
package testdb

import (
	"context"
	"crypto/rand"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// EnvVar holds the URL of a PostgreSQL server where the tests may create
// databases.
const EnvVar = "DELIDEV_RELAY_TEST_DATABASE_URL"

// New creates an empty database, drops it when the test ends and returns its
// URL. It skips the test when the variable is not set.
func New(t testing.TB) string {
	t.Helper()
	admin := os.Getenv(EnvVar)
	if admin == "" {
		t.Skipf("%s is not set; skipping a PostgreSQL test", EnvVar)
	}
	u, err := url.Parse(admin)
	if err != nil {
		// The parse error can quote the URL.
		t.Fatalf("%s is not a URL", EnvVar)
	}
	name := "delidev_relay_test_" + strings.ToLower(rand.Text())
	execute(t, admin, "CREATE DATABASE "+name)
	t.Cleanup(func() { execute(t, admin, "DROP DATABASE "+name+" WITH (FORCE)") })
	u.Path = "/" + name
	return u.String()
}

func execute(t testing.TB, admin, statement string) {
	t.Helper()
	// The context of the test is done when its cleanup runs.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatalf("connect to the test server: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, statement); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}
