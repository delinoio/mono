// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/delinoio/mono/go/ownsand"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandrun-api/internal/integration"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	linux   = sandrunv1.GuestOs_GUEST_OS_LINUX
	windows = sandrunv1.GuestOs_GUEST_OS_WINDOWS
)

func TestReleaseClaimCancelsVendorLockWait(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := &Hub{claimLocks: map[vendorRequestKey]*claimLock{}}
		claim := &Claim{OrganizationID: "org", VendorRequestID: "request"}
		key := vendorRequestKey{claim.OrganizationID, claim.Vendor, claim.VendorRequestID}
		unlock, err := h.lockVendorRequest(t.Context(), key)
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		result := make(chan error, 1)
		go func() {
			_, err := h.releaseClaim(ctx, claim, nil)
			result <- err
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case err := <-result:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("release = %v, want context canceled", err)
			}
		default:
			t.Fatal("release did not return while the vendor request lock was held")
		}
		if users := h.claimLocks[key].users; users != 1 {
			t.Fatalf("vendor request lock users = %d, want 1", users)
		}
	})
}

func TestPrepareOrgDeletionKeepsOtherAttemptStopped(t *testing.T) {
	h := &Hub{
		svc:     &api.Service{DB: dbtest.New(t)},
		stopped: map[string]int{},
		syncNow: make(chan struct{}, 1),
	}
	d := api.OrganizationDeletion{OrganizationID: api.NewID()}
	if err := h.prepareOrgDeletion(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := h.prepareOrgDeletion(ctx, d); !errors.Is(err, context.Canceled) {
		t.Fatalf("prepare error = %v, want context canceled", err)
	}
	if count := h.stopped[d.OrganizationID]; count != 1 {
		t.Fatalf("finished attempt affected the remaining stop, count = %d", count)
	}
	select {
	case <-h.syncNow:
		t.Fatal("watcher sync was scheduled while another attempt holds the stop")
	default:
	}
	h.resumeOrg(d.OrganizationID)
	if _, stopped := h.stopped[d.OrganizationID]; stopped {
		t.Fatal("organization stays stopped after both attempts finished")
	}
	select {
	case <-h.syncNow:
	default:
		t.Fatal("watcher sync is not scheduled")
	}
}

// reconcileHub returns a Hub with one unconfirmed hold of attempt on orgID. A
// second unit in stopped stands for the hold of another attempt when others
// is 1.
func reconcileHub(svc *api.Service, orgID, attemptID string, others int) *Hub {
	h := &Hub{
		svc:     svc,
		log:     slog.Default(),
		stopped: map[string]int{},
		syncNow: make(chan struct{}, 1),
	}
	h.stopped[orgID] = 1 + others
	h.holdUnconfirmed(orgID, attemptID)
	return h
}

func insertOrganization(t *testing.T, d *db.DB, orgID string, attemptID *string) {
	t.Helper()
	if _, err := d.Pool.Exec(t.Context(),
		"INSERT INTO organizations (organization_id, name, create_time, deletion_attempt_id) VALUES ($1, 'org', now(), $2)", orgID, attemptID); err != nil {
		t.Fatal(err)
	}
}

// TestReconcileUnconfirmedHolds covers the release of the hold of an attempt
// whose final deletion transaction had an unknown outcome. Only a fresh read
// that shows the organization gone, or its intent NULL or held by another
// attempt, releases the hold; the units of other attempts stay.
func TestReconcileUnconfirmedHolds(t *testing.T) {
	t.Parallel()
	attempt, newer := api.NewID(), api.NewID()
	for _, tt := range []struct {
		name        string
		row         bool
		intent      *string
		others      int
		wantStopped int
		wantSync    bool
	}{
		{name: "intent still names the attempt", row: true, intent: &attempt, wantStopped: 1},
		{name: "intent cleared", row: true, wantStopped: 0, wantSync: true},
		{name: "organization deleted", wantStopped: 0, wantSync: true},
		{name: "newer attempt keeps its own hold", row: true, intent: &newer, others: 1, wantStopped: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			database := dbtest.New(t)
			orgID := api.NewID()
			if tt.row {
				insertOrganization(t, database, orgID, tt.intent)
			}
			h := reconcileHub(&api.Service{DB: database}, orgID, attempt, tt.others)
			h.reconcileUnconfirmedHolds(t.Context())
			if got := h.stopped[orgID]; got != tt.wantStopped {
				t.Fatalf("stopped = %d, want %d", got, tt.wantStopped)
			}
			_, pending := h.unconfirmed[orgID][attempt]
			if released := tt.wantStopped < 1+tt.others; pending == released {
				t.Fatalf("pending hold = %t, want %t", pending, !released)
			}
			select {
			case <-h.syncNow:
				if !tt.wantSync {
					t.Fatal("watcher sync scheduled while a hold remains")
				}
			default:
				if tt.wantSync {
					t.Fatal("watcher sync is not scheduled after the last hold ended")
				}
			}
			// A second round must not release the unit again.
			h.reconcileUnconfirmedHolds(t.Context())
			if got := h.stopped[orgID]; got != tt.wantStopped {
				t.Fatalf("stopped after the second round = %d, want %d", got, tt.wantStopped)
			}
		})
	}
}

// A failed read keeps the hold. A closed pool makes every read fail. The test
// needs no database; see newClosedPool.
func TestReconcileUnconfirmedHoldsKeepsHoldOnReadFailure(t *testing.T) {
	// Not parallel: newClosedPool calls t.Setenv.
	orgID, attempt := api.NewID(), api.NewID()
	h := reconcileHub(&api.Service{DB: &db.DB{Pool: newClosedPool(t)}}, orgID, attempt, 0)
	h.reconcileUnconfirmedHolds(t.Context())
	if got := h.stopped[orgID]; got != 1 {
		t.Fatalf("stopped = %d after a failed read, want 1", got)
	}
	if _, pending := h.unconfirmed[orgID][attempt]; !pending {
		t.Fatal("the hold was dropped after a failed read")
	}
	select {
	case <-h.syncNow:
		t.Fatal("watcher sync scheduled after a failed read")
	default:
	}
}

// newClosedPool returns a closed pool that never connects to PostgreSQL. It
// isolates the pool from the PostgreSQL service settings of the environment: a
// PGSERVICE name or service file could make the parse fail, and a pool_min_conns
// setting would start background connections. Because it calls t.Setenv, a test
// that uses it must not run in parallel.
func newClosedPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGSERVICEFILE", filepath.Join(t.TempDir(), "absent-pg-service.conf"))
	pool, err := pgxpool.New(t.Context(),
		"postgres://postgres@127.0.0.1/postgres?sslmode=disable&pool_min_conns=0")
	if err != nil {
		t.Fatal(err)
	}
	pool.Close()
	return pool
}

// TestPrepareOrgDeletionJoinsLeaseDrain needs no database: the lease context is
// already canceled, so the watcher sync fails before it reads the integration
// list, and the cleanup is an injected callback. A closed pool fills the
// service so that the test runs when SANDRUN_TEST_DATABASE_URL is unset.
func TestPrepareOrgDeletionJoinsLeaseDrain(t *testing.T) {
	// Not parallel: newClosedPool calls t.Setenv.
	svc := &api.Service{DB: &db.DB{Pool: newClosedPool(t)}}
	synctest.Test(t, func(t *testing.T) {
		orgID := api.NewID()
		watchCtx, cancelWatch := context.WithCancel(t.Context())
		defer cancelWatch()
		w := &watcher{
			in:     integration.Integration{ID: api.NewID(), OrganizationID: orgID},
			cancel: cancelWatch,
			done:   make(chan struct{}),
		}
		h := &Hub{
			svc:      svc,
			log:      slog.Default(),
			timing:   DefaultTiming(),
			watchers: map[string]*watcher{w.in.ID: w},
			draining: map[string]map[*watcher]struct{}{},
			stopped:  map[string]int{},
		}
		release := sync.OnceFunc(func() { h.finishWatcher(w) })
		defer release()

		leaseCtx, cancelLease := context.WithCancel(t.Context())
		cancelLease()
		leaseDone := make(chan error, 1)
		go func() { leaseDone <- h.runWatchers(leaseCtx) }()
		<-watchCtx.Done()

		cleanupStarted := make(chan struct{})
		prepared := make(chan error, 1)
		go func() {
			prepared <- h.prepareOrgDeletionWithCleanup(t.Context(), api.OrganizationDeletion{OrganizationID: orgID},
				func(context.Context, string) error {
					close(cleanupStarted)
					return nil
				})
		}()
		synctest.Wait()
		select {
		case <-cleanupStarted:
			t.Error("claim cleanup started while the lease watcher was draining")
		default:
		}
		select {
		case err := <-prepared:
			t.Fatalf("deletion preparation returned while the lease watcher was draining: %v", err)
		default:
		}

		release()
		if err := <-prepared; err != nil {
			t.Fatalf("deletion preparation: %v", err)
		}
		select {
		case <-cleanupStarted:
		default:
			t.Error("deletion preparation did not start claim cleanup")
		}
		if err := <-leaseDone; !errors.Is(err, context.Canceled) {
			t.Fatalf("lease watcher loop: %v", err)
		}
	})
}

func TestQuote(t *testing.T) {
	if got := Quote(linux, "a'b $x"); got != `'a'\''b $x'` {
		t.Fatalf("posix %s", got)
	}
	if got := Quote(linux, "a’b"); got != "'a’b'" {
		t.Fatalf("POSIX quote = %q, want %q", got, "'a’b'")
	}
	for _, tt := range []struct {
		name  string
		value string
		want  string
	}{
		{"ascii", "a'b $x", "'a''b $x'"},
		{"left", "a‘b", "'a‘‘b'"},
		{"right", "a’b", "'a’’b'"},
		{"low", "a‚b", "'a‚‚b'"},
		{"reversed", "a‛b", "'a‛‛b'"},
		{"mixed", "O'Neil’s ‘workspace’", "'O''Neil’’s ‘‘workspace’’'"},
		{"path", `C:\Users\O’Brien\ws`, `'C:\Users\O’’Brien\ws'`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := Quote(windows, tt.value); got != tt.want {
				t.Fatalf("PowerShell quote = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestQuoteInMakeDirScript(t *testing.T) {
	script := makeDirScript(windows, `C:\Users\O’Brien\runner`)
	want := `$d = 'C:\Users\O’’Brien\runner'` + "\n"
	if !strings.Contains(script, want) {
		t.Fatalf("script lacks %q:\n%s", want, script)
	}
}

// TestStartScriptPOSIX runs the start script with /bin/sh: the program gets
// the credential in its environment, the credential file is gone, the
// arguments arrive unchanged and the output goes to the log file.
func TestStartScriptPOSIX(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test")
	}
	dir := t.TempDir()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, CredentialFile), []byte("s3cr'et value"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := Program{Dir: dir, CredentialEnv: "SANDRUN_TEST_KEY", Env: [][2]string{{"SANDRUN_TEST_WORKER", "sandrun-1"}},
		Args: []string{"/bin/sh", "-c", `[ ! -e "$4" ] || exit 1; printf '%s|%s|%s|%s|%s' "$SANDRUN_TEST_KEY" "$SANDRUN_TEST_WORKER" "$1" "$(pwd)" "$3"`, "x", "arg 'with' quotes", HomeArg,
			HomeArg + "/sub dir", filepath.Join(dir, CredentialFile)}}
	script := StartScript(linux, p)
	if strings.Contains(script, "s3cr") {
		t.Fatal("the script contains the credential")
	}
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	log, err := os.ReadFile(filepath.Join(dir, LogFile))
	if err != nil {
		t.Fatal(err)
	}
	if string(log) != "s3cr'et value|sandrun-1|arg 'with' quotes|"+home+"|"+home+"/sub dir" {
		t.Fatalf("log %q", log)
	}
	if _, err := os.Stat(filepath.Join(dir, CredentialFile)); !os.IsNotExist(err) {
		t.Fatalf("credential file still exists: %v", err)
	}
	// A missing credential file stops the start with exit code 20.
	cmd = exec.Command("/bin/sh", "-c", script)
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	if err := cmd.Run(); err == nil || cmd.ProcessState.ExitCode() != 20 {
		t.Fatalf("missing credential: %v", err)
	}
}

// A CredentialInFile program reads the credential file itself, so the script
// keeps the file and puts no credential in the environment.
func TestStartScriptPOSIXCredentialInFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test")
	}
	const token = "fixture-session-token"
	dir, home := filepath.Join(t.TempDir(), "runner dir"), t.TempDir()
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cred := filepath.Join(dir, CredentialFile)
	if err := os.WriteFile(cred, []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	script := StartScript(linux, Program{
		Dir: dir, Credential: CredentialInFile,
		Args: []string{"/bin/sh", "-c", `printf '%s|' "$1"; cat "$1"; env | grep -c fixture-session || true`, "program", CredentialFileArg},
	})
	if strings.Contains(script, token) {
		t.Fatal("the script contains the credential")
	}
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	log, err := os.ReadFile(filepath.Join(dir, LogFile))
	if err != nil {
		t.Fatal(err)
	}
	if want := cred + "|" + token + "0\n"; string(log) != want {
		t.Fatalf("log %q, want %q", log, want)
	}
	if _, err := os.Stat(cred); err != nil {
		t.Fatalf("the program must be able to read the credential file again: %v", err)
	}
	// A missing credential file stops the start with exit code 20.
	if err := os.Remove(cred); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command("/bin/sh", "-c", script)
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	if err := cmd.Run(); err == nil || cmd.ProcessState.ExitCode() != 20 {
		t.Fatalf("missing credential: %v", err)
	}
}

func TestStartScriptPOSIXCleanupFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test")
	}
	const key = "fixture-credential"
	dir, home := t.TempDir(), t.TempDir()
	cred := filepath.Join(dir, CredentialFile)
	if err := os.WriteFile(cred, []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	// Simulate a failed removal, even when this test runs as root.
	if err := os.WriteFile(filepath.Join(bin, "rm"), []byte("#!/bin/sh\nprintf '%s\\n' '"+key+"' >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	script := StartScript(linux, Program{
		Dir: dir, CredentialEnv: "SANDRUN_TEST_KEY", Args: []string{"/bin/sh", "-c", "echo started"},
	})
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 22 || len(out) != 0 {
		t.Fatalf("want exit 22 and empty output, got %v and %d output bytes", err, len(out))
	}
	if _, err := os.Stat(filepath.Join(dir, LogFile)); !os.IsNotExist(err) {
		t.Fatalf("the runner log should not exist: %v", err)
	}
	if _, err := os.Stat(cred); err != nil {
		t.Fatalf("the credential file should still exist: %v", err)
	}
}

func TestStartScriptWindows(t *testing.T) {
	s := StartScript(windows, Program{
		Dir:           `C:\ProgramData\sandrun\runners\r1`,
		CredentialEnv: "CURSOR_API_KEY",
		Env:           [][2]string{{"CURSOR_AGENT_WORKER_ID", "sandrun-1"}, {"SANDRUN_TEST_LABEL", "O’Brien"}},
		Args:          []string{"agent", "worker", "--pool", "it's", "--worker-dir", HomeArg, "--base", HomeArg + `\w`, "Bob’s pool", "start"},
	})
	for _, want := range []string{
		`$env:CURSOR_API_KEY = [IO.File]::ReadAllText('C:\ProgramData\sandrun\runners\r1\credential')`,
		`try { Remove-Item -Force -LiteralPath 'C:\ProgramData\sandrun\runners\r1\credential' -ErrorAction Stop } catch { exit 22 }`,
		`$env:CURSOR_AGENT_WORKER_ID = 'sandrun-1'`,
		`$env:SANDRUN_TEST_LABEL = 'O’’Brien'`,
		`& 'agent' 'worker' '--pool' 'it''s' '--worker-dir' $env:USERPROFILE '--base' ($env:USERPROFILE + '\w') 'Bob’’s pool' 'start' *>> 'C:\ProgramData\sandrun\runners\r1\runner.log'`,
		"$global:LASTEXITCODE = 1\n& ",
		"exit $LASTEXITCODE",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("script lacks %q:\n%s", want, s)
		}
	}
	setLocation := "try { Set-Location -LiteralPath $env:USERPROFILE -ErrorAction Stop } catch { exit 21 }\n"
	if i, j := strings.Index(s, setLocation), strings.Index(s, "& 'agent'"); i < 0 || j < 0 || i > j {
		t.Fatalf("guarded Set-Location must precede the runner invocation (%d, %d):\n%s", i, j, s)
	}
}

func TestStartScriptWindowsCredentialInFile(t *testing.T) {
	s := StartScript(windows, Program{
		Dir: `C:\ProgramData\sandrun\runners\r1`, Credential: CredentialInFile,
		Args: []string{"agent", "worker", "--auth-token-file", CredentialFileArg, "start"},
	})
	for _, want := range []string{
		`if (-not (Test-Path -LiteralPath 'C:\ProgramData\sandrun\runners\r1\credential' -PathType Leaf)) { exit 20 }`,
		`& 'agent' 'worker' '--auth-token-file' 'C:\ProgramData\sandrun\runners\r1\credential' 'start' *>> `,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("script lacks %q:\n%s", want, s)
		}
	}
	for _, unwanted := range []string{"ReadAllText", "Remove-Item"} {
		if strings.Contains(s, unwanted) {
			t.Fatalf("script must keep the credential file, found %q:\n%s", unwanted, s)
		}
	}
}

func TestProgramExited(t *testing.T) {
	zero, one := int64(0), int64(1)
	a := &Adapter{}
	if end, keep := a.ProgramExited(nil, &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: &zero}); keep ||
		end.State != sandrunv1.RequestState_REQUEST_STATE_ENDED ||
		end.Reason != sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED {
		t.Fatalf("exit 0: end=%+v, keep=%t", end, keep)
	}
	for _, res := range []*ownsand.ExecResult{{Kind: ownsand.ExecResultExited, ExitCode: &one}, {Kind: ownsand.ExecResultFailed}, {Kind: ownsand.ExecResultExited, ExitCode: &zero, TimedOut: true}} {
		if end, keep := a.ProgramExited(nil, res); keep ||
			end.State != sandrunv1.RequestState_REQUEST_STATE_FAILED ||
			end.Reason != sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST {
			t.Fatalf("%+v: end=%+v, keep=%t", res, end, keep)
		}
	}
}
