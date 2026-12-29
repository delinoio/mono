// SPDX-License-Identifier: Apache-2.0

//go:build unix

package sandrun

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestNestedWorktreeGitfileSwapToFIFODoesNotBlock(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "worktree"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitfile := filepath.Join(dir, "worktree", ".git")
	if err := os.WriteFile(gitfile, []byte("gitdir: ../.git/worktrees/worktree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	nested := newNestedWorktrees(root)
	nested.beforeGitFileOpen = func(name string) {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Errorf("remove gitfile before open: %v", err)
			return
		}
		if err := syscall.Mkfifo(filepath.Join(dir, name), 0o600); err != nil {
			t.Errorf("replace gitfile with FIFO: %v", err)
		}
	}

	result := make(chan bool, 1)
	go func() { result <- nested.isRoot("worktree") }()
	select {
	case isRoot := <-result:
		if isRoot {
			t.Fatal("FIFO was recognized as a nested worktree gitfile")
		}
	case <-time.After(2 * time.Second):
		// Release an implementation that blocks in open(2), so the test leaves
		// no stuck goroutine when reporting the regression.
		fifo, err := os.OpenFile(filepath.Join(dir, "worktree", ".git"), os.O_WRONLY, 0)
		if err != nil {
			t.Fatalf("release blocked FIFO open: %v", err)
		}
		_ = fifo.Close()
		<-result
		t.Fatal("opening a swapped gitfile FIFO blocked")
	}
}
