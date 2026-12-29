// SPDX-License-Identifier: FSL-1.1-ALv2

package images

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/lockfile"
)

// ErrLocked reports that another handle, in this or another process, holds
// the lock of an image destination. A build holds it from before it removes the staging directory
// until its install and cleanup are done.
var ErrLocked = errors.New("images: the image destination is locked")

// Lock is a cross-process file lock. The operating system releases it when
// the holder closes the file or the process ends.
type Lock struct {
	f *os.File
}

func publicationLockPath(dir string) string { return dir + ".publication.lock" }

func publicationGateLockPath(dir string) string { return dir + ".publication.gate.lock" }

// trySharedPublication checks the gate on both sides of acquiring shared
// publication access. Normal readers leave the gate lock free for a writer.
func trySharedPublication(dir string) (*Lock, error) {
	gate, err := openLockPath(publicationGateLockPath(dir))
	if err != nil {
		return nil, err
	}
	defer gate.Close()
	if err := checkPublicationGate(gate); err != nil {
		return nil, err
	}
	publication, err := tryLock(publicationLockPath(dir), lockfile.Shared)
	if err != nil {
		return nil, err
	}
	// A writer may have marked its intent since the first check. Give up
	// publication access so that it can finish draining readers.
	info, err := gate.Stat()
	if err != nil {
		publication.releaseAndLog()
		return nil, err
	}
	if info.Size() != 0 {
		publication.releaseAndLog()
		return nil, ErrLocked
	}
	return publication, nil
}

// checkPublicationGate uses the file length as a marker. Metadata checks need
// no byte lock, so readers can see a pending writer without competing with it.
func checkPublicationGate(gate *os.File) error {
	info, err := gate.Stat()
	if err != nil || info.Size() == 0 {
		return err
	}
	// A nonempty gate can survive a crash. The lock proves no writer is
	// using it before we clear the stale marker on the same file.
	if err := acquireFileLock(gate, lockfile.Exclusive); err != nil {
		return err
	}
	return errors.Join(gate.Truncate(0), lockfile.Unlock(gate))
}

func markPublicationPending(dir string, acquire func(string, lockfile.Mode) (*Lock, error)) (*Lock, error) {
	gate, err := acquire(publicationGateLockPath(dir), lockfile.Exclusive)
	if err != nil {
		return nil, err
	}
	if err := gate.f.Truncate(1); err != nil {
		gate.releaseAndLog()
		return nil, err
	}
	return gate, nil
}

func (l *Lock) releasePublicationGate() {
	if err := l.f.Truncate(0); err != nil {
		slog.Warn("clear the image publication gate failed", "lock_path", l.f.Name(), "error", err)
	}
	l.releaseAndLog()
}

// LockPath returns the lock file of an image directory: the sibling
// `<dir>.build.lock` (for example images/windows.build.lock), next to the
// staging directory `<dir>.build` that it protects. Install, Recover and the
// platform builders never remove it, so every process locks the same file.
func LockPath(dir string) string { return dir + ".build.lock" }

// TryLock takes the exclusive lock of the image directory dir without
// waiting. It returns ErrLocked when another handle holds the lock. The
// image build holds this lock through staging, installation and cleanup.
// Recovery takes it before making changes.
func TryLock(dir string) (*Lock, error) {
	return tryLock(LockPath(dir), lockfile.Exclusive)
}

func openLockPath(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create the images directory: %w", err)
	}
	f, err := openLockFile(path)
	if err != nil {
		return nil, fmt.Errorf("open the image lock: %w", err)
	}
	return f, nil
}

func tryLock(path string, mode lockfile.Mode) (*Lock, error) {
	f, err := openLockPath(path)
	if err != nil {
		return nil, err
	}
	if err := acquireFileLock(f, mode); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &Lock{f: f}, nil
}

func acquireFileLock(f *os.File, mode lockfile.Mode) error {
	ok, err := lockfile.TryLock(f, mode)
	if err != nil {
		return fmt.Errorf("lock %s: %w", f.Name(), err)
	}
	if !ok {
		return ErrLocked
	}
	return nil
}

// Release unlocks and closes the lock file. It leaves the file in place:
// removing it would let a waiting process lock an unlinked file while a third
// process creates and locks a new one.
func (l *Lock) Release() error {
	unlockErr := lockfile.Unlock(l.f)
	closeErr := l.f.Close()
	return errors.Join(unlockErr, closeErr)
}

func waitLock(ctx context.Context, path string, mode lockfile.Mode) (*Lock, error) {
	return waitForLock(ctx, func() (*Lock, error) { return tryLock(path, mode) })
}

func waitForLock(ctx context.Context, try func() (*Lock, error)) (*Lock, error) {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		lock, err := try()
		if err == nil {
			if err := ctx.Err(); err != nil {
				lock.releaseAndLog()
				return nil, err
			}
			return lock, nil
		}
		if !errors.Is(err, ErrLocked) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (l *Lock) releaseAndLog() {
	path := l.f.Name()
	if err := l.Release(); err != nil {
		slog.Warn("release the image lock failed", "lock_path", path, "error", err)
	}
}
