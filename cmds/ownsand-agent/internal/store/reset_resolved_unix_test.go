// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// resolvedRootFixture builds a state root whose lexical and physical
// spellings differ. base/link points at base/real/sub, so base/link/../state
// is base/real/state in the kernel but base/state after lexical cleaning.
// Both state directories hold a sentinel file.
type resolvedRootFixture struct {
	spelled        string
	resolved       string
	lexical        string
	resolvedMarker string
	lexicalMarker  string
}

func newResolvedRootFixture(t *testing.T) resolvedRootFixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := resolvedRootFixture{
		spelled:  filepath.Join(base, "link") + string(filepath.Separator) + ".." + string(filepath.Separator) + "state",
		resolved: filepath.Join(base, "real", "state"),
		lexical:  filepath.Join(base, "state"),
	}
	if err := os.MkdirAll(filepath.Join(base, "real", "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("real", "sub"), filepath.Join(base, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for _, dir := range []string{f.resolved, f.lexical} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f.resolvedMarker = filepath.Join(f.resolved, "sentinel")
	f.lexicalMarker = filepath.Join(f.lexical, "sentinel")
	for _, marker := range []string{f.resolvedMarker, f.lexicalMarker} {
		if err := os.WriteFile(marker, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func requireExists(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

func requireAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s still exists: %v", path, err)
	}
}

func TestResolveStateDirMatchesOpen(t *testing.T) {
	t.Parallel()
	f := newResolvedRootFixture(t)
	got, err := ResolveStateDir(f.spelled)
	if err != nil {
		t.Fatal(err)
	}
	if got != f.resolved {
		t.Fatalf("ResolveStateDir = %q, want %q", got, f.resolved)
	}
	if _, err := ResolveStateDir(""); err == nil {
		t.Fatal("ResolveStateDir accepted an empty directory")
	}
}

func TestResetDirDeletesResolvedRootNotLexicalRoot(t *testing.T) {
	t.Parallel()
	f := newResolvedRootFixture(t)
	if err := ResetDir(f.spelled); err != nil {
		t.Fatalf("ResetDir: %v", err)
	}
	requireAbsent(t, f.resolvedMarker)
	requireExists(t, f.lexicalMarker)
	requireExists(t, filepath.Join(f.resolved, EnrollmentLockFile))
	requireAbsent(t, filepath.Join(f.lexical, EnrollmentLockFile))
}

func TestResetDirLockOnResolvedRootBlocksReset(t *testing.T) {
	t.Parallel()
	f := newResolvedRootFixture(t)
	// Startup opens the resolved root, so its lock is the one that reset
	// must contend with.
	st, err := Open(f.spelled)
	if err != nil {
		t.Fatal(err)
	}
	if st.Dir() != f.resolved {
		t.Fatalf("Open resolved %q, want %q", st.Dir(), f.resolved)
	}
	unlock := lockEnrollment(t, st)
	defer unlock()

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := ResetDirContext(ctx, f.spelled); !errors.Is(err, ErrEnrollmentBusy) {
		t.Fatalf("reset error %v, want %v", err, ErrEnrollmentBusy)
	}
	requireExists(t, f.resolvedMarker)
	requireExists(t, f.lexicalMarker)
}

func TestResetDirBeforeWipeFailurePreservesResolvedRoot(t *testing.T) {
	t.Parallel()
	f := newResolvedRootFixture(t)
	stopErr := errors.New("VM exit unconfirmed")
	err := ResetDirBeforeWipe(f.spelled, func() error { return stopErr })
	if !errors.Is(err, stopErr) {
		t.Fatalf("reset error %v, want %v", err, stopErr)
	}
	requireExists(t, f.resolvedMarker)
	requireExists(t, f.lexicalMarker)
}

func TestResetDirAbsentResolvedRootStaysAbsent(t *testing.T) {
	t.Parallel()
	f := newResolvedRootFixture(t)
	// filepath.Dir and filepath.Join clean "link/.." away, which would hand
	// ResetDirBeforeWipe the lexical path <base>/missing. Split keeps the raw
	// parent spelling, so the argument stays <base>/link/../missing, whose
	// kernel resolution is <base>/real/missing.
	parent, _ := filepath.Split(f.spelled)
	missing := parent + "missing"
	if missing == filepath.Clean(missing) {
		t.Fatalf("argument %q is already clean; the symlinked parent was lost", missing)
	}
	lexicalMissing := filepath.Join(filepath.Dir(f.lexical), "missing")
	physicalMissing := filepath.Join(filepath.Dir(f.resolved), "missing")
	// A decoy at the lexical path catches an implementation that cleans the
	// argument before resolving it.
	if err := os.MkdirAll(lexicalMissing, 0o700); err != nil {
		t.Fatal(err)
	}
	decoyMarker := filepath.Join(lexicalMissing, "sentinel")
	if err := os.WriteFile(decoyMarker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	requireAbsent(t, physicalMissing)

	called := false
	if err := ResetDirBeforeWipe(missing, func() error { called = true; return nil }); err != nil {
		t.Fatalf("ResetDirBeforeWipe: %v", err)
	}
	if called {
		t.Fatal("callback ran for an absent root")
	}
	requireAbsent(t, physicalMissing)
	requireExists(t, decoyMarker)
}

// symlinkedRootFixture builds a state root that is a symbolic link to a
// directory holding a sentinel file.
func symlinkedRootFixture(t *testing.T) (root, target, marker string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target = filepath.Join(base, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	marker = filepath.Join(target, "sentinel")
	if err := os.WriteFile(marker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	root = filepath.Join(base, "root")
	if err := os.Symlink(target, root); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	return root, target, marker
}

func TestResetDirRejectsSymlinkedRoot(t *testing.T) {
	t.Parallel()
	root, target, marker := symlinkedRootFixture(t)
	called := false
	err := ResetDirBeforeWipe(root, func() error { called = true; return nil })
	if err == nil {
		t.Fatal("ResetDir accepted a symbolic link as the state root")
	}
	if errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reset error %v reports an absent root", err)
	}
	if called {
		t.Fatal("callback ran for a symbolic link root")
	}
	requireExists(t, marker)
	requireAbsent(t, filepath.Join(target, EnrollmentLockFile))
	if info, err := os.Lstat(root); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("root link changed: %v %v", info, err)
	}
}

func TestResetDirRejectsDanglingSymlinkRoot(t *testing.T) {
	t.Parallel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(base, "missing")
	root := filepath.Join(base, "root")
	if err := os.Symlink(missing, root); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := ResetDir(root); err == nil {
		t.Fatal("ResetDir accepted a dangling symbolic link as the state root")
	}
	requireAbsent(t, missing)
	if _, err := os.Lstat(root); err != nil {
		t.Fatalf("root link removed: %v", err)
	}
}

func TestResetDirRepairsDamagedLayoutInValidRoot(t *testing.T) {
	t.Parallel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "state")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	// A regular file where Open requires the images directory.
	damaged := filepath.Join(root, "images")
	if err := os.WriteFile(damaged, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ResetDir(root); err != nil {
		t.Fatalf("ResetDir: %v", err)
	}
	requireAbsent(t, damaged)
	requireExists(t, filepath.Join(root, EnrollmentLockFile))
}
