// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/delinoio/mono/internal/atomicfile"
)

// Durable cleanup records of unfinished writes.
//
// A staging file stays on the destination volume. The helper records intent
// before creating its reservation in a private workspace. It records the
// reservation and seed identities before exposing the staging name as a hard
// link to the seed. The seed pins the identity until staging is retired.
//
// The helper replaces the record after each accepted chunk. These refreshes
// are best effort. Finish publishes the file before removing the reservation
// and record. Expiry removes the staging name first, then the reservation
// and record, and flushes the staging directory before it releases either. The
// next helper process loads the records and retries cleanup.
//
// A recovered write can only expire. Its in-memory written ranges were lost,
// so a chunk or finish for its write_id fails with not_found. On Unix, the
// record also holds the identity of the pinned destination directory, so that
// cleanup finds that directory after a rename.

const (
	writeRecordVersionUnixNano  = 1
	writeRecordVersionSplitTime = 2
	writeRecordVersionReserved  = 3
	writeRecordVersionWorkspace = 4
)

// writeRecord is the JSON content of a record file. The file is sandbox
// content (it holds a guest path), so the helper never logs it.
type writeRecord struct {
	Version        int               `json:"version"`
	WriteID        string            `json:"write_id"`
	TmpPath        string            `json:"tmp_path"`
	Identity       *fileIdentity     `json:"identity,omitempty"`
	Reservation    *writeReservation `json:"reservation,omitempty"`
	Directory      *fileIdentity     `json:"directory,omitempty"`
	LastNano       *int64            `json:"last_chunk_unix_nano,omitempty"`
	LastSeconds    *int64            `json:"last_chunk_unix_seconds,omitempty"`
	LastNanosecond *int              `json:"last_chunk_nanosecond,omitempty"`

	lastChunk time.Time
}

// writeRecordSuffix and writeRecordTempSuffix name the record files. The
// record name is the SHA-256 hex digest of the write_id, because the helper
// does not validate the format of a write_id.
const (
	writeRecordSuffix     = ".json"
	writeRecordTempSuffix = ".json.tmp"
)

func writeRecordName(writeID string) string {
	sum := sha256.Sum256([]byte(writeID))
	return hex.EncodeToString(sum[:]) + writeRecordSuffix
}

// sanitizedError returns the text of err without the path of the operation.
// Errors of the file system name the path of a guest file, and guest paths
// are sandbox content that the helper never logs.
func sanitizedError(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return le.Err.Error()
	}
	var se *json.SyntaxError
	if errors.As(err, &se) {
		return "malformed record"
	}
	var ue *json.UnmarshalTypeError
	if errors.As(err, &ue) {
		return "malformed record"
	}
	return err.Error()
}

// recordPath returns the canonical record path of a write. It returns an
// empty string when the manager does not keep records.
func (m *writeManager) recordPath(writeID string) string {
	if m.dir == "" {
		return ""
	}
	return filepath.Join(m.dir, writeRecordName(writeID))
}

// saveWriteRecord writes the record of e atomically. The file content is synced
// before the rename on every save. durable also syncs the record directory; a
// refresh skips that, because a lost rename leaves the previous complete record,
// whose older time only expires the staging file earlier.
func saveWriteRecord(e *writeEntry, durable bool) error {
	path := e.recordPath
	if path == "" || e.reservation == nil {
		return nil
	}
	rec := writeRecord{
		WriteID: e.id, TmpPath: e.tmp, Identity: e.identity, Reservation: e.reservation, Directory: e.directory,
		Version: writeRecordVersionReserved,
	}
	if e.reservation.Workspace != nil {
		rec.Version = writeRecordVersionWorkspace
	}
	seconds, nanosecond := e.lastChunk.Unix(), e.lastChunk.Nanosecond()
	rec.LastSeconds = &seconds
	rec.LastNanosecond = &nanosecond
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return saveWriteState(path, data, durable)
}

// syncRecordDirectory flushes the directory entry of a durable record; tests
// replace it to count or fail the flush.
var syncRecordDirectory = syncDirectoryEntries

// writeStateFile replaces a state file; tests replace it to model what a power
// loss keeps.
var writeStateFile = atomicfile.WriteFile

// saveWriteState replaces the state file at path atomically. It always syncs
// the file before the rename: a file system can persist the new name before the
// new content, which would replace a durable record with an incomplete one that
// startup discards, and its staging file would never be cleaned up. durable
// also syncs, after the rename, the directory that holds the file. The
// callers of a durable save expose staging only after it returns, so a
// directory sync failure fails the save and blocks that publication: without
// the flush, a power loss could keep the staging link but lose the rename of
// the record that describes it. A refresh (durable false) skips the directory
// sync.
func saveWriteState(path string, data []byte, durable bool) error {
	// The fixed temporary name keeps settleTempRecords working: it promotes a
	// valid <record>.json.tmp that a crash left before the rename. A random
	// name would leave leftovers that the helper never settles.
	if err := writeStateFile(path, data, atomicfile.Options{Perm: 0o600, Sync: true, TempPath: path + ".tmp"}); err != nil {
		return err
	}
	if !durable {
		return nil
	}
	if err := syncRecordDirectory(filepath.Dir(path)); err != nil {
		return fmt.Errorf("guest: sync write record directory: %w", pathFree(err))
	}
	return nil
}

// Tests replace removeRecordFile to fail record removal without blocking reads.
var removeRecordFile = os.Remove

// removeWriteRecord removes a record if it exists.
func removeWriteRecord(path string) error {
	if path == "" {
		return nil
	}
	if err := removeRecordFile(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// persistRecord refreshes the expiry. If it fails, the previous record
// still allows cleanup after a helper restart.
func (m *writeManager) persistRecord(e *writeEntry) {
	if err := saveWriteRecord(e, false); err != nil {
		m.logger.Warn("save write record failed", "write_id", e.id, "error", sanitizedError(err))
	}
}

// lstatStaging looks up a recovered staging file; tests replace it to fail
// the lookup.
var lstatStaging = os.Lstat

// lstatPublishName looks up the private publication name after the rename;
// tests replace it to fail the lookup.
var lstatPublishName = os.Lstat

// readPublishDir lists the destination directory to tell a distinct staging
// entry from an alias of the destination; tests replace it to fail or to model
// an alias.
var readPublishDir = os.ReadDir

// stagingIsDistinctEntry reports whether the staging name and the destination
// are two directory entries. The rename of the publication link is a no-op,
// and leaves the publication link in place, when the destination already names
// the staged file. The staging name is then a second link to the published
// file, unless the two spellings resolve to one directory entry (for example
// on a case-insensitive file system). The destination directory stores the
// spelling of an entry once, so the entries are distinct only when the listing
// holds both exact names. Removing an alias would remove the destination.
func (e *writeEntry) stagingIsDistinctEntry() (bool, error) {
	dir, target := splitTarget(e.target)
	_, staging := splitTarget(e.tmp)
	if target == "" || staging == "" {
		return false, nil
	}
	items, err := readPublishDir(dir)
	if err != nil {
		return false, err
	}
	var foundTarget, foundStaging bool
	for _, item := range items {
		switch item.Name() {
		case target:
			foundTarget = true
		case staging:
			foundStaging = true
		}
	}
	return foundTarget && foundStaging, nil
}

// settlePublishName records the outcome of the lookup that follows a
// successful publication rename. An absent name leaves staging removal
// enabled. A present name means that the destination already named the staged
// file, so the rename changed nothing: it sets recordOnly only when the staging
// name is the destination itself, and otherwise leaves staging removal enabled
// for the distinct staging link. Any other error, from that lookup or from the
// directory listing, marks the outcome unknown so that cleanup repeats the
// lookup before it releases anything.
func (e *writeEntry) settlePublishName() {
	e.publishUnknown = false
	_, err := lstatPublishName(siblingPath(e.reservation.Dir, writePublishName))
	switch {
	case err == nil:
		distinct, listErr := e.stagingIsDistinctEntry()
		switch {
		case listErr == nil:
			e.recordOnly = !distinct
		case isAbsentError(listErr):
			// The destination directory is gone, and so is the staging name
			// under that path. A pinned directory still removes the link.
			e.recordOnly = false
		default:
			e.recordOnly = false
			e.publishUnknown = true
		}
	case isAbsentError(err):
		e.recordOnly = false
	default:
		e.recordOnly = false
		e.publishUnknown = true
	}
}

// promoteWriteRecord renames a first record at startup. Tests replace it to
// fail promotion while leaving normal record saves and removals available.
var promoteWriteRecord = os.Rename

// readWriteRecordFile reads a record's bytes. Tests replace it to fail reads.
var readWriteRecordFile = os.ReadFile

// readRecordDir lists the record directory for the temporary-record pass;
// tests replace it to fail that pass while loadRecords' own listing succeeds.
var readRecordDir = os.ReadDir

// lstatCanonicalRecord looks up the canonical record of a temporary record;
// tests replace it to fail the lookup.
var lstatCanonicalRecord = os.Lstat

// loadRecords registers the writes of an earlier helper process. It loads a
// validated first record from its temporary path if promotion fails. It keeps
// canonical records that it cannot read for the next startup. If staging is
// absent and the record cannot be removed, it reserves the ID for a record-only
// retry. It clamps the last chunk time to now to handle a guest clock set backwards.
func (m *writeManager) loadRecords() error {
	if m.dir == "" {
		return nil
	}
	if err := mkdirPrivateAll(m.dir); err != nil {
		return fmt.Errorf("guest: create write record directory: %w", pathFree(err))
	}
	// The state directory holds the name of writes/. Flush it before the first
	// write is admitted, on every start, so a restart after a crash between
	// the creation and the flush completes the flush.
	if err := syncRecordDirectory(filepath.Dir(m.dir)); err != nil {
		return fmt.Errorf("guest: sync write record parent directory: %w", pathFree(err))
	}
	// Settle the temporary records first: ReadDir sorts "<hash>.json" before
	// "<hash>.json.tmp", so a record that this pass promotes would be missed by
	// a single pass over the directory.
	unpromoted, listed := m.settleTempRecords()
	items, err := os.ReadDir(m.dir)
	if err != nil {
		return fmt.Errorf("guest: read write record directory: %w", pathFree(err))
	}
	now := m.now()
	for _, item := range items {
		name := item.Name()
		path := filepath.Join(m.dir, name)
		var rec writeRecord
		switch {
		case strings.HasSuffix(name, writeRecordTempSuffix):
			var ok bool
			rec, ok = unpromoted[name]
			if !ok {
				if !listed {
					// The temporary pass could not list the directory, so it did
					// not look at this file. It might be the only copy of a
					// creation intent. Keep it and reserve its canonical name,
					// so a new write with the same ID fails with unavailable
					// instead of truncating it. The next startup settles it.
					m.unreadableRecords[strings.TrimSuffix(name, ".tmp")] = struct{}{}
					m.logger.Warn("write record temporary file kept: directory listing failed before settling")
				}
				continue
			}
		case strings.HasSuffix(name, writeRecordSuffix):
			// Keep canonical precedence if the canonical file appeared since
			// the first pass. ReadDir lists it before its temporary name.
			delete(unpromoted, name+".tmp")
			data, err := readWriteRecordFile(path)
			if err != nil {
				m.unreadableRecords[name] = struct{}{}
				m.logger.Warn("read write record failed, keeping the record", "error", sanitizedError(err))
				continue
			}
			rec, err = decodeWriteRecord(data)
			if err != nil || rec.WriteID == "" || writeRecordName(rec.WriteID) != name || !m.validWriteWorkspace(rec) {
				m.logger.Warn("drop invalid write record", "error", recordLoadError(err))
				if err := os.Remove(path); err != nil {
					m.logger.Warn("remove invalid write record failed", "error", sanitizedError(err))
				}
				continue
			}
		default:
			continue
		}
		last := rec.lastChunk
		if last.After(now) {
			last = now
		}
		e := &writeEntry{
			id:          rec.WriteID,
			tmp:         rec.TmpPath,
			identity:    rec.Identity,
			reservation: rec.Reservation,
			directory:   rec.Directory,
			lastChunk:   last,
			recordPath:  path,
			recovered:   true,
		}
		if rec.Identity == nil {
			// The helper had not published any staging name.
			e.recordOnly = true
		} else if _, err := lstatStaging(rec.TmpPath); isAbsentError(err) {
			// The link can be in a destination directory that moved.
			e.recordOnly = !m.stagingMayHaveMoved(e)
		} else if err != nil {
			// A transient error does not show that staging is gone.
			m.logger.Warn("write record: staging file lookup failed, keeping the record", "write_id", e.id, "error", sanitizedError(err))
		}
		if e.recordOnly {
			if err := m.cleanup(e); err != nil {
				m.logger.Warn("remove write record failed", "write_id", e.id, "error", sanitizedError(err))
				e.gone = true
				m.entries[e.id] = e
			} else {
				m.logger.Info("drop write record without staging file", "write_id", e.id)
			}
			continue
		}
		m.entries[e.id] = e
		m.logger.Info("write recovered after restart", "write_id", rec.WriteID)
	}
	return nil
}

// settleTempRecords handles the temporary files of interrupted record saves.
// A temporary record exists only between the write of a save and its rename.
// A canonical record takes precedence over its temporary file. Without a
// canonical record, a complete temporary file might be the only copy of a
// creation intent or legacy record. Promote it if its write ID matches its
// name. If promotion fails, return the validated record for loading from the
// temporary path. If the file cannot be read, keep it for the next startup.
// When discarding an invalid file, touch only the record.
//
// listed is false if the directory listing failed. Then no file was settled,
// and loadRecords must keep every temporary file it sees and reserve its name.
// Its own listing can succeed after a transient fault, so it cannot report
// this failure.
func (m *writeManager) settleTempRecords() (unpromoted map[string]writeRecord, listed bool) {
	items, err := readRecordDir(m.dir)
	if err != nil {
		m.logger.Warn("list write record directory for temporary files failed", "error", sanitizedError(err))
		return nil, false
	}
	unpromoted = make(map[string]writeRecord)
	for _, item := range items {
		name := item.Name()
		if !strings.HasSuffix(name, writeRecordTempSuffix) {
			continue
		}
		tempPath := filepath.Join(m.dir, name)
		canonical := strings.TrimSuffix(name, ".tmp")
		canonicalPath := filepath.Join(m.dir, canonical)
		if _, err := lstatCanonicalRecord(canonicalPath); err == nil {
			// A canonical record keeps precedence over a stale temporary file.
			m.removeTempRecord(tempPath)
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			// The canonical record may exist; keep the temporary file and let
			// the next start decide. Reserve the canonical name, so a new write
			// with the same ID fails with unavailable instead of truncating the
			// temporary file, which might be the only copy of the creation
			// intent.
			m.unreadableRecords[canonical] = struct{}{}
			m.logger.Warn("write record temporary file kept: canonical lookup failed", "error", sanitizedError(err))
			continue
		}
		data, err := readWriteRecordFile(tempPath)
		if err != nil {
			// A failed read does not show that the record is invalid, and the
			// temporary file might be the only copy of the creation intent of
			// a reservation. Keep it for the next startup. Only a record
			// that entries own is swept, so the reservation stays too.
			// Reserving the canonical name makes a new write with the same ID
			// fail with unavailable, like an unreadable canonical record.
			m.unreadableRecords[canonical] = struct{}{}
			m.logger.Warn("read write record temporary file failed, keeping the file", "error", sanitizedError(err))
			continue
		}
		rec, err := decodeWriteRecord(data)
		if err != nil || rec.WriteID == "" || writeRecordName(rec.WriteID) != canonical || !m.validWriteWorkspace(rec) {
			m.logger.Warn("drop unreadable write record temporary file", "error", recordLoadError(err))
			m.removeTempRecord(tempPath)
			continue
		}
		if err := promoteWriteRecord(tempPath, canonicalPath); err != nil {
			m.logger.Warn("promote write record temporary file failed", "write_id", rec.WriteID, "error", sanitizedError(err))
			unpromoted[name] = rec
			continue
		}
		m.logger.Info("promoted write record temporary file", "write_id", rec.WriteID)
	}
	return unpromoted, true
}

func (m *writeManager) removeTempRecord(path string) {
	if err := removeWriteRecord(path); err != nil {
		m.logger.Warn("remove write record temporary file failed", "error", sanitizedError(err))
	}
}

func recordLoadError(err error) string {
	if err == nil {
		return "record does not match its file name"
	}
	return sanitizedError(err)
}

func readWriteRecord(path string) (writeRecord, error) {
	data, err := readWriteRecordFile(path)
	if err != nil {
		return writeRecord{}, err
	}
	return decodeWriteRecord(data)
}

func decodeWriteRecord(data []byte) (writeRecord, error) {
	var rec writeRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return rec, err
	}
	switch rec.Version {
	case writeRecordVersionUnixNano:
		if rec.LastNano == nil || rec.LastSeconds != nil || rec.LastNanosecond != nil {
			return rec, errors.New("invalid UnixNano timestamp in write record")
		}
		rec.lastChunk = time.Unix(0, *rec.LastNano)
	case writeRecordVersionSplitTime, writeRecordVersionReserved, writeRecordVersionWorkspace:
		if rec.LastNano != nil || rec.LastSeconds == nil || rec.LastNanosecond == nil ||
			*rec.LastNanosecond < 0 || *rec.LastNanosecond >= int(time.Second) {
			return rec, errors.New("invalid split timestamp in write record")
		}
		rec.lastChunk = time.Unix(*rec.LastSeconds, int64(*rec.LastNanosecond))
		// A large positive Unix second can overflow the internal time.Time seconds.
		if *rec.LastSeconds >= 0 && rec.lastChunk.Before(time.Time{}) {
			return rec, errors.New("split timestamp out of range in write record")
		}
	default:
		return rec, errors.New("unsupported record version")
	}
	switch rec.Version {
	case writeRecordVersionWorkspace:
		if rec.Reservation == nil || rec.Reservation.Workspace == nil ||
			!rec.Reservation.validFor(rec.TmpPath) || (rec.Reservation.Acquiring && rec.Identity != nil) {
			return rec, errors.New("invalid write acquisition")
		}
	case writeRecordVersionReserved:
		if rec.Reservation == nil || rec.Reservation.Workspace != nil || rec.Reservation.Acquiring ||
			!rec.Reservation.validFor(rec.TmpPath) {
			return rec, errors.New("invalid write reservation")
		}
	default:
		if rec.Reservation != nil || rec.Identity == nil {
			return rec, errors.New("invalid staging identity in write record")
		}
	}
	return rec, nil
}

var errPublishNameUnknown = errors.New("publication name lookup failed")

// cleanStaging remembers successful cleanup while the publication fence
// continues to hold the ID.
func (m *writeManager) cleanStaging(e *writeEntry) error {
	if e.stagingCleaned {
		return nil
	}
	if err := m.cleanup(e); err != nil {
		return err
	}
	e.stagingCleaned = true
	return nil
}

// cleanup removes the staging file of an expired write when it still is the
// file that the helper created, then the record. It returns the first error
// and keeps the record when the staging file stays, so a retry has what it
// needs. A Unix finish can leave the staging name linked to the published
// file. Remove the staging name and flush its directory before releasing the
// reservation.
func (m *writeManager) cleanup(e *writeEntry) error {
	if e.publishUnknown {
		// The lookup after the rename failed. Keep the staging link, the
		// reservation and the record until the lookup gives an answer.
		e.settlePublishName()
		if e.publishUnknown {
			return errPublishNameUnknown
		}
	}
	if !e.recordOnly {
		if err := m.removeStaging(e); err != nil {
			return err
		}
	}
	// Look before removeReservation releases the file that pins the identity.
	if err := m.removeFallbackStaging(e); err != nil {
		return err
	}
	// The unlink, or the absence that an earlier attempt or process left, must
	// be on stable storage before the seed and the record go: a record deleted
	// first could survive a power loss alone and leave the staging entry
	// without a record that leads to it. A failure returns here, and the
	// retry runs the flush again.
	if err := m.syncStagingDir(e); err != nil {
		return err
	}
	if err := e.removeReservation(); err != nil {
		return err
	}
	// The staging name is gone or kept for good, and so is the reservation,
	// which can lie below the pinned directory. A failed cleanup returned
	// above and keeps the pin for the retry.
	e.closeStageDir()
	return m.removeRecord(e.recordPath)
}

// removeStaging removes the staging file of e. A file at the staging path
// that is not the file the helper created (somebody replaced it) is kept.
func (m *writeManager) removeStaging(e *writeEntry) error {
	if e.recovered && e.stageDir == nil {
		if err := m.locateMovedStaging(e); err != nil {
			return err
		}
	}
	if e.reservation != nil {
		owned, err := e.ownsStaging()
		if err != nil || !owned {
			return err
		}
	}
	switch {
	case m.removeFile != nil:
		return m.removeStagingName(e, m.removeFile)
	case e.stageDir != nil:
		return m.removePinnedStaging(e)
	default:
		return m.removeStagingByPath(e)
	}
}

// removeStagingName checks the staging path and then removes it with remove.
func (m *writeManager) removeStagingName(e *writeEntry, remove func(string) error) error {
	if e.identity != nil {
		current, err := identityOfPath(e.tmp)
		switch {
		case isAbsentError(err):
			return nil
		case err != nil:
			return err
		case current != *e.identity:
			m.logger.Warn("keep replaced file at the write staging path", "write_id", e.id)
			return nil
		}
	}
	if err := remove(e.tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
