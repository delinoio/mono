// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"encoding/base64"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/sandrun-api/internal/config"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

// stalledPostgresServer accepts TCP connections and never answers the
// PostgreSQL handshake. It reports each connection once the client's startup
// message has arrived, so a test knows that the connection reached the
// unanswered handshake and not only the TCP accept queue.
type stalledPostgresServer struct {
	addr string

	listener  net.Listener
	done      chan struct{}
	handshake chan string

	mu    sync.Mutex
	conns []net.Conn
	wg    sync.WaitGroup
}

func newStalledPostgresServer(t *testing.T) *stalledPostgresServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &stalledPostgresServer{
		addr:      ln.Addr().String(),
		listener:  ln,
		done:      make(chan struct{}),
		handshake: make(chan string, 64),
	}
	s.wg.Add(1)
	go s.acceptLoop()
	// Release every socket and join every goroutine, also when the test fails.
	t.Cleanup(s.close)
	return s
}

func (s *stalledPostgresServer) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns = append(s.conns, conn)
		s.mu.Unlock()
		s.wg.Add(1)
		go s.stall(conn)
	}
}

// stall reads the first byte of the startup message, reports the connection
// and then holds it open without replying until the server closes.
func (s *stalledPostgresServer) stall(conn net.Conn) {
	defer s.wg.Done()
	var first [1]byte
	if _, err := conn.Read(first[:]); err != nil {
		return
	}
	select {
	case s.handshake <- conn.RemoteAddr().String():
	default:
	}
	<-s.done
}

func (s *stalledPostgresServer) close() {
	close(s.done)
	_ = s.listener.Close()
	s.mu.Lock()
	for _, conn := range s.conns {
		_ = conn.Close()
	}
	s.mu.Unlock()
	s.wg.Wait()
}

// waitForHandshakes waits until n distinct connections have sent their
// startup message and are waiting for an answer that never comes.
func (s *stalledPostgresServer) waitForHandshakes(n int, timeout time.Duration) (int, bool) {
	seen := make(map[string]struct{})
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for len(seen) < n {
		select {
		case addr := <-s.handshake:
			seen[addr] = struct{}{}
		case <-deadline.C:
			return len(seen), false
		}
	}
	return len(seen), true
}

// TestOwnSandRollbackReturnsWhileStartupPreconnectStalls cancels the helper
// after two startup connections are stuck in the PostgreSQL handshake: the
// foreground ping and the background preconnect of pool_min_conns=1. A pool
// without the preconnect reaches only one stalled handshake, so the readiness
// wait fails the test instead of passing on the foreground ping alone.
func TestOwnSandRollbackReturnsWhileStartupPreconnectStalls(t *testing.T) {
	t.Parallel()

	const (
		wantHandshakes   = 2
		readinessTimeout = 10 * time.Second
		returnTimeout    = 10 * time.Second
	)
	server := newStalledPostgresServer(t)
	url := "postgres://sandrun:fixture-password@" + server.addr +
		"/sandrun?sslmode=disable&connect_timeout=60&pool_min_conns=1"

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	results := make(chan string, 1)
	go func() { results <- ownSandRollback(ctx, []string{"status"}, url, "") }()
	// Join the helper before the fixture closes, even when the test fails.
	var result string
	returned := false
	defer func() {
		cancel()
		if !returned {
			<-results
		}
	}()

	if got, ok := server.waitForHandshakes(wantHandshakes, readinessTimeout); !ok {
		t.Fatalf("%d startup connections reached the unanswered handshake within %v, want %d",
			got, readinessTimeout, wantHandshakes)
	}
	select {
	case result = <-results:
		returned = true
		t.Fatalf("ownSandRollback returned %q before the cancellation while the handshakes were withheld", result)
	default:
	}

	start := time.Now()
	cancel()
	select {
	case result = <-results:
		returned = true
	case <-time.After(returnTimeout):
		t.Fatalf("ownSandRollback did not return within %v after the cancellation, want it before the pool connect timeout", returnTimeout)
	}
	if result != "database-error" {
		t.Errorf("result = %q, want database-error", result)
	}
	if elapsed := time.Since(start); elapsed > returnTimeout {
		t.Errorf("ownSandRollback returned %v after the cancellation, want within %v", elapsed, returnTimeout)
	}
}

// TestRollbackAndServerDeriveTheSameDatabaseTarget checks that the helper and
// the server read the same primary and direct URLs for the same environment.
// Each case lists the database name that pgx must derive, so a fixture that
// both entry points reject or misread cannot pass on agreement alone. The
// direct URL is the primary URL with application_name=direct added to its
// query: "?" for a URL without a query, "&" for one with a query, and the ASCII
// padding stays outside the whole URL.
func TestRollbackAndServerDeriveTheSameDatabaseTarget(t *testing.T) {
	t.Parallel()

	const (
		directApplicationName = "direct"
		nbsp                  = "\u00a0"
		ideographicSpace      = "\u3000"
	)
	secretKeys := "k1:" + base64.StdEncoding.EncodeToString(make([]byte, 32))
	for _, tc := range []struct{ name, value, directValue, wantDatabase string }{
		{
			"plain",
			"postgres://sandrun@db.example/sandrun",
			"postgres://sandrun@db.example/sandrun?application_name=direct",
			"sandrun",
		},
		{
			"ASCII padding",
			" \t\r\n\v\fpostgres://sandrun@db.example/sandrun \n",
			" \t\r\n\v\fpostgres://sandrun@db.example/sandrun?application_name=direct \n",
			"sandrun",
		},
		{
			"percent-encoded space",
			"postgres://sandrun@db.example/sandrun%20",
			"postgres://sandrun@db.example/sandrun%20?application_name=direct",
			"sandrun ",
		},
		{
			"raw trailing non-breaking space",
			"postgres://sandrun@db.example/?dbname=sandrun" + nbsp,
			"postgres://sandrun@db.example/?dbname=sandrun" + nbsp + "&application_name=direct",
			"sandrun" + nbsp,
		},
		{
			"percent-encoded trailing non-breaking space",
			"postgres://sandrun@db.example/?dbname=sandrun%C2%A0",
			"postgres://sandrun@db.example/?dbname=sandrun%C2%A0&application_name=direct",
			"sandrun" + nbsp,
		},
		{
			"trailing ideographic space",
			"postgres://sandrun@db.example/?dbname=sandrun" + ideographicSpace,
			"postgres://sandrun@db.example/?dbname=sandrun" + ideographicSpace + "&application_name=direct",
			"sandrun" + ideographicSpace,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := map[string]string{
				config.EnvDatabaseURL:       tc.value,
				config.EnvDirectDatabaseURL: tc.directValue,
				"LOGTO_TOKEN_ENDPOINT":      "https://issuer.example/oidc/token", "ACCOUNTS_API_URL": "https://accounts.example", "LOGTO_M2M_CLIENT_ID": "sandrun", "LOGTO_M2M_CLIENT_SECRET": "fixture", "SANDCREW_CLIENT_ID": "sandcrew",
				config.EnvLogtoIssuer: "https://tenant.logto.app/oidc",
				config.EnvSecretKeys:  secretKeys,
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
			for _, target := range []struct {
				name                 string
				rollback, server     string
				wantApplicationName  string
				checkApplicationName bool
			}{
				{"primary", databaseURL, cfg.DatabaseURL, "", false},
				{"direct", directURL, cfg.DirectDatabaseURL, directApplicationName, true},
			} {
				rollbackCfg, rollbackErr := pgxpool.ParseConfig(target.rollback)
				if rollbackErr != nil {
					t.Fatalf("%s: rollback URL does not parse: %v", target.name, rollbackErr)
				}
				serverCfg, serverErr := pgxpool.ParseConfig(target.server)
				if serverErr != nil {
					t.Fatalf("%s: server URL does not parse: %v", target.name, serverErr)
				}
				if rollbackCfg.ConnConfig.ConnString() != serverCfg.ConnConfig.ConnString() {
					t.Fatalf("%s: rollback target differs from server target", target.name)
				}
				for entry, parsed := range map[string]*pgxpool.Config{"rollback": rollbackCfg, "server": serverCfg} {
					if got := parsed.ConnConfig.Database; got != tc.wantDatabase {
						t.Fatalf("%s: %s database = %q, want %q", target.name, entry, got, tc.wantDatabase)
					}
					if !target.checkApplicationName {
						continue
					}
					if got := parsed.ConnConfig.RuntimeParams["application_name"]; got != target.wantApplicationName {
						t.Fatalf("%s: %s application_name = %q, want %q",
							target.name, entry, got, target.wantApplicationName)
					}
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
			name:       "pending exec reservation of a deleting runner",
			seed:       "UPDATE runners SET state = 6, pending_program_exec_id = gen_random_uuid()",
			wantCursor: "pending", wantSurplus: "clear", wantRenewal: "clear",
		},
		{
			name:       "retained deleted runner with an exec reservation",
			seed:       "UPDATE runners SET state = 7, pending_program_exec_id = gen_random_uuid()",
			wantCursor: "clear", wantSurplus: "clear", wantRenewal: "clear",
		},
		{
			name:       "retained deleted runner with a legacy start",
			seed:       "UPDATE runners SET state = 7, legacy_cursor_start = true",
			wantCursor: "clear", wantSurplus: "clear", wantRenewal: "clear",
		},
		{
			name:       "retained failed runner without cleanup",
			seed:       "UPDATE runners SET state = 8, legacy_cursor_start = true",
			wantCursor: "clear", wantSurplus: "clear", wantRenewal: "clear",
		},
		{
			name:       "failed runner with pending cleanup",
			seed:       "UPDATE runners SET state = 8, sandbox_cleanup = true, pending_program_exec_id = gen_random_uuid()",
			wantCursor: "pending", wantSurplus: "clear", wantRenewal: "clear",
		},
		{
			name:       "deleted runner with pending cleanup",
			seed:       "UPDATE runners SET state = 7, sandbox_cleanup = true, legacy_cursor_start = true",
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

			url := dbtest.NewURLAtVersion(t, 34)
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
