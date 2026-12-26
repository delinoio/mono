// SPDX-License-Identifier: FSL-1.1-ALv2

// Package processrt is the process test runtime. It runs the real guest
// helper binary as a host process for each sandbox, so end-to-end tests can
// run the agent without a hypervisor.
//
// It gives NO isolation: sandbox commands run on the host as the agent's
// user. The agent contract requires a VM for every sandbox; this runtime is
// an explicit test-only exception that an operator must select with
// OWNSAND_AGENT_RUNTIME=process, and it reports a failing
// `process-test-runtime` hypervisor check so that it is visible on the
// device.
package processrt

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/internal/fsutil"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Directory names inside a sandbox directory and a snapshot directory.
const (
	rootDir  = "root"
	diskDir  = "disk"
	stateDir = "guest-state"
)

// ReadyTimeout bounds the wait for the guest helper to answer.
const ReadyTimeout = 30 * time.Second

// stopTimeout bounds the wait for a killed helper to be reaped.
const stopTimeout = 10 * time.Second

// The helper and the worker groups each have a stop confirmation budget.
// stopPoll is the interval between process state observations.
const (
	helperStopTimeout = 5 * time.Second
	stopPoll          = 10 * time.Millisecond
	workerStopTimeout = 5 * time.Second
	// rollbackStopTimeout bounds the confirmation that a Resume rollback
	// stopped the helper and the worker groups. It covers both stop budgets.
	rollbackStopTimeout = helperStopTimeout + workerStopTimeout
	// groupListTimeout bounds the process listing that verifies the worker
	// groups before a signal.
	groupListTimeout = 5 * time.Second
)

// errHelperExited reports that the runtime has ended signaling for an exited
// helper. The operating system can reuse the process ID after reaping.
var errHelperExited = errors.New("processrt: guest helper has exited")

// Runtime is the process test runtime.
type Runtime struct {
	guestBinary string
	// vmsDir holds the sandbox directories (<state>/vms), or "" when the
	// runtime does not know it. Delete uses it to remove the files of a
	// sandbox that the runtime does not track, for example one that an
	// earlier agent process created.
	vmsDir string
	logger *slog.Logger
	mu     sync.Mutex
	vms    map[string]*vm
	// listProcesses is a test seam: it is nil in production. Create copies
	// it to every sandbox it starts, so that a test replaces the process
	// listing (/proc on Linux, ps on macOS) of a sandbox before Create
	// returns the sandbox, and can count the calls that Create's own cleanup
	// makes.
	listProcesses func(context.Context) ([]process, error)
	// launchHelper is a test seam: it is nil in production, which starts the
	// helper with startHelper. A test replaces it to supply the completion
	// results of a supervisor, such as a reaped supervisor whose helper exit
	// is not confirmed.
	launchHelper func(context.Context, *exec.Cmd, *slog.Logger) (helperProcess, helperEnd, error)
	// recordSocketDir is a test seam: it is nil in production, which records
	// the socket directory with recordSocketDir. A test replaces it to make the
	// record write of Create fail.
	recordSocketDir func(dir, socketDir string) error
	hooks           MemoryStateHooks
}

// MemoryStateHooks let tests fail a memory-state pause or restore. A nil hook
// succeeds.
type MemoryStateHooks struct {
	// Save runs while the processes of the sandbox are frozen, before its
	// state is written.
	Save func(sandboxID string) error
	// Restore runs after the saved state was invalidated, where a real runtime
	// starts the guest.
	Restore func(sandboxID string) error
}

// Options configures a process runtime.
type Options struct {
	// GuestBinary is the guest helper binary; see New.
	GuestBinary string
	// VMsDir holds the sandbox directories (<state>/vms). When it is set,
	// Delete removes the directory of a sandbox that the runtime does not
	// track, so the files of a sandbox that an earlier agent process left
	// behind are removed. An empty VMsDir keeps Delete a no-op for an
	// untracked sandbox.
	VMsDir string
	Logger *slog.Logger
	// MemoryStateHooks are test hooks of the memory-state pause.
	MemoryStateHooks MemoryStateHooks
}

var _ vmruntime.Runtime = (*Runtime)(nil)

// New returns a process runtime that runs guestBinary. An empty
// guestBinary means `ownsand-guest` next to the agent executable, then on
// PATH. A relative guestBinary resolves against the working directory of the
// agent at this call; the runtime stores the absolute path because Create
// starts the helper with the sandbox root as its working directory.
//
// A runtime that New returns does not know the sandbox directories, so its
// Delete cannot remove the files of an untracked sandbox; use NewWithOptions
// with VMsDir for that.
func New(guestBinary string, logger *slog.Logger) (*Runtime, error) {
	return NewWithOptions(Options{GuestBinary: guestBinary, Logger: logger})
}

// NewWithOptions returns a process runtime that opts configure; see New for
// the guest binary rules.
func NewWithOptions(opts Options) (*Runtime, error) {
	guestBinary, logger := opts.GuestBinary, opts.Logger
	if !supported {
		return nil, fmt.Errorf("%w: the process test runtime needs a Linux or macOS host", vmruntime.ErrUnsupported)
	}
	if guestBinary == "" {
		guestBinary = findGuestBinary()
	}
	if guestBinary == "" {
		return nil, errors.New("processrt: guest helper binary not found; set " + config.EnvGuestBinary)
	}
	if !filepath.IsAbs(guestBinary) {
		wd, err := os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("processrt: resolve guest helper binary %s: %w", guestBinary, err)
		}
		// Keep path components intact so the filesystem follows symlinks
		// before it interprets "..".
		separator := string(filepath.Separator)
		guestBinary = strings.TrimSuffix(wd, separator) + separator + guestBinary
	}
	if st, err := os.Stat(guestBinary); err != nil || st.IsDir() {
		return nil, fmt.Errorf("processrt: guest helper binary %s is not a file", guestBinary)
	}
	logger.Warn("process test runtime selected: sandboxes run as host processes without isolation")
	vmsDir := opts.VMsDir
	if vmsDir != "" {
		absVMs, err := filepath.Abs(vmsDir)
		if err != nil {
			return nil, fmt.Errorf("processrt: resolve sandbox directories %s: %w", vmsDir, err)
		}
		vmsDir = absVMs
	}
	return &Runtime{guestBinary: guestBinary, vmsDir: vmsDir, logger: logger, vms: map[string]*vm{}, hooks: opts.MemoryStateHooks}, nil
}

func findGuestBinary() string {
	exe, err := os.Executable()
	if err != nil {
		exe = ""
	}
	return findGuestBinaryFrom(exe)
}

// findGuestBinaryFrom looks for the guest helper next to exe and then on PATH.
// The sibling wins only when it is a regular file with an execute bit, so a
// non-executable sibling does not hide a usable helper on PATH.
// exec.LookPath applies the same execute-bit rule to PATH candidates. An empty
// exe skips the sibling lookup.
func findGuestBinaryFrom(exe string) string {
	if exe != "" {
		candidate := filepath.Join(filepath.Dir(exe), "ownsand-guest")
		if st, err := os.Stat(candidate); err == nil && st.Mode().IsRegular() && st.Mode().Perm()&0o111 != 0 {
			return candidate
		}
	}
	if p, err := exec.LookPath("ownsand-guest"); err == nil {
		return p
	}
	return ""
}

// HostGuest returns the guest OS and the base image of the sandboxes that
// the runtime runs on this host: the host OS and its base image, because the
// guest helper runs as a host process. They are the only guest OS and base
// image that Capabilities reports, and Create rejects other guest OSes.
func HostGuest() (ownsandv1.GuestOs, ownsandv1.BaseImage) { return hostGuestOS, hostBaseImage }

// MacOSHardwareModelSupported reports true for every model. The runtime boots
// no VM, so a macOS snapshot runs on a macOS host whatever hardware model it
// records. The agent asks only for macOS guests, which this runtime runs only
// on a macOS host.
func (r *Runtime) MacOSHardwareModelSupported([]byte) bool { return true }

// Kind returns RuntimeKindProcess.
func (r *Runtime) Kind() config.RuntimeKind { return config.RuntimeKindProcess }

// Capabilities reports the host OS as the only guest OS and its base image.
func (r *Runtime) Capabilities(context.Context) vmruntime.Capabilities {
	return vmruntime.Capabilities{
		GuestOSes:  []ownsandv1.GuestOs{hostGuestOS},
		BaseImages: []ownsandv1.BaseImage{hostBaseImage},
		Checks: []*ownsandv1.HypervisorCheck{{
			CheckId: "process-test-runtime",
			Passed:  false,
			Detail:  "test runtime: sandboxes run as host processes without isolation",
		}, {
			CheckId: vmruntime.CheckMemoryStatePause,
			Passed:  true,
			Detail:  "test runtime: a pause freezes the processes of the sandbox; after an agent restart only its files are restored",
		}},
	}
}

// helperProcess keeps the identity and signal path of the guest helper. On
// macOS the agent waits on a separate supervisor, which owns the helper.
type helperProcess struct {
	pid int
	// identity is the PID and start time that the supervisor reported, which
	// verify the original helper after its supervisor ended. Its start is ""
	// when the supervisor could not read it.
	identity identifiedProcess
	signal   func(syscall.Signal) error
	// signalLeader signals only the helper process and not its group. It is
	// nil where a group-wide stop cannot block the helper; see signalHelper.
	signalLeader func(syscall.Signal) error
}

type vm struct {
	id  string
	dir string
	// socket is the listen address of the guest helper, and socketDir is the
	// directory that holds it outside dir, or "" when the address needs no
	// directory (see newSocket).
	socket    string
	socketDir string
	helper    helperProcess
	// exited closes when the exit of the original helper is confirmed: its
	// supervisor reaped it, or the process table proved it gone (see
	// helperExit). A supervisor that ended without that proof leaves exited
	// open.
	exited chan struct{}
	// ended closes when the VM that Create returned is over: with exited, or
	// when a memory-state pause froze the processes and gave up that VM. live
	// is the channel of the VM that the processes belong to now, which is ended
	// or that of a later restore, and nil while the sandbox has no VM. ended is
	// nil in tests that build a vm by hand. live is guarded by stateMu.
	ended chan struct{}
	live  chan struct{}
	// completed closes when the supervisor ended and the verdict is recorded,
	// whether or not it confirmed the exit. A nil completed means the same as
	// exited (see completion).
	completed chan struct{}
	// exitOnce and completeOnce close exited and completed once.
	exitOnce     sync.Once
	completeOnce sync.Once
	// stateMu guards unconfirmed and reconfirm.
	stateMu sync.Mutex
	// unconfirmed is true when the supervisor ended without proof that the
	// helper exited. The sandbox stays tracked and its files stay in place,
	// and no signal goes to the helper PID, which may belong to another
	// process now.
	unconfirmed bool
	// reconfirm repeats the verification of an unconfirmed helper.
	reconfirm func(ctx context.Context) helperExit
	restore   ownsandv1.SandboxRestorePath
	// onSignal is a test seam: it is nil in production and records each
	// signal that signalHelper sends to the helper's group, so that a test
	// can assert the signal order that a race would otherwise hide.
	onSignal func(syscall.Signal)
	// observeStopped and stopWait are test seams: they are nil and zero in
	// production. observeStopped replaces the observation of the helper's
	// state (processStopped), so that a test can separate the delivery of
	// SIGSTOP from the moment the runtime observes it. stopWait replaces
	// helperStopTimeout.
	observeStopped func(ctx context.Context, pid int) (bool, error)
	stopWait       time.Duration
	// observeWorkerStopped overrides worker stop observations in tests.
	observeWorkerStopped func(ctx context.Context, pid int) (bool, error)
	// listProcesses and workerStopWait override process listings and the
	// worker confirmation deadline in tests.
	listProcesses  func(context.Context) ([]process, error)
	workerStopWait time.Duration
}

// process is one row of the process listing. A row with unreadable set only
// carries the PID: the process exists but the kernel denied access to its
// details (for example procfs mounted with hidepid), so its parent and group
// are unknown.
type process struct {
	pid, ppid, pgid int
	unreadable      bool
}

func (v *vm) SandboxID() string                         { return v.id }
func (v *vm) RestorePath() ownsandv1.SandboxRestorePath { return v.restore }
func (v *vm) Exited() <-chan struct{} {
	if v.ended != nil {
		return v.ended
	}
	return v.exited
}
func (v *vm) Dial(ctx context.Context) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", v.socket)
}

// hasExited reports whether the helper was reaped.
func (v *vm) hasExited() bool {
	select {
	case <-v.exited:
		return true
	default:
		return false
	}
}

// completion returns the channel that closes when the supervisor ended.
func (v *vm) completion() <-chan struct{} {
	if v.completed == nil {
		return v.exited
	}
	return v.completed
}

// confirmExit records that the original helper exited and notifies Exited.
func (v *vm) confirmExit() {
	v.stateMu.Lock()
	v.unconfirmed = false
	v.stateMu.Unlock()
	v.exitOnce.Do(func() { close(v.exited) })
	v.endVM()
}

// settle records what the end of the supervisor proved. Only a proof closes
// the exit notification; an unconfirmed verdict keeps the sandbox owned.
func (v *vm) settle(verdict helperExit, reconfirm func(context.Context) helperExit) {
	if verdict.proven() {
		v.confirmExit()
	} else {
		v.stateMu.Lock()
		v.unconfirmed, v.reconfirm = true, reconfirm
		v.stateMu.Unlock()
	}
	if v.completed != nil {
		v.completeOnce.Do(func() { close(v.completed) })
	}
}

// exitUnconfirmed reports whether the supervisor ended without proof that the
// helper exited.
func (v *vm) exitUnconfirmed() bool {
	v.stateMu.Lock()
	defer v.stateMu.Unlock()
	return v.unconfirmed && !v.hasExited()
}

// confirmUnconfirmedExit verifies the exit of the original helper after its
// supervisor ended without proof. It kills the helper only while the process
// table shows its recorded identity. A confirmed exit closes the exit
// notification. The check does not use the caller's cancellation, because an
// agent that shuts down must still clean up, and it has a budget of its own.
func (v *vm) confirmUnconfirmedExit(ctx context.Context) error {
	v.stateMu.Lock()
	reconfirm := v.reconfirm
	v.stateMu.Unlock()
	verdict := helperExitUnconfirmed
	if reconfirm != nil {
		verdict = reconfirm(context.WithoutCancel(ctx))
	}
	if !verdict.proven() {
		return fmt.Errorf("processrt: sandbox %s: %w; its files stay in place and Delete can be retried", v.id, errHelperExitUnconfirmed)
	}
	v.confirmExit()
	return nil
}

// signalHelper sends sig through the platform-specific helper signal path.
// The exit notification lets callers skip signals after cleanup is complete.
func (v *vm) signalHelper(sig syscall.Signal) error {
	if v.hasExited() {
		return errHelperExited
	}
	if v.exitUnconfirmed() {
		// The supervisor is gone, so nothing delivers the signal, and the
		// helper PID may belong to another process.
		return errHelperExitUnconfirmed
	}
	if v.onSignal != nil {
		v.onSignal(sig)
	}
	if v.helper.signal == nil {
		return nil
	}
	if sig == sigStop && v.helper.signalLeader != nil {
		// A group-wide SIGSTOP can deadlock the helper on Linux. Go starts a
		// child with clone(CLONE_VFORK): the starting thread sleeps
		// uninterruptibly until the child calls execve. The child is still in
		// the helper's group until then, so the group stop stops it before the
		// execve, and the starting thread never stops or returns. Neither side
		// can make progress until a SIGCONT, so the helper is never observed
		// stopped. Stop only the helper process here: the child keeps running
		// to its execve, the starting thread returns, and the helper then
		// stops. waitHelperStopped stops the rest of the group afterwards.
		return v.helper.signalLeader(sig)
	}
	return v.helper.signal(sig)
}

// waitHelperStopped waits until the helper has been observed stopped, or has
// exited, after the caller sent it SIGSTOP.
//
// A signal that signalHelper sent is only queued when the call returns: the
// helper keeps running until the kernel delivers it, so it can still handle a
// request and start an exec worker. A process listing taken before the stop
// would miss that worker, and Pause would leave it running and Delete would
// leave it orphaned after the helper died. Waiting until the helper is
// stopped makes the listing complete, because a stopped helper starts no
// further worker.
//
// A helper that was reaped counts as stopped: it starts no worker, and the
// runtime sends no signal to it (see signalHelper). All observations share
// the earlier of the caller's deadline and helperStopTimeout. A timeout
// includes the last probe failure to help diagnose a broken or missing `ps`.
func (v *vm) waitHelperStopped(ctx context.Context) error {
	if v.helper.pid == 0 {
		return nil
	}
	timeout := helperStopTimeout
	if v.stopWait > 0 {
		timeout = v.stopWait
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	observe := processStopped
	if v.observeStopped != nil {
		observe = v.observeStopped
	}
	stopped, observeErr := pollProcessStopped(waitCtx, v.helper.pid, v.exited, observe)
	if stopped {
		if v.helper.signalLeader == nil || v.hasExited() {
			return nil
		}
		// The helper is stopped, so no child can be mid-clone any more. Stop
		// the remaining members of its group, which signalHelper skipped.
		return ignoreExited(v.helper.signal(sigStop))
	}
	deadline, _ := waitCtx.Deadline()
	callerErr := ctx.Err()
	if callerDeadline, ok := ctx.Deadline(); callerErr == nil && ok && callerDeadline.Equal(deadline) {
		callerErr = context.DeadlineExceeded
	}
	var err error
	if callerErr == nil {
		err = fmt.Errorf("processrt: sandbox %s helper did not stop within %s: %w", v.id, timeout, context.DeadlineExceeded)
	} else {
		err = fmt.Errorf("processrt: wait for the helper of sandbox %s to stop: %w", v.id, callerErr)
	}
	if observeErr != nil && errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %w", err, observeErr)
	}
	return err
}

// pollProcessStopped shares a deadline across stop observations and returns the
// last probe failure if the deadline expires. The supervisor owns the child
// until Wait and can pass a nil exit channel.
func pollProcessStopped(ctx context.Context, pid int, exited <-chan struct{}, observe func(context.Context, int) (bool, error)) (bool, error) {
	deadline, _ := ctx.Deadline()
	active := func() bool {
		// The deadline can pass before the context's timer has run.
		return ctx.Err() == nil && time.Now().Before(deadline)
	}
	ticker := time.NewTicker(stopPoll)
	defer ticker.Stop()
	var observeErr error
	for active() {
		// Check for an exit before every observation: the process ID of a
		// reaped helper can belong to another process.
		select {
		case <-exited:
			return true, nil
		default:
		}
		stopped, err := observe(ctx, pid)
		if err == nil && stopped && active() {
			return true, nil
		}
		// Keep the last probe failure if the current probe was canceled
		// by the wait deadline.
		if err != nil && !errors.Is(err, ctx.Err()) {
			observeErr = err
		}
		select {
		case <-exited:
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	return false, observeErr
}

// ignoreExited drops errHelperExited from err. A rollback that finds the
// helper gone has nothing left to undo for it.
func ignoreExited(err error) error {
	if errors.Is(err, errHelperExited) {
		return nil
	}
	return err
}

// Create starts the guest helper for the sandbox.
func (r *Runtime) Create(ctx context.Context, spec vmruntime.Spec) (vmruntime.VM, error) {
	if spec.GuestOS != hostGuestOS {
		return nil, fmt.Errorf("%w: the process runtime runs only %s guests", vmruntime.ErrUnsupported, hostGuestOS)
	}
	r.mu.Lock()
	if _, ok := r.vms[spec.SandboxID]; ok {
		r.mu.Unlock()
		return nil, fmt.Errorf("processrt: sandbox %s already runs", spec.SandboxID)
	}
	r.mu.Unlock()
	// The helper starts with the sandbox root as its working directory, so a
	// relative spec.Dir (a relative agent state directory) would resolve a
	// second time below the root for --state-dir: the helper records
	// (guest-state) would land inside the root that Snapshot copies and the
	// agent never looks for them there. Every later use takes the absolute
	// path.
	dir, err := filepath.Abs(spec.Dir)
	if err != nil {
		return nil, fmt.Errorf("processrt: resolve sandbox directory %s: %w", spec.Dir, err)
	}
	if err := fsutil.RemoveAll(dir); err != nil {
		return nil, err
	}
	root := filepath.Join(dir, rootDir)
	restore := ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_BASE_IMAGE
	if spec.Snapshot != nil {
		// The copy of a large snapshot disk can run for a long time, so it
		// stops with the context error once ctx is done; the partial copy is
		// removed with the sandbox directory and no helper starts.
		if err := fsutil.CopyTreeContext(ctx, filepath.Join(spec.Snapshot.Dir, diskDir), root); err != nil {
			fsutil.RemoveAll(dir)
			return nil, fmt.Errorf("processrt: restore snapshot disk: %w", err)
		}
		restore = ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT
	} else if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	socket, socketDir, err := newSocket(spec.SandboxID)
	if err != nil {
		fsutil.RemoveAll(dir)
		return nil, err
	}
	v := &vm{id: spec.SandboxID, dir: dir, socket: socket, socketDir: socketDir, exited: make(chan struct{}), ended: make(chan struct{}), completed: make(chan struct{}), restore: restore, listProcesses: r.listProcesses}
	v.beginVM(v.ended)
	record := recordSocketDir
	if r.recordSocketDir != nil {
		record = r.recordSocketDir
	}
	if err := record(dir, socketDir); err != nil {
		return nil, r.discardUnrecorded(v, err)
	}
	// A restore that was canceled after the last copied entry, or while the
	// socket was prepared, must not start a helper. Only a restore checks
	// here: the readiness wait below reports a canceled start of any other
	// sandbox after the helper started and cleans it up.
	if spec.Snapshot != nil {
		if err := ctx.Err(); err != nil {
			return nil, errors.Join(
				fmt.Errorf("processrt: restore snapshot canceled before the helper started: %w", err),
				r.removeSandbox(v),
			)
		}
	}
	if err := r.startSandbox(ctx, v); err != nil {
		return nil, err
	}
	return v, nil
}

// startSandbox starts the guest helper of v on its directory, tracks v and
// waits until the helper answers. After a failure it removes the sandbox, or
// keeps it tracked while the exit of the helper is not confirmed.
func (r *Runtime) startSandbox(ctx context.Context, v *vm) error {
	cmd := exec.Command(r.guestBinary,
		"--listen", "unix://"+v.socket,
		"--state-dir", filepath.Join(v.dir, stateDir),
		"--clock", "ignore",
	)
	root := filepath.Join(v.dir, rootDir)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "HOME="+root)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	launch := startHelper
	if r.launchHelper != nil {
		launch = r.launchHelper
	}
	helper, end, err := launch(ctx, cmd, r.logger.With("sandbox_id", v.id))
	if err != nil {
		return errors.Join(
			fmt.Errorf("processrt: start guest helper: %w", err),
			r.abandonStart(v, end),
		)
	}
	v.helper = helper
	r.mu.Lock()
	r.vms[v.id] = v
	r.mu.Unlock()
	go func() {
		v.settle(<-end.done, end.reconfirm)
	}()

	readyCtx, cancel := context.WithTimeout(ctx, ReadyTimeout)
	defer cancel()
	client := guestclient.New(v.Dial)
	defer client.Close()
	readyDone := make(chan error, 1)
	go func() {
		_, err := client.WaitReady(readyCtx, 50*time.Millisecond)
		readyDone <- err
	}()
	if err := waitReadyResult(readyDone, v.completion()); err != nil {
		r.deleteAfterFailedStart(v)
		return err
	}
	r.logger.Info("process sandbox started", "sandbox_id", v.id, "pid", helper.pid)
	return nil
}

var errHelperExitedDuringStart = errors.New("processrt: guest helper exited during start")

func waitReadyResult(ready <-chan error, exited <-chan struct{}) error {
	select {
	case err := <-ready:
		if err != nil {
			return fmt.Errorf("processrt: guest helper not ready: %w", err)
		}
		return checkHelperExit(exited)
	case <-exited:
		return errHelperExitedDuringStart
	}
}

func checkHelperExit(exited <-chan struct{}) error {
	select {
	case <-exited:
		return errHelperExitedDuringStart
	default:
		return nil
	}
}

// abandonStart settles the sandbox of a start that failed, and returns the
// error of the file removal that the proof allows. The start error itself
// returns promptly: when the supervisor is still ending, a goroutine keeps the
// sandbox, its directories and its tracking until it has proof that the helper
// never started or that the original helper exited. A supervisor that ended
// without that proof leaves the sandbox tracked with its files in place, so a
// helper that may still run keeps its sockets, and Delete reports the
// incomplete cleanup.
func (r *Runtime) abandonStart(v *vm, end helperEnd) error {
	select {
	case verdict := <-end.done:
		// The supervisor already ended, so the proof is available at once.
		if verdict.proven() {
			v.settle(verdict, end.reconfirm)
			return r.removeSandbox(v)
		}
		r.keepAbandoned(v, verdict, end.reconfirm)
		return nil
	default:
	}
	// Track the sandbox before the goroutine runs, so that a Delete or a new
	// Create finds the owner of these directories.
	r.mu.Lock()
	r.vms[v.id] = v
	r.mu.Unlock()
	go func() {
		verdict := <-end.done
		if !verdict.proven() {
			r.keepAbandoned(v, verdict, end.reconfirm)
			return
		}
		v.settle(verdict, end.reconfirm)
		if err := r.removeSandbox(v); err != nil {
			r.logger.Error("process sandbox cleanup after an abandoned start failed", "sandbox_id", v.id, "error", err)
		}
	}()
	return nil
}

// keepAbandoned keeps the sandbox of an abandoned start whose helper exit is
// not confirmed: tracked, with its directories in place and the exit
// notification open.
func (r *Runtime) keepAbandoned(v *vm, verdict helperExit, reconfirm func(context.Context) helperExit) {
	v.settle(verdict, reconfirm)
	r.mu.Lock()
	r.vms[v.id] = v
	r.mu.Unlock()
	r.logger.Error("process sandbox cleanup after an abandoned start is incomplete: the guest helper exit is unconfirmed; the sandbox files stay and Delete can be retried", "sandbox_id", v.id, "verdict", verdict.String())
}

// deleteAfterFailedStart removes a sandbox whose helper did not become ready.
//
// Create returns the failure after this cleanup ran once. The manager then
// persists a failed-create cleanup marker and calls Delete from its tick until
// Delete succeeds, so a sandbox that stays tracked here can be finished by that
// retry. This first attempt still must not depend on the process listing that
// Delete uses to find exec workers. The
// helper was never handed out, so no caller could start an exec worker below
// it, and the cleanup kills the helper's process group directly. A cleanup
// error is logged and the sandbox stays tracked; Close kills a helper that is still alive.
// The files go only once the exit of the original helper is confirmed: a
// supervisor that ended without proof leaves the sandbox tracked, and the
// check by the helper's identity gets one more attempt here.
func (r *Runtime) deleteAfterFailedStart(v *vm) {
	if !v.hasExited() {
		_ = v.signalHelper(sigKill)
		select {
		case <-v.exited:
		case <-v.completion():
		case <-time.After(stopTimeout):
			r.logger.Error("process sandbox cleanup after a failed start failed", "sandbox_id", v.id, "error", "helper did not stop")
			return
		}
	}
	if !v.hasExited() {
		if err := v.confirmUnconfirmedExit(context.Background()); err != nil {
			r.logger.Error("process sandbox cleanup after a failed start failed", "sandbox_id", v.id, "error", err)
			return
		}
	}
	if err := r.removeSandbox(v); err != nil {
		r.logger.Error("process sandbox cleanup after a failed start failed", "sandbox_id", v.id, "error", err)
	}
}

// discardUnrecorded removes the sandbox of a Create that could not record its
// socket directory, and returns recordErr together with any cleanup error. No
// helper has started. When the removal fails, the sandbox stays tracked so that
// Delete can retry it: without the record, only this process knows the socket
// directory.
func (r *Runtime) discardUnrecorded(v *vm, recordErr error) error {
	v.settle(helperNeverStarted, nil)
	err := r.removeSandbox(v)
	if err == nil {
		return recordErr
	}
	r.mu.Lock()
	r.vms[v.id] = v
	r.mu.Unlock()
	r.logger.Error("process sandbox cleanup after a failed socket directory record is incomplete; delete can be retried", "sandbox_id", v.id, "socket_dir", v.socketDir, "error", err)
	return errors.Join(recordErr, fmt.Errorf("processrt: remove sandbox %s with socket directory %s: %w", v.id, v.socketDir, err))
}

// removeSocketDir removes the socket directory of a sandbox, if it has one.
func removeSocketDir(v *vm) error {
	if v.socketDir == "" {
		return nil
	}
	return os.RemoveAll(v.socketDir)
}

func (r *Runtime) lookup(id string) (*vm, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.vms[id]
	if !ok {
		return nil, fmt.Errorf("processrt: sandbox %s does not run", id)
	}
	return v, nil
}

// Pause stops the helper's process group and the process groups of the
// exec workers below the helper.
//
// The guest helper starts every exec in a process group of its own, so a
// signal to the helper's group does not reach the exec workers. Pause stops
// the helper's group first and waits until the helper is observed stopped, so
// that the helper cannot start another worker while Pause enumerates the
// process tree. Pause signals each worker group and waits until all its
// live members have stopped, also the members of a group that the process
// tree shows only after the first enumeration.
//
// After a partial pause, rollback continues the helper and every enumerated
// worker group. Rollback can run after the caller's context ends. If rollback
// fails, the caller must reconcile the uncertain runtime state.
func (r *Runtime) Pause(ctx context.Context, m vmruntime.VM) error {
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return err
	}
	if err := v.signalHelper(sigStop); err != nil {
		return fmt.Errorf("processrt: pause sandbox %s: %w", v.id, err)
	}
	// SIGSTOP is only queued when signalHelper returns, so the helper can
	// still start a worker. Enumerate the process tree after the stop took
	// effect.
	var groups []int
	err = v.waitHelperStopped(ctx)
	if err == nil && v.hasExited() {
		// The wait counts a reaped helper as stopped, which is right for
		// Delete cleanup. A pause of a helper that exited cannot succeed:
		// the sandbox is gone, not paused. The rollback would only signal a
		// dead process, so return before it.
		return fmt.Errorf("processrt: pause sandbox %s: %w", v.id, errHelperExited)
	}
	if err == nil {
		groups, err = r.execGroups(ctx, v)
		if err != nil {
			// Pause must not act on an inventory with an unconfirmed member.
			groups = nil
		}
	}
	if err == nil {
		err = r.signalGroups(ctx, v, groups, sigStop)
	}
	if err == nil {
		// The confirmation can find more groups, and the rollback below must
		// continue those too.
		groups, err = v.waitWorkersStopped(ctx, groups)
	}
	if err != nil {
		// groups is empty when the wait or the enumeration failed, so only
		// the helper was stopped. A group that was not stopped ignores SIGCONT.
		rollbackErr := errors.Join(r.signalGroups(ctx, v, groups, sigCont), ignoreExited(v.signalHelper(sigCont)))
		if rollbackErr != nil {
			r.logger.Error("process sandbox pause rollback failed; the sandbox may stay stopped", "sandbox_id", v.id, "error", rollbackErr)
			return errors.Join(err, rollbackErr, vmruntime.ErrStateUncertain)
		}
		return err
	}
	if v.hasExited() {
		// The helper was reaped while the workers were stopping.
		return fmt.Errorf("processrt: pause sandbox %s: %w", v.id, errHelperExited)
	}
	return nil
}

// waitWorkersStopped uses one deadline for process listings and observations
// after the worker group signals have been sent. The deadline is the earlier of
// the caller's deadline and the worker stop budget. A scan that finishes after
// that instant does not confirm the stop, even when the context's timer has not
// published the cancellation yet.
//
// Every scan also walks the process tree below the helper again and adds the
// groups that are not in groups yet (see trackDescendants). It returns all
// tracked groups, also with an error, so that the caller can signal them.
func (v *vm) waitWorkersStopped(ctx context.Context, groups []int) ([]int, error) {
	timeout := workerStopTimeout
	if v.workerStopWait > 0 {
		timeout = v.workerStopWait
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	groupIDs := make(map[int]bool, len(groups))
	for _, pgid := range groups {
		groupIDs[pgid] = true
	}
	var pending process
	// deadlinePassed records that the clock reached the deadline before the
	// context reported it. It names the last unconfirmed worker like a context
	// deadline error does.
	deadlinePassed := false
	confirmationError := func(err error) error {
		if pending.pid != 0 && (deadlinePassed || errors.Is(ctx.Err(), context.DeadlineExceeded)) {
			err = fmt.Errorf("worker PID %d in group %d: %w", pending.pid, pending.pgid, err)
		}
		return fmt.Errorf("processrt: confirm exec workers of sandbox %s stopped: %w", v.id, err)
	}
	ticker := time.NewTicker(stopPoll)
	defer ticker.Stop()
	for {
		worker, err := v.pendingWorker(ctx, groupIDs)
		if worker.pid != 0 {
			pending = worker
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
		} else if !time.Now().Before(deadline) {
			// The deadline can pass before the context's timer has run, as
			// in pollProcessStopped. Discard the scan result.
			deadlinePassed = true
			err = context.DeadlineExceeded
		}
		if err != nil {
			return slices.Sorted(maps.Keys(groupIDs)), confirmationError(err)
		}
		if worker.pid == 0 {
			return slices.Sorted(maps.Keys(groupIDs)), nil
		}
		select {
		case <-ctx.Done():
			return slices.Sorted(maps.Keys(groupIDs)), confirmationError(ctx.Err())
		case <-ticker.C:
		}
	}
}

// Resume continues the process groups of the exec workers and then the
// helper's process group.
//
// The helper stays stopped while Resume enumerates workers. If a signal fails,
// rollback stops the worker groups and the helper again and waits, within a
// bounded deadline that ignores the caller's cancellation, until the helper
// and the groups are observed stopped. If rollback or that confirmation fails,
// the caller must reconcile the uncertain runtime state.
func (r *Runtime) Resume(ctx context.Context, m vmruntime.VM) error {
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return err
	}
	if v.hasExited() {
		// No signal reaches a reaped helper, and the workers below it are not
		// resumed on its behalf.
		return fmt.Errorf("processrt: resume sandbox %s: %w", v.id, errHelperExited)
	}
	groups, err := r.execGroups(ctx, v)
	if err != nil {
		// Resume must not act on an inventory with an unconfirmed member, so
		// it drops the groups that come with the error.
		return err
	}
	err = r.signalGroups(ctx, v, groups, sigCont)
	if err == nil {
		err = v.signalHelper(sigCont)
	}
	if err != nil {
		// SIGSTOP to a group that is still stopped changes nothing, so the
		// rollback can signal every enumerated group. SIGSTOP does not use ctx.
		rollbackErr := errors.Join(r.signalGroups(ctx, v, groups, sigStop), ignoreExited(v.signalHelper(sigStop)))
		if rollbackErr == nil {
			// A signal is only queued when the call returns, so delivery does
			// not show that the sandbox stopped. Confirm the observed stop,
			// like Pause does, so that the manager keeps the confirmed PAUSED
			// state only for a sandbox that is stopped. The confirmation does
			// not use the caller's cancellation: a canceled caller must not
			// leave a running sandbox recorded as paused.
			rollbackErr = v.confirmRollbackStopped(ctx, groups)
		}
		if rollbackErr != nil {
			r.logger.Error("process sandbox resume rollback failed; the sandbox may run partly", "sandbox_id", v.id, "error", rollbackErr)
			return errors.Join(err, rollbackErr, vmruntime.ErrStateUncertain)
		}
		return err
	}
	return nil
}

// confirmRollbackStopped waits until the helper and every worker group in
// groups have been observed stopped after a Resume rollback sent SIGSTOP. It
// runs under its own rollbackStopTimeout deadline and ignores the caller's
// cancellation, because the rollback must also finish for a canceled caller.
// A helper that was reaped counts as stopped (see waitHelperStopped).
func (v *vm) confirmRollbackStopped(ctx context.Context, groups []int) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackStopTimeout)
	defer cancel()
	// Wait for the helper first: it stops the rest of its own group once it is
	// stopped. Always check the workers, so one failure does not hide the other.
	helperErr := v.waitHelperStopped(ctx)
	_, workerErr := v.waitWorkersStopped(ctx, groups)
	return errors.Join(helperErr, workerErr)
}

// killDescendants kills the process group of every process below the helper,
// except the helper's own group, which the caller kills with the helper.
//
// It stops the groups and confirms the stop before it kills them. The
// confirmation walks the process tree again, so it also finds a worker that
// moved to another group after the first listing. The stopped parents keep
// such a worker in the tree; after a kill, it would no longer be below the
// helper.
//
// execGroups and waitWorkersStopped return the groups they know together with
// an error when the inventory or the stop is not confirmed. Kill those groups
// anyway and report the error afterwards: Delete keeps the helper alive after
// an error, but the workers that it found must not outlive a failed attempt,
// like the supervisor cleanup (killWorkers) does.
func (r *Runtime) killDescendants(ctx context.Context, v *vm) error {
	groups, err := r.execGroups(ctx, v)
	if err == nil {
		err = r.signalGroups(ctx, v, groups, sigStop)
	}
	if err == nil && !v.hasExited() {
		groups, err = v.waitWorkersStopped(ctx, groups)
	}
	groups = slices.DeleteFunc(groups, func(pgid int) bool { return pgid == v.helper.pid })
	return errors.Join(err, r.signalGroups(ctx, v, groups, sigKill))
}

// execGroups returns the process groups of the processes below the helper,
// except the helper's own group. It finds the processes through their parent
// links, so a worker that detached from the helper's process tree (a double
// fork that the init process adopted) is not found. The supervisor still kills
// such a worker when the helper ends, unless it started a new session; see the
// process runtime entry in docs/cmds-ownsand-agent-foundation.md.
//
// When a process in a discovered group is unreadable, it returns the groups
// that it found together with the error; see descendantGroups. It returns no
// groups with an unconfirmed helper exit.
func (r *Runtime) execGroups(ctx context.Context, v *vm) ([]int, error) {
	if v.helper.pid == 0 {
		return nil, nil
	}
	if v.hasExited() {
		// The helper was reaped, so its process ID may belong to another
		// process now.
		return nil, nil
	}
	if v.exitUnconfirmed() {
		// The supervisor ended, so the helper PID may belong to another
		// process now, and its descendants are not the workers.
		return nil, fmt.Errorf("processrt: list exec process groups of sandbox %s: %w", v.id, errHelperExitUnconfirmed)
	}
	// The groups that the walk found come back with the error when a member
	// of a discovered group is unreadable. A caller that must not act on an
	// inventory with an unconfirmed member (Pause, Resume) drops them whenever
	// the error is not nil. A cleanup (killDescendants for Delete, and the
	// supervisor's killWorkers) signals them, or the workers stay orphaned.
	groups, err := descendantGroups(ctx, v.helper.pid, v.listProcesses)
	if err != nil {
		return groups, fmt.Errorf("processrt: list exec process groups of sandbox %s: %w", v.id, err)
	}
	return groups, nil
}

// signalGroups sends sig to the worker groups of groups that still belong to
// the sandbox. It reads a new process listing for that check, because groups
// come from an earlier enumeration. It does not use the cancellation of ctx:
// a rollback and a cleanup must also signal for a canceled caller.
func (r *Runtime) signalGroups(ctx context.Context, v *vm, groups []int, sig syscall.Signal) error {
	if len(groups) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), groupListTimeout)
	defer cancel()
	list := v.listProcesses
	if list == nil {
		list = listProcesses
	}
	procs, err := list(ctx)
	if err == nil {
		err = signalSandboxGroups(procs, v.helper.pid, groups, sig)
	}
	if err != nil {
		return fmt.Errorf("processrt: signal exec process groups of sandbox %s: %w", v.id, err)
	}
	return nil
}

// Snapshot copies the sandbox root directory as its disk. A snapshot of the
// process runtime has no memory state.
func (r *Runtime) Snapshot(ctx context.Context, m vmruntime.VM, dir string) (vmruntime.SnapshotInfo, error) {
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	return snapshotRoot(ctx, v.dir, dir)
}

// Delete kills the helper's process group and the process groups of the
// exec workers below the helper, and removes the sandbox files.
//
// The runtime keeps the sandbox tracked until the helper is reaped and the
// socket and sandbox directories are removed. The helper is the only handle to
// the exec workers below it, so a failure before the helper is killed (the process
// listing, a signal to a worker group) returns an error and leaves the helper
// alive and the sandbox tracked, and a retry of Delete completes the cleanup.
// A failure leaves the helper stopped, because a continued helper could start
// another worker, and a continued paused sandbox would run partly.
//
// The cleanup does not stop when ctx is canceled: a canceled caller is
// typically an agent that shuts down, and an enumeration that failed for that
// reason would orphan the workers. The process listing and the wait for the
// helper have timeouts of their own.
//
// A helper that was reaped already (it crashed or was killed from outside)
// receives no signal, because its process ID may belong to another process
// now; Delete only removes the directories then.
func (r *Runtime) Delete(ctx context.Context, sandboxID string) error {
	r.mu.Lock()
	v, ok := r.vms[sandboxID]
	r.mu.Unlock()
	if !ok {
		return r.removeUntracked(sandboxID)
	}
	if err := r.stopSandbox(ctx, v); err != nil {
		return err
	}
	return r.removeSandbox(v)
}

// stopSandbox ends the helper of v and the exec workers below it. See Delete.
func (r *Runtime) stopSandbox(ctx context.Context, v *vm) error {
	if !v.hasExited() && !v.exitUnconfirmed() {
		if err := r.stopHelper(ctx, v); err != nil && !v.exitUnconfirmed() {
			return err
		}
	}
	if !v.hasExited() {
		// The supervisor ended without proof that the helper exited. Only the
		// helper's recorded identity can show it, and nothing else may
		// authorize the removal of the files.
		if err := v.confirmUnconfirmedExit(ctx); err != nil {
			r.logger.Error("process sandbox cleanup is incomplete; delete can be retried", "sandbox_id", v.id, "error", err)
			return err
		}
	}
	if v.hasExited() {
		r.logger.Info("process sandbox stopped", "sandbox_id", v.id)
	}
	return nil
}

// socketDirFile is the file in a sandbox directory that records the socket
// directory of the sandbox when that directory lies outside the sandbox
// directory (macOS; see newSocket). A later agent process reads it to remove
// the socket directory of a sandbox that it does not track.
const socketDirFile = "socket-dir"

// socketDirPrefix is the name prefix of the socket directories that newSocket
// creates. recordedSocketDir ignores a recorded directory without it. The
// prefix only checks the name: removeUntracked also requires proof that the
// sandbox owns the directory (see socketOwnerFile), so a damaged record cannot
// make Delete remove an unrelated directory.
const socketDirPrefix = "osb-"

// recordSocketDir records socketDir in the sandbox directory dir. It does
// nothing when socketDir is empty.
func recordSocketDir(dir, socketDir string) error {
	if socketDir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("processrt: create sandbox directory: %w", err)
	}
	// Mark the directory first, so that no record names an unmarked one.
	if err := writeSocketDirOwner(dir, socketDir); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, socketDirFile), []byte(socketDir), 0o600); err != nil {
		return fmt.Errorf("processrt: record guest helper socket directory: %w", err)
	}
	return nil
}

// recordedSocketDir returns the socket directory that dir records, or "" when
// dir records none or an unexpected path.
func recordedSocketDir(dir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, socketDirFile))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("processrt: read guest helper socket directory record: %w", err)
	}
	socketDir := filepath.Clean(string(data))
	if !filepath.IsAbs(socketDir) || !strings.HasPrefix(filepath.Base(socketDir), socketDirPrefix) {
		return "", nil
	}
	return socketDir, nil
}

// removeUntracked removes the files of a sandbox that the runtime does not
// track: one that an earlier agent process created, or one that was deleted
// already. The helper of such a sandbox is not reachable through the runtime.
// Delete is idempotent, so a sandbox without files is not an error. It does
// nothing when the runtime does not know the sandbox directories.
//
// The socket directory goes first and the sandbox directory, which records
// it, last, so that a failed removal can be retried.
func (r *Runtime) removeUntracked(sandboxID string) error {
	if r.vmsDir == "" {
		return nil
	}
	// A sandbox ID is one path element: an ID that is empty, "." or ".." or
	// that holds a separator would address a directory outside vmsDir.
	if sandboxID == "" || sandboxID == "." || sandboxID == ".." ||
		strings.ContainsAny(sandboxID, `/\`) || filepath.Base(sandboxID) != sandboxID {
		return fmt.Errorf("processrt: sandbox ID %q is not a single path element", sandboxID)
	}
	dir := filepath.Join(r.vmsDir, sandboxID)
	socketDir, err := recordedSocketDir(dir)
	if err != nil {
		return err
	}
	if socketDir != "" {
		if err := removeRecordedSocketDir(r.logger, sandboxID, socketDir); err != nil {
			return err
		}
	}
	if err := fsutil.RemoveAll(dir); err != nil {
		return err
	}
	r.logger.Info("process sandbox files removed", "sandbox_id", sandboxID)
	return nil
}

// removeSandbox removes the files of a sandbox whose helper never started or
// was reaped. It stops tracking the sandbox if it was tracked. The socket
// directory goes first so its on-disk record remains available for a retry if
// removal fails.
func (r *Runtime) removeSandbox(v *vm) error {
	if err := removeSocketDir(v); err != nil {
		return err
	}
	if err := fsutil.RemoveAll(v.dir); err != nil {
		return err
	}
	r.mu.Lock()
	if r.vms[v.id] == v {
		delete(r.vms, v.id)
	}
	r.mu.Unlock()
	return nil
}

// stopHelper stops the helper, kills the exec workers below it and then the
// helper, and waits until the helper is reaped. It returns early without
// killing the helper when the helper does not stop or it cannot kill the
// workers.
func (r *Runtime) stopHelper(ctx context.Context, v *vm) error {
	// Stop the helper first so that it cannot start another worker while the
	// process tree is enumerated, then kill the workers and the helper. A stop
	// error must not keep the helper alive.
	_ = v.signalHelper(sigStop)
	// WithoutCancel: see Delete. The wait and the listing have timeouts of
	// their own. The signal is only queued: enumerate the tree after the
	// helper is observed stopped, or a worker that the helper starts in
	// between would survive the kill. A helper that does not stop leaves the
	// helper alive and tracked, and a retry of Delete completes the cleanup.
	if err := v.waitHelperStopped(context.WithoutCancel(ctx)); err != nil {
		r.logger.Error("process sandbox helper did not stop; delete can be retried", "sandbox_id", v.id, "error", err)
		return err
	}
	if v.exitUnconfirmed() {
		// The supervisor ended during the stop. The helper PID may belong to
		// another process now, so do not enumerate or signal below it.
		return errHelperExitUnconfirmed
	}
	if err := r.killDescendants(context.WithoutCancel(ctx), v); err != nil {
		r.logger.Error("process sandbox exec workers may keep running; delete can be retried", "sandbox_id", v.id, "error", err)
		return err
	}
	// The helper stays stopped until it is killed: SIGKILL ends a stopped
	// process without a SIGCONT, and a SIGCONT before it would let the helper
	// handle a request that it received before the stop and start a worker
	// below it after the enumeration above, an orphaned worker that nothing
	// kills.
	_ = v.signalHelper(sigKill)
	select {
	case <-v.exited:
		return nil
	case <-v.completion():
		if v.hasExited() {
			return nil
		}
		// The supervisor ended without proof that the helper exited.
		return errHelperExitUnconfirmed
	case <-time.After(stopTimeout):
		return fmt.Errorf("processrt: sandbox %s did not stop", v.id)
	}
}

// Running lists the sandboxes whose helper runs. A sandbox with a saved memory
// state has no VM, although its frozen processes still exist.
func (r *Runtime) Running(context.Context) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var ids []string
	for id, v := range r.vms {
		if !v.hasExited() && !v.suspended() {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// Close stops every helper and removes every tracked sandbox, including a
// sandbox whose helper exited already, so that its files do not outlive the
// agent process. The files of a sandbox with a saved memory state stay for the
// next agent process.
func (r *Runtime) Close() error {
	r.mu.Lock()
	ids := make([]string, 0, len(r.vms))
	var suspended []*vm
	for id, v := range r.vms {
		if v.suspended() {
			suspended = append(suspended, v)
			continue
		}
		ids = append(ids, id)
	}
	r.mu.Unlock()
	var errs []error
	for _, v := range suspended {
		errs = append(errs, r.releaseSuspended(v))
	}
	for _, id := range ids {
		errs = append(errs, r.Delete(context.Background(), id))
	}
	return errors.Join(errs...)
}
