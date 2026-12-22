// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"archive/tar"
	"errors"
	"fmt"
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

// TestDownloadForwardDirectorySymlinkChains checks links whose target is
// another link that still has the file type when the repair reaches it. The
// type of each link must follow from the final referent, whatever the order of
// the entries in the archive or the length of the chain.
func TestDownloadForwardDirectorySymlinkChains(t *testing.T) {
	t.Parallel()

	probe := t.TempDir()
	if err := os.Mkdir(filepath.Join(probe, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	probeRoot, err := os.OpenRoot(probe)
	if err != nil {
		t.Fatal(err)
	}
	defer probeRoot.Close()
	if err := probeRoot.Symlink("logs", "probe"); err != nil {
		t.Skipf("the destination does not support directory symbolic links: %v", err)
	}

	dir := &tar.Header{Name: "logs/", Typeflag: tar.TypeDir, Mode: 0o755}
	marker := &tar.Header{Name: "logs/marker.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1}
	link := func(name, target string) *tar.Header {
		return &tar.Header{Name: name, Typeflag: tar.TypeSymlink, Linkname: target}
	}
	// The repair visits links in lexical order. "forward" repairs the first
	// link while its referent is still a file link, "reverse" is the control
	// that repairs the referent first.
	var longChain []*tar.Header
	// The target of the first link needs nine links, more than the eight
	// that os.Root follows.
	const chain = 10
	for i := 1; i <= chain; i++ {
		target := fmt.Sprintf("chain%d", i+1)
		if i == chain {
			target = "logs"
		}
		name := fmt.Sprintf("chain%d", i)
		longChain = append(longChain, link(name, target))
	}
	for _, tc := range []struct {
		name    string
		entries []*tar.Header
		links   map[string]string
	}{
		{
			name:    "trailing-separator-forward",
			entries: []*tar.Header{link("a", "b/"), link("b", "logs"), dir, marker},
			links:   map[string]string{"a": "b/", "b": "logs"},
		},
		{
			name:    "trailing-separator-reverse",
			entries: []*tar.Header{link("z", "y/"), link("y", "logs"), dir, marker},
			links:   map[string]string{"z": "y/", "y": "logs"},
		},
		{
			name:    "nested-trailing-separator-forward",
			entries: []*tar.Header{link("a", "b/"), link("b", "c/"), link("c", "logs"), dir, marker},
			links:   map[string]string{"a": "b/", "b": "c/", "c": "logs"},
		},
		{
			name:    "ten-link-chain",
			entries: append(append([]*tar.Header{}, longChain...), dir, marker),
			links: func() map[string]string {
				links := map[string]string{}
				for _, h := range longChain {
					links[h.Name] = h.Linkname
				}
				return links
			}(),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dest, result, err := downloadCaseArchive(t, t.TempDir(), true, tc.entries...)
			if err != nil || !result.Directory || len(result.Warnings) != 0 {
				t.Fatalf("directory download = %+v, %v", result, err)
			}
			for name, want := range tc.links {
				path := filepath.Join(dest, name)
				info, err := os.Lstat(path)
				if err != nil || info.Mode()&os.ModeSymlink == 0 || !isDirectorySymlink(info) {
					t.Fatalf("%s: expected directory symbolic link, got %v, %v", name, info, err)
				}
				if got, err := os.Readlink(path); err != nil || got != filepath.FromSlash(want) {
					t.Fatalf("%s: symbolic link target = %q, %v, want %q", name, got, err, filepath.FromSlash(want))
				}
				if got, err := os.ReadFile(filepath.Join(path, "marker.txt")); err != nil || string(got) != "x" {
					t.Fatalf("%s: marker through directory symbolic link = %q, %v", name, got, err)
				}
			}
			// Every link and the marker count; the directory does not.
			if want := len(tc.links) + 1; result.Files != want || result.Bytes != 1 {
				t.Fatalf("directory download = %+v, want %d entries and one byte", result, want)
			}
		})
	}
}
