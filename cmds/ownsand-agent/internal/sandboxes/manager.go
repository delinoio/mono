// SPDX-License-Identifier: FSL-1.1-ALv2

// Package sandboxes keeps the sandbox and snapshot records of the device,
// runs the sandbox commands of the agent channel through a runtime,
// enforces the idle and maximum TTLs (also while the agent channel is
// down) and produces the state reports and sandbox updates with their
// revisions. The owning contracts are docs/cmds-ownsand-agent-foundation.md
// and docs/servers-ownsand-api-foundation.md (agent channel, TTL).
package sandboxes

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sysinfo"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/internal/fsutil"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Timing rules of the agent channel contract.
const (
	// IdleReportInterval: an idle deadline moved by activity is reported at
	// most once per minute for each sandbox.
	IdleReportInterval = time.Minute
	// ResendInterval: unacknowledged sandbox updates are sent again.
	ResendInterval = 10 * time.Second
	// MaxMacOSGuests is the Virtualization.framework limit.
	MaxMacOSGuests = 2
	// DefaultRunningAttempts is the number of commits that a create tries
	// to publish the RUNNING record after the VM started, before it stops
	// the VM again.
	DefaultRunningAttempts = 3
	// DefaultRunningBackoff is the wait after the first failed RUNNING
	// commit; the wait grows linearly with the attempt number.
	DefaultRunningBackoff = 200 * time.Millisecond
)

// Outbox queues sandbox updates on the current agent channel without
// waiting for delivery or calling the Manager. It returns false when the
// update cannot be queued. The next state report covers the change.
type Outbox interface {
	SendSandboxUpdate(*ownsandv1.SandboxStateEntry) bool
}

// ExecTracker is the exec bookkeeping of the data path.
type ExecTracker interface {
	HasRunningExec(sandboxID string) bool
	SandboxEnded(sandboxID string, reason ownsandv1.SandboxEndReason)
}

// CreateGate admits creates; the update flow closes it while an update
// installs or while the running version is revoked. BeginStateTransfer admits the
// restore and the snapshot of a saved memory state: a paused sandbox with a saved
// state does not block an installation, so the installation must not start during
// them. A revoked version still admits both.
type CreateGate interface {
	BeginCreate() (release func(), err error)
	BeginStateTransfer() (release func(), err error)
}

// CommandError is a command failure that becomes the ErrorDetail of a
// command result.
type CommandError struct {
	Code    ownsandv1.ErrorCode
	Message string
}

func (e *CommandError) Error() string { return e.Message }

// Detail returns the ErrorDetail of the command result.
func (e *CommandError) Detail() *ownsandv1.ErrorDetail {
	return &ownsandv1.ErrorDetail{Code: e.Code, Message: e.Message}
}

func cmdErr(code ownsandv1.ErrorCode, format string, args ...any) *CommandError {
	return &CommandError{Code: code, Message: fmt.Sprintf(format, args...)}
}

type sandbox struct {
	rec Record
	// cmdMu serializes the commands of the sandbox.
	cmdMu        sync.Mutex
	vm           vmruntime.VM
	guest        *guestclient.Client
	createCancel context.CancelFunc
	// captureCancel cancels the snapshot capture, the memory-state save or the
	// restore in progress. It is set under Manager.mu while the operation holds
	// cmdMu, and cleared when it ends. Tick calls it when the maximum TTL
	// expires.
	captureCancel context.CancelFunc
	// savingState is true while a pause saves the memory state. The idle TTL
	// is suspended and no exec starts then.
	savingState bool
	// savePending is set when a memory-state pause ended without a definite
	// result: the VM can be paused, or stopped with its state saved. Only a
	// repeated PauseToMemoryState settles it, so the recovery repeats the pause
	// and does not resume the VM.
	savePending bool
	// saveUnfinished is set when the last memory-state pause of the VM ended with
	// vmruntime.ErrSaveUnfinished: the state is on disk, so the exit of the VM
	// does not end the sandbox while the pause can still be finished.
	saveUnfinished bool
	// exitWatchDeferred is set when the exit watcher of the VM returned because
	// of saveUnfinished. A later pause that cannot finish the state starts the
	// watcher again.
	exitWatchDeferred bool
	// restoring is true while a resume restores the saved memory state, so the
	// sandbox counts its vCPUs and memory again.
	restoring bool
	// restoreFailed is set when the saved memory state could not be restored.
	// Tick retries the end of the sandbox until its terminal record is saved.
	restoreFailed bool
	// ending is true while the agent itself stops the VM.
	ending bool
	// createExpiryClaimed records that Tick owns the expiry of a create. The
	// interrupted create then names the TTL end, not a delete, in its ABORTED
	// reply.
	createExpiryClaimed bool
	// pauseResumeSavePending tracks an unsaved runtime move independently
	// of whether the control plane acknowledged the record.
	pauseResumeSavePending bool
	// withheld is set while the control plane must not see sb.rec. It holds
	// the record that reports to the control plane use instead (see
	// reportedRecordLocked). updateIfRecheck sets it when it saved a pause or
	// resume that it did not publish, because the maximum TTL passed during
	// the save: the saved record stays unpublished until the end that took
	// precedence supersedes it. It also sets it when the record save of an
	// idle deadline report failed, until a retry saves a newer revision.
	withheld *withheldRecord
	// savedIdleDeadline is the idle deadline of the last saved record. Activity
	// moves rec.IdleDeadline in memory before a report saves it.
	savedIdleDeadline time.Time
	// runtimeStateUncertain requires Pause or Resume to confirm the live
	// state before the manager can admit another snapshot.
	runtimeStateUncertain bool
	// stateRecoveryInFlight is true while a background recovery of the
	// uncertain runtime state is admitted for this sandbox, so at most one
	// recovery runs per sandbox. Tick sets it under Manager.mu together with
	// the m.bg admission, and the recovery clears it when it ends.
	stateRecoveryInFlight bool
	// snapshotPausedVM tracks a pause reported by the runtime until the new
	// record is saved. The visible record keeps its previous state and revision.
	snapshotPausedVM vmruntime.VM
	// vmExitPending is set when a confirmed VM exit could not be recorded
	// as DELETING. Tick retries the end until the record enters DELETING.
	vmExitPending bool
	// createCleanupTracked is set when the runtime failed to create this
	// sandbox. While its record is CREATING, the failed-create transition
	// still needs to be saved. The pending set tracks runtime cleanup even
	// if the record is dropped.
	createCleanupTracked bool
	// startupCleanupPending is set when the startup runtime Delete of a live
	// record failed, so the record stays live without a VM. Tick retries the
	// end before any TTL deadline until the terminal record is saved. The
	// flag outlives a successful runtime Delete, because a failed terminal
	// save must still be retried (without a second Delete, see stopped).
	// A CREATING record with a failed-create cleanup marker never sets it:
	// createCleanupTracked already drives its retry.
	startupCleanupPending bool
	// stopped is true once an end attempt stopped the VM and told the exec
	// tracker, so a retry after a later failure does not repeat them.
	stopped bool
	// endState preserves the selected terminal state once stopped is true.
	// The DELETING record already holds its end reason. A retry of only the
	// terminal save can replace LOST_ON_DEVICE and its state with a TTL end,
	// as commitEnd describes.
	endState       ownsandv1.SandboxState
	idleDirty      bool
	lastIdleReport time.Time
}

// withheldRecord pairs a revision of the current record with the record that
// the control plane may see instead of it.
type withheldRecord struct {
	// revision is the revision of sb.rec that the control plane must not see
	// as it is.
	revision uint64
	// published is the record that reports use meanwhile.
	published Record
	// cause tells why the current record is withheld.
	cause withholdCause
}

type withholdCause uint8

const (
	// withholdUnpublishedSave is a saved pause or resume that the maximum TTL
	// overtook. Only the end of the sandbox can supersede it.
	withholdUnpublishedSave withholdCause = iota
	// withholdFailedIdleSave is an idle deadline report whose record save
	// failed. The report retries it.
	withholdFailedIdleSave
)

// reportedRecordLocked returns the record that the control plane may see for
// sb. It is sb.rec, unless the current revision is withheld: then it is the
// record that withheld holds. A newer revision, such as
// the DELETING record of the end that took precedence, supersedes the withheld
// one without a reset, because the comparison uses the revision. The caller
// holds m.mu.
func (sb *sandbox) reportedRecordLocked() *Record {
	if w := sb.withheld; w != nil && sb.rec.Revision == w.revision {
		return &w.published
	}
	return &sb.rec
}

type cleanupSource uint8

const (
	cleanupFromInventory cleanupSource = iota
	cleanupFromFailedCreate
)

type cleanupAttempt struct {
	done chan struct{}
	err  error // Published by closing done.
}

type pendingSandboxCreate struct {
	receipts int
}

// Options configure a Manager.
type Options struct {
	Store   *store.Store
	Runtime vmruntime.Runtime
	Logger  *slog.Logger
	Now     func() time.Time
	// FreeDisk returns the free bytes of the state directory; nil uses
	// sysinfo.
	FreeDisk func() (int64, error)

	// removeIncompleteSnapshot lets tests fail startup cleanup on any host.
	removeIncompleteSnapshot func(path string) error
}

// Manager owns the sandboxes and snapshots of the device. It is safe for
// concurrent use.
type Manager struct {
	st *store.Store
	rt vmruntime.Runtime
	// pauser is rt when it implements the memory-state pause, or nil. Use it
	// for a new pause only while memoryPauseOffered is true; a saved state can
	// always be restored.
	pauser   vmruntime.MemoryStatePauser
	logger   *slog.Logger
	now      func() time.Time
	freeDisk func() (int64, error)

	mu sync.Mutex
	// memoryPauseOffered is the last result of the memory-state-pause check of
	// the runtime; see SetHypervisorChecks.
	memoryPauseOffered bool
	epoch              string
	sandboxes          map[string]*sandbox
	snapshots          map[string]*snapshot
	// pendingCreates holds validated create commands received before the
	// manager records their sandbox or rejects the commands.
	pendingCreates map[string]*pendingSandboxCreate
	// pending holds the snapshots with a received create command that has
	// not ended, by ID: the create waits for its sandbox or captures. They
	// are not necessarily in snapshots, so they are not usable and not
	// reported. See SnapshotCreateClaim.
	pending map[string]*pendingSnapshot
	// importLocks serializes the imports of one snapshot ID; see
	// LockSnapshotImport.
	importLocks map[string]*importLock
	// removing is the device-removal fence: RemoveAll sets it before it
	// waits for the running snapshot imports and wipes the local data, and
	// nothing clears it, because the removal notice is final (a failed
	// removal retries in the same process or after a restart that sets the
	// fence again). While it is set, fresh creates, ordinary deletes,
	// periodic sandbox ends, pauses, resumes, snapshot captures and snapshot
	// imports cannot start. imports counts the imports that passed
	// BeginSnapshotImport and have yet to end.
	// importsDrained is closed and cleared when the count reaches zero
	// while RemoveAll waits for it.
	removing bool
	// removalStarted closes with the fence and wakes RUNNING commit retries.
	removalStarted chan struct{}
	imports        int
	importsDrained chan struct{}
	limits         *ownsandv1.DeviceLimits
	reports        map[uint64]map[string]uint64
	outbox         Outbox
	execs          ExecTracker
	gate           CreateGate
	closed         bool
	// cleanupPending holds IDs whose runtime files still need cleanup. The
	// source determines whether cleanup must also clear a durable marker.
	cleanupPending  map[string]cleanupSource
	cleanupInFlight map[string]*cleanupAttempt
	// retained holds the allocations of pending failed creates, whose VMs
	// may still run. finishCleanupLocked releases them.
	retained map[string]allocation
	// recordRemovals holds acknowledged terminal IDs whose record files
	// could not be removed. A successful save for the ID cancels the retry.
	recordRemovals map[string]struct{}
	// runningAttempts and runningBackoff bound the retries of the first
	// RUNNING commit of a create; see publishRunning. Tests override them.
	runningAttempts int
	runningBackoff  time.Duration
	// onRunningCommitFailed is a test hook that publishRunning calls after
	// a failed RUNNING commit, before it waits for the next attempt.
	onRunningCommitFailed func(attempt int, willRetry bool)
	// afterRunningSave is a test hook that publishRunning calls under m.mu
	// after the RUNNING record is saved and before the deadline check. It must
	// not call the Manager.
	afterRunningSave func()
	// afterExitWatcherAdmitted is a test hook that watchVM calls after it
	// joined bg, so that Close waits for it. Set it before the VM exits.
	afterExitWatcherAdmitted func()
	// beforeEndCommit is a test hook called after claiming the end and before recording it.
	beforeEndCommit func()
	// beforeIdleReports is a test hook that Tick calls after it collected the
	// pending idle reports and released mu, before it publishes them.
	beforeIdleReports func([]idleReport)
	// beforeSnapshotCapture is a test hook called before the manager marks
	// a capture as started, while the source sandbox command lock is held.
	beforeSnapshotCapture func()
	// afterSnapshotPauseSave is a test hook called with m.mu held after the
	// record of a snapshot-induced pause was saved and before the manager
	// rechecks the deadlines and publishes it.
	afterSnapshotPauseSave func()
	// afterPauseResumeSave is a test hook called with m.mu held after the
	// attempt to save the record of a pause or resume and before the manager
	// rechecks the VM and the deadlines and publishes it. It must not call the
	// Manager.
	afterPauseResumeSave func()
	// Snapshot tests can pause admission or publication, fail removal, or
	// observe import lock contention.
	hookMu                sync.Mutex
	afterSnapshotLookup   func(id string)
	beforeSnapshotPublish func(id string)
	removalHook           func(id string) error
	importWaiterHook      func(id string)
	// bg tracks the background sandbox ends (TTL expiries and unexpected
	// VM exits) and the runtime-state recoveries. Add is called only under
	// mu while closed is false, so that Close can wait for them.
	bg sync.WaitGroup
}

// Close stops recording VM ends and starting TTL ends, and waits for the
// ends that already run, so that no record is written after Close
// returns. The agent calls it when it shuts down: its VMs end with the
// process, and the next start reconciles the records.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	m.bg.Wait()
}

// New loads the records, creates a state epoch when the state directory
// was lost or reset, and reconciles the records with the VMs that the
// runtime still runs.
func New(ctx context.Context, opts Options) (*Manager, error) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.FreeDisk == nil {
		dir := opts.Store.Dir()
		opts.FreeDisk = func() (int64, error) { return sysinfo.FreeDiskBytes(dir) }
	}
	m := &Manager{
		st: opts.Store, rt: opts.Runtime, logger: opts.Logger, now: opts.Now, freeDisk: opts.FreeDisk,
		runningAttempts: DefaultRunningAttempts, runningBackoff: DefaultRunningBackoff,
		sandboxes: map[string]*sandbox{}, snapshots: map[string]*snapshot{}, pending: map[string]*pendingSnapshot{}, cleanupPending: map[string]cleanupSource{}, cleanupInFlight: map[string]*cleanupAttempt{}, retained: map[string]allocation{}, importLocks: map[string]*importLock{}, reports: map[uint64]map[string]uint64{},
		recordRemovals: make(map[string]struct{}),
		removalStarted: make(chan struct{}),
	}
	if pauser, ok := opts.Runtime.(vmruntime.MemoryStatePauser); ok {
		m.pauser = pauser
		m.memoryPauseOffered = vmruntime.OffersMemoryStatePause(opts.Runtime.Capabilities(ctx).Checks)
	}
	agentState, err := m.st.UpdateAgent(func(a *store.AgentState) error {
		if a.StateEpoch == "" {
			epoch, err := uuidv7.NewString()
			if err != nil {
				return err
			}
			a.StateEpoch = epoch
			a.RevisionCounter = 0
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("sandboxes: load agent state: %w", err)
	}
	m.epoch = agentState.StateEpoch
	if l := agentState.Limits; l != nil {
		m.limits = &ownsandv1.DeviceLimits{VcpuCount: l.VCPUCount, MemoryMib: l.MemoryMiB, DiskGib: l.DiskGiB, VcpuOvercommitPercent: l.VCPUOvercommitPercent}
	}
	if err := m.st.LoadSandboxes(func(data []byte) error {
		var rec Record
		if err := json.Unmarshal(data, &rec); err != nil {
			return err
		}
		m.sandboxes[rec.SandboxID] = &sandbox{rec: rec, savedIdleDeadline: rec.IdleDeadline}
		return nil
	}); err != nil {
		return nil, err
	}
	cleanups, err := m.st.LoadSandboxCleanups()
	if err != nil {
		return nil, fmt.Errorf("sandboxes: load pending cleanups: %w", err)
	}
	for _, id := range cleanups {
		m.cleanupPending[id] = cleanupFromFailedCreate
		if err := m.restoreAllocation(id); err != nil {
			return nil, fmt.Errorf("sandboxes: load pending cleanup %s: %w", id, err)
		}
		if sb := m.sandboxes[id]; sb != nil && sb.rec.State == ownsandv1.SandboxState_SANDBOX_STATE_CREATING {
			sb.createCleanupTracked = true
		}
	}
	if opts.removeIncompleteSnapshot == nil {
		opts.removeIncompleteSnapshot = fsutil.RemoveAll
	}
	if err := m.loadSnapshots(opts.removeIncompleteSnapshot); err != nil {
		return nil, err
	}
	if err := m.reconcile(ctx); err != nil {
		return nil, err
	}
	m.removeStaleSandboxFiles()
	return m, nil
}

// SetOutbox sets the agent channel outbox.
func (m *Manager) SetOutbox(o Outbox) { m.mu.Lock(); m.outbox = o; m.mu.Unlock() }

// SetExecTracker sets the exec bookkeeping.
func (m *Manager) SetExecTracker(e ExecTracker) { m.mu.Lock(); m.execs = e; m.mu.Unlock() }

// SetCreateGate sets the gate of the update flow.
func (m *Manager) SetCreateGate(g CreateGate) { m.mu.Lock(); m.gate = g; m.mu.Unlock() }

// Epoch returns the state epoch.
func (m *Manager) Epoch() string { return m.epoch }

func (m *Manager) get(id string) (*sandbox, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sb, ok := m.sandboxes[id]
	return sb, ok
}

// State returns the state of a sandbox.
func (m *Manager) State(id string) (ownsandv1.SandboxState, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sb, ok := m.sandboxes[id]
	if !ok {
		return ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED, false
	}
	return sb.rec.State, true
}

// WithRunning calls fn under m.mu when the sandbox is RUNNING, has a VM,
// and is neither being paused to disk nor ending. It reports whether it called fn. Every end path sets
// sb.ending under m.mu before it notifies the exec tracker, so an exec that
// registers in fn is visible to that notification, and an exec that comes
// later sees the end and is refused. fn must not call the Manager. It may take
// the exec tracker's lock: Tick already calls the tracker under m.mu, and
// the tracker never calls the Manager while it holds that lock.
func (m *Manager) WithRunning(id string, fn func()) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.runningSandboxLocked(id) == nil {
		return false
	}
	fn()
	return true
}

func (m *Manager) runningSandboxLocked(id string) *sandbox {
	sb := m.sandboxes[id]
	if sb == nil || sb.ending || sb.vm == nil || sb.savingState || sb.snapshotPausedVM != nil || sb.rec.State != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		return nil
	}
	return sb
}

// Guest returns the guest helper client of a sandbox with a VM.
func (m *Manager) Guest(id string) (*guestclient.Client, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sb, ok := m.sandboxes[id]
	if !ok || sb.guest == nil {
		return nil, false
	}
	return sb.guest, true
}

// GuestForExecStart checks deadlines and returns the guest for a start request.
// On the first attempt, markStarted records the start in the exec tracker and
// the manager renews the idle deadline, both under the same lock as Tick.
// Retries pass a nil markStarted and still check whether they can start.
func (m *Manager) GuestForExecStart(id string, markStarted func()) (*guestclient.Client, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sb := m.runningSandboxLocked(id)
	if m.closed || m.removing || sb == nil || sb.guest == nil || vmExited(sb.vm) {
		return nil, false
	}
	now := m.now()
	if deadlinePassed(sb.rec.MaxDeadline, now) ||
		(deadlinePassed(sb.rec.IdleDeadline, now) && (m.execs == nil || !m.execs.HasRunningExec(id))) {
		return nil, false
	}
	if markStarted != nil {
		markStarted()
		sb.rec.IdleDeadline = now.Add(sb.rec.IdleTTL)
		sb.idleDirty = true
	}
	return sb.guest, true
}

// Touch moves the idle deadline of a running sandbox with a VM to now plus
// its idle TTL. A VM that signaled its exit no longer renews the deadline.
func (m *Manager) Touch(id string) {
	m.touch(id, false)
}

// TouchFile is Touch for a file operation. A file operation that reaches
// the sandbox after its idle deadline elapsed does not renew the deadline
// unless an exec is running, so the next Tick ends the sandbox with
// IDLE_TTL_EXPIRED, as it does when no file operation happens. Activity before
// the deadline renews it as usual.
func (m *Manager) TouchFile(id string) {
	m.touch(id, true)
}

func (m *Manager) touch(id string, keepElapsed bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sb, ok := m.sandboxes[id]
	if !ok || sb.vm == nil || sb.snapshotPausedVM != nil || sb.rec.State != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING || vmExited(sb.vm) {
		return
	}
	now := m.now()
	if keepElapsed && !now.Before(sb.rec.IdleDeadline) && (m.execs == nil || !m.execs.HasRunningExec(sb.rec.SandboxID)) {
		// A running exec keeps the sandbox active, so only a deadline
		// without one stays elapsed for the next Tick.
		return
	}
	sb.rec.IdleDeadline = now.Add(sb.rec.IdleTTL)
	sb.idleDirty = true
}

// DiskSetupCompleteSandboxIDs lists, in ascending order, the base-image
// sandboxes that are still CREATING in the published state but whose runtime
// create has returned, so the runtime finished their disk setup. A free-disk
// sample that the agent takes after this call already accounts for those
// disks; the capability report sends the list together with the sample so
// that the control plane can stop deducting those reservations. A sandbox
// whose runtime create is still running, and a create from a snapshot (the
// snapshot clone is outside this accounting), is not listed.
func (m *Manager) DiskSetupCompleteSandboxIDs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.diskSetupCompleteLocked()
}

// diskSetupCompleteLocked is DiskSetupCompleteSandboxIDs for a caller that
// holds m.mu.
func (m *Manager) diskSetupCompleteLocked() []string {
	var ids []string
	for id, sb := range m.sandboxes {
		if sb.vm != nil && sb.rec.SnapshotID == "" && sb.rec.State == ownsandv1.SandboxState_SANDBOX_STATE_CREATING {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// SetLimits records the device limits of a configuration message.
func (m *Manager) SetLimits(l *ownsandv1.DeviceLimits) {
	if l == nil {
		return
	}
	m.mu.Lock()
	m.limits = l
	m.mu.Unlock()
	if _, err := m.st.UpdateAgent(func(a *store.AgentState) error {
		a.Limits = &store.Limits{VCPUCount: l.GetVcpuCount(), MemoryMiB: l.GetMemoryMib(), DiskGiB: l.GetDiskGib(), VCPUOvercommitPercent: l.GetVcpuOvercommitPercent()}
		return nil
	}); err != nil {
		m.logger.Warn("persist device limits failed", "error", err)
	}
}

// Busy reports whether a sandbox is creating, running or paused in memory, or is
// deleting with a VM stop that has not been confirmed; an update installs
// only when not busy. A paused sandbox with a saved memory state is idle: it has no
// VM and the next agent process registers it again. CreateGate.BeginStateTransfer keeps
// an installation from starting during its restore or snapshot. A DELETING record whose runtime Delete is still running
// or failed (sb.stopped is false) may still have a live VM, so it keeps the
// agent busy until a Delete returns nil or startup reconciliation ends the
// record. Pending runtime cleanup also keeps the agent busy, even after
// acknowledgement drops a terminal record. The updater tracks snapshot
// transfer reservations separately.
func (m *Manager) Busy() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.cleanupPending) != 0 {
		return true
	}
	for _, sb := range m.sandboxes {
		switch sb.rec.State {
		case ownsandv1.SandboxState_SANDBOX_STATE_CREATING, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING:
			return true
		case ownsandv1.SandboxState_SANDBOX_STATE_PAUSED:
			if !sb.rec.MemoryStateSaved || sb.vm != nil || sb.restoring || sb.pauseResumeSavePending {
				return true
			}
		case ownsandv1.SandboxState_SANDBOX_STATE_DELETING:
			if !sb.stopped {
				return true
			}
		}
	}
	return false
}
