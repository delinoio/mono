// SPDX-License-Identifier: Apache-2.0

package atomicfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBeforeWriteFailurePreservesDestination(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "record.json")
	writeFixture(t, path, "old")
	wantErr := errors.New("restriction failed")
	err := WriteFile(path, []byte("new"), Options{
		Perm: 0o600,
		BeforeWrite: func(f *os.File) error {
			info, err := f.Stat()
			if err != nil {
				t.Fatal(err)
			}
			if info.Size() != 0 {
				t.Fatalf("temporary file size = %d, want 0", info.Size())
			}
			return wantErr
		},
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("WriteFile error = %v, want %v", err, wantErr)
	}
	checkContent(t, path, "old")
	checkOnlyDestination(t, path)
}

func TestWriteFileSync(t *testing.T) { //nolint:paralleltest // Replaces syncFile.
	// Not parallel: the test replaces syncFile, which other writes can call.
	original := syncFile
	t.Cleanup(func() { syncFile = original })
	syncs := 0
	syncFile = func(f *os.File) error {
		syncs++
		checkContent(t, f.Name(), "new")
		return nil
	}

	path := filepath.Join(t.TempDir(), "record.json")
	for _, sync := range []bool{false, true} {
		if err := WriteFile(path, []byte("new"), Options{Perm: 0o600, Sync: sync}); err != nil {
			t.Fatal(err)
		}
		want := 0
		if sync {
			want = 1
		}
		if syncs != want {
			t.Fatalf("sync calls with Sync=%t = %d, want %d", sync, syncs, want)
		}
	}

	wantErr := errors.New("sync failed")
	syncFile = func(*os.File) error { return wantErr }
	if err := WriteFile(path, []byte("unpublished"), Options{Perm: 0o600, Sync: true}); !errors.Is(err, wantErr) {
		t.Fatalf("WriteFile error = %v, want %v", err, wantErr)
	}
	checkContent(t, path, "new")
	checkOnlyDestination(t, path)
}

func TestWriteFileFixedTempPath(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "record.json")
	temp := path + ".tmp"
	writeFixture(t, temp, "partial data from an earlier process")
	if err := WriteFile(path, []byte("new"), Options{Perm: 0o600, TempPath: temp}); err != nil {
		t.Fatal(err)
	}
	checkContent(t, path, "new")
	checkOnlyDestination(t, path)

	outside := filepath.Join(t.TempDir(), "record.tmp")
	for _, invalid := range []string{outside, path} {
		if err := WriteFile(path, []byte("invalid"), Options{Perm: 0o600, TempPath: invalid}); err == nil {
			t.Fatalf("temporary path %q was accepted", invalid)
		}
	}
	if _, err := os.Stat(outside); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat of temporary file outside destination directory: %v", err)
	}
	checkContent(t, path, "new")
	checkOnlyDestination(t, path)
}

func TestReplaceHookFailureRemovesFixedTempFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "record.json")
	temp := path + ".tmp"
	writeFixture(t, path, "old")
	wantErr := errors.New("replacement failed")
	err := WriteFile(path, []byte("new"), Options{
		Perm: 0o600, TempPath: temp,
		Replace: func(src, dst string) error {
			if src != temp || dst != path {
				t.Fatalf("replacement paths = %q, %q, want %q, %q", src, dst, temp, path)
			}
			checkContent(t, src, "new")
			checkContent(t, dst, "old")
			return wantErr
		},
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("WriteFile error = %v, want %v", err, wantErr)
	}
	checkContent(t, path, "old")
	checkOnlyDestination(t, path)
}

func TestWriteFileRequiresMode(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "record.json")
	writeFixture(t, path, "old")
	if err := WriteFile(path, []byte("new"), Options{ReplaceRetryTimeout: time.Second}); err == nil {
		t.Fatal("WriteFile accepted a zero mode")
	}
	checkContent(t, path, "old")
	checkOnlyDestination(t, path)
}

func writeFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func checkContent(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("read %q = %q, %v, want %q", path, got, err, want)
	}
}

func checkOnlyDestination(t *testing.T, path string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
		t.Fatalf("directory entries = %v, want only %q", entries, filepath.Base(path))
	}
}
