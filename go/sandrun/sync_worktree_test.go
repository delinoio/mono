// SPDX-License-Identifier: Apache-2.0

//go:build unix

package sandrun

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

type directorySwap string

const (
	// swapAroundGit replaces the directory only while a Git command runs.
	swapAroundGit directorySwap = "around"
	// swapForGood replaces the directory before the first Git command reads it.
	swapForGood directorySwap = "forGood"
)

// installSwapShim puts a git shim first on PATH. The shim puts replacement at
// the path of dir as swap says, so a Git command that resolves the path reads
// the replacement.
func installSwapShim(t *testing.T, dir, replacement string, swap directorySwap) {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	shimDir := t.TempDir()
	shim := `#!/bin/sh
in=$SANDRUN_TEST_DIR
out=$SANDRUN_TEST_DIR.moved
if [ ! -e "$out" ]; then
	mv "$in" "$out" && mv "$SANDRUN_TEST_REPLACEMENT" "$in" || exit 99
fi
# The original PATH keeps a git wrapper from finding this shim again.
PATH="$SANDRUN_TEST_GIT_PATH" "$SANDRUN_TEST_REAL_GIT" "$@"
status=$?
if [ "$SANDRUN_TEST_SWAP" = around ]; then
	mv "$in" "$SANDRUN_TEST_REPLACEMENT" && mv "$out" "$in" || exit 99
fi
exit $status
`
	if err := os.WriteFile(filepath.Join(shimDir, "git"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SANDRUN_TEST_DIR", dir)
	t.Setenv("SANDRUN_TEST_REPLACEMENT", replacement)
	t.Setenv("SANDRUN_TEST_SWAP", string(swap))
	t.Setenv("SANDRUN_TEST_REAL_GIT", realGit)
	path := os.Getenv("PATH")
	t.Setenv("SANDRUN_TEST_GIT_PATH", path)
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+path)
}

// newSwapRepos returns a worktree and a replacement that select different
// paths.
func newSwapRepos(t *testing.T) (dir, replacement string) {
	t.Helper()
	dir = newRepo(t, map[string]string{"shared.txt": "original", "original.txt": "o"}, map[string]string{"untracked.txt": "u", "ignored.txt": "i"}, "ignored.txt\n")
	replacement = newRepo(t, map[string]string{"shared.txt": "replacement", "replacement.txt": "r"}, map[string]string{"ignored.txt": "not ignored here"}, "original.txt\n")
	return dir, replacement
}

// forEachGitBinding runs test with the Git command of Linux and with the one of
// the other Unix systems. It changes process state, so it is not parallel.
func forEachGitBinding(t *testing.T, test func(t *testing.T)) {
	t.Helper()
	for name, fdDir := range map[string]string{"descriptor": procSelfFd, "checked directory": filepath.Join(t.TempDir(), "absent")} {
		t.Run(name, func(t *testing.T) {
			previous := procSelfFd
			procSelfFd = fdDir
			t.Cleanup(func() { procSelfFd = previous })
			test(t)
		})
	}
}

func listedPaths(list *localList) []string {
	var paths []string
	for _, f := range list.files {
		paths = append(paths, f.rel)
	}
	return paths
}

var originalPaths = []string{".gitignore", "original.txt", "shared.txt", "untracked.txt"}

func TestListLocalFilesKeepsGitInOpenedDirectory(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process state.
	forEachGitBinding(t, func(t *testing.T) {
		dir, replacement := newSwapRepos(t)
		root := openTestSyncRoot(t, dir)
		installSwapShim(t, dir, replacement, swapAroundGit)
		list, err := listLocalFiles(t.Context(), root, sandrunv1.GuestOs_GUEST_OS_LINUX)
		if err != nil {
			t.Fatal(err)
		}
		if got := listedPaths(list); !slices.Equal(got, originalPaths) {
			t.Fatalf("listed paths = %v, want %v", got, originalPaths)
		}
	})
}

func TestListLocalFilesRejectsReplacedDirectory(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process state.
	forEachGitBinding(t, func(t *testing.T) {
		dir, replacement := newSwapRepos(t)
		root := openTestSyncRoot(t, dir)
		if err := os.Rename(dir, dir+".moved"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir + ".moved") })
		if err := os.Rename(replacement, dir); err != nil {
			t.Fatal(err)
		}
		list, err := listLocalFiles(t.Context(), root, sandrunv1.GuestOs_GUEST_OS_LINUX)
		var changed *syncFileChangedError
		if list != nil || !errors.As(err, &changed) || changed.reason != syncRootChanged {
			t.Fatalf("listLocalFiles = (%+v, %v), want the changed directory error", list, err)
		}
	})
}

func TestSyncRejectsDirectoryReplacedDuringDiscovery(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process state.
	forEachGitBinding(t, func(t *testing.T) {
		c, srv, org := newTestClient(t, "")
		ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
		dir, replacement := newSwapRepos(t)
		installSwapShim(t, dir, replacement, swapForGood)
		res, err := c.Sync(t.Context(), SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
		var changed *syncFileChangedError
		if res != nil || !errors.As(err, &changed) || changed.reason != syncRootChanged {
			t.Fatalf("Sync = (%+v, %v), want the changed directory error", res, err)
		}
		if execs, writes := srv.Calls(execProc), srv.Calls(writeProc); execs != 0 || writes != 0 {
			t.Fatalf("Sync made %d execs and %d writes", execs, writes)
		}
	})
}

// Git must also enter a local directory whose path is relative, reads as an
// option of cd or is a symbolic link.
func TestListLocalFilesAcceptsIndirectDirectoryPath(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process state.
	forEachGitBinding(t, func(t *testing.T) {
		dir, _ := newSwapRepos(t)
		t.Chdir(t.TempDir())
		if err := os.Symlink(dir, "-"); err != nil {
			t.Fatal(err)
		}
		list, err := listLocalFiles(t.Context(), openTestSyncRoot(t, "-"), sandrunv1.GuestOs_GUEST_OS_LINUX)
		if err != nil {
			t.Fatal(err)
		}
		if got := listedPaths(list); !slices.Equal(got, originalPaths) {
			t.Fatalf("listed paths = %v, want %v", got, originalPaths)
		}
	})
}
