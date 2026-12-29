// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"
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
