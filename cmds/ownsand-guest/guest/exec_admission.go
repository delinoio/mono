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
	"strings"
	"time"

	"github.com/delinoio/mono/internal/atomicfile"
)

// Durable exec admissions.
//
// The helper deduplicates a start request by exec_id in memory, so a
// replacement helper does not know the execs of the helper that it replaces.
// The device agent sends the start request again until a stream delivered an
// event of the exec, and an event can be absent although the earlier helper
// already started the command (the stream failed before the first event, or
// the helper exited right after it started the command). Without a durable
// record, the replacement helper would run that command a second time.
//
// The helper therefore writes one empty file per exec in
// <state-dir>/exec-admissions/ before it starts the command. The file name is
// the SHA-256 of the exec_id, so no exec_id or other request content reaches
// the disk path. A replacement helper adopts the files that it finds as
// admissions of an earlier helper and rejects a start request for them with
// NOT_FOUND, like an attach to an exec that it does not know. It never starts
// the command again. An adopted admission and the file of an exec that the
// sweep forgot end after the exec retention time, which is far longer than the
// time in which the agent can still send a start request again.

const (
	execAdmissionDir    = "exec-admissions"
	execAdmissionSuffix = ".admitted"
)

// execAdmissions is the directory of exec admission files. A nil value keeps
// no files: the helper then cannot tell a replacement helper that it started
// a command, and logs a warning once at startup.
type execAdmissions struct {
	dir    string
	logger *slog.Logger
}

// openExecAdmissions returns nil when the helper cannot keep admissions. That
// does not stop the helper: a sandbox with a full disk must stay reachable.
func openExecAdmissions(stateDir string, logger *slog.Logger) *execAdmissions {
	dir := filepath.Join(stateDir, execAdmissionDir)
	if err := mkdirPrivateAll(dir); err != nil {
		logger.Warn("exec admissions are not recorded; a helper restart can start an exec again", "error", sanitizedError(pathFree(err)))
		return nil
	}
	return &execAdmissions{dir: dir, logger: logger}
}

// execAdmissionKey is the file stem of execID.
func execAdmissionKey(execID string) string {
	sum := sha256.Sum256([]byte(execID))
	return hex.EncodeToString(sum[:])
}

func (a *execAdmissions) path(key string) string {
	return filepath.Join(a.dir, key+execAdmissionSuffix)
}

// record writes the admission of execID. It does not sync: the file only has
// to survive the helper process, and a new boot ends the command anyway. A
// failure is logged and does not stop the command.
func (a *execAdmissions) record(execID string) {
	if a == nil {
		return
	}
	path := a.path(execAdmissionKey(execID))
	if err := writeStateFile(path, nil, atomicfile.Options{Perm: 0o600, TempPath: path + ".tmp"}); err != nil {
		a.logger.Warn("exec admission is not recorded; a helper restart can start the exec again", "exec_id", execID, "error", sanitizedError(pathFree(err)))
	}
}

// forget removes the admission file of the exec with the given key.
func (a *execAdmissions) forget(key string) {
	if a == nil {
		return
	}
	if err := os.Remove(a.path(key)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		a.logger.Warn("remove exec admission failed", "error", sanitizedError(pathFree(err)))
	}
}

// load returns the keys of the admissions that an earlier helper left. It
// removes every other entry of the directory.
func (a *execAdmissions) load() []string {
	if a == nil {
		return nil
	}
	items, err := os.ReadDir(a.dir)
	if err != nil {
		a.logger.Warn("list exec admissions failed", "error", sanitizedError(pathFree(err)))
		return nil
	}
	var keys []string
	for _, item := range items {
		name := item.Name()
		if key, ok := strings.CutSuffix(name, execAdmissionSuffix); ok && !item.IsDir() {
			keys = append(keys, key)
			continue
		}
		if err := os.RemoveAll(filepath.Join(a.dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			a.logger.Warn("remove exec admission leftover failed", "error", sanitizedError(pathFree(err)))
		}
	}
	return keys
}

// adoptAdmissions marks the execs of an earlier helper as known. Call it
// before the server admits requests.
func (m *execManager) adoptAdmissions() {
	keys := m.admissions.load()
	if len(keys) == 0 {
		return
	}
	expiry := m.now().Add(m.retention)
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, key := range keys {
		m.adopted[key] = expiry
	}
}

// expireAdopted forgets the adopted admissions that ended, with m.mu held, and
// returns their keys so that the caller can remove the files after it
// released the lock.
func (m *execManager) expireAdopted(now time.Time) []string {
	var keys []string
	for key, expiry := range m.adopted {
		if !now.Before(expiry) {
			delete(m.adopted, key)
			keys = append(keys, key)
		}
	}
	return keys
}
