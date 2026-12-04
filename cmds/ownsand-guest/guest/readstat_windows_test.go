// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// longDrivePath returns a drive path of at least 270 bytes below root, built
// from a repeated element.
func longDrivePath(root string) string {
	p := root
	for len(p) < 270 {
		p += `\` + strings.Repeat("d", 40)
	}
	return p
}

func TestExtendedPath(t *testing.T) {
	t.Parallel()
	longDrive := longDrivePath(`C:\ownsand`)
	longUNC := `\\server\share` + strings.Repeat(`\`+strings.Repeat("u", 40), 6)
	// 247 bytes is the longest path that stays unchanged, 248 is the first
	// that converts (the limit that os.Open uses).
	at247 := `C:\` + strings.Repeat("a", 247-3)
	at248 := `C:\` + strings.Repeat("a", 248-3)
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"long drive path", longDrive, `\\?\` + longDrive},
		{"long drive path with slashes", strings.ReplaceAll(longDrive, `\`, `/`), `\\?\` + longDrive},
		{"long drive path with dot segments", longDrive + `\.\x\..\y`, `\\?\` + longDrive + `\y`},
		{"long UNC path", longUNC, `\\?\UNC\` + longUNC[2:]},
		{"long UNC path with slashes", strings.ReplaceAll(longUNC, `\`, `/`), `\\?\UNC\` + longUNC[2:]},
		{"already extended drive", `\\?\` + longDrive, `\\?\` + longDrive},
		{"already extended with slashes", `//?/` + longDrive, `//?/` + longDrive},
		{"already extended NT form", `\??\` + longDrive, `\??\` + longDrive},
		{"already extended UNC", `\\?\UNC\` + longUNC[2:], `\\?\UNC\` + longUNC[2:]},
		{"device path", `\\.\` + longDrive, `\\.\` + longDrive},
		{"short drive path", `C:\ownsand\file.txt`, `C:\ownsand\file.txt`},
		{"short drive path with slashes", `C:/ownsand/file.txt`, `C:/ownsand/file.txt`},
		{"short UNC path", `\\server\share\file.txt`, `\\server\share\file.txt`},
		{"short already extended", `\\?\C:\file.txt`, `\\?\C:\file.txt`},
		{"short device path", `\\.\NUL`, `\\.\NUL`},
		{"247 bytes", at247, at247},
		{"248 bytes", at248, `\\?\` + at248},
	}
	for _, c := range cases {
		if got := extendedPath(c.in); got != c.want {
			t.Errorf("%s: extendedPath(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
		if got := extendedReadPath(c.in); got != c.want {
			t.Errorf("%s: extendedReadPath(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

func TestExtendedPathReadSuffixes(t *testing.T) {
	t.Parallel()
	longDrive := longDrivePath(`C:\ownsand`) + `\file.txt`
	longUNC := `\\server\share` + strings.Repeat(`\`+strings.Repeat("u", 40), 6) + `\file.txt`
	for _, suffix := range []string{".", " "} {
		cases := []struct {
			path string
			want string
		}{
			{longDrive + suffix, `\\?\` + longDrive},
			{longUNC + suffix, `\\?\UNC\` + longUNC[2:]},
			{`\\?\` + longDrive + suffix, `\\?\` + longDrive + suffix},
			{`\\?\UNC\` + longUNC[2:] + suffix, `\\?\UNC\` + longUNC[2:] + suffix},
			{`C:\ownsand\file.txt` + suffix, `C:\ownsand\file.txt` + suffix},
		}
		for _, c := range cases {
			if got := extendedReadPath(c.path); got != c.want {
				t.Errorf("extendedReadPath(%q) = %q, want %q", c.path, got, c.want)
			}
		}
		if got, want := extendedPath(longDrive+suffix), `\\?\`+longDrive+suffix; got != want {
			t.Errorf("extendedPath(%q) = %q, want %q", longDrive+suffix, got, want)
		}
	}
	invalid := longDrive + "\x00"
	if got := extendedReadPath(invalid); got != invalid {
		t.Errorf("extendedReadPath(%q) = %q, want original spelling", invalid, got)
	}
}

// Not parallel: t.Chdir changes the process working directory.
func TestExtendedPathRelative(t *testing.T) { //nolint:paralleltest // Changes the process working directory.
	systemDir, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		t.Fatalf("get system Windows directory: %v", err)
	}
	// The drive root keeps the resolved short path below the conversion limit
	// regardless of the configured temp directory.
	driveRoot := filepath.VolumeName(systemDir) + `\`
	t.Chdir(driveRoot)
	short := `sub\file`
	if got := extendedPath(short); got != short {
		t.Fatalf("extendedPath(%q) = %q, want %q", short, got, short)
	}
	long := strings.Repeat("r", 250)
	want := `\\?\` + driveRoot + long
	if got := extendedPath(long); got != want {
		t.Fatalf("extendedPath(%q) = %q, want %q", long, got, want)
	}
}

// The error of a failed stat names the path that the caller passed, not the
// prefixed form that CreateFile received.
func TestStatSourceErrorKeepsOriginalPath(t *testing.T) {
	t.Parallel()
	path := makeLongFile(t, "hello")
	for _, path := range []string{
		longDrivePath(filepath.Join(t.TempDir(), "missing")),
		filepath.Join(t.TempDir(), "missing"),
		filepath.Dir(path) + `\missing.txt.`,
		prefixLongPath(path) + ".",
		prefixLongPath(path) + " ",
	} {
		_, err := statSource(path)
		var pe *fs.PathError
		if !errors.As(err, &pe) {
			t.Fatalf("statSource(%q) error %v is not a *fs.PathError", path, err)
		}
		if pe.Op != "stat" || pe.Path != path {
			t.Fatalf("PathError = {Op: %q, Path: %q}, want path %q", pe.Op, pe.Path, path)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("statSource(%q) error %v is not ErrNotExist", path, err)
		}
	}
}

// makeLongFile creates a file whose absolute path is longer than the Win32
// path limit and returns its ordinary path (without the extended prefix).
func makeLongFile(t *testing.T, content string) string {
	t.Helper()
	dir := longDrivePath(t.TempDir())
	if len(dir) < 270 {
		t.Fatalf("directory path has %d bytes", len(dir))
	}
	// The ordinary path of a directory this long is not accepted by every
	// Windows API, so create it through the extended-length form. The temporary
	// root can be a UNC share (GOTMPDIR on a share), which needs the UNC form.
	if err := os.MkdirAll(prefixLongPath(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	path := dir + `\file.txt`
	if err := os.WriteFile(prefixLongPath(path), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// statSource and the os.Open that follows it must name the same file at a
// path that is longer than the Win32 path limit.
func TestStatSourceLongPath(t *testing.T) {
	t.Parallel()
	path := makeLongFile(t, "hello")
	for name, p := range map[string]string{
		"ordinary":       path,
		"slashes":        strings.ReplaceAll(path, `\`, `/`),
		"extended":       prefixLongPath(path),
		"dot segments":   filepath.Dir(path) + `\.\sub\..\file.txt`,
		"trailing dot":   path + ".",
		"trailing space": path + " ",
	} {
		info, err := statSource(p)
		if err != nil {
			t.Fatalf("%s: statSource(%q): %v", name, p, err)
		}
		if !info.Mode().IsRegular() || info.Size() != 5 {
			t.Fatalf("%s: mode %v size %d", name, info.Mode(), info.Size())
		}
		in, err := os.Open(p)
		if err != nil {
			t.Fatalf("%s: os.Open(%q): %v", name, p, err)
		}
		inInfo, statErr := in.Stat()
		data, readErr := io.ReadAll(in)
		in.Close()
		if statErr != nil {
			t.Fatalf("%s: stat open file: %v", name, statErr)
		}
		if readErr != nil || string(data) != "hello" {
			t.Fatalf("%s: read open file: content %q, error %v", name, data, readErr)
		}
		if !os.SameFile(info, inInfo) {
			t.Fatalf("%s: statSource and os.Open name different files", name)
		}
	}
}

// The snapshot of a file at a long path takes the first stat and the open
// through the same file, so it neither fails nor reports a swap.
func TestMakeSnapshotLongPath(t *testing.T) {
	t.Parallel()
	m, err := newReadManager(filepath.Join(t.TempDir(), "reads"), time.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	path := makeLongFile(t, "hello")
	for name, suffix := range map[string]string{"ordinary": "", "trailing-dot": ".", "trailing-space": " "} {
		dst := filepath.Join(m.dir, name)
		if _, n, created, err := m.makeSnapshot(path+suffix, dst); err != nil || !created || n != 5 {
			t.Fatalf("%s: makeSnapshot size %d, created %v, error %v", name, n, created, err)
		}
		if got, err := os.ReadFile(dst); err != nil || string(got) != "hello" {
			t.Fatalf("%s: snapshot content %q, error %v", name, got, err)
		}
	}
}
