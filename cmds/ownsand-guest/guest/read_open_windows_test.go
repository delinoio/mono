// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// openHeld opens path with the given access and sharing modes and keeps the
// handle open until the test ends, like another application that uses the file.
func openHeld(t *testing.T, path string, access, share uint32) {
	t.Helper()
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, access, share, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("hold %q: %v", path, err)
	}
	t.Cleanup(func() { _ = windows.CloseHandle(h) })
}

func newTestReadManager(t *testing.T) *readManager {
	t.Helper()
	m, err := newReadManager(filepath.Join(t.TempDir(), "reads"), time.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func writeTestFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file.txt")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// A stable file stays readable while another application holds a handle with
// delete access that shares read, write and delete.
func TestOpenSourceSharesDelete(t *testing.T) {
	t.Parallel()
	path := writeTestFile(t, "hello")
	openHeld(t, path, windows.GENERIC_READ|windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
	in, err := openSource(path)
	if err != nil {
		t.Fatalf("openSource: %v", err)
	}
	defer in.Close()
	data, err := io.ReadAll(in)
	if err != nil || string(data) != "hello" {
		t.Fatalf("read content %q, error %v", data, err)
	}
	// The same file as the stat that precedes the open in makeSnapshot.
	before, err := statSource(path)
	if err != nil {
		t.Fatal(err)
	}
	inInfo, err := in.Stat()
	if err != nil || !os.SameFile(before, inInfo) {
		t.Fatalf("openSource and statSource name different files (stat error %v)", err)
	}
}

// The snapshot of a file that another handle holds with delete access returns
// the complete content instead of a file system error.
func TestMakeSnapshotSharesDelete(t *testing.T) {
	t.Parallel()
	m := newTestReadManager(t)
	path := writeTestFile(t, "hello")
	openHeld(t, path, windows.GENERIC_READ|windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
	dst := filepath.Join(m.dir, "snapshot")
	if _, n, created, err := m.makeSnapshot(path, dst); err != nil || !created || n != 5 {
		t.Fatalf("makeSnapshot size %d, created %v, error %v", n, created, err)
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != "hello" {
		t.Fatalf("snapshot content %q, error %v", got, err)
	}
}

// A handle that denies read sharing still blocks the read, and the error keeps
// the path that the caller passed.
func TestOpenSourceHonorsReadSharingDenial(t *testing.T) {
	t.Parallel()
	path := writeTestFile(t, "hello")
	// Share write and delete but not read: a read open conflicts with it.
	openHeld(t, path, windows.GENERIC_WRITE,
		windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
	_, err := openSource(path)
	var pe *fs.PathError
	if !errors.As(err, &pe) {
		t.Fatalf("openSource error %v is not a *fs.PathError", err)
	}
	if pe.Path != path || !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("PathError = {Path: %q, Err: %v}, want path %q and a sharing violation", pe.Path, pe.Err, path)
	}
	m := newTestReadManager(t)
	if _, _, created, err := m.makeSnapshot(path, filepath.Join(m.dir, "snapshot")); err == nil || created {
		t.Fatalf("makeSnapshot created %v, error %v; want a failure", created, err)
	}
}

// openSource names the same file as statSource for every spelling of a path
// longer than the Win32 limit, and its errors keep the original path.
func TestOpenSourceLongPath(t *testing.T) {
	t.Parallel()
	path := makeLongFile(t, "hello")
	for name, p := range map[string]string{
		"ordinary":       path,
		"extended":       prefixLongPath(path),
		"trailing dot":   path + ".",
		"trailing space": path + " ",
	} {
		info, err := statSource(p)
		if err != nil {
			t.Fatalf("%s: statSource(%q): %v", name, p, err)
		}
		in, err := openSource(p)
		if err != nil {
			t.Fatalf("%s: openSource(%q): %v", name, p, err)
		}
		inInfo, statErr := in.Stat()
		data, readErr := io.ReadAll(in)
		in.Close()
		if statErr != nil || readErr != nil || string(data) != "hello" {
			t.Fatalf("%s: stat error %v, read error %v, content %q", name, statErr, readErr, data)
		}
		if !os.SameFile(info, inInfo) {
			t.Fatalf("%s: statSource and openSource name different files", name)
		}
	}
	missing := path + `.missing`
	_, err := openSource(missing)
	var pe *fs.PathError
	if !errors.As(err, &pe) || pe.Op != "open" || pe.Path != missing || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("openSource(%q) error %v, want a PathError for the original path that matches ErrNotExist", missing, err)
	}
}

// A path that names a directory opens, so the caller rejects it by its mode
// as os.Open does, instead of the open failing with an access error.
func TestOpenSourceDirectoryIsNotRegular(t *testing.T) {
	t.Parallel()
	in, err := openSource(t.TempDir())
	if err != nil {
		t.Fatalf("openSource(dir): %v", err)
	}
	defer in.Close()
	if info, err := in.Stat(); err != nil || info.Mode().IsRegular() {
		t.Fatalf("directory info %v, error %v", info, err)
	}
}
