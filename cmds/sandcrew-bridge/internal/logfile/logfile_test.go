// SPDX-License-Identifier: Apache-2.0

package logfile

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestRotatesWithOnePreviousFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "bridge.log")
	f, err := Open(path, 10)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, line := range []string{"aaaa\n", "bbbb\n", "cccc\n", "dddd\n"} {
		if _, err := f.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	current, _ := os.ReadFile(path)
	previous, _ := os.ReadFile(path + ".1")
	if string(current) != "cccc\ndddd\n" || string(previous) != "aaaa\nbbbb\n" {
		t.Fatalf("current %q, previous %q", current, previous)
	}
	// Compare literal directory entry names: a glob over the full temp path
	// would treat a TMPDIR containing glob metacharacters or ".2" as a pattern
	// or a rotation file.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	slices.Sort(names)
	if want := []string{"bridge.log", "bridge.log.1"}; !slices.Equal(names, want) {
		t.Fatalf("files %v, want %v", names, want)
	}
}

func TestWriteRecoversAfterRenameFailure(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name     string
		next     string
		active   string
		archived string
	}{
		{name: "append", next: "56", active: "123456"},
		{name: "rotate", next: "5678901", active: "5678901", archived: "1234"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "bridge.log")
			archive := path + ".1"
			f, err := Open(path, 10)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			mustWrite(t, f, "1234")

			if err := os.Mkdir(archive, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(archive, "blocker"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			var renameErr *os.LinkError
			if n, err := f.Write([]byte("blocked")); n != 0 || !errors.As(err, &renameErr) {
				t.Fatalf("blocked write = %d, %v, want rename error", n, err)
			}
			if err := os.RemoveAll(archive); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, f, test.next)
			checkLog(t, path, test.active)
			if test.archived != "" {
				checkLog(t, archive, test.archived)
			} else if _, err := os.Stat(archive); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("archive stat error = %v, want missing archive", err)
			}
		})
	}
}

func TestWriteRecoversAfterReopenFailure(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"retry", "close"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "bridge.log")
			f, err := Open(path, 10)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			mustWrite(t, f, "12345678")

			// Block the active path between archiving and reopening the log.
			if err := f.rotate(); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			var openErr *os.PathError
			if n, err := f.Write([]byte("blocked")); n != 0 || !errors.As(err, &openErr) || openErr.Op != "open" {
				t.Fatalf("blocked write = %d, %v, want open error", n, err)
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			checkLog(t, path+".1", "12345678")
			if name == "close" {
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
				if n, err := f.Write([]byte("closed")); n != 0 || !errors.Is(err, os.ErrClosed) {
					t.Fatalf("closed write = %d, %v, want closed error", n, err)
				}
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("active log stat error = %v, want missing log", err)
				}
				return
			}
			mustWrite(t, f, "new entry")
			checkLog(t, path, "new entry")
			checkLog(t, path+".1", "12345678")

			mustWrite(t, f, "next")
			checkLog(t, path, "next")
			checkLog(t, path+".1", "new entry")
		})
	}
}

func mustWrite(t *testing.T, f *File, record string) {
	t.Helper()
	if n, err := f.Write([]byte(record)); n != len(record) || err != nil {
		t.Fatalf("write %q = %d, %v", record, n, err)
	}
}

func checkLog(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("%s = %q, want %q", path, got, want)
	}
}
