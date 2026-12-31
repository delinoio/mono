// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/config"
	"github.com/delinoio/mono/servers/accounts-api/internal/db"
	"github.com/delinoio/mono/servers/accounts-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/internal/telemetry"
	"github.com/jackc/pgx/v5/pgconn"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	collectorpb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/proto"
)

const (
	otelResourceAttributes = "OTEL_RESOURCE_ATTRIBUTES"
	otelServiceName        = "OTEL_SERVICE_NAME"
)

// runEnv returns the configuration that lets run start without external
// services. The database pool opens lazily and RUN_MIGRATIONS=false skips the
// migrations. Empty OpenTelemetry settings keep resource detection and export
// independent of the test process environment. Empty values for the optional
// settings that the fixtures do not need keep config.Load on their defaults;
// Load treats an empty value as unset.
func runEnv(metricsAddr string) map[string]string {
	return map[string]string{
		"DATABASE_URL":                 "postgres://accounts@127.0.0.1:1/accounts?connect_timeout=1",
		"RUN_MIGRATIONS":               "false",
		"ADDR":                         "127.0.0.1:0",
		"METRICS_ADDR":                 metricsAddr,
		config.EnvLogLevel:             "error",
		"LOGTO_ISSUER":                 "http://127.0.0.1:1/oidc",
		"LOGTO_MANAGEMENT_ENDPOINT":    "http://127.0.0.1:1",
		"LOGTO_M2M_CLIENT_ID":          "run-test",
		"LOGTO_M2M_CLIENT_SECRET":      "run-test-secret",
		"RESEND_API_KEY":               "re_run_test",
		"EMAIL_FROM":                   "billing@example.com",
		"PADDLE_ENVIRONMENT":           "sandbox",
		"PADDLE_API_KEY":               "pdl_run_test",
		"PADDLE_WEBHOOK_SECRET":        "pdl_ntfset_run_test",
		"PADDLE_SUBSCRIPTION_PRICE_ID": "pri_01aaaaaaaaaaaaaaaaaaaaaaaa",
		"PADDLE_TOP_UP_PRODUCT_ID":     "pro_01bbbbbbbbbbbbbbbbbbbbbbbb",

		// Optional settings that a caller's environment could set to a value
		// that fails validation before run binds the metrics listener.
		config.EnvDirectDatabaseURL:       "",
		config.EnvLogtoAudience:           "",
		config.EnvLogtoManagementResource: "",
		config.EnvCORSOrigins:             "",
		config.EnvWebOrigin:               "",
		config.EnvUsageServiceClients:     "",

		otelResourceAttributes:           "",
		otelServiceName:                  "",
		telemetry.EnvOTLPEndpoint:        "",
		telemetry.EnvOTLPMetricsEndpoint: "",
		telemetry.EnvOTLPLogsEndpoint:    "",

		// run builds the error report client from the DSN before it binds
		// the metrics listener, so an inherited malformed value would fail
		// startup before the expected listen error.
		telemetry.EnvSentryDSN: "",
	}
}

// Environment variables that make pgx read a connection service profile. The
// run fixtures use a literal DATABASE_URL, so an inherited profile can only
// break them.
const (
	envPGService     = "PGSERVICE"
	envPGServiceFile = "PGSERVICEFILE"
)

func setRunEnv(t *testing.T, metricsAddr string) {
	t.Helper()
	// pgx merges the profile that PGSERVICE names into every connection
	// setting. A stale name or file from the caller would make db.OpenWithDirect
	// fail on the missing service before run binds the metrics listener.
	t.Setenv(envPGService, "")
	t.Setenv(envPGServiceFile, "")
	for name, value := range runEnv(metricsAddr) {
		t.Setenv(name, value)
	}
}

// writeChildDatabaseService writes a pg_service.conf under t.TempDir() that
// describes the database url resolves to in this process, and returns the
// DATABASE_URL and the environment for a subprocess that starts with an empty
// PG* environment. pgx resolves url here, with the parent's PGSERVICE,
// PGSERVICEFILE, PGPORT and so on, so a fixture URL that depends on a service
// profile reaches the same database from the child. The generated file keeps
// the credentials out of the child's command line and environment values.
func writeChildDatabaseService(t *testing.T, url string) (databaseURL string, env map[string]string) {
	t.Helper()
	cfg, err := pgconn.ParseConfig(url)
	if err != nil {
		t.Fatal("parse fixture URL: invalid database configuration")
	}
	file := filepath.Join(t.TempDir(), "pg_service.conf")
	content := fmt.Sprintf("[accounts_run_child]\nhost=%s\nport=%d\ndbname=%s\nuser=%s\npassword=%s\nsslmode=%s\n",
		cfg.Host, cfg.Port, cfg.Database, cfg.User, cfg.Password, serviceSSLMode(cfg))
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatalf("write child service file: %v", err)
	}
	return "postgres:///?service=accounts_run_child", map[string]string{envPGServiceFile: file}
}

// serviceSSLMode returns the sslmode that makes pgx rebuild the TLS settings
// of a parsed connection configuration. pgx expresses "prefer" as a TLS
// attempt followed by a plaintext fallback and "allow" as the reverse, so the
// mode comes from the primary configuration and every fallback. Inspecting
// only the primary configuration turns "allow" into "disable", which drops the
// TLS attempt that a server requiring TLS needs.
func serviceSSLMode(cfg *pgconn.Config) string {
	attempts := []bool{cfg.TLSConfig != nil}
	for _, fallback := range cfg.Fallbacks {
		attempts = append(attempts, fallback.TLSConfig != nil)
	}
	switch {
	case !slices.Contains(attempts, true):
		return "disable"
	case !slices.Contains(attempts, false):
		if cfg.TLSConfig.InsecureSkipVerify {
			return "require"
		}
		return "verify-full"
	case attempts[0]:
		return "prefer"
	default:
		return "allow"
	}
}

func TestRunRejectsInvalidResourceValueBeforeStartup(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	originalLogger := slog.Default()
	originalLogWriter, originalLogFlags := log.Writer(), log.Flags()
	t.Cleanup(func() {
		slog.SetDefault(originalLogger)
		log.SetOutput(originalLogWriter)
		log.SetFlags(originalLogFlags)
	})

	held := newTestListener(t)
	setRunEnv(t, held.Addr().String())
	t.Setenv(otelResourceAttributes, "deployment.environment=qa%ZZ")
	err := run(func(func() error) <-chan error {
		t.Fatal("billing worker dispatched with invalid telemetry configuration")
		return nil
	})
	const wantError = "OTEL_RESOURCE_ATTRIBUTES contains invalid percent encoding"
	if err == nil || err.Error() != wantError {
		t.Errorf("run error = %v, want %q", err, wantError)
	}
}

// TestRunFailsOnMetricsBindErrorBeforeStartingWorker verifies that a metrics
// listener that cannot be bound fails run before the billing worker starts, so
// no Paddle call can begin after run has returned.
func TestRunFailsOnMetricsBindErrorBeforeStartingWorker(t *testing.T) { //nolint:paralleltest // Not parallel: t.Setenv changes the process environment.
	inheritedResources := map[string]string{
		otelResourceAttributes: "invalid_fixture_attribute",
		otelServiceName:        "inherited-accounts-test",
	}
	for name, value := range inheritedResources {
		t.Setenv(name, value)
	}

	held := newTestListener(t)
	tests := []struct {
		name        string
		metricsAddr string
	}{
		{name: "address in use", metricsAddr: held.Addr().String()},
		// 192.0.2.1 is a TEST-NET-1 literal address (RFC 5737) that no host
		// assigns to an interface, so the operating system refuses the bind with
		// an address-not-available error. The literal needs no DNS lookup.
		{name: "address not assigned to the host", metricsAddr: "192.0.2.1:0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setRunEnv(t, tt.metricsAddr)
			assertRunMetricsBindError(t)
			if got := os.Getenv(otelServiceName); got != "" {
				t.Errorf("%s = %q inside the fixture; want empty", otelServiceName, got)
			}
		})
		for name, want := range inheritedResources {
			if got := os.Getenv(name); got != want {
				t.Errorf("after %s, %s = %q; want %q", tt.name, name, got, want)
			}
		}
	}
}

// runBindErrorTimeout bounds how long run may take to report a metrics listen
// error. The failure happens before any network call, so the value only has to
// exceed scheduling delay on a loaded runner.
const runBindErrorTimeout = 30 * time.Second

func assertRunMetricsBindError(t *testing.T) {
	t.Helper()
	originalLogger := slog.Default()
	originalLogWriter, originalLogFlags := log.Writer(), log.Flags()
	t.Cleanup(func() {
		slog.SetDefault(originalLogger)
		log.SetOutput(originalLogWriter)
		log.SetFlags(originalLogFlags)
	})

	var dispatches atomic.Int64
	dispatchWorker := func(func() error) <-chan error {
		dispatches.Add(1)
		result := make(chan error, 1)
		result <- nil
		return result
	}

	// Run in a goroutine under a deadline. If a regression lets run bind the
	// metrics listener, run enters normal serving and waits for an OS signal,
	// which a test cannot send portably. The deadline then reports a fixture
	// failure instead of a package-wide timeout. On that failure path the
	// goroutine stays blocked until the test process exits.
	runDone := make(chan error, 1)
	go func() { runDone <- run(dispatchWorker) }()
	var err error
	select {
	case err = <-runDone:
	case <-time.After(runBindErrorTimeout):
		t.Fatalf("run did not return within %s; the metrics listener bound instead of failing", runBindErrorTimeout)
	}
	if err == nil {
		t.Fatal("run succeeded; want the metrics listen error")
	}
	var opErr *net.OpError
	if !errors.As(err, &opErr) || opErr.Op != "listen" {
		t.Fatalf("run error = %v; want a listen error", err)
	}
	if got := dispatches.Load(); got != 0 {
		t.Errorf("billing worker dispatches = %d; want 0 after a metrics listen error", got)
	}
}

func TestMainExitDuringStartupMigration(t *testing.T) {
	t.Parallel()
	const childEnv = "ACCOUNTS_API_TEST_STARTUP_MIGRATION"
	if os.Getenv(childEnv) == "1" {
		main()
		os.Exit(0)
	}

	for _, tc := range []struct {
		name       string
		sendSignal bool
		// blockStatement starts the child at version 5 with a table lock held
		// by another session, so migration 6 waits inside its transaction
		// instead of waiting for the advisory lock.
		blockStatement bool
	}{
		{name: "shutdown during lock wait", sendSignal: true},
		{name: "shutdown during a blocked migration statement", sendSignal: true, blockStatement: true},
		{name: "migration failure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.sendSignal && runtime.GOOS == "windows" {
				t.Skip("sending SIGTERM to a subprocess requires POSIX signals")
			}
			var url string
			if tc.blockStatement {
				url = dbtest.NewURLAtVersion(t, 5)
			} else {
				url = dbtest.NewEmptyURL(t)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			database, err := db.Open(ctx, url)
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			fixture, err := database.Pool.Acquire(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer fixture.Release()
			if tc.blockStatement {
				// Migration 6 adds a column to top_ups and needs ACCESS
				// EXCLUSIVE, so an open ACCESS SHARE lock blocks it. Keep the
				// lock on this session until the child exits.
				if _, err = fixture.Exec(ctx, "BEGIN"); err == nil {
					_, err = fixture.Exec(ctx, "LOCK TABLE top_ups IN ACCESS SHARE MODE")
				}
			} else if tc.sendSignal {
				// Keep the lock on this session until the child exits.
				const migrationLockID int64 = 0x6163636f756e7473
				_, err = fixture.Exec(ctx, "SELECT pg_advisory_lock($1)", migrationLockID)
			} else {
				_, err = fixture.Exec(ctx, "CREATE TABLE billing_accounts (id integer)")
			}
			if err != nil {
				t.Fatal(err)
			}

			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(ctx, executable, "-test.run=^TestMainExitDuringStartupMigration$")
			env := runEnv("127.0.0.1:0")
			// The child starts with only this environment, so it cannot read the
			// parent's service profile. Give it a profile-free configuration of
			// the same database.
			var childDatabaseEnv map[string]string
			env["DATABASE_URL"], childDatabaseEnv = writeChildDatabaseService(t, url)
			maps.Copy(env, childDatabaseEnv)
			env["RUN_MIGRATIONS"] = "true"
			env[config.EnvLogLevel] = "info"
			env[childEnv] = "1"
			cmd.Env = make([]string, 0, len(env))
			for name, value := range env {
				cmd.Env = append(cmd.Env, name+"="+value)
			}
			var output bytes.Buffer
			cmd.Stdout, cmd.Stderr = &output, &output
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			// Wait runs in one goroutine so the observation loop can notice a
			// child that exits early. Its result is consumed exactly once.
			waitResult := make(chan error, 1)
			go func() { waitResult <- cmd.Wait() }()
			waited := false
			defer func() {
				if !waited {
					_ = cmd.Process.Kill()
					<-waitResult
				}
			}()

			wantStatus := 1
			if tc.sendSignal {
				// Goose polls with pg_try_advisory_lock. An idle session's last
				// query shows that its probe completed while we held the lock.
				// A blocked statement shows as a session that waits on a lock
				// with the migration statement as its query.
				waitingQuery := `SELECT EXISTS (
						SELECT FROM pg_stat_activity
						WHERE datname = current_database() AND state = 'idle'
						AND query LIKE 'SELECT pg_try_advisory_lock(%'
					)`
				if tc.blockStatement {
					waitingQuery = `SELECT EXISTS (
						SELECT FROM pg_stat_activity
						WHERE datname = current_database() AND wait_event_type = 'Lock'
						AND query LIKE '%ALTER TABLE top_ups ADD COLUMN cap_time%'
					)`
				}
				ticker := time.NewTicker(25 * time.Millisecond)
				defer ticker.Stop()
				for {
					var waiting bool
					// Observe on another connection: the fixture session holds an open
					// transaction, and pg_stat_activity is a snapshot per transaction.
					err := database.Pool.QueryRow(ctx, waitingQuery).Scan(&waiting)
					if err != nil {
						t.Fatalf("observe migration lock probe: %v", err)
					}
					if waiting {
						break
					}
					select {
					case err := <-waitResult:
						waited = true
						// Wait returned, so the output copiers are done and the
						// buffer is safe to read.
						t.Fatalf("child exited before probing the migration lock (exit code %d, wait error: %v, output: %s)",
							cmd.ProcessState.ExitCode(), err, output.String())
					case <-ctx.Done():
						t.Fatal("child did not probe the migration lock")
					case <-ticker.C:
					}
				}
				if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
					t.Fatal(err)
				}
				wantStatus = 0
			}
			err = <-waitResult
			waited = true
			logs := output.String()
			if status := cmd.ProcessState.ExitCode(); status != wantStatus {
				t.Errorf("exit status = %d, want %d (wait error: %v, output: %s)", status, wantStatus, err, logs)
			}
			for _, event := range []string{"server_started", "metrics_listener_started", "billing_worker_started"} {
				if strings.Contains(logs, `"msg":"`+event+`"`) {
					t.Errorf("child logged %s before startup completed: %s", event, logs)
				}
			}
			if tc.sendSignal {
				if strings.Contains(logs, `"msg":"server_exited"`) {
					t.Errorf("child logged a startup error after shutdown: %s", logs)
				}
			}
			if tc.blockStatement {
				// The canceled migration rolled back: the schema is still at
				// version 5 and has no cap_time column.
				if _, err := fixture.Exec(ctx, "ROLLBACK"); err != nil {
					t.Fatal(err)
				}
				var version int64
				if err := database.Pool.QueryRow(ctx, "SELECT max(version_id) FROM goose_db_version WHERE is_applied").Scan(&version); err != nil {
					t.Fatal(err)
				}
				var hasColumn bool
				if err := database.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM information_schema.columns
					WHERE table_name = 'top_ups' AND column_name = 'cap_time')`).Scan(&hasColumn); err != nil {
					t.Fatal(err)
				}
				if version != 5 || hasColumn {
					t.Errorf("schema version = %d, cap_time column = %t; want version 5 without the column", version, hasColumn)
				}
			}
			if tc.sendSignal {
				// A clean stop has no further log expectations.
			} else if !strings.Contains(logs, `"msg":"server_exited"`) ||
				!strings.Contains(logs, "apply migrations") || !strings.Contains(logs, "SQLSTATE 42P07") {
				t.Errorf("child did not log the duplicate-table migration failure: %s", logs)
			}
		})
	}
}

type exitRecord struct {
	Message string `json:"msg"`
	Level   string `json:"level"`
	Error   string `json:"error"`
	// Addr is set on server_started only. Exit records leave it empty, so the
	// exit comparisons below are unaffected.
	Addr string `json:"addr"`
}

// healthzReadyTimeout bounds how long the clean shutdown case waits for the
// child to answer GET /healthz after it announced its address. It stays well
// inside the 20 second context of the case.
const healthzReadyTimeout = 10 * time.Second

// healthzAttemptTimeout bounds one readiness request, so a listener that
// accepts and never answers cannot hold a single attempt until the deadline.
const healthzAttemptTimeout = time.Second

// waitHealthy polls GET /healthz on addr until it answers 200 or ctx ends. It
// returns the last failure when ctx ends first. Every request is bounded by
// healthzAttemptTimeout.
func waitHealthy(ctx context.Context, addr string) error {
	lastFailure := errors.New("no attempt made")
	for {
		attemptCtx, cancel := context.WithTimeout(ctx, healthzAttemptTimeout)
		resp := <-getAsyncContext(attemptCtx, "http://"+addr+"/healthz")
		cancel()
		switch {
		case resp.err != nil:
			lastFailure = fmt.Errorf("GET /healthz failed: %w", resp.err)
		case resp.status != http.StatusOK:
			lastFailure = fmt.Errorf("GET /healthz status = %d, want %d", resp.status, http.StatusOK)
		default:
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s did not serve /healthz before the deadline: %w", addr, lastFailure)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// signalWhenServing calls signal only after addr answers GET /healthz with
// 200 within timeout. It returns the readiness error without calling signal
// when the address never serves, so a child that announces an address and exits
// during startup cannot pass as a served shutdown.
func signalWhenServing(ctx context.Context, addr string, timeout time.Duration, signal func() error) error {
	readyCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := waitHealthy(readyCtx, addr); err != nil {
		return err
	}
	return signal()
}

func TestMainExitLogs(t *testing.T) {
	t.Parallel()
	const childEnv = "ACCOUNTS_API_TEST_MAIN_EXIT_LOGS"
	if os.Getenv(childEnv) == "1" {
		main()
		os.Exit(0)
	}

	held := newTestListener(t)
	addr := held.Addr().String()
	// Get the native bind error text because it differs between platforms.
	collision, err := net.Listen("tcp", addr)
	if err == nil {
		_ = collision.Close()
		t.Fatal("second listener bound the occupied address")
	}
	bindError := err.Error()

	for _, tc := range []struct {
		name, addr, level, wantError string
		configureOTLP, wantExport    bool
	}{
		{name: "bind failure", addr: addr, level: "error", wantError: bindError, configureOTLP: true, wantExport: true},
		{name: "invalid config", addr: addr, level: "bogus", wantError: `LOG_LEVEL must be one of debug, info, warn, error; got "bogus"`, configureOTLP: true},
		{name: "OTLP disabled", addr: addr, level: "error", wantError: bindError},
		{name: "clean shutdown", addr: "127.0.0.1:0", level: "info", configureOTLP: true, wantExport: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cleanShutdown := tc.wantError == ""
			if cleanShutdown && runtime.GOOS == "windows" {
				t.Skip("sending SIGTERM to a subprocess requires POSIX signals")
			}

			collector := &exitLogCollector{t: t}
			receiver := httptest.NewServer(collector)
			defer receiver.Close()

			env := runEnv("")
			env["ADDR"] = tc.addr
			env[config.EnvLogLevel] = tc.level
			if tc.configureOTLP {
				env[telemetry.EnvOTLPLogsEndpoint] = receiver.URL + "/v1/logs"
			}
			env[childEnv] = "1"

			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(ctx, executable, "-test.run=^TestMainExitLogs$")
			// Use only the fixture environment, so inherited OTEL settings,
			// proxies, and service credentials cannot affect the subprocess.
			cmd.Env = make([]string, 0, len(env))
			for name, value := range env {
				cmd.Env = append(cmd.Env, name+"="+value)
			}
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if cmd.ProcessState == nil {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
			}()

			var stdoutExits []exitRecord
			sentSignal := false
			var startupAddr string
			scanner := bufio.NewScanner(stdout)
			for scanner.Scan() {
				var record exitRecord
				if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
					t.Fatalf("invalid JSON log %q: %v", scanner.Text(), err)
				}
				switch record.Message {
				case "server_exited":
					stdoutExits = append(stdoutExits, record)
				case "server_started":
					if cleanShutdown && !sentSignal {
						startupAddr = record.Addr
						// Signal only after the child serves HTTP. A signal
						// that arrives right after server_started can win the
						// cancellation check that follows the startup
						// callback, and the child then exits successfully
						// without ever serving.
						err := signalWhenServing(ctx, startupAddr, healthzReadyTimeout, func() error {
							return cmd.Process.Signal(syscall.SIGTERM)
						})
						if err != nil {
							t.Fatalf("child announced %q but readiness or signalling failed: %v (stderr: %s)", startupAddr, err, &stderr)
						}
						sentSignal = true
					}
				}
			}
			if err := scanner.Err(); err != nil {
				t.Fatal(err)
			}
			err = cmd.Wait()
			wantStatus := 1
			var wantExits []exitRecord
			if cleanShutdown {
				wantStatus = 0
				if !sentSignal {
					t.Error("process did not log server_started before exiting")
				}
			} else {
				wantExits = []exitRecord{{Message: "server_exited", Level: "ERROR", Error: tc.wantError}}
			}
			if status := cmd.ProcessState.ExitCode(); status != wantStatus {
				t.Errorf("exit status = %d, want %d (wait error: %v, stderr: %s)", status, wantStatus, err, &stderr)
			}
			if !slices.Equal(stdoutExits, wantExits) {
				t.Errorf("stdout exit records = %+v, want %+v", stdoutExits, wantExits)
			}

			collector.mu.Lock()
			defer collector.mu.Unlock()
			wantShutdownRecords := 0
			if cleanShutdown {
				wantShutdownRecords = 1
			}
			if collector.shutdownCompleted != wantShutdownRecords {
				t.Errorf("OTLP server_shutdown_completed records = %d, want %d", collector.shutdownCompleted, wantShutdownRecords)
			}
			if tc.wantExport {
				if !slices.Equal(collector.exits, wantExits) {
					t.Errorf("OTLP exit records = %+v, want %+v", collector.exits, wantExits)
				}
				if cleanShutdown && !collector.sawStartup {
					t.Error("collector did not receive server_started")
				}
			} else if collector.requests != 0 {
				t.Errorf("OTLP requests = %d, want zero", collector.requests)
			}
		})
	}
}

type exitLogCollector struct {
	t *testing.T

	mu         sync.Mutex
	requests   int
	exits      []exitRecord
	sawStartup bool
	// shutdownCompleted counts exported server_shutdown_completed records,
	// which only a process that served and drained logs.
	shutdownCompleted int
}

func (c *exitLogCollector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.requests++
	if r.Method != http.MethodPost || r.URL.Path != "/v1/logs" {
		c.t.Errorf("unexpected OTLP request: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	body, err := io.ReadAll(r.Body)
	var req collectorpb.ExportLogsServiceRequest
	if err == nil {
		err = proto.Unmarshal(body, &req)
	}
	if err != nil {
		c.t.Errorf("cannot read OTLP request: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	for _, resource := range req.GetResourceLogs() {
		for _, scope := range resource.GetScopeLogs() {
			for _, record := range scope.GetLogRecords() {
				switch message := record.GetBody().GetStringValue(); message {
				case "server_started":
					c.sawStartup = true
				case "server_shutdown_completed":
					c.shutdownCompleted++
				case "server_exited":
					if severity := record.GetSeverityNumber(); severity != logspb.SeverityNumber_SEVERITY_NUMBER_ERROR {
						c.t.Errorf("OTLP exit severity = %v, want ERROR", severity)
					}
					exit := exitRecord{Message: message, Level: record.GetSeverityText()}
					for _, attr := range record.GetAttributes() {
						if attr.GetKey() == string(semconv.ExceptionMessageKey) {
							exit.Error = attr.GetValue().GetStringValue()
						}
					}
					c.exits = append(c.exits, exit)
				}
			}
		}
	}
	w.Header().Set("Content-Type", "application/x-protobuf")
	w.WriteHeader(http.StatusOK)
}
