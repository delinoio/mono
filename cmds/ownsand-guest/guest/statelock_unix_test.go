// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package guest

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestStateLockReleasedWhileChildHoldsDescriptor(t *testing.T) {
	t.Parallel()
	cfg := Config{StateDir: t.TempDir()}
	first, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()

	// Keep a copy of the lock file descriptor in the child until the
	// replacement starts. This models the descriptor held between fork and exec.
	child := exec.CommandContext(t.Context(), "sh", "-ec", ": <&3; read -r line || :")
	child.ExtraFiles = []*os.File{first.lock.file}
	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = stdin.Close()
		if err := child.Wait(); err != nil {
			t.Errorf("child with inherited lock descriptor: %v", err)
		}
	}()

	requireStateDirBusy(t, cfg.StateDir)
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	replacement, err := New(cfg)
	if err != nil {
		t.Fatalf("first replacement attempt after Close: %v", err)
	}
	defer replacement.Close()
	requireStateDirBusy(t, cfg.StateDir)
}

func TestStateLockRestrictiveUmask(t *testing.T) {
	t.Parallel()
	const childEnv = "OWNSAND_STATE_LOCK_UMASK_TEST_DIR"
	// An inherited directory variable alone must not select the child path, so
	// only the explicit subprocess environment sets the child marker.
	const childMarkerEnv = "OWNSAND_STATE_LOCK_UMASK_TEST_CHILD"
	root := os.Getenv(childEnv)
	if os.Getenv(childMarkerEnv) != "1" {
		// Isolate the process-wide umask from the other tests.
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestStateLockRestrictiveUmask$", "-test.v")
		cmd.Env = append(os.Environ(), childEnv+"="+t.TempDir(), childMarkerEnv+"=1")
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("restrictive umask subprocess: %v\n%s", err, output)
		}
		t.Logf("%s", output)
		return
	}

	defer unix.Umask(unix.Umask(0o077))
	for _, mask := range []int{0o200, 0o400, 0o600} {
		t.Run(fmt.Sprintf("%03o", mask), func(t *testing.T) {
			dir, err := os.MkdirTemp(root, "state-")
			if err != nil {
				t.Fatal(err)
			}
			unix.Umask(mask)
			lock, err := lockStateDir(dir)
			unix.Umask(0o077)
			if err != nil {
				t.Fatal(err)
			}
			lock.release()

			path := filepath.Join(dir, stateLockName)
			before := requireStateLockMode(t, path, 0o600)
			srv, err := New(Config{StateDir: dir})
			if err != nil {
				t.Fatal(err)
			}
			defer srv.Close()
			after := requireStateLockMode(t, path, 0o600)
			if !os.SameFile(before, after) {
				t.Fatal("restart replaced the state lock file")
			}
			var info unix.Stat_t
			if err := unix.Stat(path, &info); err != nil {
				t.Fatal(err)
			}
			t.Logf("uid=%d mode=%04o dev=%d inode=%d before and after restart", os.Geteuid(), after.Mode().Perm(), info.Dev, info.Ino)
		})
	}
}

func TestStateLockRepairsLegacyMode(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root can open the legacy lock without repair")
	}
	for _, mode := range []os.FileMode{0o000, 0o200, 0o400, 0o644} {
		t.Run(fmt.Sprintf("%04o", mode), func(t *testing.T) {
			dir := privateStateLockTestDir(t)
			h := newHarness(t, func(cfg *Config) { cfg.StateDir = dir })
			target, req := startPartialWrite(t, h)
			cfg := h.srv.cfg
			path := filepath.Join(cfg.StateDir, stateLockName)
			record := h.srv.writes.recordPath(req.GetWriteId())
			beforeRecord, err := os.ReadFile(record)
			if err != nil {
				t.Fatal(err)
			}

			h.srv.Close()
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
			before := requireStateLockMode(t, path, mode)
			replacement, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer replacement.Close()
			want := mode
			if mode&0o600 != 0o600 {
				want = 0o600
			}
			after := requireStateLockMode(t, path, want)
			if !os.SameFile(before, after) {
				t.Fatal("restart replaced the legacy state lock file")
			}
			if got, err := os.ReadFile(record); err != nil || !bytes.Equal(got, beforeRecord) {
				t.Fatalf("restart changed the write recovery record: %v", err)
			}
			if !exists(t, tempPath(target, req.GetWriteId())) {
				t.Fatal("restart removed the staged write")
			}

			second, err := New(cfg)
			if err == nil {
				second.Close()
			}
			if !errors.Is(err, ErrStateDirInUse) {
				t.Fatalf("concurrent start = %v, want ErrStateDirInUse", err)
			}
		})
	}
}

func TestStateLockRejectsUnsafeLegacyEntries(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root can open a legacy lock without repair")
	}
	for _, tc := range []struct {
		name  string
		setup func(string, string) error
	}{
		{name: "non-private directory", setup: func(path, _ string) error {
			if err := os.Chmod(filepath.Dir(path), 0o750); err != nil {
				return err
			}
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				return err
			}
			return os.Chmod(path, 0o400)
		}},
		{name: "hard link", setup: func(path, target string) error { return os.Link(target, path) }},
		{name: "symbolic link", setup: func(path, target string) error { return os.Symlink(target, path) }},
		{name: "FIFO", setup: func(path, _ string) error { return unix.Mkfifo(path, 0) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := privateStateLockTestDir(t)
			path := filepath.Join(dir, stateLockName)
			target := filepath.Join(t.TempDir(), "target")
			if err := os.WriteFile(target, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(target, 0o400); err != nil {
				t.Fatal(err)
			}
			if err := tc.setup(path, target); err != nil {
				t.Fatal(err)
			}
			before, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			srv, err := New(Config{StateDir: dir})
			if err == nil {
				srv.Close()
				t.Fatal("started with an unsafe legacy entry")
			}
			if strings.Contains(err.Error(), dir) || strings.Contains(err.Error(), stateLockName) {
				t.Fatalf("startup error contains a lock path: %v", err)
			}
			after, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			if !os.SameFile(before, after) || before.Mode() != after.Mode() {
				t.Fatal("failed start changed the lock entry")
			}
			requireStateLockMode(t, target, 0o400)
		})
	}
}

func privateStateLockTestDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func requireStateLockMode(t *testing.T, path string, want os.FileMode) os.FileInfo {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != want {
		t.Fatalf("lock mode = %04o, want %04o", mode, want)
	}
	return info
}

// TestPrivateStateDirsUnderRestrictiveUmask starts the helper under umask 0200
// with a missing state root and with an existing private root, and checks the
// modes of everything the helper creates. The subprocess isolates the
// process-wide umask from the other tests.
func TestPrivateStateDirsUnderRestrictiveUmask(t *testing.T) {
	t.Parallel()
	const childEnv = "OWNSAND_PRIVATE_DIRS_UMASK_TEST_DIR"
	// An inherited directory variable alone must not select the child path, so
	// only the explicit subprocess environment sets the child marker.
	const childMarkerEnv = "OWNSAND_PRIVATE_DIRS_UMASK_TEST_CHILD"
	root := os.Getenv(childEnv)
	if os.Getenv(childMarkerEnv) != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestPrivateStateDirsUnderRestrictiveUmask$", "-test.v")
		cmd.Env = append(os.Environ(), childEnv+"="+t.TempDir(), childMarkerEnv+"=1")
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("restrictive umask subprocess: %v\n%s", err, output)
		}
		t.Logf("%s", output)
		return
	}

	defer unix.Umask(unix.Umask(0o200))
	requireDirMode := func(t *testing.T, path string, want os.FileMode) {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Fatalf("%s mode = %04o, want %04o", filepath.Base(path), got, want)
		}
	}
	check := func(t *testing.T, state string) {
		t.Helper()
		srv, err := New(Config{StateDir: state})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()
		requireDirMode(t, state, 0o700)
		requireDirMode(t, filepath.Join(state, "reads"), 0o700)
		requireStateLockMode(t, filepath.Join(state, stateLockName), 0o600)
		// A second helper on the same directory is still refused.
		requireStateDirBusy(t, state)
	}

	t.Run("fresh root", func(t *testing.T) {
		check(t, filepath.Join(root, "missing", "state"))
		requireDirMode(t, filepath.Join(root, "missing"), 0o700)
	})
	t.Run("existing private root", func(t *testing.T) {
		state := filepath.Join(root, "existing")
		if err := os.Mkdir(state, 0o700); err != nil {
			t.Fatal(err)
		}
		// Mkdir applied the umask, so make the pre-existing root private and writable.
		if err := os.Chmod(state, 0o700); err != nil {
			t.Fatal(err)
		}
		check(t, state)
	})
	t.Run("existing directory mode is unchanged", func(t *testing.T) {
		dir := filepath.Join(root, "loose")
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := mkdirPrivateAll(filepath.Join(dir, "child")); err != nil {
			t.Fatal(err)
		}
		requireDirMode(t, dir, 0o755)
		requireDirMode(t, filepath.Join(dir, "child"), 0o700)
	})
	t.Run("file in the way", func(t *testing.T) {
		file := filepath.Join(root, "file")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := mkdirPrivateAll(filepath.Join(file, "child")); err == nil {
			t.Fatal("mkdirPrivateAll under a regular file succeeded")
		}
		if err := mkdirPrivateAll(file); err == nil {
			t.Fatal("mkdirPrivateAll on a regular file succeeded")
		}
	})
}

// TestStateDirResolvedOnce starts the server with a state path whose `..`
// follows a symlink and whose leaf is missing. The operating system resolves
// the `..` through the link when it creates the directory, so the lock, the
// read snapshots and the write records must all use that same directory
// and never the lexically cleaned sibling.
func TestStateDirResolvedOnce(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}

	// Concatenate the path: filepath.Join would clean `link/..` away.
	srv, err := New(Config{StateDir: root + string(filepath.Separator) + "link" + string(filepath.Separator) + ".." + string(filepath.Separator) + "state"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer srv.Close()

	resolved := filepath.Join(root, "a", "state")
	for _, name := range []string{stateLockName, "reads"} {
		if _, err := os.Stat(filepath.Join(resolved, name)); err != nil {
			t.Errorf("%s is missing from the resolved state directory: %v", name, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(root, "state")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the lexically cleaned directory exists: %v", err)
	}
}

// TestStateDirMissingParentResolvedThroughSymlink starts the server with a
// state path whose `..` follows a symlink and whose parent and leaf are both
// missing. mkdirPrivateAll must create the missing parent where the operating
// system resolves the `..`, not at the lexically cleaned location, so the
// start succeeds, the lock sits in the resolved directory and no sibling
// appears next to the symlink.
func TestStateDirMissingParentResolvedThroughSymlink(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}

	// Concatenate the path: filepath.Join would clean `link/..` away.
	sep := string(filepath.Separator)
	srv, err := New(Config{StateDir: root + sep + "link" + sep + ".." + sep + "missing" + sep + "state"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer srv.Close()

	resolvedParent := filepath.Join(root, "a", "missing")
	resolved := filepath.Join(resolvedParent, "state")
	for _, name := range []string{stateLockName, "reads"} {
		if _, err := os.Stat(filepath.Join(resolved, name)); err != nil {
			t.Errorf("%s is missing from the resolved state directory: %v", name, err)
		}
	}
	for _, dir := range []string{resolvedParent, resolved} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o700 {
			t.Errorf("%s mode = %04o, want 0700", filepath.Base(dir), got)
		}
	}
	if _, err := os.Lstat(filepath.Join(root, "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the lexically cleaned sibling exists: %v", err)
	}
}

// TestTextualParentDir pins the parent derivation that mkdirPrivateAll uses:
// it cuts the last element and never cleans the rest of the path.
func TestTextualParentDir(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ dir, want string }{
		{"/a/b/c", "/a/b"},
		{"/a/link/../missing", "/a/link/.."},
		{"/a/link/..", "/a/link"},
		{"/a/missing/", "/a"},
		{"/a//b", "/a"},
		{"/a", "/"},
		{"/", "/"},
		{"a", "."},
		{"a/b", "a"},
		{"", "."},
	} {
		if got := textualParentDir(tc.dir); got != tc.want {
			t.Errorf("textualParentDir(%q) = %q, want %q", tc.dir, got, tc.want)
		}
	}
}
