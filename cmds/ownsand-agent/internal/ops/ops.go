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
	"maps"
	"slices"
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
	// Guest returns the guest helper client of a running or paused sandbox.
	Guest(sandboxID string) (*guestclient.Client, bool)
	// GuestForExecStart authorizes a guest start against the current sandbox
	// state and deadlines. On the first attempt it calls markStarted and
	// renews the idle deadline together under the sandbox manager's lock.
	GuestForExecStart(sandboxID string, markStarted func()) (*guestclient.Client, bool)
	// Touch records sandbox activity, which restarts the idle clock.
	Touch(sandboxID string)
	// TouchFile records file operation activity. Unlike Touch, it does not
	// renew an idle deadline that already elapsed while no exec is running.
	TouchFile(sandboxID string)
	// WithRunning calls fn only when the sandbox is RUNNING, has a VM, and
	// is not ending. It reports whether it called fn. The sandbox cannot
	// start to end until fn returns, so an end that starts later sees what fn
	// registered with the dispatcher. fn runs with the sandbox state locked:
	// it may take dispatcher locks, because the sandbox manager already calls
	// the dispatcher with that lock held, but it must not call the Sandboxes.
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
	// ctx bounds the guest forwarding; cancel ends it. The forwarding
	// goroutine cancels it when forwardExec returns; the kept result in log
	// is independent of it.
	ctx    context.Context
	cancel context.CancelFunc
	// Closing recorded publishes recordErr to the request streams and the
	// forwarding worker. Only a successful save lets the worker start.
	recorded  chan struct{}
	recordErr error
	// evictedAt is set under d.mu while a save has reserved this ended
	// exec's slot. Its result stays available until that save succeeds.
	evictedAt time.Time
	// forwarding is set when the sandbox manager allows the first guest
	// start attempt. An exec waiting to save or to start cannot renew idle TTL.
	forwarding atomic.Bool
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

	mu sync.Mutex
	// closed is set by Close; no exec is admitted afterwards. It is
	// guarded by mu so that it orders admission (and its wg.Add) before or
	// after Close's wg.Wait.
	closed bool
	// execs are the execs with an in-memory log.
	execs map[string]*execOp
	// pending contains the execs that have yet to be saved.
	pending          map[string]struct{}
	savingAdmissions bool
	// Track capacity warnings for each operation group until the sandbox ends.
	execRejections   map[string]capacityRejections
	fileOpRejections map[string]capacityRejections
	// lost remembers accepted exec IDs whose results are no longer kept.
	lost   map[string]persistedExec
	reads  map[string]*fileOp
	writes map[string]*fileOp
	// ended remembers ended or expired operation IDs for 30 minutes.
	ended map[string]time.Time
	// persistMu serializes snapshots and writes of execs.json with the
	// removal fence. Take it before mu. Never take it under a sandbox lock.
	persistMu sync.Mutex
	// persistFenced is guarded by mu and changes only under persistMu.
	persistFenced bool
	// persistHook is guarded by mu. It runs after the snapshot and before
	// the write, while only persistMu is held.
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
		pending:          map[string]struct{}{},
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
	return d, d.persistExecs()
}

// errPersistFenced is returned while device removal fences the exec store.
var errPersistFenced = errors.New("ops: exec records are fenced for the device removal")

// FenceForRemoval stops every write of the exec records: it waits for a save
// that is in flight, rejects unsaved admissions, and prevents later saves
// from re-creating execs.json after removal wipes the state directory.
// ResumeAfterFailedRemoval lifts the fence.
func (d *Dispatcher) FenceForRemoval() {
	d.persistMu.Lock()
	defer d.persistMu.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.persistFenced = true
	d.finishAdmissionsLocked(d.pending, errPersistFenced)
}

// ResumeAfterFailedRemoval lifts the fence of FenceForRemoval after a
// removal attempt that failed and left the agent enrolled. It saves the
// changes that the fenced sweeps made in memory, so that the records on disk
// do not stay behind until the next change.
func (d *Dispatcher) ResumeAfterFailedRemoval() {
	d.persistMu.Lock()
	defer d.persistMu.Unlock()
	d.mu.Lock()
	if !d.persistFenced {
		d.mu.Unlock()
		return
	}
	d.persistFenced = false
	d.mu.Unlock()
	if err := d.saveExecs(); err != nil {
		d.logger.Warn("persist exec records after a failed removal failed", "error", err)
	}
}

func (d *Dispatcher) persistExecs() error {
	d.persistMu.Lock()
	defer d.persistMu.Unlock()
	return d.saveExecs()
}

// persistAdmissions drains pending admissions. Release persistMu between
// writes so a retention sweep or a removal fence can take its turn.
func (d *Dispatcher) persistAdmissions() {
	defer d.wg.Done()
	for d.savePendingAdmissions() {
	}
}

func (d *Dispatcher) savePendingAdmissions() bool {
	d.persistMu.Lock()
	defer d.persistMu.Unlock()
	d.mu.Lock()
	if len(d.pending) == 0 {
		d.savingAdmissions = false
		d.mu.Unlock()
		return false
	}
	d.mu.Unlock()
	// saveExecs reports the result of this write to all its pending execs.
	_ = d.saveExecs()
	return true
}

// saveExecs snapshots the records under mu, then releases it before saving.
// The caller holds persistMu, so no later snapshot can overtake this write.
func (d *Dispatcher) saveExecs() error {
	d.mu.Lock()
	if d.persistFenced {
		d.mu.Unlock()
		return errPersistFenced
	}
	hook := d.persistHook
	pending := maps.Clone(d.pending)
	evictions := d.reserveExecEvictionsLocked()
	records := make([]persistedExec, 0, len(d.execs)+len(d.lost))
	for id, e := range d.execs {
		// A reserved result is evicted if this write succeeds. Its ID
		// stays on disk only for the ordinary at-most-once retention.
		if !e.evictedAt.IsZero() && e.evictedAt.Sub(e.idTime) >= persistedExecRetention {
			continue
		}
		records = append(records, persistedExec{ExecID: id, SandboxID: e.sandboxID, Digest: e.digest, IDTime: e.idTime})
	}
	for _, p := range d.lost {
		records = append(records, p)
	}
	d.mu.Unlock()

	if hook != nil {
		hook()
	}
	err := d.st.SaveExecs(records)

	d.mu.Lock()
	for _, id := range evictions {
		evicted := d.execs[id]
		evictedAt := evicted.evictedAt
		evicted.evictedAt = time.Time{}
		if err == nil {
			d.forgetExecLocked(id, evicted, evictedAt)
			d.ended[id] = evictedAt
			d.logger.Debug("evicted ended exec at sandbox capacity", "sandbox_id", evicted.sandboxID, "exec_id", id)
		}
	}
	d.finishAdmissionsLocked(pending, err)
	d.mu.Unlock()
	return err
}

// reserveExecEvictionsLocked chooses the oldest results only when taking the
// save snapshot. The failure of a previous save can free slots for this batch.
func (d *Dispatcher) reserveExecEvictionsLocked() []string {
	if len(d.pending) == 0 {
		return nil
	}
	type endedExec struct {
		id  string
		end time.Time
	}
	type sandboxCapacity struct {
		held  int
		ended []endedExec
	}
	capacity := map[string]*sandboxCapacity{}
	for id := range d.pending {
		sandboxID := d.execs[id].sandboxID
		if capacity[sandboxID] == nil {
			capacity[sandboxID] = &sandboxCapacity{}
		}
	}
	for id, op := range d.execs {
		slots := capacity[op.sandboxID]
		if slots == nil {
			continue
		}
		slots.held++
		if _, pending := d.pending[id]; pending {
			continue
		}
		if end := op.log.EndTime(); !end.IsZero() {
			slots.ended = append(slots.ended, endedExec{id, end})
		}
	}
	now := d.now()
	var evictions []string
	for _, slots := range capacity {
		excess := slots.held - d.maxHeldExecs
		if excess <= 0 {
			continue
		}
		// Admission caps the pending and running execs combined, so
		// every excess record can be covered by an ended exec.
		slices.SortFunc(slots.ended, func(a, b endedExec) int { return a.end.Compare(b.end) })
		for _, victim := range slots.ended[:excess] {
			d.execs[victim.id].evictedAt = now
			evictions = append(evictions, victim.id)
		}
	}
	return evictions
}

// finishAdmissionsLocked publishes the shared result only to the admissions
// in the snapshot. Registrations that arrived during the write stay pending.
func (d *Dispatcher) finishAdmissionsLocked(batch map[string]struct{}, err error) {
	for id := range batch {
		op := d.execs[id]
		delete(d.pending, id)
		if err != nil {
			delete(d.execs, id)
			op.cancel()
		}
		op.recordErr = err
		close(op.recorded)
	}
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

// HasRunningExec reports whether a guest start was authorized for an exec
// that has not ended. Such an exec keeps the sandbox active.
func (d *Dispatcher) HasRunningExec(sandboxID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, e := range d.execs {
		if e.sandboxID == sandboxID && e.forwarding.Load() && e.log.Final() == nil {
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
		_, pending := d.pending[execID]
		return !pending && e.log.Final() != nil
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
	now := d.now()
	d.mu.Lock()
	changed := false
	for id, e := range d.execs {
		if _, pending := d.pending[id]; pending || !e.evictedAt.IsZero() {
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
		if err := d.persistExecs(); err != nil && !errors.Is(err, errPersistFenced) {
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
