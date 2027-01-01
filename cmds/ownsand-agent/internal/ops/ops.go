// SPDX-License-Identifier: FSL-1.1-ALv2

// Package ops serves the DataFrame operations of the data path (exec, exec
// attach, file read and file write) for both transports, the peer-to-peer
// data channel and the relay connection. It owns the exec bookkeeping
// (at-most-once exec_id, kept output, 10-minute retention that survives
// agent restarts for the at-most-once rule), the admission window and the
// 30-minute memory of operation IDs, the recorded request digests of each
// operation and the relay grant checks of the first request frame.
//
// Requests, output and file data are sandbox content: nothing here logs
// them.
package ops

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-guest/execlog"
	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Retention of the file operation records on the agent: the guest helper
// keeps a read snapshot or a write for 15 minutes after its last use.
const fileOpRetention = 15 * time.Minute

const (
	maxHeldExecsPerSandbox       = 32
	maxHeldFileOpsPerSandbox     = 256
	capacityRejectionLogInterval = 5 * time.Second
)

// persistedExecRetention: an exec_id older than 15 minutes (plus 5 minutes
// of tolerated clock skew) fails the admission window, so a persisted
// exec record is needed only until 20 minutes after its exec_id time.
const persistedExecRetention = datapath.OperationIDMaxAge + datapath.OperationIDMaxFuture

// execStartRetryWindow bounds how long the agent sends the start request of an
// exec again while no guest stream has shown the exec. The guest helper keeps
// the record that deduplicates a start request for execlog.Retention after the
// exec ended, so a later start request could run the command twice. One minute
// is the margin for the helper's sweep interval and clock rounding.
const execStartRetryWindow = execlog.Retention - time.Minute

// KeepaliveInterval is how often an exec stream without output gets a
// keepalive event; the contract requires at least one every 60 seconds.
const KeepaliveInterval = 30 * time.Second

// Sandboxes gives the dispatcher the state and guest connection of each
// sandbox.
type Sandboxes interface {
	// State returns the current state of a sandbox known to the agent.
	State(sandboxID string) (ownsandv1.SandboxState, bool)
	// Guest returns the guest helper client of a running or paused sandbox
	// that is not ending.
	Guest(sandboxID string) (*guestclient.Client, bool)
	// Touch records sandbox activity, which restarts the idle clock.
	Touch(sandboxID string)
	// TouchFile records file operation activity. Unlike Touch, it does not
	// renew an idle deadline that already elapsed while no exec is running.
	TouchFile(sandboxID string)
	// WithRunning calls fn only when the sandbox is RUNNING, has a VM, and
	// is not ending. It reports whether it called fn. The sandbox cannot
	// start to end until fn returns, so an end that starts later sees what fn
	// registered with the dispatcher. fn runs with the sandbox state locked.
	// It may take the dispatcher's state lock, which the manager already
	// takes in that order. It must not call Sandboxes or save exec records.
	WithRunning(sandboxID string, fn func()) bool
}

// Sink sends frames toward the caller. Send blocks while the transport's
// credit window is exhausted and fails when the stream ended.
type Sink interface {
	Send(ctx context.Context, f *ownsandv1.DataFrame) error
}

// GrantCheck is the relay grant of a relay stream.
type GrantCheck struct {
	Kind        ownsandv1.RelayOperationKind
	OperationID string
	// Digest is absent for ATTACH_EXEC grants.
	Digest []byte
}

// Request is the first request frame of a stream.
type Request struct {
	Frame *ownsandv1.DataFrame
	// SandboxID is the sandbox that the session or the grant authorized.
	SandboxID string
	// Grant is set on relay streams.
	Grant *GrantCheck
	// OnAccepted runs when the agent accepts an Exec, AttachExec or
	// ReadFile request, before any output; the relay sends its request
	// accepted notice from it.
	OnAccepted func()
}

// Outcome reports how a request ended, for grant release decisions.
type Outcome struct {
	// Finished: the operation finished on the agent and its result was
	// delivered on this stream (exec result, final read message, write
	// finish result).
	Finished bool
	// Terminal: the request failed with an error that leaves no operation
	// to continue.
	Terminal bool
	// Error is the error frame that was sent, if any.
	Error *ownsandv1.ErrorDetail
}

type execOp struct {
	sandboxID string
	digest    []byte
	idTime    time.Time
	log       *execlog.Log
	// The save result is published by closing saved. Until then the exec
	// reserves a slot and can be ended, but it cannot reach the guest.
	saved   chan struct{}
	saveErr error
	// Under d.mu, evictionAt reserves an ended exec for eviction by a pending
	// admission. Keep the old result available until the replacement is saved.
	evictionAt time.Time
	evicts     *execOp
	// ctx bounds the guest forwarding; cancel ends it. The forwarding
	// goroutine cancels it when forwardExec returns; the kept result in log
	// is independent of it.
	ctx    context.Context
	cancel context.CancelFunc
	// guestRegistered is set when a guest stream delivered an exec event of
	// this exec, which shows that the guest helper registered it. Until then
	// the forwarding sends the start request again after a failed attempt.
	guestRegistered atomic.Bool
}

type capacityRejections struct {
	lastWarning time.Time
	rejected    int
}

type fileOpKind string

const (
	fileOpRead  fileOpKind = "read"
	fileOpWrite fileOpKind = "write"
)

type fileOp struct {
	sandboxID string
	digest    []byte
	lastUse   time.Time
	open      int
}

// persistedExec is the record of one accepted exec_id in execs.json.
type persistedExec struct {
	ExecID    string    `json:"exec_id"`
	SandboxID string    `json:"sandbox_id"`
	Digest    []byte    `json:"digest"`
	IDTime    time.Time `json:"id_time"`
}

// Dispatcher serves data path operations. It is safe for concurrent use.
type Dispatcher struct {
	sb             Sandboxes
	st             *store.Store
	logger         *slog.Logger
	now            func() time.Time
	maxHeldExecs   int
	maxHeldFileOps int

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	// Lock order: persistMu may take mu, and the sandbox manager may take
	// mu. Neither mu nor the manager lock may be held when taking persistMu.
	persistMu sync.Mutex
	mu        sync.Mutex
	// closed is set by Close; no exec is admitted afterwards. It is
	// guarded by mu so that it orders admission (and its wg.Add) before or
	// after Close's wg.Wait.
	closed bool
	// execs are the execs with an in-memory log.
	execs map[string]*execOp
	// Track capacity warnings for each operation group until the sandbox ends.
	execRejections   map[string]capacityRejections
	fileOpRejections map[string]capacityRejections
	// lost remembers accepted exec IDs whose results are no longer kept.
	lost   map[string]persistedExec
	reads  map[string]*fileOp
	writes map[string]*fileOp
	// ended remembers ended or expired operation IDs for 30 minutes.
	ended map[string]time.Time
	// persistFenced is read under mu and changed with both locks held.
	persistFenced bool
	// persistHook runs after taking a snapshot and before writing it.
	persistHook func()
}

// Options configure a Dispatcher.
type Options struct {
	Now    func() time.Time
	Logger *slog.Logger

	// These fields override the per-sandbox limits in tests.
	maxHeldExecs   int
	maxHeldFileOps int
}

// New returns a dispatcher and loads the exec records of an earlier agent
// process.
func New(sb Sandboxes, st *store.Store, opts Options) (*Dispatcher, error) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.maxHeldExecs == 0 {
		opts.maxHeldExecs = maxHeldExecsPerSandbox
	}
	if opts.maxHeldFileOps == 0 {
		opts.maxHeldFileOps = maxHeldFileOpsPerSandbox
	}
	ctx, cancel := context.WithCancel(context.Background())
	d := &Dispatcher{
		sb:               sb,
		st:               st,
		logger:           opts.Logger,
		now:              opts.Now,
		maxHeldExecs:     opts.maxHeldExecs,
		maxHeldFileOps:   opts.maxHeldFileOps,
		ctx:              ctx,
		cancel:           cancel,
		execs:            map[string]*execOp{},
		execRejections:   map[string]capacityRejections{},
		fileOpRejections: map[string]capacityRejections{},
		lost:             map[string]persistedExec{},
		reads:            map[string]*fileOp{},
		writes:           map[string]*fileOp{},
		ended:            map[string]time.Time{},
	}
	var saved []persistedExec
	if err := st.LoadExecs(&saved); err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	now := d.now()
	for _, p := range saved {
		if now.Sub(p.IDTime) < persistedExecRetention {
			d.lost[p.ExecID] = p
		}
	}
	if len(saved) > 0 {
		d.logger.Info("loaded exec records of an earlier agent process", "count", len(d.lost))
	}
	// The dispatcher is still private, so the initial save needs no persistMu.
	return d, d.saveExecsLocked()
}

// FenceForRemoval stops every write of the exec records: it waits for a save
// that is in flight (saves run under persistMu), and every later save does
// nothing. The device removal calls it before it wipes the state directory,
// because the retention sweep keeps running during the removal and would
// otherwise re-create execs.json after the wipe. A new exec is refused while
// the fence is set, because its record must be on disk before the exec runs.
// ResumeAfterFailedRemoval lifts the fence.
func (d *Dispatcher) FenceForRemoval() {
	d.persistMu.Lock()
	defer d.persistMu.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.persistFenced = true
	// Reject admissions the in-flight save did not capture. They must not
	// wait for a failed removal to lift the fence and then run.
	err := fail(ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "agent could not record the exec")
	for _, op := range d.execs {
		if op.pendingSave() {
			d.finishExecSaveLocked(op, err)
		}
	}
}

// ResumeAfterFailedRemoval lifts the fence of FenceForRemoval after a
// removal attempt that failed and left the agent enrolled. It saves the
// changes that the fenced sweeps made in memory, so that the records on disk
// do not stay behind until the next change.
func (d *Dispatcher) ResumeAfterFailedRemoval() {
	d.persistMu.Lock()
	defer d.persistMu.Unlock()
	d.mu.Lock()
	fenced := d.persistFenced
	d.persistFenced = false
	d.mu.Unlock()
	if !fenced {
		return
	}
	if err := d.saveExecsLocked(); err != nil {
		d.logger.Warn("persist exec records after a failed removal failed", "error", err)
	}
}

func (op *execOp) pendingSave() bool {
	select {
	case <-op.saved:
		return false
	default:
		return true
	}
}

func (d *Dispatcher) persistAdmission(op *execOp) error {
	if !op.pendingSave() {
		return op.saveErr
	}
	d.persistMu.Lock()
	defer d.persistMu.Unlock()
	// Another writer may already have saved this admission in its batch.
	if op.pendingSave() {
		if err := d.saveExecsLocked(); err != nil {
			d.logger.Error("persist exec records failed", "exec_id", op.log.ExecID(), "sandbox_id", op.sandboxID, "error", err)
		}
	}
	return op.saveErr
}

// saveExecsLocked saves a snapshot under persistMu, with mu released during
// the write. Admissions after the snapshot belong to the next save.
func (d *Dispatcher) saveExecsLocked() error {
	d.mu.Lock()
	if d.persistFenced {
		d.mu.Unlock()
		return nil
	}
	hook := d.persistHook
	records := make([]persistedExec, 0, len(d.execs)+len(d.lost))
	var pending []*execOp
	for id, op := range d.execs {
		if op.pendingSave() {
			pending = append(pending, op)
		}
		if !op.evictionAt.IsZero() && op.evictionAt.Sub(op.idTime) >= persistedExecRetention {
			continue
		}
		records = append(records, persistedExec{ExecID: id, SandboxID: op.sandboxID, Digest: op.digest, IDTime: op.idTime})
	}
	for _, p := range d.lost {
		records = append(records, p)
	}
	d.mu.Unlock()

	if hook != nil {
		hook()
	}
	err := d.st.SaveExecs(records)
	if len(pending) != 0 {
		var admissionErr error
		if err != nil {
			admissionErr = fail(ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "agent could not record the exec")
		}
		d.mu.Lock()
		for _, op := range pending {
			d.finishExecSaveLocked(op, admissionErr)
		}
		d.mu.Unlock()
	}
	return err
}

// finishExecSaveLocked commits or releases the reserved eviction and
// publishes the save result to every waiter. The caller holds mu.
func (d *Dispatcher) finishExecSaveLocked(op *execOp, err error) {
	if err != nil {
		delete(d.execs, op.log.ExecID())
		op.cancel()
	}
	if evicted := op.evicts; evicted != nil {
		if err == nil {
			id := evicted.log.ExecID()
			d.forgetExecLocked(id, evicted, evicted.evictionAt)
			d.ended[id] = evicted.evictionAt
			d.logger.Debug("evicted ended exec at sandbox capacity", "sandbox_id", op.sandboxID, "exec_id", id)
		}
		evicted.evictionAt = time.Time{}
		op.evicts = nil
	}
	op.saveErr = err
	close(op.saved)
}

// Close refuses new execs, stops the guest forwarding of every exec and
// waits for every admitted forwarding goroutine to finish.
func (d *Dispatcher) Close() {
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
	d.cancel()
	d.wg.Wait()
}

// HasRunningExec reports whether an exec of the sandbox has not ended; a
// running exec keeps the sandbox active.
func (d *Dispatcher) HasRunningExec(sandboxID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, e := range d.execs {
		if e.sandboxID == sandboxID && e.log.Final() == nil {
			return true
		}
	}
	return false
}

// ExecEnded reports whether the exec with execID was accepted and has
// ended, so the data plane can release a relay grant whose stream closed
// before the exec ended. An exec with a discarded result counts as ended
// while its ID is still remembered.
func (d *Dispatcher) ExecEnded(execID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if e, ok := d.execs[execID]; ok {
		return !e.pendingSave() && e.log.Final() != nil
	}
	if _, ok := d.lost[execID]; ok {
		return true
	}
	_, ok := d.ended[execID]
	return ok
}

// SandboxEnded ends every exec of the sandbox that has not ended with a
// sandbox_ended event and stops its guest forwarding.
func (d *Dispatcher) SandboxEnded(sandboxID string, reason ownsandv1.SandboxEndReason) {
	d.mu.Lock()
	delete(d.execRejections, sandboxID)
	delete(d.fileOpRejections, sandboxID)
	var ops []*execOp
	for _, e := range d.execs {
		if e.sandboxID == sandboxID {
			ops = append(ops, e)
		}
	}
	d.mu.Unlock()
	for _, e := range ops {
		e.log.Finish(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_SandboxEnded{SandboxEnded: &ownsandv1.ExecSandboxEnded{Reason: reason}}}, d.now())
		e.cancel()
	}
}

// Sweep forgets execs 10 minutes after they ended, file operations 15
// minutes after their last use and ended IDs after 30 minutes.
func (d *Dispatcher) Sweep() {
	d.persistMu.Lock()
	defer d.persistMu.Unlock()
	now := d.now()
	d.mu.Lock()
	changed := false
	for id, e := range d.execs {
		if e.pendingSave() || !e.evictionAt.IsZero() {
			continue
		}
		if end := e.log.EndTime(); !end.IsZero() && now.Sub(end) >= execlog.Retention {
			d.forgetExecLocked(id, e, now)
			d.ended[id] = now
			changed = true
		}
	}
	for id, p := range d.lost {
		if now.Sub(p.IDTime) >= persistedExecRetention {
			delete(d.lost, id)
			changed = true
		}
	}
	for _, m := range []map[string]*fileOp{d.reads, d.writes} {
		for id, op := range m {
			if op.open == 0 && now.Sub(op.lastUse) >= fileOpRetention {
				d.forgetFileOpLocked(m, id, now)
			}
		}
	}
	for id, at := range d.ended {
		if now.Sub(at) >= datapath.EndedOperationMemory {
			delete(d.ended, id)
		}
	}
	d.mu.Unlock()
	if changed {
		// A fenced save is not a failure: the device removal deletes the
		// records, and a failed removal saves them again when it lifts the
		// fence.
		if err := d.saveExecsLocked(); err != nil {
			d.logger.Warn("persist exec records failed", "error", err)
		}
	}
}

// forgetExecLocked discards the result of an ended exec. Keep its accepted
// record on disk while the exec ID can still pass the admission window.
func (d *Dispatcher) forgetExecLocked(id string, e *execOp, now time.Time) {
	delete(d.execs, id)
	if now.Sub(e.idTime) < persistedExecRetention {
		d.lost[id] = persistedExec{ExecID: id, SandboxID: e.sandboxID, Digest: e.digest, IDTime: e.idTime}
	}
}

// forgetFileOpLocked drops an idle record and keeps its ID in ended memory.
func (d *Dispatcher) forgetFileOpLocked(records map[string]*fileOp, id string, now time.Time) {
	delete(records, id)
	d.ended[id] = now
}

// logCapacityRejectionLocked counts capacity refusals since the previous warning.
func (d *Dispatcher) logCapacityRejectionLocked(rejections map[string]capacityRejections, sandboxID string, now time.Time, limit int, message string) {
	r, warned := rejections[sandboxID]
	r.rejected++
	if !warned || now.Sub(r.lastWarning) >= capacityRejectionLogInterval {
		d.logger.Warn(message, "sandbox_id", sandboxID, "limit", limit, "rejected", r.rejected)
		r.lastWarning = now
		r.rejected = 0
	}
	rejections[sandboxID] = r
}

// Run sweeps every 30 seconds until ctx ends.
func (d *Dispatcher) Run(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.Sweep()
		}
	}
}

func idTime(id string) time.Time {
	t, _ := uuidv7.TimeOf(id)
	return t
}
