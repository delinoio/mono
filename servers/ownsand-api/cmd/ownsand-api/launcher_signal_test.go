// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/ownsand-api/internal/config"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
)

const (
	// launcherHealthTimeout covers the `go build` step of the launcher (the
	// launcher allows it a long build on a cold cache) plus the server start.
	launcherHealthTimeout = 120 * time.Second
	// launcherDrainTimeout bounds the wait for the launcher to exit after
	// a stop signal before the test escalates to SIGKILL.
	launcherDrainTimeout = 20 * time.Second
	// launcherKillTimeout bounds the wait for the launcher to be reaped after
	// the teardown sent SIGKILL.
	launcherKillTimeout = 10 * time.Second
	// launcherPipeDrainDelay is how long after the launcher exits that
	// cmd.Wait still waits for descendants to close the inherited output
	// pipes before it closes them itself.
	launcherPipeDrainDelay = 2 * time.Second
	// launcherTrackInterval is how often the fixture records the launcher's
	// descendants for the teardown.
	launcherTrackInterval = 250 * time.Millisecond
	// launcherProbeTimeout bounds one pgrep or ps probe. The probes normally
	// return in milliseconds; a stalled probe must not hang the fixture.
	launcherProbeTimeout = 3 * time.Second
	// launcherProbeWaitDelay is how long after a timed-out probe is killed that
	// its output pipes are force-closed, because a child of the probe (for
	// example a sleeping shim) can keep them open.
	launcherProbeWaitDelay = 200 * time.Millisecond
	// launcherScanBudget bounds one whole recursive descendant scan, including
	// the identity lookups. stop spends at most this long on its snapshot
	// before the drain wait, at most this long on the wait for an active scan
	// to publish after the drain, and the kill step spends at most this long
	// on its identity lookups, so the teardown stays within
	// 3*launcherScanBudget + launcherDrainTimeout + launcherKillTimeout.
	launcherScanBudget = 10 * time.Second
	// launcherDescendantExitTimeout bounds the wait, after the teardown sent
	// SIGKILL, for every recorded descendant to be gone. The test drops its
	// database after stop returns, so a descendant that is still running at
	// this deadline is reported instead of being left under a dropped
	// database.
	launcherDescendantExitTimeout = 10 * time.Second
	// launcherDescendantPollInterval is how often the exit wait re-checks the
	// recorded descendants.
	launcherDescendantPollInterval = 50 * time.Millisecond
)

// runProbe runs a system probe with a deadline of launcherProbeTimeout, or
// the earlier deadline of ctx. A stalled probe is killed and returns an error
// that wraps the context error.
func runProbe(ctx context.Context, stderr *bytes.Buffer, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, launcherProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = launcherProbeWaitDelay
	if stderr != nil {
		cmd.Stderr = stderr
	}
	out, err := cmd.Output()
	if err != nil && ctx.Err() != nil {
		err = fmt.Errorf("%s probe timed out or was canceled: %w: %w", name, ctx.Err(), err)
	}
	return out, err
}

// lockedBuffer collects the launcher output from two pipes.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// launcherProc is a running `node scripts/dev.mjs`.
type launcherProc struct {
	t      *testing.T
	cmd    *exec.Cmd
	output *lockedBuffer
	done   chan struct{}

	// transport carries the readiness probes of waitHealthy. It is nil for
	// http.DefaultTransport; a test sets it to control when a response
	// arrives relative to the startup deadline and the launcher exit.
	transport http.RoundTripper

	mu sync.Mutex
	// seen records the identity of every descendant that the tracker or a stop
	// snapshot saw while it was alive. The launcher starts `go build` and the
	// server detached, each in its own process group, and a process that has
	// lost its parent can no longer be found through pgrep -P, so the
	// descendants are recorded while the tree is still connected. The teardown
	// re-verifies each identity before it signals, so an id that the kernel
	// reused for an unrelated process is never signalled.
	seen map[procIdentity]struct{}
	// launcher is the identity of the launcher process, read right after it
	// started, while its pid cannot belong to another process. It is the zero
	// value when the read failed or the launcher was already gone; the
	// teardown then selects the launcher group only through a verified member
	// in seen. It is written once before the goroutines start and never
	// changes.
	launcher procIdentity

	// alive reports whether a recorded descendant is still running. It is
	// nil for the real system probes (identityAlive); a test sets it to
	// simulate a survivor. A probe must honor ctx, which carries the
	// remaining descendant-exit budget.
	alive func(ctx context.Context, id procIdentity) (bool, error)
	// descendantExitTimeout overrides launcherDescendantExitTimeout when it
	// is positive, so a test of the failure report stays fast.
	descendantExitTimeout time.Duration
	// errorf reports a teardown failure. It is nil for t.Errorf; a test
	// replaces it to observe the report without failing itself.
	errorf func(format string, args ...any)

	// scanMu guards scanClosed and orders every scans.Add before the wait of
	// closeScans. It is separate from mu, which a scan takes only to publish.
	scanMu sync.Mutex
	// scanClosed is set by closeScans. After it, recordDescendants starts no
	// scan, so the recorded set can only grow from the scans that were already
	// running.
	scanClosed bool
	// scans counts the running scans, from the start of the collection to the
	// end of the publication.
	scans sync.WaitGroup

	// collect replaces the descendant collection of a scan. It is nil for the
	// real pgrep and ps probes; a test sets it to hold a scan before it
	// publishes.
	collect func(ctx context.Context) []procIdentity
	// lookup replaces the identity lookup of the kill step. It is nil for
	// lookupProcIdentity; a test sets it to observe which identities the kill
	// step verifies.
	lookup func(ctx context.Context, pid int) (procIdentity, bool, error)
	// drainTimeout overrides launcherDrainTimeout when it is positive.
	drainTimeout time.Duration
	// scanWaitBudget overrides launcherScanBudget as the bound of the wait for
	// an active scan when it is positive.
	scanWaitBudget time.Duration
}

// procIdentity names one process incarnation. A pid alone is not enough:
// after the process exits, the kernel can give the same pid, or a process
// group with the same id, to an unrelated process. The start time tells the
// incarnations apart.
type procIdentity struct {
	pid  int
	pgid int
	// start is the `ps -o lstart=` text, the process start time.
	start string
}

// lookupProcIdentity reads the current identity of pid through ps, which
// works on Linux and macOS. It returns false without an error when the
// process does not exist, and an error when the probe itself failed or timed
// out.
func lookupProcIdentity(ctx context.Context, pid int) (procIdentity, bool, error) {
	var stderr bytes.Buffer
	out, err := runProbe(ctx, &stderr, "ps", "-o", "pgid=,lstart=", "-p", strconv.Itoa(pid))
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && len(bytes.TrimSpace(out)) == 0 && stderr.Len() == 0 {
			return procIdentity{}, false, nil
		}
		return procIdentity{}, false, fmt.Errorf("ps identity probe for pid %d: %w: %s", pid, err, strings.TrimSpace(stderr.String()))
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 {
		return procIdentity{}, false, fmt.Errorf("ps identity probe for pid %d: unexpected output %q", pid, out)
	}
	pgid, err := strconv.Atoi(fields[0])
	if err != nil {
		return procIdentity{}, false, fmt.Errorf("ps identity probe for pid %d: pgid %q: %w", pid, fields[0], err)
	}
	return procIdentity{pid: pid, pgid: pgid, start: strings.Join(fields[1:], " ")}, true, nil
}

// signalTargets decides what the teardown may kill. A recorded descendant is
// a target only when lookup shows the same pid with the same start time, so a
// reused pid is skipped. Its process group is a target only when the verified
// member is still in that group. The launcher is one of the recorded
// identities, so its group is a target only while the launcher itself, or
// another recorded member, is verified in it. Whether the output pipes are
// still being collected says nothing about ownership: Go reaps the launcher
// before it waits for the pipes, and the kernel can reuse the pid and the
// group id once the launcher is reaped. A failed lookup leaves the group
// unselected.
func signalTargets(recorded []procIdentity, lookup func(pid int) (procIdentity, bool, error)) (pids, pgids []int, errs []error) {
	groups := map[int]struct{}{}
	for _, id := range recorded {
		cur, ok, err := lookup(id.pid)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !ok || cur.start != id.start {
			continue
		}
		pids = append(pids, id.pid)
		if cur.pgid == id.pgid {
			groups[id.pgid] = struct{}{}
		}
	}
	for pgid := range groups {
		pgids = append(pgids, pgid)
	}
	return pids, pgids, errs
}

// descendantPIDs lists every descendant of pid, found recursively through
// pgrep -P. The launcher runs the build and the server detached, in their own
// process groups, so a SIGKILL of the launcher group does not reach them; the
// test finds them through their parents instead. It is best effort: without
// pgrep, or when a probe times out or ctx ends, it returns what it found so
// far.
func descendantPIDs(ctx context.Context, pid int) []int {
	if ctx.Err() != nil {
		return nil
	}
	out, err := runProbe(ctx, nil, "pgrep", "-P", strconv.Itoa(pid))
	if err != nil {
		return nil
	}
	var pids []int
	for _, field := range strings.Fields(string(out)) {
		child, err := strconv.Atoi(field)
		if err != nil {
			continue
		}
		pids = append(pids, child)
		pids = append(pids, descendantPIDs(ctx, child)...)
	}
	return pids
}

// collectDescendants returns the identities of the current descendants of the
// launcher. It is best effort, see descendantPIDs.
func (p *launcherProc) collectDescendants(ctx context.Context) []procIdentity {
	var ids []procIdentity
	for _, pid := range descendantPIDs(ctx, p.cmd.Process.Pid) {
		if id, ok, err := lookupProcIdentity(ctx, pid); err == nil && ok {
			ids = append(ids, id)
		}
	}
	return ids
}

// recordDescendants adds the identities of the current descendants of the
// launcher to the recorded set. A descendant that exits before its identity is
// read is not recorded: there is nothing left to kill. It reports whether a
// scan ran; after closeScans it starts none.
//
// The scan collects the identities before it takes mu to publish them. The
// scan counts in p.scans for that whole interval, so closeScans can wait for
// a scan that has collected an identity and has not yet published it.
func (p *launcherProc) recordDescendants() bool {
	p.scanMu.Lock()
	if p.scanClosed {
		p.scanMu.Unlock()
		return false
	}
	p.scans.Add(1)
	p.scanMu.Unlock()
	defer p.scans.Done()

	ctx, cancel := context.WithTimeout(context.Background(), launcherScanBudget)
	defer cancel()
	collect := p.collect
	if collect == nil {
		collect = p.collectDescendants
	}
	ids := collect(ctx)
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, id := range ids {
		p.seen[id] = struct{}{}
	}
	return true
}

// closeScans prevents new scans and waits for the running scans to publish, so
// that the recorded set is final for the teardown. The wait is bounded by
// launcherScanBudget, the budget of one scan: a scan that is stuck beyond it is
// abandoned and the teardown continues with the identities that it has. It is
// safe to call more than once, and it reports whether every scan finished.
func (p *launcherProc) closeScans() bool {
	p.scanMu.Lock()
	p.scanClosed = true
	p.scanMu.Unlock()
	finished := make(chan struct{})
	go func() {
		p.scans.Wait()
		close(finished)
	}()
	budget := launcherScanBudget
	if p.scanWaitBudget > 0 {
		budget = p.scanWaitBudget
	}
	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case <-finished:
		return true
	case <-timer.C:
		return false
	}
}

// recordedSnapshot returns the recorded descendants.
func (p *launcherProc) recordedSnapshot() []procIdentity {
	p.mu.Lock()
	defer p.mu.Unlock()
	recorded := make([]procIdentity, 0, len(p.seen))
	for id := range p.seen {
		recorded = append(recorded, id)
	}
	return recorded
}

// tracked reports whether a descendant with this pid and process group was
// recorded.
func (p *launcherProc) tracked(pid, pgid int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id := range p.seen {
		if id.pid == pid && id.pgid == pgid {
			return true
		}
	}
	return false
}

// trackDescendants records the descendants until the launcher is reaped or
// stop closes the scans.
func (p *launcherProc) trackDescendants() {
	ticker := time.NewTicker(launcherTrackInterval)
	defer ticker.Stop()
	for {
		if !p.recordDescendants() {
			return
		}
		select {
		case <-p.done:
			return
		case <-ticker.C:
		}
	}
}

// newLauncherProc starts cmd as a launcher fixture: in its own process group,
// with its output collected, and with a bounded wait for the output pipes.
//
// The output is not an *os.File, so exec copies it through a pipe, and
// cmd.Wait does not return until every holder of the write end has closed it.
// A detached descendant of the launcher (for example a build tool that
// outlives its leader) inherits that pipe and could block Wait, and with it
// the teardown, for as long as it lives. WaitDelay bounds that wait: Wait
// closes the pipes and returns launcherPipeDrainDelay after the launcher
// exits.
//
// An option runs before the tracker starts, so a test can install its probe
// replacements without a data race.
func newLauncherProc(t *testing.T, cmd *exec.Cmd, opts ...func(*launcherProc)) *launcherProc {
	t.Helper()
	// Own process group, so a failure cleanup can kill the launcher group.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	output := &lockedBuffer{}
	cmd.Stdout = output
	cmd.Stderr = output
	cmd.WaitDelay = launcherPipeDrainDelay
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the launcher: %v", err)
	}
	p := &launcherProc{
		t:      t,
		cmd:    cmd,
		output: output,
		done:   make(chan struct{}),
		seen:   map[procIdentity]struct{}{},
	}
	for _, opt := range opts {
		opt(p)
	}
	// Record the launcher identity before anything else can reap it. A failed
	// read is logged and leaves the launcher group unverified.
	ctx, cancel := context.WithTimeout(context.Background(), launcherScanBudget)
	id, ok, err := lookupProcIdentity(ctx, cmd.Process.Pid)
	cancel()
	switch {
	case err != nil:
		t.Logf("the teardown cannot verify the launcher group: %v", err)
	case ok && id.pgid == cmd.Process.Pid:
		p.launcher = id
	}
	go func() {
		_ = cmd.Wait()
		close(p.done)
	}()
	go p.trackDescendants()
	return p
}

// stop ends the launcher and everything that it started, and waits until the
// launcher is reaped. It first forwards SIGTERM, which drains the server, and
// the tracker keeps recording during the drain. If the launcher is still
// running after launcherDrainTimeout, or when it has already exited, it
// prevents new scans and waits, within launcherScanBudget, for a running scan
// to publish. It then takes the recorded set once, so that the kill step and
// the exit verification use the same final set, and kills the recorded
// descendants and their process groups that are still verified as the
// recorded processes, and the launcher's process group while the launcher or a
// recorded member is verified in it, because an exited launcher or build
// leader can leave a descendant that still holds the output pipe. The final
// wait is bounded: a launcher that is not reaped after the kills fails the test
// instead of hanging it. It is safe to call more than once: after the first
// call no scan runs, and the later calls repeat the bounded kill and
// verification steps.
func (p *launcherProc) stop() {
	p.recordDescendants()
	select {
	case <-p.done:
	default:
		_ = p.cmd.Process.Signal(syscall.SIGTERM)
		drain := launcherDrainTimeout
		if p.drainTimeout > 0 {
			drain = p.drainTimeout
		}
		select {
		case <-p.done:
		case <-time.After(drain):
		}
	}
	if !p.closeScans() {
		p.t.Logf("a descendant scan did not publish within the scan budget; the teardown continues without it")
	}
	recorded := p.recordedSnapshot()
	p.killTreeOf(recorded)
	select {
	case <-p.done:
	case <-time.After(launcherKillTimeout):
		p.report("the launcher was not reaped within %s after SIGKILL:\n%s", launcherKillTimeout, p.output)
	}
	p.awaitDescendantExit(recorded)
}

// report fails the test, or calls the replacement that a test installed.
func (p *launcherProc) report(format string, args ...any) {
	p.t.Helper()
	if p.errorf != nil {
		p.errorf(format, args...)
		return
	}
	p.t.Errorf(format, args...)
}

// awaitDescendantExit waits until every recorded descendant has exited, so
// that the database drop, which runs after stop, never races a server that is
// still alive. A descendant that is still running at the deadline, or whose
// liveness cannot be determined, is reported with the launcher output.
func (p *launcherProc) awaitDescendantExit(recorded []procIdentity) {
	alive := p.alive
	if alive == nil {
		alive = identityAlive
	}
	timeout := launcherDescendantExitTimeout
	if p.descendantExitTimeout > 0 {
		timeout = p.descendantExitTimeout
	}
	survivors := waitForDescendantExit(recorded, alive, timeout, launcherDescendantPollInterval)
	if len(survivors) > 0 {
		pids := make([]int, 0, len(survivors))
		for _, id := range survivors {
			pids = append(pids, id.pid)
		}
		slices.Sort(pids)
		p.report("recorded descendants %v were not proven to have exited within %s after SIGKILL; the database drop may run under a live process:\n%s",
			pids, timeout, p.output)
	}
}

// waitForDescendantExit polls until alive reports every recorded process as
// gone, or timeout passes. timeout is one budget for the whole wait: every
// probe runs under a context that ends at the wait deadline, so the probes of
// all processes together never take longer than timeout, and once the budget
// has expired no further process is probed. It returns the processes that
// were still alive, whose liveness could not be determined, or that were not
// probed before the budget ended, at the last poll. A process that a probe
// verified as gone is never returned. Every process is probed at least once
// unless the budget has expired before its turn.
func waitForDescendantExit(recorded []procIdentity, alive func(context.Context, procIdentity) (bool, error),
	timeout, interval time.Duration) []procIdentity {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	pending := recorded
	for {
		var still []procIdentity
		for i, id := range pending {
			if ctx.Err() != nil {
				// The budget is spent: report the unchecked identities
				// instead of probing them past the deadline.
				still = append(still, pending[i:]...)
				break
			}
			if a, err := alive(ctx, id); a || err != nil {
				still = append(still, id)
			}
		}
		pending = still
		if len(pending) == 0 || !time.Now().Add(interval).Before(deadline) {
			return pending
		}
		time.Sleep(interval)
	}
}

// identityAlive reports whether the recorded incarnation of a process is
// still running. A pid that the kernel gave to another process, a missing
// pid and an unreaped zombie all count as gone. A failed probe returns an
// error, which the caller treats as not proven to have exited. The identity
// lookup and the state probe share ctx, so together they stay within the
// remaining budget of the caller; each probe is also capped at
// launcherProbeTimeout.
func identityAlive(ctx context.Context, id procIdentity) (bool, error) {
	return identityAliveWith(ctx, id, lookupProcIdentity, systemProcessProbe)
}

// identityAliveWith is identityAlive with replaceable lookup and state
// probes, so a test can run it without system processes.
func identityAliveWith(ctx context.Context, id procIdentity,
	lookup func(context.Context, int) (procIdentity, bool, error), probe processProbe) (bool, error) {
	cur, ok, err := lookup(ctx, id.pid)
	if err != nil {
		return false, err
	}
	if !ok || cur.start != id.start {
		return false, nil
	}
	return processAliveWith(ctx, probe, id.pid)
}

// killTree sends SIGKILL to the recorded descendants and process groups whose
// identity is still verified, and to the launcher group while the launcher or
// a recorded member is verified in it. Pending output collection never
// selects the group: p.done also waits for the pipes, after the launcher is
// reaped. Every id is re-verified immediately before its signal (see
// signalTargets), so an id that the kernel reused is skipped. A process that
// exits between the check and the kill makes kill fail, which is ignored. If
// the identity probe fails, nothing is signalled for that process and the
// failure is logged.
func (p *launcherProc) killTree() {
	p.killTreeOf(p.recordedSnapshot())
}

// killTreeOf is killTree for a recorded set that the caller took.
func (p *launcherProc) killTreeOf(recorded []procIdentity) {
	if p.launcher != (procIdentity{}) {
		recorded = append(recorded, p.launcher)
	}
	// The identity lookups share one budget, so a stalled ps delays the kill by
	// at most launcherScanBudget; the launcher group is still killed.
	ctx, cancel := context.WithTimeout(context.Background(), launcherScanBudget)
	defer cancel()
	lookupFn := p.lookup
	if lookupFn == nil {
		lookupFn = lookupProcIdentity
	}
	lookup := func(pid int) (procIdentity, bool, error) { return lookupFn(ctx, pid) }
	pids, pgids, errs := signalTargets(recorded, lookup)
	for _, err := range errs {
		p.t.Logf("teardown skipped a process: %v", err)
	}
	for _, pid := range pids {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	for _, pgid := range pgids {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	}
}

// startLauncher runs the real Node launcher in the package directory. The
// server uses the generated database for both requests and session operations.
func startLauncher(t *testing.T, databaseURL string) *launcherProc {
	t.Helper()
	packageDir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("node", filepath.Join("scripts", "dev.mjs"))
	cmd.Dir = packageDir
	cmd.Env = launcherEnv(os.Environ(), databaseURL)
	return newLauncherProc(t, cmd)
}

func launcherEnv(parent []string, databaseURL string) []string {
	var env []string
	for _, kv := range parent {
		name, _, _ := strings.Cut(kv, "=")
		// The metrics listener and OTLP exporters have separate settings.
		// Keep the fixture's telemetry local even when the parent exports it.
		if name == "ADDR" || name == "LOG_LEVEL" || strings.HasPrefix(name, "OTEL_") {
			continue
		}
		switch name {
		case config.EnvDatabaseURL, config.EnvDirectDatabaseURL, dbtest.EnvTestDatabaseURL:
			// With no direct URL, the server uses the generated database for session operations too.
			continue
		case config.EnvAccountsAPIOrigin, config.EnvLogtoTokenEndpoint,
			config.EnvAccountsM2MClientID, config.EnvAccountsM2MClientSecret:
			// Drop Accounts settings to prevent outbound requests and startup errors from partial credentials.
			continue
		case config.EnvR2Endpoint, config.EnvR2Bucket,
			config.EnvR2AccessKeyID, config.EnvR2SecretAccessKey:
			// Drop R2 settings: config.Load rejects a partial set, so the server would
			// exit before the health check, and a complete set would point snapshot
			// exports at the parent's object storage. The fixture runs with R2 disabled.
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"ADDR=127.0.0.1:0",
		config.EnvDatabaseURL+"="+databaseURL,
		"LOGTO_ISSUER=http://127.0.0.1:9/oidc",
		"STUN_ADDR=127.0.0.1:0",
		// An empty value turns the metrics listener off, so a METRICS_ADDR
		// of a running local dev server in the parent environment cannot
		// make the launched server fail to bind it.
		"METRICS_ADDR=",
		// The test asserts the INFO server_shutdown_completed record, so it
		// must not inherit a LOG_LEVEL of warn or error from the parent.
		"LOG_LEVEL=info",
	)
}

func TestLauncherEnv(t *testing.T) {
	t.Parallel()
	const databaseURL = "postgres://generated.invalid/fixture"
	base := []string{
		"PATH=/fixture/bin",
		"FIXTURE_VALUE=OTEL_RESOURCE_ATTRIBUTES=unchanged",
		"ADDR=127.0.0.1:8080",
		"DATABASE_URL=postgres://parent-request.invalid/requests",
		"DIRECT_DATABASE_URL=postgres://parent-session.invalid/sessions",
		dbtest.EnvTestDatabaseURL + "=postgres://parent-admin.invalid/admin",
		"LOG_LEVEL=warn",
		"OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:0",
		"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT=http://127.0.0.1:0",
		"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT=http://127.0.0.1:0",
		"OTEL_EXPORTER_OTLP_HEADERS=key=synthetic",
		"OTEL_RESOURCE_ATTRIBUTES=service.name=fixture",
	}
	want := []string{
		"PATH=/fixture/bin",
		"FIXTURE_VALUE=OTEL_RESOURCE_ATTRIBUTES=unchanged",
		"ADDR=127.0.0.1:0",
		"DATABASE_URL=" + databaseURL,
		"LOGTO_ISSUER=http://127.0.0.1:9/oidc",
		"STUN_ADDR=127.0.0.1:0",
		"METRICS_ADDR=",
		"LOG_LEVEL=info",
	}
	cases := []struct {
		name     string
		accounts []string
		r2       []string
	}{
		{name: "unset"},
		{
			name: "complete",
			accounts: []string{
				"ACCOUNTS_API_ORIGIN=http://127.0.0.1:9",
				"LOGTO_TOKEN_ENDPOINT=http://127.0.0.1:9/oidc/token",
				"ACCOUNTS_M2M_CLIENT_ID=synthetic-id",
				"ACCOUNTS_M2M_CLIENT_SECRET=synthetic-secret",
			},
		},
		{
			name: "malformed origin with partial credentials",
			accounts: []string{
				"ACCOUNTS_API_ORIGIN=not-a-url",
				"ACCOUNTS_M2M_CLIENT_ID=synthetic-id",
			},
		},
		{
			name: "partial R2 settings",
			r2:   []string{"R2_ENDPOINT=https://synthetic.r2.cloudflarestorage.com"},
		},
		{
			name: "complete R2 settings",
			r2: []string{
				"R2_ENDPOINT=https://synthetic.r2.cloudflarestorage.com",
				"R2_BUCKET=synthetic-bucket",
				"R2_ACCESS_KEY_ID=synthetic-key-id",
				"R2_SECRET_ACCESS_KEY=synthetic-key-secret",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			parent := slices.Concat(base, tc.accounts, tc.r2)
			original := slices.Clone(parent)
			got := launcherEnv(parent, databaseURL)
			if !slices.Equal(got, want) {
				t.Errorf("launcher environment = %q, want %q", got, want)
			}
			if !slices.Equal(parent, original) {
				t.Errorf("parent environment = %q, want %q", parent, original)
			}

			values := make(map[string]string, len(got))
			for _, setting := range got {
				name, value, _ := strings.Cut(setting, "=")
				values[name] = value
			}
			cfg, err := config.Load(func(name string) (string, bool) {
				value, ok := values[name]
				return value, ok
			})
			if err != nil {
				t.Fatalf("load launcher configuration: %v", err)
			}
			if cfg.DatabaseURL != databaseURL || cfg.DirectDatabaseURL != "" {
				t.Errorf("launcher database configuration = request %q, direct %q, want only request %q",
					cfg.DatabaseURL, cfg.DirectDatabaseURL, databaseURL)
			}
			if cfg.R2.Enabled {
				t.Error("launcher R2 configuration is enabled, want disabled")
			}
		})
	}
}

// launcherStartedAddress reads complete log lines from the captured output.
func launcherStartedAddress(output string) string {
	lastNewline := strings.LastIndexByte(output, '\n')
	if lastNewline < 0 {
		return ""
	}
	for line := range strings.SplitSeq(output[:lastNewline], "\n") {
		var record struct {
			Message string `json:"msg"`
			Address string `json:"addr"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil || record.Message != "server_started" {
			continue
		}
		addr, err := netip.ParseAddrPort(record.Address)
		if err == nil && addr.Addr().Is4() && addr.Addr().IsLoopback() && addr.Port() != 0 {
			return addr.String()
		}
	}
	return ""
}

// waitHealthy waits for the bound address and an ok response from /healthz
// within one startup deadline.
func (p *launcherProc) waitHealthy(timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	client := &http.Client{
		Transport: p.transport,
		Timeout:   2 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	// failure reports why the wait cannot succeed, or nil while the launcher
	// still runs inside the startup deadline. The launcher exit takes
	// precedence over the deadline.
	failure := func() error {
		select {
		case <-p.done:
			return fmt.Errorf("the launcher exited before the server became healthy (status %d):\n%s", p.cmd.ProcessState.ExitCode(), p.output)
		default:
		}
		if ctx.Err() != nil {
			return fmt.Errorf("the server did not become healthy within %s:\n%s", timeout, p.output)
		}
		return nil
	}
	var url string
	for {
		select {
		case <-p.done:
		case <-ctx.Done():
		case <-ticker.C:
		}
		if err := failure(); err != nil {
			return err
		}
		if url == "" {
			addr := launcherStartedAddress(p.output.String())
			if addr == "" {
				continue
			}
			url = "http://" + addr + "/healthz"
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		if resp, err := client.Do(req); err == nil {
			var body struct {
				Status string `json:"status"`
			}
			decodeErr := json.NewDecoder(resp.Body).Decode(&body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK && decodeErr == nil && body.Status == "ok" {
				// A valid response that is processed after the deadline or
				// after the launcher completed is not readiness: the server
				// that answered may be gone, and the deadline is a bound.
				return failure()
			}
		}
	}
}

func TestLauncherStartedAddress(t *testing.T) {
	var output lockedBuffer
	_, _ = output.Write([]byte(`build noise
{"msg":"go_build_completed","addr":"127.0.0.1:8080"}
{"msg":"server_started","addr":"127.0.0.1:0"}
{"msg":"server_started","addr":"127.0.0.1:65536"}
{"msg":"server_started","addr":"192.0.2.1:8080"}
{"msg":"server_started","addr":"localhost:8080"}
{"msg":"server_started","addr":"[::1]:8080"}
{"msg":"server_started","addr":"[::ffff:127.0.0.1]:8080"}
{"msg":"server_started","addr":"127.0.0.1:8080"
{"msg":"server_started","addr":"127.0.0.`))
	if addr := launcherStartedAddress(output.String()); addr != "" {
		t.Fatalf("address before the rest of the record = %q, want empty", addr)
	}
	_, _ = output.Write([]byte(`2:43210"}`))
	if addr := launcherStartedAddress(output.String()); addr != "" {
		t.Fatalf("address before the newline = %q, want empty", addr)
	}
	_, _ = output.Write([]byte("\n"))
	if addr := launcherStartedAddress(output.String()); addr != "127.0.0.2:43210" {
		t.Fatalf("address after the complete record = %q, want 127.0.0.2:43210", addr)
	}
}

func TestLauncherWaitHealthyFailure(t *testing.T) {
	t.Run("launcher exits", func(t *testing.T) {
		p := newLauncherProc(t, exec.Command("sh", "-c", "echo 'build failed'; exit 17"))
		t.Cleanup(p.stop)

		err := p.waitHealthy(launcherHealthTimeout)
		want := "the launcher exited before the server became healthy (status 17):\nbuild failed"
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("readiness error = %v, want %q", err, want)
		}
	})

	t.Run("startup deadline", func(t *testing.T) {
		p := &launcherProc{output: &lockedBuffer{}, done: make(chan struct{})}
		_, _ = p.output.Write([]byte("still building\n"))

		err := p.waitHealthy(20 * time.Millisecond)
		want := "the server did not become healthy within 20ms:\nstill building"
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("readiness error = %v, want %q", err, want)
		}
	})

	// A valid /healthz response that is processed after the startup deadline
	// or after the launcher completed must not count as readiness.
	startedLine := `{"msg":"server_started","addr":"127.0.0.1:43210"}`
	healthyResponse := func(req *http.Request) *http.Response {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"status":"ok"}`)),
			Request:    req,
		}
	}

	t.Run("response after the startup deadline", func(t *testing.T) {
		p := &launcherProc{output: &lockedBuffer{}, done: make(chan struct{})}
		_, _ = p.output.Write([]byte(startedLine + "\n"))
		requested := false
		p.transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			requested = true
			// Hold the response until the deadline passed, then answer
			// as if the server was healthy all along.
			<-req.Context().Done()
			return healthyResponse(req), nil
		})

		err := p.waitHealthy(300 * time.Millisecond)
		want := "the server did not become healthy within 300ms:\n" + startedLine
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("readiness error = %v, want %q", err, want)
		}
		if !requested {
			t.Fatal("the readiness probe never ran, so the late response was not exercised")
		}
	})

	t.Run("response after the launcher completed", func(t *testing.T) {
		p := newLauncherProc(t, exec.Command("sh", "-c", "echo '"+startedLine+"'; exec sleep 60"))
		t.Cleanup(p.stop)
		requested := false
		p.transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			requested = true
			// End the launcher, wait until it is reaped, then answer as if
			// the server was healthy before it ended.
			_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
			<-p.done
			return healthyResponse(req), nil
		})

		err := p.waitHealthy(launcherHealthTimeout)
		want := "the launcher exited before the server became healthy (status -1):\n" + startedLine
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("readiness error = %v, want %q", err, want)
		}
		if !requested {
			t.Fatal("the readiness probe never ran, so the late response was not exercised")
		}
	})

	t.Run("timely response while the launcher runs", func(t *testing.T) {
		p := &launcherProc{output: &lockedBuffer{}, done: make(chan struct{})}
		_, _ = p.output.Write([]byte(startedLine + "\n"))
		p.transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			if got, want := req.URL.String(), "http://127.0.0.1:43210/healthz"; got != want {
				t.Errorf("probe URL = %q, want %q", got, want)
			}
			return healthyResponse(req), nil
		})

		if err := p.waitHealthy(launcherHealthTimeout); err != nil {
			t.Fatalf("readiness error = %v, want nil", err)
		}
	})
}

// roundTripperFunc adapts a function to http.RoundTripper.
type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func assertLauncherTelemetryDisabled(t *testing.T, output string) {
	t.Helper()
	for line := range strings.SplitSeq(output, "\n") {
		var record struct {
			Message       string  `json:"msg"`
			LogsExport    *bool   `json:"otlp_logs_export"`
			MetricsExport *bool   `json:"otlp_metrics_export"`
			MetricsAddr   *string `json:"metrics_addr"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil || record.Message != "server_started" {
			continue
		}
		if record.LogsExport == nil || *record.LogsExport ||
			record.MetricsExport == nil || *record.MetricsExport ||
			record.MetricsAddr == nil || *record.MetricsAddr != "" {
			t.Fatalf("expected both OTLP exports and the metrics listener to be disabled: %s", line)
		}
		t.Logf("server_started: otlp_logs_export=%t otlp_metrics_export=%t metrics_addr=%q",
			*record.LogsExport, *record.MetricsExport, *record.MetricsAddr)
		return
	}
	t.Fatalf("the output has no server_started JSON record:\n%s", output)
}

// adminSnapshot lists the user tables of the administration database and the
// row count of goose_db_version when it exists.
type adminSnapshot struct {
	tables         []string
	migrationsRows int64
}

func takeAdminSnapshot(t *testing.T, admin string) adminSnapshot {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	config, err := pgxpool.ParseConfig(admin)
	if err != nil {
		t.Fatalf("parse %s: invalid database configuration", dbtest.EnvTestDatabaseURL)
	}
	conn, err := pgx.ConnectConfig(ctx, config.ConnConfig)
	if err != nil {
		// pgx connect errors name the host and user but never the password
		// or the URL.
		t.Fatalf("connect to the administration database: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	rows, err := conn.Query(ctx, `SELECT table_schema || '.' || table_name FROM information_schema.tables
		WHERE table_schema NOT IN ('pg_catalog', 'information_schema') ORDER BY 1`)
	if err != nil {
		t.Fatalf("list administration database tables: %v", err)
	}
	var snap adminSnapshot
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		snap.tables = append(snap.tables, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list administration database tables: %v", err)
	}
	snap.migrationsRows = -1
	var exists bool
	if err := conn.QueryRow(ctx, "SELECT to_regclass('goose_db_version') IS NOT NULL").Scan(&exists); err != nil {
		t.Fatalf("check goose_db_version: %v", err)
	}
	if exists {
		if err := conn.QueryRow(ctx, "SELECT count(*) FROM goose_db_version").Scan(&snap.migrationsRows); err != nil {
			t.Fatalf("count goose_db_version: %v", err)
		}
	}
	return snap
}

func TestLauncherForwardsSIGQUITToServerOnGeneratedDatabase(t *testing.T) {
	checkLauncherSignal(t, syscall.SIGQUIT, 131)
}

func TestLauncherForwardsSIGTERMToServerOnGeneratedDatabase(t *testing.T) {
	checkLauncherSignal(t, syscall.SIGTERM, 143)
}

func TestLauncherForwardsSIGINTToServerOnGeneratedDatabase(t *testing.T) {
	checkLauncherSignal(t, syscall.SIGINT, 130)
}

// checkLauncherSignal runs the real launcher against a generated database and
// waits for loopback health before it sends the stop signal. It also checks
// that the server did not change the administration database.
func checkLauncherSignal(t *testing.T, stopSignal syscall.Signal, exitStatus int) {
	t.Helper()
	admin := dbtest.URL(t)
	for _, tool := range []string{"node", "go"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not on the path; skipping the launcher test", tool)
		}
	}
	const syntheticEndpoint = "http://127.0.0.1:0"
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", syntheticEndpoint)
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", syntheticEndpoint)
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", syntheticEndpoint)
	t.Setenv("METRICS_ADDR", "127.0.0.1:0")
	before := takeAdminSnapshot(t, admin)

	// The fixture registers its database drop first, so the launcher cleanup
	// below (registered later) runs before the drop.
	databaseURL := dbtest.NewURL(t)
	launcher := startLauncher(t, databaseURL)
	t.Cleanup(launcher.stop)

	if err := launcher.waitHealthy(launcherHealthTimeout); err != nil {
		t.Fatal(err)
	}
	if err := launcher.cmd.Process.Signal(stopSignal); err != nil {
		t.Fatalf("send %v to the launcher: %v", stopSignal, err)
	}
	select {
	case <-launcher.done:
	case <-time.After(launcherDrainTimeout):
		t.Fatalf("the launcher did not exit within %s after %v:\n%s", launcherDrainTimeout, stopSignal, launcher.output)
	}
	if code := launcher.cmd.ProcessState.ExitCode(); code != exitStatus {
		t.Fatalf("launcher exit status = %d, want %d:\n%s", code, exitStatus, launcher.output)
	}
	if !strings.Contains(launcher.output.String(), "server_shutdown_completed") {
		t.Fatalf("the output has no server_shutdown_completed record:\n%s", launcher.output)
	}

	after := takeAdminSnapshot(t, admin)
	if !slices.Equal(before.tables, after.tables) || before.migrationsRows != after.migrationsRows {
		t.Fatalf("the administration database changed: tables %v -> %v, goose_db_version rows %d -> %d",
			before.tables, after.tables, before.migrationsRows, after.migrationsRows)
	}
	assertLauncherTelemetryDisabled(t, launcher.output.String())
	t.Logf("loopback health check passed, server logged server_shutdown_completed, launcher exited %d", exitStatus)
}

// processProbe holds the two system probes that processAliveWith uses, so a
// test can replace them with fakes.
type processProbe struct {
	// signal sends sig to pid, like syscall.Kill.
	signal func(pid int, sig syscall.Signal) error
	// state returns the stdout and the stderr of `ps -o stat= -p pid`. It must
	// stop when ctx ends. The stderr is separate from the error so that
	// processAliveWith can tell a silent status 1 from a failure with a
	// diagnostic.
	state func(ctx context.Context, pid int) (stdout, stderr []byte, err error)
}

var systemProcessProbe = processProbe{
	signal: func(pid int, sig syscall.Signal) error { return syscall.Kill(pid, sig) },
	state: func(ctx context.Context, pid int) ([]byte, []byte, error) {
		var stderr bytes.Buffer
		out, err := runProbe(ctx, &stderr, "ps", "-o", "stat=", "-p", strconv.Itoa(pid))
		return out, stderr.Bytes(), err
	},
}

// processAliveWith reports whether pid is a live process. A zombie that nobody
// has reaped yet counts as gone: it holds no pipe and cannot run. Only a
// confirmed exit counts as gone: ESRCH from the signal probe, or ps exiting
// with status 1 and no output on either stdout or stderr. Any other probe
// failure, including status 1 with a stderr diagnostic, returns an error that
// carries the diagnostic, so a broken probe cannot pass for a process that
// exited. The state probe stops
// when ctx ends.
func processAliveWith(ctx context.Context, probe processProbe, pid int) (bool, error) {
	if err := probe.signal(pid, 0); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return false, nil
		}
		return false, fmt.Errorf("signal probe for pid %d: %w", pid, err)
	}
	out, stderr, err := probe.state(ctx, pid)
	if err != nil {
		var exitErr *exec.ExitError
		diagnostic := strings.TrimSpace(string(stderr))
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && len(bytes.TrimSpace(out)) == 0 && diagnostic == "" {
			return false, nil
		}
		if diagnostic != "" {
			return false, fmt.Errorf("ps probe for pid %d: %w: %s", pid, err, diagnostic)
		}
		return false, fmt.Errorf("ps probe for pid %d: %w", pid, err)
	}
	return !strings.HasPrefix(strings.TrimSpace(string(out)), "Z"), nil
}

// processAlive is processAliveWith on the system probes. It fails the test
// when the probes are inconclusive.
func processAlive(t *testing.T, pid int) bool {
	t.Helper()
	alive, err := processAliveWith(context.Background(), systemProcessProbe, pid)
	if err != nil {
		t.Fatalf("cannot tell whether pid %d is alive: %v", pid, err)
	}
	return alive
}

// readPIDFile waits for a pid file that a fixture script writes.
func readPIDFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && pid > 1 {
				return pid
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the fixture script did not write %s", path)
	return 0
}

func waitForTrackedDescendant(t *testing.T, p *launcherProc, pid, pgid int) {
	t.Helper()
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		if p.tracked(pid, pgid) {
			return
		}
		select {
		case <-timeout.C:
			t.Fatalf("the tracker did not record the detached descendant within 10s: PID %d, PGID %d", pid, pgid)
		case <-ticker.C:
		}
	}
}

// TestLauncherTeardownBoundedWhenLeaderExitedAndDescendantHoldsPipe checks
// that stop returns within a bounded budget and kills the descendant when the
// launcher leader has exited and a descendant still holds the inherited
// stdout and stderr pipe. Without cmd.WaitDelay, cmd.Wait blocks until that
// descendant closes the pipe, and without the group kills the descendant
// outlives the test. It needs no database, node or go.
func TestLauncherTeardownBoundedWhenLeaderExitedAndDescendantHoldsPipe(t *testing.T) {
	for _, tool := range []string{"sh", "sleep", "pgrep", "ps"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not on the path; skipping the teardown test", tool)
		}
	}
	_, setsidErr := exec.LookPath("setsid")

	tests := []struct {
		name string
		// script starts the descendant and publishes its PID to $1.
		script string
		// needsSetsid marks the cases that detach the descendant into its own
		// session and process group.
		needsSetsid bool
	}{
		{
			// The descendant stays in the leader's process group. The leader
			// waits for the release, so the tracker records the descendant
			// while the leader still connects to it; after the leader is
			// reaped, the teardown kills the group only for that recorded
			// member.
			name: "same process group, leader exits after the tracker saw the descendant",
			script: `
sleep 300 &
echo $! > "$1"
IFS= read -r release
exit 0`,
		},
		{
			// The detached shell publishes its own PID after setsid. Exec
			// keeps that PID. The leader reaps the child on EOF if setup fails.
			name: "own process group, leader exits after the tracker saw the descendant",
			script: `
setsid sh -c 'echo "$$" > "$1" && exec sleep 300' sh "$1" &
child=$!
if ! IFS= read -r release; then
	kill "$child" 2>/dev/null
	wait "$child" 2>/dev/null
fi
exit 0`,
			needsSetsid: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.needsSetsid && setsidErr != nil {
				t.Skipf("setsid is not on the path: %v", setsidErr)
			}
			pidFile := filepath.Join(t.TempDir(), "descendant.pid")
			cmd := exec.Command("sh", "-c", tt.script, "sh", pidFile)
			release, err := cmd.StdinPipe()
			if err != nil {
				t.Fatalf("create the fixture release pipe: %v", err)
			}
			p := newLauncherProc(t, cmd)
			var descendant int
			t.Cleanup(func() {
				_ = release.Close()
				if descendant > 1 {
					_ = syscall.Kill(descendant, syscall.SIGKILL)
				}
				select {
				case <-p.done:
					return
				case <-time.After(launcherKillTimeout):
					p.killTree()
				}
				select {
				case <-p.done:
				case <-time.After(launcherKillTimeout):
					t.Error("fixture cleanup could not reap the leader after SIGKILL")
				}
			})
			descendant = readPIDFile(t, pidFile)
			{
				pgid, err := syscall.Getpgid(descendant)
				if err != nil {
					t.Fatalf("get the process group for descendant %d: %v", descendant, err)
				}
				wantPGID := descendant
				if !tt.needsSetsid {
					wantPGID = p.cmd.Process.Pid
				}
				if pgid != wantPGID {
					t.Fatalf("descendant %d has process group %d, want %d", descendant, pgid, wantPGID)
				}
				// Keep the leader connected to the descendant until both IDs
				// are recorded. Stop cannot discover it after reparenting.
				waitForTrackedDescendant(t, p, descendant, pgid)
				if _, err := fmt.Fprintln(release, "exit"); err != nil {
					t.Fatalf("release the fixture leader: %v", err)
				}
			}

			// Wait until the leader has exited, so the descendant is orphaned
			// from the leader. cmd.ProcessState is not read here: cmd.Wait
			// sets it from another goroutine.
			leader := p.cmd.Process.Pid
			deadline := time.Now().Add(10 * time.Second)
			for processAlive(t, leader) {
				if time.Now().After(deadline) {
					t.Fatal("the fixture leader did not exit")
				}
				time.Sleep(20 * time.Millisecond)
			}
			if !processAlive(t, descendant) {
				t.Fatal("the descendant exited with its leader; the fixture does not hold the pipe")
			}

			start := time.Now()
			p.stop()
			elapsed := time.Since(start)
			if budget := launcherPipeDrainDelay + 5*time.Second; elapsed > budget {
				t.Errorf("stop took %s, want at most %s", elapsed, budget)
			}
			select {
			case <-p.done:
			default:
				t.Error("stop returned before the launcher was reaped")
			}
			deadline = time.Now().Add(5 * time.Second)
			for processAlive(t, descendant) && time.Now().Before(deadline) {
				time.Sleep(20 * time.Millisecond)
			}
			if processAlive(t, descendant) {
				t.Errorf("the descendant %d is still running after stop", descendant)
			}
		})
	}
}

func TestLauncherProcessAliveWithInconclusiveProbe(t *testing.T) {
	t.Parallel()

	exit1 := exec.Command("sh", "-c", "exit 1").Run()
	exit2 := exec.Command("sh", "-c", "exit 2").Run()
	if exit1 == nil || exit2 == nil {
		t.Fatal("the fixture commands did not fail")
	}
	errPS := errors.New("ps: fork failed")

	tests := []struct {
		name      string
		signalErr error
		out       string
		stderr    string
		stateErr  error
		wantAlive bool
		wantErr   bool
		// wantErrText is a substring of the error, when one is expected.
		wantErrText string
	}{
		{name: "running", out: "S\n", wantAlive: true},
		{name: "zombie", out: "Z+\n"},
		{name: "ESRCH", signalErr: syscall.ESRCH},
		{name: "ps status 1 and no output", stateErr: exit1},
		{name: "ps status 1 with output", out: "x", stateErr: exit1, wantErr: true},
		{
			name:        "ps status 1 with a stderr diagnostic only",
			stderr:      "ps: cannot read the process table\n",
			stateErr:    exit1,
			wantErr:     true,
			wantErrText: "ps: cannot read the process table",
		},
		{
			name:        "ps status 1 with output and a stderr diagnostic",
			out:         "x",
			stderr:      "ps: warning\n",
			stateErr:    exit1,
			wantErr:     true,
			wantErrText: "ps: warning",
		},
		{name: "ps status 1 with whitespace-only stderr", stderr: " \n", stateErr: exit1},
		{name: "ps status 2", stateErr: exit2, wantErr: true},
		{name: "ps cannot start", stateErr: errPS, wantErr: true},
		{name: "signal EPERM", signalErr: syscall.EPERM, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			probe := processProbe{
				signal: func(int, syscall.Signal) error { return tc.signalErr },
				state: func(context.Context, int) ([]byte, []byte, error) {
					return []byte(tc.out), []byte(tc.stderr), tc.stateErr
				},
			}
			alive, err := processAliveWith(context.Background(), probe, 4242)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, want error: %t", err, tc.wantErr)
			}
			if alive != tc.wantAlive {
				t.Fatalf("alive = %t, want %t", alive, tc.wantAlive)
			}
			if tc.wantErrText != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErrText)) {
				t.Fatalf("error = %v, want it to contain %q", err, tc.wantErrText)
			}
		})
	}
}

// TestLauncherDescendantStaysPendingOnProbeDiagnostic checks that a state
// probe that exits with status 1 and only a stderr diagnostic leaves the
// descendant pending in the exit wait, while a silent status 1 counts as
// exited.
func TestLauncherDescendantStaysPendingOnProbeDiagnostic(t *testing.T) {
	t.Parallel()

	exit1 := exec.Command("sh", "-c", "exit 1").Run()
	if exit1 == nil {
		t.Fatal("the fixture command did not fail")
	}
	id := procIdentity{pid: 4242, pgid: 4242, start: "Thu Dec  3 10:00:00 2026"}
	lookup := func(context.Context, int) (procIdentity, bool, error) { return id, true, nil }
	tests := []struct {
		name        string
		stderr      string
		wantPending bool
	}{
		{name: "stderr diagnostic", stderr: "ps: cannot read the process table", wantPending: true},
		{name: "silent status 1"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			probe := processProbe{
				signal: func(int, syscall.Signal) error { return nil },
				state: func(context.Context, int) ([]byte, []byte, error) {
					return nil, []byte(tc.stderr), exit1
				},
			}
			alive := func(ctx context.Context, id procIdentity) (bool, error) {
				return identityAliveWith(ctx, id, lookup, probe)
			}
			got := waitForDescendantExit([]procIdentity{id}, alive, 200*time.Millisecond, 20*time.Millisecond)
			if pending := len(got) > 0; pending != tc.wantPending {
				t.Fatalf("pending = %v, want pending: %t", got, tc.wantPending)
			}
		})
	}
}

func TestLauncherSignalTargets(t *testing.T) {
	t.Parallel()

	const launcherPID = 500
	// launcher is the identity that newLauncherProc records at start.
	launcher := procIdentity{pid: launcherPID, pgid: launcherPID, start: "Thu Dec  3 09:59:59 2026"}
	member := procIdentity{pid: 600, pgid: 600, start: "Thu Dec  3 10:00:00 2026"}
	groupMember := procIdentity{pid: 601, pgid: launcherPID, start: "s"}
	table := func(m map[int]procIdentity) func(int) (procIdentity, bool, error) {
		return func(pid int) (procIdentity, bool, error) {
			id, ok := m[pid]
			return id, ok, nil
		}
	}
	probeErr := errors.New("ps: fork failed")

	tests := []struct {
		name      string
		recorded  []procIdentity
		lookup    func(int) (procIdentity, bool, error)
		wantPIDs  []int
		wantPGIDs []int
		wantErrs  int
	}{
		{
			name:      "launcher unreaped and verified: its group is a target",
			recorded:  []procIdentity{launcher},
			lookup:    table(map[int]procIdentity{launcherPID: launcher}),
			wantPIDs:  []int{launcherPID},
			wantPGIDs: []int{launcherPID},
		},
		{
			// The launcher is reaped while Cmd.Wait still collects output, so
			// the lifecycle channel is still open. The group is not selected
			// without a verified member.
			name:     "launcher reaped and nothing alive: no launcher group",
			recorded: []procIdentity{launcher, member},
			lookup:   table(nil),
		},
		{
			name:     "launcher pid reused by another process: no launcher group",
			recorded: []procIdentity{launcher},
			lookup: table(map[int]procIdentity{
				launcherPID: {pid: launcherPID, pgid: launcherPID, start: "Thu Dec  3 11:30:00 2026"},
			}),
		},
		{
			name:     "launcher group id reused by another leader: no launcher group",
			recorded: []procIdentity{launcher},
			lookup: table(map[int]procIdentity{
				launcherPID: {pid: launcherPID, pgid: 77, start: launcher.start},
			}),
			wantPIDs: []int{launcherPID},
		},
		{
			name:     "launcher not recorded and no member: no launcher group",
			recorded: nil,
			lookup:   table(nil),
		},
		{
			name:      "reaped launcher: a verified group member keeps the group",
			recorded:  []procIdentity{launcher, groupMember},
			lookup:    table(map[int]procIdentity{601: groupMember}),
			wantPIDs:  []int{601},
			wantPGIDs: []int{launcherPID},
		},
		{
			name:     "reaped launcher: a member that left the group does not keep it",
			recorded: []procIdentity{launcher, groupMember},
			lookup: table(map[int]procIdentity{
				601: {pid: 601, pgid: 77, start: groupMember.start},
			}),
			wantPIDs: []int{601},
		},
		{
			name:     "reaped launcher: a failed lookup of the member leaves the group unselected",
			recorded: []procIdentity{launcher, groupMember},
			lookup: func(pid int) (procIdentity, bool, error) {
				if pid == 601 {
					return procIdentity{}, false, probeErr
				}
				return procIdentity{}, false, nil
			},
			wantErrs: 1,
		},
		{
			name:     "failed lookup of the launcher leaves its group unselected",
			recorded: []procIdentity{launcher},
			lookup:   func(int) (procIdentity, bool, error) { return procIdentity{}, false, probeErr },
			wantErrs: 1,
		},
		{
			name:      "surviving descendant: verified pid and group",
			recorded:  []procIdentity{member},
			lookup:    table(map[int]procIdentity{600: member}),
			wantPIDs:  []int{600},
			wantPGIDs: []int{600},
		},
		{
			name:     "reused pid: same pid with another start time",
			recorded: []procIdentity{member},
			lookup: table(map[int]procIdentity{
				600: {pid: 600, pgid: 600, start: "Thu Dec  3 11:30:00 2026"},
			}),
		},
		{
			name:     "reused group: verified member moved to another group",
			recorded: []procIdentity{member},
			lookup: table(map[int]procIdentity{
				600: {pid: 600, pgid: 77, start: member.start},
			}),
			wantPIDs: []int{600},
		},
		{
			name:     "failed probe signals nothing for that process",
			recorded: []procIdentity{member},
			lookup:   func(int) (procIdentity, bool, error) { return procIdentity{}, false, probeErr },
			wantErrs: 1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pids, pgids, errs := signalTargets(tc.recorded, tc.lookup)
			slices.Sort(pids)
			slices.Sort(pgids)
			if !slices.Equal(pids, tc.wantPIDs) || !slices.Equal(pgids, tc.wantPGIDs) || len(errs) != tc.wantErrs {
				t.Fatalf("pids = %v, pgids = %v, errs = %d; want pids %v, pgids %v, errs %d",
					pids, pgids, len(errs), tc.wantPIDs, tc.wantPGIDs, tc.wantErrs)
			}
		})
	}
}

// TestLauncherLookupProcIdentity checks the real identity probe on this
// process and on a pid that does not exist.
func TestLauncherLookupProcIdentity(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("ps"); err != nil {
		t.Skipf("ps is not on the path: %v", err)
	}
	id, ok, err := lookupProcIdentity(context.Background(), os.Getpid())
	if err != nil || !ok {
		t.Fatalf("lookup of the test process: ok=%t err=%v", ok, err)
	}
	if id.pid != os.Getpid() || id.start == "" {
		t.Fatalf("identity = %+v", id)
	}
	again, _, _ := lookupProcIdentity(context.Background(), os.Getpid())
	if again != id {
		t.Fatalf("identity changed between lookups: %+v != %+v", id, again)
	}

	// A reaped child's pid no longer resolves.
	cmd := exec.Command("sh", "-c", "exit 0")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := lookupProcIdentity(context.Background(), cmd.Process.Pid); err != nil || ok {
		t.Fatalf("lookup of a reaped pid: ok=%t err=%v, want false and no error", ok, err)
	}
}

// TestLauncherTeardownNormalReaping checks that a launcher that exits by
// itself with no descendant is reaped by stop, which signals only the
// launcher's own, still unreaped, group.
func TestLauncherTeardownNormalReaping(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"sh", "pgrep", "ps"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not on the path; skipping the teardown test", tool)
		}
	}
	p := newLauncherProc(t, exec.Command("sh", "-c", "echo done"))
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the fixture launcher did not exit")
	}
	p.stop()
	if got := p.output.String(); !strings.Contains(got, "done") {
		t.Fatalf("output = %q, want it to contain done", got)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.seen) != 0 {
		t.Fatalf("recorded descendants of a childless launcher: %v", p.seen)
	}
}

// TestLauncherRecordsOwnIdentity checks that newLauncherProc records the
// identity of a running launcher, which is how the teardown verifies the
// launcher group, and that stop still reaps it.
func TestLauncherRecordsOwnIdentity(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"sh", "pgrep", "ps"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not on the path; skipping the teardown test", tool)
		}
	}
	p := newLauncherProc(t, exec.Command("sh", "-c", "exec sleep 60"))
	pid := p.cmd.Process.Pid
	if p.launcher.pid != pid || p.launcher.pgid != pid || p.launcher.start == "" {
		p.stop()
		t.Fatalf("launcher identity = %+v, want pid and pgid %d and a start time", p.launcher, pid)
	}
	p.stop()
	select {
	case <-p.done:
	default:
		t.Fatal("stop returned before the launcher was reaped")
	}
}

// TestLauncherStopReportsSurvivingDescendant checks that stop fails, within
// its bound, when a recorded descendant cannot be proven to have exited, and
// that it stays quiet when every recorded descendant is gone.
func TestLauncherStopReportsSurvivingDescendant(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"sh", "pgrep", "ps"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not on the path; skipping the teardown test", tool)
		}
	}
	survivor := procIdentity{pid: 4242, pgid: 4242, start: "Thu Dec  3 10:00:00 2026"}
	gone := procIdentity{pid: 4243, pgid: 4243, start: "Thu Dec  3 10:00:01 2026"}
	tests := []struct {
		name         string
		alive        func(context.Context, procIdentity) (bool, error)
		wantReported bool
		wantPID      string
	}{
		{
			name:         "descendant stays alive",
			alive:        func(_ context.Context, id procIdentity) (bool, error) { return id == survivor, nil },
			wantReported: true,
			wantPID:      "[4242]",
		},
		{
			name:         "liveness probe fails",
			alive:        func(context.Context, procIdentity) (bool, error) { return false, errors.New("ps: fork failed") },
			wantReported: true,
			wantPID:      "[4242 4243]",
		},
		{
			name:  "every descendant is gone",
			alive: func(context.Context, procIdentity) (bool, error) { return false, nil },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := newLauncherProc(t, exec.Command("sh", "-c", "echo done"))
			select {
			case <-p.done:
			case <-time.After(10 * time.Second):
				t.Fatal("the fixture launcher did not exit")
			}
			p.mu.Lock()
			p.seen[survivor] = struct{}{}
			p.seen[gone] = struct{}{}
			p.mu.Unlock()
			p.alive = tt.alive
			p.descendantExitTimeout = 300 * time.Millisecond
			var reports []string
			p.errorf = func(format string, args ...any) { reports = append(reports, fmt.Sprintf(format, args...)) }

			start := time.Now()
			p.stop()
			if elapsed := time.Since(start); elapsed > 5*time.Second {
				t.Errorf("stop took %s, want a prompt failure report", elapsed)
			}
			switch {
			case tt.wantReported && len(reports) != 1:
				t.Fatalf("reports = %q, want one report", reports)
			case tt.wantReported && !strings.Contains(reports[0], tt.wantPID):
				t.Fatalf("report = %q, want it to name %s", reports[0], tt.wantPID)
			case !tt.wantReported && len(reports) != 0:
				t.Fatalf("reports = %q, want none", reports)
			}
		})
	}
}

// TestLauncherWaitForDescendantExit checks the poll loop: a descendant that
// exits after a few polls is not reported, and one that stays alive is.
func TestLauncherWaitForDescendantExit(t *testing.T) {
	t.Parallel()
	a := procIdentity{pid: 1001, start: "a"}
	b := procIdentity{pid: 1002, start: "b"}
	polls := 0
	exitsAfterPolls := func(_ context.Context, id procIdentity) (bool, error) {
		if id == a {
			polls++
			return polls < 3, nil
		}
		return false, nil
	}
	if got := waitForDescendantExit([]procIdentity{a, b}, exitsAfterPolls, time.Second, time.Millisecond); len(got) != 0 {
		t.Fatalf("survivors = %v, want none", got)
	}
	always := func(_ context.Context, id procIdentity) (bool, error) { return id == b, nil }
	got := waitForDescendantExit([]procIdentity{a, b}, always, 50*time.Millisecond, time.Millisecond)
	if len(got) != 1 || got[0] != b {
		t.Fatalf("survivors = %v, want only %v", got, b)
	}
}

// stallingProbe returns a probe stand-in for the system probes: it blocks on
// the fake clock until its context ends or perProbe has passed, like runProbe
// with launcherProbeTimeout, and then fails with the context error.
func stallingProbe(ctx context.Context, perProbe time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, perProbe)
	defer cancel()
	<-ctx.Done()
	return fmt.Errorf("probe stalled: %w", ctx.Err())
}

// TestLauncherWaitForDescendantExitSharesOneBudget checks that the budget of
// the wait bounds every probe together, on the fake clock of synctest.
func TestLauncherWaitForDescendantExitSharesOneBudget(t *testing.T) {
	t.Parallel()
	const (
		budget   = 10 * time.Second
		perProbe = launcherProbeTimeout
	)
	ids := []procIdentity{
		{pid: 2001, start: "a"}, {pid: 2002, start: "b"}, {pid: 2003, start: "c"}, {pid: 2004, start: "d"},
	}

	t.Run("four stalled probes end with the budget", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			alive := func(ctx context.Context, _ procIdentity) (bool, error) {
				return false, stallingProbe(ctx, perProbe)
			}
			got := waitForDescendantExit(ids, alive, budget, 50*time.Millisecond)
			// Per-identity budgets would take 4*perProbe = 12s here.
			if elapsed := time.Since(start); elapsed != budget {
				t.Fatalf("wait took %s, want exactly the budget %s", elapsed, budget)
			}
			if !slices.Equal(got, ids) {
				t.Fatalf("survivors = %v, want all four %v", got, ids)
			}
		})
	})

	t.Run("lookup finishes and the state probe stalls", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			lookup := func(ctx context.Context, pid int) (procIdentity, bool, error) {
				// The lookup answers after 2s and verifies the incarnation.
				select {
				case <-time.After(2 * time.Second):
				case <-ctx.Done():
					return procIdentity{}, false, ctx.Err()
				}
				for _, id := range ids {
					if id.pid == pid {
						return id, true, nil
					}
				}
				return procIdentity{}, false, nil
			}
			probe := processProbe{
				signal: func(int, syscall.Signal) error { return nil },
				state: func(ctx context.Context, _ int) ([]byte, []byte, error) {
					return nil, nil, stallingProbe(ctx, perProbe)
				},
			}
			alive := func(ctx context.Context, id procIdentity) (bool, error) {
				return identityAliveWith(ctx, id, lookup, probe)
			}
			got := waitForDescendantExit(ids, alive, budget, 50*time.Millisecond)
			// Each identity needs 2s + 3s, so a per-probe 3s cap and a fresh
			// lookup budget would run 4*5s = 20s; the shared budget stops at 10s.
			if elapsed := time.Since(start); elapsed != budget {
				t.Fatalf("wait took %s, want exactly the budget %s", elapsed, budget)
			}
			if !slices.Equal(got, ids) {
				t.Fatalf("survivors = %v, want all four %v", got, ids)
			}
		})
	})

	t.Run("verified exit, canceled probe and unvisited identity", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			const shortBudget = 5 * time.Second
			gone, stalls, unvisited := ids[0], ids[1], ids[2]
			var probed []procIdentity
			alive := func(ctx context.Context, id procIdentity) (bool, error) {
				probed = append(probed, id)
				if id == gone {
					return false, nil
				}
				// No per-probe cap: only the wait budget ends the probe.
				<-ctx.Done()
				return false, ctx.Err()
			}
			start := time.Now()
			got := waitForDescendantExit([]procIdentity{gone, stalls, unvisited}, alive, shortBudget, 50*time.Millisecond)
			if elapsed := time.Since(start); elapsed != shortBudget {
				t.Fatalf("wait took %s, want exactly the budget %s", elapsed, shortBudget)
			}
			if want := []procIdentity{stalls, unvisited}; !slices.Equal(got, want) {
				t.Fatalf("survivors = %v, want %v: the verified exit is excluded, the canceled probe and the unchecked identity are listed", got, want)
			}
			if want := []procIdentity{gone, stalls}; !slices.Equal(probed, want) {
				t.Fatalf("probed = %v, want %v: nothing is probed after the budget ended", probed, want)
			}
		})
	})
}

// TestLauncherIdentityAliveWith checks that the exited and reused-pid
// interpretation of identityAlive does not depend on the budget.
func TestLauncherIdentityAliveWith(t *testing.T) {
	t.Parallel()
	id := procIdentity{pid: 4242, pgid: 4242, start: "Thu Dec  3 10:00:00 2026"}
	running := processProbe{
		signal: func(int, syscall.Signal) error { return nil },
		state:  func(context.Context, int) ([]byte, []byte, error) { return []byte("S\n"), nil, nil },
	}
	lookupErr := errors.New("ps: fork failed")
	tests := []struct {
		name      string
		lookup    func(context.Context, int) (procIdentity, bool, error)
		wantAlive bool
		wantErr   bool
	}{
		{name: "same incarnation is alive", lookup: func(context.Context, int) (procIdentity, bool, error) { return id, true, nil }, wantAlive: true},
		{name: "missing pid is gone", lookup: func(context.Context, int) (procIdentity, bool, error) { return procIdentity{}, false, nil }},
		{name: "reused pid is gone", lookup: func(context.Context, int) (procIdentity, bool, error) {
			return procIdentity{pid: 4242, start: "Thu Dec  3 11:30:00 2026"}, true, nil
		}},
		{name: "failed lookup is an error", lookup: func(context.Context, int) (procIdentity, bool, error) {
			return procIdentity{}, false, lookupErr
		}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			alive, err := identityAliveWith(context.Background(), id, tc.lookup, running)
			if (err != nil) != tc.wantErr || alive != tc.wantAlive {
				t.Fatalf("alive = %t, err = %v; want alive %t, error %t", alive, err, tc.wantAlive, tc.wantErr)
			}
		})
	}
}

// stallProbeTools puts a pgrep and a ps shim that never return first on PATH.
// The shim execs sleep, so killing the probe kills the stall too.
func stallProbeTools(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"pgrep", "ps"} {
		script := "#!/bin/sh\nexec sleep 60\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil { //nolint:gosec // The shim must be executable.
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// TestLauncherStalledProbesAreBounded checks that a pgrep or ps that never
// returns fails or ends the fixture step within the probe deadline instead of
// hanging it, and that the teardown still reaps the launcher.
//
// Not parallel: t.Setenv replaces PATH for the whole process, and a parallel
// test must not see the stalled shims.
func TestLauncherStalledProbesAreBounded(t *testing.T) { //nolint:paralleltest // Not parallel: t.Setenv, see the comment above.
	stallProbeTools(t)
	// A stalled probe is killed at launcherProbeTimeout; allow scheduling slack.
	bound := launcherProbeTimeout + launcherProbeWaitDelay + 2*time.Second

	t.Run("descendantPIDs", func(t *testing.T) {
		start := time.Now()
		pids := descendantPIDs(context.Background(), os.Getpid())
		if elapsed := time.Since(start); elapsed > bound {
			t.Fatalf("descendantPIDs took %s, want at most %s", elapsed, bound)
		}
		if len(pids) != 0 {
			t.Fatalf("descendantPIDs = %v, want none from a stalled probe", pids)
		}
	})

	t.Run("descendantPIDs honors an earlier context deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		start := time.Now()
		_ = descendantPIDs(ctx, os.Getpid())
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("descendantPIDs took %s, want the 300ms context deadline", elapsed)
		}
	})

	t.Run("lookupProcIdentity", func(t *testing.T) {
		start := time.Now()
		_, ok, err := lookupProcIdentity(context.Background(), os.Getpid())
		if elapsed := time.Since(start); elapsed > bound {
			t.Fatalf("lookupProcIdentity took %s, want at most %s", elapsed, bound)
		}
		if ok || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("lookupProcIdentity ok=%t err=%v, want a deadline error", ok, err)
		}
	})

	t.Run("processAliveWith reports an error", func(t *testing.T) {
		start := time.Now()
		_, err := processAliveWith(context.Background(), systemProcessProbe, os.Getpid())
		if elapsed := time.Since(start); elapsed > bound {
			t.Fatalf("processAliveWith took %s, want at most %s", elapsed, bound)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("processAliveWith err = %v, want a deadline error, not an alive or gone answer", err)
		}
	})

	t.Run("stop reaps the launcher", func(t *testing.T) {
		p := newLauncherProc(t, exec.Command("sh", "-c", "exec sleep 60"))
		start := time.Now()
		p.stop()
		// stop scans once and looks up identities once, each within the scan
		// budget; the launcher itself ends on SIGTERM.
		if elapsed, limit := time.Since(start), 2*launcherScanBudget; elapsed > limit {
			t.Fatalf("stop took %s, want at most %s", elapsed, limit)
		}
		select {
		case <-p.done:
		default:
			t.Fatal("stop returned before the launcher was reaped")
		}
	})
}

// requireTeardownTools skips a teardown test when a system probe is missing.
func requireTeardownTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"sh", "sleep", "pgrep", "ps"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not on the path; skipping the teardown test", tool)
		}
	}
}

// heldScan is a synthetic descendant scan: the first scan reports that it has
// collected an identity and then blocks before it publishes, until the test
// releases it. Later scans find nothing.
type heldScan struct {
	id       procIdentity
	entered  chan struct{}
	release  chan struct{}
	scans    atomic.Int32
	enterOne sync.Once
}

func newHeldScan(id procIdentity) *heldScan {
	return &heldScan{id: id, entered: make(chan struct{}), release: make(chan struct{})}
}

func (h *heldScan) collect(context.Context) []procIdentity {
	if h.scans.Add(1) != 1 {
		return nil
	}
	h.enterOne.Do(func() { close(h.entered) })
	<-h.release
	return []procIdentity{h.id}
}

// releaseOnce unblocks the held scan; it is safe to call more than once.
func (h *heldScan) releaseOnce() {
	select {
	case <-h.release:
	default:
		close(h.release)
	}
}

// probeLog records the pids that a teardown pass verified.
type probeLog struct {
	mu   sync.Mutex
	pids []int
}

func (l *probeLog) add(pid int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pids = append(l.pids, pid)
}

func (l *probeLog) saw(pid int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Contains(l.pids, pid)
}

// TestLauncherStopJoinsInFlightScanBeforeFinalCleanup holds a descendant scan
// after it collected an identity and before it publishes the identity, and
// starts the cleanup after the launcher has exited. A fresh scan can no longer
// find a descendant that was reparented after the collection, so the cleanup
// has to wait for the held scan: both the kill pass and the exit verification
// pass must see the published identity, and neither may start before the
// release.
func TestLauncherStopJoinsInFlightScanBeforeFinalCleanup(t *testing.T) {
	t.Parallel()
	requireTeardownTools(t)
	held := newHeldScan(procIdentity{pid: 4_000_001, pgid: 4_000_001, start: "Thu Dec  3 10:00:00 2026"})
	t.Cleanup(held.releaseOnce)
	var killPass, exitPass probeLog
	p := newLauncherProc(t, exec.Command("sh", "-c", "echo done"), func(p *launcherProc) {
		p.collect = held.collect
		p.lookup = func(_ context.Context, pid int) (procIdentity, bool, error) {
			killPass.add(pid)
			return procIdentity{}, false, nil
		}
		p.alive = func(_ context.Context, id procIdentity) (bool, error) {
			exitPass.add(id.pid)
			return false, nil
		}
		p.errorf = func(format string, args ...any) { t.Errorf(format, args...) }
	})
	select {
	case <-held.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the tracker did not start its first scan")
	}
	// The cleanup starts after the launcher has exited and been reaped.
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the fixture launcher did not exit")
	}

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		p.stop()
	}()
	select {
	case <-stopped:
		t.Fatal("stop returned while a scan that had collected an identity was not yet published")
	case <-time.After(500 * time.Millisecond):
	}
	if killPass.saw(held.id.pid) || exitPass.saw(held.id.pid) {
		t.Fatal("a teardown pass ran before the held scan published")
	}

	held.releaseOnce()
	select {
	case <-stopped:
	case <-time.After(15 * time.Second):
		t.Fatal("stop did not finish after the held scan was released")
	}
	if !killPass.saw(held.id.pid) {
		t.Errorf("the kill pass did not verify the published identity %+v", held.id)
	}
	if !exitPass.saw(held.id.pid) {
		t.Errorf("the exit verification pass did not check the published identity %+v", held.id)
	}
}

// TestLauncherStopPreventsNewScans checks that, after stop closed the gate, the
// tracker starts no further scan and a repeated stop is safe: it neither
// scans nor reports a failure, and it stays prompt.
func TestLauncherStopPreventsNewScans(t *testing.T) {
	t.Parallel()
	requireTeardownTools(t)
	var scans atomic.Int32
	var reports []string
	p := newLauncherProc(t, exec.Command("sh", "-c", "echo done"), func(p *launcherProc) {
		p.collect = func(context.Context) []procIdentity {
			scans.Add(1)
			return nil
		}
		p.errorf = func(format string, args ...any) { reports = append(reports, fmt.Sprintf(format, args...)) }
	})
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the fixture launcher did not exit")
	}

	p.stop()
	afterFirst := scans.Load()
	// More than one tracker interval: a tracker that kept running would scan.
	time.Sleep(3 * launcherTrackInterval)
	start := time.Now()
	p.stop()
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("the second stop took %s, want a prompt return", elapsed)
	}
	if got := scans.Load(); got != afterFirst {
		t.Errorf("scans after the first stop = %d, want %d: stop must prevent new scans", got, afterFirst)
	}
	if p.recordDescendants() {
		t.Error("recordDescendants started a scan after stop")
	}
	if len(reports) != 0 {
		t.Errorf("reports = %q, want none from a repeated stop", reports)
	}
}

// TestLauncherStopBoundsTheWaitForAStuckScan checks that a scan that never
// publishes delays stop by no more than the scan wait budget, and that stop
// still reaps the launcher.
func TestLauncherStopBoundsTheWaitForAStuckScan(t *testing.T) {
	t.Parallel()
	requireTeardownTools(t)
	held := newHeldScan(procIdentity{pid: 4_000_002, pgid: 4_000_002, start: "Thu Dec  3 10:00:01 2026"})
	t.Cleanup(held.releaseOnce)
	const budget = 300 * time.Millisecond
	p := newLauncherProc(t, exec.Command("sh", "-c", "echo done"), func(p *launcherProc) {
		p.collect = held.collect
		p.scanWaitBudget = budget
	})
	select {
	case <-held.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the tracker did not start its first scan")
	}
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the fixture launcher did not exit")
	}

	start := time.Now()
	p.stop()
	if elapsed, limit := time.Since(start), budget+5*time.Second; elapsed > limit {
		t.Errorf("stop took %s with a stuck scan, want at most %s", elapsed, limit)
	}
	select {
	case <-p.done:
	default:
		t.Error("stop returned before the launcher was reaped")
	}
}

// TestLauncherStopDrainTimeoutUsesTheFinalSet checks the graceful drain
// timeout. The launcher ignores SIGTERM, so stop waits for the drain, then
// joins the scan that was held during the drain, and kills the launcher with
// the published identity in the same final set. The drain timeout is
// shortened for the test.
func TestLauncherStopDrainTimeoutUsesTheFinalSet(t *testing.T) {
	t.Parallel()
	requireTeardownTools(t)
	held := newHeldScan(procIdentity{pid: 4_000_003, pgid: 4_000_003, start: "Thu Dec  3 10:00:02 2026"})
	t.Cleanup(held.releaseOnce)
	var killPass, exitPass probeLog
	const drain = 400 * time.Millisecond
	// The shell ignores SIGTERM and execs sleep, which inherits the ignored
	// disposition, so only SIGKILL ends the launcher.
	p := newLauncherProc(t, exec.Command("sh", "-c", "trap '' TERM; echo ready; exec sleep 300"), func(p *launcherProc) {
		p.collect = held.collect
		p.drainTimeout = drain
		// The held identity is a fixture pid above the pid range of macOS,
		// where ps rejects it with "process id too large" and the lookup fails
		// instead of reporting a missing process. The fixture pid is answered
		// as a missing process without ps; the launcher is probed for real.
		p.lookup = func(ctx context.Context, pid int) (procIdentity, bool, error) {
			killPass.add(pid)
			if pid == held.id.pid {
				return procIdentity{}, false, nil
			}
			return lookupProcIdentity(ctx, pid)
		}
		p.alive = func(ctx context.Context, id procIdentity) (bool, error) {
			exitPass.add(id.pid)
			if id.pid == held.id.pid {
				return false, nil
			}
			return identityAlive(ctx, id)
		}
		p.errorf = func(format string, args ...any) { t.Errorf(format, args...) }
	})
	t.Cleanup(func() { p.killTree() })
	select {
	case <-held.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the tracker did not start its first scan")
	}
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(p.output.String(), "ready") {
		if time.Now().After(deadline) {
			t.Fatal("the launcher did not install its SIGTERM trap")
		}
		time.Sleep(10 * time.Millisecond)
	}

	stopped := make(chan struct{})
	start := time.Now()
	go func() {
		defer close(stopped)
		p.stop()
	}()
	// Release the scan after the drain timeout has passed, while stop waits for it.
	time.Sleep(drain + 400*time.Millisecond)
	select {
	case <-stopped:
		t.Fatal("stop returned while the held scan was unpublished")
	default:
	}
	held.releaseOnce()
	select {
	case <-stopped:
	case <-time.After(drain + launcherKillTimeout + launcherDescendantExitTimeout + 5*time.Second):
		t.Fatal("stop did not finish after the drain timeout")
	}
	if elapsed := time.Since(start); elapsed < drain {
		t.Errorf("stop took %s, want at least the drain timeout %s", elapsed, drain)
	}
	select {
	case <-p.done:
	default:
		t.Error("stop returned before the launcher was reaped")
	}
	if !killPass.saw(held.id.pid) || !exitPass.saw(held.id.pid) {
		t.Errorf("kill pass saw %v, exit pass saw %v: both want the published identity %d",
			killPass.pids, exitPass.pids, held.id.pid)
	}
	if !killPass.saw(p.launcher.pid) {
		t.Errorf("the kill pass did not verify the launcher %d", p.launcher.pid)
	}
}
