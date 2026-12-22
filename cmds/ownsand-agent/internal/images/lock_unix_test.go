// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package images

import (
	"bytes"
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
	lockUmaskHelperStall = "OWNSAND_IMAGES_LOCK_UMASK_HELPER_STALL"
)

// Stall points of the helper, for the controls of the parent's time bounds.
const (
	stallBeforeReady = "ready"
	stallBeforeExit  = "exit"
)

// lockHelperBounds limits how long the parent waits for the helper.
type lockHelperBounds struct {
	ready time.Duration // start to the readiness line
	exit  time.Duration // closed standard input to process exit
	reap  time.Duration // kill to the end of cmd.Wait
}

var defaultLockHelperBounds = lockHelperBounds{
	ready: 30 * time.Second,
	exit:  30 * time.Second,
	reap:  5 * time.Second,
}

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
// standard input reaches end of file. A stall point makes it hang instead,
// either before the report or after the release of the lock.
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
	stall := os.Getenv(lockUmaskHelperStall)
	if stall == stallBeforeReady {
		time.Sleep(time.Hour) // The parent kills this process.
	}
	fmt.Println("locked")
	_, _ = io.Copy(io.Discard, os.Stdin)
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	if stall == stallBeforeExit {
		time.Sleep(time.Hour) // The parent kills this process.
	}
}

type lockHelper struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	kind   string
	mask   int
	bounds lockHelperBounds

	exited  chan struct{} // closed after cmd.Wait returns
	waitErr error         // valid after exited is closed
	stopErr error         // set if finish had to kill the helper
}

// readyWriter closes ready when the helper prints its readiness line and
// discards all other output.
type readyWriter struct {
	ready chan struct{}
	line  []byte
	seen  bool
}

func (w *readyWriter) Write(p []byte) (int, error) {
	n := len(p)
	for !w.seen {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			w.line = append(w.line, p...)
			break
		}
		if string(append(w.line, p[:i]...)) == "locked" {
			w.seen = true
			close(w.ready)
		}
		w.line, p = w.line[:0], p[i+1:]
	}
	return n, nil
}

// launchLockHelper starts the helper and waits, within bounds.ready, until it
// holds the lock. On failure after the start, the returned helper is not nil
// and its process is already killed and reaped.
func launchLockHelper(dir, kind string, mask int, stall string, bounds lockHelperBounds) (*lockHelper, error) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockUmaskHelper$", "-test.v")
	cmd.Env = append(os.Environ(),
		lockUmaskHelperDir+"="+dir,
		lockUmaskHelperKind+"="+kind,
		lockUmaskHelperStall+"="+stall,
		fmt.Sprintf("%s=%04o", lockUmaskHelperUmask, mask))
	stdout := &readyWriter{ready: make(chan struct{})}
	cmd.Stdout = stdout
	cmd.Stderr = os.Stderr
	// Bound the output copy if something else keeps the pipe open.
	cmd.WaitDelay = bounds.reap
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	h := &lockHelper{cmd: cmd, stdin: stdin, kind: kind, mask: mask, bounds: bounds, exited: make(chan struct{})}
	go func() {
		h.waitErr = cmd.Wait()
		close(h.exited)
	}()

	timer := time.NewTimer(bounds.ready)
	defer timer.Stop()
	select {
	case <-stdout.ready:
		return h, nil
	case <-h.exited:
		// Wait copies all output first, so a helper that reported and then
		// exited has closed ready by now.
		select {
		case <-stdout.ready:
			return h, nil
		default:
		}
		return h, h.errorf("exited without taking the lock: %v", h.waitErr)
	case <-timer.C:
		return h, errors.Join(h.errorf("did not report the lock within %v", bounds.ready), h.kill())
	}
}

func startLockHelper(t *testing.T, dir, kind string, mask int) *lockHelper {
	t.Helper()
	h, err := launchLockHelper(dir, kind, mask, "", defaultLockHelperBounds)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := h.finish(); err != nil {
			t.Error(err)
		}
	})
	return h
}

func (h *lockHelper) errorf(format string, args ...any) error {
	return fmt.Errorf("%s lock helper under umask %04o "+format, append([]any{h.kind, h.mask}, args...)...)
}

// kill terminates the helper and waits, within bounds.reap, until it is reaped.
func (h *lockHelper) kill() error {
	if err := h.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return h.errorf("could not be killed: %w", err)
	}
	timer := time.NewTimer(h.bounds.reap)
	defer timer.Stop()
	select {
	case <-h.exited:
		return nil
	case <-timer.C:
		return h.errorf("was not reaped within %v of the kill", h.bounds.reap)
	}
}

// finish closes standard input and waits, within bounds.exit, for the helper to
// release the lock and exit. It is safe to call more than once.
func (h *lockHelper) finish() error {
	_ = h.stdin.Close()
	timer := time.NewTimer(h.bounds.exit)
	defer timer.Stop()
	if h.stopErr == nil {
		select {
		case <-h.exited:
		case <-timer.C:
			h.stopErr = errors.Join(h.errorf("did not exit within %v of closed standard input", h.bounds.exit), h.kill())
		}
	}
	if h.stopErr != nil {
		return h.stopErr
	}
	if h.waitErr != nil {
		return h.errorf("failed: %w", h.waitErr)
	}
	return nil
}

// TestLockHelperStallsAreBounded stalls the helper at each point where the
// parent waits for it. The normal helper in the other tests is the control.
func TestLockHelperStallsAreBounded(t *testing.T) {
	const short = 200 * time.Millisecond
	for _, k := range lockKinds {
		for _, c := range []struct {
			stall  string
			bounds lockHelperBounds
			want   string
		}{
			{stallBeforeReady, lockHelperBounds{ready: short, exit: short, reap: 5 * time.Second}, "did not report the lock"},
			{stallBeforeExit, lockHelperBounds{ready: 30 * time.Second, exit: short, reap: 5 * time.Second}, "did not exit"},
		} {
			t.Run(c.stall+"/"+k.name, func(t *testing.T) {
				dir := filepath.Join(t.TempDir(), WindowsDir)
				h, err := launchLockHelper(dir, k.name, 0o600, c.stall, c.bounds)
				if c.stall == stallBeforeExit {
					if err != nil {
						t.Fatal(err)
					}
					err = h.finish()
				}
				if h == nil {
					t.Fatalf("start: %v", err)
				}
				wantPrefix := k.name + " lock helper under umask 0600 " + c.want
				if err == nil || !strings.HasPrefix(err.Error(), wantPrefix) || strings.Contains(err.Error(), "reaped") {
					t.Fatalf("error = %v, want only %q", err, wantPrefix)
				}
				select {
				case <-h.exited:
				default:
					t.Fatal("helper is not reaped")
				}
				if h.cmd.ProcessState == nil {
					t.Fatal("helper has no process state")
				}
			})
		}
	}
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
