// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"archive/tar"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// needHardLinkedSymlinks skips the test when the filesystem of the temporary
// directory cannot hard-link a symbolic link itself, which the extractor
// then cannot do either.
func needHardLinkedSymlinks(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not hard-link symbolic links")
	}
	probe := t.TempDir()
	if err := os.Symlink("target", filepath.Join(probe, "a")); err != nil {
		t.Skipf("this process cannot create a symbolic link: %v", err)
	}
	if err := os.Link(filepath.Join(probe, "a"), filepath.Join(probe, "b")); err != nil {
		t.Skipf("this filesystem cannot hard-link a symbolic link: %v", err)
	}
	if info, err := os.Lstat(filepath.Join(probe, "b")); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Skipf("this filesystem does not preserve a hard-linked symbolic link: %v", err)
	}
}

func TestExtractPreservesHardLinkToSymlink(t *testing.T) {
	t.Parallel()
	needHardLinkedSymlinks(t)
	dir := t.TempDir()
	extractor := archiveExtractor{fileLimit: 100, totalLimit: 1000, link: (*os.Root).Link}
	st, err := extractor.extractArchive(t.Context(), tarOf(t,
		&tar.Header{Name: "f", Typeflag: tar.TypeReg, Mode: 0o644, Size: 2},
		&tar.Header{Name: "l1", Typeflag: tar.TypeSymlink, Linkname: "f"},
		&tar.Header{Name: "l2", Typeflag: tar.TypeLink, Linkname: "l1"},
		// A hard link to a hard-linked name is a third name of the same link.
		&tar.Header{Name: "l3", Typeflag: tar.TypeLink, Linkname: "l2"},
	), dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.files != 4 || st.bytes != 2 {
		t.Errorf("stats = %+v, want 4 files and 2 bytes (a hard link adds no bytes)", st)
	}
	first, err := os.Lstat(filepath.Join(dir, "l1"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"l1", "l2", "l3"} {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode()&os.ModeSymlink == 0 || !os.SameFile(first, info) {
			t.Errorf("%s mode = %v, same inode as l1: %t; want the same symbolic link", name, info.Mode(), os.SameFile(first, info))
		}
		if target, err := os.Readlink(filepath.Join(dir, name)); err != nil || target != "f" {
			t.Errorf("%s -> %q, %v, want f", name, target, err)
		}
		if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(data) != "xx" {
			t.Errorf("%s reads %q, %v, want xx", name, data, err)
		}
	}
}

// TestExtractRejectsHardLinkToSymlinkOutside checks that the confinement
// rules apply to the new name of a hard-linked symbolic link: the same target
// text resolves from another directory.
func TestExtractRejectsHardLinkToSymlinkOutside(t *testing.T) {
	t.Parallel()
	needHardLinkedSymlinks(t)
	dir := t.TempDir()
	extractor := archiveExtractor{fileLimit: 100, totalLimit: 1000, link: (*os.Root).Link}
	_, err := extractor.extractArchive(t.Context(), tarOf(t,
		&tar.Header{Name: "f", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1},
		// Inside the destination from a/, outside it from the root.
		&tar.Header{Name: "a/l1", Typeflag: tar.TypeSymlink, Linkname: "../f"},
		&tar.Header{Name: "l2", Typeflag: tar.TypeLink, Linkname: "a/l1"},
	), dir)
	if err == nil || !strings.Contains(err.Error(), "outside the destination") {
		t.Fatalf("error = %v, want a rejection of l2 as outside the destination", err)
	}
}

// TestExtractRejectsHardLinkToSymlinkWithoutLinkSupport checks that the copy
// fallback stays limited to regular files: copying would store the referent
// of the symbolic link instead of the link.
func TestExtractRejectsHardLinkToSymlinkWithoutLinkSupport(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	extractor := archiveExtractor{fileLimit: 100, totalLimit: 1000, link: func(*os.Root, string, string) error {
		return errors.ErrUnsupported
	}}
	st, err := extractor.extractArchive(t.Context(), tarOf(t,
		&tar.Header{Name: "f", Typeflag: tar.TypeReg, Mode: 0o644, Size: 2},
		&tar.Header{Name: "l1", Typeflag: tar.TypeSymlink, Linkname: "f"},
		&tar.Header{Name: "l2", Typeflag: tar.TypeLink, Linkname: "l1"},
	), dir)
	if !errors.Is(err, errors.ErrUnsupported) || !strings.Contains(err.Error(), "l2") {
		if err == nil && runtime.GOOS == "windows" {
			t.Skip("the process cannot create a symbolic link here")
		}
		t.Fatalf("error = %v, want the link failure for l2", err)
	}
	if st.bytes != 2 {
		t.Errorf("extracted %d bytes, want 2 (no copy of the referent)", st.bytes)
	}
	if _, err := os.Lstat(filepath.Join(dir, "l2")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("l2 stat = %v, want not exist", err)
	}
}

// TestExtractHardLinkAfterSymlinkReplacedByFile checks that a name that a
// regular file replaced is a regular-file target again, with the copy
// fallback.
func TestExtractHardLinkAfterSymlinkReplacedByFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	extractor := archiveExtractor{fileLimit: 100, totalLimit: 1000, link: func(*os.Root, string, string) error {
		return errors.ErrUnsupported
	}}
	_, err := extractor.extractArchive(t.Context(), tarOf(t,
		&tar.Header{Name: "f", Typeflag: tar.TypeReg, Mode: 0o644, Size: 2},
		&tar.Header{Name: "l1", Typeflag: tar.TypeSymlink, Linkname: "f"},
		&tar.Header{Name: "l1", Typeflag: tar.TypeReg, Mode: 0o644, Size: 3},
		&tar.Header{Name: "l2", Typeflag: tar.TypeLink, Linkname: "l1"},
	), dir)
	if err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("the process cannot create a symbolic link here: %v", err)
		}
		t.Fatal(err)
	}
	checkDownloadedFiles(t, dir, []string{"f", "l1", "l2"}, []string{"xx", "xxx", "xxx"})
}
