// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package store

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

const enrollmentLockUmaskTestDir = "OWNSAND_ENROLLMENT_LOCK_UMASK_TEST_DIR"

func TestEnrollmentLockRestrictiveUmask(t *testing.T) {
	layouts := []string{"absent/parent", "empty", "legacy"}
	if dir := os.Getenv(enrollmentLockUmaskTestDir); dir != "" {
		// Change the process-wide umask only in this dedicated subprocess.
		defer unix.Umask(unix.Umask(0o600))
		for _, layout := range layouts {
			t.Run(layout, func(t *testing.T) {
				checkStateLayoutUnderUmask(t, filepath.Join(dir, layout, "state"), layout == "legacy")
			})
		}
		return
	}
	t.Parallel()
	dir := t.TempDir()
	for _, layout := range []string{"empty", "legacy"} {
		if err := os.MkdirAll(filepath.Join(dir, layout, "state"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	legacy := filepath.Join(dir, "legacy", "state", SandboxesDir)
	if err := os.Mkdir(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "legacy.json"), []byte("{\"legacy\":true}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	legacyRoot := filepath.Dir(legacy)
	t.Cleanup(func() {
		// Make the fixture removable even if setup fails before repair.
		if err := os.Chmod(legacyRoot, 0o700); err != nil {
			t.Error(err)
		}
		if err := os.Chmod(legacy, 0o700); err != nil {
			t.Error(err)
		}
	})
	if err := os.Chmod(legacy, 0o100); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(legacyRoot, 0o100); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestEnrollmentLockRestrictiveUmask$")
	cmd.Env = append(os.Environ(), enrollmentLockUmaskTestDir+"="+dir)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("restrictive umask subprocess: %v\n%s", err, output)
	}
	for _, layout := range layouts {
		s := openStore(t, filepath.Join(dir, layout, "state"))
		requireStatePathMode(t, s.Path(EnrollmentLockFile), 0o600)
		lockEnrollment(t, s)()
	}
}

func checkStateLayoutUnderUmask(t *testing.T, root string, legacy bool) {
	t.Helper()
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	requireStatePathMode(t, root, 0o700)
	for _, name := range stateSubdirs {
		path := s.Path(name)
		requireStatePathMode(t, path, 0o700)
		if _, err := os.ReadDir(path); err != nil {
			t.Fatal(err)
		}
	}
	const sandboxID = "00000000-0000-7000-8000-000000000001"
	if err := s.SaveSandbox(sandboxID, map[string]bool{"saved": true}); err != nil {
		t.Fatal(err)
	}
	requireStatePathMode(t, s.Path(SandboxesDir, sandboxID+".json"), 0o600)
	s, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	var records []string
	if err := s.LoadSandboxes(func(data []byte) error {
		records = append(records, string(data))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	want := []string{"{\n  \"saved\": true\n}\n"}
	if legacy {
		want = append(want, "{\"legacy\":true}\n")
		requireStatePathMode(t, s.Path(SandboxesDir, "legacy.json"), 0o600)
	}
	if !slices.Equal(records, want) {
		t.Fatalf("sandbox records = %q, want %q", records, want)
	}
	lockEnrollment(t, s)()
	requireStatePathMode(t, s.Path(EnrollmentLockFile), 0o600)
}

func requireStatePathMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != want {
		t.Fatalf("%s mode = %04o, want %04o", path, info.Mode().Perm(), want)
	}
}

func TestStateLayoutRejectsWrongDirectoryTypes(t *testing.T) {
	t.Parallel()
	for _, relative := range []string{"state", filepath.Join("state", SandboxesDir)} {
		t.Run(relative, func(t *testing.T) {
			// The error names the physical path, so resolve the temporary directory
			// first (macOS resolves /var to /private/var).
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, relative)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			target := t.TempDir()
			if err := os.Chmod(target, 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
			requireStateLayoutError(t, dir, path)
			requireStatePathMode(t, target, 0o750)

			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			data := []byte("keep existing contents")
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			requireStateLayoutError(t, dir, path)
			requireStatePathMode(t, path, 0o600)
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("existing file = %q, %v", got, err)
			}
		})
	}
}

func TestOpenForReadDefersStatePathErrors(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("absent-target", filepath.Join(root, "dangling")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path    string
		readErr error
		openErr error
	}{
		{"file/../state", unix.ENOTDIR, unix.ENOTDIR},
		{"missing/../state", ErrNotFound, os.ErrNotExist},
		{"dangling/state", ErrNotFound, os.ErrNotExist},
	} {
		t.Run(tc.path, func(t *testing.T) {
			configured := root + "/" + tc.path
			s, err := OpenForRead(configured)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.LoadIdentity(); !errors.Is(err, tc.readErr) {
				t.Fatalf("LoadIdentity error = %v, want %v", err, tc.readErr)
			}
			if _, err := Open(configured); !errors.Is(err, tc.openErr) {
				t.Fatalf("Open error = %v, want %v", err, tc.openErr)
			}
		})
	}
	if _, err := os.Lstat(filepath.Join(root, "state")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lexical state: %v, want missing path", err)
	}
}

func requireStateLayoutError(t *testing.T, dir, path string) {
	t.Helper()
	s, err := Open(filepath.Join(dir, "state"))
	if s != nil || err == nil || !strings.Contains(err.Error(), "restrict state directory "+path) {
		t.Fatalf("Open() = %v, %v, want restriction error for %s", s, err, path)
	}
}

func TestEnrollmentLockRepairsLegacyMode(t *testing.T) {
	t.Parallel()
	for _, mode := range []os.FileMode{0o000, 0o200, 0o400} {
		t.Run(fmt.Sprintf("%04o", mode), func(t *testing.T) {
			s, err := Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			path := s.Path(EnrollmentLockFile)
			unlock := lockEnrollment(t, s)
			defer unlock()
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
			before, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			// Repair must preserve the lock held on this inode.
			requireBusy(t, openStore(t, s.Dir()))
			after, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if after.Mode().Perm() != 0o600 || !os.SameFile(before, after) {
				t.Fatalf("repair mode = %04o, same inode = %t", after.Mode().Perm(), os.SameFile(before, after))
			}
			unlock()
			lockEnrollment(t, s)()
		})
	}
}

func TestEnrollmentLockRejectsUnexpectedEntries(t *testing.T) {
	t.Parallel()
	for name, create := range map[string]func(path, target string) error{
		"symlink":    os.Symlink,
		"hardlink":   os.Link,
		"fifo":       func(_, target string) error { return unix.Mkfifo(target, 0o600) },
		"directory":  func(_, target string) error { return os.Mkdir(target, 0o700) },
		"other-mode": func(_, target string) error { return os.WriteFile(target, nil, 0o644) },
	} {
		t.Run(name, func(t *testing.T) {
			s, err := Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(t.TempDir(), "target")
			if err := os.WriteFile(target, nil, 0o400); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(target, 0o400); err != nil {
				t.Fatal(err)
			}
			path := s.Path(EnrollmentLockFile)
			if err := create(target, path); err != nil {
				t.Fatal(err)
			}
			if name == "other-mode" {
				// Keep the fixture wider than 0600 under the caller's umask.
				if err := os.Chmod(path, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			before, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			unlock, err := s.LockEnrollment(t.Context())
			if err == nil {
				unlock()
				t.Fatal("acquired lock on unexpected entry")
			}
			// The rejected entry itself must keep its type, identity and permission bits.
			after, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			if after.Mode() != before.Mode() || !os.SameFile(before, after) {
				t.Fatalf("rejected entry changed: mode %v -> %v, same file = %t", before.Mode(), after.Mode(), os.SameFile(before, after))
			}
			info, err := os.Stat(target)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0o400 {
				t.Fatalf("target mode = %04o, want 0400", info.Mode().Perm())
			}
		})
	}
}
