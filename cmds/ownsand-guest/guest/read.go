// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Retention rules of the file transfer contract.
const (
	// OperationRetention is how long a read snapshot stays after the last
	// call for its read_id ended, and how long a write stays without a
	// chunk or after its finish.
	OperationRetention = 15 * time.Minute
	// ExpiredMemory is how long the helper remembers an expired read_id or
	// write_id, so a late call fails with not_found instead of starting
	// again. The device agent keeps its own 30-minute memory as well.
	ExpiredMemory = 30 * time.Minute
)

// agentCallLimit is the longest that the device agent holds one read call: the
// absolute lifetime of a peer-to-peer session of the data path contract. The
// stream deadline of a relay grant is shorter.
const agentCallLimit = time.Hour

// inheritedMarkerRetention is how long a helper keeps a read_id marker that it
// found at start, counted from the start or from the last end of a call for
// that read_id, on the helper's own elapsed time. A call that the start of the
// helper interrupted can stay open on the device agent, without any call to
// this helper, until the agent ends its stream (at most agentCallLimit later).
// The agent then keeps the read record for OperationRetention and removes it in
// a periodic sweep, so the helper adds that time twice: the extra time covers
// the sweep.
const inheritedMarkerRetention = agentCallLimit + 2*OperationRetention

// snapshotCopyChunk is how many bytes one copy step moves before the worker
// checks whether the manager was closed. The step is a LimitedReader copy, so
// the kernel copy offload (copy_file_range) stays in use.
const snapshotCopyChunk = 16 << 20

// readCloseGrace is how long Close waits for in-flight snapshot work.
// Filesystem calls can outlive the wait, with snapshot paths fenced by the
// unique directory (see readManager.close). Tests shorten it.
var readCloseGrace = 2 * time.Second

// errReadsClosed is the error of a snapshot that the shutdown of the helper
// ended, or of a read that starts after it.
func errReadsClosed() error {
	return errorf(ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "read: the helper is shutting down")
}

// SnapshotKind says how a read snapshot was made.
type SnapshotKind int

const (
	SnapshotKindUnspecified SnapshotKind = iota
	// SnapshotKindReflink is a copy-on-write clone: a point-in-time view.
	SnapshotKindReflink
	// SnapshotKindCopy is a full copy, checked for identity, size and
	// modification time before and after the copy.
	SnapshotKindCopy
)

func (k SnapshotKind) String() string {
	switch k {
	case SnapshotKindReflink:
		return "reflink"
	case SnapshotKindCopy:
		return "copy"
	}
	return "unspecified"
}

// snapshotFile is the open snapshot that a read call reads its chunks from.
type snapshotFile interface {
	io.ReaderAt
	io.Closer
}

type readEntry struct {
	path     string
	snapshot string
	ready    chan struct{}
	// Set before ready is closed.
	err  error
	size int64
	kind SnapshotKind
	// Guarded by readManager.mu.
	open    int
	lastEnd time.Time
}

// readRemoval reserves a snapshot path until removal succeeds or finds it
// absent. Its state is guarded by readManager.mu.
type readRemoval struct {
	path   string
	active bool
	failed bool
}

// readManager keeps one private snapshot per read_id.
type readManager struct {
	mu sync.Mutex
	// dir is the snapshot directory of this manager: a directory with a
	// unique name inside the reads directory of the state directory (see
	// newReadManager).
	dir string
	// idDir holds one durable marker file per read_id whose snapshot was
	// prepared. Unlike dir, it survives a helper restart (see readIDMarker).
	idDir string
	// inherited holds the marker paths that this manager found at start, each
	// with the time from which its retention counts (see
	// inheritedMarkerRetention). Guarded by mu.
	inherited map[string]time.Time
	// removing holds a channel for each inherited marker path that a sweep
	// reserved for removal, closed when the removal ends. Guarded by mu.
	removing map[string]chan struct{}
	entries  map[string]*readEntry
	expired  map[string]time.Time
	// pending tracks queued, active and failed removals independently of
	// expired. After the read entry is gone, each sweep retries failed
	// removals. Guarded by mu.
	pending map[string]*readRemoval
	// pendingMarkers tracks the markers of expired read_ids whose removal failed,
	// independently of pending (the snapshot file) and of expired (the memory of
	// the read_id), so that a marker survives neither the end of the expiry
	// memory nor the removal of its snapshot. The sweep retries each entry, and a
	// later read of the same read_id settles it before it publishes a marker.
	// Guarded by mu.
	pendingMarkers map[string]*markerRetry
	now            func() time.Time
	retention      time.Duration
	logger         *slog.Logger
	// closed fences new reads, creates, and publication under mu. Closing
	// stop also ends running copies. wg counts preparation workers and
	// removals started by admission or sweep.
	closed bool
	stop   chan struct{}
	wg     sync.WaitGroup
	// copyHook runs between the copy and the second check, and forceCopy
	// skips the reflink attempt; tests use them.
	copyHook  func()
	forceCopy bool
	// openHook runs between the first stat of the source path and the open
	// of it; tests use it to swap the path deterministically.
	openHook func()
	// statSourceFile reads the metadata of the open source descriptor; nil
	// means (*os.File).Stat. Tests replace it to fail the descriptor stat.
	statSourceFile func(*os.File) (os.FileInfo, error)
	// reflinkFile clones the source into the snapshot; nil means reflink.
	// Tests replace it to take the reflink branch on any file system.
	reflinkFile func(dst, src *os.File) error
	// openSnapshot opens a snapshot file for reading chunks; nil means
	// os.Open. Tests replace it to stall a chunk read.
	openSnapshot func(path string) (snapshotFile, error)
	// Tests replace these filesystem calls to stall or fail snapshot I/O.
	// Nil uses os.OpenFile, (*os.File).Close or os.Remove.
	createFile    func(path string, flag int, perm os.FileMode) (*os.File, error)
	closeSnapshot func(*os.File) error
	removeFile    func(path string) error
	// Tests replace these marker calls to stall or fail marker I/O. Nil uses
	// os.Stat, the marker touch below or os.Remove.
	statMarker   func(path string) error
	touchMarker  func(path string, at time.Time, create bool) error
	removeMarker func(path string) error
	// Tests replace these steps of the default marker touch to fail them after
	// the marker file exists. Nil uses (*os.File).Close or os.Chtimes.
	closeMarker   func(*os.File) error
	chtimesMarker func(path string, atime, mtime time.Time) error
	// markerQueue holds the marker updates that the marker worker has not run
	// yet, by read_id. Guarded by mu. markerWorker says that the worker runs.
	markerQueue  map[string]markerUpdate
	markerWorker bool
	// markerBusy holds a channel for each marker call (refresh or removal)
	// that the worker runs, closed when the call ends. Guarded by mu.
	markerBusy map[string]chan struct{}
}

// markerRetry is the failed removal of the marker of one expired read_id. Its
// state is guarded by readManager.mu.
type markerRetry struct {
	// done is non-nil while a retry runs, and closed when that retry ends.
	done chan struct{}
}

// markerUpdate is a queued change of one read_id marker.
type markerUpdate struct {
	remove bool
	at     time.Time
	// active records that a call for the read_id is open.
	active bool
}

// open opens the snapshot file at path for one read call.
func (m *readManager) open(path string) (snapshotFile, error) {
	if m.openSnapshot != nil {
		return m.openSnapshot(path)
	}
	return os.Open(path)
}

// newReadManager clears root and creates the snapshot directory of the new
// manager in it with a unique name. The unique name is the fence against a
// worker of an earlier manager that outlived its close: the worker keeps
// absolute paths into its own snapshot directory, which this function's
// RemoveAll deleted and never recreates under that name, so the worker
// cannot create or remove anything in the new manager's directory.
func newReadManager(root string, now func() time.Time, logger *slog.Logger) (*readManager, error) {
	// Snapshots of an earlier helper process are unreachable: no read_id
	// state survives a restart.
	if err := clearReadRoot(root, logger); err != nil {
		return nil, fmt.Errorf("guest: clear read snapshots: %w", pathFree(err))
	}
	if err := mkdirPrivateAll(root); err != nil {
		return nil, fmt.Errorf("guest: create read snapshot directory: %w", pathFree(err))
	}
	dir, err := os.MkdirTemp(root, snapshotDirPrefix)
	if err != nil {
		return nil, fmt.Errorf("guest: create read snapshot directory: %w", pathFree(err))
	}
	// MkdirTemp applies the umask and never repairs owner bits, unlike
	// mkdirPrivateAll. Under a restrictive umask such as 0200 the directory
	// would reject the snapshot file of every read.
	if err := repairPrivateDir(dir); err != nil {
		return nil, fmt.Errorf("guest: create read snapshot directory: %w", pathFree(err))
	}
	idDir := filepath.Join(filepath.Dir(root), readIDDirName)
	if err := mkdirPrivateAll(idDir); err != nil {
		return nil, fmt.Errorf("guest: create read marker directory: %w", pathFree(err))
	}
	return &readManager{
		stop:           make(chan struct{}),
		dir:            dir,
		idDir:          idDir,
		inherited:      inheritReadIDMarkers(idDir, now(), logger),
		removing:       map[string]chan struct{}{},
		entries:        map[string]*readEntry{},
		expired:        map[string]time.Time{},
		pending:        map[string]*readRemoval{},
		markerQueue:    map[string]markerUpdate{},
		markerBusy:     map[string]chan struct{}{},
		now:            now,
		retention:      OperationRetention,
		logger:         logger,
		pendingMarkers: map[string]*markerRetry{},
	}, nil
}

// snapshotDirPrefix is the name prefix of the unique snapshot directory of one
// read manager.
const snapshotDirPrefix = "snapshots-"

// readIDDirName is the directory next to the reads directory that keeps the
// read_id markers. clearReadRoot never touches it.
const readIDDirName = "read-ids"

// A read_id marker records that a snapshot became ready for the read_id. The
// snapshots of an earlier helper process are deleted at start, and a resumed
// read that re-snapshotted the file could return bytes of a newer version after
// bytes of the older one, which the agent cannot detect. A marker without an
// in-memory entry therefore means "the snapshot was lost": begin fails the call
// instead of snapshotting again. The marker name is a hash of the read_id, so
// it needs no escaping.
func (m *readManager) readIDMarker(readID string) string {
	sum := sha256.Sum256([]byte(readID))
	return filepath.Join(m.idDir, hex.EncodeToString(sum[:]))
}

// Marker states. The first byte of a marker file records whether a call for
// the read_id was open when the marker was last written, and the modification
// time records when that was. A start reads neither (see inheritReadIDMarkers).
// The helper still writes both, because an earlier helper version on the same
// state directory decides from them which markers it removes.
const (
	markerStateActive byte = 'a'
	markerStateIdle   byte = 'i'
)

func markerStateOf(active bool) byte {
	if active {
		return markerStateActive
	}
	return markerStateIdle
}

// writeReadIDMarker creates the marker (create) or updates it: it records the
// state (active says that a call is open) and sets the modification time to at.
// The state is one byte written in place without a truncate, so that a crash
// never leaves a torn state, and an update never recreates a removed marker. A
// marker that this call created gets mode 0600 regardless of the umask. It is
// complete only when the create, the mode change, the state write, the close
// and the time update all succeeded: on a failure after the
// file exists, the call removes the file it created, so that no marker outlives
// a preparation that published nothing (a retry of the read_id would otherwise
// fail with aborted although no snapshot was ever served). A marker that
// predates the call is never removed. A rollback whose removal fails is
// recorded in m.pendingMarkers, so that the marker of an unpublished
// preparation is not forgotten. It performs file system calls: never call it
// with m.mu held.
func (m *readManager) writeReadIDMarker(readID string, at time.Time, create, active bool) error {
	if m.touchMarker != nil {
		return m.touchMarker(m.readIDMarker(readID), at, create)
	}
	path := m.readIDMarker(readID)
	chtimes := m.chtimesMarker
	if chtimes == nil {
		chtimes = os.Chtimes
	}
	closeMarker := m.closeMarker
	if closeMarker == nil {
		closeMarker = (*os.File).Close
	}
	created := false
	var f *os.File
	var err error
	if create {
		// O_EXCL tells a file that this call creates from one that predates it.
		created = true
		f, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, fs.ErrExist) {
			created = false
			f, err = os.OpenFile(path, os.O_WRONLY, 0o600)
		}
	} else {
		f, err = os.OpenFile(path, os.O_WRONLY, 0o600)
	}
	if err != nil {
		return err
	}
	if created {
		// The umask applied to the create mode. Without owner write access the
		// helper could not reopen the marker to record the end of the call.
		err = repairPrivateFile(f)
	}
	if err == nil {
		_, err = f.WriteAt([]byte{markerStateOf(active)}, 0)
	}
	if closeErr := closeMarker(f); err == nil {
		err = closeErr
	}
	if err == nil {
		err = chtimes(path, at, at)
	}
	if err != nil && created {
		// The cleanup is a new marker call: start none after close, because a
		// replacement helper can own the state directory and the marker of this
		// read_id. A stale marker only makes a retry fail with aborted until the
		// replacement prunes it.
		if m.markerOpsClosed() {
			m.logger.Warn("keep read marker of a failed publication after close", "read_id", readID)
		} else {
			// A removal that fails stays pending (see pendingMarkers), so that the
			// next preparation of the read_id retries it and the sweep clears it
			// even when no read comes. Otherwise the leftover marker would make
			// that preparation fail with aborted, as if a snapshot had been served.
			// The record exists before the caller sees the failure.
			m.removeExpiredMarker(readID)
		}
	}
	return err
}

// admitMarkerOp atomically checks the close fence and registers one marker
// call in m.wg, so that close either rejects the call before it starts or
// waits for it within its grace. Without this registration a close between a
// check of m.stop and the file system call lets a new marker call start after
// the fence, and a call that no worker registered is invisible to close. The
// caller runs the file system call outside m.mu and calls the returned release
// function when it ends. It reports false, and returns no release function,
// when the manager is closed.
func (m *readManager) admitMarkerOp() (release func(), ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, false
	}
	// Add under mu, so that close never waits while a call is added.
	m.wg.Add(1)
	return m.wg.Done, true
}

// markerOpsClosed reports whether close fenced marker calls. It takes m.mu
// briefly: never call it with m.mu held.
func (m *readManager) markerOpsClosed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closed
}

// settleMarkerRemoval finishes the marker removal that expiry queued for
// readID before the marker lookup, so that a read_id which expired and was
// forgotten starts a fresh snapshot instead of failing with aborted because
// the marker worker is behind. It also waits for a sweep that removes the
// inherited marker of readID, so that no call finds a marker that is about to
// disappear: the call would fail with aborted and then lose its marker. It also
// settles a marker removal that failed earlier (see pendingMarkers): it retries
// that removal, and fails with unavailable while the removal still fails, so
// that the new marker is never published next to the retired one and a retry
// never deletes the new marker. It runs in the preparation worker, off the call
// path, and ends early with unavailable when the manager closes.
func (m *readManager) settleMarkerRemoval(readID string) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errReadsClosed()
	}
	u, queued := m.markerQueue[readID]
	queued = queued && u.remove
	if queued {
		delete(m.markerQueue, readID)
	}
	running := m.markerBusy[readID]
	removing := m.removing[m.readIDMarker(readID)]
	m.mu.Unlock()
	if queued && !m.removeExpiredMarker(readID) {
		return errReadRemovalPending()
	}
	for _, done := range [...]chan struct{}{running, removing} {
		if done == nil {
			continue
		}
		select {
		case <-done:
		case <-m.stop:
			return errReadsClosed()
		}
	}
	return m.retryPendingMarker(readID)
}

// removeMarkerNow removes the marker of an expired readID in the calling
// goroutine, without a race against the marker worker: it takes over a queued
// update, which expiry supersedes, and waits for a call of the worker that
// already runs, so the removal never overlaps a time refresh of the same
// marker (on Windows an open file cannot be deleted) and no refresh runs after
// it (only end queues one, and an expired read has no entry). The removal is
// registered in m.wg under m.mu before the wait, so that close gives it the
// read grace like any other marker call. After close it starts no call and
// leaves the marker, also when close came while it waited for a busy marker: a
// replacement helper can own the state directory, and a stale marker only
// makes a retry fail with aborted until the replacement prunes it. It performs
// file system calls: never call it with m.mu held.
func (m *readManager) removeMarkerNow(readID string) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	delete(m.markerQueue, readID)
	busy := m.markerBusy[readID]
	// Add under mu, so that close never waits while a call is added.
	m.wg.Add(1)
	m.mu.Unlock()
	defer m.wg.Done()
	if busy != nil {
		select {
		case <-busy:
		case <-m.stop:
		}
	}
	// Check the fence after the wait, whichever case ended it: a ready busy
	// channel and a closed stop channel can both be ready, and select then picks
	// either one.
	if m.markerOpsClosed() {
		return
	}
	m.removeExpiredMarker(readID)
}

// readIDMarkerExists reports whether the marker exists. Only a definite
// absence (fs.ErrNotExist) means that no marker exists; any other lookup error
// (for example EIO or EACCES) leaves the question open and is returned, so that
// a read_id whose snapshot an earlier helper served is never snapshotted again
// because of a transient file system fault. It performs file system calls:
// never call it with m.mu held.
func (m *readManager) readIDMarkerExists(readID string) (bool, error) {
	stat := m.statMarker
	if stat == nil {
		stat = func(path string) error { _, err := os.Stat(path); return err }
	}
	err := stat(m.readIDMarker(readID))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	}
	return false, err
}

// deleteReadIDMarker deletes the marker and returns the error of a failed
// removal, which it logs; a missing marker is not an error. It performs file
// system calls: never call it with m.mu held.
func (m *readManager) deleteReadIDMarker(readID string) error {
	remove := m.removeMarker
	if remove == nil {
		remove = os.Remove
	}
	if err := remove(m.readIDMarker(readID)); err != nil && !errors.Is(err, os.ErrNotExist) {
		m.logger.Warn("remove read marker failed", "read_id", readID, "error", sanitizedError(err))
		return err
	}
	return nil
}

// removeExpiredMarker deletes the marker of an expired readID, or the marker
// that a failed publication of readID created (see writeReadIDMarker), and
// reports whether it is gone. A failed removal is recorded in m.pendingMarkers,
// so that a later sweep or preparation of the same read_id retries it. It
// performs file system calls: never call it with m.mu held.
func (m *readManager) removeExpiredMarker(readID string) bool {
	err := m.deleteReadIDMarker(readID)
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.pendingMarkers[readID]
	if err != nil {
		if p == nil {
			m.pendingMarkers[readID] = &markerRetry{}
		}
		return false
	}
	// A retry that runs clears its own record.
	if p != nil && p.done == nil {
		delete(m.pendingMarkers, readID)
	}
	return true
}

// retryPendingMarker retries the failed marker removal of readID and returns
// nil when none is pending or the retry removed the marker. It returns
// unavailable while the removal still fails, and also when the manager is
// closed: after close no marker call starts, because a replacement helper can
// own the state directory and the marker of this read_id. One retry runs per
// read_id at a time. A caller that finds a retry that runs waits for it and
// then decides again, so a retry never overlaps another removal, a refresh or
// the publication of a marker of the same read_id: a read of the read_id
// publishes only after its settle (see settleMarkerRemoval) found no pending
// marker. It performs file system calls: never call it with m.mu held.
func (m *readManager) retryPendingMarker(readID string) error {
	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return errReadsClosed()
		}
		p := m.pendingMarkers[readID]
		if p == nil {
			m.mu.Unlock()
			return nil
		}
		if p.done != nil {
			done := p.done
			m.mu.Unlock()
			select {
			case <-done:
				continue
			case <-m.stop:
				return errReadsClosed()
			}
		}
		p.done = make(chan struct{})
		busy := m.markerBusy[readID]
		// Add under mu, so that close never waits while a call is added.
		m.wg.Add(1)
		m.mu.Unlock()
		err := m.runMarkerRetry(readID, busy)
		m.mu.Lock()
		close(p.done)
		p.done = nil
		if err == nil && m.pendingMarkers[readID] == p {
			delete(m.pendingMarkers, readID)
		}
		m.mu.Unlock()
		m.wg.Done()
		switch {
		case err == nil:
			m.logger.Info("read marker removed after retry", "read_id", readID)
			return nil
		case errors.Is(err, errMarkerRetryClosed):
			return errReadsClosed()
		}
		return errReadRemovalPending()
	}
}

// errMarkerRetryClosed tells retryPendingMarker that close ended a retry.
var errMarkerRetryClosed = errors.New("read manager closed")

// runMarkerRetry waits for the marker call of the worker that runs for readID,
// so that the removal never overlaps a refresh of the same marker, and then
// removes the marker unless close came meanwhile.
func (m *readManager) runMarkerRetry(readID string, busy chan struct{}) error {
	if busy != nil {
		select {
		case <-busy:
		case <-m.stop:
		}
	}
	// Check the fence after the wait, whichever case ended it.
	if m.markerOpsClosed() {
		return errMarkerRetryClosed
	}
	return m.deleteReadIDMarker(readID)
}

// queueMarkerLocked schedules a marker update for the marker worker, so that
// no hot path (call end, expiry) waits for marker I/O. A removal is never
// replaced by a later time refresh. The worker is counted in m.wg, and it
// stops when the manager closes: after close no new marker call starts, so
// only a call that was already submitted can outlive the state directory
// handoff (see close). The caller holds m.mu.
func (m *readManager) queueMarkerLocked(readID string, u markerUpdate) {
	if m.closed {
		return
	}
	if prev, ok := m.markerQueue[readID]; ok && prev.remove && !u.remove {
		return
	}
	m.markerQueue[readID] = u
	if m.markerWorker {
		return
	}
	m.markerWorker = true
	// Add under mu, so that close never waits while a worker is added.
	m.wg.Add(1)
	go m.runMarkerWorker()
}

// runMarkerWorker applies the queued marker updates one at a time.
func (m *readManager) runMarkerWorker() {
	defer m.wg.Done()
	for {
		m.mu.Lock()
		if m.closed || len(m.markerQueue) == 0 {
			m.markerWorker = false
			m.mu.Unlock()
			return
		}
		var id string
		var u markerUpdate
		for id, u = range m.markerQueue {
			break
		}
		delete(m.markerQueue, id)
		busy := make(chan struct{})
		m.markerBusy[id] = busy
		m.mu.Unlock()
		if u.remove {
			// A failed removal is recorded for the sweep to retry.
			m.removeExpiredMarker(id)
		} else {
			// Best effort: a stale time only makes the marker expire earlier, and a
			// stale state only makes a restart treat the read as completed. A
			// marker that expiry already removed is not a failure.
			if err := m.writeReadIDMarker(id, u.at, false, u.active); err != nil && !errors.Is(err, fs.ErrNotExist) {
				m.logger.Warn("update read marker failed", "read_id", id, "error", sanitizedError(err))
			}
		}
		m.mu.Lock()
		delete(m.markerBusy, id)
		m.mu.Unlock()
		close(busy)
	}
}

// inheritReadIDMarkers returns the markers of earlier helper processes, each
// with now as the time from which its retention counts. A start removes none of
// them, whatever its state and modification time say. The device agent expires
// a read on its own elapsed time, in a periodic sweep, so it can still resume a
// read whose marker looks old here: the guest wall clock can be ahead of the
// agent's elapsed time, an open call leaves the marker untouched, and the update
// for a reopened read can still be queued when a helper stops. The files are not
// read, so a read fault cannot make a marker look expired. The sweep removes a
// marker after inheritedMarkerRetention (see dueInheritedLocked). A helper that
// restarts again starts that time again.
func inheritReadIDMarkers(dir string, now time.Time, logger *slog.Logger) map[string]time.Time {
	inherited := map[string]time.Time{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		// ReadDir returns the entries that it read before the error. A marker
		// that is not listed stays until a later start lists it.
		logger.Warn("list read markers failed", "error", sanitizedError(err))
	}
	for _, entry := range entries {
		inherited[filepath.Join(dir, entry.Name())] = now
	}
	return inherited
}

// dueInheritedLocked takes the inherited markers whose retention has passed at
// now out of m.inherited and returns their paths. A marker of a read_id with an
// entry stays: a call for it is checking the marker. It reserves each returned
// path in m.removing, so that a call that starts later waits for the removal
// (see settleMarkerRemoval). The caller holds m.mu, and passes every returned
// path to removeInheritedMarker without it. A removal that fails is left to the
// next start.
func (m *readManager) dueInheritedLocked(now time.Time) []string {
	if len(m.inherited) == 0 {
		return nil
	}
	held := make(map[string]bool, len(m.entries))
	for id := range m.entries {
		held[m.readIDMarker(id)] = true
	}
	var due []string
	for path, since := range m.inherited {
		if !held[path] && now.Sub(since) >= inheritedMarkerRetention {
			due = append(due, path)
			delete(m.inherited, path)
			m.removing[path] = make(chan struct{})
		}
	}
	return due
}

// removeInheritedMarker removes one expired inherited marker and ends its
// reservation. It starts no call after close, because a replacement helper can
// own the state directory. It performs file system calls: never call it with
// m.mu held.
func (m *readManager) removeInheritedMarker(path string) {
	defer func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		close(m.removing[path])
		delete(m.removing, path)
	}()
	release, ok := m.admitMarkerOp()
	if !ok {
		return
	}
	defer release()
	remove := m.removeMarker
	if remove == nil {
		remove = os.Remove
	}
	if err := remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		m.logger.Warn("remove old read marker failed", "error", sanitizedError(err))
	}
}

// begin registers one call for readID. The first call starts a worker to
// settle any pending removal, check the read_id marker and prepare the
// snapshot.
func (m *readManager) begin(readID, path string) (*readEntry, error) {
	if err := checkGuestPath(path); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, errReadsClosed()
	}
	if _, gone := m.expired[readID]; gone {
		return nil, errorf(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "read expired")
	}
	removal := m.pending[readID]
	if removal != nil && removal.active {
		return nil, errReadRemovalPending()
	}
	if e, ok := m.entries[readID]; ok {
		if e.path != nativePath(path) {
			return nil, errorf(ownsandv1.ErrorCode_ERROR_CODE_ALREADY_EXISTS, "read_id is bound to another path")
		}
		// An idle read past its retention time is expired even when no sweep
		// has run yet, so a late call never resumes it.
		if now := m.now(); m.retireIdleLocked(readID, e, now) {
			m.queueMarkerLocked(readID, markerUpdate{remove: true})
			m.logger.Info("read expired", "read_id", readID)
			return nil, errorf(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "read expired")
		}
		if e.open == 0 && e.err == nil {
			select {
			case <-e.ready:
				// A call is open again: record it, so that a restart during the
				// call leaves it active for an earlier helper version (see the
				// marker states).
				// The marker worker applies it; begin never waits for it.
				m.queueMarkerLocked(readID, markerUpdate{at: m.now(), active: true})
			default:
			}
		}
		e.open++
		return e, nil
	}
	// No entry: either a new read_id, or one whose snapshot an earlier helper
	// process owned. The worker looks for the marker of the second kind and
	// fails the entry (see readIDMarker), so that no marker I/O runs here
	// under mu or on the call path.
	e := &readEntry{
		path:     nativePath(path),
		snapshot: filepath.Join(m.dir, readID),
		ready:    make(chan struct{}),
		open:     1,
	}
	m.entries[readID] = e
	// Reserve the old path before starting the worker. Other callers still
	// get unavailable while the previous snapshot is being removed.
	if removal != nil {
		removal.active = true
	}
	// Add under mu, so that close never waits while a worker is added.
	m.wg.Add(1)
	go m.prepare(readID, e, removal)
	return e, nil
}

func errReadRemovalPending() error {
	return errorf(ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE,
		"read: the earlier snapshot of this read_id could not be removed yet")
}

// close fences read admission and snapshot publication. It waits for
// snapshot work for at most grace, so that the caller can release the state
// directory lock afterwards. It reports whether all snapshot work ended.
//
// Filesystem calls can outlive close. A worker can finish a create reserved
// before the fence and remove its partial file. These operations address
// only the worker's unique snapshot directory. On Windows open handles can
// keep that directory until they close. A waiting handler is released by its
// own cancellation or the preparation result. close is safe to call more
// than once.
func (m *readManager) close(grace time.Duration) bool {
	m.mu.Lock()
	if !m.closed {
		m.closed = true
		close(m.stop)
	}
	m.mu.Unlock()
	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		m.logger.Warn("read snapshot workers still running after close", "grace_ms", grace.Milliseconds())
		return false
	}
}

// end ends one call. A failed snapshot is forgotten when its last call
// ends, or by prepare when the failure comes after the last call ended, so a
// retry can try again. A snapshot that succeeded after the last call ended
// stays until the retention time passes.
func (m *readManager) end(readID string, e *readEntry) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e.open--
	e.lastEnd = m.now()
	// The device agent counts its retention from this call end too.
	if marker := m.readIDMarker(readID); !m.inherited[marker].IsZero() {
		m.inherited[marker] = e.lastEnd
	}
	if e.err == nil {
		select {
		case <-e.ready:
			// The marker worker applies the state and the time; end never
			// waits for it. The marker stays active while another call is open.
			m.queueMarkerLocked(readID, markerUpdate{at: e.lastEnd, active: e.open > 0})
		default:
		}
	}
	if e.open == 0 {
		select {
		case <-e.ready:
			if e.err != nil && m.entries[readID] == e {
				delete(m.entries, readID)
			}
		default:
		}
	}
}

// prepare makes the snapshot and publishes the result. It publishes under
// m.mu so that cleanup is recorded before the last call can forget the
// failed entry. If the last call already ended, prepare forgets the entry.
func (m *readManager) prepare(readID string, e *readEntry, removal *readRemoval) {
	defer m.wg.Done()
	var kind SnapshotKind
	var size int64
	var created bool
	var err error
	m.mu.Lock()
	if removal != nil {
		if m.closed {
			removal.active = false
			err = errReadsClosed()
		} else {
			m.removeSnapshot(readID, removal)
			if m.closed {
				err = errReadsClosed()
			} else if removal.failed {
				err = errReadRemovalPending()
			}
		}
	}
	if err == nil {
		m.mu.Unlock()
		kind, size, created, err = m.prepareSnapshot(readID, e)
		m.mu.Lock()
	}
	if m.closed {
		err = errReadsClosed()
	} else if err == nil && m.entries[readID] != e {
		// Defense in depth: sweep skips an entry whose snapshot is still
		// being prepared, so no path forgets the entry before this point.
		// Treat a snapshot with no entry as a preparation failure.
		err = errorf(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "read expired")
	}
	if err != nil {
		// makeSnapshot has closed its handles. Only remove a file that it
		// created, and track a failed removal before publishing the error.
		if created {
			removal := &readRemoval{path: e.snapshot, active: true}
			m.pending[readID] = removal
			m.removeSnapshot(readID, removal)
			if m.closed {
				err = errReadsClosed()
			}
		}
		e.err = err
		// No call is left to receive the failure, and sweep keeps no
		// failed entry. Forget it so the next call can retry the read_id.
		if e.open == 0 && m.entries[readID] == e {
			delete(m.entries, readID)
		}
		close(e.ready)
		m.mu.Unlock()
		m.logger.Info("read snapshot failed", "read_id", readID, "error", err.Error())
		return
	}
	e.kind, e.size = kind, size
	if e.open == 0 {
		// No call is left, and the last call may have ended long before the
		// snapshot became ready. Start the retention time now, so that a
		// snapshot that succeeds after the last call ended stays available
		// for a later call of the same read_id for the whole retention time.
		e.lastEnd = m.now()
		// The marker was recorded as active at publication and no call ended
		// after it, so record the end now.
		m.queueMarkerLocked(readID, markerUpdate{at: e.lastEnd})
	}
	close(e.ready)
	m.mu.Unlock()
	m.logger.Info("read snapshot ready", "read_id", readID, "kind", kind.String(), "size_bytes", size)
}

// prepareSnapshot runs the I/O of a preparation without m.mu: the marker
// check, the snapshot and the marker record. It records the marker before the
// snapshot is published, so that no call reads a snapshot whose read_id a
// restart could not recognize. A preparation that fails serves nothing and
// leaves no marker, so a retry may snapshot again. A preparation that close
// ends before it admits the marker call writes no marker. A preparation that
// close ended after the marker call was admitted keeps the marker: the helper cannot
// remove it without the risk of deleting the marker of a replacement helper,
// and a stale marker only makes a retry fail with aborted.
func (m *readManager) prepareSnapshot(readID string, e *readEntry) (kind SnapshotKind, size int64, created bool, err error) {
	if err := m.settleMarkerRemoval(readID); err != nil {
		return 0, 0, false, err
	}
	exists, err := m.readIDMarkerExists(readID)
	if err != nil {
		// The marker state is unknown: serve nothing and leave the marker and the
		// snapshot directory untouched, so a retry after the fault clears decides
		// again from the real marker state.
		m.logger.Warn("read marker lookup failed", "read_id", readID, "error", sanitizedError(err))
		return 0, 0, false, fsError("read", err)
	}
	if exists {
		m.logger.Warn("read snapshot lost after helper restart", "read_id", readID)
		return 0, 0, false, errorf(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "read: the snapshot was lost after the helper restarted")
	}
	kind, size, created, err = m.makeSnapshot(e.path, e.snapshot)
	if err != nil {
		return kind, size, created, err
	}
	// Admit the marker call atomically with the close fence: start no marker
	// call after close, because a replacement helper can own the state
	// directory. A close before the admission leaves no marker, so a retry
	// snapshots again.
	// Read the clock first: it is not part of the marker call, and a close that
	// comes while it runs must still reject the call.
	at := m.now()
	release, ok := m.admitMarkerOp()
	if !ok {
		return kind, size, true, errReadsClosed()
	}
	markErr := m.writeReadIDMarker(readID, at, true, true)
	release()
	if markErr != nil {
		return kind, size, true, fsError("read snapshot", markErr)
	}
	return kind, size, created, nil
}

// makeSnapshot reports whether it created dst, even if preparation failed.
func (m *readManager) makeSnapshot(src, dst string) (kind SnapshotKind, size int64, created bool, err error) {
	// statSource captures the identity of the file together with its size
	// and modification time, so that the comparisons below detect a path
	// that was swapped after this stat on every platform.
	before, err := statSource(src)
	if err != nil {
		return 0, 0, false, fsError("read", err)
	}
	if !before.Mode().IsRegular() {
		return 0, 0, false, errorf(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "read: path is not a regular file")
	}
	if m.openHook != nil {
		m.openHook()
	}
	in, err := openSource(src)
	if err != nil {
		return 0, 0, false, fsError("read", err)
	}
	defer in.Close()
	// The pathname may have been swapped between the stat and the open, so
	// the descriptor that is copied must itself be the validated file.
	// A descriptor that cannot be read for metadata is a file system failure,
	// not a change of the file, unless the file is gone.
	inInfo, statErr := m.statSourceDescriptor(in)
	if statErr != nil {
		if errors.Is(statErr, fs.ErrNotExist) {
			return 0, 0, false, errorf(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "read: file changed during the snapshot copy")
		}
		m.logSourceStatFailure("before_create", statErr)
		return 0, 0, false, fsError("read", statErr)
	}
	if !inInfo.Mode().IsRegular() || !os.SameFile(before, inInfo) {
		return 0, 0, false, errorf(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "read: file changed during the snapshot copy")
	}
	// Reserve creation under mu. The registered worker owns dst and the
	// wait group accounts for its I/O. Close can fence publication while
	// the create is in progress.
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return 0, 0, false, errReadsClosed()
	}
	m.mu.Unlock()
	create := m.createFile
	if create == nil {
		create = os.OpenFile
	}
	out, err := create(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, 0, false, fsError("read snapshot", err)
	}
	closeSnapshot := m.closeSnapshot
	if closeSnapshot == nil {
		closeSnapshot = (*os.File).Close
	}
	defer func() {
		if closeErr := closeSnapshot(out); closeErr != nil && err == nil {
			err = fsError("read snapshot", closeErr)
		}
	}()
	// The create applied the umask. Under a restrictive umask such as 0400 the
	// file would be write-only, and the chunk reads could not reopen it.
	if err := repairPrivateFile(out); err != nil {
		return 0, 0, true, fsError("read snapshot", err)
	}
	select {
	case <-m.stop:
		return 0, 0, true, errReadsClosed()
	default:
	}
	cloneFile := m.reflinkFile
	if cloneFile == nil {
		cloneFile = reflink
	}
	if !m.forceCopy && cloneFile(out, in) == nil {
		st, err := out.Stat()
		if err != nil {
			return 0, 0, true, fsError("read snapshot", err)
		}
		unchanged, statErr := m.sourceUnchanged(before, in, src)
		if statErr != nil {
			m.logSourceStatFailure("after_reflink", statErr)
			return 0, 0, true, fsError("read", statErr)
		}
		if !unchanged {
			return 0, 0, true, errorf(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "read: file changed during the snapshot copy")
		}
		return SnapshotKindReflink, st.Size(), true, nil
	}
	// Check for close between copy steps. prepare removes partial output.
	var n int64
	for {
		select {
		case <-m.stop:
			return 0, 0, true, errReadsClosed()
		default:
		}
		c, err := io.CopyN(out, in, snapshotCopyChunk)
		n += c
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, 0, true, fsError("read snapshot", err)
		}
	}
	if m.copyHook != nil {
		m.copyHook()
	}
	unchanged, statErr := m.sourceUnchanged(before, in, src)
	if statErr != nil {
		m.logSourceStatFailure("after_copy", statErr)
		return 0, 0, true, fsError("read", statErr)
	}
	if !unchanged {
		return 0, 0, true, errorf(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "read: file changed during the snapshot copy")
	}
	if n != before.Size() && !allowsSnapshotSizeMismatch(in, before.Size()) {
		return 0, 0, true, errorf(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "read: file changed during the snapshot copy")
	}
	return SnapshotKindCopy, n, true, nil
}

// statSourceDescriptor reads the metadata of the open source descriptor.
func (m *readManager) statSourceDescriptor(in *os.File) (os.FileInfo, error) {
	if m.statSourceFile != nil {
		return m.statSourceFile(in)
	}
	return in.Stat()
}

// logSourceStatFailure records a failed metadata read of the source
// descriptor. The error is reduced to its reason: the helper never logs paths.
func (m *readManager) logSourceStatFailure(stage string, err error) {
	m.logger.Warn("read source descriptor stat failed", "stage", stage, "error", sanitizedError(err))
}

// sourceUnchanged reports whether both the open descriptor and the pathname
// still identify the file that was validated before the copy, with the same
// size and modification time. A descriptor stat that fails for a reason other
// than a missing file is returned as an error, not as a change of the file.
// A missing descriptor file and a failed pathname stat report false.
func (m *readManager) sourceUnchanged(before os.FileInfo, in *os.File, src string) (bool, error) {
	inInfo, err := m.statSourceDescriptor(in)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	pathInfo, err := statSource(src)
	if err != nil {
		return false, nil
	}
	for _, after := range []os.FileInfo{inInfo, pathInfo} {
		if !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
			return false, nil
		}
	}
	return true, nil
}

// removeSnapshot performs a reserved removal. The caller sets removal.active,
// holds m.mu on entry and return, and accounts for the work in m.wg.
func (m *readManager) removeSnapshot(readID string, removal *readRemoval) {
	retry := removal.failed
	m.mu.Unlock()
	remove := m.removeFile
	if remove == nil {
		remove = os.Remove
	}
	err := remove(removal.path)
	removed := err == nil || errors.Is(err, os.ErrNotExist)
	if removed && retry {
		m.logger.Info("read snapshot removed after retry", "read_id", readID)
	}
	if !removed && !retry {
		// The error is reduced to its reason: the helper never logs paths.
		m.logger.Warn("remove read snapshot failed", "read_id", readID, "error", sanitizedError(err))
	}
	m.mu.Lock()
	removal.active = false
	removal.failed = !removed
	if removed {
		delete(m.pending, readID)
	}
}

// retireIdleLocked retires entry e of readID when it is idle past the
// retention time at now, and reports whether it did. An entry with open calls
// or a snapshot that is still being prepared never expires. Retiring deletes
// the entry, queues the snapshot for removal, remembers the expired read_id
// and leaves the removal of its marker to the caller, which does it without
// m.mu (begin queues it for the marker worker, sweep runs it itself); the next sweep removes the snapshot file. The
// caller holds m.mu.
func (m *readManager) retireIdleLocked(readID string, e *readEntry, now time.Time) bool {
	if e.open > 0 || now.Sub(e.lastEnd) < m.retention {
		return false
	}
	select {
	case <-e.ready:
	default:
		return false
	}
	delete(m.entries, readID)
	m.pending[readID] = &readRemoval{path: e.snapshot}
	m.expired[readID] = now
	return true
}

// sweep deletes snapshots whose retention time has passed since the later of
// the last call end and the moment the snapshot became ready, and forgets
// expired IDs after ExpiredMemory. It retries the marker removals that failed in
// an earlier sweep or at admission, until each one succeeds. It never deletes an entry whose snapshot is
// still being prepared: the worker has not created the snapshot file yet or
// still writes it, so deleting the entry would leave a file that nothing
// tracks.
func (m *readManager) sweep(now time.Time) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	var expired []string
	for id, e := range m.entries {
		if m.retireIdleLocked(id, e, now) {
			expired = append(expired, id)
		}
	}
	for id, at := range m.expired {
		if now.Sub(at) >= ExpiredMemory {
			delete(m.expired, id)
		}
	}
	removals := maps.Clone(m.pending)
	// Take the markers whose removal failed in an earlier sweep or at admission.
	// A marker whose removal fails below waits for the next sweep. A read_id with
	// an entry is a later read: its preparation settles the old marker.
	var markerRetries []string
	for id := range m.pendingMarkers {
		if m.entries[id] == nil {
			markerRetries = append(markerRetries, id)
		}
	}
	due := m.dueInheritedLocked(now)
	m.mu.Unlock()
	for _, id := range expired {
		m.logger.Info("read expired", "read_id", id)
		// Remove the marker before the snapshot, as the sweep always did, so
		// that a shutdown handoff while snapshot I/O blocks never leaves the
		// marker of an expired read behind for the replacement helper.
		m.removeMarkerNow(id)
	}
	for _, path := range due {
		m.removeInheritedMarker(path)
	}

	m.mu.Lock()
	// Recheck each reservation after unlocking. A reader or another sweep
	// can have removed it, and a failed read can still have callers.
	for id, removal := range removals {
		if m.closed {
			m.mu.Unlock()
			return
		}
		if m.pending[id] != removal || removal.active || m.entries[id] != nil {
			continue
		}
		removal.active = true
		m.wg.Add(1)
		m.removeSnapshot(id, removal)
		m.wg.Done()
	}
	m.mu.Unlock()
	// Retry the failed marker removals after the snapshot cleanup. The retry
	// skips a marker that a later read of the read_id settled, and starts no
	// call after close.
	for _, id := range markerRetries {
		if err := m.retryPendingMarker(id); err != nil && m.markerOpsClosed() {
			return
		}
	}
}

// checkGuestPath checks that path is an absolute path of this guest.
func checkGuestPath(path string) error {
	if path == "" || !filepath.IsAbs(path) {
		return errorf(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "path must be an absolute guest path")
	}
	for i := 0; i < len(path); i++ {
		if path[i] == 0 {
			return errorf(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "path must not contain NUL bytes")
		}
	}
	return nil
}
