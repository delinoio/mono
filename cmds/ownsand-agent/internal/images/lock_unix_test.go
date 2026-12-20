// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package images

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const (
	lockUmaskHelperDir   = "OWNSAND_IMAGES_LOCK_UMASK_HELPER_DIR"
	lockUmaskHelperUmask = "OWNSAND_IMAGES_LOCK_UMASK_HELPER_UMASK"
	lockUmaskHelperKind  = "OWNSAND_IMAGES_LOCK_UMASK_HELPER_KIND"
)

// lockKinds names the two persistent lock files next to an image directory.
var lockKinds = []struct {
	name string
	path func(dir string) string
}{
	{"build", LockPath},
	{"publication", publicationLockPath},
}

func lockKindPath(t *testing.T, kind, dir string) string {
	t.Helper()
	for _, k := range lockKinds {
		if k.name == kind {
			return k.path(dir)
		}
	}
	t.Fatalf("unknown lock kind %q", kind)
	return ""
}

// TestLockUmaskHelper is the subprocess body of the umask tests. It sets the
// umask given by the environment, takes the exclusive lock of the named kind
// on a fresh file, reports "locked" on standard output and holds the lock until
// standard input reaches end of file.
func TestLockUmaskHelper(t *testing.T) {
	dir := os.Getenv(lockUmaskHelperDir)
	if dir == "" {
		t.Skip("subprocess helper")
	}
	mask, err := strconv.ParseUint(os.Getenv(lockUmaskHelperUmask), 8, 32)
	if err != nil {
		t.Fatal(err)
	}
	// Change the process-wide umask only in this dedicated subprocess.
	unix.Umask(int(mask))
	lock, err := tryLock(lockKindPath(t, os.Getenv(lockUmaskHelperKind), dir), exclusiveLock)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("locked")
	_, _ = io.Copy(io.Discard, os.Stdin)
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
}

type lockHelper struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
}

func startLockHelper(t *testing.T, dir, kind string, mask int) *lockHelper {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockUmaskHelper$", "-test.v")
	cmd.Env = append(os.Environ(),
		lockUmaskHelperDir+"="+dir,
		lockUmaskHelperKind+"="+kind,
		fmt.Sprintf("%s=%04o", lockUmaskHelperUmask, mask))
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	h := &lockHelper{cmd: cmd, stdin: stdin}
	t.Cleanup(func() { _ = h.finish() })
	scanner := bufio.NewScanner(stdout)
	ready := false
	for scanner.Scan() {
		if scanner.Text() == "locked" {
			ready = true
			break
		}
	}
	if !ready {
		_ = h.finish()
		t.Fatalf("helper under umask %04o did not take the %s lock", mask, kind)
	}
	// Drain the rest of the output so that the helper never blocks on it.
	go func() { _, _ = io.Copy(io.Discard, stdout) }()
	return h
}

func (h *lockHelper) finish() error {
	_ = h.stdin.Close()
	if h.cmd.ProcessState != nil {
		return nil
	}
	return h.cmd.Wait()
}

func mustMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("mode of %s = %04o, want %04o", path, got, want)
	}
}

func TestLockFileCreatedUnderOwnerMaskingUmask(t *testing.T) {
	for _, mask := range []int{0o200, 0o400, 0o600} {
		for _, k := range lockKinds {
			t.Run(fmt.Sprintf("%04o/%s", mask, k.name), func(t *testing.T) {
				root := t.TempDir()
				dir := filepath.Join(root, WindowsDir)
				path := k.path(dir)
				helper := startLockHelper(t, dir, k.name, mask)

				// The creator holds the lock. A new descriptor of the same
				// user must open the file and see the lock as busy.
				mustMode(t, path, 0o600)
				if _, err := tryLock(path, exclusiveLock); !errors.Is(err, ErrLocked) {
					t.Fatalf("exclusive lock while held = %v, want ErrLocked", err)
				}
				if _, err := tryLock(path, sharedLock); !errors.Is(err, ErrLocked) {
					t.Fatalf("shared lock while held = %v, want ErrLocked", err)
				}
				if err := helper.finish(); err != nil {
					t.Fatalf("helper: %v", err)
				}

				lock, err := tryLock(path, exclusiveLock)
				if err != nil {
					t.Fatalf("lock after release = %v", err)
				}
				if err := lock.Release(); err != nil {
					t.Fatal(err)
				}
				mustMode(t, path, 0o600)
			})
		}
	}
}

func TestPublicLockPathsOpenAfterOwnerMaskingUmask(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, WindowsDir)
	helper := startLockHelper(t, dir, "build", 0o600)
	if _, err := TryLock(dir); !errors.Is(err, ErrLocked) {
		t.Fatalf("TryLock while held = %v, want ErrLocked", err)
	} else if strings.Contains(err.Error(), "another process") {
		t.Fatalf("ErrLocked text names another process: %v", err)
	}
	if err := helper.finish(); err != nil {
		t.Fatal(err)
	}
	lock, err := TryLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
}

// legacyLock creates a lock file that an earlier agent left behind with the
// given mode, in a private parent directory.
func legacyLock(t *testing.T, kind string, mode os.FileMode) (path string) {
	t.Helper()
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	path = lockKindPath(t, kind, filepath.Join(parent, WindowsDir))
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
	return path
}

func inodeOf(t *testing.T, path string) (dev, ino uint64) {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		t.Fatal(err)
	}
	return uint64(st.Dev), uint64(st.Ino)
}

func TestLegacyLockFileRepairedInPlace(t *testing.T) {
	for _, mode := range []os.FileMode{0o000, 0o200, 0o400} {
		for _, k := range lockKinds {
			t.Run(fmt.Sprintf("%04o/%s", mode, k.name), func(t *testing.T) {
				path := legacyLock(t, k.name, mode)
				dev, ino := inodeOf(t, path)

				lock, err := tryLock(path, exclusiveLock)
				if err != nil {
					t.Fatalf("lock of legacy file = %v", err)
				}
				mustMode(t, path, 0o600)
				if d, i := inodeOf(t, path); d != dev || i != ino {
					t.Errorf("repair replaced the inode: %d/%d, want %d/%d", d, i, dev, ino)
				}
				if _, err := tryLock(path, sharedLock); !errors.Is(err, ErrLocked) {
					t.Errorf("shared lock beside the repaired holder = %v, want ErrLocked", err)
				}
				if err := lock.Release(); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

// TestLegacyLockRepairKeepsExistingHolder opens the file first, takes the lock
// on that descriptor and only then strips the owner bits, as an earlier agent
// that still runs would leave it. The repair must keep the inode, so the old
// flock still contends and shared readers still share.
func TestLegacyLockRepairKeepsExistingHolder(t *testing.T) {
	for _, mode := range []os.FileMode{0o000, 0o200, 0o400} {
		for _, shared := range []bool{false, true} {
			t.Run(fmt.Sprintf("%04o/shared=%t", mode, shared), func(t *testing.T) {
				path := legacyLock(t, "build", 0o600)
				held := exclusiveLock
				if shared {
					held = sharedLock
				}
				holder, err := tryLock(path, held)
				if err != nil {
					t.Fatal(err)
				}
				defer holder.Release()
				if err := os.Chmod(path, mode); err != nil {
					t.Fatal(err)
				}

				if shared {
					reader, err := tryLock(path, sharedLock)
					if err != nil {
						t.Fatalf("shared reader beside a shared holder = %v", err)
					}
					defer reader.Release()
					if _, err := tryLock(path, exclusiveLock); !errors.Is(err, ErrLocked) {
						t.Errorf("writer beside shared holders = %v, want ErrLocked", err)
					}
				} else {
					for _, m := range []lockMode{exclusiveLock, sharedLock} {
						if _, err := tryLock(path, m); !errors.Is(err, ErrLocked) {
							t.Errorf("lock mode %d beside the exclusive holder = %v, want ErrLocked", m, err)
						}
					}
				}
				mustMode(t, path, 0o600)
			})
		}
	}
}

func TestLockFileRejectsIneligibleTargets(t *testing.T) {
	asRoot := os.Geteuid() == 0
	t.Run("other permission bits", func(t *testing.T) {
		for _, mode := range []os.FileMode{0o640, 0o604, 0o666, 0o700} {
			path := legacyLock(t, "build", mode)
			if _, err := tryLock(path, exclusiveLock); err == nil || errors.Is(err, ErrLocked) {
				t.Errorf("lock of %04o file = %v, want a rejection", mode, err)
			}
			mustMode(t, path, mode)
		}
	})
	t.Run("final symlink", func(t *testing.T) {
		parent := t.TempDir()
		target := filepath.Join(parent, "target")
		if err := os.WriteFile(target, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		path := LockPath(filepath.Join(parent, WindowsDir))
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		if _, err := tryLock(path, exclusiveLock); err == nil || errors.Is(err, ErrLocked) {
			t.Errorf("lock through a symlink = %v, want a rejection", err)
		}
	})
	t.Run("hard linked", func(t *testing.T) {
		for _, mode := range []os.FileMode{0o000, 0o600} {
			path := legacyLock(t, "build", mode)
			if err := os.Link(path, path+".other"); err != nil {
				t.Fatal(err)
			}
			if _, err := tryLock(path, exclusiveLock); err == nil || errors.Is(err, ErrLocked) {
				t.Errorf("lock of hard linked %04o file = %v, want a rejection", mode, err)
			}
			mustMode(t, path, mode)
		}
	})
	t.Run("not a regular file", func(t *testing.T) {
		parent := t.TempDir()
		path := LockPath(filepath.Join(parent, WindowsDir))
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := tryLock(path, exclusiveLock); err == nil || errors.Is(err, ErrLocked) {
			t.Errorf("lock of a directory = %v, want a rejection", err)
		}
	})
	t.Run("parent not private", func(t *testing.T) {
		if asRoot {
			t.Skip("root opens the mode 0000 file without the repair path")
		}
		path := legacyLock(t, "build", 0o000)
		parent := filepath.Dir(path)
		if err := os.Chmod(parent, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })
		if _, err := tryLock(path, exclusiveLock); err == nil || errors.Is(err, ErrLocked) {
			t.Errorf("repair in a 0755 parent = %v, want a rejection", err)
		}
		mustMode(t, path, 0o000)
	})
	t.Run("wrong owner", func(t *testing.T) {
		if !asRoot {
			t.Skip("changing the owner needs root")
		}
		path := legacyLock(t, "build", 0o000)
		if err := os.Chown(path, 65534, -1); err != nil {
			t.Skipf("chown: %v", err)
		}
		if _, err := tryLock(path, exclusiveLock); err == nil || errors.Is(err, ErrLocked) {
			t.Errorf("lock of a file owned by another user = %v, want a rejection", err)
		}
	})
}

func TestWaitLockCancelsWhileLegacyFileIsHeld(t *testing.T) {
	path := legacyLock(t, "publication", 0o600)
	holder, err := tryLock(path, exclusiveLock)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Release()
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := waitLock(ctx, path, sharedLock); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waitLock = %v, want context.DeadlineExceeded", err)
	}
}
