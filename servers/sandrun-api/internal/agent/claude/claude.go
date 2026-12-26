// SPDX-License-Identifier: FSL-1.1-ALv2

// Package claude is the CLAUDE_CODE vendor of the AGENT_SESSION workload.
// For each CLAUDE_CODE integration, the lease holder runs
// `claude self-hosted-runner orchestrator` as a child process with the
// environment key in the orchestrator's environment only and a hooks
// directory whose spawn-runner hook is the sandrun-api binary in hook mode
// (hook.go). The hook sends each spawn request to this process over a Unix
// domain socket; SandRun stores the request with its encrypted single-use
// work order in one transaction and answers with the exit code of the
// spawn-runner contract. A runner gets only the work order and starts
// `claude self-hosted-runner --capacity 1` with it. The owning contract is
// the Claude Code section of docs/servers-sandrun-api-foundation.md, which
// records the command lines, the exit codes and the conflicts with the
// Claude Code documentation:
//
//   - https://code.claude.com/docs/en/self-hosted-environments-configuration#on-demand-runners
//   - https://code.claude.com/docs/en/self-hosted-environments-reference
package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/internal/backoff"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/integration"
	"github.com/delinoio/mono/servers/sandrun-api/internal/secrets"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// MinVersion is the oldest Claude Code that has the `self-hosted-runner`
// subcommand.
const MinVersion = "2.1.224"

// Orchestrator settings (recorded decisions; see the contract).
const (
	// DefaultExpectedSpawn is --expected-spawn-seconds: the server-side
	// lease of a spawn request, with which its work order expires. SandRun's
	// time from the spawn request to the runner registration includes the
	// queue wait, the sandbox creation and the claude installation.
	DefaultExpectedSpawn = 15 * time.Minute
	// HookTimeout is --hook-timeout. The hook only stores the request, so
	// it needs far less; HookTimeout + 5 s stays below the expected spawn
	// time, as the orchestrator requires.
	HookTimeout = 30 * time.Second
	// ShutdownDrain is --shutdown-drain-sec: on SIGTERM the orchestrator
	// stops polling and lets running hooks finish. The documentation asks
	// for at least --hook-timeout + 10 s.
	ShutdownDrain = 40 * time.Second
	// HookConcurrency is --hook-concurrency (the documented default).
	HookConcurrency = 4
	// IdleRelease is the runner's --release-idle-session-min in minutes:
	// the runner releases its session after 30 idle minutes and exits 0;
	// the session resumes with a new spawn request on its next message.
	IdleRelease = 30
	// retireMargin: the runner retires (--retire-at) this long before the
	// sandbox's max_ttl, so it releases its session before OwnSand deletes
	// the sandbox.
	retireMargin = 5 * time.Minute
)

// startupEndTimeout bounds a terminal update that can outlive the lease.
// The runner driver and orchestrator stop concurrently.
const startupEndTimeout = 2 * time.Second

// runnerBaseDir is the runner's --base-dir under the guest home. The
// default /workspace needs a writable root directory.
const runnerBaseDir = "/claude-runner"

const (
	hookAcceptBackoffMin = 5 * time.Millisecond
	hookAcceptBackoffMax = time.Second
)

// Process is a started child process.
type Process interface {
	Wait() error
	Signal(sig os.Signal) error
	Kill() error
}

// ProcessSpec describes the orchestrator process. Env is the whole
// environment of the process.
type ProcessSpec struct {
	Path   string
	Args   []string
	Env    []string
	Stdout io.Writer
	Stderr io.Writer
}

// Starter starts a process. Tests replace it with a fake orchestrator.
type Starter func(spec ProcessSpec) (Process, error)

// Options configures the vendor.
type Options struct {
	// ClaudePath is the claude binary; empty selects "claude" on PATH (the
	// container image has /usr/local/bin/claude).
	ClaudePath string
	// HookPath is the sandrun-api binary that the hooks directory links as
	// spawn-runner; empty selects os.Executable().
	HookPath string
	// RunDir is the parent of the per-orchestrator run directories (the
	// hooks directory and the socket); empty selects os.TempDir(). The
	// socket path must stay below 104 bytes.
	RunDir string
	// Start starts the orchestrator; nil starts a child process.
	Start Starter
	// ExpectedSpawn is --expected-spawn-seconds; zero selects
	// DefaultExpectedSpawn.
	ExpectedSpawn time.Duration
	// StopTimeout bounds the combined wait for the orchestrator and its
	// hooks after SIGTERM. Zero selects ShutdownDrain + 15 s (the documented
	// stop timeout).
	StopTimeout time.Duration
	// AfterStopTimeout schedules the shared shutdown deadline and returns a
	// function that stops the timer. Nil uses time.AfterFunc.
	AfterStopTimeout func(time.Duration, func()) func() bool
	// BeforeStart observes a watcher that finished its local setup (the run
	// directory and the hook socket) and has not started the orchestrator.
	// Tests use it to cancel the watch at this point.
	BeforeStart func(ctx context.Context, runDir string)
	// OnHookAccepted observes a validated peer before the watcher reads its request.
	OnHookAccepted func(net.Addr)
}

// Vendor is the Claude Code vendor.
type Vendor struct {
	hub  *agent.Hub
	opts Options
	log  *slog.Logger
	// restartLog logs the records on the restart path without blocking it.
	restartLog detachedLog
}

var (
	_ agent.Vendor    = (*Vendor)(nil)
	_ agent.Restarter = (*Vendor)(nil)
)

// Register adds the Claude Code vendor to the Hub.
func Register(hub *agent.Hub, opts Options) *Vendor {
	if opts.ClaudePath == "" {
		opts.ClaudePath = "claude"
	}
	if opts.RunDir == "" {
		opts.RunDir = os.TempDir()
	}
	if opts.ExpectedSpawn == 0 {
		opts.ExpectedSpawn = DefaultExpectedSpawn
	}
	if opts.StopTimeout == 0 {
		opts.StopTimeout = ShutdownDrain + 15*time.Second
	}
	if opts.AfterStopTimeout == nil {
		opts.AfterStopTimeout = func(timeout time.Duration, expire func()) func() bool {
			return time.AfterFunc(timeout, expire).Stop
		}
	}
	if opts.Start == nil {
		opts.Start = ExecStart
	}
	v := &Vendor{hub: hub, opts: opts, log: hub.Service().Logger}
	v.restartLog.report = v.log
	hub.AddVendor(v)
	return v
}

func (*Vendor) Vendor() sandrunv1.AgentVendor { return sandrunv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE }
func (*Vendor) Source() work.Source           { return work.SourceClaudeCode }

// OrchestratorArgs returns the orchestrator's arguments. The health
// listener is off (--health-port 0): several orchestrators share the
// container, and the default port 8080 is the port of sandrun-api.
func (v *Vendor) OrchestratorArgs(hooksDir string) []string {
	return []string{"self-hosted-runner", "orchestrator",
		"--hooks-dir", hooksDir,
		"--health-port", "0",
		"--hook-timeout", strconv.Itoa(int(HookTimeout / time.Second)),
		"--hook-concurrency", strconv.Itoa(HookConcurrency),
		"--expected-spawn-seconds", strconv.Itoa(int(v.opts.ExpectedSpawn / time.Second)),
		"--shutdown-drain-sec", strconv.Itoa(int(ShutdownDrain / time.Second)),
	}
}

// passEnv are the variables of sandrun-api's environment that the
// orchestrator gets. sandrun-api's own secrets (DATABASE_URL,
// SANDRUN_SECRET_KEYS, the GitHub App key) never reach it.
var passEnv = []string{"PATH", "HOME", "TMPDIR", "LANG", "TZ", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "https_proxy", "http_proxy", "no_proxy", "SSL_CERT_FILE", "SSL_CERT_DIR"}

// orchestratorEnv returns the orchestrator's environment: the passed
// variables, the environment key (SELF_HOSTED_RUNNER_ENVIRONMENT_SECRET
// carries the value), the hook socket and DISABLE_AUTOUPDATER, because the
// image pins the claude version.
func orchestratorEnv(key, socket string) []string {
	var env []string
	for _, k := range passEnv {
		if val, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+val)
		}
	}
	return append(env, "SELF_HOSTED_RUNNER_ENVIRONMENT_SECRET="+key, SocketEnv+"="+socket, "DISABLE_AUTOUPDATER=1")
}

// Watch runs the orchestrators of one integration. It returns only after the
// hooks of every orchestrator ended.
func (v *Vendor) Watch(ctx context.Context, w *agent.Watch) {
	var hookServers sync.WaitGroup
	defer hookServers.Wait()
	w.Run(ctx, func() error { return v.watchSession(ctx, w, &hookServers) })
}

// watchSession runs one orchestrator of the integration until ctx ends (it then
// stops the orchestrator with SIGTERM, waits for its drain and returns
// ctx.Err()) or until the orchestrator exits (an error: the Hub restarts
// it with backoff and calls Restarted). The hook server is counted in hookServers;
// after an exit of the orchestrator, watchSession returns while accepted hooks
// can still run.
func (v *Vendor) watchSession(ctx context.Context, w *agent.Watch, hookServers *sync.WaitGroup) error {
	key, err := w.Credential(ctx, sandrunv1.AgentCredential_AGENT_CREDENTIAL_ENVIRONMENT_KEY)
	if err != nil {
		return fmt.Errorf("read the environment key: %w", err)
	}
	hookPath := v.opts.HookPath
	if hookPath == "" {
		if hookPath, err = os.Executable(); err != nil {
			return fmt.Errorf("find the sandrun-api binary for the hook: %w", err)
		}
	}
	dir, err := os.MkdirTemp(v.opts.RunDir, "tc")
	if err != nil {
		return fmt.Errorf("create the orchestrator directory: %w", err)
	}
	defer os.RemoveAll(dir)
	hooks := filepath.Join(dir, "hooks")
	if err := os.Mkdir(hooks, 0o700); err != nil {
		return fmt.Errorf("create the hooks directory: %w", err)
	}
	if err := os.Symlink(hookPath, filepath.Join(hooks, HookName)); err != nil {
		return fmt.Errorf("create the spawn-runner hook: %w", err)
	}
	socket := filepath.Join(dir, socketName)
	if len(socket) >= 104 {
		return fmt.Errorf("the hook socket path %q is too long; set a shorter TMPDIR", socket)
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return fmt.Errorf("listen on the hook socket: %w", err)
	}
	if err := os.Chmod(socket, 0o600); err != nil {
		_ = ln.Close()
		return fmt.Errorf("restrict the hook socket: %w", err)
	}
	// Closing the listener stops new connections. Accepted hooks can still
	// finish until the shared shutdown deadline.
	drainCtx := context.WithoutCancel(ctx)
	serveCtx, stopServing := context.WithCancel(drainCtx)
	hooksCtx, cancelHooks := context.WithCancel(drainCtx)
	var stopTimer func() bool
	served := make(chan struct{})
	hookServers.Add(1)
	go func() {
		defer hookServers.Done()
		defer close(served)
		defer cancelHooks()
		v.serve(serveCtx, hooksCtx, w, ln)
	}()
	restarting := false
	defer func() {
		stopServing()
		_ = ln.Close()
		// A restart does not wait for the accepted hooks: a hook writes
		// records synchronously and can wait for a blocked log sink. Each
		// hook keeps its own deadline, and Watch waits for all of them.
		if restarting {
			return
		}
		<-served
		if stopTimer != nil {
			stopTimer()
		}
	}()

	if v.opts.BeforeStart != nil {
		v.opts.BeforeStart(ctx, dir)
	}
	// The local setup takes time and does not observe ctx. A watch that
	// ended meanwhile must not launch an orchestrator only to drain it. The
	// deferred cleanups close the listener and remove the run directory.
	if err := ctx.Err(); err != nil {
		w.Logger.InfoContext(context.WithoutCancel(ctx), "claude_orchestrator_start_canceled")
		return err
	}
	out := newLogWriter(ctx, w.Logger)
	p, err := v.opts.Start(ProcessSpec{Path: v.opts.ClaudePath, Args: v.OrchestratorArgs(hooks), Env: orchestratorEnv(key, socket), Stdout: out, Stderr: out})
	if err != nil {
		out.flush()
		return fmt.Errorf("start the orchestrator: %w", err)
	}
	// The select below observes the exit, so this record must not wait.
	v.restartLog.logger(w.Logger).InfoContext(ctx, "claude_orchestrator_started", slog.Int("expected_spawn_seconds", int(v.opts.ExpectedSpawn/time.Second)))
	exited := make(chan error, 1)
	go func() {
		err := p.Wait()
		// Neither Wait nor flush depends on the log sink: the output writer
		// only queues lines (see logWriter), so a stalled sink cannot
		// postpone the exit notification and the restart.
		out.flush()
		exited <- err
	}()
	processExited := false
	select {
	case err := <-exited:
		processExited = true
		if ctx.Err() == nil {
			if err == nil {
				err = errors.New("exit code 0")
			}
			restarting = true
			return fmt.Errorf("the orchestrator exited: %w", err)
		}
	case <-ctx.Done():
	}
	// Start the shared deadline before sending SIGTERM. Keep it active
	// through listener cleanup even if the process exits early.
	stopTimer = v.opts.AfterStopTimeout(v.opts.StopTimeout, cancelHooks)
	if !processExited {
		_ = p.Signal(syscall.SIGTERM)
		select {
		case <-exited:
		case <-hooksCtx.Done():
			_ = p.Kill()
			// Wait still reaps the process. Its output pipes may outlive
			// the process, so the watcher cannot wait past the deadline.
		}
	}
	w.Logger.InfoContext(context.WithoutCancel(ctx), "claude_orchestrator_stopped")
	return ctx.Err()
}

// Restarted counts a restart of a crashed orchestrator. The watcher starts its
// backoff after this call, so the record must not wait for the log sink.
func (v *Vendor) Restarted(ctx context.Context, log *slog.Logger, backoff time.Duration, err error) {
	v.hub.Engine().Metrics().ClaudeOrchestratorRestart()
	v.restartLog.logger(log).WarnContext(ctx, "claude_orchestrator_restart", slog.Duration("backoff", backoff), slog.Any("error", err))
}

type hookListener interface {
	AcceptUnix() (*net.UnixConn, error)
}

// serve answers hook connections until the listener closes. A hook that
// connects while the orchestrator drains is still served, with a context
// that outlives the watch until the shutdown deadline.
func (v *Vendor) serve(ctx, hooksCtx context.Context, w *agent.Watch, ln hookListener) {
	var wg sync.WaitGroup
	defer wg.Wait()
	b := backoff.Backoff{Min: hookAcceptBackoffMin, Max: hookAcceptBackoffMax}
	for ctx.Err() == nil {
		conn, err := ln.AcceptUnix()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
				return
			}
			delay := b.Next()
			w.Logger.ErrorContext(ctx, "claude_hook_accept_failed", slog.Any("error", err), slog.Duration("retry_in", delay))
			if backoff.Sleep(ctx, delay) != nil {
				return
			}
			continue
		}
		b.Reset()
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer conn.Close()
			hctx, cancel := context.WithTimeout(hooksCtx, hookDeadline)
			defer cancel()
			// Context cancellation stops database work. Close the socket
			// as well so blocked reads and writes stop at the same deadline.
			stopClose := context.AfterFunc(hooksCtx, func() { _ = conn.Close() })
			defer stopClose()
			deadline, _ := hctx.Deadline()
			_ = conn.SetDeadline(deadline)
			if err := checkPeer(conn); err != nil {
				w.Logger.WarnContext(hctx, "claude_hook_rejected", slog.Any("error", err))
				return
			}
			if v.opts.OnHookAccepted != nil {
				v.opts.OnHookAccepted(conn.RemoteAddr())
			}
			line, err := bufio.NewReaderSize(io.LimitReader(conn, maxHookMessage), 4096).ReadBytes('\n')
			var req hookRequest
			if err == nil {
				err = json.Unmarshal(line, &req)
			}
			reply := hookReply{Result: HookRetry, Message: "sandrun-api could not read the spawn request"}
			if err == nil {
				reply = v.spawn(hctx, w, &req)
			}
			b, _ := json.Marshal(reply)
			_, _ = conn.Write(append(b, '\n'))
		}()
	}
}

var (
	orderIDPattern = regexp.MustCompile(`^[\x21-\x7e]{1,256}$`)
	reasonPattern  = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)
)

// clean keeps a vendor value for the log when it matches the pattern.
func clean(p *regexp.Regexp, s string) string {
	if p.MatchString(s) {
		return s
	}
	if s == "" {
		return ""
	}
	return "invalid"
}

// spawn stores one spawn request: the request and its claim row (vendor
// request ID = the order ID, scope = the session ID) and the encrypted
// work order, in one transaction. A repeated order ID creates nothing.
func (v *Vendor) spawn(ctx context.Context, w *agent.Watch, req *hookRequest) hookReply {
	attrs := []slog.Attr{slog.String("order_id", clean(orderIDPattern, req.OrderID)), slog.String("session_id", clean(orderIDPattern, req.SessionID)),
		slog.String("spawn_reason", clean(reasonPattern, req.SpawnReason)), slog.String("attempt", clean(reasonPattern, req.Attempt))}
	reply := func(r HookResult, requestID, msg string) hookReply {
		level := slog.LevelInfo
		if r == HookRetry || r == HookReject {
			level = slog.LevelWarn
		}
		w.Logger.LogAttrs(ctx, level, "claude_spawn_request", append(attrs, slog.String("result", string(r)), slog.String("request_id", requestID))...)
		return hookReply{Result: r, Message: msg}
	}
	if message := req.identityRejection(); message != "" {
		return reply(HookReject, "", message)
	}
	if req.WorkOrder == "" || len(req.WorkOrder) > maxWorkOrderBytes {
		return reply(HookRetry, "", "the spawn request has no usable work order")
	}
	svc := v.hub.Service()
	// The work order expires with the lease of the spawn request, which the
	// orchestrator started before it ran the hook. The lease starts at the
	// start of the hook at the latest, so the queue time is that start: the
	// time that the request already spent in the hook and in admission
	// (the transaction below can wait for the admission lock) does not
	// extend the work order. This is the first read of the clock after
	// the hook message arrived.
	queueTime := v.leaseStart(req, svc.NowUTC())
	attrs = append(attrs, slog.Int64("hook_elapsed_ms", min(max(req.HookElapsedMillis, 0), v.opts.ExpectedSpawn.Milliseconds())))
	var r *work.Request
	var created bool
	err := svc.DB.InTx(ctx, func(tx pgx.Tx) error {
		var err error
		r, created, err = v.hub.CreateDirectTx(ctx, tx, v, w.In, agent.DirectDemand{
			VendorRequestID: req.OrderID, Scope: req.SessionID, Marker: clean(reasonPattern, req.SpawnReason),
			RequiredLinkID: w.OwnSandLinkID,
			// The work order expires with the spawn request's lease, so
			// the request cannot wait longer in the queue. A lease that
			// already ended ends the request with EXPIRED and MAX_QUEUE_WAIT.
			QueueTime:    queueTime,
			MaxQueueWait: v.opts.ExpectedSpawn,
			Store: func(ctx context.Context, tx pgx.Tx, r *work.Request) error {
				sealed, err := svc.Secrets.Seal([]byte(req.WorkOrder), workOrderAD(r.ID))
				if err != nil {
					return err
				}
				_, err = tx.Exec(ctx, "UPDATE requests SET work_order_key_id = $2, work_order_ciphertext = $3 WHERE request_id = $1", r.ID, sealed.KeyID, sealed.Ciphertext)
				return err
			},
		})
		return err
	})
	switch {
	case errors.Is(err, agent.ErrNoProfile):
		return reply(HookRetry, "", "no SandRun runner profile serves this Claude Code integration yet")
	case errors.Is(err, agent.ErrNoActiveLink):
		return reply(HookRetry, "", "the OwnSand link for this Claude Code orchestrator is no longer active")
	case err != nil:
		w.Logger.WarnContext(ctx, "claude_spawn_store_failed", slog.Any("error", err))
		return reply(HookRetry, "", "SandRun could not store the spawn request")
	case !created:
		return reply(HookDuplicate, r.ID, "SandRun already has this spawn request")
	}
	svc.WorkChanged(w.In.OrganizationID)
	return reply(HookStored, r.ID, "SandRun queued the spawn request")
}

// leaseStart returns the start of the lease of a spawn request: when the hook
// started, as far as the hook reported it (at most ExpectedSpawn before
// arrived, the time that sandrun-api read the request, and not after it), or
// arrived.
func (v *Vendor) leaseStart(req *hookRequest, arrived time.Time) time.Time {
	millis := min(max(req.HookElapsedMillis, 0), v.opts.ExpectedSpawn.Milliseconds())
	return arrived.Add(-time.Duration(millis) * time.Millisecond)
}

// workOrderAD binds a stored work order to its request.
func workOrderAD(requestID string) []byte {
	return secrets.AssociatedData("claude_work_order", requestID)
}

// CheckStarted (recorded decision): Anthropic documents no API through
// which the orchestrator sees that a runner registered, and the work order
// binds the runner to its one session, so the runner program that started
// with the work order has taken its session: every claim counts.
func (v *Vendor) CheckStarted(_ context.Context, _ integration.Integration, claims []*agent.Claim, onStarted func(string)) error {
	for _, c := range claims {
		onStarted(c.RequestID)
	}
	return nil
}

// Release: Claude Code has no claim to give back. A spawn request that SandRun
// does not serve expires with its lease, and Anthropic sends a new spawn
// request with a new order ID.
func (v *Vendor) Release(context.Context, integration.Integration, *agent.Claim, *work.Request) (bool, error) {
	return true, nil
}

// Exit codes of InstallScript.
var installCodes = map[int64]string{
	10: "the guest has no curl, which the Claude Code installer needs",
	11: "the guest has no bash, which the Claude Code installer needs",
	12: "the Claude Code installer failed",
	13: "claude " + MinVersion + " or later is missing after the installation",
	14: "Claude Code runners need git on PATH in the guest image",
	15: "Claude Code runners support Linux and macOS guests only",
}

// InstallScript returns the guest script of Prepare: the git check, then
// the official installer when `claude` is missing or older than
// MinVersion. The installer installs the latest version (the contract
// does not pin claude in guests). The script runs the documented
// `curl -fsSL https://claude.ai/install.sh | bash` in two steps, download
// then run, because a POSIX shell pipeline reports only the exit status of
// bash, which hides a failed download.
func InstallScript(guest sandrunv1.GuestOs) string {
	if agent.IsWindows(guest) {
		return "exit 15\n"
	}
	return agent.ScriptPrelude(guest) + `command -v git >/dev/null 2>&1 || exit 14
ok() {
  out=$(claude --version 2>/dev/null) || return 1
  v=$(printf '%s\n' "$out" | sed -n 's/^\([0-9][0-9]*\.[0-9][0-9]*\.[0-9][0-9]*\).*/\1/p' | head -n 1)
  [ -n "$v" ] || return 1
  low=$(printf '%s\n%s\n' "$v" ` + MinVersion + ` | sort -t . -k 1,1n -k 2,2n -k 3,3n | head -n 1)
  [ "$low" = ` + MinVersion + ` ]
}
if ok; then exit 0; fi
command -v curl >/dev/null 2>&1 || exit 10
command -v bash >/dev/null 2>&1 || exit 11
tmp=$(mktemp) || exit 12
curl -fsSL https://claude.ai/install.sh -o "$tmp" || { rm -f "$tmp"; exit 12; }
bash "$tmp" || { rm -f "$tmp"; exit 12; }
rm -f "$tmp"
ok || exit 13
`
}

// Prepare checks git and installs claude when it is missing or too old.
func (v *Vendor) Prepare(ctx context.Context, g *work.Guest, _ integration.Integration) error {
	if req := g.Request; req != nil && req.Source == v.Source() && !v.hub.Service().NowUTC().Before(v.workOrderDeadline(req)) {
		return work.ErrPreparationExpired
	}
	return agent.RunStep(ctx, g, "install Claude Code", InstallScript(g.Runner.GuestOS), agent.InstallTimeout, installCodes)
}

func (v *Vendor) workOrderDeadline(req *work.Request) time.Time {
	return req.QueueTime.Add(v.opts.ExpectedSpawn)
}

// errWorkOrderUsed reports a request whose work order a runner received
// before.
var errWorkOrderUsed = errors.New("the work order of the request was handed to a runner before")

// Start hands the work order to the runner and starts it. The work order
// is single-use, and the Claude Code contract allows at most one workload
// per order ID, so SandRun gives it to at most one runner program:
//
//  1. A request whose work order expired (its queue time plus the expected
//     spawn time passed) ends with EXPIRED and MAX_QUEUE_WAIT; Anthropic
//     sends a new spawn request.
//  2. The work order is written to the runner's credential file. A failure
//     until here keeps the stored work order, and the engine returns the
//     request to the queue.
//  3. The stored work order is deleted. At the deadline, the request expires.
//     Before the deadline, the runner program starts under the exec ID that
//     the engine reserved before Start. A launch failure ends the request
//     with FAILED and RUNNER_START_FAILED. A start whose outcome is uncertain
//     (OwnSand admitted the exec without a guest start time, or the data path
//     failed) ends nothing: the engine follows the same exec and never sends
//     the program, or the consumed work order, again.
func (v *Vendor) Start(ctx context.Context, g *work.Guest, in integration.Integration, c *agent.Claim) (work.StartResult, error) {
	if g.ProgramExecID == "" {
		return work.StartResult{}, errors.New("the Claude Code program exec ID must be reserved before start")
	}
	svc := v.hub.Service()
	req := g.Request
	end := func(state sandrunv1.RequestState, reason sandrunv1.RequestEndReason, err error) (work.StartResult, error) {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), startupEndTimeout)
		defer cancel()
		if _, eerr := v.hub.Engine().EndAgentRequestForClaimPoller(cleanupCtx, req.OrganizationID, req.ID, work.RequestEnd{State: state, Reason: reason}); eerr != nil {
			v.log.WarnContext(ctx, "request_update_failed", slog.String("request_id", req.ID), slog.Any("error", eerr))
		}
		return work.StartResult{}, err
	}
	deadline := v.workOrderDeadline(req)
	expire := func() (work.StartResult, error) {
		return end(sandrunv1.RequestState_REQUEST_STATE_EXPIRED, sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT,
			errors.New("the work order expired before the runner could start"))
	}
	if !svc.NowUTC().Before(deadline) {
		return expire()
	}
	var sealed secrets.Sealed
	var keyID *string
	err := svc.DB.Pool.QueryRow(ctx, "SELECT work_order_key_id, work_order_ciphertext FROM requests WHERE request_id = $1", req.ID).Scan(&keyID, &sealed.Ciphertext)
	if err != nil {
		return work.StartResult{}, fmt.Errorf("read the work order: %w", err)
	}
	if keyID == nil || len(sealed.Ciphertext) == 0 {
		return end(sandrunv1.RequestState_REQUEST_STATE_FAILED, sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED, errWorkOrderUsed)
	}
	sealed.KeyID = *keyID
	plain, err := svc.Secrets.Open(sealed, workOrderAD(req.ID))
	if err != nil {
		return work.StartResult{}, fmt.Errorf("decrypt the work order: %w", err)
	}
	dir, err := agent.WriteCredential(ctx, g, string(plain))
	if err != nil {
		return work.StartResult{}, err
	}
	tag, err := svc.DB.Pool.Exec(ctx, `UPDATE requests SET work_order_key_id = NULL, work_order_ciphertext = NULL
		WHERE request_id = $1 AND work_order_ciphertext IS NOT NULL`, req.ID)
	if err != nil {
		return work.StartResult{}, fmt.Errorf("delete the stored work order: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return end(sandrunv1.RequestState_REQUEST_STATE_FAILED, sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED, errWorkOrderUsed)
	}
	now := svc.NowUTC()
	if !now.Before(deadline) {
		return expire()
	}
	res, err := agent.StartProgram(ctx, g, Program(dir, g, now))
	if err != nil && (ctx.Err() != nil || work.StartUncertain(err)) {
		// The exec may still start, so the request stays STARTING. The engine
		// keeps the reserved exec ID pending and follows that exec, which is
		// the only holder of the consumed work order.
		return work.StartResult{}, err
	}
	if err != nil {
		return end(sandrunv1.RequestState_REQUEST_STATE_FAILED, sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED, err)
	}
	v.log.InfoContext(ctx, "claude_runner_started", slog.String("organization_id", req.OrganizationID), slog.String("request_id", req.ID),
		slog.String("runner_id", g.Runner.ID), slog.String("order_id", clean(orderIDPattern, c.VendorRequestID)))
	return res, nil
}

// Program returns the runner program: one session (--capacity 1) with the
// work order in SELF_HOSTED_RUNNER_ENVIRONMENT_SECRET, the base directory
// in the guest home, no health listener, an idle release after IdleRelease
// minutes (the runner then exits 0), and retirement retireMargin before the
// deadline from the stored sandbox TTL when that retirement is still possible.
func Program(dir string, g *work.Guest, now time.Time) agent.Program {
	args := []string{"claude", "self-hosted-runner", "--capacity", "1", "--base-dir", agent.HomeArg + runnerBaseDir, "--health-port", "0",
		"--release-idle-session-min", strconv.Itoa(IdleRelease)}
	if g.SandboxMaxTTL > 0 {
		if retire := g.Runner.CreateTime.Add(g.SandboxMaxTTL - retireMargin); retire.After(now.Add(time.Minute)) {
			args = append(args, "--retire-at", strconv.FormatInt(retire.Unix(), 10))
		}
	}
	return agent.Program{Dir: dir, CredentialEnv: "SELF_HOSTED_RUNNER_ENVIRONMENT_SECRET", Args: args}
}

// ExecStart starts the orchestrator as a child process (the default
// Starter).
func ExecStart(spec ProcessSpec) (Process, error) {
	cmd := exec.Command(spec.Path, spec.Args...)
	cmd.Env = spec.Env
	cmd.Stdout, cmd.Stderr = spec.Stdout, spec.Stderr
	// A descendant can hold the output pipes open after the orchestrator
	// exits. Bound this wait separately from the SIGTERM grace period.
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &execProcess{cmd: cmd}, nil
}

type execProcess struct{ cmd *exec.Cmd }

func (p *execProcess) Wait() error                { return p.cmd.Wait() }
func (p *execProcess) Signal(sig os.Signal) error { return p.cmd.Process.Signal(sig) }
func (p *execProcess) Kill() error                { return p.cmd.Process.Kill() }

// logWriter masks complete lines before logging them as
// claude_orchestrator_output. It discards oversized lines because a fragment
// might omit the text that a mask needs to recognize a value.
//
// The log sink is outside SandRun's control and can block (a synchronous
// stdout handler on a full pipe). Write and flush must never wait for it:
// os/exec's Wait does not return while its copy goroutine is blocked in Write,
// and the watcher publishes the orchestrator exit only after Wait and flush,
// so a blocked sink would postpone the restart indefinitely. Write therefore
// only masks lines and puts them into a bounded queue, and one goroutine per
// logWriter (drain) logs them. A full queue drops the newest line and counts
// it; the drain goroutine reports the count as
// claude_orchestrator_output_dropped once the sink accepts logs again. A sink
// that never recovers keeps that goroutine, and at most logQueueLines
// masked lines, until the process ends; the watcher itself is not affected.
type logWriter struct {
	log *slog.Logger
	ctx context.Context
	// lines is the bounded queue between Write and drain; flush closes it.
	lines chan string
	// done is closed when drain returns. A nil done means that the owner
	// calls drain itself.
	done    chan struct{}
	dropped atomic.Int64

	mu        sync.Mutex
	buf       [maxLogLine]byte
	pending   int
	oversized bool
	closed    bool
}

const (
	maxLogLine          = 2048
	oversizedDiagnostic = "<oversized diagnostic omitted>"
	// logQueueLines bounds the masked lines that wait for a slow sink.
	logQueueLines = 256
)

var (
	emailPattern = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
	jwtPattern   = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]*`)
)

// newLogWriter returns a logWriter whose drain goroutine runs until flush
// closes the queue and the queue is empty.
func newLogWriter(ctx context.Context, log *slog.Logger) *logWriter {
	l := &logWriter{log: log, ctx: ctx, lines: make(chan string, logQueueLines), done: make(chan struct{})}
	go l.drain()
	return l
}

// Write never blocks on the log sink. Output after flush is discarded.
func (l *logWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for remaining := p; len(remaining) > 0; {
		line, rest, complete := bytes.Cut(remaining, []byte{'\n'})
		if !l.oversized {
			if len(line) > len(l.buf)-l.pending {
				l.pending = 0
				l.oversized = true
			} else {
				l.pending += copy(l.buf[l.pending:], line)
			}
		}
		if complete {
			l.emitLine()
		}
		remaining = rest
	}
	return len(p), nil
}

// flush queues the incomplete last line and closes the queue. It does not
// wait for the sink and may be called more than once.
func (l *logWriter) flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.emitLine()
	if !l.closed {
		l.closed = true
		close(l.lines)
	}
}

// emitLine masks the buffered line and queues it without blocking. The caller
// holds l.mu.
func (l *logWriter) emitLine() {
	if l.pending == 0 && !l.oversized {
		return
	}
	s := oversizedDiagnostic
	if !l.oversized {
		s = strings.TrimRight(string(l.buf[:l.pending]), "\r")
		s = jwtPattern.ReplaceAllString(emailPattern.ReplaceAllString(s, "<email>"), "<token>")
		if len(s) > maxLogLine {
			s = oversizedDiagnostic
		}
	}
	l.pending = 0
	l.oversized = false
	if strings.TrimSpace(s) == "" || l.closed {
		return
	}
	select {
	case l.lines <- s:
	default:
		l.dropped.Add(1)
	}
}

// drain logs the queued lines in order until flush closes the queue.
func (l *logWriter) drain() {
	if l.done != nil {
		defer close(l.done)
	}
	ctx := context.WithoutCancel(l.ctx)
	for s := range l.lines {
		l.log.InfoContext(ctx, "claude_orchestrator_output", slog.String("line", s))
		l.reportDropped(ctx)
	}
	l.reportDropped(ctx)
}

func (l *logWriter) reportDropped(ctx context.Context) {
	if n := l.dropped.Swap(0); n > 0 {
		l.log.WarnContext(ctx, "claude_orchestrator_output_dropped", slog.Int64("lines", n))
	}
}
