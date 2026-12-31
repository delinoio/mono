// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// defaultFileMode applies when a finish carries mode 0.
const defaultFileMode = 0o644

// wireToFileMode translates the POSIX mode bits of a finish (permission bits
// plus setuid 0o4000, setgid 0o2000 and sticky 0o1000) into a Go file mode.
// Go's Chmod reads fs.ModeSetuid, fs.ModeSetgid and fs.ModeSticky, not the raw
// POSIX bits, so a plain cast would drop the special bits. A mode of 0 (after
// masking to 0o7777) means defaultFileMode.
func wireToFileMode(wire uint32) fs.FileMode {
	wire &= 0o7777
	if wire == 0 {
		return defaultFileMode
	}
	mode := fs.FileMode(wire & 0o777)
	if wire&0o4000 != 0 {
		mode |= fs.ModeSetuid
	}
	if wire&0o2000 != 0 {
		mode |= fs.ModeSetgid
	}
	if wire&0o1000 != 0 {
		mode |= fs.ModeSticky
	}
	return mode
}

// errUnverifiedStaging means that publication could not verify the source.
var errUnverifiedStaging = errors.New("write staging identity could not be verified")

// errPublicationUncertain means that the publication rename reported an error
// but might have replaced the destination. The write must not publish again.
// Publication errors other than these two leave the write available for retry.
var errPublicationUncertain = errors.New("write publication outcome is unknown")

// Tests replace these operations to inject failures while finishing a write
// or reopening a retained staging file. The finish-stage close is not here:
// it lives on writeManager (closeStaging) so that a worker that outlives its
// caller keeps using the callback of its own manager.
var (
	chmodStagingFile = (*os.File).Chmod
	publishStaging   = publishWriteFile
	openStagingFile  = os.OpenFile
)

// span is a written byte range [start, end).
type span struct{ start, end int64 }

// finishFields are the fields that a repeated finish must repeat.
type finishFields struct {
	size        int64
	mode        uint32
	chunkOffset int64
	chunkDigest [sha256.Size]byte
}

type writeEntry struct {
	mu     sync.Mutex
	id     string // write_id
	path   string // exact path string of the binding
	target string // path that the finish renames to
	tmp    string
	file   *os.File
	// stageDir is the pinned destination directory of a live write on Unix.
	// It is nil for recovered writes and on other platforms. Cleanup removes
	// the staging name through it, so a renamed destination directory does
	// not leave the link behind. See pinStagingDir.
	stageDir *os.File
	// pinnedReservationPath is the path of the reservation relative to
	// stageDir. It is empty when the reservation is elsewhere.
	pinnedReservationPath string
	// modeFile keeps the original Unix object accessible after a failed
	// finish, even if its mode denies read and write access.
	modeFile   *os.File
	ranges     []span
	lastChunk  time.Time
	finished   bool
	finish     finishFields
	finishedAt time.Time
	// A durable publication fence survives the loss of the in-memory result.
	publication      bool
	publicationUntil time.Time
	stagingCleaned   bool
	result           *ownsandv1.WriteFileResponse
	gone             bool
	// initErr belongs to a failed setup whose entry was removed. Calls
	// already waiting on it receive the same error.
	initErr error
	// identity is nil until the reserved file is identified.
	identity *fileIdentity
	// reservation pins the identity until the staging name is retired.
	reservation *writeReservation
	// directory is the identity of the pinned destination directory. It is
	// nil when no directory was pinned.
	directory *fileIdentity
	// recordPath is the canonical or retained temporary record location.
	recordPath string
	// recordOnly skips staging removal when no separate staging name needs cleanup.
	recordOnly bool
	// publishUnknown marks a committed Unix publication whose post-rename
	// lookup failed with an error other than absence. Cleanup keeps the
	// staging link, reservation and record until the lookup succeeds.
	publishUnknown bool
	// completionUnknown marks a live write whose publication outcome is
	// unknown. It is gone, and every later call fails with that outcome.
	completionUnknown bool
	// recovered marks a write of an earlier helper process: it has a staging
	// file but no open file and no written ranges, so it can only expire.
	// Cleanup searches for its destination directory if that moved.
	recovered bool
}

// writeManager keeps the temporary file and written ranges of each
// write_id and renames the file into place on finish.
type writeManager struct {
	mu        sync.Mutex
	entries   map[string]*writeEntry
	expired   map[string]time.Time
	now       func() time.Time
	retention time.Duration
	logger    *slog.Logger
	// dir holds the durable write records; see writestate.go.
	dir             string
	publicationDir  string
	reservationDir  string
	reservationName string
	// unreadableRecords holds canonical names that a new write must not replace.
	unreadableRecords map[string]struct{}
	// removeFile removes a staging file by path; tests replace it to fail a
	// cleanup. Production leaves it nil: cleanup then removes the staging name
	// through the pinned directory, or by path when no directory is pinned.
	removeFile func(string) error
	// closeStaging closes the primary staging handle when a write finishes.
	// Tests replace it to inject a close failure or to hold the finish. A
	// finish admitted by this manager keeps using this callback even if its
	// caller stops waiting, so a test installs it before the finish starts and
	// leaves it installed for the lifetime of the manager. It is deliberately
	// not named closeFile: writeEntry has a method of that name.
	closeStaging func(*os.File) error
	// removeRecord removes a write record at the end of a cleanup; tests
	// replace it to hold the cleanup at that step. Production uses
	// removeWriteRecord.
	removeRecord func(string) error
	// entryContended is nil in production. Tests set it to observe that a
	// call for an existing write found the entry lock held by another call and
	// is about to block on it.
	entryContended func(writeID string)
	// publishHook is nil in production. A test sets it before it admits a
	// write to replace the publication step of this manager only, so the test
	// need not replace the package-level publishStaging that other servers in
	// the process read. Set it before the first write is admitted: the
	// manager reads it without a lock.
	publishHook func(e *writeEntry, identity fileIdentity) error
}

// newWriteManager returns a manager that keeps its write records in stateDir and
// registers the writes of an earlier helper process from them. An empty dir
// keeps no records.
func newWriteManager(stateDir string, now func() time.Time, logger *slog.Logger) (*writeManager, error) {
	m := &writeManager{
		entries:           map[string]*writeEntry{},
		expired:           map[string]time.Time{},
		now:               now,
		retention:         OperationRetention,
		logger:            logger,
		unreadableRecords: make(map[string]struct{}),
		removeRecord:      removeWriteRecord,
		closeStaging:      (*os.File).Close,
	}
	if stateDir != "" {
		statePath, err := filepath.Abs(stateDir)
		if err != nil {
			return nil, pathFree(err)
		}
		m.dir = filepath.Join(statePath, "writes")
		m.publicationDir = filepath.Join(statePath, "write-publications")
		m.reservationDir = filepath.Join(statePath, "write-reservations")
		sum := sha256.Sum256([]byte(statePath))
		m.reservationName = ".ownsand-work-" + hex.EncodeToString(sum[:16])
	}
	if err := m.loadRecords(); err != nil {
		return nil, err
	}
	if err := m.loadPublications(); err != nil {
		return nil, err
	}
	return m, nil
}

// tempPath returns the temporary file of a write. It lives next to the
// target so that the final rename stays on one file system.
// The directory part is taken from the target as received, without a
// lexical clean, so the operating system resolves it like the target.
//
// The temporary name does not contain the target name, so its length does
// not depend on the length of the target name (a 255-byte target name must
// still be writable). When the name equals the target name, a second prefix
// is used so the staging file never is the target. The comparison folds
// letter case, because the staging file also is the target on a
// case-insensitive file system (macOS APFS, Windows NTFS) when the target
// differs from the name only in letter case. On Windows, the comparison also
// uses the name that Win32 resolves, see win32FileName.
func tempPath(target, writeID string) string {
	dir, base := splitTarget(target)
	id := boundedWriteID(writeID)
	name := ".ownsand-" + id + ".tmp"
	if runtime.GOOS == "windows" {
		base = win32FileName(base)
	}
	if strings.EqualFold(name, base) {
		name = ".ownsand-stage-" + id + ".tmp"
	}
	return siblingPath(dir, name)
}

// maxTempIDLen bounds the write_id part of a temporary name. The agent sends
// UUIDs (36 bytes), but the guest does not validate the format, so a longer
// id is replaced by its SHA-256 hex digest (64 bytes) to stay below the
// 255-byte file name limit of common file systems.
const maxTempIDLen = 128

func boundedWriteID(id string) string {
	if len(id) <= maxTempIDLen {
		return id
	}
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])
}

// reserve returns the current entry or installs a locked placeholder. The map
// lock protects lookup and publication only. After publication, any code
// that needs both locks takes the entry lock first.
func (m *writeManager) reserve(id, path string) (*writeEntry, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, gone := m.expired[id]; gone {
		return nil, false, errorf(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "write expired")
	}
	if e := m.entries[id]; e != nil {
		return e, false, nil
	}
	if len(m.unreadableRecords) > 0 {
		if _, unreadable := m.unreadableRecords[writeRecordName(id)]; unreadable {
			return nil, false, errorf(ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "write recovery record is unreadable")
		}
	}
	if path == "" {
		return nil, false, errorf(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "unknown write; the first call must carry the path")
	}
	e := &writeEntry{id: id, recordPath: m.recordPath(id)}
	e.mu.Lock()
	m.entries[id] = e
	return e, true, nil
}

func (m *writeManager) initialize(e *writeEntry, path string) error {
	if err := checkGuestPath(path); err != nil {
		return err
	}
	// bound is the exact path string of the binding; target is the same
	// path without trailing separators. Neither is cleaned: the operating
	// system resolves "..", which follows symlinks first.
	bound := nativePath(path)
	dir, base := splitTarget(bound)
	st, err := statWriteParent(dir)
	switch {
	case err == nil && st.IsDir():
	case err == nil, errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		// The parent is absent, or it or one of its ancestors is not a
		// directory.
		return errorf(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "write: parent directory does not exist")
	default:
		// Any other lookup failure, such as an unsearchable ancestor, is not
		// evidence that the parent is missing. Report it like other file
		// system errors.
		return fsError("write", err)
	}
	if isDirectoryName(base) {
		return errorf(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "write: target is a directory")
	}
	target := siblingPath(dir, base)
	if st, err := os.Lstat(target); err == nil && st.IsDir() {
		return errorf(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "write: target is a directory")
	}
	e.path, e.target, e.tmp = bound, target, tempPath(target, e.id)
	e.lastChunk = m.now()
	if err := m.createStaging(e, dir); err != nil {
		return fsError("write", err)
	}
	m.logger.Info("write started", "write_id", e.id)
	return nil
}

// lockEntry locks the entry of an existing write. A test probe observes a call
// that has to wait for another call on the entry.
func (m *writeManager) lockEntry(e *writeEntry) {
	if m.entryContended != nil {
		if e.mu.TryLock() {
			return
		}
		m.entryContended(e.id)
	}
	e.mu.Lock()
}

// apply handles one WriteFile call.
func (m *writeManager) apply(req *ownsandv1.WriteFileRequest) (*ownsandv1.WriteFileResponse, error) {
	if len(req.GetData()) > datapath.MaxFileChunkSize {
		return nil, errorf(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "chunk larger than 1 MiB")
	}
	if req.GetOffset() < 0 {
		return nil, errorf(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "offset must not be negative")
	}
	e, initialize, err := m.reserve(req.GetWriteId(), req.GetPath())
	if err != nil {
		return nil, err
	}
	if !initialize {
		m.lockEntry(e)
	}
	defer e.mu.Unlock()
	if initialize {
		if err := m.initialize(e, req.GetPath()); err != nil {
			if !e.gone {
				e.initErr = err
				m.mu.Lock()
				delete(m.entries, e.id)
				m.mu.Unlock()
			}
			return nil, err
		}
	}
	if e.initErr != nil {
		return nil, e.initErr
	}
	if e.recovered && e.publication {
		return nil, errorf(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "write completion is unknown after helper restart")
	}
	if e.completionUnknown {
		return nil, completionUnknownError()
	}
	if e.gone {
		return nil, errorf(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "write expired")
	}
	if e.recovered {
		// The earlier helper process lost the written ranges and open file.
		return nil, errorf(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "write was lost in a helper restart")
	}
	// Enforce the retention deadline at admission. The sweep only runs
	// periodically, so a continuation or an identical finish replay can reach
	// an entry that is already past its deadline but not yet swept. Such a call
	// must not write, refresh lastChunk or return the cached receipt. Marking
	// the entry gone keeps later calls on the same answer; the next sweep
	// cleans up the staging files and the entry (expire handles gone entries).
	if m.pastRetention(e) {
		e.gone = true
		return nil, errorf(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "write expired")
	}
	if req.GetPath() != "" && nativePath(req.GetPath()) != e.path {
		return nil, errorf(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "write_id is bound to another path")
	}
	finish := req.GetFinish()
	if e.finished {
		if finish == nil {
			return nil, errorf(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "write already finished")
		}
		if fieldsOf(req) != e.finish {
			return nil, errorf(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "write already finished with different finish fields")
		}
		return e.result, nil
	}
	// A failed finish can leave the staging file closed; reopen it before the
	// chunk or the finish uses it.
	if err := e.ensureOpen(); err != nil {
		return nil, err
	}
	if err := e.writeChunk(req.GetOffset(), req.GetData()); err != nil {
		// A rejected chunk does not extend the lifetime of the write: both the
		// live time and the recovery record keep the last accepted chunk time.
		return nil, err
	}
	// The record refresh stays before the finish, so a finish error keeps the
	// refreshed expiry.
	e.lastChunk = m.now()
	m.persistRecord(e)
	resp := &ownsandv1.WriteFileResponse{WriteId: req.GetWriteId(), Offset: req.GetOffset(), Length: int64(len(req.GetData()))}
	if finish == nil {
		return resp, nil
	}
	if err := m.complete(e, finish); err != nil {
		return nil, err
	}
	e.finished = true
	e.finish = fieldsOf(req)
	e.finishedAt = m.now()
	if e.publication {
		m.setPublicationDeadline(e, e.finishedAt.Add(m.retention+ExpiredMemory))
	}
	// The next sweep or restart retries staging cleanup if it fails.
	if err := m.cleanStaging(e); err != nil {
		m.logger.Warn("remove write record failed", "write_id", e.id, "error", sanitizedError(err))
	}
	resp.Finished = true
	resp.SizeBytes = finish.GetSizeBytes()
	e.result = resp
	m.logger.Info("write finished", "write_id", req.GetWriteId(), "size_bytes", finish.GetSizeBytes())
	return resp, nil
}

// pastRetention reports whether the write reached its retention deadline: the
// retention time since the last accepted chunk, or since the finish for a
// finished write. It runs with e locked.
func (m *writeManager) pastRetention(e *writeEntry) bool {
	now := m.now()
	if e.finished {
		return now.Sub(e.finishedAt) >= m.retention
	}
	return now.Sub(e.lastChunk) >= m.retention
}

func fieldsOf(req *ownsandv1.WriteFileRequest) finishFields {
	return finishFields{
		size:        req.GetFinish().GetSizeBytes(),
		mode:        req.GetFinish().GetMode(),
		chunkOffset: req.GetOffset(),
		chunkDigest: sha256.Sum256(req.GetData()),
	}
}

// writeChunk writes data at off. Bytes that overlap written ranges must be
// equal to the written bytes.
func (e *writeEntry) writeChunk(off int64, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	if e.file == nil {
		// apply reopens the staging file before it writes a chunk; this
		// guards a caller that skipped ensureOpen.
		return errorf(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "write: staging file is not open")
	}
	end := off + int64(len(data))
	for _, r := range e.ranges {
		lo, hi := max(r.start, off), min(r.end, end)
		if lo >= hi {
			continue
		}
		existing := make([]byte, hi-lo)
		if _, err := e.file.ReadAt(existing, lo); err != nil {
			return fsError("write", err)
		}
		if !bytes.Equal(existing, data[lo-off:hi-off]) {
			return errorf(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "chunk overlaps written bytes with different content")
		}
	}
	if _, err := e.file.WriteAt(data, off); err != nil {
		return fsError("write", err)
	}
	e.ranges = mergeSpan(e.ranges, span{off, end})
	return nil
}

// mergeSpan adds s to the sorted, disjoint ranges and merges touching ones.
func mergeSpan(ranges []span, s span) []span {
	ranges = append(ranges, s)
	sort.Slice(ranges, func(i, j int) bool { return ranges[i].start < ranges[j].start })
	out := ranges[:1]
	for _, r := range ranges[1:] {
		last := &out[len(out)-1]
		if r.start <= last.end {
			last.end = max(last.end, r.end)
			continue
		}
		out = append(out, r)
	}
	return out
}

// ensureOpen reopens the retained staging file of an unfinished write. A
// failed close or a failed reopen after a rename error leaves the staging
// file closed. The retained file still holds the bytes for the written ranges.
//
// A staging file that does not exist any more (or that somebody replaced, so
// it no longer has the identity of the file the helper created) cannot be
// recovered, and the write is retired: it is marked gone, so the sweep removes
// its record, and the call fails with not_found. Any other failure is
// temporary and leaves the write as it is for the next call.
func (e *writeEntry) ensureOpen() error {
	if e.file != nil || e.finished {
		return nil
	}
	if e.modeFile != nil {
		if e.identity == nil {
			// The first identity lookup can fail. The retained descriptor
			// still refers to the original staging file.
			identity, err := identityOfFile(e.modeFile)
			if err != nil {
				return fsError("write", err)
			}
			e.identity = &identity
		}
		if err := e.checkStagingPath(); err != nil {
			return err
		}
		// The name can change after the check. Only the original object
		// can receive the permission change.
		if err := chmodStagingFile(e.modeFile, 0o600); err != nil && !errors.Is(err, errors.ErrUnsupported) {
			return fsError("write", err)
		}
	}
	f, err := openStagingFile(e.tmp, stagingReopenFlags, 0)
	if err != nil {
		if isAbsentError(err) {
			return e.retire()
		}
		if e.modeFile != nil {
			// A replacement may also cause open to fail (for example, if
			// the replacement is read-only).
			if err := e.checkStagingPath(); err != nil {
				return err
			}
		}
		return fsError("write", err)
	}
	if e.identity != nil {
		current, err := identityOfFile(f)
		if err != nil {
			f.Close()
			return fsError("write", err)
		}
		if current != *e.identity {
			f.Close()
			return e.retire()
		}
	}
	e.file = f
	e.closeModeFile()
	return nil
}

func (e *writeEntry) checkStagingPath() error {
	current, err := identityOfPath(e.tmp)
	switch {
	case isAbsentError(err):
		return e.retire()
	case err != nil:
		return fsError("write", err)
	case current != *e.identity:
		return e.retire()
	default:
		return nil
	}
}

func (e *writeEntry) closeFile() {
	if e.file != nil {
		e.file.Close()
		e.file = nil
	}
}

func (e *writeEntry) closeStageDir() {
	if e.stageDir != nil {
		e.stageDir.Close()
		e.stageDir = nil
	}
}

func (e *writeEntry) closeModeFile() {
	if e.modeFile != nil {
		e.modeFile.Close()
		e.modeFile = nil
	}
}

// retire marks the write gone and returns the not_found outcome. The sweep
// removes the record (and a staging file that still has the recorded
// identity) and remembers the write_id as expired.
func (e *writeEntry) retire() error {
	e.gone = true
	return errorf(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "write staging file is gone")
}

func completionUnknownError() error {
	return errorf(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "write completion is unknown")
}

// abandonPublication ends a live write whose publication might have happened,
// because another publication could replace a newer destination. The sweep
// removes the staging files, and the publication fence holds the ID as long as
// it holds a finished write.
func (m *writeManager) abandonPublication(e *writeEntry, cause error) error {
	e.gone, e.completionUnknown = true, true
	e.closeModeFile()
	if e.publication {
		m.setPublicationDeadline(e, m.now().Add(m.retention+ExpiredMemory))
	}
	m.logger.Warn("write publication outcome is unknown", "write_id", e.id, "error", sanitizedError(cause))
	return completionUnknownError()
}

// complete checks that the written ranges cover exactly [0, size), applies
// the mode and publishes the verified staging file.
func (m *writeManager) complete(e *writeEntry, finish *ownsandv1.WriteFileFinish) error {
	size := finish.GetSizeBytes()
	covered := (size == 0 && len(e.ranges) == 0) ||
		(len(e.ranges) == 1 && e.ranges[0].start == 0 && e.ranges[0].end == size)
	if !covered {
		return errorf(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "written ranges do not cover exactly [0, size_bytes)")
	}
	if err := e.ensureOpen(); err != nil {
		return err
	}
	identity, err := identityOfFile(e.file)
	if err != nil {
		return fsError("write", err)
	}
	if e.identity == nil || identity != *e.identity {
		return e.retire()
	}
	if err := e.file.Truncate(size); err != nil {
		return fsError("write", err)
	}
	if err := applyFileMode(e.file, finish.GetMode()); err != nil {
		return fsError("write", err)
	}
	if err := e.file.Sync(); err != nil {
		return fsError("write", err)
	}
	// Keep access to the file before closing it. If duplication fails, the
	// original handle stays open and the finish can retry.
	modeFile, err := duplicateStagingFile(e.file)
	if err != nil {
		return fsError("write", err)
	}
	closeErr := m.closeStaging(e.file)
	// Close releases the handle even on error. Keep the duplicate until
	// it is no longer needed for retry or cleanup.
	e.file = nil
	e.modeFile = modeFile
	if closeErr != nil {
		return fsError("write", closeErr)
	}
	// Persist the fence before the rename. After a restart neither a
	// completed rename nor one with an unknown outcome may be repeated.
	if m.dir != "" && !e.publication {
		if err := m.savePublication(e.id, time.Time{}); err != nil {
			m.logger.Warn("save write publication fence failed", "write_id", e.id, "error", sanitizedError(err))
			return fsError("write", err)
		}
		e.publication = true
	}
	publish := publishStaging
	if m.publishHook != nil {
		publish = m.publishHook
	}
	if err := publish(e, identity); err != nil {
		if errors.Is(err, errUnverifiedStaging) {
			e.closeModeFile()
			return e.retire()
		}
		if errors.Is(err, errPublicationUncertain) {
			return m.abandonPublication(e, err)
		}
		// Restore a writable mode and reopen for retry. If reopening
		// also fails, the next call retries it and reports its own error.
		// Keep the publication error for this call.
		_ = e.ensureOpen()
		return fsError("write", err)
	}
	e.closeModeFile()
	return nil
}

// closeStagingFiles runs after write admission is closed and all admitted
// writes and sweeps have finished. Leave the files and recovery records
// on disk so the replacement server can expire them.
func (m *writeManager) closeStagingFiles() {
	for _, e := range m.entries {
		e.closeFile()
		e.closeModeFile()
		e.closeStageDir()
	}
}

// sweep deletes the temporary files of writes without a chunk for the
// retention time and forgets finished writes after the retention time. A
// write whose cleanup fails stays registered, marked gone, and the next sweep
// tries again; the helper remembers the ID as expired only after the cleanup
// succeeded.
func (m *writeManager) sweep(now time.Time) {
	m.mu.Lock()
	entries := make([]*writeEntry, 0, len(m.entries))
	for _, e := range m.entries {
		entries = append(entries, e)
	}
	for id, at := range m.expired {
		if now.Sub(at) >= ExpiredMemory {
			delete(m.expired, id)
		}
	}
	m.mu.Unlock()

	for _, e := range entries {
		// Active writes and setup can refresh their expiry before releasing
		// this lock. Let the next sweep check them.
		if e.mu.TryLock() {
			m.expire(e, now)
			e.mu.Unlock()
		}
	}
}

// expire runs with e locked. No other goroutine can retire or replace this
// entry between the identity check and eviction.
func (m *writeManager) expire(e *writeEntry, now time.Time) {
	if !e.gone && e.finished && !e.stagingCleaned && now.Sub(e.finishedAt) < m.retention {
		// The finish succeeded but its staging cleanup failed. The receipt
		// stays live for the retention time, so retry the cleanup on this
		// sweep and keep the entry, its files and its fence unchanged.
		if err := m.cleanStaging(e); err != nil {
			m.logger.Warn("clean up finished write failed", "write_id", e.id, "error", sanitizedError(err))
		}
		return
	}
	if !e.gone && ((!e.finished && now.Sub(e.lastChunk) < m.retention) ||
		(e.finished && now.Sub(e.finishedAt) < m.retention)) {
		return
	}
	m.mu.Lock()
	current := m.entries[e.id] == e
	m.mu.Unlock()
	if !current {
		return
	}
	e.gone = true
	e.closeFile()
	if err := m.cleanStaging(e); err != nil {
		m.logger.Warn("clean up write failed", "write_id", e.id, "error", sanitizedError(err))
		return
	}
	e.closeModeFile()
	if e.publication {
		if e.publicationUntil.IsZero() {
			m.setPublicationDeadline(e, now.Add(ExpiredMemory))
		}
		if now.Before(e.publicationUntil) {
			return
		}
		if err := removeWriteRecord(m.publicationPath(e.id)); err != nil {
			m.logger.Warn("remove write publication fence failed", "write_id", e.id, "error", sanitizedError(err))
			return
		}
	}
	var expiredAt time.Time
	if !e.publication {
		expiredAt = m.now()
	}
	m.mu.Lock()
	delete(m.entries, e.id)
	if !e.publication {
		m.expired[e.id] = expiredAt
	}
	m.mu.Unlock()
	m.logger.Info("write expired", "write_id", e.id, "finished", e.finished, "recovered", e.recovered)
}
