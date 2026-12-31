// SPDX-License-Identifier: Apache-2.0

package atomicfile

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

var errFake = errors.New("fake failure")

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func readString(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestWriteFileReplacesContentAndLeavesNoTemporaryFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	for _, content := range []string{"a", "b, longer than a"} {
		if err := WriteFile(path, []byte(content), Options{Perm: 0o640}); err != nil {
			t.Fatal(err)
		}
		if got := readString(t, path); got != content {
			t.Fatalf("content = %q, want %q", got, content)
		}
	}
	if names := dirNames(t, dir); len(names) != 1 {
		t.Fatalf("directory entries = %v, want only the destination", names)
	}
}

func TestWriteFileRequiresPermission(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := WriteFile(filepath.Join(dir, "x"), []byte("x"), Options{}); err == nil {
		t.Fatal("WriteFile accepted a zero permission mode")
	}
	if names := dirNames(t, dir); len(names) != 0 {
		t.Fatalf("directory entries = %v, want none", names)
	}
}

func TestWriteFileBeforeWriteFailureKeepsOldContent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "p")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	var size int64 = -1
	err := WriteFile(path, []byte("new"), Options{Perm: 0o600, BeforeWrite: func(f *os.File) error {
		st, err := f.Stat()
		if err != nil {
			return err
		}
		size = st.Size()
		return errFake
	}})
	if !errors.Is(err, errFake) {
		t.Fatalf("error = %v, want errFake", err)
	}
	if size != 0 {
		t.Fatalf("BeforeWrite saw a file of size %d, want 0", size)
	}
	if got := readString(t, path); got != "old" {
		t.Fatalf("content = %q, want old", got)
	}
	if names := dirNames(t, dir); len(names) != 1 {
		t.Fatalf("directory entries = %v, want only the destination", names)
	}
}

func TestWriteFileSyncsOnlyWhenRequested(t *testing.T) { //nolint:paralleltest // Not parallel: see below.
	// Not parallel: it replaces the package-level syncFile seam.
	orig := syncFile
	t.Cleanup(func() { syncFile = orig })
	calls := 0
	syncFile = func(f *os.File) error { calls++; return f.Sync() }
	path := filepath.Join(t.TempDir(), "p")
	for _, tc := range []struct {
		sync bool
		want int
	}{{false, 0}, {true, 1}} {
		calls = 0
		if err := WriteFile(path, []byte("x"), Options{Perm: 0o600, Sync: tc.sync}); err != nil {
			t.Fatal(err)
		}
		if calls != tc.want {
			t.Fatalf("Sync=%v: %d sync calls, want %d", tc.sync, calls, tc.want)
		}
	}
}

func TestWriteFileSyncFailureRemovesTemporaryFile(t *testing.T) { //nolint:paralleltest // Not parallel: see below.
	// Not parallel: it replaces the package-level syncFile seam.
	orig := syncFile
	t.Cleanup(func() { syncFile = orig })
	syncFile = func(*os.File) error { return errFake }
	dir := t.TempDir()
	if err := WriteFile(filepath.Join(dir, "p"), []byte("x"), Options{Perm: 0o600, Sync: true}); !errors.Is(err, errFake) {
		t.Fatalf("error = %v, want errFake", err)
	}
	if names := dirNames(t, dir); len(names) != 0 {
		t.Fatalf("directory entries = %v, want none", names)
	}
}

func TestWriteFileTempPath(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "p")
	if err := WriteFile(path, []byte("x"), Options{Perm: 0o600, TempPath: path + ".tmp"}); err != nil {
		t.Fatal(err)
	}
	if got := readString(t, path); got != "x" {
		t.Fatalf("content = %q, want x", got)
	}
	if names := dirNames(t, dir); len(names) != 1 {
		t.Fatalf("directory entries = %v, want only the destination", names)
	}

	other := t.TempDir()
	for _, tmp := range []string{filepath.Join(other, "p.tmp"), path} {
		if err := WriteFile(path, []byte("y"), Options{Perm: 0o600, TempPath: tmp}); err == nil {
			t.Fatalf("TempPath %q was accepted", tmp)
		}
	}
	if names := dirNames(t, other); len(names) != 0 {
		t.Fatalf("a rejected TempPath created %v", names)
	}
	if got := readString(t, path); got != "x" {
		t.Fatalf("content after rejected TempPath = %q, want x", got)
	}

	// A failed replace removes the fixed temporary file too.
	err := WriteFile(path, []byte("z"), Options{Perm: 0o600, TempPath: path + ".tmp", Replace: func(string, string) error { return errFake }})
	if !errors.Is(err, errFake) {
		t.Fatalf("error = %v, want errFake", err)
	}
	if _, err := os.Stat(path + ".tmp"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("temporary file left behind: %v", err)
	}
}

// errInvalidTempPathText is the message of an invalid fixed staging path.
const errInvalidTempPathText = "temporary path must be a different file"

// requireAliasRejected writes through a staging path that aliases path and
// checks that WriteFile reports an invalid temporary path before it runs
// BeforeWrite and leaves the destination with its old content.
func requireAliasRejected(t *testing.T, dir, path, alias string) {
	t.Helper()
	hookRan := false
	before := dirNames(t, dir)
	err := WriteFile(path, []byte("new"), Options{Perm: 0o600, TempPath: alias, BeforeWrite: func(*os.File) error {
		hookRan = true
		return errFake
	}})
	if err == nil || errors.Is(err, errFake) || !strings.Contains(err.Error(), errInvalidTempPathText) {
		t.Fatalf("error = %v, want an invalid temporary path error", err)
	}
	if hookRan {
		t.Fatal("BeforeWrite ran for a staging path that aliases the destination")
	}
	if got := readString(t, path); got != "old" {
		t.Fatalf("destination = %q, want old", got)
	}
	// A case variant names the one directory entry of the destination on a
	// case-insensitive file system, so the check compares the entries before
	// and after the rejected write instead of counting them.
	if names := dirNames(t, dir); !slices.Equal(names, before) {
		t.Fatalf("directory entries = %v, want the entries from before the rejected write: %v", names, before)
	}
}

func TestWriteFileTempPathAliasOfDestinationIsRejected(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"hard link", "symbolic link"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			path := filepath.Join(dir, "p")
			alias := filepath.Join(dir, "p.alias")
			if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
				t.Fatal(err)
			}
			var err error
			if kind == "hard link" {
				err = os.Link(path, alias)
			} else {
				err = os.Symlink("p", alias)
			}
			if err != nil {
				t.Skipf("cannot create a %s: %v", kind, err)
			}
			requireAliasRejected(t, dir, path, alias)
		})
	}
}

func TestWriteFileTempPathDanglingLinkToDestinationIsRejected(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "p")
	alias := filepath.Join(dir, "p.alias")
	// The destination does not exist yet: opening the alias would create it.
	if err := os.Symlink("p", alias); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}
	err := WriteFile(path, []byte("new"), Options{Perm: 0o600, TempPath: alias})
	if err == nil || !strings.Contains(err.Error(), errInvalidTempPathText) {
		t.Fatalf("error = %v, want an invalid temporary path error", err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the rejected call created the destination: %v", err)
	}
}

func TestWriteFileTempPathCaseVariantOfDestinationIsRejected(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "p")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	variant := filepath.Join(dir, "P")
	if _, err := os.Stat(variant); err != nil {
		t.Skip("the temporary directory is on a case-sensitive file system")
	}
	requireAliasRejected(t, dir, path, variant)
}

func TestWriteFileTempPathDistinctFixedPathStillPublishes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "p")
	tmp := path + ".tmp"
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	// An abandoned staging file of an interrupted write is reused.
	if err := os.WriteFile(tmp, []byte("abandoned content that is longer"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(path, []byte("new"), Options{Perm: 0o600, TempPath: tmp}); err != nil {
		t.Fatal(err)
	}
	if got := readString(t, path); got != "new" {
		t.Fatalf("destination = %q, want new", got)
	}
	if names := dirNames(t, dir); len(names) != 1 {
		t.Fatalf("directory entries = %v, want only the destination", names)
	}

	// A failure before the publication keeps the old destination and removes
	// the staging file.
	err := WriteFile(path, []byte("lost"), Options{Perm: 0o600, TempPath: tmp, BeforeWrite: func(*os.File) error { return errFake }})
	if !errors.Is(err, errFake) {
		t.Fatalf("error = %v, want errFake", err)
	}
	if got := readString(t, path); got != "new" {
		t.Fatalf("destination after failure = %q, want new", got)
	}
	if names := dirNames(t, dir); len(names) != 1 {
		t.Fatalf("directory entries after failure = %v, want only the destination", names)
	}
}

func TestWriteFileReplaceHook(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "p")
	var gotSrc, gotDst, content string
	err := WriteFile(path, []byte("hook"), Options{Perm: 0o600, Replace: func(src, dst string) error {
		gotSrc, gotDst = src, dst
		b, err := os.ReadFile(src)
		content = string(b)
		if err != nil {
			return err
		}
		return errFake
	}})
	if !errors.Is(err, errFake) {
		t.Fatalf("error = %v, want errFake", err)
	}
	if gotDst != path || filepath.Dir(gotSrc) != dir || gotSrc == path || content != "hook" {
		t.Fatalf("hook got src=%q dst=%q content=%q", gotSrc, gotDst, content)
	}
	if names := dirNames(t, dir); len(names) != 0 {
		t.Fatalf("directory entries = %v, want none", names)
	}
}

type replaceObservation struct {
	attempt int
	err     error
}

// ReplaceObserved reports every real rename attempt in order. On a platform
// where no error is transient, the first successful rename is the only one.
func TestReplaceObservedReportsTheRenameAttempt(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
	if err := os.WriteFile(src, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	var seen []replaceObservation
	err := ReplaceObserved(t.Context(), src, dst, time.Second, func(attempt int, err error) {
		seen = append(seen, replaceObservation{attempt, err})
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0].attempt != 1 || seen[0].err != nil {
		t.Fatalf("observations = %v, want one successful attempt 1", seen)
	}
	if got := readString(t, dst); got != "new" {
		t.Fatalf("content = %q, want new", got)
	}
}

// A rename that fails with a non-transient error is observed once with that
// error and returned at once.
func TestReplaceObservedReportsNonTransientFailure(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var seen []replaceObservation
	err := ReplaceObserved(t.Context(), filepath.Join(dir, "missing"), filepath.Join(dir, "dst"), time.Minute, func(attempt int, err error) {
		seen = append(seen, replaceObservation{attempt, err})
	})
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("error = %v, want a missing-file error", err)
	}
	if len(seen) != 1 || seen[0].attempt != 1 || !errors.Is(seen[0].err, fs.ErrNotExist) {
		t.Fatalf("observations = %v, want one failed attempt 1", seen)
	}
}

// WriteFile passes ObserveReplace to the replacement, and Replace takes
// precedence over it.
func TestWriteFileObserveReplace(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "p")
	var seen []replaceObservation
	if err := WriteFile(path, []byte("observed"), Options{Perm: 0o600, ObserveReplace: func(attempt int, err error) {
		seen = append(seen, replaceObservation{attempt, err})
	}}); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0].attempt != 1 || seen[0].err != nil {
		t.Fatalf("observations = %v, want one successful attempt 1", seen)
	}
	if got := readString(t, path); got != "observed" {
		t.Fatalf("content = %q, want observed", got)
	}

	seen = nil
	if err := WriteFile(path, []byte("hooked"), Options{Perm: 0o600,
		ObserveReplace: func(attempt int, err error) { seen = append(seen, replaceObservation{attempt, err}) },
		Replace:        func(src, dst string) error { return os.Rename(src, dst) },
	}); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 0 {
		t.Fatalf("ObserveReplace ran although Replace is set: %v", seen)
	}
}

// swapSourceForDirectory replaces the temporary file src with a non-empty
// directory, so that the removal of src after a failure fails on every
// platform (the directory is not empty).
func swapSourceForDirectory(t *testing.T, src string) {
	t.Helper()
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(src, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A failed removal of the temporary file is reported together with the first
// error, without the local path, and the destination keeps its old content.
func TestWriteFileReportsFailedTemporaryFileRemoval(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "p")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	var src string
	err := WriteFile(path, []byte("new"), Options{Perm: 0o600, Replace: func(s, _ string) error {
		src = s
		swapSourceForDirectory(t, s)
		return errFake
	}})
	if err == nil {
		t.Fatal("WriteFile succeeded")
	}
	if !errors.Is(err, errFake) {
		t.Fatalf("error = %v, want it to wrap errFake", err)
	}
	if err == errFake {
		t.Fatal("the failed removal was not reported")
	}
	msg := err.Error()
	if !strings.Contains(msg, errFake.Error()) || !strings.Contains(msg, "temporary file was not removed") {
		t.Fatalf("message = %q, want the first error and the failed removal", msg)
	}
	if strings.Contains(msg, dir) || strings.Contains(msg, filepath.Base(src)) {
		t.Fatalf("message = %q exposes the temporary path", msg)
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		t.Fatalf("error wraps *fs.PathError %v, which carries the local path", pathErr)
	}
	if got := readString(t, path); got != "old" {
		t.Fatalf("destination = %q, want old", got)
	}
	if _, statErr := os.Stat(filepath.Join(src, "keep")); statErr != nil {
		t.Fatalf("the fixture directory was removed: %v", statErr)
	}
}

// A first error that names the temporary file, as the *os.LinkError of a failed
// rename or the *fs.PathError of a failed file operation does, is reported
// without that path when the removal fails too. errors.Is and errors.As still
// find it.
func TestWriteFileOmitsTemporaryPathOfFirstError(t *testing.T) {
	t.Parallel()
	for name, firstError := range map[string]func(src, dst string) error{
		"link error": func(src, dst string) error {
			return &os.LinkError{Op: "rename", Old: src, New: dst, Err: errFake}
		},
		"wrapped path error": func(src, _ string) error {
			return fmt.Errorf("publish %s: %w", src, &fs.PathError{Op: "open", Path: src, Err: errFake})
		},
	} {
		for staging, tempName := range map[string]string{"random": "", "fixed": "p.tmp"} {
			t.Run(name+"/"+staging, func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				path := filepath.Join(dir, "p")
				if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
					t.Fatal(err)
				}
				opts := Options{Perm: 0o600}
				if tempName != "" {
					opts.TempPath = filepath.Join(dir, tempName)
				}
				var src string
				var first error
				opts.Replace = func(s, dst string) error {
					src = s
					swapSourceForDirectory(t, s)
					first = firstError(s, dst)
					return first
				}
				err := WriteFile(path, []byte("new"), opts)
				if !errors.Is(err, errFake) || !errors.Is(err, first) {
					t.Fatalf("error = %v, want it to wrap the first error", err)
				}
				var linkErr *os.LinkError
				var pathErr *fs.PathError
				if !errors.As(err, &linkErr) && !errors.As(err, &pathErr) {
					t.Fatalf("error = %#v, want errors.As to find the first error", err)
				}
				msg := err.Error()
				if !strings.Contains(msg, tempPathPlaceholder) || !strings.Contains(msg, "temporary file was not removed") {
					t.Fatalf("message = %q, want the first error and the failed removal", msg)
				}
				if strings.Contains(msg, src) || strings.Contains(msg, filepath.Base(src)) {
					t.Fatalf("message = %q exposes the temporary path", msg)
				}
				if got := readString(t, path); got != "old" {
					t.Fatalf("destination = %q, want old", got)
				}
			})
		}
	}
}

// Controls: an absent or removable temporary file returns the first error
// itself.
func TestWriteFileReturnsFirstErrorWhenCleanupSucceedsOrFileIsAbsent(t *testing.T) {
	t.Parallel()
	for name, replace := range map[string]func(src, dst string) error{
		"removable": func(string, string) error { return errFake },
		"absent": func(src, _ string) error {
			if err := os.Remove(src); err != nil {
				return err
			}
			return errFake
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			path := filepath.Join(dir, "p")
			err := WriteFile(path, []byte("new"), Options{Perm: 0o600, Replace: replace})
			if err != errFake {
				t.Fatalf("error = %#v, want errFake itself", err)
			}
			if names := dirNames(t, dir); len(names) != 0 {
				t.Fatalf("directory entries = %v, want none", names)
			}
		})
	}
}

func TestReplaceMovesFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
	if err := os.WriteFile(src, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceContext(t.Context(), src, dst, 0); err != nil {
		t.Fatal(err)
	}
	if got := readString(t, dst); got != "new" {
		t.Fatalf("content = %q, want new", got)
	}
}

var errTestSharing = errors.New("test sharing violation")

func isTestSharing(err error) bool { return errors.Is(err, errTestSharing) }

func TestReplaceWithRetryRecoversWithLiveContext(t *testing.T) {
	t.Parallel()
	attempts := 0
	rename := func(string, string) error {
		attempts++
		if attempts <= 3 {
			return errTestSharing
		}
		return nil
	}
	if err := replaceWithRetry(t.Context(), "a", "b", time.Minute, rename, isTestSharing, time.Millisecond); err != nil {
		t.Fatalf("replace with a live context: %v", err)
	}
	if attempts != 4 {
		t.Fatalf("attempts = %d, want 4", attempts)
	}
}

func TestReplaceWithRetryStopsWhenContextEndsDuringWait(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	attempts := 0
	rename := func(string, string) error {
		attempts++
		// The first failure starts a long wait; the cancellation ends it.
		go cancel()
		return errTestSharing
	}
	start := time.Now()
	err := replaceWithRetry(ctx, "a", "b", time.Hour, rename, isTestSharing, time.Hour)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("replace error = %v, want context.Canceled", err)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1: no rename may follow the cancellation", attempts)
	}
	if time.Since(start) > 30*time.Second {
		t.Fatal("the cancellation did not end the retry wait")
	}
}

func TestReplaceContextChecksContextBeforeRename(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := ReplaceContext(ctx, src, dst, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if _, err := os.Stat(dst); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a canceled replace renamed the file: %v", err)
	}
}

func TestReplaceWithRetryReturnsNonTransientAtOnceAndExhaustion(t *testing.T) {
	t.Parallel()
	other := errors.New("other")
	attempts := 0
	err := replaceWithRetry(t.Context(), "a", "b", time.Hour, func(string, string) error { attempts++; return other }, isTestSharing, time.Millisecond)
	if !errors.Is(err, other) || attempts != 1 {
		t.Fatalf("non-transient: err=%v attempts=%d", err, attempts)
	}
	attempts = 0
	start := time.Now()
	err = replaceWithRetry(t.Context(), "a", "b", 50*time.Millisecond, func(string, string) error { attempts++; return errTestSharing }, isTestSharing, 5*time.Millisecond)
	// A scheduler stall can use up the whole budget during the first pause, so
	// the number of attempts is not deterministic; only one is guaranteed.
	// TestReplaceWithRetryRecoversWithLiveContext covers repeated attempts.
	if !errors.Is(err, errTestSharing) || attempts < 1 {
		t.Fatalf("exhausted: err=%v attempts=%d", err, attempts)
	}
	if time.Since(start) < 50*time.Millisecond {
		t.Fatalf("gave up after %v, before the 50ms budget", time.Since(start))
	}
}

func TestReplaceWithRetryReturnsLastTransientWhenFirstAttemptUsesBudget(t *testing.T) {
	t.Parallel()
	const budget = 20 * time.Millisecond
	attempts := 0
	start := time.Now()
	// The first rename outlasts the budget, so exactly one attempt is
	// deterministic and the last transient error must be returned.
	err := replaceWithRetry(t.Context(), "a", "b", budget, func(string, string) error {
		attempts++
		time.Sleep(2 * budget)
		return errTestSharing
	}, isTestSharing, time.Millisecond)
	if !errors.Is(err, errTestSharing) || attempts != 1 {
		t.Fatalf("exhausted by first attempt: err=%v attempts=%d, want the transient error after 1 attempt", err, attempts)
	}
	if time.Since(start) < budget {
		t.Fatalf("gave up after %v, before the %v budget", time.Since(start), budget)
	}
}

func TestReplaceWithRetryZeroBudgetIsOneAttempt(t *testing.T) {
	t.Parallel()
	attempts := 0
	err := replaceWithRetry(t.Context(), "a", "b", 0, func(string, string) error { attempts++; return errTestSharing }, isTestSharing, time.Millisecond)
	if !errors.Is(err, errTestSharing) || attempts != 1 {
		t.Fatalf("zero budget: err=%v attempts=%d", err, attempts)
	}
}

// stagingOwnerTimeout bounds every wait on the fixed-staging owner goroutine,
// so a stuck owner fails the test instead of hanging until the package timeout.
const stagingOwnerTimeout = 10 * time.Second

// fixedStagingOwner runs a WriteFile with a fixed TempPath in a goroutine and
// holds it inside BeforeWrite until stop is called. The cleanup that
// startFixedStagingOwner registers calls stop, so an assertion that fails the
// test (t.Fatal) never leaves the owner blocked.
type fixedStagingOwner struct {
	staged      chan struct{} // closed when the owner reaches BeforeWrite
	release     chan struct{} // closed by stop to let the owner continue
	ended       chan struct{} // closed after WriteFile returned and err is set
	releaseOnce sync.Once
	err         error // result of WriteFile; valid after ended is closed
}

// startFixedStagingOwner starts the owner write of data to path through tmp.
func startFixedStagingOwner(t *testing.T, path, tmp string, data []byte) *fixedStagingOwner {
	t.Helper()
	o := &fixedStagingOwner{
		staged:  make(chan struct{}),
		release: make(chan struct{}),
		ended:   make(chan struct{}),
	}
	go func() {
		defer close(o.ended)
		o.err = WriteFile(path, data, Options{Perm: 0o600, TempPath: tmp, BeforeWrite: func(*os.File) error {
			close(o.staged)
			<-o.release
			return nil
		}})
	}()
	t.Cleanup(func() { _ = o.stop() })
	return o
}

// awaitStaged returns nil once the owner holds the staging file open. It
// returns the owner's error when the owner ends first (for example because it
// failed before BeforeWrite), so the caller does not wait for a signal that
// never comes.
func (o *fixedStagingOwner) awaitStaged() error {
	select {
	case <-o.staged:
		return nil
	case <-o.ended:
		return fmt.Errorf("owner ended before it reached BeforeWrite: %w", o.err)
	case <-time.After(stagingOwnerTimeout):
		return fmt.Errorf("owner did not reach BeforeWrite within %v", stagingOwnerTimeout)
	}
}

// stop releases the owner and returns the result of its WriteFile. It is safe
// to call more than once and returns the same result every time.
func (o *fixedStagingOwner) stop() error {
	o.releaseOnce.Do(func() { close(o.release) })
	select {
	case <-o.ended:
		return o.err
	case <-time.After(stagingOwnerTimeout):
		return fmt.Errorf("owner did not finish within %v after its release", stagingOwnerTimeout)
	}
}

func TestWriteFileTempPathContenderLeavesOwnerFilesUntouched(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "p")
	tmp := path + ".tmp"
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}

	owner := startFixedStagingOwner(t, path, tmp, []byte("AAAA"))
	if err := owner.awaitStaged(); err != nil {
		t.Fatal(err)
	}

	// The owner holds the empty staging file open. The contender must fail
	// without truncating, writing or removing it and without touching path.
	// A failed assertion ends the test through t.Fatal; the cleanup of the
	// owner releases and joins it.
	err := WriteFile(path, []byte("BB"), Options{Perm: 0o600, TempPath: tmp})
	if !errors.Is(err, ErrTempPathBusy) {
		t.Fatalf("contender error = %v, want ErrTempPathBusy", err)
	}
	if _, statErr := os.Stat(tmp); statErr != nil {
		t.Fatalf("contender removed the active staging file: %v", statErr)
	}
	if got := readString(t, path); got != "old" {
		t.Fatalf("destination changed by contender: %q", got)
	}

	if err := owner.stop(); err != nil {
		t.Fatal(err)
	}
	if got := readString(t, path); got != "AAAA" {
		t.Fatalf("published content = %q, want AAAA", got)
	}
	if names := dirNames(t, dir); len(names) != 1 {
		t.Fatalf("directory entries = %v, want only the destination", names)
	}
}

func TestFixedStagingOwnerReportsEarlyFailurePromptly(t *testing.T) {
	t.Parallel()
	// The owner fails when it opens the staging file, before BeforeWrite, so
	// the staged signal never comes. awaitStaged must report the owner error
	// at once and not wait for the signal.
	missing := filepath.Join(t.TempDir(), "missing")
	path := filepath.Join(missing, "p")
	owner := startFixedStagingOwner(t, path, path+".tmp", []byte("AAAA"))

	start := time.Now()
	err := owner.awaitStaged()
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("awaitStaged error = %v, want the owner's not-exist error", err)
	}
	if elapsed := time.Since(start); elapsed > stagingOwnerTimeout/2 {
		t.Fatalf("awaitStaged took %v, want a prompt report of the owner failure", elapsed)
	}
	if err := owner.stop(); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stop error = %v, want the same owner error", err)
	}
}

// TestWriteFileTempPathContenderThroughAliasLeavesOwnerFilesUntouched holds an
// owner on a fixed staging file and sends a contender to the same file through
// another path. Each case must fail with ErrTempPathBusy before the contender
// opens or alters the stage or the destination.
func TestWriteFileTempPathContenderThroughAliasLeavesOwnerFilesUntouched(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		// alias creates the alias in root and returns the destination and
		// staging paths of the contender. It skips the test when the
		// platform or the account cannot create the alias.
		alias func(t *testing.T, root, dir, tmp string) (path, tempPath string)
	}{
		{"symbolic link to the directory", func(t *testing.T, root, dir, tmp string) (string, string) {
			link := filepath.Join(root, "link")
			if err := os.Symlink(dir, link); err != nil {
				t.Skipf("cannot create a symbolic link: %v", err)
			}
			return filepath.Join(link, "p"), filepath.Join(link, "p.tmp")
		}},
		{"hard link to the staging file", func(t *testing.T, root, dir, tmp string) (string, string) {
			other := filepath.Join(dir, "other.tmp")
			if err := os.Link(tmp, other); err != nil {
				t.Skipf("cannot create a hard link: %v", err)
			}
			return filepath.Join(dir, "p"), other
		}},
		{"symbolic link to the staging file", func(t *testing.T, root, dir, tmp string) (string, string) {
			other := filepath.Join(dir, "other.tmp")
			if err := os.Symlink(tmp, other); err != nil {
				t.Skipf("cannot create a symbolic link: %v", err)
			}
			return filepath.Join(dir, "p"), other
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			dir := filepath.Join(root, "real")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "p")
			tmp := path + ".tmp"
			if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
				t.Fatal(err)
			}
			owner := startFixedStagingOwner(t, path, tmp, []byte("AAAA"))
			if err := owner.awaitStaged(); err != nil {
				t.Fatal(err)
			}
			contenderPath, contenderTemp := tc.alias(t, root, dir, tmp)
			before := dirNames(t, dir)

			err := WriteFile(contenderPath, []byte("BB"), Options{Perm: 0o600, TempPath: contenderTemp})
			if !errors.Is(err, ErrTempPathBusy) {
				t.Fatalf("contender error = %v, want ErrTempPathBusy", err)
			}
			if _, statErr := os.Stat(tmp); statErr != nil {
				t.Fatalf("contender removed the active staging file: %v", statErr)
			}
			if got := readString(t, tmp); got != "" {
				t.Fatalf("contender wrote to the active staging file: %q", got)
			}
			if got := readString(t, path); got != "old" {
				t.Fatalf("destination changed by contender: %q", got)
			}
			if after := dirNames(t, dir); strings.Join(after, ",") != strings.Join(before, ",") {
				t.Fatalf("directory entries changed by contender: %v, want %v", after, before)
			}

			if err := owner.stop(); err != nil {
				t.Fatal(err)
			}
			if got := readString(t, path); got != "AAAA" {
				t.Fatalf("published content = %q, want AAAA", got)
			}
		})
	}
}

// TestWriteFileTempPathRejectsAliasClaimedBeforeOwnerOpensStage holds the first
// call between its claim by name and the open of its staging file, the window
// in which no open-file identity exists yet. A second call that names the same
// staging entry through a hard link passes the name check, opens the file and
// holds it. When the first call then resumes, it must fail with
// ErrTempPathBusy without truncating or writing the stage of the second call
// and without touching its destination, and the second call must publish its
// complete content.
//
// Not parallel: it replaces the package-level afterAcquireTempPath seam.
func TestWriteFileTempPathRejectsAliasClaimedBeforeOwnerOpensStage(t *testing.T) { //nolint:paralleltest // Not parallel: see above.
	dir := t.TempDir()
	pathA := filepath.Join(dir, "a")
	pathB := filepath.Join(dir, "b")
	tmpA := pathA + ".tmp"
	tmpB := pathB + ".tmp"
	for path, content := range map[string]string{pathA: "oldA", pathB: "oldB"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A stage that an interrupted call left, and a second name for its file.
	if err := os.WriteFile(tmpA, []byte("stale-leftover-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(tmpA, tmpB); err != nil {
		t.Skipf("cannot create a hard link: %v", err)
	}

	held := make(chan struct{})
	resume := make(chan struct{})
	orig := afterAcquireTempPath
	t.Cleanup(func() { afterAcquireTempPath = orig })
	afterAcquireTempPath = func(tempPath string) {
		if tempPath == tmpA {
			close(held)
			<-resume
		}
	}
	var resumeOnce sync.Once
	resumeA := func() { resumeOnce.Do(func() { close(resume) }) }
	t.Cleanup(resumeA)

	aErr := make(chan error, 1)
	go func() {
		aErr <- WriteFile(pathA, []byte("AAAA"), Options{Perm: 0o600, TempPath: tmpA})
	}()
	select {
	case <-held:
	case err := <-aErr:
		t.Fatalf("first call ended before the open of its stage: %v", err)
	case <-time.After(stagingOwnerTimeout):
		t.Fatal("first call did not reach the open of its stage")
	}

	// The second call claims the same staging entry under another name and
	// stays inside BeforeWrite with the stage open and empty.
	ownerB := make(chan struct{})
	releaseB := make(chan struct{})
	var releaseBOnce sync.Once
	stopB := func() { releaseBOnce.Do(func() { close(releaseB) }) }
	t.Cleanup(stopB)
	bErr := make(chan error, 1)
	go func() {
		bErr <- WriteFile(pathB, []byte("BB"), Options{Perm: 0o600, TempPath: tmpB, BeforeWrite: func(*os.File) error {
			close(ownerB)
			<-releaseB
			return nil
		}})
	}()
	select {
	case <-ownerB:
	case err := <-bErr:
		t.Fatalf("second call ended before it held its stage: %v", err)
	case <-time.After(stagingOwnerTimeout):
		t.Fatal("second call did not reach BeforeWrite")
	}

	resumeA()
	select {
	case err := <-aErr:
		if !errors.Is(err, ErrTempPathBusy) {
			t.Fatalf("first call error = %v, want ErrTempPathBusy", err)
		}
	case <-time.After(stagingOwnerTimeout):
		t.Fatal("first call did not return")
	}
	if got := readString(t, tmpB); got != "" {
		t.Fatalf("rejected call changed the active stage: %q, want it empty", got)
	}
	if got := readString(t, pathA); got != "oldA" {
		t.Fatalf("destination of the rejected call changed: %q", got)
	}
	if got := readString(t, pathB); got != "oldB" {
		t.Fatalf("destination of the owner changed before its rename: %q", got)
	}

	stopB()
	select {
	case err := <-bErr:
		if err != nil {
			t.Fatalf("second call: %v", err)
		}
	case <-time.After(stagingOwnerTimeout):
		t.Fatal("second call did not finish")
	}
	if got := readString(t, pathB); got != "BB" {
		t.Fatalf("published content = %q, want BB", got)
	}
	if got := readString(t, pathA); got != "oldA" {
		t.Fatalf("destination of the rejected call = %q, want oldA", got)
	}

	// The claim of the rejected call is gone: the stage is free again.
	afterAcquireTempPath = nil
	if err := WriteFile(pathA, []byte("again"), Options{Perm: 0o600, TempPath: tmpA}); err != nil {
		t.Fatalf("write after both calls ended: %v", err)
	}
	if got := readString(t, pathA); got != "again" {
		t.Fatalf("content = %q, want again", got)
	}
}

// TestWriteFileTempPathDifferentNamesInOneDirectoryAreIndependent is the
// control of the alias test: another name in the same directory, also through
// an alias of the directory, is a different file and must not be busy.
func TestWriteFileTempPathDifferentNamesInOneDirectoryAreIndependent(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "real")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}
	path := filepath.Join(dir, "p")
	owner := startFixedStagingOwner(t, path, path+".tmp", []byte("AAAA"))
	if err := owner.awaitStaged(); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(link, "q")
	if err := WriteFile(other, []byte("BB"), Options{Perm: 0o600, TempPath: other + ".tmp"}); err != nil {
		t.Fatalf("write with a different staging name: %v", err)
	}
	if got := readString(t, filepath.Join(dir, "q")); got != "BB" {
		t.Fatalf("content = %q, want BB", got)
	}
	if err := owner.stop(); err != nil {
		t.Fatal(err)
	}
	if got := readString(t, path); got != "AAAA" {
		t.Fatalf("published content = %q, want AAAA", got)
	}
}

// WriteFileContext bounds a stalled final replacement by the caller deadline.
// A newer generation can publish while the stalled hook is still blocked, and
// releasing the hook later cannot overwrite it with stale content.
func TestWriteFileContextStalledReplaceHonorsDeadlineAndPreventsStaleOverwrite(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "p")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseFn)
	staleRenamed := make(chan error, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	first := make(chan error, 1)
	go func() {
		first <- WriteFileContext(ctx, time.Time{}, path, []byte("stale"), Options{
			Perm: 0o600,
			Replace: func(src, dst string) error {
				close(started)
				<-release
				err := os.Rename(src, dst)
				staleRenamed <- err
				return err
			},
		})
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("stalled replacement did not start")
	}
	select {
	case err := <-first:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("WriteFileContext error = %v, want context deadline exceeded", err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("WriteFileContext took %s, want it to end near the deadline", elapsed)
		}
	case <-time.After(time.Second):
		releaseFn()
		t.Fatal("WriteFileContext kept waiting for the stalled replacement")
	}

	newer := make(chan error, 1)
	go func() {
		newer <- WriteFileContext(context.Background(), time.Time{}, path, []byte("new"), Options{Perm: 0o600})
	}()
	select {
	case err := <-newer:
		if err != nil {
			t.Fatalf("newer generation: %v", err)
		}
	case <-time.After(2 * time.Second):
		releaseFn()
		t.Fatal("newer generation waited for the stalled replacement")
	}
	if got := readString(t, path); got != "new" {
		t.Fatalf("published content = %q, want new", got)
	}

	releaseFn()
	select {
	case err := <-staleRenamed:
		if err == nil {
			t.Fatal("stalled replacement renamed stale content after its deadline")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stalled replacement did not finish after release")
	}
	if got := readString(t, path); got != "new" {
		t.Fatalf("content after stale replacement = %q, want new", got)
	}
}

// Reconciliation keeps a replacement claim while its stage still exists and
// releases it once the stage is confirmed absent. A deferred stage therefore
// keeps newer writes out until its turn can be released safely.
func TestReconcileReplacementStageKeepsDeferredAndReleasesAbsent(t *testing.T) { //nolint:paralleltest // Replaces process-wide test hooks.
	dir := t.TempDir()
	path := filepath.Join(dir, "p")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(func() {
		releaseFn()
		_ = os.Chmod(dir, 0o700)
	})
	stageCh := make(chan string, 1)
	staleDone := make(chan error, 1)
	abandoned := make(chan struct{})
	var abandonedOnce sync.Once
	restoreAbandon := SetAfterAbandonAttemptForTest(func(string) {
		abandonedOnce.Do(func() { close(abandoned) })
	})
	t.Cleanup(restoreAbandon)
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	first := make(chan error, 1)
	go func() {
		first <- WriteFileContext(ctx, time.Time{}, path, []byte("stale"), Options{
			Perm: 0o600,
			Replace: func(src, dst string) error {
				stageCh <- src
				if err := os.Chmod(dir, 0o500); err != nil {
					return err
				}
				close(started)
				<-release
				err := os.Rename(src, dst)
				staleDone <- err
				return err
			},
		})
	}()
	select {
	case <-started:
	case err := <-first:
		t.Fatalf("first write ended before replacement started: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("stalled replacement did not start")
	}
	stage := <-stageCh
	select {
	case err := <-first:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("first write error = %v, want context deadline exceeded", err)
		}
	case <-time.After(2 * time.Second):
		releaseFn()
		t.Fatal("first write did not end at its deadline")
	}
	select {
	case <-abandoned:
		restoreAbandon()
	case <-time.After(2 * time.Second):
		t.Fatal("abandoned cleanup did not attempt removal")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stage); err != nil {
		releaseFn()
		t.Fatalf("deferred stage disappeared before reconciliation: %v", err)
	}
	if err := ReconcileReplacementStages(path, func(string) (bool, error) { return false, nil }); err != nil {
		releaseFn()
		t.Fatalf("reconcile existing stage: %v", err)
	}
	blockedCtx, blockedCancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer blockedCancel()
	if err := WriteFileContext(blockedCtx, time.Time{}, path, []byte("newer"), Options{Perm: 0o600}); !errors.Is(err, context.DeadlineExceeded) {
		releaseFn()
		t.Fatalf("newer write while deferred stage exists = %v, want deadline exceeded", err)
	}
	if err := os.Remove(stage); err != nil {
		releaseFn()
		t.Fatal(err)
	}
	if err := ReconcileReplacementStages(path, func(stage string) (bool, error) {
		if _, err := os.Lstat(stage); errors.Is(err, os.ErrNotExist) {
			return true, nil
		} else if err != nil {
			return false, err
		}
		return false, nil
	}); err != nil {
		releaseFn()
		t.Fatalf("reconcile absent stage: %v", err)
	}
	if err := WriteFileContext(context.Background(), time.Time{}, path, []byte("newer"), Options{Perm: 0o600}); err != nil {
		releaseFn()
		t.Fatalf("newer write after stage released: %v", err)
	}
	releaseFn()
	select {
	case err := <-staleDone:
		if err == nil {
			t.Fatal("stalled replacement renamed the removed stage")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stalled replacement did not finish after release")
	}
	if got := readString(t, path); got != "newer" {
		t.Fatalf("content after stale release = %q, want newer", got)
	}
}

func TestWriteFileTempPathOwnershipReleasedAfterSuccessAndFailures(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "p")
	tmp := path + ".tmp"

	failures := map[string]Options{
		"before write": {BeforeWrite: func(*os.File) error { return errFake }},
		"replace":      {Replace: func(string, string) error { return errFake }},
	}
	for name, opts := range failures {
		opts.Perm, opts.TempPath = 0o600, tmp
		if err := WriteFile(path, []byte("x"), opts); !errors.Is(err, errFake) {
			t.Fatalf("%s: error = %v, want errFake", name, err)
		}
		if err := WriteFile(path, []byte("ok-"+name), Options{Perm: 0o600, TempPath: tmp}); err != nil {
			t.Fatalf("%s: write after failure: %v", name, err)
		}
		if got := readString(t, path); got != "ok-"+name {
			t.Fatalf("%s: content = %q", name, got)
		}
	}
	// A rejected path never claims ownership either.
	if err := WriteFile(path, []byte("x"), Options{Perm: 0o600, TempPath: path}); err == nil {
		t.Fatal("TempPath equal to the destination was accepted")
	}
	if err := WriteFile(path, []byte("z"), Options{Perm: 0o600, TempPath: tmp}); err != nil {
		t.Fatal(err)
	}
}

// TestWriteFileTempPathFailedStageRemovesBeforeRelease overlaps a failing
// writer and a successful writer on one fixed TempPath. The failed writer must
// remove its staging file before it releases the claim, so the successful
// writer can take ownership and publish without the failed writer's cleanup
// unlinking its staging file.
//
// Not parallel: it replaces the package-level afterReleaseTempPath seam.
func TestWriteFileTempPathFailedStageRemovesBeforeRelease(t *testing.T) { //nolint:paralleltest // Not parallel: see above.
	dir := t.TempDir()
	path := filepath.Join(dir, "p")
	tmp := path + ".tmp"
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	orig := afterReleaseTempPath
	t.Cleanup(func() { afterReleaseTempPath = orig })

	g2Started := make(chan struct{})
	allowG2 := make(chan struct{})
	g2Done := make(chan error, 1)
	g1Done := make(chan error, 1)
	var hook struct {
		called   bool
		released bool
		statErr  error
		g2Ready  bool
	}
	var once sync.Once
	afterReleaseTempPath = func(tempPath string) {
		if filepath.Clean(tempPath) != filepath.Clean(tmp) {
			return
		}
		once.Do(func() {
			hook.called = true
			_, hook.statErr = os.Stat(tmp)
			hook.released = errors.Is(hook.statErr, fs.ErrNotExist)
			go func() {
				g2Done <- WriteFile(path, []byte("new"), Options{
					Perm:     0o600,
					TempPath: tmp,
					BeforeWrite: func(*os.File) error {
						close(g2Started)
						<-allowG2
						return nil
					},
				})
			}()
			select {
			case <-g2Started:
				hook.g2Ready = true
			case <-time.After(stagingOwnerTimeout):
			}
		})
	}

	go func() {
		g1Done <- WriteFile(path, []byte("failed"), Options{
			Perm:        0o600,
			TempPath:    tmp,
			BeforeWrite: func(*os.File) error { return errFake },
		})
	}()
	var g1Err error
	select {
	case g1Err = <-g1Done:
	case <-time.After(2 * stagingOwnerTimeout):
		t.Fatal("failed write did not finish")
	}
	if !hook.called {
		t.Fatal("the failed write released its staging claim without calling the release hook")
	}
	close(allowG2)
	var g2Err error
	select {
	case g2Err = <-g2Done:
	case <-time.After(2 * stagingOwnerTimeout):
		t.Fatal("successful write did not finish")
	}
	if !hook.released {
		t.Fatalf("staging file still existed when the failed write released its claim: stat error %v", hook.statErr)
	}
	if !hook.g2Ready {
		t.Fatal("the successful write did not reach BeforeWrite while the first writer was releasing")
	}
	if !errors.Is(g1Err, errFake) {
		t.Fatalf("failed write error = %v, want errFake", g1Err)
	}
	if g2Err != nil {
		t.Fatalf("overlapping successful write: %v", g2Err)
	}
	if got := readString(t, path); got != "new" {
		t.Fatalf("published content = %q, want new", got)
	}
	if _, err := os.Stat(tmp); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("staging file left behind: %v", err)
	}
}

func TestWriteFileTempPathReusesStagedFileOfInterruptedProcess(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "p")
	tmp := path + ".tmp"
	// A crashed process left a longer staged file; no WriteFile owns it.
	if err := os.WriteFile(tmp, []byte("stale-leftover-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(path, []byte("new"), Options{Perm: 0o600, TempPath: tmp}); err != nil {
		t.Fatal(err)
	}
	if got := readString(t, path); got != "new" {
		t.Fatalf("content = %q, want new", got)
	}
	if _, err := os.Stat(tmp); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("staging file left behind: %v", err)
	}
}

// expiringContext is a context that is live until end is called and then
// reports context.DeadlineExceeded, as a context does after its deadline. The
// test decides when the deadline passes, so no wall-clock timer can race the
// first rename attempt: a scheduler pause cannot end the context early.
type expiringContext struct {
	context.Context
	expired atomic.Bool
	cancel  context.CancelFunc
}

func newExpiringContext() *expiringContext {
	inner, cancel := context.WithCancel(context.Background())
	return &expiringContext{Context: inner, cancel: cancel}
}

// end makes the deadline pass: Err reports DeadlineExceeded and Done closes.
func (c *expiringContext) end() {
	c.expired.Store(true)
	c.cancel()
}

func (c *expiringContext) Err() error {
	if c.expired.Load() {
		return context.DeadlineExceeded
	}
	return c.Context.Err()
}

func TestReplaceWithRetryReturnsContextErrorWhenBudgetEndsWithContext(t *testing.T) {
	t.Parallel()
	const budget = 20 * time.Millisecond
	cases := []struct {
		name string
		// ctxFor returns a live context, the function that ends it (called
		// during the first rename), and the function that releases it.
		ctxFor func() (ctx context.Context, end, release func())
		want   error
	}{
		{"canceled", func() (context.Context, func(), func()) {
			ctx, cancel := context.WithCancel(context.Background())
			return ctx, cancel, cancel
		}, context.Canceled},
		{"deadline", func() (context.Context, func(), func()) {
			ctx := newExpiringContext()
			return ctx, ctx.end, ctx.cancel
		}, context.DeadlineExceeded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Repeat so both select orders (timer first, ctx first) occur.
			for i := range 20 {
				ctx, end, release := tc.ctxFor()
				attempts := 0
				err := replaceWithRetry(ctx, "a", "b", budget, func(string, string) error {
					attempts++
					// The context is live when the rename starts, because
					// the check before the first attempt passed. The rename
					// outlasts the budget and the context ends during it.
					end()
					<-ctx.Done()
					time.Sleep(2 * budget)
					return errTestSharing
				}, isTestSharing, time.Millisecond)
				release()
				if !errors.Is(err, tc.want) || errors.Is(err, errTestSharing) {
					t.Fatalf("run %d: err = %v, want %v", i, err, tc.want)
				}
				if attempts != 1 {
					t.Fatalf("run %d: attempts = %d, want 1", i, attempts)
				}
			}
		})
	}
}

// TestReplaceWithRetryReturnsDeadlineErrorWithoutRenameWhenDeadlineAlreadyPassed
// covers a context whose deadline passed before the first rename starts, for
// example because the caller was paused. The check before the first attempt
// reports the context error, and no rename runs.
func TestReplaceWithRetryReturnsDeadlineErrorWithoutRenameWhenDeadlineAlreadyPassed(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Hour))
	defer cancel()
	attempts := 0
	err := replaceWithRetry(ctx, "a", "b", 20*time.Millisecond, func(string, string) error {
		attempts++
		return errTestSharing
	}, isTestSharing, time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errTestSharing) {
		t.Fatalf("err = %v, want %v", err, context.DeadlineExceeded)
	}
	if attempts != 0 {
		t.Fatalf("attempts = %d, want 0", attempts)
	}
}

func TestReplaceWithRetryKeepsTransientErrorWhenContextIsLiveAtExhaustion(t *testing.T) {
	t.Parallel()
	attempts := 0
	err := replaceWithRetry(t.Context(), "a", "b", 5*time.Millisecond, func(string, string) error {
		attempts++
		return errTestSharing
	}, isTestSharing, time.Millisecond)
	if !errors.Is(err, errTestSharing) || attempts < 1 {
		t.Fatalf("err = %v attempts = %d, want the transient error", err, attempts)
	}
}

// scriptedContext is a context whose Err result depends on how often Err has
// been called, so a test can end the context at an exact step of
// replaceWithRetry. Done never closes: the retry timer, not the context, must
// wake the wait, which a real canceled context cannot guarantee because select
// picks a ready case at random. onErr, when set, runs before Err returns.
type scriptedContext struct {
	context.Context
	calls atomic.Int32
	// errAt returns the result of the n-th call of Err (1-based).
	errAt func(n int) error
	// onErr, when set, runs on the n-th call before Err returns.
	onErr func(n int)
}

func (c *scriptedContext) Done() <-chan struct{} { return nil }

func (c *scriptedContext) Err() error {
	n := int(c.calls.Add(1))
	if c.onErr != nil {
		c.onErr(n)
	}
	return c.errAt(n)
}

func newScriptedContext(errAt func(n int) error) *scriptedContext {
	return &scriptedContext{Context: context.Background(), errAt: errAt}
}

// TestReplaceWithRetryReturnsContextErrorWhenContextEndsAfterTimerStarts
// reaches the branch after the retry timer fired and the budget is used up.
// The first rename is instant, so the budget is not exhausted when the timer
// starts; the context ends only after the first Err call, so the exhaustion
// check after the timer must report it.
func TestReplaceWithRetryReturnsContextErrorWhenContextEndsAfterTimerStarts(t *testing.T) {
	t.Parallel()
	const budget = 20 * time.Millisecond
	cases := []struct {
		name  string
		errAt func(n int) error
		want  error
	}{
		{"canceled", func(n int) error {
			if n > 1 {
				return context.Canceled
			}
			return nil
		}, context.Canceled},
		{"deadline exceeded", func(n int) error {
			if n > 1 {
				return context.DeadlineExceeded
			}
			return nil
		}, context.DeadlineExceeded},
		// Control: a live context keeps the transient error, so the two
		// cases above fail only because the context error wins.
		{"live context", func(int) error { return nil }, errTestSharing},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := newScriptedContext(tc.errAt)
			attempts := 0
			// The interval is far longer than the budget, so the pause is
			// capped at the remaining budget and the timer ends at the
			// deadline.
			err := replaceWithRetry(ctx, "a", "b", budget, func(string, string) error {
				attempts++
				return errTestSharing
			}, isTestSharing, time.Hour)
			if !errors.Is(err, tc.want) || (tc.want != errTestSharing && errors.Is(err, errTestSharing)) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if attempts != 1 {
				t.Fatalf("attempts = %d, want 1", attempts)
			}
		})
	}
}

// TestReplaceWithRetryDoesNotStartRenameAfterDeadline covers a retry that is
// reached on time but whose context check returns after the deadline: rename
// must not start then. It runs on the fake clock of testing/synctest, so a
// scheduling delay cannot use up the budget before that check starts.
func TestReplaceWithRetryDoesNotStartRenameAfterDeadline(t *testing.T) {
	t.Parallel()
	const budget = 50 * time.Millisecond
	cases := []struct {
		name  string
		errAt func(n int) error
		want  error
	}{
		{"keeps the last transient error", func(int) error { return nil }, errTestSharing},
		// The context ends while the late check runs; it keeps precedence.
		{"context error wins", func(n int) error {
			if n >= 3 {
				return context.Canceled
			}
			return nil
		}, context.Canceled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx := newScriptedContext(tc.errAt)
				// The second Err call is the one before the second attempt; it
				// returns only after the budget is gone.
				ctx.onErr = func(n int) {
					if n == 2 {
						time.Sleep(3 * budget)
					}
				}
				attempts := 0
				err := replaceWithRetry(ctx, "a", "b", budget, func(string, string) error {
					attempts++
					return errTestSharing
				}, isTestSharing, time.Millisecond)
				if !errors.Is(err, tc.want) || (tc.want != errTestSharing && errors.Is(err, errTestSharing)) {
					t.Fatalf("err = %v, want %v", err, tc.want)
				}
				if attempts != 1 {
					t.Fatalf("attempts = %d, want 1: rename started after the deadline", attempts)
				}
				// The first check, the late check and the check at exhaustion.
				if calls := ctx.calls.Load(); calls != 3 {
					t.Fatalf("context checks = %d, want 3: the late check did not run", calls)
				}
			})
		})
	}
}

// TestReplaceWithRetryFirstAttemptRunsAfterLateContextCheck keeps the first
// attempt unconditional: a zero or spent budget never prevents it, even when
// the context check itself is slow.
func TestReplaceWithRetryFirstAttemptRunsAfterLateContextCheck(t *testing.T) {
	t.Parallel()
	ctx := newScriptedContext(func(int) error { return nil })
	ctx.onErr = func(int) { time.Sleep(30 * time.Millisecond) }
	attempts := 0
	err := replaceWithRetry(ctx, "a", "b", 10*time.Millisecond, func(string, string) error {
		attempts++
		return errTestSharing
	}, isTestSharing, time.Millisecond)
	if !errors.Is(err, errTestSharing) || attempts != 1 {
		t.Fatalf("err = %v attempts = %d, want the transient error after 1 attempt", err, attempts)
	}
}

// TestWriteFileTempPathRejectsAliasWhileOwnerObservesPublication checks that
// the claim on a fixed staging file lasts through the publication. The owner
// renames its stage to the destination and still runs in ObserveReplace; a
// second name of the same file (a hard link) must not let a contender open
// and truncate the file that the owner has published.
func TestWriteFileTempPathRejectsAliasWhileOwnerObservesPublication(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pathA := filepath.Join(dir, "a")
	pathB := filepath.Join(dir, "b")
	tmpA := pathA + ".tmp"
	tmpB := pathB + ".tmp"
	for path, content := range map[string]string{pathA: "oldA", pathB: "oldB"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A stage that an interrupted call left, and a second name for its file.
	if err := os.WriteFile(tmpA, []byte("stale-leftover-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(tmpA, tmpB); err != nil {
		t.Skipf("cannot create a hard link: %v", err)
	}

	published := make(chan struct{})
	resume := make(chan struct{})
	var resumeOnce sync.Once
	resumeA := func() { resumeOnce.Do(func() { close(resume) }) }
	t.Cleanup(resumeA)
	aErr := make(chan error, 1)
	go func() {
		aErr <- WriteFile(pathA, []byte("AAAA"), Options{Perm: 0o600, TempPath: tmpA, ObserveReplace: func(attempt int, err error) {
			if err == nil {
				close(published)
				<-resume
			}
		}})
	}()
	select {
	case <-published:
	case err := <-aErr:
		t.Fatalf("first call ended before its publication was observed: %v", err)
	case <-time.After(stagingOwnerTimeout):
		t.Fatal("first call did not publish")
	}

	// The staging name of the owner is gone, and the alias reaches the file
	// that now is the destination of the owner.
	if _, err := os.Stat(tmpA); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("staging name after the rename: %v", err)
	}
	err := WriteFile(pathB, []byte("BB"), Options{Perm: 0o600, TempPath: tmpB})
	if !errors.Is(err, ErrTempPathBusy) {
		t.Fatalf("contender through the alias = %v, want ErrTempPathBusy", err)
	}
	if got, readErr := os.ReadFile(pathA); readErr != nil || string(got) != "AAAA" {
		t.Fatalf("destination of the owner = %q, %v; want AAAA", got, readErr)
	}
	if got, readErr := os.ReadFile(pathB); readErr != nil || string(got) != "oldB" {
		t.Fatalf("destination of the contender = %q, %v; want oldB", got, readErr)
	}

	resumeA()
	select {
	case err := <-aErr:
		if err != nil {
			t.Fatalf("first call: %v", err)
		}
	case <-time.After(stagingOwnerTimeout):
		t.Fatal("first call did not finish")
	}
	if got, readErr := os.ReadFile(pathA); readErr != nil || string(got) != "AAAA" {
		t.Fatalf("destination of the owner after it finished = %q, %v; want AAAA", got, readErr)
	}
}

// A destination that is a symbolic link loop cannot be resolved, but the final
// rename replaces the link entry without resolving it, so a fixed staging path
// must still publish over it.
func TestWriteFileTempPathReplacesUnresolvableDestinationSymlink(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "p")
	tmp := path + ".tmp"
	if err := os.Symlink("p", path); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}
	if err := WriteFile(path, []byte("new"), Options{Perm: 0o600, TempPath: tmp}); err != nil {
		t.Fatalf("write over a symbolic link loop: %v", err)
	}
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		t.Fatalf("destination after the write: %v, %v; want a regular file", st, err)
	}
	if got := readString(t, path); got != "new" {
		t.Fatalf("destination = %q, want new", got)
	}
	if names := dirNames(t, dir); len(names) != 1 {
		t.Fatalf("directory entries = %v, want only the destination", names)
	}
}

// A destination that is a dangling symbolic link to the fixed staging name is
// replaced by the rename. Opening the staging file creates the link target, but
// that is not an alias of the destination entry, so the write must succeed.
func TestWriteFileTempPathReplacesDestinationSymlinkToStagingName(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "p")
	tmp := path + ".tmp"
	if err := os.Symlink("p.tmp", path); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}
	if err := WriteFile(path, []byte("new"), Options{Perm: 0o600, TempPath: tmp}); err != nil {
		t.Fatalf("write over a dangling symbolic link to the staging name: %v", err)
	}
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		t.Fatalf("destination after the write: %v, %v; want a regular file", st, err)
	}
	if got := readString(t, path); got != "new" {
		t.Fatalf("destination = %q, want new", got)
	}
	if names := dirNames(t, dir); len(names) != 1 {
		t.Fatalf("directory entries = %v, want only the destination", names)
	}
}
