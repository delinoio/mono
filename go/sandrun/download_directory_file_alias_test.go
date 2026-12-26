// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestDownloadDirectoryFileAliasCollision downloads an archive in which a
// directory and a file, a symbolic link or a hard link have names that differ
// only in case. A staging volume that aliases the names must reject the
// archive and keep the destination. A case-sensitive volume keeps both
// entries. The test records which of the two the volume does.
func TestDownloadDirectoryFileAliasCollision(t *testing.T) {
	t.Parallel()
	const dirName, fileName, anchor = "Logs", "logs", "anchor.txt"
	parent := t.TempDir()
	probe := filepath.Join(parent, "probe")
	if err := os.MkdirAll(filepath.Join(probe, dirName), 0o755); err != nil {
		t.Fatal(err)
	}
	original, err := os.Stat(filepath.Join(probe, dirName))
	if err != nil {
		t.Fatal(err)
	}
	alternate, err := os.Stat(filepath.Join(probe, fileName))
	aliases := err == nil && os.SameFile(original, alternate)
	if !aliases && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unexpected directory case probe result: %v", err)
	}
	t.Logf("the staging volume aliases %q and %q: %t", dirName, fileName, aliases)
	// A symlink entry that precedes the directory stages only where the
	// staging volume creates relative file symlinks. Elsewhere the extractor
	// omits it with a warning and the directory publishes without a collision.
	symlinks := canCreateFileSymlink(t, parent)
	t.Logf("the staging volume creates relative file symlinks: %t", symlinks)

	for _, kind := range []struct {
		name  string
		entry *tar.Header
	}{
		{name: "regular", entry: &tar.Header{Name: fileName, Typeflag: tar.TypeReg, Mode: 0o644, Size: 2}},
		{name: "symlink", entry: &tar.Header{Name: fileName, Typeflag: tar.TypeSymlink, Linkname: anchor}},
		{name: "hard-link", entry: &tar.Header{Name: fileName, Typeflag: tar.TypeLink, Linkname: anchor}},
	} {
		for _, layout := range directoryAliasLayouts(dirName) {
			for _, fileFirst := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/file-first=%t", kind.name, layout.name, fileFirst), func(t *testing.T) {
					// The anchor comes first so that a hard link has its target.
					entry := *kind.entry
					entries := []*tar.Header{{Name: anchor, Typeflag: tar.TypeReg, Mode: 0o644, Size: 2}}
					// The archive spelling of a directory is its name without the
					// trailing slash, also when the directory only holds a file.
					earlier, later := dirName, fileName
					if fileFirst {
						entries = append(entries, &entry)
						entries = append(entries, layout.children...)
						earlier, later = fileName, dirName
					} else {
						entries = append(entries, layout.children...)
						entries = append(entries, &entry)
					}
					body, err := io.ReadAll(tarOf(t, entries...))
					if err != nil {
						t.Fatal(err)
					}
					for _, existing := range []bool{false, true} {
						t.Run(fmt.Sprintf("existing=%t", existing), func(t *testing.T) {
							extractor := archiveExtractor{fileLimit: DownloadFileLimit, totalLimit: DownloadTotalLimit, link: (*os.Root).Link}
							dest, result, err := downloadCollisionFixtureWith(t, t.TempDir(), existing, body, extractor)
							if aliases {
								if kind.entry.Typeflag == tar.TypeSymlink && fileFirst && !symlinks {
									checkDirectoryAfterOmittedSymlink(t, dest, result, err, layout, fileName, dirName)
									return
								}
								checkArchiveCollision(t, dest, result, err, existing, earlier, later)
								return
							}
							if kind.entry.Typeflag == tar.TypeSymlink {
								if _, err := os.Lstat(filepath.Join(dest, fileName)); err != nil && result != nil {
									t.Skipf("a staged symlink is required: %v", err)
								}
							}
							if err != nil || result == nil || !result.Directory {
								t.Fatalf("case-distinct download = %+v, %v", result, err)
							}
							dirInfo, err := os.Lstat(filepath.Join(dest, dirName))
							if err != nil || !dirInfo.IsDir() {
								t.Fatalf("directory %q = %v, %v", dirName, dirInfo, err)
							}
							fileInfo, err := os.Lstat(filepath.Join(dest, fileName))
							if err != nil || fileInfo.IsDir() {
								t.Fatalf("entry %q = %v, %v", fileName, fileInfo, err)
							}
							wantType := fs.FileMode(0)
							if kind.entry.Typeflag == tar.TypeSymlink {
								wantType = fs.ModeSymlink
							}
							if fileInfo.Mode().Type() != wantType {
								t.Fatalf("entry %q has type %v, want %v", fileName, fileInfo.Mode().Type(), wantType)
							}
						})
					}
				})
			}
		}
	}
}

// directoryAliasLayout is one way that an archive stages the directory dirName.
type directoryAliasLayout struct {
	name string
	// children lists the entries that stage the directory.
	children []*tar.Header
	// child is the name of the file inside the directory, or empty.
	child string
}

func directoryAliasLayouts(dirName string) []directoryAliasLayout {
	return []directoryAliasLayout{
		{name: "empty-directory", children: []*tar.Header{{Name: dirName + "/", Typeflag: tar.TypeDir, Mode: 0o755}}},
		{name: "directory-with-child", child: "child.txt", children: []*tar.Header{
			{Name: dirName + "/", Typeflag: tar.TypeDir, Mode: 0o755},
			{Name: dirName + "/child.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1},
		}},
		{name: "implicit-parent", child: "child.txt", children: []*tar.Header{{Name: dirName + "/child.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1}}},
	}
}

// canCreateFileSymlink reports whether the process creates a relative file
// symlink under parent, the directory that also holds the download staging.
func canCreateFileSymlink(t *testing.T, parent string) bool {
	t.Helper()
	dir, err := os.MkdirTemp(parent, "symlink-probe-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "target"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return os.Symlink("target", filepath.Join(dir, "link")) == nil
}

// checkDirectoryAfterOmittedSymlink checks the documented outcome when the
// extractor omits the symlink that precedes a directory: one warning, no
// collision, and a published directory. The directory entries are listed
// because a case-aliasing lookup resolves either spelling of the name.
func checkDirectoryAfterOmittedSymlink(t *testing.T, dest string, result *DownloadResult, err error, layout directoryAliasLayout, linkName, dirName string) {
	t.Helper()
	wantWarnings := []string{linkName + ": the symbolic link could not be created"}
	if err != nil || result == nil || !result.Directory || !slices.Equal(result.Warnings, wantWarnings) {
		t.Fatalf("download with an omitted symlink = %+v, %v, want the warnings %q", result, err, wantWarnings)
	}
	// The omitted symlink leaves no entry of its own, and the directory keeps
	// the spelling of the archive.
	entries, err := os.ReadDir(dest)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
		if entry.Name() == dirName && !entry.IsDir() {
			t.Fatalf("entry %q is not a directory: %v", dirName, entry.Type())
		}
	}
	if want := []string{dirName, "anchor.txt"}; !slices.Equal(names, want) {
		t.Fatalf("destination entries = %v, want %v", names, want)
	}
	if layout.child == "" {
		checkDownloadedFiles(t, filepath.Join(dest, dirName), nil, nil)
	} else {
		checkDownloadedFiles(t, filepath.Join(dest, dirName), []string{layout.child}, []string{"x"})
	}
}

// TestDownloadDirectoryFileAliasSymlinkUnavailable simulates a failed symlink
// creation with the extractor hook on a volume that the publisher treats as
// aliasing. The symlink that precedes the directory is omitted with a warning,
// so no collision exists and the directory publishes, on every host.
func TestDownloadDirectoryFileAliasSymlinkUnavailable(t *testing.T) { //nolint:paralleltest // Not parallel: replaces probeDistinctNames.
	const dirName, fileName, anchor = "Logs", "logs", "anchor.txt"
	original := probeDistinctNames
	probeDistinctNames = func(string) (bool, *probeCleanupFailure) { return false, nil }
	t.Cleanup(func() { probeDistinctNames = original })

	for _, layout := range directoryAliasLayouts(dirName) {
		entries := append([]*tar.Header{
			{Name: anchor, Typeflag: tar.TypeReg, Mode: 0o644, Size: 2},
			{Name: fileName, Typeflag: tar.TypeSymlink, Linkname: anchor},
		}, layout.children...)
		body, err := io.ReadAll(tarOf(t, entries...))
		if err != nil {
			t.Fatal(err)
		}
		for _, existing := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/existing=%t", layout.name, existing), func(t *testing.T) {
				extractor := archiveExtractor{fileLimit: DownloadFileLimit, totalLimit: DownloadTotalLimit, link: (*os.Root).Link}
				extractor.symlink = func(*os.Root, string, string) error { return os.ErrPermission }
				dest, result, err := downloadCollisionFixtureWith(t, t.TempDir(), existing, body, extractor)
				checkDirectoryAfterOmittedSymlink(t, dest, result, err, layout, fileName, dirName)
			})
		}
	}
}

// TestArchiveDirectoryNamesCheckEntry synthesizes the spellings of a Windows
// host, where the archive names x\y and x/y map to one local directory, so
// that the directory side of the collision check runs on every platform.
func TestArchiveDirectoryNamesCheckEntry(t *testing.T) {
	t.Parallel()

	local := filepath.Join("x", "y")
	tests := []struct {
		name      string
		dir       string
		entry     string
		collision bool
	}{
		{name: "distinct-spelling", dir: `x\y`, entry: "x/y", collision: true},
		{name: "distinct-spelling-with-prefix", dir: "x/y", entry: `./x\y`, collision: true},
		{name: "same-spelling-replaces-the-directory", dir: "x/y", entry: "./x/y"},
	}
	for _, tc := range tests {
		for _, modeType := range []fs.FileMode{0, fs.ModeSymlink} {
			t.Run(fmt.Sprintf("%s/type=%v", tc.name, modeType), func(t *testing.T) {
				t.Parallel()

				dir := t.TempDir()
				root, err := os.OpenRoot(dir)
				if err != nil {
					t.Fatal(err)
				}
				defer root.Close()
				if err := root.MkdirAll(local, 0o755); err != nil {
					t.Fatal(err)
				}
				info, err := root.Lstat(local)
				if err != nil {
					t.Fatal(err)
				}
				names := archiveDirectoryNames{local: {info: info, spelling: tc.dir}}
				err = names.checkEntry(root, archiveFileName{local: local, archive: tc.entry, modeType: modeType})
				checkArchiveNameCollisionResult(t, err, tc.collision, tc.dir, tc.entry)
			})
		}
	}

	t.Run("missing-entry", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		if err := root.Mkdir("x", 0o755); err != nil {
			t.Fatal(err)
		}
		info, err := root.Lstat("x")
		if err != nil {
			t.Fatal(err)
		}
		names := archiveDirectoryNames{"x": {info: info, spelling: "x"}}
		if err := names.checkEntry(root, archiveFileName{local: "z", archive: "z"}); err != nil {
			t.Fatalf("check of an absent entry = %v", err)
		}
	})

	t.Run("replaced-directory", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		if err := root.Mkdir("x", 0o755); err != nil {
			t.Fatal(err)
		}
		info, err := root.Lstat("x")
		if err != nil {
			t.Fatal(err)
		}
		names := archiveDirectoryNames{"x": {info: info, spelling: `x\`}}
		// A file already replaced the directory: the record is stale.
		if err := root.Remove("x"); err != nil {
			t.Fatal(err)
		}
		if err := root.WriteFile("x", []byte("f"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := names.checkEntry(root, archiveFileName{local: "x", archive: "x"}); err != nil {
			t.Fatalf("check of a stale directory record = %v", err)
		}
	})
}

// TestCheckArchiveDirectoryAlias covers the reverse order: a directory entry
// or a parent directory resolves to a staged file.
func TestCheckArchiveDirectoryAlias(t *testing.T) {
	t.Parallel()

	local := filepath.Join("x", "y")
	tests := []struct {
		name      string
		previous  archiveFileName
		spelling  string
		collision bool
	}{
		{name: "regular-distinct-spelling", previous: archiveFileName{local: local, archive: `x\y`}, spelling: "x/y", collision: true},
		{name: "symlink-distinct-spelling", previous: archiveFileName{local: local, archive: `./x\y`, modeType: fs.ModeSymlink}, spelling: "x/y", collision: true},
		{name: "same-spelling", previous: archiveFileName{local: local, archive: "./x/y"}, spelling: "x/y"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if err := root.Mkdir("x", 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.previous.modeType == fs.ModeSymlink {
				if err := root.Symlink("target", local); err != nil {
					t.Skipf("a staged symlink is required: %v", err)
				}
			} else if err := root.WriteFile(local, []byte("f"), 0o644); err != nil {
				t.Fatal(err)
			}
			info, err := root.Lstat(local)
			if err != nil {
				t.Fatal(err)
			}
			files := map[string][]archiveFileName{archiveIndexKey(local): {tc.previous}}
			err = checkArchiveDirectoryAlias(root, files, local, tc.spelling, info)
			checkArchiveNameCollisionResult(t, err, tc.collision, tc.previous.archive, tc.spelling)
		})
	}

	t.Run("hard-link-with-another-name", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		if err := root.WriteFile("Y", []byte("f"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := root.Link("Y", "y"); err != nil {
			t.Skipf("hard links are required: %v", err)
		}
		info, err := root.Lstat("y")
		if err != nil {
			t.Fatal(err)
		}
		// Both names are present in the directory, so they are distinct entries.
		files := map[string][]archiveFileName{archiveIndexKey("y"): {{local: "Y", archive: "Y"}}}
		if err := checkArchiveDirectoryAlias(root, files, "y", "y", info); err != nil {
			t.Fatalf("hard link with another name = %v", err)
		}
	})
}

func checkArchiveNameCollisionResult(t *testing.T, err error, collision bool, earlier, later string) {
	t.Helper()
	var got *archiveNameCollision
	switch {
	case collision && (!errors.As(err, &got) || got.earlier != earlier || got.later != later):
		t.Fatalf("check = %v, want a collision of %q and %q", err, earlier, later)
	case !collision && err != nil:
		t.Fatalf("check = %v, want no collision", err)
	}
}
