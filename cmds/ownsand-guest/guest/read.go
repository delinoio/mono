// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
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
	// os.Stat, writeReadIDMarker or os.Remove.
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
