// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

// ErrStateDirInUse reports a state directory that another helper process
// holds. The message omits the path.
var ErrStateDirInUse = errors.New("guest: state directory is in use by another helper")

// stateLockName is the lock file in the state directory. The helper never
// removes it: the lock belongs to the open file, not to the name.
const stateLockName = "guest.lock"

const stateLockMode = 0o600

// stateLock is the exclusive ownership of a state directory. The operating
// system releases it when the process ends, so a helper that crashed never
// leaves a stale lock and its replacement reclaims the directory.
type stateLock struct {
	once sync.Once
	file *os.File
	// dir is the state directory after symlink resolution. Callers use it
	// for every later path, so creation, the lock and the state files all
	// name the same directory.
	dir string
}

// lockStateDir takes the exclusive lock of dir without waiting. It creates
// dir when it is missing. It returns ErrStateDirInUse when another open file
// description or process holds the lock, which includes a second helper of
// the same process. It resolves symlinks once after creation and returns the
// resolved directory in the lock, because the operating system resolves `..`
// after a symlink when it creates the directory but a lexical join does not.
// The returned errors omit the path, because the caller logs them.
func lockStateDir(dir string) (*stateLock, error) {
	if err := mkdirPrivateAll(dir); err != nil {
		return nil, fmt.Errorf("guest: create state directory: %w", pathFree(err))
	}
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, fmt.Errorf("guest: resolve state directory: %w", pathFree(err))
	}
	f, err := openStateLockFile(dir)
	if err != nil {
		return nil, fmt.Errorf("guest: open state directory lock: %w", pathFree(err))
	}
	locked, err := tryLockFile(f)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("guest: lock state directory: %w", pathFree(err))
	}
	if !locked {
		_ = f.Close()
		return nil, ErrStateDirInUse
	}
	// The helper owns the directory now, so the flush below runs on every
	// start, not only the one that created the directories: a start that
	// found the directories of a crashed earlier start completes the flush
	// that this earlier start did not finish.
	if err := syncStateDirChain(dir); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("guest: sync state directory: %w", pathFree(err))
	}
	return &stateLock{file: f, dir: dir}, nil
}

// syncStateDirChain flushes the entries of dir and of each ancestor of dir, so
// the name of every state path component (including the ones that
// mkdirPrivateAll just created) survives a power loss. The flush of a
// directory persists the names of its children, so the chain from dir up to
// the root covers each component. The walk does not know which components an
// earlier start created, and a start that crashed before the flush finished
// leaves existing directories, so it repeats the flush on every start; the
// cost is one directory sync per path component.
//
// An ancestor that the helper may not open cannot be flushed through its own
// descriptor, and syncUnopenableDirectory decides what that means. Windows and
// file systems without directory flush make syncRecordDirectory a no-op.
func syncStateDirChain(dir string) error {
	// opened is the nearest directory below current that was flushed through
	// its own descriptor, and child is the chain component inside current.
	opened, child := "", ""
	for current := dir; ; {
		switch err := syncRecordDirectory(current); {
		case err == nil:
			opened = current
		case current == dir || !errors.Is(err, fs.ErrPermission):
			return err
		default:
			if err := syncUnopenableDirectory(current, child, opened, err); err != nil {
				return err
			}
		}
		parent := filepath.Dir(current)
		if parent == current {
			return nil
		}
		child, current = current, parent
	}
}

// release drops the lock and closes its file. It is safe to call more than once.
func (l *stateLock) release() {
	if l == nil {
		return
	}
	l.once.Do(func() { closeStateLockFile(l.file) })
}

// pathFree returns the operating system error inside a *os.PathError, whose
// text repeats the path.
func pathFree(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}
