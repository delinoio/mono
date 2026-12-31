// SPDX-License-Identifier: Apache-2.0

package fsutil

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCopyTreeAndTarRoundTrip(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	src := t.TempDir()
	name := strings.Repeat("f", 110) // A long name requires a PAX header.
	if err := os.MkdirAll(filepath.Join(src, "a", "b"), 0o755); err != nil {
		t.Fatalf("create fixture directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(src, "a", "b", name), []byte("hello"), 0o640); err != nil {
		t.Fatalf("write fixture file: %v", err)
	}
	if err := os.Symlink(filepath.Join("b", name), filepath.Join(src, "a", "link")); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	dst := filepath.Join(t.TempDir(), "copy")
	if err := CopyTreeContext(context.Background(), src, dst); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dst, "a", "link"))
	if err != nil {
		t.Fatalf("read copied link: %v", err)
	}
	if string(b) != "hello" {
		t.Fatalf("copy: %q", b)
	}
	if n, _ := TreeSizeContext(context.Background(), dst); n != 5 {
		t.Fatalf("size %d", n)
	}
	var buf bytes.Buffer
	if err := WriteTarContext(context.Background(), &buf, src); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	if err := ReadTarContext(context.Background(), &buf, out); err != nil {
		t.Fatal(err)
	}
	b, err = os.ReadFile(filepath.Join(out, "a", "link"))
	if err != nil {
		t.Fatalf("read extracted file: %v", err)
	}
	if string(b) != "hello" {
		t.Fatalf("tar: %q", b)
	}
}

func TestCopyTreePreservesSymlinkTypes(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	src := t.TempDir()
	const content = "hello"
	for _, dir := range []string{"z-dir", "missing-dir"} {
		if err := os.Mkdir(filepath.Join(src, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{filepath.Join("z-dir", "data"), "z-file"} {
		if err := os.WriteFile(filepath.Join(src, file), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	links := []struct {
		name   string
		target string
	}{
		{"a-dir", "z-dir"},
		{"b-file", "z-file"},
		{"c-dangling-dir", "missing-dir"},
		{"d-dangling-file", "missing-file"},
	}
	for _, link := range links {
		if err := os.Symlink(link.target, filepath.Join(src, link.name)); err != nil {
			t.Fatal(err)
		}
	}
	// Create the directory link while its target exists so Windows records
	// it as a directory link. Remove the target before copying the tree.
	if err := os.Remove(filepath.Join(src, "missing-dir")); err != nil {
		t.Fatal(err)
	}

	for _, length := range []string{"short", "long"} {
		t.Run(length, func(t *testing.T) {
			parent := t.TempDir()
			if length == "long" {
				parent = filepath.Join(parent, strings.Repeat("a", 130), strings.Repeat("b", 130))
			}
			dst := filepath.Join(parent, "copy")
			if err := CopyTreeContext(context.Background(), src, dst); err != nil {
				t.Fatal(err)
			}
			for _, link := range links {
				got, err := os.Readlink(filepath.Join(dst, link.name))
				if err != nil || got != link.target {
					t.Errorf("readlink %s = %q, %v, want %q", link.name, got, err, link.target)
				}
			}
			for _, name := range []string{"c-dangling-dir", "d-dangling-file"} {
				if _, err := os.Stat(filepath.Join(dst, name)); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("stat %s = %v, want ErrNotExist", name, err)
				}
			}
			// Create both missing targets after the copy to check the link types.
			if err := os.Mkdir(filepath.Join(dst, "missing-dir"), 0o755); err != nil {
				t.Fatal(err)
			}
			for _, file := range []string{filepath.Join("missing-dir", "data"), "missing-file"} {
				if err := os.WriteFile(filepath.Join(dst, file), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for _, file := range []string{filepath.Join("a-dir", "data"), "b-file", filepath.Join("c-dangling-dir", "data"), "d-dangling-file"} {
				got, err := os.ReadFile(filepath.Join(dst, file))
				if err != nil || string(got) != content {
					t.Errorf("read %s = %q, %v, want %q", file, got, err, content)
				}
			}
		})
	}
}

// errAfterContext reports context.Canceled from its Err method after the
// first left calls, so a test cancels a copy at a fixed Err call without
// timing. calls counts every Err call, including the ones that report the
// cancellation.
type errAfterContext struct {
	context.Context
	left  int
	calls int
}

func (c *errAfterContext) Err() error {
	c.calls++
	if c.left <= 0 {
		return context.Canceled
	}
	c.left--
	return nil
}

// assertEntries fails the test unless the directory dir holds exactly the
// named entries.
func assertEntries(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	got := make([]string, 0, len(entries))
	for _, entry := range entries {
		got = append(got, entry.Name())
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("entries of %s = %v; want %v", dir, got, want)
	}
}

func TestCopyTreeContextStopsWhenCanceledAfterWalk(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The walk callback checks the context once for the root and once for
	// each of "a" and "a/b". Cancel at the first Err call after the walk
	// callback of the last entry, so only the check after the walk can stop
	// the copy; a context canceled there must not end the copy with nil.
	const walkCalls = 3
	dst := filepath.Join(t.TempDir(), "copy")
	ctx := &errAfterContext{Context: context.Background(), left: walkCalls}
	if err := CopyTreeContext(ctx, src, dst); !errors.Is(err, context.Canceled) {
		t.Fatalf("CopyTreeContext error = %v; want context.Canceled", err)
	}
	if ctx.calls <= walkCalls {
		t.Fatalf("CopyTreeContext made %d Err calls; want a check after the walk", ctx.calls)
	}
}

// checkStoppedInsideFile reports why dst is not the state of a copy that
// stopped inside the file name: dst holds exactly one regular file name that
// is shorter than its source of fullSize bytes. An error that wraps an
// inspection failure (the destination or the file cannot be read) is
// different from the error of a wrong state, so a test cannot take a failed
// inspection for the cancellation at the intended entry.
func checkStoppedInsideFile(dst, name string, fullSize int64) error {
	entries, err := os.ReadDir(dst)
	if err != nil {
		return fmt.Errorf("inspect destination: %w", err)
	}
	if len(entries) != 1 || entries[0].Name() != name {
		got := make([]string, 0, len(entries))
		for _, entry := range entries {
			got = append(got, entry.Name())
		}
		return fmt.Errorf("destination holds %v; want only the partial %q", got, name)
	}
	info, err := os.Stat(filepath.Join(dst, name))
	if err != nil {
		return fmt.Errorf("inspect %q: %w", name, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%q is %v; want a regular file", name, info.Mode().Type())
	}
	if info.Size() >= fullSize {
		return fmt.Errorf("%q has %d bytes of %d; the copy finished the file", name, info.Size(), fullSize)
	}
	return nil
}

func TestCheckStoppedInsideFile(t *testing.T) {
	t.Parallel()
	const full = 5
	dstWith := func(t *testing.T, files map[string]string) string {
		t.Helper()
		dst := t.TempDir()
		for name, content := range files {
			if err := os.WriteFile(filepath.Join(dst, name), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return dst
	}
	t.Run("accepts an empty and a partial file", func(t *testing.T) {
		t.Parallel()
		for _, content := range []string{"", "al"} {
			if err := checkStoppedInsideFile(dstWith(t, map[string]string{"a": content}), "a", full); err != nil {
				t.Errorf("content %q: %v", content, err)
			}
		}
	})
	t.Run("rejects an empty destination", func(t *testing.T) {
		t.Parallel()
		if err := checkStoppedInsideFile(t.TempDir(), "a", full); err == nil {
			t.Fatal("accepted an empty destination")
		}
	})
	t.Run("rejects another or an extra entry", func(t *testing.T) {
		t.Parallel()
		if err := checkStoppedInsideFile(dstWith(t, map[string]string{"b": ""}), "a", full); err == nil {
			t.Error("accepted a destination without a")
		}
		if err := checkStoppedInsideFile(dstWith(t, map[string]string{"a": "", "b": ""}), "a", full); err == nil {
			t.Error("accepted a destination with b after a")
		}
	})
	t.Run("rejects a finished file", func(t *testing.T) {
		t.Parallel()
		if err := checkStoppedInsideFile(dstWith(t, map[string]string{"a": "alpha"}), "a", full); err == nil {
			t.Fatal("accepted a completely copied file")
		}
	})
	t.Run("reports a missing destination as an inspection failure", func(t *testing.T) {
		t.Parallel()
		err := checkStoppedInsideFile(filepath.Join(t.TempDir(), "missing"), "a", full)
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("error = %v; want one that wraps fs.ErrNotExist", err)
		}
		if errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v; an inspection failure must not look like a cancellation", err)
		}
	})
}

func TestCopyTreeContextStopsWhenCanceled(t *testing.T) {
	t.Parallel()
	const content = "alpha"
	const perm = 0o640
	src := t.TempDir()
	for _, name := range []string{"a", "b", "c", "d"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(content), perm); err != nil {
			t.Fatal(err)
		}
	}

	// The copy of the root and the file "a" makes these Err calls: the walk
	// callback of the root, the walk callback of "a" and every read of the
	// content of "a". Count the reads with a probe copy of "a" instead of
	// hard-coding them, so the test follows the buffer size of the copy.
	const walkCallsOfRootAndA = 2
	probe := &errAfterContext{Context: context.Background(), left: 1 << 20}
	if err := copyFile(probe, filepath.Join(src, "a"), filepath.Join(t.TempDir(), "probe"), perm, nil); err != nil {
		t.Fatal(err)
	}
	if probe.calls == 0 {
		t.Fatal("copy of a file made no Err call while it read the content")
	}
	callsOfRootAndA := walkCallsOfRootAndA + probe.calls

	t.Run("between entries", func(t *testing.T) {
		// The first Err call after the copy of "a" is the walk callback of
		// "b", so only the entry check can stop the copy there.
		dst := filepath.Join(t.TempDir(), "copy")
		err := CopyTreeContext(&errAfterContext{Context: context.Background(), left: callsOfRootAndA}, src, dst)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("CopyTreeContext error = %v; want context.Canceled", err)
		}
		got, err := os.ReadFile(filepath.Join(dst, "a"))
		if err != nil || string(got) != content {
			t.Fatalf("read a = %q, %v; want %q", got, err, content)
		}
		if runtime.GOOS != "windows" {
			info, err := os.Stat(filepath.Join(dst, "a"))
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != perm {
				t.Fatalf("mode of a = %v; want %v", info.Mode().Perm(), fs.FileMode(perm))
			}
		}
		assertEntries(t, dst, "a")
	})

	t.Run("during a file", func(t *testing.T) {
		// The root and the walk callback of "a" pass; the first read of the
		// content of "a" sees the cancellation, so no later entry is visited.
		dst := filepath.Join(t.TempDir(), "copy")
		err := CopyTreeContext(&errAfterContext{Context: context.Background(), left: walkCallsOfRootAndA}, src, dst)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("CopyTreeContext error = %v; want context.Canceled", err)
		}
		// copyFile creates "a" before its first read, so the stop leaves a
		// partial "a" and nothing else. An empty or missing destination
		// would mean that the copy stopped at another entry.
		if err := checkStoppedInsideFile(dst, "a", int64(len(content))); err != nil {
			t.Fatal(err)
		}
	})

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := CopyTreeContext(canceled, src, filepath.Join(t.TempDir(), "none")); !errors.Is(err, context.Canceled) {
		t.Fatalf("CopyTreeContext with a canceled context = %v; want context.Canceled", err)
	}

	// An uncanceled context copies the whole tree.
	full := filepath.Join(t.TempDir(), "full")
	if err := CopyTreeContext(context.Background(), src, full); err != nil {
		t.Fatal(err)
	}
	n, err := TreeSizeContext(context.Background(), full)
	if err != nil {
		t.Fatalf("TreeSizeContext(%s): %v", full, err)
	}
	if n != 4*int64(len(content)) {
		t.Fatalf("size %d; want %d", n, 4*len(content))
	}
	assertEntries(t, full, "a", "b", "c", "d")
}

func TestReadTarRejectsEscapes(t *testing.T) {
	t.Parallel()
	for _, hdr := range []*tar.Header{
		{Name: "../evil", Typeflag: tar.TypeReg, Mode: 0o644},
		{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "../../x"},
		{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "//server/share"},
		{Name: "link", Typeflag: tar.TypeSymlink, Linkname: ""},
	} {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		tw.WriteHeader(hdr)
		tw.Close()
		if err := ReadTarContext(context.Background(), &buf, t.TempDir()); err == nil {
			t.Errorf("accepted %+v", hdr)
		}
	}
}

// tarEntry is one entry of a hand-built test archive.
type tarEntry struct {
	hdr  tar.Header
	data string
}

func buildTar(t *testing.T, entries []tarEntry) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		hdr := e.hdr
		hdr.Size = int64(len(e.data))
		if err := tw.WriteHeader(&hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf
}

// requireSymlinks skips the test when the platform or the account cannot
// create symbolic links, for example Windows without the symbolic link
// privilege.
func requireSymlinks(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Symlink("target", filepath.Join(dir, "probe")); err != nil {
		t.Skipf("symbolic links are not available: %v", err)
	}
}

func TestReadTarRejectsChainedSymlinkEscape(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	parent := t.TempDir()
	dir := filepath.Join(parent, "restore")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Each link target passes the lexical check on its own, but together
	// the links resolve to the parent of the restore root.
	buf := buildTar(t, []tarEntry{
		{hdr: tar.Header{Name: "a", Typeflag: tar.TypeDir, Mode: 0o755}},
		{hdr: tar.Header{Name: "a/b", Typeflag: tar.TypeSymlink, Linkname: ".."}},
		{hdr: tar.Header{Name: "l2", Typeflag: tar.TypeSymlink, Linkname: "a/b/.."}},
		{hdr: tar.Header{Name: "l2/evil", Typeflag: tar.TypeReg, Mode: 0o644}, data: "pwned"},
	})
	err := ReadTarContext(context.Background(), buf, dir)
	if runtime.GOOS == "windows" {
		// Windows removes ".." elements lexically before it follows a link,
		// and os.Root does the same there, so "a/b/.." is "a" and the file
		// is "a/evil" inside the root. ReadTarContext may accept the archive, but
		// then the file must be inside the root.
		if err == nil {
			if b, err := os.ReadFile(filepath.Join(dir, "a", "evil")); err != nil || string(b) != "pwned" {
				t.Fatalf("accepted the archive, but a/evil is not the file in the root: %q, %v", b, err)
			}
		}
	} else if err == nil {
		// On other systems the link "a/b" is resolved first, so "a/b/.."
		// is the parent of the root.
		t.Fatal("accepted a chained symbolic link escape")
	}
	if _, err := os.Lstat(filepath.Join(parent, "evil")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file written outside the restore root: %v", err)
	}
}

func TestReadTarRejectsDirectoryBelowEscapingLink(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	parent := t.TempDir()
	dir := filepath.Join(parent, "restore")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	buf := buildTar(t, []tarEntry{
		{hdr: tar.Header{Name: "a", Typeflag: tar.TypeDir, Mode: 0o755}},
		{hdr: tar.Header{Name: "a/b", Typeflag: tar.TypeSymlink, Linkname: ".."}},
		{hdr: tar.Header{Name: "l2", Typeflag: tar.TypeSymlink, Linkname: "a/b/.."}},
		{hdr: tar.Header{Name: "l2/created", Typeflag: tar.TypeDir, Mode: 0o755}},
	})
	err := ReadTarContext(context.Background(), buf, dir)
	if runtime.GOOS == "windows" {
		// Windows removes ".." elements lexically before it follows a link,
		// and os.Root does the same there, so "a/b/.." is "a" and the
		// directory is "a/created" inside the root. ReadTarContext may accept the
		// archive, but then the directory must be inside the root.
		if err == nil {
			if info, err := os.Lstat(filepath.Join(dir, "a", "created")); err != nil || !info.IsDir() {
				t.Fatalf("accepted the archive, but a/created is not a directory in the root: %v", err)
			}
		}
	} else if err == nil {
		// On other systems the link "a/b" is resolved first, so "a/b/.."
		// is the parent of the root.
		t.Fatal("accepted a directory below an escaping symbolic link")
	}
	if _, err := os.Lstat(filepath.Join(parent, "created")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("directory created outside the restore root: %v", err)
	}
}

// restoreBelowSecret returns a restore directory below a parent that holds
// secret.txt, so a link that escapes the restore root has something to reach.
func restoreBelowSecret(t *testing.T) (parent, dir string) {
	t.Helper()
	parent = t.TempDir()
	if err := os.WriteFile(filepath.Join(parent, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(parent, "restore")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return parent, dir
}

// requireNothingOutside fails when the parent directory holds anything but
// secret.txt and the restore directory.
func requireNothingOutside(t *testing.T, parent string) {
	t.Helper()
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "secret.txt" && e.Name() != "restore" {
			t.Errorf("entry created outside the restore root: %s", e.Name())
		}
	}
}

// requireLinkInside fails when the symbolic link name below dir resolves to
// the parent of dir or to secret.txt in it. It asks the operating system
// through os.Stat and compares file identities, because filepath.EvalSymlinks
// follows ".." after a link as the parent of the link destination, which
// Windows does not do for the links of these tests. A link that resolves to
// nothing passes.
func requireLinkInside(t *testing.T, dir, name string) {
	t.Helper()
	info, err := os.Stat(filepath.Join(dir, name))
	if err != nil {
		// The operating system could not resolve the link, so it does not
		// reach anything outside the root.
		return
	}
	parent := filepath.Dir(dir)
	for _, outside := range []string{parent, filepath.Join(parent, "secret.txt")} {
		outsideInfo, err := os.Stat(outside)
		if err != nil {
			t.Fatal(err)
		}
		if os.SameFile(info, outsideInfo) {
			t.Fatalf("link %s resolves outside the root: it is %s", name, outside)
		}
	}
}

func TestRecoverStatReturnsPanicAsError(t *testing.T) {
	t.Parallel()
	_, err := recoverStat(func() (fs.FileInfo, error) {
		var parts []string
		_ = parts[1] // index out of range, like os.doInRoot on Windows
		return nil, nil
	})
	if !errors.Is(err, ErrTarRootPanic) {
		t.Fatalf("panic not returned as ErrTarRootPanic: %v", err)
	}
	if !strings.Contains(err.Error(), "index out of range") {
		t.Fatalf("error lost the panic value: %v", err)
	}
}

func TestReadTarStopsOnRootLinkPanic(t *testing.T) {
	t.Parallel()
	archive := buildTar(t, []tarEntry{
		{hdr: tar.Header{Name: "first", Typeflag: tar.TypeReg, Mode: 0o600}, data: "contents"},
		{hdr: tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "first"}},
		{hdr: tar.Header{Name: "later", Typeflag: tar.TypeReg, Mode: 0o600}},
	})
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	const detail = "simulated filesystem panic"
	err = readTarIntoRoot(t.Context(), archive, root, func(target, name string) error {
		if target != "first" || name != "link" {
			t.Fatalf("Symlink(%q, %q), want Symlink(first, link)", target, name)
		}
		if runtime.GOOS == "windows" {
			panic(detail)
		}
		// Other platforms receive the same error from the simulated operation.
		return fmt.Errorf("%w: %s", ErrTarRootPanic, detail)
	}, nil)
	if !errors.Is(err, ErrTarRootPanic) || !strings.Contains(err.Error(), detail) {
		t.Fatalf("readTarIntoRoot error = %v, want ErrTarRootPanic with detail", err)
	}
	if data, err := root.ReadFile("first"); err != nil || string(data) != "contents" {
		t.Fatalf("first entry = %q, %v", data, err)
	}
	if _, err := root.Stat("later"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("later entry should be absent: %v", err)
	}
}

func TestRecoverStatKeepsStatResult(t *testing.T) {
	t.Parallel()
	want := fs.ErrNotExist
	if _, err := recoverStat(func() (fs.FileInfo, error) { return nil, want }); !errors.Is(err, want) {
		t.Fatalf("error changed: %v", err)
	}
	wantInfo, err := os.Stat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if info, err := recoverStat(func() (fs.FileInfo, error) { return wantInfo, nil }); info != wantInfo || err != nil {
		t.Fatalf("recoverStat = %v, %v; want %v, nil", info, err, wantInfo)
	}
}

func TestReadTarRejectsChainedLinkWithNothingWrittenThroughIt(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	parent, dir := restoreBelowSecret(t)
	// "b" passes the lexical check, because "a/.." cleans to ".", but "a"
	// is a link to the root, so the file system resolves "a/.." to the
	// parent of the root.
	buf := buildTar(t, []tarEntry{
		{hdr: tar.Header{Name: "a", Typeflag: tar.TypeSymlink, Linkname: "."}},
		{hdr: tar.Header{Name: "b", Typeflag: tar.TypeSymlink, Linkname: "a/.."}},
	})
	err := ReadTarContext(context.Background(), buf, dir)
	if runtime.GOOS == "windows" {
		// Windows removes ".." elements lexically before it follows a
		// link, so "a/.." is the root. ReadTarContext may accept the archive, but
		// then "b" must resolve inside the root.
		if err == nil {
			requireLinkInside(t, dir, "b")
		}
	} else if err == nil {
		t.Fatal("accepted a symbolic link that resolves outside the root through an earlier link")
	}
	requireNothingOutside(t, parent)
}

func TestReadTarRejectsChainedLinkVariants(t *testing.T) {
	t.Parallel()
	deep := strings.Repeat("a/", 25) + strings.Repeat("../", 25)
	tests := []struct {
		name    string
		entries []tarEntry
		links   []string
	}{
		{
			name: "link to a directory with a dot-dot suffix",
			entries: []tarEntry{
				{hdr: tar.Header{Name: "sub", Typeflag: tar.TypeDir, Mode: 0o755}},
				{hdr: tar.Header{Name: "a", Typeflag: tar.TypeSymlink, Linkname: "sub/.."}},
				{hdr: tar.Header{Name: "b", Typeflag: tar.TypeSymlink, Linkname: "a/.."}},
			},
			links: []string{"a", "b"},
		},
		{
			name: "link below a directory that climbs",
			entries: []tarEntry{
				{hdr: tar.Header{Name: "d", Typeflag: tar.TypeDir, Mode: 0o755}},
				{hdr: tar.Header{Name: "d/up", Typeflag: tar.TypeSymlink, Linkname: ".."}},
				{hdr: tar.Header{Name: "d/x", Typeflag: tar.TypeSymlink, Linkname: "up/.."}},
			},
			links: []string{"d/up", "d/x"},
		},
		{
			name: "dot-dot after a repeated link",
			entries: []tarEntry{
				{hdr: tar.Header{Name: "a", Typeflag: tar.TypeSymlink, Linkname: "."}},
				{hdr: tar.Header{Name: "b", Typeflag: tar.TypeSymlink, Linkname: "a/a/../.."}},
			},
			links: []string{"a", "b"},
		},
		{
			name: "deep chain that reaches the parent",
			entries: []tarEntry{
				{hdr: tar.Header{Name: "a", Typeflag: tar.TypeSymlink, Linkname: "."}},
				{hdr: tar.Header{Name: "disk.ext4", Typeflag: tar.TypeSymlink, Linkname: deep + "secret.txt"}},
			},
			links: []string{"a", "disk.ext4"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requireSymlinks(t)
			parent, dir := restoreBelowSecret(t)
			err := ReadTarContext(context.Background(), buildTar(t, tt.entries), dir)
			if runtime.GOOS == "windows" {
				// Windows cleans ".." lexically, so these links stay in
				// the root. ReadTarContext may accept the archive, but then no
				// link may resolve outside the root.
				if err == nil {
					for _, name := range tt.links {
						requireLinkInside(t, dir, filepath.FromSlash(name))
					}
				}
			} else if err == nil {
				t.Fatal("accepted a symbolic link that resolves outside the root")
			}
			requireNothingOutside(t, parent)
		})
	}
}

func TestReadTarRejectsLinkThatLaterBecomesChained(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	parent, dir := restoreBelowSecret(t)
	// "missing" does not exist when "b" is created, so a check at creation
	// time accepts "b". The next entry turns "missing" into a link to the
	// root, and then "b" resolves to the parent of the root.
	buf := buildTar(t, []tarEntry{
		{hdr: tar.Header{Name: "b", Typeflag: tar.TypeSymlink, Linkname: "missing/.."}},
		{hdr: tar.Header{Name: "missing", Typeflag: tar.TypeSymlink, Linkname: "."}},
	})
	err := ReadTarContext(context.Background(), buf, dir)
	if runtime.GOOS == "windows" {
		// Windows cleans ".." lexically, so "missing/.." is the root.
		if err == nil {
			requireLinkInside(t, dir, "b")
		}
	} else if err == nil {
		t.Fatal("accepted a link that resolves outside the root after a later entry")
	}
	requireNothingOutside(t, parent)
}

func TestReadTarAcceptsChainedLinkInsideTheRoot(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	parent, dir := restoreBelowSecret(t)
	// "a/.." is the root here, because "a" is a link to the directory "sub"
	// below the root.
	buf := buildTar(t, []tarEntry{
		{hdr: tar.Header{Name: "sub", Typeflag: tar.TypeDir, Mode: 0o755}},
		{hdr: tar.Header{Name: "a", Typeflag: tar.TypeSymlink, Linkname: "sub"}},
		{hdr: tar.Header{Name: "b", Typeflag: tar.TypeSymlink, Linkname: "a/.."}},
	})
	if err := ReadTarContext(context.Background(), buf, dir); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"a": "sub", "b": "a/.."} {
		got, err := os.Readlink(filepath.Join(dir, name))
		if err != nil || filepath.ToSlash(got) != want {
			t.Errorf("Readlink(%s) = %q, %v; want %q", name, got, err, want)
		}
	}
	requireLinkInside(t, dir, "b")
	requireNothingOutside(t, parent)
}

func TestReadTarAcceptsLinkThroughARegularFile(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	dir := t.TempDir()
	// A link below a regular file resolves to nothing and stays allowed
	// like a dangling link.
	buf := buildTar(t, []tarEntry{
		{hdr: tar.Header{Name: "f", Typeflag: tar.TypeReg, Mode: 0o644}, data: "x"},
		{hdr: tar.Header{Name: "l", Typeflag: tar.TypeSymlink, Linkname: "f/x"}},
	})
	if err := ReadTarContext(context.Background(), buf, dir); err != nil {
		t.Fatal(err)
	}
}

func TestReadTarAcceptsConfinedLinks(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	dir := t.TempDir()
	buf := buildTar(t, []tarEntry{
		{hdr: tar.Header{Name: "real", Typeflag: tar.TypeDir, Mode: 0o755}},
		{hdr: tar.Header{Name: "real/f", Typeflag: tar.TypeReg, Mode: 0o640}, data: "hello"},
		// A link to an in-root directory with no entry below it.
		{hdr: tar.Header{Name: "dirlink", Typeflag: tar.TypeSymlink, Linkname: "real"}},
		// A link that climbs and descends but stays inside the root.
		{hdr: tar.Header{Name: "real/up", Typeflag: tar.TypeSymlink, Linkname: "../real/f"}},
		// A dangling in-root link is allowed.
		{hdr: tar.Header{Name: "dangling", Typeflag: tar.TypeSymlink, Linkname: "missing"}},
	})
	if err := ReadTarContext(context.Background(), buf, dir); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "dirlink", "f")); err != nil || string(b) != "hello" {
		t.Fatalf("dirlink: %q, %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "real", "up")); err != nil || string(b) != "hello" {
		t.Fatalf("up: %q, %v", b, err)
	}
	if got, err := os.Readlink(filepath.Join(dir, "dangling")); err != nil || got != "missing" {
		t.Fatalf("dangling: %q, %v", got, err)
	}
}

func TestTarRoundTripDirectoryLinkOrder(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	src := t.TempDir()
	const targetDir = "m-target"
	if err := os.Mkdir(filepath.Join(src, targetDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, targetDir, "data"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	// WriteTarContext sorts entries by name. Exercise links on both sides of
	// m-target and a chain in which both links precede the directory.
	for _, link := range []struct{ name, target string }{
		{"a-dir", targetDir},
		{"b-chain", "a-dir"},
		{"c-file", filepath.Join(targetDir, "data")},
		{"d-dangling", "missing"},
		{"z-dir", targetDir},
	} {
		if err := os.Symlink(link.target, filepath.Join(src, link.name)); err != nil {
			t.Fatalf("create %s: %v", link.name, err)
		}
	}

	var archive bytes.Buffer
	if err := WriteTarContext(context.Background(), &archive, src); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := ReadTarContext(context.Background(), &archive, dst); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"a-dir/data", "b-chain/data", "c-file", "z-dir/data"} {
		if data, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(path))); err != nil || string(data) != "hello" {
			t.Errorf("read through %s = %q, %v; want hello", path, data, err)
		}
	}
	if target, err := os.Readlink(filepath.Join(dst, "d-dangling")); err != nil || target != "missing" {
		t.Errorf("dangling link target = %q, %v; want missing", target, err)
	}
}

func TestReadTarRejectsAbsoluteLookingLink(t *testing.T) {
	t.Parallel()
	for _, link := range []string{"/etc", "/etc/passwd", "a/../../x", "//server/share/x"} {
		buf := buildTar(t, []tarEntry{
			{hdr: tar.Header{Name: "l", Typeflag: tar.TypeSymlink, Linkname: link}},
		})
		if err := ReadTarContext(context.Background(), buf, t.TempDir()); err == nil {
			t.Errorf("accepted link %q", link)
		}
	}
}

// windowsPathForms are tar names and link targets that are not local paths
// on Windows. On other systems a backslash and a colon are ordinary file
// name characters, so the same strings are local names there.
var windowsPathForms = []string{
	`\x`,
	`\etc\passwd`,
	`C:\x`,
	`C:x`,
	`C:/x`,
	`\\server\share`,
	`\\server\share\x`,
	`\\?\C:\x`,
	`a\..\..\x`,
}

func TestReadTarWindowsPathFormLinks(t *testing.T) {
	t.Parallel()
	for _, link := range windowsPathForms {
		t.Run(link, func(t *testing.T) {
			buf := buildTar(t, []tarEntry{
				{hdr: tar.Header{Name: "l", Typeflag: tar.TypeSymlink, Linkname: link}},
			})
			dir := t.TempDir()
			err := ReadTarContext(context.Background(), buf, dir)
			if runtime.GOOS == "windows" {
				// The check runs before the link is created, so this part
				// does not need the symbolic link privilege.
				if err == nil {
					t.Fatalf("accepted link %q", link)
				}
				return
			}
			requireSymlinks(t)
			if err != nil {
				t.Fatalf("rejected link %q, which is a local name on %s: %v", link, runtime.GOOS, err)
			}
			if got, err := os.Readlink(filepath.Join(dir, "l")); err != nil || got != link {
				t.Fatalf("link target %q, %v; want %q", got, err, link)
			}
		})
	}
}

func TestReadTarWindowsPathFormNames(t *testing.T) {
	t.Parallel()
	for _, name := range windowsPathForms {
		t.Run(name, func(t *testing.T) {
			buf := buildTar(t, []tarEntry{
				{hdr: tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644}, data: "x"},
			})
			parent := t.TempDir()
			dir := filepath.Join(parent, "restore")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			err := ReadTarContext(context.Background(), buf, dir)
			if runtime.GOOS == "windows" {
				if err == nil {
					t.Fatalf("accepted entry name %q", name)
				}
				return
			}
			if err != nil {
				t.Fatalf("rejected entry name %q, which is a local name on %s: %v", name, runtime.GOOS, err)
			}
			if b, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(b) != "x" {
				t.Fatalf("entry %q: %q, %v", name, b, err)
			}
		})
	}
}

func TestConfinedLinkTarget(t *testing.T) {
	t.Parallel()
	windows := runtime.GOOS == "windows"
	for _, tc := range []struct {
		name, link string
		want       bool
	}{
		{"l", "f", true},
		{"l", "a/b", true},
		{"a/l", "../f", true},
		{"a/b/l", "../../f", true},
		{"l", ".", true},
		{"l", "", false},
		{"l", "f\x00", false},
		{"l", "/etc", false},
		{"l", "/etc/passwd", false},
		{"l", "//server/share", false},
		{"l", "..", false},
		{"l", "../x", false},
		{"a/l", "../../x", false},
		{"l", "a/../../x", false},
		{"l", `\x`, !windows},
		{"l", `\etc\passwd`, !windows},
		{"l", `C:\x`, !windows},
		{"l", `C:x`, !windows},
		{"l", `C:/x`, !windows},
		{"l", `\\server\share`, !windows},
		{"l", `\\?\C:\x`, !windows},
		{"a/l", `..\..\x`, !windows},
		{"l", "NUL", !windows},
	} {
		if got := confinedLinkTarget(filepath.FromSlash(tc.name), tc.link); got != tc.want {
			t.Errorf("confinedLinkTarget(%q, %q) = %v, want %v", tc.name, tc.link, got, tc.want)
		}
	}
}

// cancelAfterWriter cancels the context after it accepted limit bytes and
// counts every byte that it accepts.
type cancelAfterWriter struct {
	cancel  context.CancelFunc
	limit   int64
	written int64
}

func (w *cancelAfterWriter) Write(p []byte) (int, error) {
	w.written += int64(len(p))
	if w.written >= w.limit {
		w.cancel()
	}
	return len(p), nil
}

func TestWriteTarContextRejectsFileSource(t *testing.T) {
	t.Parallel()
	src := filepath.Join(t.TempDir(), "disk")
	if err := os.WriteFile(src, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := WriteTarContext(context.Background(), &buf, src); err == nil {
		t.Fatal("WriteTarContext accepted a regular file source")
	}
	if buf.Len() != 0 {
		t.Fatalf("wrote %d bytes for a regular file source", buf.Len())
	}
}

func TestWriteTarContextRejectsUnimportableLinks(t *testing.T) {
	t.Parallel()
	for name, target := range map[string]string{
		"absolute":      "",
		"escaping":      filepath.Join("..", "outside"),
		"deep-escaping": filepath.Join("a", "..", "..", "outside"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src := t.TempDir()
			if err := os.WriteFile(filepath.Join(src, "data"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			if target == "" {
				// An absolute link to an ordinary file in the tree is still
				// rejected: the importer rejects every absolute target.
				target = filepath.Join(src, "data")
			}
			if err := os.Symlink(target, filepath.Join(src, "snap-link")); err != nil {
				t.Skipf("symbolic links are unavailable: %v", err)
			}
			var buf bytes.Buffer
			err := WriteTarContext(context.Background(), &buf, src)
			if err == nil {
				t.Fatal("WriteTarContext packed an unimportable link")
			}
			if !strings.Contains(err.Error(), `"snap-link"`) {
				t.Errorf("error %q does not name the entry", err)
			}
			if strings.Contains(err.Error(), target) || strings.Contains(err.Error(), "outside") {
				t.Errorf("error %q leaks the link target", err)
			}
		})
	}
}

func TestWriteTarContextKeepsConfinedLinks(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "dir", "data"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("dir", "data"), filepath.Join(src, "link")); err != nil {
		t.Skipf("symbolic links are unavailable: %v", err)
	}
	if err := os.Symlink(filepath.Join("..", "dir", "data"), filepath.Join(src, "dir", "up")); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := WriteTarContext(context.Background(), &buf, src); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "out")
	if err := os.Mkdir(dst, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ReadTarContext(context.Background(), &buf, dst); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"link", filepath.Join("dir", "up")} {
		if got, err := os.ReadFile(filepath.Join(dst, name)); err != nil || string(got) != "x" {
			t.Errorf("%s reads (%q, %v), want x", name, got, err)
		}
	}
}

func TestWriteTarContextPacksEmptyDirectory(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	if err := WriteTarContext(context.Background(), &buf, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	// A tar ends with two 512-byte zero blocks, even when it has no entries.
	if !bytes.Equal(buf.Bytes(), make([]byte, 1024)) {
		t.Fatalf("empty tar has %d bytes, want two zero blocks", buf.Len())
	}
}

// failingWriter accepts limit bytes, then fails every nonempty write with err.
type failingWriter struct {
	err     error
	limit   int
	written int
}

func (w *failingWriter) Write(p []byte) (int, error) {
	if len(p) > 0 && w.written >= w.limit {
		return 0, w.err
	}
	w.written += len(p)
	return len(p), nil
}

func TestWriteTarContextStopsDuringFinalization(t *testing.T) {
	t.Parallel()
	// An empty tree has no entry, so every byte of the stream comes from the
	// finalization: two 512-byte zero blocks.
	const block = 512
	t.Run("canceled after the first block", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		w := &cancelAfterWriter{cancel: cancel, limit: block}
		if err := WriteTarContext(ctx, w, t.TempDir()); !errors.Is(err, context.Canceled) {
			t.Fatalf("WriteTarContext error = %v, want context.Canceled", err)
		}
		if w.written != block {
			t.Fatalf("writer accepted %d bytes, want %d: the canceled pack wrote the next footer block", w.written, block)
		}
	})
	t.Run("canceled by the last write", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		w := &cancelAfterWriter{cancel: cancel, limit: 2 * block}
		if err := WriteTarContext(ctx, w, t.TempDir()); !errors.Is(err, context.Canceled) {
			t.Fatalf("WriteTarContext error = %v, want context.Canceled", err)
		}
	})
	t.Run("writer error stays the error", func(t *testing.T) {
		t.Parallel()
		errWrite := errors.New("write failed")
		w := &failingWriter{err: errWrite, limit: block}
		err := WriteTarContext(context.Background(), w, t.TempDir())
		if !errors.Is(err, errWrite) || errors.Is(err, context.Canceled) {
			t.Fatalf("WriteTarContext error = %v, want %v", err, errWrite)
		}
		if w.written != block {
			t.Fatalf("writer accepted %d bytes, want %d", w.written, block)
		}
	})
	t.Run("live context writes the whole footer", func(t *testing.T) {
		t.Parallel()
		w := &cancelAfterWriter{cancel: func() {}, limit: 1 << 30}
		if err := WriteTarContext(context.Background(), w, t.TempDir()); err != nil {
			t.Fatal(err)
		}
		if w.written != 2*block {
			t.Fatalf("writer accepted %d bytes, want %d", w.written, 2*block)
		}
	})
}

func TestWriteTarContextStopsInsideALargeFile(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	const size = 64 << 20
	f, err := os.Create(filepath.Join(src, "big"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	f.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := &cancelAfterWriter{cancel: cancel, limit: 1 << 20}
	if err := WriteTarContext(ctx, w, src); !errors.Is(err, context.Canceled) {
		t.Fatalf("WriteTarContext error = %v, want context.Canceled", err)
	}
	// The copy stops within a few chunks of the cancellation, far before
	// the end of the file.
	if w.written >= size/4 {
		t.Fatalf("wrote %d bytes after the cancellation at %d", w.written, w.limit)
	}
}

func TestWriteTarContextStopsBeforeTheFirstEntry(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "f"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write fixture file: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var buf bytes.Buffer
	if err := WriteTarContext(ctx, &buf, src); !errors.Is(err, context.Canceled) {
		t.Fatalf("WriteTarContext error = %v, want context.Canceled", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("wrote %d bytes for a cancelled context", buf.Len())
	}
}

func TestCopyContext(t *testing.T) {
	t.Parallel()
	const chunk = 32 << 10
	source := append(bytes.Repeat([]byte{1, 2, 3}, chunk), 4, 5, 6, 7, 8)
	t.Run("copies the full stream", func(t *testing.T) {
		var dst bytes.Buffer
		n, err := CopyContext(context.Background(), &dst, bytes.NewReader(source))
		if err != nil || n != int64(len(source)) || !bytes.Equal(dst.Bytes(), source) {
			t.Fatalf("copy returned (%d, %v) and wrote %d bytes, want the %d source bytes", n, err, dst.Len(), len(source))
		}
	})
	t.Run("canceled before reading", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var dst bytes.Buffer
		n, err := CopyContext(ctx, &dst, bytes.NewReader(source))
		if !errors.Is(err, context.Canceled) || n != 0 || dst.Len() != 0 {
			t.Fatalf("copy returned (%d, %v) and wrote %d bytes, want cancellation with no bytes written", n, err, dst.Len())
		}
	})
	t.Run("canceled during the first read", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		reader := io.MultiReader(bytes.NewReader(source[:chunk]), bytes.NewReader(source[chunk:]))
		src := &cancelAfterReader{r: reader, cancel: cancel, limit: chunk}
		var dst bytes.Buffer
		dst.Grow(chunk)
		n, err := CopyContext(ctx, &dst, src)
		if !errors.Is(err, context.Canceled) || n != chunk || !bytes.Equal(dst.Bytes(), source[:chunk]) {
			t.Fatalf("copy returned (%d, %v) and wrote %d bytes, want cancellation after copying the first %d bytes", n, err, dst.Len(), chunk)
		}
	})
}

// cancelAfterReader cancels the context after it served limit bytes of r.
type cancelAfterReader struct {
	r      io.Reader
	cancel context.CancelFunc
	limit  int64
	read   int64
}

func (c *cancelAfterReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.read += int64(n)
	if c.read >= c.limit {
		c.cancel()
	}
	return n, err
}

func TestReadTarContextStopsInsideALargeFile(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	const size = 64 << 20
	f, err := os.Create(filepath.Join(src, "big"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	f.Close()
	var archive bytes.Buffer
	if err := WriteTarContext(context.Background(), &archive, src); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &cancelAfterReader{r: &archive, cancel: cancel, limit: 1 << 20}
	dir := t.TempDir()
	if err := ReadTarContext(ctx, r, dir); !errors.Is(err, context.Canceled) {
		t.Fatalf("ReadTarContext error = %v, want context.Canceled", err)
	}
	if r.read >= size/4 {
		t.Fatalf("read %d bytes after the cancellation at %d", r.read, r.limit)
	}
	if info, err := os.Stat(filepath.Join(dir, "big")); err == nil && info.Size() >= size/4 {
		t.Fatalf("extracted %d bytes after the cancellation", info.Size())
	}
}

func TestReadTarContextStopsBeforeTheFirstEntry(t *testing.T) {
	t.Parallel()
	const fixtureName = "f"
	const fixtureContent = "x"
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, fixtureName), []byte(fixtureContent), 0o600); err != nil {
		t.Fatalf("write fixture file: %v", err)
	}
	var archive bytes.Buffer
	if err := WriteTarContext(context.Background(), &archive, src); err != nil {
		t.Fatal(err)
	}
	reader := tar.NewReader(bytes.NewReader(archive.Bytes()))
	header, err := reader.Next()
	if err != nil {
		t.Fatalf("read fixture tar header: %v", err)
	}
	if header.Name != fixtureName {
		t.Fatalf("fixture tar entry name = %q, want %q", header.Name, fixtureName)
	}
	content, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read fixture tar entry: %v", err)
	}
	if string(content) != fixtureContent {
		t.Fatalf("fixture tar entry content = %q, want %q", content, fixtureContent)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dir := t.TempDir()
	if err := ReadTarContext(ctx, &archive, dir); !errors.Is(err, context.Canceled) {
		t.Fatalf("ReadTarContext error = %v, want context.Canceled", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read extraction destination: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("extracted %d entries for a cancelled context", len(entries))
	}
}

func TestTarRoundTripKeepsLinks(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "d"), 0o755); err != nil {
		t.Fatalf("create fixture directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(src, "d", "f"), []byte("hello"), 0o640); err != nil {
		t.Fatalf("write fixture file: %v", err)
	}
	if err := os.Symlink("f", filepath.Join(src, "d", "l")); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	var archive, again bytes.Buffer
	if err := WriteTarContext(context.Background(), &archive, src); err != nil {
		t.Fatal(err)
	}
	if err := WriteTarContext(context.Background(), &again, src); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(archive.Bytes(), again.Bytes()) {
		t.Fatal("two packs of one tree wrote different streams")
	}
	out := t.TempDir()
	if err := ReadTarContext(context.Background(), &archive, out); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(out, "d", "l"))
	if err != nil {
		t.Fatalf("read extracted link: %v", err)
	}
	if string(b) != "hello" {
		t.Fatalf("extracted %q", b)
	}
}
