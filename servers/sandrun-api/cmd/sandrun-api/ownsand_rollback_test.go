// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"encoding/base64"
	"net"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/sandrun-api/internal/config"
)

func TestOwnSandRollbackReturnsWhileStartupPreconnectStalls(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() {
		close(done)
		_ = ln.Close()
	})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				<-done
				_ = conn.Close()
			}()
		}
	}()
	url := "postgres://sandrun:fixture-password@" + ln.Addr().String() +
		"/sandrun?sslmode=disable&connect_timeout=60&pool_min_conns=1"

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	result := ownSandRollback(ctx, []string{"status"}, url, "")
	if result != "database-error" {
		t.Errorf("result = %q, want database-error", result)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("ownSandRollback returned after %v, want it before the pool connect timeout", elapsed)
	}
}

// TestRollbackAndServerDeriveTheSameDatabaseTarget checks that the helper and
// the server read the same primary and direct URLs for the same environment.
func TestRollbackAndServerDeriveTheSameDatabaseTarget(t *testing.T) {
	t.Parallel()

	secretKeys := "k1:" + base64.StdEncoding.EncodeToString(make([]byte, 32))
	for _, tc := range []struct{ name, value string }{
		{"plain", "postgres://sandrun@db.example/sandrun"},
		{"ASCII padding", " \t\r\n\v\fpostgres://sandrun@db.example/sandrun \n"},
		{"percent-encoded space", "postgres://sandrun@db.example/sandrun%20"},
		{"raw trailing non-breaking space", "postgres://sandrun@db.example/?dbname=sandrun "},
		{"percent-encoded trailing non-breaking space", "postgres://sandrun@db.example/?dbname=sandrun%C2%A0"},
		{"trailing ideographic space", "postgres://sandrun@db.example/?dbname=sandrun　"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := map[string]string{
				config.EnvDatabaseURL:       tc.value,
				config.EnvDirectDatabaseURL: tc.value + "&application_name=direct",
				config.EnvLogtoIssuer:       "https://tenant.logto.app/oidc",
				config.EnvSecretKeys:        secretKeys,
			}
			lookup := func(name string) (string, bool) {
				v, ok := env[name]
				return v, ok
			}
			cfg, err := config.Load(lookup)
			if err != nil {
				t.Fatal(err)
			}
			databaseURL, directURL := rollbackDatabaseURLs(lookup)
			if databaseURL != cfg.DatabaseURL || directURL != cfg.DirectDatabaseURL {
				t.Fatalf("rollback = %q and %q, server = %q and %q",
					databaseURL, directURL, cfg.DatabaseURL, cfg.DirectDatabaseURL)
			}
			for _, pair := range [][2]string{{databaseURL, cfg.DatabaseURL}, {directURL, cfg.DirectDatabaseURL}} {
				rollbackCfg, rollbackErr := pgxpool.ParseConfig(pair[0])
				serverCfg, serverErr := pgxpool.ParseConfig(pair[1])
				if (rollbackErr == nil) != (serverErr == nil) {
					t.Fatalf("rollback parse error %v, server parse error %v", rollbackErr, serverErr)
				}
				if rollbackErr == nil && rollbackCfg.ConnConfig.ConnString() != serverCfg.ConnConfig.ConnString() {
					t.Fatalf("rollback target differs from server target")
				}
				if rollbackErr == nil && rollbackCfg.ConnConfig.Database != serverCfg.ConnConfig.Database {
					t.Fatalf("rollback database %q, server database %q",
						rollbackCfg.ConnConfig.Database, serverCfg.ConnConfig.Database)
				}
			}
		})
	}
}
