// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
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
	// reused for an unrelated process is never signalled. An identity enters
	// the set only after the scan confirmed that the process is a child of a
	// process that belongs to the fixture (see collectOwnedDescendants).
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
	// start is the `ps -o lstart=` text, the process start time. ps shows it
	// with a resolution of one second on Linux and macOS, so two processes
	// that got the same pid within one second have the same start text.
	start string
	// ticks is the process start time in clock ticks since boot, from
	// /proc/<pid>/stat. It tells apart two incarnations of one pid within the
	// same second. It is empty where the fixture cannot read it (every platform
	// without procfs, for example macOS); the identity is then weak, see
	// safeToSignal.
	ticks string
}

// sameIncarnation reports whether cur, read now for the pid of id, is the
// process that id recorded. It ignores the process group, so it errs towards
// "still running" for the exit verification.
func (id procIdentity) sameIncarnation(cur procIdentity) bool {
	return cur.pid == id.pid && cur.start == id.start && cur.ticks == id.ticks
}

// safeToSignal reports whether cur, read now for the pid of id, is certainly
// the process that id recorded, so that a signal to it stays within the fixture.
// With a start time in ticks the identity is exact. Without it only the start
// second tells incarnations apart, which a reused pid can share with the
// recorded process, so the identity must also agree on the process group.
func (id procIdentity) safeToSignal(cur procIdentity) bool {
	if !id.sameIncarnation(cur) {
		return false
	}
	return id.ticks != "" || cur.pgid == id.pgid
}

// procfsAvailable reports whether /proc/<pid>/stat can be read. It is false on
// every platform without procfs and in a Linux sandbox without a /proc mount;
// there a missing /proc/<pid> does not mean that the process is gone.
var procfsAvailable = sync.OnceValue(func() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	_, err := os.ReadFile("/proc/self/stat")
	return err == nil
})

// parseProcStartTicks returns the start time field of the content of
// /proc/<pid>/stat. The command name (field 2) is in parentheses and can
// contain spaces and parentheses, so the fields are counted after the last
// closing parenthesis. The start time is field 22.
func parseProcStartTicks(stat []byte) (string, error) {
	end := bytes.LastIndexByte(stat, ')')
	if end < 0 {
		return "", fmt.Errorf("proc stat %q has no command field", stat)
	}
	fields := strings.Fields(string(stat[end+1:]))
	// fields[0] is field 3 (the state), so field 22 is fields[19].
	const startIndex = 22 - 3
	if len(fields) <= startIndex {
		return "", fmt.Errorf("proc stat %q has %d fields after the command, want more than %d", stat, len(fields), startIndex)
	}
	if _, err := strconv.ParseUint(fields[startIndex], 10, 64); err != nil {
		return "", fmt.Errorf("proc stat start time %q: %w", fields[startIndex], err)
	}
	return fields[startIndex], nil
}

// procStartTicks reads the start time of pid in clock ticks. Without procfs it
// returns "" and no error. A missing process returns an error that wraps
// fs.ErrNotExist.
func procStartTicks(pid int) (string, error) {
	if !procfsAvailable() {
		return "", nil
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			return "", fmt.Errorf("process %d is gone: %w", pid, fs.ErrNotExist)
		}
		return "", fmt.Errorf("read the start time of pid %d: %w", pid, err)
	}
	// A process that exits while /proc/<pid>/stat is read can return no data.
	if len(bytes.TrimSpace(data)) == 0 {
		return "", fmt.Errorf("process %d is gone: %w", pid, fs.ErrNotExist)
	}
	return parseProcStartTicks(data)
}

// lookupProcState reads the current identity and the parent pid of pid
// through ps, which works on Linux and macOS, and on Linux through procfs for
// the exact start time. It returns false without an error when the process
// does not exist, and an error when the probe itself failed or timed out, or
// when the pid changed owner during the lookup.
func lookupProcState(ctx context.Context, pid int) (procIdentity, int, bool, error) {
	ticks, err := procStartTicks(pid)
	if errors.Is(err, fs.ErrNotExist) {
		return procIdentity{}, 0, false, nil
	}
	if err != nil {
		return procIdentity{}, 0, false, err
	}
	var stderr bytes.Buffer
	out, err := runProbe(ctx, &stderr, "ps", "-o", "ppid=,pgid=,lstart=", "-p", strconv.Itoa(pid))
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && len(bytes.TrimSpace(out)) == 0 && stderr.Len() == 0 {
			return procIdentity{}, 0, false, nil
		}
		return procIdentity{}, 0, false, fmt.Errorf("ps identity probe for pid %d: %w: %s", pid, err, strings.TrimSpace(stderr.String()))
	}
	fields := strings.Fields(string(out))
	if len(fields) < 3 {
		return procIdentity{}, 0, false, fmt.Errorf("ps identity probe for pid %d: unexpected output %q", pid, out)
	}
	ppid, err := strconv.Atoi(fields[0])
	if err != nil {
		return procIdentity{}, 0, false, fmt.Errorf("ps identity probe for pid %d: ppid %q: %w", pid, fields[0], err)
	}
	pgid, err := strconv.Atoi(fields[1])
	if err != nil {
		return procIdentity{}, 0, false, fmt.Errorf("ps identity probe for pid %d: pgid %q: %w", pid, fields[1], err)
	}
	// ps and procfs are two reads. If the start time changed between them, the
	// pid went to another process in the meantime and ps may have described
	// either one, so the lookup is uncertain.
	again, err := procStartTicks(pid)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return procIdentity{}, 0, false, err
	}
	if err != nil || again != ticks {
		return procIdentity{}, 0, false, fmt.Errorf("ps identity probe for pid %d: the process changed during the lookup", pid)
	}
	return procIdentity{pid: pid, pgid: pgid, start: strings.Join(fields[2:], " "), ticks: ticks}, ppid, true, nil
}

// lookupProcIdentity is lookupProcState without the parent pid.
func lookupProcIdentity(ctx context.Context, pid int) (procIdentity, bool, error) {
	id, _, ok, err := lookupProcState(ctx, pid)
	return id, ok, err
}

// killVerified sends SIGKILL, through kill, to the recorded processes and
// process groups that still belong to the fixture. kill takes a pid, or the
// negative process group id like syscall.Kill.
//
// Each recorded process is looked up immediately before its own signal, and
// not once for the whole set before the first signal, so the answer cannot be
// outdated by the signals that come before it (a reused pid) and the lookup
// that justifies a signal is the last step before it. A process is signalled
// only when safeToSignal accepts its current identity. A process that is
// still in its recorded process group takes the group with it, once per group:
// the verified member shows that the group id still belongs to the fixture. An
// exited launcher or build leader can leave a descendant in its group that
// holds the output pipe. A process that is not in its recorded group, which
// only an exact identity allows, is signalled alone. A failed lookup signals
// nothing for that process and returns an error; the other processes are still
// handled. Whether the output pipes are still being collected says nothing
// about ownership: Go reaps the launcher before it waits for the pipes, and the
// kernel can reuse the pid and the group id once the launcher is reaped.
func killVerified(recorded []procIdentity, lookup func(pid int) (procIdentity, bool, error),
	kill func(target int) error) (errs []error) {
	groups := map[int]struct{}{}
	for _, id := range recorded {
		cur, ok, err := lookup(id.pid)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !ok || !id.safeToSignal(cur) {
			continue
		}
		if cur.pgid != id.pgid {
			_ = kill(id.pid)
			continue
		}
		if _, done := groups[id.pgid]; done {
			continue
		}
		groups[id.pgid] = struct{}{}
		_ = kill(-id.pgid)
	}
	return errs
}

// childPIDs lists the direct children of pid through pgrep -P. It is best
// effort: without pgrep, or when the probe times out or ctx ends, it returns
// nothing.
func childPIDs(ctx context.Context, pid int) []int {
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
	}
	return pids
}

// collectOwnedDescendants returns the identities of the descendants of root,
// found recursively through children (pgrep -P). The launcher runs the build
// and the server detached, in their own process groups, so a SIGKILL of the
// launcher group does not reach them; the test finds them through their
// parents instead. The caller verified root as a process of the fixture.
//
// The listing of the children and the identity lookup are two reads, so a pid
// that the listing returned can belong to another process when the lookup
// runs. A process enters the result only when its own parent pid, from the
// same read as its identity, is the pid of the process it was listed under:
// ownership is traced from the verified root down. A process whose lookup
// failed or whose parent is another process is left out, because it is not
// known to belong to the fixture, and so the teardown never signals it. It is
// best effort: when ctx ends, it returns what it found so far.
func collectOwnedDescendants(ctx context.Context, root int,
	children func(ctx context.Context, pid int) []int,
	lookup func(ctx context.Context, pid int) (procIdentity, int, bool, error)) []procIdentity {
	var ids []procIdentity
	var walk func(parent int)
	walk = func(parent int) {
		for _, child := range children(ctx, parent) {
			if ctx.Err() != nil {
				return
			}
			id, ppid, ok, err := lookup(ctx, child)
			if err != nil || !ok || ppid != parent {
				continue
			}
			ids = append(ids, id)
			walk(child)
		}
	}
	walk(root)
	return ids
}

// collectDescendants returns the identities of the current descendants of the
// launcher. It first verifies that the pid of the launcher still belongs to the
// launcher: after the launcher is reaped, the kernel can give its pid to an
// unrelated process, and the children of that process are not descendants of
// the fixture. Without a recorded launcher identity nothing is verified, so
// nothing is collected. It is best effort, see collectOwnedDescendants.
func (p *launcherProc) collectDescendants(ctx context.Context) []procIdentity {
	if p.launcher == (procIdentity{}) {
		return nil
	}
	cur, ok, err := lookupProcIdentity(ctx, p.launcher.pid)
	if err != nil || !ok || !p.launcher.sameIncarnation(cur) {
		return nil
	}
	return collectOwnedDescendants(ctx, p.launcher.pid, childPIDs, lookupProcState)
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
	if !ok || !id.sameIncarnation(cur) {
		return false, nil
	}
	return processAliveWith(ctx, probe, id.pid)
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
	errs := killVerified(recorded, lookup, func(target int) error { return syscall.Kill(target, syscall.SIGKILL) })
	for _, err := range errs {
		p.t.Logf("teardown skipped a process: %v", err)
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
		"LOGTO_TOKEN_ENDPOINT=https://issuer.example/oidc/token", "ACCOUNTS_API_ORIGIN=https://accounts.example", "ACCOUNTS_M2M_CLIENT_ID=ownsand", "ACCOUNTS_M2M_CLIENT_SECRET=fixture", "SANDRUN_CLIENT_ID=sandrun",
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

func TestLauncherForwardsSIGQUITToServerOnGeneratedDatabase(t *testing.T) { //nolint:paralleltest // Not parallel: checkLauncherSignal changes the process environment.
	checkLauncherSignal(t, syscall.SIGQUIT, 131)
}

func TestLauncherForwardsSIGTERMToServerOnGeneratedDatabase(t *testing.T) { //nolint:paralleltest // Not parallel: checkLauncherSignal changes the process environment.
	checkLauncherSignal(t, syscall.SIGTERM, 143)
}

func TestLauncherForwardsSIGINTToServerOnGeneratedDatabase(t *testing.T) { //nolint:paralleltest // Not parallel: checkLauncherSignal changes the process environment.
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
