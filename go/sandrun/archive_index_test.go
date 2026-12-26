// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"archive/tar"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestArchiveIndexNameWindows checks the Windows spelling rules on every
// platform: os.Root on Windows cleans a path, so these spellings reach one
// directory entry. The index must give them one key.
func TestArchiveIndexNameWindows(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		a, b string
		same bool
	}{
		{name: "doubled-slash", a: "dir/file.txt", b: "dir//file.txt", same: true},
		{name: "current-directory", a: "dir/file.txt", b: "dir/./file.txt", same: true},
		{name: "backslash-and-slash", a: `dir\file.txt`, b: "dir/file.txt", same: true},
		{name: "doubled-backslash", a: `dir\\file.txt`, b: "dir/file.txt", same: true},
		{name: "parent-directory", a: "dir/file.txt", b: "dir/other/../file.txt", same: true},
		{name: "distinct-names", a: "dir/file.txt", b: "dir/file2.txt"},
		{name: "distinct-parents", a: "dir/a/file.txt", b: "dir/b/file.txt"},
		{name: "similar-without-separator", a: "dirfile.txt", b: "dir/file.txt"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			a, b := archiveIndexName(tc.a, true), archiveIndexName(tc.b, true)
			if (a == b) != tc.same {
				t.Fatalf("archiveIndexName(%q) = %q, archiveIndexName(%q) = %q, same = %t, want %t", tc.a, a, tc.b, b, a == b, tc.same)
			}
		})
	}
}

// TestArchiveIndexNameOtherHosts keeps a backslash and a ".." component
// literal where the host does not convert them, but treats empty and "."
// components as the filesystem does.
func TestArchiveIndexNameOtherHosts(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		a, b string
		same bool
	}{
		{a: "dir/file.txt", b: "dir//file.txt", same: true},
		{a: "dir/file.txt", b: "dir/./file.txt", same: true},
		{a: `dir\file.txt`, b: "dir/file.txt"},
		{a: "dir/file.txt", b: "dir/other/../file.txt"},
	} {
		a, b := archiveIndexName(tc.a, false), archiveIndexName(tc.b, false)
		if (a == b) != tc.same {
			t.Errorf("archiveIndexName(%q) = %q, archiveIndexName(%q) = %q, same = %t, want %t", tc.a, a, tc.b, b, a == b, tc.same)
		}
	}
}

// TestDownloadArchiveEquivalentSpellingCollision extracts regular entries
// whose spellings reach one staged file and entries that stay distinct.
func TestDownloadArchiveEquivalentSpellingCollision(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		first, second string
	}{
		{name: "doubled-slash", first: "dir/file.txt", second: "dir//file.txt"},
		{name: "current-directory", first: "dir/file.txt", second: "dir/./file.txt"},
		{name: "leading-current-directory-in-parent", first: "dir/./file.txt", second: "dir/file.txt"},
		{name: "doubled-slash-first", first: "dir//file.txt", second: "dir/file.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, existing := range []bool{false, true} {
				t.Run(fmt.Sprintf("existing=%t", existing), func(t *testing.T) {
					dest, result, err := downloadCaseArchive(t, t.TempDir(), existing,
						&tar.Header{Name: tc.first, Typeflag: tar.TypeReg, Size: 1, Mode: 0o644},
						&tar.Header{Name: tc.second, Typeflag: tar.TypeReg, Size: 2, Mode: 0o644},
					)
					checkArchiveCollision(t, dest, result, err, existing, tc.first, tc.second)
				})
			}
		})
	}

	t.Run("identical-spelling-replaces", func(t *testing.T) {
		dest, result, err := downloadCaseArchive(t, t.TempDir(), true,
			&tar.Header{Name: "dir//file.txt", Typeflag: tar.TypeReg, Size: 1, Mode: 0o644},
			&tar.Header{Name: "dir//file.txt", Typeflag: tar.TypeReg, Size: 2, Mode: 0o644},
		)
		if err != nil || result == nil || !result.Directory || result.Files != 2 {
			t.Fatalf("repeated name download = %+v, %v", result, err)
		}
		checkDownloadedFiles(t, filepath.Join(dest, "dir"), []string{"file.txt"}, []string{"xx"})
	})

	t.Run("distinct-files", func(t *testing.T) {
		dest, result, err := downloadCaseArchive(t, t.TempDir(), true,
			&tar.Header{Name: "dir/one.txt", Typeflag: tar.TypeReg, Size: 1, Mode: 0o644},
			&tar.Header{Name: "dir//two.txt", Typeflag: tar.TypeReg, Size: 2, Mode: 0o644},
			&tar.Header{Name: "dir/./three.txt", Typeflag: tar.TypeReg, Size: 3, Mode: 0o644},
		)
		if err != nil || result == nil || !result.Directory || result.Files != 3 || result.Bytes != 6 {
			t.Fatalf("distinct download = %+v, %v", result, err)
		}
		checkDownloadedFiles(t, filepath.Join(dest, "dir"), []string{"one.txt", "three.txt", "two.txt"}, []string{"x", "xxx", "xx"})
		if _, err := os.Stat(filepath.Join(dest, "keep.txt")); err == nil {
			t.Fatalf("the previous destination content survived a successful replacement")
		}
	})
}
