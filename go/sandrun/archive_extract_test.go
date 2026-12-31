// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// TestSyncArchiveRejectsChangedFiles checks that the archive fails when a
// file changed after it was hashed: same size with other bytes, or more
// bytes.
func TestSyncArchiveRejectsChangedFiles(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	for name, content := range map[string]string{"same size": "bbbb", "grown": "aaaaa", "shrunk": "aaa"} {
		dir := newRepo(t, map[string]string{"f.txt": "aaaa"}, nil, "")
		root := openTestSyncRoot(t, dir)
		local, err := listLocalFiles(t.Context(), root, sandrunv1.GuestOs_GUEST_OS_LINUX)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		if err := writeSyncArchive(t.Context(), &b, root, local.files, false); err == nil || !strings.Contains(err.Error(), "changed during the sync") {
			t.Errorf("%s: archive of a changed file = %v", name, err)
		}
	}
	dir := newRepo(t, map[string]string{"f.txt": "aaaa"}, nil, "")
	root := openTestSyncRoot(t, dir)
	local, err := listLocalFiles(t.Context(), root, sandrunv1.GuestOs_GUEST_OS_LINUX)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := writeSyncArchive(t.Context(), &b, root, local.files, false); err != nil {
		t.Fatalf("archive of an unchanged file = %v", err)
	}
}

func TestSyncArchiveRejectsLinkedPaths(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	const rel = "src/file.txt"
	for _, replaced := range []string{rel, "src"} {
		t.Run(replaced, func(t *testing.T) {
			dir := newRepo(t, map[string]string{rel: "sample"}, nil, "")
			root := openTestSyncRoot(t, dir)
			local, err := listLocalFiles(t.Context(), root, sandrunv1.GuestOs_GUEST_OS_LINUX)
			if err != nil {
				t.Fatal(err)
			}
			name := filepath.FromSlash(replaced)
			if err := root.Rename(name, name+".saved"); err != nil {
				t.Fatal(err)
			}
			// The link resolves to the listed identity inside the fixture.
			// The archive must still require a regular path.
			if err := root.Symlink(filepath.Base(name)+".saved", name); err != nil {
				t.Fatal(err)
			}
			file, err := openSyncFile(root, rel, local.files[0].identity)
			if file != nil {
				file.Close()
				t.Fatal("opened a symbolic link path as a regular file")
			}
			requireSyncFileChange(t, err, rel, syncFileIdentityChanged)

			var b bytes.Buffer
			err = writeSyncArchive(t.Context(), &b, root, local.files, false)
			requireSyncFileChange(t, err, rel, syncFileIdentityChanged)
			tr := tar.NewReader(&b)
			for {
				header, err := tr.Next()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				if header.Typeflag != tar.TypeDir {
					t.Fatalf("archive emitted a header for %q", header.Name)
				}
			}
		})
	}
}

func TestSyncArchiveLinkTargetCharset(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		target  string
		charset string
	}{
		{name: "valid UTF-8", target: "dest-\uFFFD"},
		{name: "invalid UTF-8", target: "dest-\xff", charset: "BINARY"},
		{name: "long invalid UTF-8", target: strings.Repeat("a", 100) + "\xff", charset: "BINARY"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := []localFile{{rel: "link", target: tc.target, entry: manifestEntry{Mode: modeSymlink}}}
			var b bytes.Buffer
			if err := writeSyncArchive(t.Context(), &b, nil, files, false); err != nil {
				t.Fatal(err)
			}
			header, err := tar.NewReader(&b).Next()
			if err != nil {
				t.Fatal(err)
			}
			if header.Typeflag != tar.TypeSymlink || header.Linkname != tc.target {
				t.Fatalf("tar entry type = %q, link target = %x, want symlink with target %x", header.Typeflag, header.Linkname, tc.target)
			}
			if got := header.PAXRecords["hdrcharset"]; got != tc.charset {
				t.Errorf("PAX hdrcharset = %q, want %q", got, tc.charset)
			}
		})
	}
}

func TestExtractRejectsPathTraversal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	extractor := archiveExtractor{fileLimit: 100, totalLimit: 1000, link: (*os.Root).Link}
	cases := map[string][]*tar.Header{
		"absolute":        {{Typeflag: tar.TypeReg, Name: "/etc/passwd", Size: 1, Mode: 0o644}},
		"parent":          {{Typeflag: tar.TypeReg, Name: "../escape", Size: 1, Mode: 0o644}},
		"nested parent":   {{Typeflag: tar.TypeReg, Name: "a/../../escape", Size: 1, Mode: 0o644}},
		"link outside":    {{Typeflag: tar.TypeSymlink, Name: "l", Linkname: "../../etc"}},
		"absolute link":   {{Typeflag: tar.TypeSymlink, Name: "l", Linkname: "/etc"}},
		"hard link out":   {{Typeflag: tar.TypeLink, Name: "h", Linkname: "../x"}},
		"hard link miss":  {{Typeflag: tar.TypeLink, Name: "h", Linkname: "missing"}},
		"through symlink": {{Typeflag: tar.TypeSymlink, Name: "l", Linkname: "."}, {Typeflag: tar.TypeReg, Name: "l/../../x", Size: 1, Mode: 0o644}},
	}
	for name, entries := range cases {
		parent := t.TempDir()
		dir := filepath.Join(parent, "dest")
		_ = os.Mkdir(dir, 0o755)
		if _, err := extractor.extractArchive(ctx, tarOf(t, entries...), dir); err == nil {
			t.Errorf("%s: extraction accepted the archive", name)
		}
		if _, err := os.Stat(filepath.Join(parent, "escape")); err == nil {
			t.Errorf("%s: a file escaped the destination", name)
		}
	}

	// Links that pass the text check but leave the destination once the
	// other links of the archive are resolved.
	for name, entries := range map[string][]*tar.Header{
		"link in a linked directory": {
			{Typeflag: tar.TypeDir, Name: "a/", Mode: 0o755},
			{Typeflag: tar.TypeSymlink, Name: "a/b", Linkname: ".."},
			{Typeflag: tar.TypeSymlink, Name: "a/b/l", Linkname: "../x"},
		},
		"target through a link": {
			{Typeflag: tar.TypeDir, Name: "a/", Mode: 0o755},
			{Typeflag: tar.TypeSymlink, Name: "a/b", Linkname: ".."},
			{Typeflag: tar.TypeSymlink, Name: "l", Linkname: "a/b/../../x"},
		},
		"two links in one directory": {
			{Typeflag: tar.TypeDir, Name: "a/", Mode: 0o755},
			{Typeflag: tar.TypeSymlink, Name: "a/p", Linkname: ".."},
			{Typeflag: tar.TypeSymlink, Name: "a/q", Linkname: "p/.."},
		},
	} {
		dir := filepath.Join(t.TempDir(), "dest")
		_ = os.Mkdir(dir, 0o755)
		if _, err := extractor.extractArchive(ctx, tarOf(t, entries...), dir); err == nil || !strings.Contains(err.Error(), "resolves outside") {
			t.Errorf("%s: extraction = %v", name, err)
		}
	}
	// Chained links that stay inside are kept.
	inside := t.TempDir()
	if _, err := extractor.extractArchive(ctx, tarOf(t,
		&tar.Header{Typeflag: tar.TypeReg, Name: "d/e/f", Size: 1, Mode: 0o644},
		&tar.Header{Typeflag: tar.TypeSymlink, Name: "l1", Linkname: "d/e"},
		&tar.Header{Typeflag: tar.TypeSymlink, Name: "l2", Linkname: "l1/../e/f"},
		&tar.Header{Typeflag: tar.TypeSymlink, Name: "dangling", Linkname: "l1/missing/x"},
	), inside); err != nil {
		t.Fatalf("links inside: %v", err)
	}

	// Entry limits are checked during extraction.
	extractor.fileLimit, extractor.totalLimit = 10, 15
	var le *LimitError
	if _, err := extractor.extractArchive(ctx, tarOf(t, &tar.Header{Typeflag: tar.TypeReg, Name: "big", Size: 11, Mode: 0o644}), t.TempDir()); !errors.As(err, &le) {
		t.Fatalf("file limit: %v", err)
	}
	if _, err := extractor.extractArchive(ctx, tarOf(t,
		&tar.Header{Typeflag: tar.TypeReg, Name: "a", Size: 8, Mode: 0o644},
		&tar.Header{Typeflag: tar.TypeReg, Name: "b", Size: 8, Mode: 0o644},
	), t.TempDir()); !errors.As(err, &le) || le.Total != 16 {
		t.Fatalf("total limit: %v", err)
	}
}

// TestExtractValidArchive extracts an archive of a directory, a regular file,
// a hard link, a symbolic link and a FIFO. The symbolic link is created only
// when the destination supports it; a host that denies symbolic links must
// keep the other entries and report one warning for the link.
func TestExtractValidArchive(t *testing.T) {
	t.Parallel()

	entries := func() io.Reader {
		return tarOf(t,
			&tar.Header{Typeflag: tar.TypeDir, Name: "./", Mode: 0o755},
			&tar.Header{Typeflag: tar.TypeReg, Name: "./a/f", Size: 3, Mode: 0o644},
			&tar.Header{Typeflag: tar.TypeLink, Name: "./a/g", Linkname: "./a/f"},
			&tar.Header{Typeflag: tar.TypeSymlink, Name: "./a/l", Linkname: "f"},
			&tar.Header{Typeflag: tar.TypeFifo, Name: "./fifo"},
		)
	}
	const fifoWarning = "fifo: skipped an archive entry of an unsupported type"

	t.Run("symlinks available", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		if err := os.Symlink("probe-target", filepath.Join(dir, "probe")); err != nil {
			t.Skipf("this destination does not support symbolic links: %v", err)
		}
		if err := os.Remove(filepath.Join(dir, "probe")); err != nil {
			t.Fatal(err)
		}
		extractor := archiveExtractor{fileLimit: 100, totalLimit: 1000, link: (*os.Root).Link}
		st, err := extractor.extractArchive(t.Context(), entries(), dir)
		if err != nil || st.files != 3 || !slices.Equal(st.warnings, []string{fifoWarning}) {
			t.Fatalf("valid archive: %+v %v", st, err)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, "a/g")); string(b) != "xxx" {
			t.Fatal("hard link content")
		}
		if target, err := os.Readlink(filepath.Join(dir, "a/l")); err != nil || target != "f" {
			t.Fatalf("symbolic link = %q, %v", target, err)
		}
	})

	t.Run("symlinks unavailable", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		extractor := archiveExtractor{
			fileLimit: 100, totalLimit: 1000, link: (*os.Root).Link,
			symlink: func(*os.Root, string, string) error { return os.ErrPermission },
		}
		st, err := extractor.extractArchive(t.Context(), entries(), dir)
		// The denied symbolic link is the only entry that is not counted.
		if err != nil || st.files != 2 ||
			!slices.Equal(st.warnings, []string{"a/l: the symbolic link could not be created", fifoWarning}) {
			t.Fatalf("valid archive without symbolic links: %+v %v", st, err)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, "a/g")); string(b) != "xxx" {
			t.Fatal("hard link content")
		}
		if _, err := os.Lstat(filepath.Join(dir, "a/l")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("failed symbolic link creation left an entry: %v", err)
		}
	})
}

func TestExtractHardLinkLimits(t *testing.T) {
	t.Parallel()
	extractor := archiveExtractor{fileLimit: 8, totalLimit: 12}
	st := &extractStats{bytes: 4}
	called := false
	write := func() error {
		called = true
		return nil
	}
	var limit *LimitError
	err := extractor.writeFile(st, "copy", 9, write)
	if !errors.As(err, &limit) || !slices.Equal(limit.Paths, []PathSize{{Path: "copy", Size: 9}}) || called || st.bytes != 4 {
		t.Fatalf("per-file limit: error = %v, writer called = %t, bytes = %d", err, called, st.bytes)
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("source", []byte("too large"), 0o644); err != nil {
		t.Fatal(err)
	}
	err = extractor.copyFile(t.Context(), root, st, "source", "copy")
	if !errors.As(err, &limit) || !slices.Equal(limit.Paths, []PathSize{{Path: "copy", Size: 9}}) || st.bytes != 4 {
		t.Fatalf("fallback per-file limit: error = %v, bytes = %d", err, st.bytes)
	}
	if _, err := root.Stat("copy"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("rejected copy exists: stat error = %v", err)
	}
	err = extractor.writeFile(st, "copy", 8, func() error { return fs.ErrPermission })
	if !errors.Is(err, fs.ErrPermission) || st.bytes != 4 {
		t.Fatalf("write failure: error = %v, bytes = %d", err, st.bytes)
	}
	err = extractor.writeFile(st, "copy", 8, write)
	if err != nil || !called || st.bytes != 12 {
		t.Fatalf("exact limit: error = %v, writer called = %t, bytes = %d", err, called, st.bytes)
	}
	called = false
	err = extractor.writeFile(st, "next-copy", 1, write)
	if !errors.As(err, &limit) || limit.Total != 13 || called || st.bytes != 12 {
		t.Fatalf("total limit: error = %v, writer called = %t, bytes = %d", err, called, st.bytes)
	}
}
