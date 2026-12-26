// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"strings"
)

const (
	reservationPrefix = ".ownsand-reserve-"
	writeSeedName     = "file"
	writePublishName  = "publish"
	// writeRetirePrefix starts the private name of a staging entry that the
	// Unix cleanup moved out of the destination directory to verify it.
	writeRetirePrefix = "retire-"
)

type writeReservation struct {
	Dir       string        `json:"dir"`
	Identity  fileIdentity  `json:"identity"`
	Workspace *fileIdentity `json:"workspace,omitempty"`
	Acquiring bool          `json:"acquiring,omitempty"`
}

func (r *writeReservation) validFor(staging string) bool {
	parent, name := splitTarget(r.Dir)
	stageParent, stageName := splitTarget(staging)
	return (r.Workspace != nil || parent == stageParent) && name != stageName &&
		strings.HasPrefix(name, reservationPrefix) && checkGuestPath(staging) == nil
}

func (r *writeReservation) file() string {
	return siblingPath(r.Dir, writeSeedName)
}

// stageLink exposes the reserved object at the staging path, in the pinned
// destination directory on platforms that pin one. Tests interrupt or fail this
// operation to exercise the initialization boundary.
var stageLink = linkStaging

// reservationIdentityOfFile lets tests interrupt the metadata lookup just
// after mkdir and before the reservation identity can be recorded.
var reservationIdentityOfFile = identityOfFile

func (m *writeManager) createStaging(e *writeEntry, parent string) error {
	err := m.createStagingIn(e, parent, m.reservationDir)
	if !errors.Is(err, writeVolumeMismatch) || e.gone {
		return err
	}
	// Links cannot cross mount points. Keep a reusable private workspace
	// beside the target when the state workspace is on a different mount.
	e.identity, e.reservation = nil, nil
	e.recordOnly = false
	return m.createStagingIn(e, parent, siblingPath(parent, m.reservationName))
}

func (m *writeManager) createStagingIn(e *writeEntry, parent, workspacePath string) (err error) {
	workspace, workspaceID, err := openWriteWorkspace(workspacePath, true)
	if err != nil {
		return err
	}
	defer workspace.Close()
	name := reservationPrefix + rand.Text()
	// Prove this name is unused before recording intent. The workspace is
	// private, and each helper operation chooses its own random name.
	if _, err := workspace.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
		if err == nil {
			return fs.ErrExist
		}
		return err
	}
	e.reservation = &writeReservation{
		Dir: siblingPath(workspacePath, name), Workspace: &workspaceID, Acquiring: true,
	}

	linked := false
	var seed *os.File
	// Install the cleanup before the first save. A durable save renames the
	// record into place and then syncs the directory, so a sync failure
	// leaves the canonical record behind. The failed setup drops its entry,
	// and no sweep finds a record that no entry owns.
	defer func() {
		if seed != nil {
			seed.Close()
		}
		if err == nil {
			return
		}
		e.closeFile()
		e.recordOnly = !linked
		if cleanupErr := m.cleanup(e); cleanupErr != nil {
			m.logger.Warn("clean up write initialization failed", "write_id", e.id, "error", sanitizedError(cleanupErr))
			e.gone = true
		}
	}()
	if err := saveWriteRecord(e, true); err != nil {
		m.logger.Warn("save write intent failed", "write_id", e.id, "error", sanitizedError(err))
		return err
	}
	if err := workspace.Mkdir(name, 0o700); err != nil {
		if errors.Is(err, fs.ErrExist) {
			e.reservation = nil
		}
		return err
	}
	if err := repairWriteReservationDir(workspace, name); err != nil {
		return err
	}
	identity, err := identifyWriteReservation(workspace, name)
	if err != nil {
		return err
	}
	e.reservation.Identity = identity
	e.reservation.Acquiring = false
	if same, err := checkWriteIdentity(e.reservation.Dir, identity); err != nil {
		return err
	} else if !same {
		return fs.ErrNotExist
	}

	// Record the directory identity before adding anything to it.
	if err := saveWriteRecord(e, true); err != nil {
		m.logger.Warn("save write intent failed", "write_id", e.id, "error", sanitizedError(err))
		return err
	}
	seed, err = createWriteSeed(e.reservation.file(), parent)
	if err != nil {
		return err
	}
	identity, err = identityOfFile(seed)
	if err != nil {
		return err
	}
	e.identity = &identity
	// Pin before linking, so that the link is never outside the handle that
	// cleanup uses when the destination directory moves.
	if err := m.pinStagingDir(e, parent); err != nil {
		return err
	}
	// Commit the file identity and the pinned directory before creating the
	// staging name. Linking fails if a file already exists there and leaves
	// that file untouched.
	if err := saveWriteRecord(e, true); err != nil {
		m.logger.Warn("save write intent failed", "write_id", e.id, "error", sanitizedError(err))
		return err
	}
	if err := stageLink(e.reservation.file(), e.stageDir, e.tmp); err != nil {
		return err
	}

	linked = true
	err = seed.Close()
	seed = nil
	if err != nil {
		return err
	}
	e.file, err = os.OpenFile(e.tmp, stagingReopenFlags, 0)
	if err != nil {
		return err
	}
	current, err := identityOfFile(e.file)
	if err != nil {
		return err
	}
	if current != *e.identity {
		return fs.ErrNotExist
	}
	return nil
}

func identifyWriteReservation(workspace *os.Root, name string) (fileIdentity, error) {
	dir, err := workspace.Open(name)
	if err != nil {
		return fileIdentity{}, err
	}
	defer dir.Close()
	return reservationIdentityOfFile(dir)
}

func checkWriteIdentity(path string, identity fileIdentity) (bool, error) {
	current, err := identityOfPath(path)
	if isAbsentError(err) {
		return false, nil
	}
	return err == nil && current == identity, err
}

// reservationDirectory reaches the entries of one reservation directory that
// still has the recorded identity, by its path or through an open handle.
type reservationDirectory interface {
	// matches reports whether name holds the file with identity.
	matches(name string, identity fileIdentity) (bool, error)
	// remove removes the entry name; an absent entry is not an error.
	remove(name string) error
	entryNames() ([]string, error)
	// removeSelf removes the directory, which must be empty.
	removeSelf() error
	close()
}

// pathReservation reaches a reservation directory by its path.
type pathReservation string

func (p pathReservation) matches(name string, identity fileIdentity) (bool, error) {
	return checkWriteIdentity(siblingPath(string(p), name), identity)
}

func (p pathReservation) remove(name string) error {
	if err := os.Remove(siblingPath(string(p), name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (p pathReservation) entryNames() ([]string, error) {
	items, err := os.ReadDir(string(p))
	names := make([]string, len(items))
	for i, item := range items {
		names[i] = item.Name()
	}
	return names, err
}

func (p pathReservation) removeSelf() error {
	if err := os.Remove(string(p)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (p pathReservation) close() {}

// openReservation returns the reservation directory of e, or nil when it is
// gone or another directory has its place. A reservation in the destination
// directory moves together with that directory, so a pinned write reaches it
// through the pin and not through its recorded path.
func (e *writeEntry) openReservation() (reservationDirectory, error) {
	r := e.reservation
	if e.stageDir != nil && e.pinnedReservationPath != "" {
		return e.openPinnedReservation()
	}
	owned, err := checkWriteIdentity(r.Dir, r.Identity)
	if err != nil || !owned {
		return nil, err
	}
	return pathReservation(r.Dir), nil
}

// ownsStaging requires the original reservation file to exist. That link
// prevents the filesystem from reusing the original file identity after a
// replacement at the staging path.
func (e *writeEntry) ownsStaging() (bool, error) {
	if e.identity == nil {
		return false, nil
	}
	dir, err := e.openReservation()
	if err != nil || dir == nil {
		return false, err
	}
	defer dir.close()
	return dir.matches(writeSeedName, *e.identity)
}

func (e *writeEntry) removeReservation() error {
	r := e.reservation
	if r == nil {
		return nil
	}
	if r.Acquiring {
		return r.removeAcquisition()
	}
	dir, err := e.openReservation()
	if err != nil || dir == nil {
		return err
	}
	defer dir.close()

	var owned bool
	if e.identity != nil {
		// A finish can leave this link after a failure or a restart.
		if published, err := dir.matches(writePublishName, *e.identity); err != nil {
			return err
		} else if published {
			if err := dir.remove(writePublishName); err != nil {
				return err
			}
		}
		if err := removeRetiredStaging(dir, *e.identity); err != nil {
			return err
		}
		owned, err = dir.matches(writeSeedName, *e.identity)
	} else {
		// The initial intent only authorizes cleanup inside the verified,
		// private directory. The helper creates only one empty regular
		// file there before it records that file's identity.
		var info fs.FileInfo
		// A write without a recorded file identity is never pinned, so
		// the reservation path is current.
		info, err = os.Lstat(r.file())
		owned = err == nil && info.Mode().IsRegular() && info.Size() == 0
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if owned {
		if err := dir.remove(writeSeedName); err != nil {
			return err
		}
	}
	// Preserve a reservation that contains any entries we did not verify.
	names, err := dir.entryNames()
	if isAbsentError(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return dir.removeSelf()
	}
	return nil
}

// removeRetiredStaging removes the staging link that an interrupted cleanup
// left under a private name in dir. Another file under such a name stays.
func removeRetiredStaging(dir reservationDirectory, identity fileIdentity) error {
	names, err := dir.entryNames()
	if isAbsentError(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, name := range names {
		if !strings.HasPrefix(name, writeRetirePrefix) {
			continue
		}
		owned, err := dir.matches(name, identity)
		if err != nil {
			return err
		}
		if owned {
			if err := dir.remove(name); err != nil {
				return err
			}
		}
	}
	return nil
}
