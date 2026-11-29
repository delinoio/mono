// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"archive/tar"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestDownloadDirectorySymlinks(t *testing.T) {
	t.Parallel()

	probe := t.TempDir()
	if err := os.Mkdir(filepath.Join(probe, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(probe)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.Symlink("logs", "probe"); err != nil {
		t.Skipf("the destination does not support directory symbolic links: %v", err)
	}

	// The link lives in a different directory from its target. Keep this
	// relative spelling after staging moves to the final destination.
	link := &tar.Header{Name: "shortcuts/latest", Typeflag: tar.TypeSymlink, Linkname: "../logs"}
	dir := &tar.Header{Name: "logs/", Typeflag: tar.TypeDir, Mode: 0o755}
	marker := &tar.Header{Name: "logs/marker.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1}
	replacement := &tar.Header{Name: link.Name, Typeflag: tar.TypeReg, Mode: 0o644, Size: 2}
	for _, tc := range []struct {
		name    string
		entries []*tar.Header
	}{
		{"target-after-link", []*tar.Header{link, dir, marker}},
		{"target-before-link", []*tar.Header{dir, link, marker}},
		{"implicit-target", []*tar.Header{link, marker}},
		{"regular-replacement", []*tar.Header{link, marker, replacement}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dest, result, err := downloadCaseArchive(t, t.TempDir(), true, tc.entries...)
			if err != nil || !result.Directory || len(result.Warnings) != 0 {
				t.Fatalf("directory download = %+v, %v", result, err)
			}
			path := filepath.Join(dest, filepath.FromSlash(link.Name))
			if tc.entries[len(tc.entries)-1] == replacement {
				if got, err := os.ReadFile(path); err != nil || string(got) != "xx" {
					t.Fatalf("regular replacement = %q, %v", got, err)
				}
				return
			}
			info, err := os.Lstat(path)
			if err != nil || info.Mode()&os.ModeSymlink == 0 || !isDirectorySymlink(info) {
				t.Fatalf("expected directory symbolic link, got %v, %v", info, err)
			}
			if got, err := os.Readlink(path); err != nil || got != filepath.FromSlash(link.Linkname) {
				t.Fatalf("symbolic link target = %q, %v, want %q", got, err, filepath.FromSlash(link.Linkname))
			}
			if got, err := os.ReadFile(filepath.Join(path, "marker.txt")); err != nil || string(got) != "x" {
				t.Fatalf("marker through directory symbolic link = %q, %v", got, err)
			}
			if result.Files != 2 || result.Bytes != 1 {
				t.Fatalf("directory download = %+v, want two entries and one byte", result)
			}
		})
	}

	t.Run("unavailable-recreation", func(t *testing.T) {
		dir := t.TempDir()
		attempts := 0
		extractor := archiveExtractor{fileLimit: 100, totalLimit: 1000, symlink: func(root *os.Root, target, name string) error {
			attempts++
			if attempts == 1 {
				return root.Symlink(target, name)
			}
			return os.ErrPermission
		}}
		stats, err := extractor.extractArchive(t.Context(), tarOf(t, link, marker), dir)
		if err != nil || attempts != 2 || stats.files != 1 || stats.bytes != 1 ||
			!slices.Equal(stats.warnings, []string{link.Name + ": the symbolic link could not be created"}) {
			t.Fatalf("extraction with unavailable recreation = %+v, %v, attempts = %d", stats, err, attempts)
		}
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(link.Name))); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("failed symbolic link recreation left an entry: %v", err)
		}
	})
}
