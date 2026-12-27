// SPDX-License-Identifier: FSL-1.1-ALv2

package update

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sync"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
)

// Installer replaces the agent executable.
type Installer interface {
	Install(artifactPath string) error
}

// ExecutableInstaller replaces the executable at Path.
type ExecutableInstaller struct {
	Path string

	// rename and goos are test seams. A nil rename uses os.Rename and an empty
	// goos uses runtime.GOOS. They let tests drive the Windows rename sequence
	// and its failures on any host. Production code leaves both unset.
	rename func(oldPath, newPath string) error
	goos   string

	// readDir and removeFile are test seams for the startup cleanup of
	// abandoned staging files. Nil values use os.ReadDir and os.Remove.
	readDir    func(string) ([]os.DirEntry, error)
	removeFile func(string) error
}

// installGuards holds one mutex per cleaned executable path. Install holds the
// mutex of its Path from the first staging write until it returns, and the
// startup cleanup of abandoned staging files takes it without blocking, so the
// cleanup never removes the staging file of an installation that runs in this
// process.
var installGuards sync.Map // map[string]*sync.Mutex

func installGuard(path string) *sync.Mutex {
	guard, _ := installGuards.LoadOrStore(filepath.Clean(path), new(sync.Mutex))
	return guard.(*sync.Mutex)
}

// Install copies the artifact next to the executable and renames it into
// place. On Windows the running executable is renamed away first, because
// Windows cannot replace a running executable. When the rename of the new
// executable onto Path then fails, Install renames the previous executable
// back to Path, so the next start still finds it.
func (i ExecutableInstaller) Install(artifactPath string) error {
	data, err := os.ReadFile(artifactPath)
	if err != nil {
		return err
	}
	guard := installGuard(i.Path)
	guard.Lock()
	defer guard.Unlock()
	rename := i.rename
	if rename == nil {
		rename = os.Rename
	}
	goos := i.goos
	if goos == "" {
		goos = runtime.GOOS
	}
	next := i.Path + ".new"
	if err := store.WriteFileAtomic(next, data, 0o755); err != nil {
		return err
	}
	if goos != "windows" {
		if err := rename(next, i.Path); err != nil {
			// Path still holds the previous executable, so the staged copy is
			// only a leftover.
			removeStaging(next)
			return err
		}
		return nil
	}
	old := i.Path + ".old"
	// A failed install whose restore also failed leaves Path missing and the
	// previous bytes at old. A later install must keep old, because it is the
	// only copy of the previous executable, and it has no executable to move.
	// It publishes the staged executable straight to Path.
	retainedOld := false
	if _, err := os.Lstat(i.Path); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			// Nothing was moved, so old and Path stay as they were.
			removeStaging(next)
			return err
		}
		if _, oldErr := os.Lstat(old); oldErr == nil {
			retainedOld = true
		}
	}
	if !retainedOld {
		os.Remove(old)
		if err := rename(i.Path, old); err != nil {
			// Path was not moved and still holds the previous executable.
			removeStaging(next)
			return err
		}
	}
	if err := rename(next, i.Path); err != nil {
		// Path is missing now and the previous bytes are at old. Put them back.
		if restoreErr := rename(old, i.Path); restoreErr != nil {
			slog.Error("agent update install failed and the previous executable was not restored",
				"path", i.Path, "previous_path", old, "install_error", err, "restore_error", restoreErr)
			return fmt.Errorf("update: install %q failed: %w; restoring the previous executable from %q failed, so %q is not restored: %v",
				i.Path, err, old, i.Path, restoreErr)
		}
		slog.Warn("agent update install failed and the previous executable was restored",
			"path", i.Path, "previous_path", old, "install_error", err)
		removeStaging(next)
		return err
	}
	return nil
}

// CleanupStaging removes the staging files that an interrupted Unix install
// left beside the executable: the regular file named exactly Path+".new" and
// the regular files named ".<base>.new.tmp-<digits>" that store.WriteFileAtomic
// creates for it (<base> is the base name of Path). Earlier agent releases
// used the same names. It never follows symbolic links and leaves every other
// entry, including directories and symbolic links with these names.
//
// The cleanup is best effort and never returns an error: a listing or removal
// failure is logged with the operation and path and leaves the affected entry
// in place. It does nothing on Windows, whose launcher owns its staging, and
// when the installation guard of Path is held, because an installation in this
// process may be writing the staging file. A nil logger uses slog.Default.
func (i ExecutableInstaller) CleanupStaging(logger *slog.Logger) {
	goos := i.goos
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos == "windows" || i.Path == "" {
		return
	}
	if logger == nil {
		logger = slog.Default()
	}
	guard := installGuard(i.Path)
	if !guard.TryLock() {
		logger.Info("update staging cleanup skipped because an installation holds the executable", "executable", i.Path)
		return
	}
	defer guard.Unlock()
	readDir, removeFile := i.readDir, i.removeFile
	if readDir == nil {
		readDir = os.ReadDir
	}
	if removeFile == nil {
		removeFile = os.Remove
	}
	dir, base := filepath.Split(i.Path)
	if dir == "" {
		dir = "."
	}
	staged := base + ".new"
	fragment := regexp.MustCompile(`^\.` + regexp.QuoteMeta(staged) + `\.tmp-[0-9]+$`)
	entries, err := readDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			logger.Warn("update staging cleanup failed", "operation", "list", "path", dir, "error", err)
		}
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if name != staged && !fragment.MatchString(name) {
			continue
		}
		path := filepath.Join(dir, name)
		// The listing type can be stale or unknown, so inspect the entry itself
		// without following a symbolic link.
		info, err := os.Lstat(path)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				logger.Warn("update staging cleanup failed", "operation", "inspect", "path", path, "error", err)
			}
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if err := removeFile(path); err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				logger.Warn("update staging cleanup failed", "operation", "remove", "path", path, "error", err)
			}
			continue
		}
		logger.Info("abandoned update staging file removed", "path", path, "size_bytes", info.Size())
	}
}

// stagingCleaner is implemented by an Installer that leaves staging files
// beside the executable and can remove abandoned ones at startup.
type stagingCleaner interface {
	CleanupStaging(logger *slog.Logger)
}

// removeStaging deletes the staged executable after a failed install whose
// Path holds a working executable again. It keeps the staged copy when the
// restore failed, because that copy is then a recovery file. A removal error is
// logged and never replaces the install error.
func removeStaging(next string) {
	if err := os.Remove(next); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("agent update install could not remove the staged executable",
			"staged_path", next, "error", err)
	}
}
