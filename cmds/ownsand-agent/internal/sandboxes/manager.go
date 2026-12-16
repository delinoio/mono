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
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sysinfo"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/ownsand/validate"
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
// installs or while the running version is revoked.
type CreateGate interface {
	BeginCreate() (release func(), err error)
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
	// captureCancel cancels the snapshot capture in progress. It is set
	// under Manager.mu while the capture holds cmdMu, and cleared when the
	// capture ends. Tick calls it when the maximum TTL expires.
	captureCancel context.CancelFunc
	// ending is true while the agent itself stops the VM.
	ending bool
	// createExpiryClaimed records that Tick owns the expiry of a create.
	// The command reports progress while Tick waits for the command lock.
	createExpiryClaimed bool
	// pauseResumeSavePending tracks an unsaved runtime move independently
	// of whether the control plane acknowledged the record.
	pauseResumeSavePending bool
	// withheld is set when updateIfRecheck saved a pause or resume that it
	// did not publish, because the maximum TTL passed during the save. It
	// holds the last record that the control plane received. The saved record
	// stays unpublished until the end that took precedence supersedes it, so
	// every report to the control plane uses reportedRecordLocked.
	withheld *withheldRecord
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
	// The DELETING record already holds its end reason.
	endState       ownsandv1.SandboxState
	idleDirty      bool
	lastIdleReport time.Time
}

// withheldRecord pairs an unpublished saved revision with the last record that
// the control plane received for the same sandbox.
type withheldRecord struct {
	// revision is the revision of the saved record that was not published.
	revision uint64
	// published is the record as the control plane last saw it.
	published Record
}

// reportedRecordLocked returns the record that the control plane may see for
// sb. It is sb.rec, unless the current revision was saved without being
// published: then it is the last published record. A newer revision, such as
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
	st       *store.Store
	rt       vmruntime.Runtime
	logger   *slog.Logger
	now      func() time.Time
	freeDisk func() (int64, error)

	mu        sync.Mutex
	epoch     string
	sandboxes map[string]*sandbox
	snapshots map[string]*snapshot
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
	// record of a pause or resume was saved and before the manager rechecks
	// the deadlines and publishes it. It must not call the Manager.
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
		sandboxes: map[string]*sandbox{}, snapshots: map[string]*snapshot{}, pending: map[string]*pendingSnapshot{}, cleanupPending: map[string]cleanupSource{}, cleanupInFlight: map[string]*cleanupAttempt{}, importLocks: map[string]*importLock{}, reports: map[uint64]map[string]uint64{},
		recordRemovals: make(map[string]struct{}),
		removalStarted: make(chan struct{}),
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
		m.sandboxes[rec.SandboxID] = &sandbox{rec: rec}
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

// reconcile handles records whose VM is gone after an agent restart: every
// VM is bound to the agent process, so a record in creating, running or
// paused state has lost its VM. A passed TTL wins over LOST_ON_DEVICE. VMs
// that survived (a failed binding) are stopped. The runtime also removes the
// files of every live record before the record ends, because a lost VM
// leaves its directory and disk on the device. If removal fails, the record
// stays live. The next start or TTL tick can retry removal. A recovered
// failed create can also retry its terminal save and cleanup on a tick.
func (m *Manager) reconcile(ctx context.Context) error {
	running, err := m.rt.Running(ctx)
	if err != nil {
		return fmt.Errorf("sandboxes: list runtime VMs: %w", err)
	}
	// cleaned records the result of each startup Delete.
	cleaned := map[string]bool{}
	for _, id := range running {
		m.logger.Warn("stopping a VM that outlived its agent process", "sandbox_id", id)
		if err := m.rt.Delete(ctx, id); err != nil {
			m.logger.Error("stop surviving VM failed", "sandbox_id", id, "error", err)
			cleaned[id] = false
			if sb := m.sandboxes[id]; sb == nil || !sb.rec.Live() {
				if _, pending := m.cleanupPending[id]; !pending {
					m.cleanupPending[id] = cleanupFromInventory
				}
			}
			continue
		}
		cleaned[id] = true
	}
	for _, sb := range m.sandboxes {
		if !sb.rec.Live() {
			continue
		}
		id := sb.rec.SandboxID
		if !cleaned[id] {
			// Delete is idempotent: it removes the runtime files of a
			// sandbox whose VM is already gone.
			if err := m.rt.Delete(ctx, id); err != nil {
				m.logger.Error("remove runtime files at startup failed; the record stays live for a retry", "sandbox_id", id, "error", err)
				// Tick retries the end before a TTL deadline. A tracked
				// failed create keeps its own retry in Tick.
				sb.startupCleanupPending = !sb.createCleanupTracked
				continue
			}
			cleaned[id] = true
		}
		// Read the clock per record, after its cleanup: an earlier
		// record's blocked Delete can let this record's TTL pass.
		reason := sb.rec.endReasonAt(m.now())
		switch {
		case reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED:
		case sb.rec.State == ownsandv1.SandboxState_SANDBOX_STATE_DELETING:
			// A failed end attempt recorded the reason that determines
			// the terminal state.
			reason = sb.rec.EndReason
		case sb.createCleanupTracked:
			reason = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED
		default:
			reason = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE
		}
		state := finalStateFor(reason)
		m.logger.Info("sandbox ended while the agent was stopped", "sandbox_id", id, "state", state.String(), "end_reason", reason.String())
		if err := m.commitLocked(&sb.rec, func(r *Record) {
			r.State = state
			r.EndReason = reason
		}); err != nil {
			return err
		}
		if _, pending := m.cleanupPending[id]; !pending {
			// The runtime confirmed the startup Delete and no durable
			// marker tracks this ID. Remember the result in memory until
			// the record is released, so a removal before the terminal
			// acknowledgement does not repeat the Delete. A pending marker
			// keeps its own bookkeeping: finishCleanupLocked sets the flag
			// after the marker clears. The memory is not durable; a further
			// restart deletes again.
			sb.stopped = true
		}
	}
	// Live records own their deletion. Reuse its result once the record is
	// terminal. For an ID that inventory did not list, Delete can still
	// remove files that the old process left behind.
	for id := range m.cleanupPending {
		if sb := m.sandboxes[id]; sb != nil && sb.rec.Live() {
			continue
		}
		success, attempted := cleaned[id]
		if !attempted {
			if err := m.rt.Delete(ctx, id); err != nil {
				m.logger.Warn("sandbox cleanup at startup failed", "sandbox_id", id, "error", err)
				continue
			}
			success = true
		}
		if success {
			if err := m.finishCleanupLocked(id); err != nil {
				m.logger.Warn("sandbox cleanup at startup incomplete", "sandbox_id", id, "error", err)
			}
		}
	}
	return nil
}

// finalStateFor derives the terminal state from the end reason retained in
// DELETING across cleanup retries, including after an agent restart.
// CREATE_FAILED and LOST_ON_DEVICE end as FAILED. Other reasons end as DELETED.
func finalStateFor(reason ownsandv1.SandboxEndReason) ownsandv1.SandboxState {
	switch reason {
	case ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED,
		ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE:
		return ownsandv1.SandboxState_SANDBOX_STATE_FAILED
	default:
		return ownsandv1.SandboxState_SANDBOX_STATE_DELETED
	}
}

// nextRevision persists and returns the next revision counter.
func (m *Manager) nextRevision() (uint64, error) {
	st, err := m.st.UpdateAgent(func(a *store.AgentState) error {
		a.RevisionCounter++
		return nil
	})
	if err != nil {
		return 0, err
	}
	return st.RevisionCounter, nil
}

// commitLocked applies change to the record with a new revision and saves
// it. The caller holds m.mu or has exclusive access.
func (m *Manager) commitLocked(rec *Record, change func(*Record)) error {
	_, err := m.commitRecordLocked(rec, change)
	return err
}

type recordCommitStage string

const (
	recordCommitRevision recordCommitStage = "revision"
	recordCommitSave     recordCommitStage = "save"
)

func (m *Manager) commitRecordLocked(rec *Record, change func(*Record)) (recordCommitStage, error) {
	rev, err := m.nextRevision()
	if err != nil {
		return recordCommitRevision, fmt.Errorf("sandboxes: persist revision: %w", err)
	}
	change(rec)
	rec.Revision = rev
	rec.Acked = false
	if err := m.saveRecordLocked(rec); err != nil {
		return recordCommitSave, err
	}
	return "", nil
}

func (m *Manager) saveRecordLocked(rec *Record) error {
	if err := m.st.SaveSandbox(rec.SandboxID, rec); err != nil {
		return fmt.Errorf("sandboxes: save record: %w", err)
	}
	delete(m.recordRemovals, rec.SandboxID)
	return nil
}

// errSandboxGone reports that updateIf skipped a stale sandbox: its guard
// rejected the sandbox, so nothing was committed or sent.
var errSandboxGone = errors.New("sandboxes: sandbox is gone or no longer live")

// updateIf commits and sends a sandbox update when the guard accepts under
// m.mu. When the guard rejects, updateIf commits nothing and returns
// errSandboxGone. A caller can use the guard to verify that the sandbox is
// still the one in m.sandboxes, so it cannot recreate a dropped record.
func (m *Manager) updateIf(sb *sandbox, guard func() bool, change func(*Record)) (*ownsandv1.SandboxStateEntry, error) {
	return m.updateIfRecheck(sb, guard, false, change)
}

// updateIfRechecked is updateIf for a change that must not publish after the
// guard stopped holding while the record was saved. The guard depends on the
// clock, which moves while the store writes under m.mu. When the guard no
// longer accepts after a successful save, updateIfRechecked sends no update
// and returns errSandboxGone. The saved record stays unpublished, so that the
// end that took precedence supersedes it with a newer revision.
func (m *Manager) updateIfRechecked(sb *sandbox, guard func() bool, change func(*Record)) (*ownsandv1.SandboxStateEntry, error) {
	return m.updateIfRecheck(sb, guard, true, change)
}

func (m *Manager) updateIfRecheck(sb *sandbox, guard func() bool, recheck bool, change func(*Record)) (*ownsandv1.SandboxStateEntry, error) {
	m.mu.Lock()
	if !guard() {
		m.mu.Unlock()
		return nil, errSandboxGone
	}
	before := sb.rec.State
	published := *sb.reportedRecordLocked()
	err := m.commitLocked(&sb.rec, change)
	if err == nil {
		if recheck {
			if m.afterPauseResumeSave != nil {
				m.afterPauseResumeSave()
			}
			if !guard() {
				// Keep pauseResumeSavePending as the change set it: the
				// saved record is not published, and the Tick that ends the
				// sandbox does not save it again. Reports to the control
				// plane keep the last published record until that end
				// commits a newer revision.
				sb.withheld = &withheldRecord{revision: sb.rec.Revision, published: published}
				m.mu.Unlock()
				return nil, errSandboxGone
			}
		}
		sb.pauseResumeSavePending = false
	}
	entry := sb.rec.Entry(m.epoch)
	outbox := m.outbox
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	m.sendUpdate(outbox, before, entry)
	return entry, nil
}

func (m *Manager) sendUpdate(outbox Outbox, before ownsandv1.SandboxState, entry *ownsandv1.SandboxStateEntry) {
	if before != entry.GetState() {
		m.logger.Info("sandbox state changed", "sandbox_id", entry.GetSandboxId(), "state", entry.GetState().String(), "end_reason", entry.GetEndReason().String(), "revision", entry.GetRevision().GetCounter())
	}
	if outbox != nil {
		outbox.SendSandboxUpdate(entry)
	}
}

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
// and is not ending. It reports whether it called fn. Every end path sets
// sb.ending under m.mu before it notifies the exec tracker, so an exec that
// registers in fn is visible to that notification, and an exec that comes
// later sees the end and is refused. fn must not call the Manager. It may take
// the exec tracker's lock: Tick already calls the tracker under m.mu, and
// the tracker never calls the Manager while it holds that lock.
func (m *Manager) WithRunning(id string, fn func()) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	sb, ok := m.sandboxes[id]
	if !ok || sb.ending || sb.vm == nil || sb.snapshotPausedVM != nil || sb.rec.State != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		return false
	}
	fn()
	return true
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

// Touch moves the idle deadline of a running sandbox with a VM to now plus
// its idle TTL. Exec start, exec end and resume use it.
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
	if !ok || sb.vm == nil || sb.snapshotPausedVM != nil || sb.rec.State != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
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

// Busy reports whether a sandbox is creating, running or paused, or is
// deleting with a VM stop that has not been confirmed; an update installs
// only when not busy. A DELETING record whose runtime Delete is still running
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
		case ownsandv1.SandboxState_SANDBOX_STATE_CREATING, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED:
			return true
		case ownsandv1.SandboxState_SANDBOX_STATE_DELETING:
			if !sb.stopped {
				return true
			}
		}
	}
	return false
}

// checkLimitsLocked checks a create against the stricter of the command's
// limits and the last configuration, as a second check after the
// scheduler.
func (m *Manager) checkLimitsLocked(cmd *ownsandv1.CreateSandboxCommand) error {
	commandLimits, currentLimits := cmd.GetLimits(), m.limits
	if commandLimits == nil {
		commandLimits = currentLimits
	}
	if commandLimits == nil {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "device limits are unknown")
	}
	if currentLimits == nil {
		currentLimits = commandLimits
	}
	res := cmd.GetResources()
	if res.GetVcpuCount() > min(commandLimits.GetVcpuCount(), currentLimits.GetVcpuCount()) {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "sandbox vCPU count exceeds the device vCPU limit")
	}
	kind := m.rt.Kind()
	remainingMemory := uint64(max(0, min(commandLimits.GetMemoryMib(), currentLimits.GetMemoryMib())))
	var vcpu, disk int64
	macos := 0
	for _, sb := range m.sandboxes {
		if !sb.rec.Live() {
			continue
		}
		vcpu += int64(sb.rec.VCPUCount)
		// Clamp the remaining budget to zero. Any positive request will
		// fail the memory check once the existing VMs use the full budget.
		remainingMemory -= min(remainingMemory, vmruntime.EffectiveMemoryMiB(kind, sb.rec.MemoryMiB))
		disk += sb.rec.DiskGiB
		if sb.rec.GuestOS == ownsandv1.GuestOs_GUEST_OS_MACOS {
			macos++
		}
	}
	aggregateVCPULimit := min(validate.EffectiveVCPULimit(commandLimits), validate.EffectiveVCPULimit(currentLimits))
	switch {
	case vcpu+int64(res.GetVcpuCount()) > aggregateVCPULimit:
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, "device vCPU limit reached")
	case vmruntime.EffectiveMemoryMiB(kind, res.GetMemoryMib()) > remainingMemory:
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, "device memory limit reached")
	case disk+res.GetDiskGib() > min(commandLimits.GetDiskGib(), currentLimits.GetDiskGib()):
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, "device disk limit reached")
	case cmd.GetGuestOs() == ownsandv1.GuestOs_GUEST_OS_MACOS && macos >= MaxMacOSGuests:
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, "two macOS guests already run")
	}
	if free, err := m.freeDisk(); err == nil && free < res.GetDiskGib()<<30 {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, "free disk of the state directory does not fit the sandbox disk")
	}
	return nil
}

func validateCreate(cmd *ownsandv1.CreateSandboxCommand) error {
	if err := validate.UUIDv7("sandbox_id", cmd.GetSandboxId()); err != nil {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "%v", err)
	}
	if err := validate.Resources(cmd.GetResources()); err != nil {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "%v", err)
	}
	if err := validate.TTL(cmd.GetIdleTtl(), cmd.GetMaxTtl()); err != nil {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "%v", err)
	}
	if cmd.GetMaxDeadline() == nil || cmd.GetMaxDeadline().CheckValid() != nil {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "max_deadline is required")
	}
	switch cmd.GetNetworkMode() {
	case ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND, ownsandv1.NetworkMode_NETWORK_MODE_NONE:
	default:
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "network_mode is required")
	}
	if cmd.GetGuestOs() == ownsandv1.GuestOs_GUEST_OS_UNSPECIFIED {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "guest_os is required")
	}
	if cmd.GetSource() == nil {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "source is required")
	}
	return nil
}

// existingCreateLocked handles a create for an id that already has a record.
// found is false when the id is unknown. A deleted or terminal record yields a
// failed-precondition error except for a maximum TTL end. A live record
// or maximum TTL end yields its current entry. The caller must hold m.mu.
func (m *Manager) existingCreateLocked(id string) (entry *ownsandv1.SandboxStateEntry, err error, found bool) {
	sb, ok := m.sandboxes[id]
	if !ok {
		if _, pending := m.cleanupPending[id]; pending {
			return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "sandbox cleanup is pending"), true
		}
		return nil, nil, false
	}
	entry = sb.rec.Entry(m.epoch)
	if sb.rec.EndReason == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
		return entry, nil, true
	}
	if sb.rec.DeleteMarker || sb.rec.Terminal() {
		return entry, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "sandbox was deleted before its create"), true
	}
	return entry, nil, true
}

// Create runs a create command. It returns the sandbox entry and, when the
// create was rejected or failed, an error.
func (m *Manager) Create(ctx context.Context, cmd *ownsandv1.CreateSandboxCommand) (*ownsandv1.SandboxStateEntry, error) {
	return m.ReceiveCreate(cmd)(ctx)
}

// ReceiveCreate records a valid create in receive order and returns its
// worker. The receipt only affects state reports. The worker still checks
// admission before saving a sandbox or starting a VM.
func (m *Manager) ReceiveCreate(cmd *ownsandv1.CreateSandboxCommand) func(context.Context) (*ownsandv1.SandboxStateEntry, error) {
	if err := validateCreate(cmd); err != nil {
		return func(context.Context) (*ownsandv1.SandboxStateEntry, error) { return nil, err }
	}
	id := cmd.GetSandboxId()
	m.mu.Lock()
	var pending *pendingSandboxCreate
	if _, cleanup := m.cleanupPending[id]; !cleanup && !m.removing && m.sandboxes[id] == nil {
		if m.pendingCreates == nil {
			m.pendingCreates = make(map[string]*pendingSandboxCreate)
		}
		pending = m.pendingCreates[id]
		if pending == nil {
			pending = &pendingSandboxCreate{}
			m.pendingCreates[id] = pending
		}
		pending.receipts++
	}
	m.mu.Unlock()
	return func(ctx context.Context) (*ownsandv1.SandboxStateEntry, error) {
		if pending != nil {
			defer m.releaseCreateReceipt(id, pending)
		}
		return m.create(ctx, cmd)
	}
}

func (m *Manager) releaseCreateReceipt(id string, pending *pendingSandboxCreate) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// A record may already have replaced this receipt. In that case its
	// worker must leave any newer receipt for the same ID alone.
	if m.pendingCreates[id] == pending {
		pending.receipts--
		if pending.receipts == 0 {
			delete(m.pendingCreates, id)
		}
	}
}

func (m *Manager) create(ctx context.Context, cmd *ownsandv1.CreateSandboxCommand) (*ownsandv1.SandboxStateEntry, error) {
	id := cmd.GetSandboxId()
	deadline := cmd.GetMaxDeadline().AsTime()
	m.mu.Lock()
	if entry, err, found := m.existingCreateLocked(id); found {
		m.mu.Unlock()
		return entry, err
	}
	gate := m.gate
	m.mu.Unlock()
	release := func() {}
	expired := !m.now().Before(deadline)
	if gate != nil && !expired {
		r, err := gate.BeginCreate()
		if err != nil {
			return nil, err
		}
		release = r
	}
	defer release()

	m.mu.Lock()
	// The gate may block with m.mu released, so a concurrent delete (marker or
	// terminal record) or a duplicate create may have recorded this id. Repeat
	// the existence check before any limit check, record write or VM start.
	if entry, err, found := m.existingCreateLocked(id); found {
		m.mu.Unlock()
		return entry, err
	}
	// Removal sets the fence under m.mu before it takes the inventory.
	// Hold the lock through registration so removal can find every create
	// admitted before the fence.
	if m.removing {
		m.mu.Unlock()
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "device removal is in progress")
	}
	expired = expired || !m.now().Before(deadline)
	if !expired {
		if err := m.checkLimitsLocked(cmd); err != nil {
			m.mu.Unlock()
			return nil, err
		}
	}
	spec := vmruntime.Spec{
		SandboxID:            id,
		Dir:                  m.st.Path(store.VMsDir, id),
		Resources:            cmd.GetResources(),
		NetworkMode:          cmd.GetNetworkMode(),
		GuestOS:              cmd.GetGuestOs(),
		MemoryRestoreAllowed: cmd.GetMemoryRestoreAllowed(),
	}
	var snapshotID string
	switch src := cmd.GetSource().(type) {
	case *ownsandv1.CreateSandboxCommand_BaseImage:
		spec.BaseImage = src.BaseImage
	case *ownsandv1.CreateSandboxCommand_SnapshotId:
		snapshotID = src.SnapshotId
		if expired {
			break
		}
		snap, ok := m.snapshots[src.SnapshotId]
		if !ok || !snap.usable() {
			m.mu.Unlock()
			return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "snapshot is not ready on this device")
		}
		spec.Snapshot = &vmruntime.SnapshotSource{SnapshotID: src.SnapshotId, Dir: snap.dir, HasMemoryState: snap.rec.HasMemoryState, Resources: snap.resources()}
		// The create reads the snapshot content; a snapshot delete waits.
		snap.users++
		defer m.snapshotReleaser(snap)()
	}
	now := m.now()
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sb := &sandbox{createCancel: cancel, rec: Record{
		SandboxID:   id,
		State:       ownsandv1.SandboxState_SANDBOX_STATE_CREATING,
		VCPUCount:   cmd.GetResources().GetVcpuCount(),
		MemoryMiB:   cmd.GetResources().GetMemoryMib(),
		DiskGiB:     cmd.GetResources().GetDiskGib(),
		NetworkMode: cmd.GetNetworkMode(),
		GuestOS:     cmd.GetGuestOs(),
		BaseImage:   spec.BaseImage,
		CreateTime:  now,
		MaxDeadline: deadline,
		IdleTTL:     cmd.GetIdleTtl().AsDuration(),
	}}
	// The control plane reserved the sandbox at cmd.create_time with an idle
	// deadline of create_time + idle_ttl. Remember it for the first RUNNING
	// publication without enforcing it while the sandbox is CREATING.
	if ct := cmd.GetCreateTime(); ct.IsValid() && sb.rec.IdleTTL > 0 {
		sb.rec.InitialIdleDeadline = ct.AsTime().Add(sb.rec.IdleTTL)
	}
	sb.rec.SnapshotID = snapshotID
	if expired || !now.Before(deadline) {
		sb.rec.State = ownsandv1.SandboxState_SANDBOX_STATE_DELETED
		sb.rec.EndReason = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED
	}
	sb.cmdMu.Lock()
	defer sb.cmdMu.Unlock()
	m.sandboxes[id] = sb
	err := m.commitLocked(&sb.rec, func(*Record) {})
	if err != nil {
		// The record was never saved and no VM exists yet. Unpublish the
		// in-memory sandbox so that it does not count against the limits,
		// keep the agent busy or appear in state reports, and so that a
		// retry of the same command can create the sandbox.
		delete(m.sandboxes, id)
	} else {
		delete(m.pendingCreates, id)
	}
	outbox := m.outbox
	entry := sb.rec.Entry(m.epoch)
	m.mu.Unlock()
	if err != nil {
		m.logger.Error("sandbox record failed", "sandbox_id", id, "error", err)
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "agent could not record the sandbox")
	}
	if entry.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		m.sendUpdate(outbox, ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED, entry)
		return entry, nil
	}
	if outbox != nil {
		outbox.SendSandboxUpdate(entry)
	}
	m.logger.Info("sandbox creating", "sandbox_id", id, "vcpu_count", sb.rec.VCPUCount, "memory_mib", sb.rec.MemoryMiB, "disk_gib", sb.rec.DiskGiB, "network_mode", sb.rec.NetworkMode.String())

	if !m.now().Before(deadline) {
		return m.endExpiredCreate(sb, false)
	}
	vm, err := m.rt.Create(cctx, spec)
	if err != nil {
		m.logger.Warn("sandbox create failed", "sandbox_id", id, "error", err)
		m.mu.Lock()
		if m.removing || sb.ending || sb.rec.State != ownsandv1.SandboxState_SANDBOX_STATE_CREATING {
			// The operation that took over the sandbox handles its end.
			entry, err := m.interruptedCreateLocked(sb)
			m.mu.Unlock()
			return entry, err
		}
		if !m.now().Before(deadline) {
			m.mu.Unlock()
			return m.endExpiredCreate(sb, false)
		}
		// The runtime cleans up a failed create itself, but a runtime whose
		// stop failed keeps the VM handle and files. Tick retries the stop
		// until the runtime Delete succeeds.
		m.cleanupPending[id] = cleanupFromFailedCreate
		sb.createCleanupTracked = true
		entry, saveErr := m.commitCreateFailureLocked(sb)
		outbox := m.outbox
		m.mu.Unlock()
		if saveErr != nil {
			m.logger.Warn("save failed sandbox create; retrying on a later tick", "sandbox_id", id, "error", saveErr)
			return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "agent could not record the failed create")
		}
		m.sendUpdate(outbox, ownsandv1.SandboxState_SANDBOX_STATE_CREATING, entry)
		code := ownsandv1.ErrorCode_ERROR_CODE_INTERNAL
		if errors.Is(err, vmruntime.ErrUnsupported) {
			code = ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION
		}
		if sizeErr, ok := errors.AsType[*vmruntime.DiskSizeError](err); ok {
			// Only the two sizes are safe to report: the error text of a
			// runtime can carry host paths.
			return entry, cmdErr(code, "the sandbox disk needs at least %d GiB, not the requested %d GiB",
				sizeErr.RequiredGiB, sizeErr.RequestedGiB)
		}
		return entry, cmdErr(code, "sandbox VM could not start")
	}
	guest := guestclient.New(vm.Dial)
	m.mu.Lock()
	sb.vm, sb.guest, sb.createCancel = vm, guest, nil
	m.mu.Unlock()
	// Supervise the VM before the fallible running save: when the save fails,
	// the VM still runs, and its later exit must end the record.
	go m.watchVM(sb, vm)
	return m.publishRunning(ctx, sb, vm)
}

// interruptedCreateLocked reports the state owned by a concurrent end.
// The caller holds m.mu.
func (m *Manager) interruptedCreateLocked(sb *sandbox) (*ownsandv1.SandboxStateEntry, error) {
	entry := sb.rec.Entry(m.epoch)
	if sb.createExpiryClaimed && !m.removing {
		// A command error can turn CREATING into CREATE_FAILED on the control
		// plane before Tick has the command lock to report expiry.
		return entry, nil
	}
	return entry, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "sandbox was deleted during its create")
}

// endExpiredCreate ends an expired startup while the caller holds sb.cmdMu.
// savedRunning reports that the caller has already saved an unpublished
// RUNNING record over the last published CREATING record. When the first
// expiry commit then fails, the unpublished record stays on disk, so
// endExpiredCreate saves the published CREATING record again. The durable
// record, the state report and the reply then agree, and a restart before the
// retry cannot use the unpublished revision or idle deadline.
func (m *Manager) endExpiredCreate(sb *sandbox, savedRunning bool) (*ownsandv1.SandboxStateEntry, error) {
	m.mu.Lock()
	if m.removing || sb.ending || m.sandboxes[sb.rec.SandboxID] != sb {
		// The operation that took over owns the record and commits its own end.
		entry, err := m.interruptedCreateLocked(sb)
		m.mu.Unlock()
		return entry, err
	}
	sb.ending = true
	previous := sb.rec.Entry(m.epoch)
	m.mu.Unlock()
	reason := ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED
	entry, err := m.endLocked(context.Background(), sb, finalStateFor(reason), reason)
	if err != nil {
		m.logger.Error("end expired sandbox create failed; retrying on a later tick", "sandbox_id", sb.rec.SandboxID, "error", err)
		if savedRunning {
			m.mu.Lock()
			m.restorePublishedCreatingLocked(sb, previous.GetRevision().GetCounter())
			m.mu.Unlock()
		}
		// Tick can retry from the last saved state. Report that state so the
		// control plane can still apply the later TTL end.
		return previous, nil
	}
	return entry, nil
}

// restorePublishedCreatingLocked saves the published CREATING record again
// after a create saved an unpublished RUNNING record that it could not
// publish. It does nothing when the record has moved on from the published
// revision, because a later commit has then replaced the unpublished one. The
// caller holds m.mu. When the save fails, the unpublished record stays on disk
// until the retry of the expiry commit replaces it with DELETING.
func (m *Manager) restorePublishedCreatingLocked(sb *sandbox, publishedRevision uint64) {
	if m.removing || m.sandboxes[sb.rec.SandboxID] != sb ||
		sb.rec.State != ownsandv1.SandboxState_SANDBOX_STATE_CREATING || sb.rec.Revision != publishedRevision {
		return
	}
	if err := m.saveRecordLocked(&sb.rec); err != nil {
		m.logger.Error("restore published creating record after expired create failed; the unpublished running record stays saved until the expiry retry", "sandbox_id", sb.rec.SandboxID, "revision", sb.rec.Revision, "error", err)
	}
}

// commitCreateFailureLocked keeps the saved CREATING record visible until
// the cleanup marker and failed-create transition commit. The caller holds
// m.mu and checks that the failed create still owns the sandbox.
func (m *Manager) commitCreateFailureLocked(sb *sandbox) (*ownsandv1.SandboxStateEntry, error) {
	rec := sb.rec
	if err := m.st.SaveSandboxCleanup(rec.SandboxID); err != nil {
		return nil, fmt.Errorf("save sandbox cleanup marker: %w", err)
	}
	if err := m.commitLocked(&rec, func(r *Record) {
		r.State = ownsandv1.SandboxState_SANDBOX_STATE_FAILED
		r.EndReason = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED
	}); err != nil {
		return nil, err
	}
	sb.rec.State, sb.rec.EndReason = rec.State, rec.EndReason
	sb.rec.Revision, sb.rec.Acked = rec.Revision, rec.Acked
	return sb.rec.Entry(m.epoch), nil
}

// publishRunning records and reports RUNNING for a sandbox whose VM started.
// The caller holds sb.cmdMu. A failed commit is recoverable, because the VM
// runs and a repeated create command would only get the existing creating
// record: it tries the commit up to m.runningAttempts times with a growing
// wait. On failure, the last saved CREATING record stays visible until a
// retry saves RUNNING with a new revision.
//
// Device removal, a delete or a TTL end that took over keeps control of
// teardown. The create releases sb.cmdMu without publishing RUNNING.
// If the maximum deadline passes, the create ends the sandbox as expired.
// If the VM has exited before an attempt or during a successful save (the
// saved RUNNING record then stays unpublished), the attempts run out, or the
// context ends before a retry, the create claims teardown if it still owns
// the sandbox and cleans it up as CREATE_FAILED. If teardown fails, the manager
// clears sb.ending and keeps tracking the sandbox and its VM so that a TTL
// tick, a delete or the VM exit can end it later.
func (m *Manager) publishRunning(ctx context.Context, sb *sandbox, vm vmruntime.VM) (*ownsandv1.SandboxStateEntry, error) {
	id := sb.rec.SandboxID
	attempts := max(m.runningAttempts, 1)
	ownsCreateLocked := func() bool {
		return !m.removing && m.sandboxes[id] == sb && !sb.ending &&
			sb.rec.State == ownsandv1.SandboxState_SANDBOX_STATE_CREATING
	}
	var lastErr error
	// savedUnpublished reports that a RUNNING record was saved but never
	// published because the VM exited during the save.
	savedUnpublished := false
	publishedRevision := sb.rec.Revision
publish:
	for attempt := 1; attempt <= attempts; attempt++ {
		m.mu.Lock()
		if !ownsCreateLocked() {
			m.mu.Unlock()
			lastErr = errSandboxGone
			break
		}
		if !m.now().Before(sb.rec.MaxDeadline) {
			m.mu.Unlock()
			return m.endExpiredCreate(sb, false)
		}
		if attempt > 1 && ctx.Err() != nil {
			m.mu.Unlock()
			break
		}
		// The exit watcher cannot end the sandbox while Create holds sb.cmdMu.
		select {
		case <-vm.Exited():
			m.mu.Unlock()
			lastErr = errors.New("sandbox VM exited before the running record was published")
			break publish
		default:
		}
		rec := sb.rec
		stage, err := m.commitRecordLocked(&rec, func(r *Record) {
			r.State = ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
			r.RestorePath = vm.RestorePath()
			r.IdleDeadline = m.now().Add(r.IdleTTL)
			// The first RUNNING report keeps the reservation-based
			// deadline while it is still in the future. A passed
			// deadline, or one beyond now + IdleTTL because of clock skew,
			// keeps the now + IdleTTL behavior.
			if initial := r.InitialIdleDeadline; !initial.IsZero() && m.now().Before(initial) && !initial.After(r.IdleDeadline) {
				r.IdleDeadline = initial
			}
			r.InitialIdleDeadline = time.Time{}
		})
		if err == nil {
			if m.afterRunningSave != nil {
				m.afterRunningSave()
			}
			// A slow save can cross the deadline. Keep RUNNING private
			// until the deadline check allows publication. The saved RUNNING
			// record is not published, so a failed expiry commit restores the
			// published CREATING record.
			if !m.now().Before(sb.rec.MaxDeadline) {
				m.mu.Unlock()
				return m.endExpiredCreate(sb, true)
			}
			// The exit watcher waits for sb.cmdMu, which Create holds, so a
			// VM that exited during the save is still unreported. Do not
			// publish RUNNING for it: fail the create through the normal
			// create-failure path below. The saved RUNNING record stays
			// unpublished, and a failed teardown restores the published
			// CREATING record.
			select {
			case <-vm.Exited():
				m.mu.Unlock()
				lastErr = errors.New("sandbox VM exited while the running record was saved")
				savedUnpublished = true
				break publish
			default:
			}
			sb.rec.State, sb.rec.RestorePath, sb.rec.IdleDeadline = rec.State, rec.RestorePath, rec.IdleDeadline
			sb.rec.InitialIdleDeadline = rec.InitialIdleDeadline
			sb.rec.Revision, sb.rec.Acked = rec.Revision, rec.Acked
			entry := sb.rec.Entry(m.epoch)
			// Queue the update before removal can take ownership.
			m.sendUpdate(m.outbox, ownsandv1.SandboxState_SANDBOX_STATE_CREATING, entry)
			m.mu.Unlock()
			return entry, nil
		}
		m.mu.Unlock()
		lastErr = err
		willRetry := attempt < attempts && ctx.Err() == nil
		m.logger.Error("sandbox running record failed", "sandbox_id", id, "failed_stage", stage, "attempt", attempt, "max_attempts", attempts, "will_retry", willRetry, "error", err)
		if m.onRunningCommitFailed != nil {
			m.onRunningCommitFailed(attempt, willRetry)
		}
		if !willRetry {
			break
		}
		select {
		case <-time.After(m.runningBackoff * time.Duration(attempt)):
		case <-ctx.Done():
		case <-m.removalStarted:
		}
	}
	// Removal or Tick can claim teardown while the create holds sb.cmdMu.
	m.mu.Lock()
	if errors.Is(lastErr, errSandboxGone) || !ownsCreateLocked() {
		entry, err := m.interruptedCreateLocked(sb)
		m.mu.Unlock()
		m.logger.Warn("sandbox ended during its create; the end stops the VM", "sandbox_id", id)
		return entry, err
	}
	if !m.now().Before(sb.rec.MaxDeadline) {
		m.mu.Unlock()
		return m.endExpiredCreate(sb, false)
	}
	sb.ending = true
	m.mu.Unlock()
	m.logger.Error("sandbox running record could not be published; ending the sandbox", "sandbox_id", id, "error", lastErr)
	entry, err := m.endLocked(context.Background(), sb, ownsandv1.SandboxState_SANDBOX_STATE_FAILED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED)
	if err != nil {
		// endLocked cleared sb.ending: the sandbox and its VM stay tracked.
		m.logger.Error("end of the sandbox after a failed running record failed; the sandbox stays tracked for a retry", "sandbox_id", id, "error", err)
		if savedUnpublished {
			// Keep the durable record equal to the published CREATING record,
			// so a restart cannot use the unpublished RUNNING revision.
			m.mu.Lock()
			m.restorePublishedCreatingLocked(sb, publishedRevision)
			m.mu.Unlock()
		}
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "agent could not record the sandbox")
	}
	return entry, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "agent could not record the sandbox; the sandbox was stopped")
}

// watchVM ends a sandbox whose VM ended without a command.
func (m *Manager) watchVM(sb *sandbox, vm vmruntime.VM) {
	<-vm.Exited()
	m.mu.Lock()
	expected := m.closed || m.removing || sb.ending || sb.vm != vm
	if !expected {
		m.bg.Add(1)
	}
	m.mu.Unlock()
	if expected {
		return
	}
	defer m.bg.Done()
	sb.cmdMu.Lock()
	defer sb.cmdMu.Unlock()
	m.mu.Lock()
	if m.closed || m.removing || sb.ending || sb.vm != vm || !sb.rec.Live() {
		m.mu.Unlock()
		return
	}
	reason := sb.endReasonAt(m.now())
	if reason == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED &&
		sb.rec.State == ownsandv1.SandboxState_SANDBOX_STATE_DELETING &&
		(sb.rec.EndReason == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER ||
			sb.rec.EndReason == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED) {
		// A failed caller delete left the record in DELETING with the caller
		// reason. Without a passed deadline, the VM exit completes that delete
		// and does not turn it into a lost VM, as the retried delete and
		// reconcile also keep the caller reason. A failed create keeps its
		// CREATE_FAILED reason the same way, because the VM exit only finishes
		// the cleanup that the failed create started. A recorded lost VM
		// keeps the lost-VM outcome of the exit.
		reason = sb.rec.EndReason
	}
	sb.ending = true
	m.mu.Unlock()
	if reason == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED {
		reason = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE
	}
	m.logger.Warn("sandbox VM ended unexpectedly", "sandbox_id", sb.rec.SandboxID)
	if _, err := m.endLocked(context.Background(), sb, finalStateFor(reason), reason); err != nil {
		m.logger.Error("record lost sandbox failed", "sandbox_id", sb.rec.SandboxID, "error", err)
	}
}

// endLocked stops the VM and records the end. The caller holds sb.cmdMu.
// When the attempt fails, it clears sb.ending so that a later Tick or
// Delete can retry the end. The record may stay in DELETING until then. The
// retry runs under sb.cmdMu, so ends still cannot overlap. A retry does not
// repeat the exec tracker notification.
func (m *Manager) endLocked(ctx context.Context, sb *sandbox, state ownsandv1.SandboxState, reason ownsandv1.SandboxEndReason) (entry *ownsandv1.SandboxStateEntry, err error) {
	m.mu.Lock()
	sb.ending = true
	guest := sb.guest
	execs := m.execs
	stopped := sb.stopped
	cleanupTracked := sb.createCleanupTracked
	if sb.rec.Terminal() {
		entry := sb.rec.Entry(m.epoch)
		m.mu.Unlock()
		return entry, nil
	}
	m.mu.Unlock()
	defer func() {
		if err == nil {
			return
		}
		m.mu.Lock()
		if !m.closed && !sb.rec.Terminal() {
			// The watcher may have returned while this end owned the sandbox.
			// Retain a confirmed exit if the end failed before recording DELETING.
			if sb.vm != nil && sb.rec.Live() && sb.rec.State != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
				select {
				case <-sb.vm.Exited():
					sb.vmExitPending = true
				default:
				}
			}
			sb.ending = false
		}
		m.mu.Unlock()
	}()
	if !stopped {
		if m.beforeEndCommit != nil {
			m.beforeEndCommit()
		}
		if err := m.commitEndStart(sb, reason); err != nil {
			return nil, err
		}
		if err := m.deleteVM(ctx, sb.rec.SandboxID, cleanupTracked); err != nil {
			m.logger.Error("runtime delete failed", "sandbox_id", sb.rec.SandboxID, "error", err)
			return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "sandbox VM could not be stopped")
		}
		if execs != nil {
			execs.SandboxEnded(sb.rec.SandboxID, reason)
		}
		if guest != nil {
			guest.Close()
		}
		m.mu.Lock()
		sb.vm, sb.guest, sb.stopped = nil, nil, true
		sb.endState = state
		m.mu.Unlock()
	}
	return m.commitEnd(sb)
}

// commitEndStart saves DELETING before publishing it or letting the caller
// stop the VM. The caller holds sb.cmdMu.
func (m *Manager) commitEndStart(sb *sandbox, reason ownsandv1.SandboxEndReason) error {
	m.mu.Lock()
	rec := sb.rec
	err := m.commitLocked(&rec, func(r *Record) {
		r.PausedAtEnd = r.PausedAtEnd || r.State == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED || sb.snapshotPausedVM != nil
		r.State = ownsandv1.SandboxState_SANDBOX_STATE_DELETING
		r.EndReason = reason
	})
	if err != nil {
		m.mu.Unlock()
		return err
	}
	before := sb.rec.State
	sb.rec.State, sb.rec.EndReason, sb.rec.PausedAtEnd = rec.State, rec.EndReason, rec.PausedAtEnd
	sb.rec.Revision, sb.rec.Acked = rec.Revision, rec.Acked
	sb.pauseResumeSavePending = false
	sb.withheld = nil
	sb.snapshotPausedVM = nil
	sb.vmExitPending = false
	entry := sb.rec.Entry(m.epoch)
	outbox := m.outbox
	m.mu.Unlock()
	m.sendUpdate(outbox, before, entry)
	return nil
}

// commitEnd keeps the saved DELETING record visible until the terminal save
// succeeds. The caller holds sb.cmdMu.
func (m *Manager) commitEnd(sb *sandbox) (*ownsandv1.SandboxStateEntry, error) {
	m.mu.Lock()
	rec := sb.rec
	err := m.commitLocked(&rec, func(r *Record) {
		r.State = sb.endState
	})
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	before := sb.rec.State
	sb.rec.State, sb.rec.Revision, sb.rec.Acked = rec.State, rec.Revision, rec.Acked
	sb.startupCleanupPending = false
	entry := sb.rec.Entry(m.epoch)
	outbox := m.outbox
	m.mu.Unlock()
	m.sendUpdate(outbox, before, entry)
	return entry, nil
}

// Delete runs a delete command. It is idempotent; a delete before the
// create leaves a delete marker.
func (m *Manager) Delete(ctx context.Context, cmd *ownsandv1.DeleteSandboxCommand) (*ownsandv1.SandboxStateEntry, error) {
	id := cmd.GetSandboxId()
	if err := validate.UUIDv7("sandbox_id", id); err != nil {
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "%v", err)
	}
	reason := cmd.GetEndReason()
	if reason == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED {
		reason = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER
	}
	m.mu.Lock()
	if m.removing {
		m.mu.Unlock()
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "device removal is in progress")
	}
	sb, ok := m.sandboxes[id]
	if !ok {
		sb = &sandbox{rec: Record{SandboxID: id, State: ownsandv1.SandboxState_SANDBOX_STATE_DELETED, EndReason: reason, DeleteMarker: true, CreateTime: m.now()}}
		// Publish and save the marker in one m.mu section. A marker that
		// is only in memory must never be visible: a retried delete would
		// find it terminal and report success although a restart would lose
		// it, and a delayed create would then start the sandbox.
		m.sandboxes[id] = sb
		err := m.commitLocked(&sb.rec, func(*Record) {})
		if err != nil {
			// Unpublish the unsaved marker, as Create does for its
			// record, so that a retry of the delete saves it again.
			delete(m.sandboxes, id)
		} else {
			delete(m.pendingCreates, id)
		}
		entry := sb.rec.Entry(m.epoch)
		outbox := m.outbox
		m.mu.Unlock()
		if err != nil {
			m.logger.Error("delete marker failed", "sandbox_id", id, "error", err)
			return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "agent could not record the delete marker")
		}
		m.logger.Info("delete before create; leaving a delete marker", "sandbox_id", id)
		if outbox != nil {
			outbox.SendSandboxUpdate(entry)
		}
		return entry, nil
	}
	if cancel := sb.createCancel; cancel != nil {
		sb.ending = true
		cancel()
	}
	m.mu.Unlock()
	sb.cmdMu.Lock()
	defer sb.cmdMu.Unlock()
	// Removal waits on cmdMu for teardown that passed the fence.
	m.mu.Lock()
	if m.removing {
		m.mu.Unlock()
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "device removal is in progress")
	}
	if sb.rec.Terminal() {
		entry := sb.rec.Entry(m.epoch)
		m.mu.Unlock()
		return entry, nil
	}
	if m.sandboxes[id] != sb {
		m.mu.Unlock()
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "sandbox is unknown on this device")
	}
	m.mu.Unlock()
	return m.endLocked(ctx, sb, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, reason)
}

// Pause runs a pause command.
func (m *Manager) Pause(ctx context.Context, cmd *ownsandv1.PauseSandboxCommand) (*ownsandv1.SandboxStateEntry, error) {
	return m.pauseResume(ctx, cmd.GetSandboxId(), true)
}

// Resume runs a resume command. After the resume it sets the guest clock.
func (m *Manager) Resume(ctx context.Context, cmd *ownsandv1.ResumeSandboxCommand) (*ownsandv1.SandboxStateEntry, error) {
	return m.pauseResume(ctx, cmd.GetSandboxId(), false)
}

func (m *Manager) pauseResume(ctx context.Context, id string, pause bool) (*ownsandv1.SandboxStateEntry, error) {
	sb, ok := m.get(id)
	if !ok {
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "sandbox is unknown on this device")
	}
	sb.cmdMu.Lock()
	defer sb.cmdMu.Unlock()
	// Removal waits on cmdMu for any command admitted before its fence.
	// Hold m.mu from admission through the recovery write so that removal
	// or replacement cannot take precedence between them.
	m.mu.Lock()
	if err := m.pauseResumeAdmissionLocked(ctx, sb); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	recovered, err := m.reconcileSnapshotPauseLocked(sb)
	if err != nil {
		m.mu.Unlock()
		if errors.Is(err, errSandboxGone) {
			return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "sandbox is ending or no longer live")
		}
		m.logger.Warn("sandbox command could not record the paused snapshot source", "sandbox_id", id, "error", err)
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "agent could not record the paused snapshot source")
	}
	if recovered != nil {
		outbox := m.outbox
		m.mu.Unlock()
		m.sendUpdate(outbox, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, recovered)
		// Admission may have changed while the update was sent.
		m.mu.Lock()
		if err := m.pauseResumeAdmissionLocked(ctx, sb); err != nil {
			m.mu.Unlock()
			return nil, err
		}
	}
	from, to := ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
	if !pause {
		from, to = to, from
	}
	state, vm, guest, entry := sb.rec.State, sb.vm, sb.guest, sb.reportedRecordLocked().Entry(m.epoch)
	uncertain := sb.runtimeStateUncertain
	switch {
	case state != from && state != to:
		m.mu.Unlock()
		return entry, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "sandbox is %s", state)
	case vm == nil:
		// A record kept live for a pending restart cleanup has no VM.
		m.mu.Unlock()
		return entry, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "sandbox VM is not available")
	case !m.canPublishPauseResumeLocked(sb, m.now()):
		m.mu.Unlock()
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "sandbox is ending or no longer live")
	case state == to && !uncertain:
		defer m.mu.Unlock()
		if sb.pauseResumeSavePending {
			if err := m.saveCurrentRecordLocked(sb); err != nil {
				return nil, err
			}
		}
		return entry, nil
	}
	m.mu.Unlock()
	if uncertain {
		// The old entry cannot describe the runtime if this attempt also fails.
		entry = nil
	}
	move, verb := m.rt.Resume, "resumed"
	if pause {
		move, verb = m.rt.Pause, "paused"
	}
	if err := move(ctx, vm); err != nil {
		m.logger.Error("sandbox state change failed", "sandbox_id", id, "target_state", to.String(), "error", err)
		if errors.Is(err, vmruntime.ErrStateUncertain) {
			m.mu.Lock()
			sb.runtimeStateUncertain = true
			m.mu.Unlock()
			return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "sandbox VM state could not be confirmed")
		}
		return entry, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "sandbox could not be %s", verb)
	}
	if pause {
		select {
		case <-vm.Exited():
			// The runtime can report a pause for a VM whose helper was reaped
			// meanwhile. The exit watcher waits for the command lock, so the
			// record still says RUNNING: do not publish PAUSED for a dead VM.
			m.logger.Error("sandbox VM exited during pause", "sandbox_id", id)
			return entry, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "sandbox could not be %s", verb)
		default:
		}
	}
	if !pause {
		m.setGuestClockAfterResume(ctx, id, guest)
	}
	// A resumed VM can exit after the runtime reported the resume, while the
	// exit watcher still waits for the command lock that this command holds.
	// Publishing RUNNING for such a VM would reset the idle deadline of a
	// sandbox that is already lost. The exit is checked only when the guard
	// first runs, before the record is committed: the exit watcher cannot
	// record the loss until this command returns, and an exit that the
	// recheck after the save observes would leave a saved revision that is
	// never published. An exit after the first check is left to the exit
	// watcher, as for any exit after the commit.
	exitChecked := pause
	updated, err := m.updateIfRechecked(sb, func() bool {
		if !exitChecked {
			exitChecked = true
			select {
			case <-vm.Exited():
				m.logger.Error("sandbox VM exited during resume", "sandbox_id", id)
				return false
			default:
			}
		}
		return m.canPublishPauseResumeLocked(sb, m.now())
	}, func(r *Record) {
		r.State = to
		if !pause {
			r.IdleDeadline = m.now().Add(r.IdleTTL)
		}
		sb.runtimeStateUncertain = false
		// The revision is already allocated. The record write may still fail.
		sb.pauseResumeSavePending = true
	})
	switch {
	case errors.Is(err, errSandboxGone):
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "sandbox is ending or no longer live")
	case err != nil && state == from:
		err = m.undoRuntimeMove(sb, id, from, err)
	case err != nil:
		// The runtime reached the state already in the record. There is no
		// state change to undo if the revision write failed.
		m.mu.Lock()
		sb.runtimeStateUncertain = false
		m.mu.Unlock()
	}
	return updated, err
}

// setGuestClockAfterResume sets the guest clock from the host clock after the
// runtime resumed the VM of a sandbox. The guest clock stands still while the
// VM is paused, so every successful resume must follow with this call: the
// explicit resume and both recoveries that resume a VM after a failed pause.
// It samples the host time after the resume, bounds the call with its own
// timeout under parent and never holds m.mu. The update is best effort: a
// failure only logs a warning, because the VM is already running.
func (m *Manager) setGuestClockAfterResume(parent context.Context, id string, guest *guestclient.Client) {
	if guest == nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	if err := guest.SetClock(ctx, m.now()); err != nil {
		m.logger.Warn("set guest clock after resume failed", "sandbox_id", id, "error", err)
	}
}

// pauseResumeAdmissionLocked checks the queued command with m.mu held.
func (m *Manager) pauseResumeAdmissionLocked(ctx context.Context, sb *sandbox) error {
	if err := ctx.Err(); err != nil {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "sandbox command was canceled: %v", err)
	}
	if m.removing {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "device removal is in progress")
	}
	if m.sandboxes[sb.rec.SandboxID] != sb {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "sandbox is unknown on this device")
	}
	return nil
}

// canPublishPauseResumeLocked checks that the current record still owns a
// live sandbox and that no end or device removal has taken precedence.
func (m *Manager) canPublishPauseResumeLocked(sb *sandbox, now time.Time) bool {
	return !m.closed && !m.removing && !sb.ending && !sb.vmExitPending &&
		m.sandboxes[sb.rec.SandboxID] == sb &&
		sb.rec.endReasonAt(now) == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED
}

// saveCurrentRecordLocked saves the record as it exists under m.mu, with
// its current revision and acknowledgement.
func (m *Manager) saveCurrentRecordLocked(sb *sandbox) error {
	if err := m.saveRecordLocked(&sb.rec); err != nil {
		return err
	}
	sb.pauseResumeSavePending = false
	return nil
}

// undoRuntimeMove runs after a pause or resume that the runtime accepted but
// whose record update failed. When the record is still in state from, nextRevision
// failed before the change applied, so the VM is in the opposite state from
// the record: it moves the VM back, because a later opposite command would
// otherwise see the old state as its target, return success and never reach
// the runtime. When the record already holds the new state, SaveSandbox failed
// after the change applied. The VM matches the record, so nothing is undone
// and the pending save can retry. It returns updateErr, joined with the
// error of the undo when the undo fails.
//
// The undo calls the runtime directly and uses a fresh bounded context: the
// request context can already be canceled, and the undo must not depend on it.
// An undo that resumes the VM also sets the guest clock, like an explicit resume.
func (m *Manager) undoRuntimeMove(sb *sandbox, id string, from ownsandv1.SandboxState, updateErr error) error {
	m.mu.Lock()
	if sb.rec.State != from {
		m.mu.Unlock()
		return updateErr
	}
	vm, guest := sb.vm, sb.guest
	sb.runtimeStateUncertain = true
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var err error
	if from == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		// The runtime paused the VM; the record is still RUNNING.
		err = m.rt.Resume(ctx, vm)
	} else {
		err = m.rt.Pause(ctx, vm)
	}
	if err != nil {
		m.logger.Error("undo of the runtime move after a failed record update failed; the VM state is unknown", "sandbox_id", id, "state", from.String(), "error", err)
		return errors.Join(updateErr, err)
	}
	m.mu.Lock()
	sb.runtimeStateUncertain = false
	m.mu.Unlock()
	m.logger.Warn("undid the runtime move after a failed record update", "sandbox_id", id, "state", from.String(), "error", updateErr)
	if from == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		// The undo resumed the VM: the guest clock stood still while it was
		// paused. A failed clock update never changes the returned error.
		m.setGuestClockAfterResume(context.WithoutCancel(ctx), id, guest)
	}
	return updateErr
}

// recoverRuntimeState moves the VM of a sandbox with an uncertain runtime
// state toward the state in its record, without a new revision: a failed pause
// or resume whose record write and inverse move both failed leaves the VM in
// the opposite state. The caller holds sb.cmdMu, so the recovery cannot overlap
// a command. The sandbox, its VM and its teardown status are rechecked under
// m.mu before the native call and after it, so a delete, TTL expiry or VM exit
// that took ownership meanwhile never gets a stale move. Only a successful
// move clears the uncertainty; a failure leaves it for the next tick.
// Like undoRuntimeMove, it uses a fresh bounded context.
func (m *Manager) recoverRuntimeState(ctx context.Context, sb *sandbox) {
	m.mu.Lock()
	if !sb.runtimeStateUncertain || sb.vm == nil || sb.snapshotPausedVM != nil || !m.canPublishPauseResumeLocked(sb, m.now()) {
		m.mu.Unlock()
		return
	}
	id, vm, guest, state := sb.rec.SandboxID, sb.vm, sb.guest, sb.rec.State
	m.mu.Unlock()
	var move func(context.Context, vmruntime.VM) error
	switch state {
	case ownsandv1.SandboxState_SANDBOX_STATE_RUNNING:
		move = m.rt.Resume
	case ownsandv1.SandboxState_SANDBOX_STATE_PAUSED:
		move = m.rt.Pause
	default:
		return
	}
	moveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := move(moveCtx, vm); err != nil {
		m.logger.Warn("restore of the recorded sandbox state failed; retrying on a later tick", "sandbox_id", id, "state", state.String(), "error", err)
		return
	}
	m.mu.Lock()
	// The record and the VM must still be the ones that the move targeted.
	if sb.vm == vm && sb.rec.State == state && m.sandboxes[id] == sb && !sb.ending {
		sb.runtimeStateUncertain = false
	}
	m.mu.Unlock()
	m.logger.Info("restored the recorded sandbox state", "sandbox_id", id, "state", state.String())
	if state == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		// The move resumed the VM: the guest clock stood still while it was
		// paused. The update runs outside m.mu on its own bounded context and
		// leaves the record, its revision and the idle deadline unchanged.
		m.setGuestClockAfterResume(context.WithoutCancel(ctx), id, guest)
	}
}

// endReasonAt applies paused TTL rules even while the confirmed pause waits
// for storage. The caller holds m.mu.
func (sb *sandbox) endReasonAt(now time.Time) ownsandv1.SandboxEndReason {
	rec := sb.rec
	if sb.snapshotPausedVM != nil {
		rec.State = ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
	}
	return rec.endReasonAt(now)
}

// retryReasonBeforeDeadline returns the reason for a failed end that Tick
// can retry before a TTL deadline. The caller holds m.mu.
func (sb *sandbox) retryReasonBeforeDeadline() ownsandv1.SandboxEndReason {
	if sb.vmExitPending {
		return ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE
	}
	if sb.startupCleanupPending {
		// A passed deadline took precedence in the caller. A recorded end
		// keeps its reason; a live record that lost its VM ends as lost.
		if sb.rec.State == ownsandv1.SandboxState_SANDBOX_STATE_DELETING &&
			sb.rec.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED {
			return sb.rec.EndReason
		}
		return ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE
	}
	if sb.rec.State != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		return ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED
	}
	switch sb.rec.EndReason {
	case ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE:
		return sb.rec.EndReason
	case ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER:
		if sb.stopped {
			// The runtime already removed the VM and only the terminal
			// record save failed, so Tick can commit it without a TTL.
			return sb.rec.EndReason
		}
		if sb.vm != nil {
			// The watcher may have seen the VM exit while Delete still owned the end.
			select {
			case <-sb.vm.Exited():
				return sb.rec.EndReason
			default:
			}
		}
	case ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED:
		if sb.stopped {
			// The runtime already removed the VM and only the terminal
			// record save failed, so Tick can commit it without a TTL.
			return sb.rec.EndReason
		}
		if sb.vm != nil {
			// The VM exited while the failed create's end owned the sandbox,
			// so the watcher did not record it. A running VM keeps waiting
			// for a TTL deadline, a delete or its own exit.
			select {
			case <-sb.vm.Exited():
				return sb.rec.EndReason
			default:
			}
		}
	}
	return ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED
}

// idleReport holds a pending idle-deadline report and the previous throttle
// timestamp. If publication fails, the manager can restore both.
type idleReport struct {
	sb       *sandbox
	previous time.Time
}

// Tick enforces the TTLs, retries failed creates, cleanup of exited VMs and
// unsaved pause and resume records and pauses from failed snapshots. It
// removes acknowledged terminal records from disk, reports moved idle
// deadlines at most once per minute, and resends unacknowledged updates when
// resend is true.
func (m *Manager) Tick(ctx context.Context, resend bool) {
	now := m.now()
	type expiry struct {
		sb     *sandbox
		reason ownsandv1.SandboxEndReason
		// retry marks cleanup that is due without a passed deadline.
		retry bool
	}
	var expired []expiry
	var reports []idleReport
	var snapshotPauses, stateRecoveries []*sandbox
	var failedCreates, unacked []*ownsandv1.SandboxStateEntry
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	for id := range m.recordRemovals {
		m.removeRecordLocked(id)
	}
	execs := m.execs
	for _, sb := range m.sandboxes {
		if sb.ending {
			// endLocked leaves ending set after a successful end, so a
			// terminal record that the control plane has not acknowledged
			// still needs its resend. A record whose end is in progress is
			// not terminal yet and stays skipped.
			if resend && sb.rec.Terminal() && !sb.rec.Acked {
				unacked = append(unacked, sb.rec.Entry(m.epoch))
			}
			continue
		}
		if sb.rec.State == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING && sb.vm != nil && !sb.vmExitPending && sb.snapshotPausedVM == nil &&
			execs != nil && !now.Before(sb.rec.IdleDeadline) && execs.HasRunningExec(sb.rec.SandboxID) {
			// A running exec keeps the sandbox active until the VM exits.
			sb.rec.IdleDeadline = now.Add(sb.rec.IdleTTL)
			sb.idleDirty = true
		}
		if !m.removing && sb.rec.Live() {
			if reason := sb.endReasonAt(now); reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED {
				sb.ending = true
				sb.createExpiryClaimed = sb.rec.State == ownsandv1.SandboxState_SANDBOX_STATE_CREATING
				if sb.createCancel != nil {
					sb.createCancel()
				}
				// The maximum TTL is a hard limit: an unpublished capture
				// must not delay the end or publish after the deadline. An
				// idle-TTL expiry leaves the capture running.
				if reason == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED && sb.captureCancel != nil {
					sb.captureCancel()
				}
				expired = append(expired, expiry{sb: sb, reason: reason})
				continue
			}
			if reason := sb.retryReasonBeforeDeadline(); reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED {
				sb.ending = true
				expired = append(expired, expiry{sb: sb, reason: reason, retry: true})
				if resend && !sb.rec.Acked {
					// The retry may fail to save, so keep the last saved
					// record visible to the control plane meanwhile.
					unacked = append(unacked, sb.reportedRecordLocked().Entry(m.epoch))
				}
				continue
			}
		}
		if !m.removing && sb.createCleanupTracked && sb.rec.State == ownsandv1.SandboxState_SANDBOX_STATE_CREATING {
			entry, err := m.commitCreateFailureLocked(sb)
			if err == nil {
				failedCreates = append(failedCreates, entry)
				continue
			}
			m.logger.Warn("save failed sandbox create; retrying on a later tick", "sandbox_id", sb.rec.SandboxID, "error", err)
		}
		if sb.snapshotPausedVM != nil {
			snapshotPauses = append(snapshotPauses, sb)
			continue
		}
		if sb.runtimeStateUncertain && sb.vm != nil && !sb.stateRecoveryInFlight && m.canPublishPauseResumeLocked(sb, now) {
			// Admit the recovery under m.mu while the manager is open, so
			// Close and RemoveAll can drain it through m.bg.
			sb.stateRecoveryInFlight = true
			m.bg.Add(1)
			stateRecoveries = append(stateRecoveries, sb)
		}
		if sb.pauseResumeSavePending && m.canPublishPauseResumeLocked(sb, now) {
			if err := m.saveCurrentRecordLocked(sb); err != nil {
				m.logger.Warn("retry pause or resume record save failed", "sandbox_id", sb.rec.SandboxID, "revision", sb.rec.Revision, "error", err)
			}
		}
		if sb.idleDirty && now.Sub(sb.lastIdleReport) >= IdleReportInterval {
			reports = append(reports, idleReport{sb: sb, previous: sb.lastIdleReport})
			sb.idleDirty = false
			sb.lastIdleReport = now
		}
		if resend && !sb.rec.Acked {
			unacked = append(unacked, sb.reportedRecordLocked().Entry(m.epoch))
		}
	}
	// A live record owns its VM. Its end calls runtime Delete, so the
	// background retry waits until the record is terminal or dropped.
	for id := range m.cleanupPending {
		if m.cleanupInFlight[id] != nil {
			continue
		}
		if sb, ok := m.sandboxes[id]; ok && sb.rec.Live() {
			continue
		}
		m.startCleanupLocked(ctx, id)
	}
	outbox := m.outbox
	m.bg.Add(len(expired))
	m.mu.Unlock()
	for _, entry := range failedCreates {
		m.sendUpdate(outbox, ownsandv1.SandboxState_SANDBOX_STATE_CREATING, entry)
	}
	for _, e := range expired {
		if e.retry {
			m.logger.Info("retrying sandbox cleanup", "sandbox_id", e.sb.rec.SandboxID, "end_reason", e.reason.String())
		} else {
			m.logger.Info("sandbox TTL expired", "sandbox_id", e.sb.rec.SandboxID, "end_reason", e.reason.String())
		}
		go func(e expiry) {
			defer m.bg.Done()
			e.sb.cmdMu.Lock()
			defer e.sb.cmdMu.Unlock()
			// Removal waits on cmdMu for any end admitted before its fence.
			// A queued end must still own the registered sandbox to proceed.
			m.mu.Lock()
			admitted := !m.removing && m.sandboxes[e.sb.rec.SandboxID] == e.sb
			m.mu.Unlock()
			if !admitted {
				return
			}
			if _, err := m.endLocked(ctx, e.sb, finalStateFor(e.reason), e.reason); err != nil {
				m.logger.Error("end sandbox failed", "sandbox_id", e.sb.rec.SandboxID, "error", err)
			}
		}(e)
	}
	for _, sb := range snapshotPauses {
		// Leave busy sandboxes for a later tick so their commands cannot
		// delay housekeeping for other sandboxes.
		if !sb.cmdMu.TryLock() {
			continue
		}
		if err := m.reconcileSnapshotPause(sb); err != nil && !errors.Is(err, errSandboxGone) {
			m.logger.Warn("retry paused snapshot source record failed", "sandbox_id", sb.rec.SandboxID, "error", err)
		}
		sb.cmdMu.Unlock()
	}
	for _, sb := range stateRecoveries {
		// Leave busy sandboxes for a later tick. A command in flight owns
		// the runtime state and reconciles it itself.
		if !sb.cmdMu.TryLock() {
			m.mu.Lock()
			sb.stateRecoveryInFlight = false
			m.mu.Unlock()
			m.bg.Done()
			continue
		}
		// The recovery waits on a native pause or resume for up to 10
		// seconds, so it runs outside the housekeeping scan: a blocked
		// recovery of one sandbox must not delay the expiry of the others.
		// The goroutine inherits the command lock that TryLock took, so the
		// recovery stays serialized with the commands of the sandbox.
		go func(sb *sandbox) {
			defer m.bg.Done()
			defer func() {
				m.mu.Lock()
				sb.stateRecoveryInFlight = false
				m.mu.Unlock()
			}()
			defer sb.cmdMu.Unlock()
			m.recoverRuntimeState(ctx, sb)
		}(sb)
	}
	if m.beforeIdleReports != nil {
		m.beforeIdleReports(reports)
	}
	for _, r := range reports {
		m.reportIdle(r.sb, r.previous)
	}
	if outbox != nil {
		for _, e := range unacked {
			outbox.SendSandboxUpdate(e)
		}
	}
}

// startCleanupLocked reserves the ID until runtime deletion and marker
// removal finish. A failure leaves the ID eligible for retry. The caller
// holds m.mu and checks that the manager is open and no attempt owns the ID.
func (m *Manager) startCleanupLocked(ctx context.Context, id string) *cleanupAttempt {
	attempt := &cleanupAttempt{done: make(chan struct{})}
	m.cleanupInFlight[id] = attempt
	m.bg.Add(1)
	go func() {
		defer m.bg.Done()
		err := m.rt.Delete(ctx, id)
		m.mu.Lock()
		if err == nil {
			err = m.finishCleanupLocked(id)
		}
		delete(m.cleanupInFlight, id)
		attempt.err = err
		close(attempt.done)
		m.mu.Unlock()

		if err != nil {
			m.logger.Warn("sandbox cleanup incomplete", "sandbox_id", id, "error", err)
			return
		}
		m.logger.Info("sandbox cleanup complete", "sandbox_id", id)
	}()
	return attempt
}

// finishCleanupLocked releases the ID only after its durable marker clears.
// The caller holds m.mu or is reconciling at startup.
func (m *Manager) finishCleanupLocked(id string) error {
	if m.cleanupPending[id] == cleanupFromFailedCreate {
		if err := m.st.DeleteSandboxCleanup(id); err != nil {
			return fmt.Errorf("clear sandbox cleanup marker: %w", err)
		}
	}
	delete(m.cleanupPending, id)
	if sb := m.sandboxes[id]; sb != nil && sb.rec.Terminal() {
		sb.stopped = true
	}
	return nil
}

// deleteVM shares pending cleanup between sandbox ends, Tick and removal.
// Once the pending entry is gone, a caller that already observed it can skip
// runtime deletion.
func (m *Manager) deleteVM(ctx context.Context, id string, cleanupTracked bool) error {
	m.mu.Lock()
	if _, pending := m.cleanupPending[id]; !pending {
		m.mu.Unlock()
		if cleanupTracked {
			return ctx.Err()
		}
		return m.rt.Delete(ctx, id)
	}
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return err
	}
	attempt := m.cleanupInFlight[id]
	if attempt == nil {
		if m.closed {
			m.mu.Unlock()
			return errors.New("sandboxes: manager is closed")
		}
		attempt = m.startCleanupLocked(ctx, id)
	}
	m.mu.Unlock()

	select {
	case <-attempt.done:
		if attempt.err != nil {
			return attempt.err
		}
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

// idleReportableLocked reports whether sb is still the live, registered
// sandbox that can publish an idle-deadline report. A sandbox that an
// acknowledgement dropped, or that is ending or terminal, must not commit a
// new revision: that would recreate its deleted record file. The caller holds
// m.mu.
func (m *Manager) idleReportableLocked(sb *sandbox) bool {
	return m.sandboxes[sb.rec.SandboxID] == sb && !sb.ending && sb.snapshotPausedVM == nil && sb.rec.Live()
}

// reportIdle publishes the moved idle deadline of sb with a new revision. Tick
// consumed the pending report (idleDirty and the throttle timestamp) when it
// collected sb; previous is the timestamp from before that. When the revision
// cannot be persisted, reportIdle restores both so that a later tick retries
// without another activity event; the one-minute throttle applies only after
// a successful report. A sandbox that stopped being reportable since the
// collection is skipped.
func (m *Manager) reportIdle(sb *sandbox, previous time.Time) {
	id := sb.rec.SandboxID
	_, err := m.updateIf(sb, func() bool { return m.idleReportableLocked(sb) }, func(*Record) {})
	if err == nil {
		return
	}
	if errors.Is(err, errSandboxGone) {
		m.logger.Debug("skipped idle deadline report of a sandbox that is no longer live", "sandbox_id", id)
		return
	}
	m.mu.Lock()
	if m.idleReportableLocked(sb) {
		sb.idleDirty = true
		sb.lastIdleReport = previous
	}
	m.mu.Unlock()
	m.logger.Warn("report idle deadline failed; retrying on a later tick", "sandbox_id", id, "error", err)
}

// Run calls Tick every second and resends unacknowledged updates every
// ResendInterval until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	lastResend := m.now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			resend := m.now().Sub(lastResend) >= ResendInterval
			if resend {
				lastResend = m.now()
			}
			m.Tick(ctx, resend)
		}
	}
}

// StateEntry returns the current entry of a known sandbox.
func (m *Manager) StateEntry(id string) *ownsandv1.SandboxStateEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	if sb := m.sandboxes[id]; sb != nil {
		return sb.reportedRecordLocked().Entry(m.epoch)
	}
	return nil
}

// PauseResumeFenceEntry reports the current record for a completed command.
// A known sandbox with an uncertain live VM has no state to confirm. The same
// holds while a confirmed snapshot pause waits for its record to be saved: the
// saved RUNNING record is stale, and the paused revision is not visible yet.
func (m *Manager) PauseResumeFenceEntry(id string) (*ownsandv1.SandboxStateEntry, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sb := m.sandboxes[id]
	if sb == nil {
		return nil, false
	}
	if (sb.runtimeStateUncertain || sb.snapshotPausedVM != nil) && sb.rec.Live() {
		return nil, true
	}
	return sb.reportedRecordLocked().Entry(m.epoch), true
}

// StateReport returns the full state of the device for a new channel.
func (m *Manager) StateReport(seq uint64, builtImages []ownsandv1.BaseImage) *ownsandv1.StateReport {
	m.mu.Lock()
	defer m.mu.Unlock()
	report := &ownsandv1.StateReport{ReportSequence: seq, StateEpoch: m.epoch, BuiltBaseImages: builtImages}
	revs := map[string]uint64{}
	ids := make([]string, 0, len(m.sandboxes)+len(m.pendingCreates))
	for id := range m.sandboxes {
		ids = append(ids, id)
	}
	if !m.removing {
		for id := range m.pendingCreates {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		if sb := m.sandboxes[id]; sb != nil {
			reported := sb.reportedRecordLocked()
			report.Sandboxes = append(report.Sandboxes, reported.Entry(m.epoch))
			revs[id] = reported.Revision
		} else {
			// Counter zero precedes every saved revision in this epoch.
			// A receipt has no record to acknowledge.
			report.Sandboxes = append(report.Sandboxes, &ownsandv1.SandboxStateEntry{
				SandboxId: id,
				State:     ownsandv1.SandboxState_SANDBOX_STATE_CREATING,
				Revision:  &ownsandv1.SandboxRevision{Epoch: m.epoch},
			})
		}
	}
	for _, snap := range m.snapshots {
		report.Snapshots = append(report.Snapshots, snap.entry())
	}
	m.reports[seq] = revs
	// Keep only the last few unacknowledged reports.
	for s := range m.reports {
		if s+8 < seq {
			delete(m.reports, s)
		}
	}
	return report
}

// AckStateReport applies a state report acknowledgement: it marks the
// acknowledged revisions and drops the records of ended sandboxes that the
// report contained.
func (m *Manager) AckStateReport(ack *ownsandv1.StateReportAck) {
	m.mu.Lock()
	revs := m.reports[ack.GetReportSequence()]
	delete(m.reports, ack.GetReportSequence())
	m.mu.Unlock()
	for _, a := range ack.GetSandboxes() {
		m.AckSandboxUpdate(a)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, rev := range revs {
		sb, ok := m.sandboxes[id]
		if ok && sb.rec.Terminal() && sb.rec.Revision == rev {
			m.dropLocked(id)
		}
	}
}

// AckSandboxUpdate applies a sandbox update acknowledgement. An
// acknowledged terminal record is dropped.
func (m *Manager) AckSandboxUpdate(ack *ownsandv1.SandboxUpdateAck) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sb, ok := m.sandboxes[ack.GetSandboxId()]
	if !ok || ack.GetRevision().GetEpoch() != m.epoch || ack.GetRevision().GetCounter() < sb.rec.Revision {
		return
	}
	sb.rec.Acked = true
	if sb.rec.Terminal() {
		m.dropLocked(ack.GetSandboxId())
		return
	}
	if sb.pauseResumeSavePending && !m.canPublishPauseResumeLocked(sb, m.now()) {
		return
	}
	if err := m.saveCurrentRecordLocked(sb); err != nil {
		m.logger.Warn("save acknowledged record failed", "sandbox_id", sb.rec.SandboxID, "error", err)
	}
}

func (m *Manager) dropLocked(id string) {
	sb := m.sandboxes[id]
	if sb != nil && sb.rec.DeleteMarker {
		// Keep the delete marker so that a late create is still rejected;
		// the record stays acknowledged.
		sb.rec.Acked = true
		_ = m.saveRecordLocked(&sb.rec)
		return
	}
	delete(m.sandboxes, id)
	m.removeRecordLocked(id)
}

func (m *Manager) removeRecordLocked(id string) {
	if err := m.st.DeleteSandbox(id); err != nil {
		m.recordRemovals[id] = struct{}{}
		m.logger.Warn("delete sandbox record failed", "sandbox_id", id, "error", err)
		return
	}
	delete(m.recordRemovals, id)
}

// Entries returns the entries of every sandbox, for status output.
func (m *Manager) Entries() []*ownsandv1.SandboxStateEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*ownsandv1.SandboxStateEntry
	for _, sb := range m.sandboxes {
		out = append(out, sb.reportedRecordLocked().Entry(m.epoch))
	}
	return out
}

// RemoveAll stops and deletes every sandbox in the runtime for device
// removal, including pending cleanup with no sandbox record. It also clears
// the snapshot inventory. If runtime deletion or durable marker removal
// fails, it keeps the ID tracked so removal can retry before the local wipe.
func (m *Manager) RemoveAll(ctx context.Context) error {
	if err := m.fenceSnapshotImports(ctx); err != nil {
		return err
	}
	type removalTarget struct {
		sb             *sandbox
		cleanupTracked bool
	}
	m.mu.Lock()
	targets := make(map[string]removalTarget, len(m.sandboxes)+len(m.cleanupPending))
	for id := range m.cleanupPending {
		targets[id] = removalTarget{cleanupTracked: true}
	}
	for id, sb := range m.sandboxes {
		target := targets[id]
		target.sb = sb
		targets[id] = target
		if sb.createCancel != nil {
			sb.createCancel()
		}
	}
	execs := m.execs
	m.mu.Unlock()

	var errs []error
	deleted := make([]string, 0, len(targets))
	for id, target := range targets {
		sb := target.sb
		if sb != nil {
			sb.cmdMu.Lock()
			m.mu.Lock()
			sb.ending = true
			// An admitted create can add a pending cleanup while removal
			// waits for its sandbox command lock.
			target.cleanupTracked = target.cleanupTracked || sb.createCleanupTracked || sb.stopped
			m.mu.Unlock()
		}
		if err := m.deleteVM(ctx, id, target.cleanupTracked); err != nil {
			errs = append(errs, fmt.Errorf("remove sandbox %s: %w", id, err))
		} else {
			deleted = append(deleted, id)
			// Drop the completed sandbox durably now. If a later sandbox
			// fails, a restart then no longer finds this record and does not
			// delete the VM again or commit LOST_ON_DEVICE for it. A record
			// file that cannot be removed stays in recordRemovals, which
			// Tick retries.
			m.mu.Lock()
			delete(m.sandboxes, id)
			m.removeRecordLocked(id)
			m.mu.Unlock()
		}
		if sb != nil {
			if execs != nil {
				execs.SandboxEnded(id, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DEVICE_REMOVED)
			}
			sb.cmdMu.Unlock()
		}
	}
	// Forget only the sandboxes that the runtime deleted. A sandbox whose
	// deletion failed stays tracked, together with its record and VM files
	// on disk, so that the retry of the removal deletes it again instead of
	// leaving a running VM that no record refers to.
	m.mu.Lock()
	for _, id := range deleted {
		delete(m.sandboxes, id)
	}
	if len(errs) == 0 {
		m.snapshots = map[string]*snapshot{}
	}
	m.mu.Unlock()
	return errors.Join(errs...)
}

// removeDirIfExists removes a directory tree.
func removeDirIfExists(dir string) error {
	if err := fsutil.RemoveAll(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
