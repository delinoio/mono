// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"archive/tar"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// needRootHardLinkedSymlinks skips the test when os.Root cannot hard-link a
// symbolic link itself in the temporary directory. needHardLinkedSymlinks
// probes with os.Link, which follows the link on macOS, so it would skip these
// tests there although the extractor links through os.Root.
func needRootHardLinkedSymlinks(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not hard-link symbolic links")
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.Symlink("target", "a"); err != nil {
		t.Skipf("this process cannot create a symbolic link: %v", err)
	}
	if err := root.Link("a", "b"); err != nil {
		t.Skipf("this filesystem cannot hard-link a symbolic link: %v", err)
	}
	if info, err := root.Lstat("b"); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Skipf("this filesystem does not preserve a hard-linked symbolic link: %v", err)
	}
}

// hardLinkedSymlinkEntries stages a symbolic link s and the name first as a
// hard link to it, followed by later.
func hardLinkedSymlinkEntries(first string, later *tar.Header) []*tar.Header {
	return []*tar.Header{
		{Name: "s", Typeflag: tar.TypeSymlink, Linkname: "target.txt"},
		{Name: first, Typeflag: tar.TypeLink, Linkname: "s"},
		later,
	}
}

func laterAliasEntries(name string) map[string]*tar.Header {
	return map[string]*tar.Header{
		"regular":   {Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: 2},
		"symlink":   {Name: name, Typeflag: tar.TypeSymlink, Linkname: "other.txt"},
		"hard-link": {Name: name, Typeflag: tar.TypeLink, Linkname: "s"},
	}
}

// TestDownloadHardLinkedSymlinkAliasCollision checks that a later entry cannot
// silently replace a staged hard link to a symbolic link under another
// spelling of its local path.
func TestDownloadHardLinkedSymlinkAliasCollision(t *testing.T) {
	t.Parallel()
	needRootHardLinkedSymlinks(t)
	const first, second = "dir//l", "dir/./l"
	for kind, later := range laterAliasEntries(second) {
		for _, existing := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/existing=%t", kind, existing), func(t *testing.T) {
				dest, result, err := downloadCaseArchive(t, t.TempDir(), existing, hardLinkedSymlinkEntries(first, later)...)
				checkArchiveCollision(t, dest, result, err, existing, first, second)
			})
		}
	}
}

func TestDownloadHardLinkedSymlinkCaseCollision(t *testing.T) {
	t.Parallel()
	needRootHardLinkedSymlinks(t)
	const first, second = "dir/L", "dir/l"
	if caseSensitiveDir(t, t.TempDir()) {
		t.Skip("the staging volume is case-sensitive")
	}
	for kind, later := range laterAliasEntries(second) {
		for _, existing := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/existing=%t", kind, existing), func(t *testing.T) {
				dest, result, err := downloadCaseArchive(t, t.TempDir(), existing, hardLinkedSymlinkEntries(first, later)...)
				checkArchiveCollision(t, dest, result, err, existing, first, second)
			})
		}
	}
}

func TestDownloadHardLinkedSymlinkDistinctAndIdenticalNames(t *testing.T) {
	t.Parallel()
	needRootHardLinkedSymlinks(t)
	t.Run("distinct", func(t *testing.T) {
		dest, result, err := downloadCaseArchive(t, t.TempDir(), false, hardLinkedSymlinkEntries("dir//l",
			&tar.Header{Name: "dir/./m", Typeflag: tar.TypeLink, Linkname: "s"})...)
		if err != nil || result == nil || result.Files != 3 {
			t.Fatalf("download = %+v, %v", result, err)
		}
		for _, name := range []string{"s", "dir/l", "dir/m"} {
			if target, err := os.Readlink(filepath.Join(dest, name)); err != nil || target != "target.txt" {
				t.Errorf("%s -> %q, %v, want target.txt", name, target, err)
			}
		}
	})
	// The identical archive name still replaces the earlier entry.
	for kind, later := range laterAliasEntries("dir//l") {
		t.Run("identical/"+kind, func(t *testing.T) {
			dest, result, err := downloadCaseArchive(t, t.TempDir(), false, hardLinkedSymlinkEntries("dir//l", later)...)
			if err != nil || result == nil || result.Files != 3 {
				t.Fatalf("download = %+v, %v", result, err)
			}
			path := filepath.Join(dest, "dir", "l")
			switch kind {
			case "regular":
				if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
					t.Fatalf("dir/l = %v, %v, want a regular file", info, err)
				}
				checkDownloadedFiles(t, filepath.Dir(path), []string{"l"}, []string{"xx"})
			default:
				want := "other.txt"
				if kind == "hard-link" {
					want = "target.txt"
				}
				if target, err := os.Readlink(path); err != nil || target != want {
					t.Errorf("dir/l -> %q, %v, want %s", target, err, want)
				}
			}
		})
	}
}
