// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package fsutil

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// setUmask sets the process umask for the test and restores it on cleanup.
// Callers must run serially because the umask applies to the whole process.
func setUmask(t *testing.T, mask int) {
	t.Helper()
	old := syscall.Umask(mask)
	t.Cleanup(func() { syscall.Umask(old) })
}

func requireMode(t *testing.T, path string, want fs.FileMode) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s: mode %o, want %o", path, got, want)
	}
}

// buildModeTree creates a source tree with read-only and group-writable
// directories and files, whose modes the process umask would clear. The
// modes are set with Chmod, which the umask does not filter. The cleanup
// makes the tree writable again so that t.TempDir can remove it.
func buildModeTree(t *testing.T) string {
	t.Helper()
	src := filepath.Join(t.TempDir(), "src")
	for _, d := range []string{"ro/deep", "rw"} {
		if err := os.MkdirAll(filepath.Join(src, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]fs.FileMode{
		"top":            0o660,
		"ro/f":           0o770,
		"ro/deep/g":      0o444,
		"ro/deep/shared": 0o664,
		"rw/private":     0o600,
	}
	for name, mode := range files {
		path := filepath.Join(src, name)
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../top", filepath.Join(src, "ro", "link")); err != nil {
		t.Fatal(err)
	}
	dirs := map[string]fs.FileMode{
		"rw":      0o775,
		"ro/deep": 0o555,
		"ro":      0o555,
		".":       0o775,
	}
	for name, mode := range dirs {
		if err := os.Chmod(filepath.Join(src, name), mode); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { makeDirsWritable(src) })
	return src
}

func requireModeTree(t *testing.T, dst string, rootMode fs.FileMode) {
	t.Helper()
	for name, mode := range map[string]fs.FileMode{
		".":              rootMode,
		"rw":             0o775,
		"ro":             0o555,
		"ro/deep":        0o555,
		"top":            0o660,
		"ro/f":           0o770,
		"ro/deep/g":      0o444,
		"ro/deep/shared": 0o664,
		"rw/private":     0o600,
	} {
		requireMode(t, filepath.Join(dst, name), mode)
	}
}

func TestCopyTreePreservesModesUnderUmask(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process umask.
	for _, mask := range []int{0o022, 0o077, 0o277, 0o177} {
		t.Run(fmt.Sprintf("umask%04o", mask), func(t *testing.T) {
			src := buildModeTree(t)
			base := t.TempDir()
			if err := os.Chmod(base, 0o711); err != nil {
				t.Fatal(err)
			}
			for _, test := range []struct {
				name string
				dir  string
			}{
				{name: "existing-parent", dir: base},
				{name: "missing-parents", dir: filepath.Join(base, "parent", "nested")},
			} {
				t.Run(test.name, func(t *testing.T) {
					dst := filepath.Join(test.dir, "dst")
					t.Cleanup(func() { makeDirsWritable(dst) })
					setUmask(t, mask)
					if err := CopyTreeContext(context.Background(), src, dst); err != nil {
						t.Fatalf("CopyTreeContext: %v", err)
					}
					requireModeTree(t, dst, 0o775)
					requireMode(t, base, 0o711)
					if test.dir != base {
						parentMode := 0o775&^fs.FileMode(mask) | 0o700
						requireMode(t, filepath.Dir(test.dir), parentMode)
						requireMode(t, test.dir, parentMode)
					}
					for _, name := range []string{"top", "ro/deep/g"} {
						if b, err := os.ReadFile(filepath.Join(dst, name)); err != nil || string(b) != name {
							t.Fatalf("content of %s = %q, %v", name, b, err)
						}
					}
					link, err := os.Readlink(filepath.Join(dst, "ro", "link"))
					if err != nil || link != "../top" {
						t.Fatalf("symbolic link = %q, %v", link, err)
					}
				})
			}
		})
	}
}

// TestReadTarPreservesModesUnderUmask runs the tar round trip once per umask in
// a subprocess, which isolates the process-wide umask from the other tests.
// Only the explicit child marker selects the subprocess branch. The mask
// variable alone does not, so an inherited mask cannot turn the ordinary entry
// into one child run without the five-mask matrix.
func TestReadTarPreservesModesUnderUmask(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process umask.
	const (
		maskEnv   = "FSUTIL_TEST_TAR_UMASK"
		markerEnv = "FSUTIL_TEST_TAR_UMASK_CHILD"
	)
	if os.Getenv(markerEnv) != "1" {
		for _, mask := range []string{"0022", "0077", "0200", "0277", "0177"} {
			t.Run("umask"+mask, func(t *testing.T) {
				cmd := exec.Command(os.Args[0], "-test.run=^TestReadTarPreservesModesUnderUmask$")
				// Drop any inherited child variables so that only the values
				// set below reach the child, then set the marker and the mask.
				cmd.Env = append(envWithout(os.Environ(), maskEnv, markerEnv), markerEnv+"=1", maskEnv+"="+mask)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("tar round trip: %v\n%s", err, out)
				}
			})
		}
		return
	}
	value := os.Getenv(maskEnv)
	if value == "" {
		t.Fatalf("%s is set without %s", markerEnv, maskEnv)
	}
	mask, err := strconv.ParseUint(value, 8, 32)
	if err != nil {
		t.Fatal(err)
	}
	src := buildModeTree(t)
	var archive bytes.Buffer
	if err := WriteTarContext(context.Background(), &archive, src); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := os.Chmod(dst, 0o711); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { makeDirsWritable(dst) })
	setUmask(t, int(mask))
	if err := ReadTarContext(context.Background(), &archive, dst); err != nil {
		t.Fatal(err)
	}
	requireModeTree(t, dst, 0o711)
	for name, want := range map[string]string{"ro/deep/shared": "ro/deep/shared", "ro/link": "top"} {
		if b, err := os.ReadFile(filepath.Join(dst, name)); err != nil || string(b) != want {
			t.Errorf("read %s: %q, %v; want %q", name, b, err, want)
		}
	}
}

// envWithout returns env without the entries for the named variables.
func envWithout(env []string, names ...string) []string {
	kept := make([]string, 0, len(env))
	for _, entry := range env {
		drop := false
		for _, name := range names {
			if strings.HasPrefix(entry, name+"=") {
				drop = true
				break
			}
		}
		if !drop {
			kept = append(kept, entry)
		}
	}
	return kept
}

func TestReadTarAppliesExplicitDirectoryModesAfterExtraction(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process umask.
	dst := t.TempDir()
	t.Cleanup(func() { makeDirsWritable(dst) })
	archive := buildTar(t, []tarEntry{
		{hdr: tar.Header{Name: "parent", Typeflag: tar.TypeDir, Mode: 0}},
		{hdr: tar.Header{Name: "parent/deep", Typeflag: tar.TypeDir, Mode: 0o550}},
		{hdr: tar.Header{Name: "parent/implicit/file", Typeflag: tar.TypeReg, Mode: 0o600}, data: "contents"},
		{hdr: tar.Header{Name: "parent/", Typeflag: tar.TypeDir, Mode: 0o400}},
		{hdr: tar.Header{Name: "implicit-parent/nested/", Typeflag: tar.TypeDir, Mode: 0o755}},
	})
	setUmask(t, 0o222)
	if err := ReadTarContext(context.Background(), archive, dst); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(dst, "parent")
	requireMode(t, parent, 0o400)
	// Reopen the parent to check what extraction wrote below it.
	if err := os.Chmod(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	requireMode(t, filepath.Join(parent, "deep"), 0o550)
	requireMode(t, filepath.Join(parent, "implicit"), 0o700)
	requireMode(t, filepath.Join(dst, "implicit-parent"), 0o700)
	requireMode(t, filepath.Join(dst, "implicit-parent", "nested"), 0o755)
	if got, err := os.ReadFile(filepath.Join(parent, "implicit", "file")); err != nil || string(got) != "contents" {
		t.Fatalf("extracted file = %q, %v", got, err)
	}
}

func TestReadTarAppliesModesDeepestFirstThroughRootAlias(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	dst := t.TempDir()
	t.Cleanup(func() { makeDirsWritable(dst) })
	archive := buildTar(t, []tarEntry{
		{hdr: tar.Header{Name: "one/two/parent/", Typeflag: tar.TypeDir, Mode: 0o400}},
		{hdr: tar.Header{Name: "alias", Typeflag: tar.TypeSymlink, Linkname: "one/two/parent"}},
		{hdr: tar.Header{Name: "alias/child/", Typeflag: tar.TypeDir, Mode: 0o550}},
	})
	if err := ReadTarContext(context.Background(), archive, dst); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(dst, "one", "two", "parent")
	requireMode(t, parent, 0o400)
	if err := os.Chmod(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	requireMode(t, filepath.Join(parent, "child"), 0o550)
}

func TestReadTarAppliesModesDeepestFirstThroughNestedAlias(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	dst := t.TempDir()
	t.Cleanup(func() { makeDirsWritable(dst) })
	archive := buildTar(t, []tarEntry{
		{hdr: tar.Header{Name: "restricted/", Typeflag: tar.TypeDir, Mode: 0o400}},
		{hdr: tar.Header{Name: "real/deep/", Typeflag: tar.TypeDir, Mode: 0o700}},
		{hdr: tar.Header{Name: "restricted/alias", Typeflag: tar.TypeSymlink, Linkname: "../real/deep"}},
		{hdr: tar.Header{Name: "restricted/alias/child/", Typeflag: tar.TypeDir, Mode: 0o550}},
	})
	if err := ReadTarContext(context.Background(), archive, dst); err != nil {
		t.Fatal(err)
	}
	requireMode(t, filepath.Join(dst, "restricted"), 0o400)
	requireMode(t, filepath.Join(dst, "real", "deep", "child"), 0o550)
}

func TestReadTarUsesLastModeForEquivalentDirectoryNames(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		first string
		last  string
		path  string
		from  int64
		want  int64
	}{
		{name: "leading dot", first: "data/", last: "./data/", path: "data", from: 0o755, want: 0o700},
		{name: "reverse order", first: "./data/", last: "data/", path: "data", from: 0o700, want: 0o755},
		{name: "repeated separator", first: "parent/child/", last: "parent//./child/", path: "parent/child", from: 0o755, want: 0o700},
		{name: "restrictive first", first: "./data/", last: "data/", path: "data", from: 0, want: 0o700},
		{name: "extraction root", first: ".", last: "././", path: ".", from: 0o755, want: 0o700},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Use fresh roots to exercise the old map iteration order.
			for range 32 {
				dst := t.TempDir()
				t.Cleanup(func() { makeDirsWritable(dst) })
				archive := buildTar(t, []tarEntry{
					{hdr: tar.Header{Name: tc.first, Typeflag: tar.TypeDir, Mode: tc.from}},
					{hdr: tar.Header{Name: tc.last, Typeflag: tar.TypeDir, Mode: tc.want}},
				})
				if err := ReadTarContext(context.Background(), archive, dst); err != nil {
					t.Fatal(err)
				}
				requireMode(t, filepath.Join(dst, tc.path), fs.FileMode(tc.want))
			}
		})
	}
}

func TestReadTarUsesLastModeForResolvedDirectoryPaths(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	const direct = "real/deep/target/"
	for _, tc := range []struct {
		name  string
		first string
		last  string
		alias string
	}{
		{name: "alias first", first: "shortcut/target/", last: direct, alias: "shortcut/target"},
		{name: "alias last", first: direct, last: "shortcut/target/", alias: "shortcut/target"},
		{name: "parent component", first: "shortcut/../deep/target/", last: direct, alias: "shortcut/../deep/target"},
		{name: "single header", last: direct, alias: "shortcut/target"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dst := t.TempDir()
			t.Cleanup(func() { makeDirsWritable(dst) })
			entries := []tarEntry{
				{hdr: tar.Header{Name: "real/deep/", Typeflag: tar.TypeDir, Mode: 0o400}},
				{hdr: tar.Header{Name: "shortcut", Typeflag: tar.TypeSymlink, Linkname: "real/deep"}},
			}
			if tc.first != "" {
				entries = append(entries, tarEntry{hdr: tar.Header{Name: tc.first, Typeflag: tar.TypeDir, Mode: 0}})
			}
			entries = append(entries, tarEntry{hdr: tar.Header{Name: tc.last, Typeflag: tar.TypeDir, Mode: 0o711}})
			if err := ReadTarContext(context.Background(), buildTar(t, entries), dst); err != nil {
				t.Fatal(err)
			}
			parent := filepath.Join(dst, "real", "deep")
			requireMode(t, parent, 0o400)
			if err := os.Chmod(parent, 0o700); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(parent, "target")
			requireMode(t, target, 0o711)
			info, err := os.Stat(target)
			if err != nil {
				t.Fatal(err)
			}
			alias, err := os.Stat(dst + string(filepath.Separator) + tc.alias)
			if err != nil {
				t.Fatal(err)
			}
			if !os.SameFile(info, alias) {
				t.Fatal("direct and alias paths resolved to different directories")
			}
		})
	}
}

func TestReadTarKeepsParentComponentsInDirectoryModePaths(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	dst := t.TempDir()
	archive := buildTar(t, []tarEntry{
		{hdr: tar.Header{Name: "real/deep/", Typeflag: tar.TypeDir, Mode: 0o700}},
		{hdr: tar.Header{Name: "alias", Typeflag: tar.TypeSymlink, Linkname: "real/deep"}},
		{hdr: tar.Header{Name: "alias/../child/", Typeflag: tar.TypeDir, Mode: 0o755}},
		{hdr: tar.Header{Name: "alias//./../child/", Typeflag: tar.TypeDir, Mode: 0o711}},
		{hdr: tar.Header{Name: "child/", Typeflag: tar.TypeDir, Mode: 0o700}},
	})
	if err := ReadTarContext(context.Background(), archive, dst); err != nil {
		t.Fatal(err)
	}
	requireMode(t, filepath.Join(dst, "real", "child"), 0o711)
	requireMode(t, filepath.Join(dst, "child"), 0o700)
}

func TestReadTarCreatesRegularFileParentThroughConfinedDirectoryLink(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	dst := t.TempDir()
	archive := buildTar(t, []tarEntry{
		{hdr: tar.Header{Name: "real/deep/", Typeflag: tar.TypeDir, Mode: 0o700}},
		{hdr: tar.Header{Name: "alias", Typeflag: tar.TypeSymlink, Linkname: "real/deep"}},
		{hdr: tar.Header{Name: "alias/../child/file", Typeflag: tar.TypeReg, Mode: 0o640}, data: "contents"},
	})
	if err := ReadTarContext(context.Background(), archive, dst); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dst, "real", "child", "file")); err != nil || string(got) != "contents" {
		t.Fatalf("extracted file = %q, %v", got, err)
	}
	requireMode(t, filepath.Join(dst, "real", "child"), 0o700)
	if _, err := os.Lstat(filepath.Join(dst, "child")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("lexically cleaned parent exists: %v", err)
	}
}

func TestReadTarPopulatesThroughConfinedDirectoryLinkUnderUmask(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process umask.
	requireSymlinks(t)
	dst := t.TempDir()
	archive := buildTar(t, []tarEntry{
		{hdr: tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "missing/target"}},
		{hdr: tar.Header{Name: "link/child/file", Typeflag: tar.TypeReg, Mode: 0o640}, data: "contents"},
	})
	setUmask(t, 0o277)
	if err := ReadTarContext(context.Background(), archive, dst); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"missing", "missing/target", "missing/target/child"} {
		requireMode(t, filepath.Join(dst, name), 0o700)
	}
	if got, err := os.ReadFile(filepath.Join(dst, "missing", "target", "child", "file")); err != nil || string(got) != "contents" {
		t.Fatalf("extracted file = %q, %v", got, err)
	}
}

// A file or link directly below a dangling in-root directory link creates the
// missing link target, like a deeper path does, with owner-only access until a
// later directory header for the target sets its mode.
func TestReadTarPopulatesDirectLinkParentForFileAndSymlink(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process umask.
	requireSymlinks(t)
	for _, tc := range []struct {
		name  string
		entry tarEntry
	}{
		{"file", tarEntry{hdr: tar.Header{Name: "alias/file", Typeflag: tar.TypeReg, Mode: 0o640}, data: "contents"}},
		{"symlink", tarEntry{hdr: tar.Header{Name: "alias/l", Typeflag: tar.TypeSymlink, Linkname: "file"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dst := t.TempDir()
			archive := buildTar(t, []tarEntry{
				{hdr: tar.Header{Name: "alias", Typeflag: tar.TypeSymlink, Linkname: "missing/target"}},
				tc.entry,
			})
			setUmask(t, 0o277)
			if err := ReadTarContext(context.Background(), archive, dst); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"missing", "missing/target"} {
				requireMode(t, filepath.Join(dst, name), 0o700)
			}
			if tc.name == "file" {
				if got, err := os.ReadFile(filepath.Join(dst, "missing", "target", "file")); err != nil || string(got) != "contents" {
					t.Fatalf("extracted file = %q, %v", got, err)
				}
			} else if got, err := os.Readlink(filepath.Join(dst, "missing", "target", "l")); err != nil || got != "file" {
				t.Fatalf("Readlink = %q, %v", got, err)
			}
		})
	}
}

func TestReadTarAppliesLaterTargetDirectoryModeAfterDirectLinkParent(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	dst := t.TempDir()
	t.Cleanup(func() { makeDirsWritable(dst) })
	archive := buildTar(t, []tarEntry{
		{hdr: tar.Header{Name: "alias", Typeflag: tar.TypeSymlink, Linkname: "missing/target"}},
		{hdr: tar.Header{Name: "alias/file", Typeflag: tar.TypeReg, Mode: 0o640}, data: "contents"},
		{hdr: tar.Header{Name: "missing/target/", Typeflag: tar.TypeDir, Mode: 0o750}},
	})
	if err := ReadTarContext(context.Background(), archive, dst); err != nil {
		t.Fatal(err)
	}
	requireMode(t, filepath.Join(dst, "missing", "target"), 0o750)
	if got, err := os.ReadFile(filepath.Join(dst, "missing", "target", "file")); err != nil || string(got) != "contents" {
		t.Fatalf("extracted file = %q, %v", got, err)
	}
}

// A directory header for a dangling link stays an error: only a parent of a
// file or link entry populates the link target.
func TestReadTarRejectsDirectoryHeaderAtDanglingDirectoryLink(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	dst := t.TempDir()
	archive := buildTar(t, []tarEntry{
		{hdr: tar.Header{Name: "alias", Typeflag: tar.TypeSymlink, Linkname: "missing/target"}},
		{hdr: tar.Header{Name: "alias/", Typeflag: tar.TypeDir, Mode: 0o755}},
	})
	if err := ReadTarContext(context.Background(), archive, dst); err == nil {
		t.Fatal("ReadTarContext accepted a directory header at a dangling link")
	}
}

func TestCopyTreeCopiesReadOnlySourceRoot(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process umask.
	setUmask(t, 0o022)
	src := filepath.Join(t.TempDir(), "src")
	if err := os.Mkdir(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "f"), []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(src, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(src, 0o755) })
	dst := filepath.Join(t.TempDir(), "dst")
	t.Cleanup(func() { os.Chmod(dst, 0o755) })
	if err := CopyTreeContext(context.Background(), src, dst); err != nil {
		t.Fatalf("CopyTreeContext: %v", err)
	}
	requireMode(t, dst, 0o500)
	requireMode(t, filepath.Join(dst, "f"), 0o640)
}

func TestCopyFilePreservesModeUnderUmask(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process umask.
	setUmask(t, 0o077)
	src := filepath.Join(t.TempDir(), "src")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "dst")
	if err := copyFile(context.Background(), src, dst, 0o664, nil); err != nil {
		t.Fatal(err)
	}
	requireMode(t, dst, 0o664)
}

// A failed copy still reports its error, and it leaves the directories that
// it created writable, so removing the partial copy does not fail.
func TestCopyTreeErrorIsReportedAndLeavesPartialCopyRemovable(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process umask.
	setUmask(t, 0o022)
	src := buildModeTree(t)
	dst := filepath.Join(t.TempDir(), "dst")
	t.Cleanup(func() { makeDirsWritable(dst) })
	// A file at the place of a copied file makes the exclusive create fail
	// after the read-only directory ro was created.
	if err := os.MkdirAll(filepath.Join(dst, "ro"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "ro", "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := CopyTreeContext(context.Background(), src, dst)
	if !errors.Is(err, fs.ErrExist) {
		t.Fatalf("CopyTreeContext error = %v, want an already-exists error", err)
	}
	if err := os.RemoveAll(dst); err != nil {
		t.Fatalf("os.RemoveAll of the partial copy: %v", err)
	}
}

func TestCopyTreeContextCanceledLeavesPartialCopyRemovable(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process umask.
	for _, mask := range []int{0o022, 0o277, 0o177} {
		t.Run(fmt.Sprintf("umask%04o", mask), func(t *testing.T) {
			src := buildModeTree(t)
			parent := filepath.Join(t.TempDir(), "parent")
			dst := filepath.Join(parent, "dst")
			t.Cleanup(func() { makeDirsWritable(parent) })
			setUmask(t, mask)
			// The context ends at the fourth entry, after ro and ro/deep were created.
			ctx := &errAfterContext{Context: context.Background(), left: 3}
			if err := CopyTreeContext(ctx, src, dst); !errors.Is(err, context.Canceled) {
				t.Fatalf("CopyTreeContext error = %v, want context.Canceled", err)
			}
			requireMode(t, filepath.Join(dst, "ro", "deep"), 0o755&^fs.FileMode(mask)|0o700)
			if err := os.RemoveAll(parent); err != nil {
				t.Fatalf("os.RemoveAll of the partial copy: %v", err)
			}
		})
	}
}

func TestCopyTreeContextCanceledDuringFinalizationStopsChmod(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process umask.
	// The walk checks the context for the root, ro and ro/deep, which are
	// the first three Err calls. The finalization then checks it after the
	// walk and before each directory, deepest first: ro/deep, ro, then the
	// root.
	const walkCalls = 3
	for _, tc := range []struct {
		name string
		// left is the number of Err calls that report no cancellation.
		left     int
		wantDeep fs.FileMode
		wantRo   fs.FileMode
	}{
		// The check after the walk stops the copy before any chmod.
		{name: "after the walk", left: walkCalls, wantDeep: 0o755&^0o022 | 0o700, wantRo: 0o755&^0o022 | 0o700},
		// The check before ro finds the cancellation after ro/deep got its
		// final mode.
		{name: "before the second directory", left: walkCalls + 2, wantDeep: 0o555, wantRo: 0o755&^0o022 | 0o700},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "src")
			if err := os.MkdirAll(filepath.Join(src, "ro", "deep"), 0o755); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"ro/deep", "ro"} {
				if err := os.Chmod(filepath.Join(src, name), 0o555); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(func() { makeDirsWritable(src) })
			parent := filepath.Join(t.TempDir(), "parent")
			dst := filepath.Join(parent, "dst")
			t.Cleanup(func() { makeDirsWritable(parent) })
			setUmask(t, 0o022)
			ctx := &errAfterContext{Context: context.Background(), left: tc.left}
			if err := CopyTreeContext(ctx, src, dst); !errors.Is(err, context.Canceled) {
				t.Fatalf("CopyTreeContext error = %v, want context.Canceled", err)
			}
			requireMode(t, filepath.Join(dst, "ro", "deep"), tc.wantDeep)
			requireMode(t, filepath.Join(dst, "ro"), tc.wantRo)
			// The root, which is finalized last, keeps its temporary mode.
			requireMode(t, dst, 0o755&^0o022|0o700)
			if err := os.RemoveAll(parent); err != nil {
				t.Fatalf("os.RemoveAll of the partial copy: %v", err)
			}
		})
	}
}

func TestReadTarCreatesImplicitParentsForSymlinks(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	dst := t.TempDir()
	t.Cleanup(func() { makeDirsWritable(dst) })
	archive := buildTar(t, []tarEntry{
		{hdr: tar.Header{Name: "dir/link", Typeflag: tar.TypeSymlink, Linkname: "target"}},
		{hdr: tar.Header{Name: "other/sub/link", Typeflag: tar.TypeSymlink, Linkname: "../target"}},
		{hdr: tar.Header{Name: "dir/", Typeflag: tar.TypeDir, Mode: 0o755}},
	})
	if err := ReadTarContext(context.Background(), archive, dst); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(filepath.Join(dst, "dir", "link")); err != nil || got != "target" {
		t.Fatalf("Readlink = %q, %v", got, err)
	}
	if got, err := os.Readlink(filepath.Join(dst, "other", "sub", "link")); err != nil || got != "../target" {
		t.Fatalf("nested Readlink = %q, %v", got, err)
	}
	requireMode(t, filepath.Join(dst, "dir"), 0o755)
	requireMode(t, filepath.Join(dst, "other"), 0o700)
}

func TestReadTarSymlinkImplicitParentMode(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	dst := t.TempDir()
	archive := buildTar(t, []tarEntry{
		{hdr: tar.Header{Name: "dir/link", Typeflag: tar.TypeSymlink, Linkname: "target"}},
	})
	if err := ReadTarContext(context.Background(), archive, dst); err != nil {
		t.Fatal(err)
	}
	requireMode(t, filepath.Join(dst, "dir"), 0o700)
}

func TestReadTarSymlinkWithExplicitParentControl(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	dst := t.TempDir()
	archive := buildTar(t, []tarEntry{
		{hdr: tar.Header{Name: "dir/", Typeflag: tar.TypeDir, Mode: 0o750}},
		{hdr: tar.Header{Name: "dir/link", Typeflag: tar.TypeSymlink, Linkname: "target"}},
	})
	if err := ReadTarContext(context.Background(), archive, dst); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(filepath.Join(dst, "dir", "link")); err != nil || got != "target" {
		t.Fatalf("Readlink = %q, %v", got, err)
	}
	requireMode(t, filepath.Join(dst, "dir"), 0o750)
}
