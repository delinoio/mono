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
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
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

const (
	pendingTestOrganization = "00000000-0000-0000-0000-000000000001"
	pendingTestInstallation = "00000000-0000-0000-0000-0000000000b1"
	pendingTestIntegration  = "00000000-0000-0000-0000-0000000000c1"
)

// pendingClaimInsert inserts one pending vendor claim with the given renewal
// flag (migration 00022). The vendor request ID makes each row unique.
func pendingClaimInsert(requestID, vendorRequestID string, renewal bool) string {
	flag := "false"
	if renewal {
		flag = "true"
	}
	return `INSERT INTO pending_agent_claims (request_id, organization_id, agent_integration_id, vendor,
		vendor_request_id, renewal) VALUES ('` + requestID + `', '` + pendingTestOrganization + `', '` +
		pendingTestIntegration + `', 1, '` + vendorRequestID + `', ` + flag + `)`
}

// seedPendingStateFixture inserts one organization, one GitHub installation and
// one runner without a Cursor reservation, one unclaimed surplus check and one
// agent integration (the owner of pending claims), so the probes start from
// "clear".
func seedPendingStateFixture(t *testing.T, url string) {
	t.Helper()
	d, err := dbtest.OpenWithin(t.Context(), url, dbtest.OpenTimeout)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	// pgx cannot send several statements with arguments in one call.
	for _, statement := range []string{
		`INSERT INTO organizations (organization_id, name, create_time)
			VALUES ('` + pendingTestOrganization + `', 'pending-state', now())`,
		`INSERT INTO agent_integrations (agent_integration_id, organization_id, vendor, name, create_time, update_time)
			VALUES ('` + pendingTestIntegration + `', '` + pendingTestOrganization + `', 1, 'integration', now(), now())`,
		`INSERT INTO github_installations (installation_id, organization_id, github_installation_id,
			github_account_login, github_account_id, state, github_runner_group_id, runner_group_name,
			linked_by_user_id, create_time, update_time)
			VALUES ('` + pendingTestInstallation + `', '` + pendingTestOrganization + `', 1, 'fixture', 1, 1, 1, 'group', 'user', now(), now())`,
		`INSERT INTO runners (runner_id, organization_id, runner_profile_id, kind, guest_os, state,
			idempotency_key, create_request, create_time, update_time)
			VALUES ('00000000-0000-0000-0000-0000000000a1', '` + pendingTestOrganization + `', gen_random_uuid(), 3, 1, 3,
			gen_random_uuid(), ''::bytea, now(), now())`,
		`INSERT INTO github_surplus_checks (installation_id, runner_profile_id, organization_id, generation)
			VALUES ('` + pendingTestInstallation + `', gen_random_uuid(), '` + pendingTestOrganization + `', gen_random_uuid())`,
	} {
		if _, err := d.Pool.Exec(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
}

// TestOwnSandRollbackPendingStateProbes seeds the state that an older worker
// cannot recover on a disposable database and checks that each probe reports
// it, and only it, so the deployer can reject such a target before it starts.
func TestOwnSandRollbackPendingStateProbes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		seed string
		// want maps each probe to its expected outcome.
		wantCursor, wantSurplus, wantRenewal string
	}{
		{name: "empty state", wantCursor: "clear", wantSurplus: "clear", wantRenewal: "clear"},
		{
			name:       "pending Cursor exec reservation",
			seed:       "UPDATE runners SET pending_program_exec_id = gen_random_uuid()",
			wantCursor: "pending", wantSurplus: "clear", wantRenewal: "clear",
		},
		{
			name:       "legacy Cursor start",
			seed:       "UPDATE runners SET legacy_cursor_start = true",
			wantCursor: "pending", wantSurplus: "clear", wantRenewal: "clear",
		},
		{
			name: "retained surplus claim",
			seed: `UPDATE github_surplus_checks
				SET claimed_runner_id = gen_random_uuid(), claimed_registration_id = 42`,
			wantCursor: "clear", wantSurplus: "pending", wantRenewal: "clear",
		},
		{
			// An admission that is not a renewal needs no renewal recovery.
			name:       "pending claim without renewal",
			seed:       pendingClaimInsert("00000000-0000-0000-0000-0000000000d1", "plain", false),
			wantCursor: "clear", wantSurplus: "clear", wantRenewal: "clear",
		},
		{
			name:       "pending vendor renewal marker",
			seed:       pendingClaimInsert("00000000-0000-0000-0000-0000000000d2", "renewal", true),
			wantCursor: "clear", wantSurplus: "clear", wantRenewal: "pending",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			url := dbtest.NewURL(t)
			seedPendingStateFixture(t, url)
			if tc.seed != "" {
				d, err := dbtest.OpenWithin(t.Context(), url, dbtest.OpenTimeout)
				if err != nil {
					t.Fatal(err)
				}
				defer d.Close()
				if _, err := d.Pool.Exec(t.Context(), tc.seed); err != nil {
					t.Fatal(err)
				}
			}
			if got := ownSandRollback(t.Context(), []string{"pending-cursor-start"}, url, ""); got != tc.wantCursor {
				t.Errorf("pending-cursor-start = %q, want %q", got, tc.wantCursor)
			}
			if got := ownSandRollback(t.Context(), []string{"pending-surplus-claims"}, url, ""); got != tc.wantSurplus {
				t.Errorf("pending-surplus-claims = %q, want %q", got, tc.wantSurplus)
			}
			if got := ownSandRollback(t.Context(), []string{"pending-renewal-recovery"}, url, ""); got != tc.wantRenewal {
				t.Errorf("pending-renewal-recovery = %q, want %q", got, tc.wantRenewal)
			}
			// The probes only read: the fence stays open.
			if got := ownSandRollback(t.Context(), []string{"status"}, url, ""); got != "open" {
				t.Errorf("status after probes = %q, want open", got)
			}
		})
	}
}

func TestOwnSandRollbackPendingStateProbeRejectsExtraArguments(t *testing.T) {
	t.Parallel()

	url := dbtest.NewURL(t)
	for _, command := range []string{"pending-cursor-start", "pending-surplus-claims", "pending-renewal-recovery"} {
		if got := ownSandRollback(t.Context(), []string{command, "extra"}, url, ""); got != "invalid-command" {
			t.Errorf("%s with an extra argument = %q, want invalid-command", command, got)
		}
	}
}

// TestOwnSandRollbackPendingStateProbeReportsDatabaseFailure checks that an
// unreachable database never reads as "clear".
func TestOwnSandRollbackPendingStateProbeReportsDatabaseFailure(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	url := "postgres://sandrun:fixture-password@127.0.0.1:1/sandrun?sslmode=disable&connect_timeout=1"
	for _, command := range []string{"pending-cursor-start", "pending-surplus-claims", "pending-renewal-recovery"} {
		if got := ownSandRollback(ctx, []string{command}, url, ""); got != "database-error" {
			t.Errorf("%s = %q, want database-error", command, got)
		}
	}
}
