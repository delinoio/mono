// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

const writeProc = "/delino.sandrun.v1.DevSessionService/WriteDevSessionFile"
const execProc = "/delino.sandrun.v1.DevSessionService/ExecDevSession"

// newRepo creates a Git working tree with the given files (content by
// slash path) and commits the tracked ones.
func newRepo(t *testing.T, tracked, untracked map[string]string, gitignore string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	// Skip host template files and use the object format of the test gitlink.
	git(t, dir, "init", "-q", "--template=", "--object-format=sha1")
	// Git uses the default XDG ignore file even without a global config.
	git(t, dir, "config", "--local", "core.excludesFile", os.DevNull)
	// Likewise for the default XDG attributes file, which GIT_CONFIG_GLOBAL
	// does not cover. Set it before the first "git add" so that a host rule such
	// as working-tree-encoding cannot change the staged content.
	git(t, dir, "config", "--local", "core.attributesFile", os.DevNull)
	write := func(files map[string]string) {
		for p, content := range files {
			full := filepath.Join(dir, filepath.FromSlash(p))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	write(tracked)
	if gitignore != "" {
		write(map[string]string{".gitignore": gitignore})
	}
	git(t, dir, "add", "-A")
	// A Git wrapper can set the author and committer after we clear the
	// environment. Write the initial fixture commit with its own identity
	// so the test stays independent of the host even with such a wrapper.
	tree := strings.TrimSpace(git(t, dir, "write-tree"))
	const identity = "t <t@example.com> 1700000000 +0000"
	commit := "tree " + tree + "\nauthor " + identity + "\ncommitter " + identity + "\n\ninit\n"
	id := gitWithInput(t, dir, strings.NewReader(commit), "hash-object", "-t", "commit", "-w", "--stdin")
	git(t, dir, "update-ref", "HEAD", strings.TrimSpace(id))
	write(untracked)
	return dir
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return gitWithInput(t, dir, nil, args...)
}

func gitWithInput(t *testing.T, dir string, input io.Reader, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Stdin = input
	// Callers parse object IDs and NUL-separated paths, so keep stdout apart from
	// stderr: GIT_TRACE and similar variables write diagnostics to stderr.
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v: %v: %s%s", args, err, stdout.String(), stderr.String())
	}
	return stdout.String()
}

func openTestSyncRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func readGuest(t *testing.T, ds *sandrunv1.DevSession, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(ds.GetWorkspacePath(), rel))
	if err != nil {
		t.Fatalf("guest file %s: %v", rel, err)
	}
	return string(b)
}

func guestManifest(t *testing.T, ds *sandrunv1.DevSession) manifest {
	t.Helper()
	b, err := os.ReadFile(ds.GetWorkspacePath() + manifestSuffix)
	if err != nil {
		t.Fatal(err)
	}
	var m manifest
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSyncFileSelectionAndIncrementalChanges(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	needPOSIX(t)
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	if err := os.Mkdir(filepath.Join(xdg, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(xdg, "git", "ignore"), []byte("a.txt\nnew.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	dir := newRepo(t,
		map[string]string{"a.txt": "a", "src/main.go": "package main", "old.txt": "old", "run.sh": "#!/bin/sh\necho hi\n"},
		map[string]string{"new.txt": "untracked", "build/out.bin": "ignored", "debug.log": "ignored"},
		"build/\n*.log\n")
	git(t, dir, "ls-files", "--error-unmatch", "--", "a.txt")
	if err := os.Chmod(filepath.Join(dir, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("src/main.go", filepath.Join(dir, "link.go")); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var phases []TransferPhase
	res, err := c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir, Progress: func(p TransferProgress) {
		if len(phases) == 0 || phases[len(phases)-1] != p.Phase {
			phases = append(phases, p.Phase)
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	// .gitignore, a.txt, link.go, new.txt, old.txt, run.sh, src/main.go
	if res.Uploaded != 7 || res.Deleted != 0 || res.Skipped != 0 || res.BytesSent == 0 {
		t.Fatalf("first sync = %+v", res)
	}
	if !slices.Contains(phases, TransferUploading) || phases[len(phases)-1] != TransferDone {
		t.Fatalf("phases %v", phases)
	}
	if readGuest(t, ds, "new.txt") != "untracked" || readGuest(t, ds, "src/main.go") != "package main" {
		t.Fatal("guest content differs")
	}
	for _, ignored := range []string{"build/out.bin", "debug.log"} {
		if _, err := os.Stat(filepath.Join(ds.GetWorkspacePath(), ignored)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("ignored file %s was synced", ignored)
		}
	}
	runPath := filepath.Join(ds.GetWorkspacePath(), "run.sh")
	info, err := os.Stat(runPath)
	if err != nil {
		t.Fatalf("stat guest script %q: %v", runPath, err)
	}
	if info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("guest script %q lacks owner execute bit: mode %v", runPath, info.Mode())
	}
	if target, err := os.Readlink(filepath.Join(ds.GetWorkspacePath(), "link.go")); err != nil || target != "src/main.go" {
		t.Fatalf("symbolic link: %q %v", target, err)
	}
	m := guestManifest(t, ds)
	if len(m.Files) != 7 || m.Files["run.sh"].Mode != modeExecutable || m.Files["link.go"].Mode != modeSymlink {
		t.Fatalf("manifest %+v", m)
	}
	for _, leftover := range []string{lockSuffix} {
		if _, err := os.Stat(ds.GetWorkspacePath() + leftover); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s left behind", leftover)
		}
	}
	matches := artifactsBeside(t, ds.GetWorkspacePath(), ".sandrun-sync-")
	if len(matches) != 0 {
		t.Fatalf("temporary files left: %v", matches)
	}

	// A guest-created file stays; a change, a deletion and a mode change
	// are applied incrementally.
	if err := os.WriteFile(filepath.Join(ds.GetWorkspacePath(), "guest-output.txt"), []byte("built"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "rm", "-q", "old.txt")
	writesBefore := srv.Calls(writeProc)
	res, err = c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if res.Uploaded != 1 || res.Deleted != 1 || res.Skipped != 5 {
		t.Fatalf("second sync = %+v", res)
	}
	if readGuest(t, ds, "a.txt") != "changed" || readGuest(t, ds, "guest-output.txt") != "built" {
		t.Fatal("incremental content wrong")
	}
	if _, err := os.Stat(filepath.Join(ds.GetWorkspacePath(), "old.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("deleted file stayed")
	}
	// archive, deletion list, pending updates and manifest
	if n := srv.Calls(writeProc) - writesBefore; n != 4 {
		t.Fatalf("writes of the second sync = %d, want 4", n)
	}

	// An unchanged sync takes and releases the lock without writing files.
	execsBefore := srv.Calls(execProc)
	writesBefore = srv.Calls(writeProc)
	res, err = c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
	if err != nil || res.Uploaded != 0 || res.Deleted != 0 || res.Skipped != 6 || res.BytesSent != 0 || len(res.Warnings) != 0 {
		t.Fatalf("unchanged sync = %+v %v", res, err)
	}
	if n := srv.Calls(execProc) - execsBefore; n != 2 {
		t.Fatalf("guest commands of unchanged sync = %d, want lock and cleanup", n)
	}
	if srv.Calls(writeProc) != writesBefore {
		t.Fatal("unchanged sync wrote to the guest")
	}
	if _, err := os.Stat(ds.GetWorkspacePath() + lockSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lock after unchanged sync: %v", err)
	}

	// A subdirectory of the working tree syncs only its own files.
	sub := filepath.Join(dir, "src")
	ds2 := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	res, err = c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds2.GetDevSessionId(), LocalDir: sub})
	if err != nil || res.Uploaded != 1 || readGuest(t, ds2, "main.go") != "package main" {
		t.Fatalf("subdirectory sync = %+v %v", res, err)
	}
}

type syncUploadRecorder struct {
	sandrunv1connect.DevSessionServiceClient
	attempts     int
	acknowledged []int64
}

func (r *syncUploadRecorder) WriteDevSessionFile(ctx context.Context, req *connect.Request[sandrunv1.WriteDevSessionFileRequest]) (*connect.Response[sandrunv1.WriteDevSessionFileResponse], error) {
	res, err := r.DevSessionServiceClient.WriteDevSessionFile(ctx, req)
	if strings.HasSuffix(req.Msg.GetPath(), ".tar") {
		r.attempts++
		if err == nil {
			r.acknowledged = append(r.acknowledged, res.Msg.GetOffset()+res.Msg.GetLength())
		}
	}
	return res, err
}

func TestSyncUploadProgress(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	dir := newRepo(t, map[string]string{"a.txt": "a"}, nil, "")
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if _, err := c.Sync(t.Context(), params); err != nil {
		t.Fatal(err)
	}

	recorder := &syncUploadRecorder{DevSessionServiceClient: c.devSessions}
	c.devSessions = recorder
	for _, tc := range []struct {
		name    string
		content string
		chunks  int
		retry   bool
	}{
		{name: "one-byte change", content: "b", chunks: 1},
		{name: "multi-chunk change with retry", content: strings.Repeat("c", ChunkSize+1), chunks: 2, retry: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder.attempts, recorder.acknowledged = 0, nil
			if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			wantAttempts := tc.chunks
			if tc.retry {
				srv.Fail(writeProc, connect.NewError(connect.CodeUnavailable, errors.New("retry the archive chunk")))
				wantAttempts++
			}
			var got []TransferProgress
			params.Progress = func(p TransferProgress) { got = append(got, p) }
			res, err := c.Sync(t.Context(), params)
			if err != nil {
				t.Fatal(err)
			}
			acks := recorder.acknowledged
			if recorder.attempts != wantAttempts || len(acks) != tc.chunks {
				t.Fatalf("archive attempts = %d, acknowledged offsets = %v, want %d attempts and %d chunks", recorder.attempts, acks, wantAttempts, tc.chunks)
			}
			sent := acks[len(acks)-1]
			if res.Uploaded != 1 || res.BytesSent != sent || sent <= int64(len(tc.content)) {
				t.Fatalf("sync = %+v, archive offsets = %v, file size = %d", res, acks, len(tc.content))
			}
			want := []TransferProgress{{Phase: TransferPreparing}}
			for _, offset := range acks {
				want = append(want, TransferProgress{Phase: TransferUploading, BytesDone: offset})
			}
			want = append(want, TransferProgress{Phase: TransferApplying, BytesDone: sent, BytesTotal: sent},
				TransferProgress{Phase: TransferDone, BytesDone: sent, BytesTotal: sent})
			if !slices.Equal(got, want) {
				t.Fatalf("progress = %+v, want %+v", got, want)
			}
			if readGuest(t, ds, "a.txt") != tc.content {
				t.Fatal("guest file differs from the changed file")
			}
		})
	}

	t.Run("archive and deletion list", func(t *testing.T) {
		// Track a second file, then change a.txt and delete b.txt in one sync so
		// the sync uploads an archive plus a temporary .delete list. The list
		// counts toward the byte totals but emits no Uploading event.
		if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("b"), 0o644); err != nil {
			t.Fatal(err)
		}
		params.Progress = nil
		if _, err := c.Sync(t.Context(), params); err != nil {
			t.Fatal(err)
		}
		recorder.attempts, recorder.acknowledged = 0, nil
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("changed"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(dir, "b.txt")); err != nil {
			t.Fatal(err)
		}
		var got []TransferProgress
		params.Progress = func(p TransferProgress) { got = append(got, p) }
		res, err := c.Sync(t.Context(), params)
		if err != nil {
			t.Fatal(err)
		}
		acks := recorder.acknowledged
		if recorder.attempts != 1 || len(acks) != 1 {
			t.Fatalf("archive attempts = %d, acknowledged offsets = %v, want one archive chunk", recorder.attempts, acks)
		}
		archiveBytes := acks[0]
		listBytes := int64(len(pathList([]string{"b.txt"}, false)))
		total := archiveBytes + listBytes
		if res.Uploaded != 1 || res.BytesSent != total {
			t.Fatalf("sync = %+v, archive bytes = %d, list bytes = %d", res, archiveBytes, listBytes)
		}
		want := []TransferProgress{
			{Phase: TransferPreparing},
			{Phase: TransferUploading, BytesDone: archiveBytes},
			{Phase: TransferApplying, BytesDone: total, BytesTotal: total},
			{Phase: TransferDone, BytesDone: total, BytesTotal: total},
		}
		if !slices.Equal(got, want) {
			t.Fatalf("progress = %+v, want %+v", got, want)
		}
		if readGuest(t, ds, "a.txt") != "changed" {
			t.Fatal("guest a.txt differs from the changed file")
		}
	})

	var got []TransferProgress
	params.Progress = func(p TransferProgress) { got = append(got, p) }
	writesBefore := srv.Calls(writeProc)
	res, err := c.Sync(t.Context(), params)
	want := []TransferProgress{{Phase: TransferPreparing}, {Phase: TransferDone}}
	if err != nil || res.BytesSent != 0 || res.Uploaded != 0 || srv.Calls(writeProc) != writesBefore || !slices.Equal(got, want) {
		t.Fatalf("unchanged sync = %+v, %v; progress = %+v", res, err, got)
	}
}

func TestSyncGitSymlinkPlaceholder(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	const target = "targets/literal\\backslash and spaces "
	const replacement = "regular replacement\n"
	type checkoutCase int
	const (
		placeholder checkoutCase = iota
		stagedFile
		unstagedFile
		unmergedFile
	)
	for _, tc := range []struct {
		name   string
		config string
		kind   checkoutCase
		mode   uint32
	}{
		{"disabled", "off", placeholder, modeSymlink},
		{"staged regular file", "false", stagedFile, modeFile},
		{"unstaged regular file", "true", unstagedFile, modeFile},
		{"unmerged index", "false", unmergedFile, modeFile},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			dir := newRepo(t, nil, nil, "")
			link := filepath.Join(dir, "link")
			git(t, dir, "config", "core.symlinks", "true")
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			git(t, dir, "add", "--", "link")
			git(t, dir, "-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-qm", "link")
			git(t, dir, "config", "core.symlinks", tc.config)
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
			wantContent := replacement
			if tc.kind == placeholder {
				git(t, dir, "checkout-index", "--", "link")
				wantContent = target
				info, err := os.Lstat(link)
				if err != nil || !info.Mode().IsRegular() {
					t.Fatalf("expected a local regular file: %v, %v", info, err)
				}
			} else {
				if err := os.WriteFile(link, []byte(replacement), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			switch tc.kind {
			case stagedFile:
				// Git preserves the indexed link mode when adding a text
				// placeholder. Remove its index entry before staging a file.
				git(t, dir, "rm", "--cached", "--", "link")
				git(t, dir, "add", "--", "link")
			case unmergedFile:
				oid := strings.TrimSpace(git(t, dir, "rev-parse", ":link"))
				git(t, dir, "rm", "--cached", "--", "link")
				cmd := exec.Command("git", "-C", dir, "update-index", "--index-info")
				cmd.Stdin = strings.NewReader("120000 " + oid + " 3\tlink\n")
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("create unmerged index entry: %v: %s", err, out)
				}
			}

			params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
			if _, err := c.Sync(t.Context(), params); err != nil {
				t.Fatal(err)
			}
			guestLink := filepath.Join(ds.GetWorkspacePath(), "link")
			if tc.mode == modeSymlink {
				if got, err := os.Readlink(guestLink); err != nil || got != target {
					t.Fatalf("guest link target = %q, %v", got, err)
				}
			} else {
				if info, err := os.Lstat(guestLink); err != nil || !info.Mode().IsRegular() {
					t.Fatalf("expected a guest regular file: %v, %v", info, err)
				}
				if got := readGuest(t, ds, "link"); got != replacement {
					t.Fatalf("guest file content = %q", got)
				}
			}
			sum := sha256.Sum256([]byte(wantContent))
			want := manifestEntry{Size: int64(len(wantContent)), SHA256: hex.EncodeToString(sum[:]), Mode: tc.mode}
			if got := guestManifest(t, ds).Files["link"]; got != want {
				t.Fatalf("guest manifest entry = %+v, want %+v", got, want)
			}
		})
	}
}

func newGitSymlinkPlaceholder(t *testing.T, target string) string {
	t.Helper()
	dir := newRepo(t, map[string]string{"link": target}, nil, "")
	oid := strings.TrimSpace(git(t, dir, "rev-parse", ":link"))
	git(t, dir, "update-index", "--cacheinfo", "120000,"+oid+",link")
	git(t, dir, "config", "core.symlinks", "false")
	return dir
}

func TestSyncRejectsGitSymlinkPlaceholderLineBreakOnWindows(t *testing.T) {
	t.Parallel()
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_WINDOWS)
	dir := newGitSymlinkPlaceholder(t, "target\nsecond line")

	_, err := c.Sync(t.Context(), SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "line break") {
		t.Fatalf("sync error = %v, want failed precondition for a link target with a line break", err)
	}
	if srv.Calls(execProc) != 0 || srv.Calls(writeProc) != 0 {
		t.Fatal("sync started a guest command or upload for the rejected link")
	}
}

func TestSyncRejectsGitSymlinkPlaceholderInvalidUTF8OnWindows(t *testing.T) {
	t.Parallel()
	const target = "dest-\xff"
	for _, tc := range []struct {
		name          string
		matchingEntry bool
	}{
		{name: "missing manifest"},
		{name: "matching manifest", matchingEntry: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_WINDOWS)
			dir := newGitSymlinkPlaceholder(t, target)
			if tc.matchingEntry {
				body, err := json.Marshal(manifest{
					Version: manifestVersion, PathsValidated: true,
					Files: map[string]manifestEntry{"link": localSymlink("link", target).entry},
				})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(ds.GetWorkspacePath()+manifestSuffix, body, 0o644); err != nil {
					t.Fatal(err)
				}
			}

			res, err := c.Sync(t.Context(), SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
			if res != nil || connect.CodeOf(err) != connect.CodeFailedPrecondition ||
				!strings.Contains(err.Error(), `symbolic link "link"`) || !strings.Contains(err.Error(), "invalid UTF-8") ||
				strings.Contains(err.Error(), "dest-") {
				t.Errorf("sync = %+v, %v, want failed precondition naming the link without its target", res, err)
			}
			if execs, writes := srv.Calls(execProc), srv.Calls(writeProc); execs != 0 || writes != 0 {
				t.Errorf("guest execs = %d, writes = %d, want zero for both", execs, writes)
			}
		})
	}
}

func TestSyncGitSymlinkPlaceholderReplacementRuneOnWindows(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	const target = "dest-\uFFFD"
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_WINDOWS)
	dir := newGitSymlinkPlaceholder(t, target)
	if runtime.GOOS != "windows" {
		// The fake guest executes locally. On POSIX, emulate the Windows
		// command outcomes so the test can inspect the staged link list.
		bin := t.TempDir()
		script := `#!/bin/sh
set -eu
if [ -n "${SANDRUN_SYNC_FORCE-}" ]; then
    mkdir "$SANDRUN_SYNC_LOCK"
elif [ -n "${SANDRUN_SYNC_LINK_LIST-}" ] && [ -n "${SANDRUN_SYNC_WORKSPACE-}" ]; then
    test -s "$SANDRUN_SYNC_LINK_LIST"
else
    rm -f "$SANDRUN_SYNC_LINK_LIST"
    rmdir "$SANDRUN_SYNC_LOCK"
fi
`
		if err := os.WriteFile(filepath.Join(bin, "powershell.exe"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	} else if err := os.WriteFile(filepath.Join(ds.GetWorkspacePath(), target), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var applied atomic.Bool
	srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
		env := req.GetEnv()
		if list := env[guestEnvLinks]; list != "" && env[guestEnvWorkspace] != "" {
			applied.Store(true)
			body, err := os.ReadFile(list)
			if want := "\xef\xbb\xbflink\t" + target + "\n"; err != nil || string(body) != want {
				t.Errorf("staged link list = %x, %v, want %x", body, err, want)
			}
		}
	}
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if _, err := c.Sync(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	if !applied.Load() {
		t.Fatal("sync did not reach guest apply with the staged link list")
	}
}

func TestSyncGitSymlinkPlaceholderPreservesInvalidUTF8OnPOSIX(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	const target = "dest-\xff"
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	dir := newGitSymlinkPlaceholder(t, target)
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if _, err := c.Sync(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(filepath.Join(ds.GetWorkspacePath(), "link")); err != nil || got != target {
		t.Fatalf("guest link target = %x, %v, want %x", got, err, target)
	}
	sum := sha256.Sum256([]byte(target))
	want := manifestEntry{Size: int64(len(target)), SHA256: hex.EncodeToString(sum[:]), Mode: modeSymlink}
	if got := guestManifest(t, ds).Files["link"]; got != want {
		t.Fatalf("guest manifest entry = %+v, want %+v", got, want)
	}
}

func TestSyncSkipsStaleSymlinkDescendants(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ctx := context.Background()
	const (
		replacement = "src/former"
		descendant  = replacement + "/inner/file.txt"
		target      = "../target"
		targetFile  = "target/inner/file.txt"
	)
	for _, tc := range []struct {
		name          string
		targetContent string
		ignored       bool
	}{
		{name: "matching target content", targetContent: "old"},
		{name: "different target content", targetContent: "new"},
		{name: "ignored link", targetContent: "old", ignored: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := newRepo(t, map[string]string{
				descendant:     "old",
				targetFile:     tc.targetContent,
				"src/keep.txt": "keep",
			}, nil, "")
			if err := os.Symlink(targetFile, filepath.Join(dir, "standalone")); err != nil {
				t.Fatal(err)
			}
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
			if _, err := c.Sync(ctx, params); err != nil {
				t.Fatal(err)
			}
			old := guestManifest(t, ds)
			indexPath := filepath.Join(dir, ".git", "index")
			indexBefore, err := os.ReadFile(indexPath)
			if err != nil {
				t.Fatal(err)
			}

			if tc.ignored {
				infoDir := filepath.Join(dir, ".git", "info")
				if err := os.MkdirAll(infoDir, 0o755); err != nil {
					t.Fatal(err)
				}
				exclude := filepath.Join(infoDir, "exclude")
				if err := os.WriteFile(exclude, []byte("/"+replacement+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			link := filepath.Join(dir, replacement)
			if err := os.RemoveAll(link); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}

			local, err := listLocalFiles(ctx, openTestSyncRoot(t, dir), sandrunv1.GuestOs_GUEST_OS_LINUX)
			if err != nil {
				t.Fatal(err)
			}
			selected := make(map[string]localFile, len(local.files))
			for _, f := range local.files {
				selected[f.rel] = f
			}
			if _, ok := selected[descendant]; ok {
				t.Fatalf("selection includes stale path %q", descendant)
			}
			for _, rel := range []string{"src/keep.txt", targetFile, "standalone"} {
				if f, ok := selected[rel]; !ok || f.entry != old.Files[rel] {
					t.Fatalf("selection changed %q: %+v", rel, f)
				}
			}
			f, hasLink := selected[replacement]
			if tc.ignored && hasLink {
				t.Fatalf("selection includes ignored link %q", replacement)
			}
			if !tc.ignored && (!hasLink || f.entry.Mode != modeSymlink || f.target != target) {
				t.Fatalf("selection for %q = %+v", replacement, f)
			}

			plan, err := planSync(local, old, nil, sandrunv1.GuestOs_GUEST_OS_LINUX)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(plan.deleted, []string{descendant}) {
				t.Fatalf("planned deletions = %v, want [%s]", plan.deleted, descendant)
			}
			var wantChanges []localFile
			if !tc.ignored {
				wantChanges = []localFile{f}
			}
			if !slices.Equal(plan.changed, wantChanges) {
				t.Fatalf("planned changes = %+v, want %+v", plan.changed, wantChanges)
			}

			res, err := c.Sync(ctx, params)
			if err != nil {
				t.Fatal(err)
			}
			if res.Uploaded != len(wantChanges) || res.Deleted != 1 {
				t.Fatalf("second sync = %+v", res)
			}
			m := guestManifest(t, ds)
			if _, ok := m.Files[descendant]; ok {
				t.Fatalf("guest manifest still includes %q", descendant)
			}
			if _, ok := m.Files[replacement]; ok != hasLink {
				t.Fatalf("guest manifest link %q present = %t, want %t", replacement, ok, hasLink)
			}
			if hasLink {
				if got, err := os.Readlink(filepath.Join(ds.GetWorkspacePath(), replacement)); err != nil || got != target {
					t.Fatalf("guest symbolic link = %q, %v", got, err)
				}
			}
			if got := readGuest(t, ds, targetFile); got != tc.targetContent {
				t.Fatalf("guest target content = %q, want %q", got, tc.targetContent)
			}
			indexAfter, err := os.ReadFile(indexPath)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(indexBefore, indexAfter) {
				t.Fatal("sync changed the Git index")
			}
		})
	}
}

func TestSyncSkipsSubmodulesAndNeedsGit(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	dir := newRepo(t, map[string]string{"a.txt": "a"}, nil, "")
	git(t, dir, "update-index", "--add", "--cacheinfo", "160000,0123456789012345678901234567890123456789,vendor/lib")
	res, err := c.Sync(context.Background(), SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if res.Uploaded != 1 || !slices.Equal(res.Submodules, []string{"vendor/lib"}) || res.Skipped != 1 {
		t.Fatalf("submodule sync = %+v", res)
	}

	plain := t.TempDir()
	// The SDK strips GIT_DIR, so that variable cannot serve as the guard here.
	stopGitDiscoveryAbove(t, plain)
	if out, err := exec.Command("git", "-C", plain, "rev-parse", "--is-inside-work-tree").Output(); err == nil {
		t.Fatalf("fixture setup: %s unexpectedly is a Git work tree (%q)", plain, out)
	}
	_, err = c.Sync(context.Background(), SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: plain})
	if !errors.Is(err, ErrNotGitWorkTree) || connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("not a work tree: %v", err)
	}
}

// stopGitDiscoveryAbove makes Git stop its repository discovery at dir, so
// that an enclosing checkout cannot make dir a work tree when TMPDIR is inside
// one. Git ignores a ceiling that equals the start directory, so the ceiling is
// the parent of dir. Git splits GIT_CEILING_DIRECTORIES on the path-list
// separator, so a parent that contains it cannot be a ceiling.
func stopGitDiscoveryAbove(t *testing.T, dir string) {
	t.Helper()
	ceiling := filepath.Dir(dir)
	if strings.ContainsRune(ceiling, filepath.ListSeparator) {
		t.Skipf("the temporary path %q contains the path-list separator", ceiling)
	}
	t.Setenv("GIT_CEILING_DIRECTORIES", ceiling)
}

// setGitRepositorySelectors points the repository selectors of the environment
// at another repository, as Git does for a hook of that repository.
func setGitRepositorySelectors(t *testing.T, other string) {
	t.Helper()
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(other, ".git", "index"))
	t.Setenv("GIT_COMMON_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_PREFIX", "")
}

func localFilePaths(t *testing.T, dir string) []string {
	t.Helper()
	local, err := listLocalFiles(t.Context(), openTestSyncRoot(t, dir), sandrunv1.GuestOs_GUEST_OS_LINUX)
	if err != nil {
		t.Fatal(err)
	}
	paths := make([]string, 0, len(local.files))
	for _, f := range local.files {
		paths = append(paths, f.rel)
	}
	slices.Sort(paths)
	return paths
}

// TestListLocalFilesIgnoresInheritedRepositorySelectors covers a Git hook of
// one repository that syncs another directory: the inherited GIT_DIR and
// GIT_WORK_TREE must not select the hook's repository.
func TestListLocalFilesIgnoresInheritedRepositorySelectors(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	// Not parallel: the test sets process environment variables.
	other := newRepo(t, map[string]string{"other.txt": "o"}, nil, "")
	target := newRepo(t, map[string]string{"a.txt": "a", "sub/b.txt": "b"}, map[string]string{"new.txt": "n"}, "")
	want := []string{"a.txt", "new.txt", "sub/b.txt"}

	if got := localFilePaths(t, target); !slices.Equal(got, want) {
		t.Fatalf("control without selectors = %v, want %v", got, want)
	}
	setGitRepositorySelectors(t, other)
	if got := localFilePaths(t, target); !slices.Equal(got, want) {
		t.Fatalf("with selectors of another repository = %v, want %v", got, want)
	}
}

func TestListLocalFilesInheritedRepositorySelectorsLinkedWorktree(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	// Not parallel: the test sets process environment variables.
	other := newRepo(t, map[string]string{"other.txt": "o"}, nil, "")
	main := newRepo(t, map[string]string{"a.txt": "a"}, nil, "")
	linked := filepath.Join(t.TempDir(), "linked")
	git(t, main, "worktree", "add", "-q", "--detach", linked)
	if err := os.WriteFile(filepath.Join(linked, "only-linked.txt"), []byte("l"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := []string{"a.txt", "only-linked.txt"}

	if got := localFilePaths(t, linked); !slices.Equal(got, want) {
		t.Fatalf("linked worktree control = %v, want %v", got, want)
	}
	setGitRepositorySelectors(t, other)
	if got := localFilePaths(t, linked); !slices.Equal(got, want) {
		t.Fatalf("linked worktree with selectors = %v, want %v", got, want)
	}
}

func TestListLocalFilesInheritedRepositorySelectorsInvalidRoot(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	// Not parallel: the test sets process environment variables.
	other := newRepo(t, map[string]string{"other.txt": "o"}, nil, "")
	plain := t.TempDir()
	stopGitDiscoveryAbove(t, plain)
	setGitRepositorySelectors(t, other)
	_, err := listLocalFiles(t.Context(), openTestSyncRoot(t, plain), sandrunv1.GuestOs_GUEST_OS_LINUX)
	if !errors.Is(err, ErrNotGitWorkTree) || connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("not a work tree with selectors = %v", err)
	}
}

func TestRunGitDisablesFsmonitor(t *testing.T) {
	t.Parallel()
	dir := newRepo(t, nil, nil, "")
	git(t, dir, "config", "--local", "core.fsmonitor", "true")
	git(t, dir, "config", "--local", "core.useBuiltinFSMonitor", "true")
	opened, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()

	// Query the effective setting without running a command that uses the monitor.
	out, err := runGit(t.Context(), opened, dir, "config", "--null", "--get", "core.fsmonitor")
	if err != nil || string(out) != "\x00" {
		t.Fatalf("effective core.fsmonitor = %q, %v, want an empty value", out, err)
	}
	out, err = runGit(t.Context(), opened, dir, "config", "--type=bool", "--get", "core.useBuiltinFSMonitor")
	if err != nil || strings.TrimSpace(string(out)) != "false" {
		t.Fatalf("effective core.useBuiltinFSMonitor = %q, %v, want false", out, err)
	}
	for _, key := range []string{"core.fsmonitor", "core.useBuiltinFSMonitor"} {
		if got := git(t, dir, "config", "--local", "--get", key); strings.TrimSpace(got) != "true" {
			t.Fatalf("stored %s = %q, want true", key, got)
		}
	}
}

func TestGitEnvironmentDropsOnlyRepositorySelectors(t *testing.T) {
	t.Parallel()
	in := []string{
		"PATH=/bin", "GIT_DIR=/x", "GIT_WORK_TREE=/y", "GIT_INDEX_FILE=/z", "GIT_PREFIX=p",
		"GIT_CEILING_DIRECTORIES=/c", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_DISCOVERY_ACROSS_FILESYSTEM=1",
		"GIT_DIR_EXTRA=keep", "=C:=C:\\",
	}
	want := []string{
		"PATH=/bin", "GIT_CEILING_DIRECTORIES=/c", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_DISCOVERY_ACROSS_FILESYSTEM=1", "GIT_DIR_EXTRA=keep", "=C:=C:\\",
	}
	if got := gitEnvironment(in); !slices.Equal(got, want) {
		t.Fatalf("gitEnvironment = %v, want %v", got, want)
	}
}

// gitShimSleep is how long the shimmed Git command would run if the context
// did not stop it. The compliant fixture must return far sooner than this.
const gitShimSleep = 30 * time.Second

// gitShimStopLimit bounds how long Sync may take after the context ends. It
// sits well above the longest context timeout used below and well below
// gitShimSleep, so a slow CI host does not flake but natural completion fails.
const gitShimStopLimit = 15 * time.Second

// installGitShim puts a git shim first on PATH. The shim records a start marker
// and then sleeps instead of running the Git command named by
// SANDRUN_TEST_GIT_COMMAND.
func installGitShim(t *testing.T) {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shimDir := t.TempDir()
	shim := `#!/bin/sh
matches() {
	# Match the subcommand after the global options.
	while [ "$1" = "-C" ] || [ "$1" = "-c" ]; do
		shift 2
	done
	[ "$*" = "$SANDRUN_TEST_GIT_COMMAND" ]
}
if matches "$@"; then
	: > "$SANDRUN_TEST_GIT_STARTED"
	exec sleep "$SANDRUN_TEST_GIT_SLEEP"
fi
PATH="$SANDRUN_TEST_GIT_PATH" exec "$SANDRUN_TEST_REAL_GIT" "$@"
`
	if err := os.WriteFile(filepath.Join(shimDir, "git"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	path := os.Getenv("PATH")
	t.Setenv("SANDRUN_TEST_REAL_GIT", realGit)
	t.Setenv("SANDRUN_TEST_GIT_PATH", path)
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+path)
}

// checkSyncEndedByContext reports a failure unless Sync stopped promptly with
// the expected context error, before any guest operation, after the Git
// command started.
func checkSyncEndedByContext(tb testing.TB, srv *sandruntest.Server, started string, result *SyncResult, err, want error, elapsed, limit time.Duration) {
	tb.Helper()
	if _, statErr := os.Stat(started); statErr != nil {
		tb.Fatalf("Git command did not signal before Sync returned %v: %v", err, statErr)
	}
	if elapsed >= limit {
		tb.Fatalf("Sync took %v (limit %v): the Git subprocess was not stopped by the context", elapsed, limit)
	}
	if result != nil || !errors.Is(err, want) {
		tb.Fatalf("Sync = (%+v, %v), want (nil, %v)", result, err, want)
	}
	if reads, execs, writes := srv.Calls(sandrunv1connect.DevSessionServiceReadDevSessionFileProcedure), srv.Calls(execProc), srv.Calls(writeProc); reads != 0 || execs != 0 || writes != 0 {
		tb.Fatalf("Sync made %d manifest reads, %d execs and %d writes before returning", reads, execs, writes)
	}
}

// cancelWhenStarted cancels ctx once the start marker exists.
func cancelWhenStarted(ctx context.Context, cancel context.CancelFunc, started string) {
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := os.Stat(started); err == nil {
				cancel()
				return
			}
		}
	}
}

func TestSyncContextEndsDuringGit(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	needPOSIX(t)
	dir := newRepo(t, map[string]string{"tracked.txt": "tracked"}, nil, "")
	installGitShim(t)

	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	for _, command := range []string{
		"rev-parse --is-inside-work-tree",
		"ls-files -z --cached --others --exclude-standard",
		"ls-files -z --stage",
	} {
		t.Run(command, func(t *testing.T) {
			t.Setenv("SANDRUN_TEST_GIT_COMMAND", command)
			t.Setenv("SANDRUN_TEST_GIT_SLEEP", fmt.Sprint(int(gitShimSleep.Seconds())))
			for _, reason := range []struct {
				name    string
				timeout time.Duration
				err     error
			}{
				{"canceled", 5 * time.Second, context.Canceled},
				{"deadline", 2 * time.Second, context.DeadlineExceeded},
			} {
				t.Run(reason.name, func(t *testing.T) {
					started := filepath.Join(t.TempDir(), "started")
					t.Setenv("SANDRUN_TEST_GIT_STARTED", started)
					ctx, cancel := context.WithTimeout(t.Context(), reason.timeout)
					defer cancel()
					if reason.err == context.Canceled {
						go cancelWhenStarted(ctx, cancel, started)
					}
					begin := time.Now()
					result, err := c.Sync(ctx, params)
					checkSyncEndedByContext(t, srv, started, result, err, reason.err, time.Since(begin), gitShimStopLimit)
				})
			}
		})
	}
}

func TestSyncLimits(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	dir := newRepo(t, map[string]string{"small.txt": "s"}, nil, "")
	big := filepath.Join(dir, "big.bin")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(SyncFileLimit + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()
	_, err = c.Sync(context.Background(), SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
	var le *LimitError
	if !errors.As(err, &le) || connect.CodeOf(err) != connect.CodeFailedPrecondition || len(le.Paths) != 1 || le.Paths[0].Path != "big.bin" || le.Paths[0].Size != SyncFileLimit+1 {
		t.Fatalf("limit error = %v", err)
	}
	if !strings.Contains(err.Error(), "big.bin") {
		t.Fatalf("message %q lacks the path", err.Error())
	}
	if srv.Calls(writeProc) != 0 || srv.Calls(execProc) != 0 {
		t.Fatal("a sync over the limit uploaded or ran guest commands")
	}
}

func TestSyncLimitsIncludePendingUpdates(t *testing.T) {
	t.Parallel()
	old := manifest{Files: map[string]manifestEntry{}}
	local := &localList{}
	pending := map[string]struct{}{}
	for i := range int(SyncTotalLimit / SyncFileLimit) {
		name := "file" + strconv.Itoa(i)
		entry := manifestEntry{Size: SyncFileLimit, Mode: modeFile}
		old.Files[name] = entry
		local.files = append(local.files, localFile{rel: name, entry: entry})
		pending[name] = struct{}{}
	}
	name := "large.txt"
	entry := manifestEntry{Size: SyncFileLimit + 1, Mode: modeFile}
	old.Files[name] = entry
	local.files = append(local.files, localFile{rel: name, entry: entry})
	pending[name] = struct{}{}
	if plan, err := planSync(local, old, nil, sandrunv1.GuestOs_GUEST_OS_LINUX); err != nil || plan.hasFileChanges() {
		t.Fatalf("unchanged plan = %+v, %v", plan, err)
	}
	_, err := planSync(local, old, pending, sandrunv1.GuestOs_GUEST_OS_LINUX)
	var limitErr *LimitError
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || !errors.As(err, &limitErr) ||
		limitErr.Total <= SyncTotalLimit || !slices.Equal(limitErr.Paths, []PathSize{{Path: name, Size: entry.Size}}) {
		t.Fatalf("plan with pending files = %v, want per-file and total size errors", err)
	}
}

func TestSyncManifestLimitCandidate(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	dir := newRepo(t, map[string]string{"old.txt": "old"}, nil, "")
	ctx := context.Background()
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if _, err := c.Sync(ctx, params); err != nil {
		t.Fatal(err)
	}
	ws := ds.GetWorkspacePath()
	previous, err := os.ReadFile(ws + manifestSuffix)
	if err != nil {
		t.Fatal(err)
	}

	git(t, dir, "rm", "-q", "old.txt")
	// The JSON key for a&b.txt contains a Unicode escape. Count encoded bytes.
	entries := make(map[string]manifestEntry)
	for name, contents := range map[string]string{"a&b.txt": "a", "new.txt": "new"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(contents))
		entries[name] = manifestEntry{Size: int64(len(contents)), SHA256: hex.EncodeToString(sum[:]), Mode: modeFile}
	}
	want, err := json.Marshal(manifest{Version: manifestVersion, Files: entries, PathsValidated: true})
	if err != nil {
		t.Fatal(err)
	}

	writesBefore, execsBefore := srv.Calls(writeProc), srv.Calls(execProc)
	_, err = c.sync(ctx, params, int64(len(want)-1))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "candidate manifest exceeds the size limit") {
		t.Fatalf("oversized candidate manifest: %v", err)
	}
	if srv.Calls(writeProc) != writesBefore || srv.Calls(execProc) != execsBefore {
		t.Fatal("oversized candidate manifest caused an upload or a guest command")
	}
	if got, err := os.ReadFile(ws + manifestSuffix); err != nil || !bytes.Equal(got, previous) {
		t.Fatalf("previous manifest changed: %q, %v", got, err)
	}
	if got := readGuest(t, ds, "old.txt"); got != "old" {
		t.Fatalf("previous guest file changed: %q", got)
	}

	res, err := c.sync(ctx, params, int64(len(want)))
	if err != nil || res.Uploaded != 2 || res.Deleted != 1 {
		t.Fatalf("sync at the limit = %+v, %v", res, err)
	}
	if got, err := os.ReadFile(ws + manifestSuffix); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("manifest at the limit = %q, %v", got, err)
	}
	res, err = c.sync(ctx, params, int64(len(want)))
	if err != nil || res.Uploaded != 0 || res.Skipped != 2 {
		t.Fatalf("incremental sync at the limit = %+v, %v", res, err)
	}
}

func TestSyncManifestLimitGuest(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	for _, name := range []string{"initial read", "read under the lock"} {
		t.Run(name, func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			dir := newRepo(t, map[string]string{"a.txt": "local"}, nil, "")
			ctx := context.Background()
			ws := ds.GetWorkspacePath()
			guestFile := filepath.Join(ws, "a.txt")
			if err := os.WriteFile(guestFile, []byte("guest"), 0o644); err != nil {
				t.Fatal(err)
			}
			const limit = 200
			body := []byte(`{"version":1,"files":{}}`)
			atLimit := append(bytes.Clone(body), bytes.Repeat([]byte(" "), limit-len(body))...)
			oversized := append(bytes.Clone(atLimit), ' ')
			start := oversized
			wantExecs := 0
			if name == "read under the lock" {
				start = atLimit
				wantExecs = 2 // lock and cleanup
				srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
					if req.GetEnv()[guestEnvForce] != "" {
						// Another sync replaces the manifest before this sync takes the lock.
						if err := os.WriteFile(ws+manifestSuffix, oversized, 0o644); err != nil {
							t.Error(err)
						}
					}
				}
			}
			if err := os.WriteFile(ws+manifestSuffix, start, 0o644); err != nil {
				t.Fatal(err)
			}
			res, err := c.sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}, limit)
			if res != nil || connect.CodeOf(err) != connect.CodeFailedPrecondition ||
				!strings.Contains(err.Error(), "sync guest manifest exceeds the size limit of 200 bytes") {
				t.Fatalf("oversized guest manifest = %+v, %v", res, err)
			}
			if writes, execs := srv.Calls(writeProc), srv.Calls(execProc); writes != 0 || execs != wantExecs {
				t.Fatalf("got %d uploads and %d execs, want 0 uploads and %d execs", writes, execs, wantExecs)
			}
			if got, err := os.ReadFile(ws + manifestSuffix); err != nil || !bytes.Equal(got, oversized) {
				t.Fatalf("oversized manifest changed: %q, %v", got, err)
			}
			if got := readGuest(t, ds, "a.txt"); got != "guest" {
				t.Fatalf("guest file changed: %q", got)
			}
			if _, err := os.Stat(ws + lockSuffix); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("sync lock after failure: %v", err)
			}
		})
	}
}

// caseSensitiveDir reports whether dir keeps two names that differ only in
// case as two files.
func caseSensitiveDir(t *testing.T, dir string) bool {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "case"), []byte("lower"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(filepath.Join(dir, "CASE"))
	return errors.Is(err, fs.ErrNotExist)
}

func TestSyncPOSIXListPaths(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	t.Run("single deletion", func(t *testing.T) {
		const name = "\ufeffnote.txt"
		c, srv, org := newTestClient(t, "")
		ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
		dir := newRepo(t, map[string]string{name: "original"}, nil, "")
		p := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
		if _, err := c.Sync(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		if got := readGuest(t, ds, name); got != "original" {
			t.Fatalf("initial guest file = %q", got)
		}
		git(t, dir, "rm", "--", name)
		res, err := c.Sync(t.Context(), p)
		if err != nil || res.Deleted != 1 {
			t.Fatalf("deletion sync = %+v, %v", res, err)
		}
		if _, err := os.Lstat(filepath.Join(ds.GetWorkspacePath(), name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("guest file should be removed, lstat returned %v", err)
		}
		if files := guestManifest(t, ds).Files; len(files) != 0 {
			t.Fatalf("manifest contains deleted paths: %+v", files)
		}
	})

	for _, tc := range []struct{ name, first string }{
		{"U+FEFF first", "\ufefffirst"},
		{"ordinary first", "plain"},
	} {
		t.Run("replace and prune with "+tc.name, func(t *testing.T) {
			prefixes := []string{tc.first, "\ufefflater"}
			tracked := map[string]string{}
			for _, prefix := range prefixes {
				tracked[prefix+"-config"] = "old file"
				tracked[prefix+"-prune/child.txt"] = "old child"
			}
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			dir := newRepo(t, tracked, nil, "")
			p := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
			if _, err := c.Sync(t.Context(), p); err != nil {
				t.Fatal(err)
			}
			want := map[string]string{}
			for _, prefix := range prefixes {
				config, prune := prefix+"-config", prefix+"-prune"
				git(t, dir, "rm", "-r", "--", config, prune)
				if err := os.Mkdir(filepath.Join(dir, config), 0o755); err != nil {
					t.Fatal(err)
				}
				want[config+"/child.txt"], want[prune] = "new child", "new file"
			}
			for path, content := range want {
				if err := os.WriteFile(filepath.Join(dir, path), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			res, err := c.Sync(t.Context(), p)
			if err != nil || res.Uploaded != len(want) || res.Deleted != len(tracked) {
				t.Fatalf("replacement and prune sync = %+v, %v", res, err)
			}
			files := guestManifest(t, ds).Files
			if len(files) != len(want) {
				t.Fatalf("manifest has %d paths, want %d", len(files), len(want))
			}
			for path, content := range want {
				if got := readGuest(t, ds, path); got != content {
					t.Errorf("guest %q = %q, want %q", path, got, content)
				}
				if _, ok := files[path]; !ok {
					t.Errorf("manifest omits %q", path)
				}
			}
		})
	}
}

// artifactsIn lists the entries of the literal directory dir whose names start
// with prefix, as paths under dir. Unlike filepath.Glob it never reads
// metacharacters of dir (a temporary parent such as "work[1]") as a pattern,
// and it fails the test on a read error other than a missing directory.
func artifactsIn(t testing.TB, dir, prefix string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("list %q: %v", dir, err)
	}
	var matches []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), prefix) {
			matches = append(matches, filepath.Join(dir, entry.Name()))
		}
	}
	return matches
}

// artifactsBeside lists the siblings of path whose names are the base name of
// path followed by suffixPrefix and anything else, such as the temporary files
// that a sync leaves next to a workspace.
func artifactsBeside(t testing.TB, path, suffixPrefix string) []string {
	t.Helper()
	return artifactsIn(t, filepath.Dir(path), filepath.Base(path)+suffixPrefix)
}

func checkPendingUpdates(t *testing.T, ws string, paths ...string) {
	t.Helper()
	got, err := os.ReadFile(ws + pendingUpdatesSuffix)
	if len(paths) == 0 {
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("pending update file should be absent: %q, %v", got, err)
		}
	} else if want := strings.Join(paths, "\x00") + "\x00"; err != nil || string(got) != want {
		t.Fatalf("pending update file = %q, %v, want %q", got, err, want)
	}
}

func testSyncRetryFileToDirectory(t *testing.T, guestOS sandrunv1.GuestOs, former, incoming string, makeDirectoryLink func(*testing.T, string, string), configureWorkspace func(*testing.T, string)) {
	t.Helper()
	for _, scenario := range []string{"first apply", "manifest write failure", "directory link", "ordinary deletion failure"} {
		t.Run(scenario, func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, guestOS)
			ws := ds.GetWorkspacePath()
			if configureWorkspace != nil {
				configureWorkspace(t, ws)
			}
			child := incoming + "/nested/new.txt"
			dir := newRepo(t, map[string]string{former: "old"}, nil, "")
			checkSpelling := guestOS == sandrunv1.GuestOs_GUEST_OS_MACOS && former != incoming
			if checkSpelling {
				git(t, dir, "config", "core.precomposeUnicode", "false")
				if got := git(t, dir, "ls-files", "-z"); got != former+"\x00" {
					t.Fatalf("initial Git path = %q, want %q", got, former)
				}
			}
			p := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
			ctx := context.Background()
			sync := func() (*SyncResult, error) { return c.Sync(ctx, p) }
			checkCleanup := func(wantPending ...string) {
				t.Helper()
				if _, err := os.Lstat(ws + lockSuffix); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("expected lock removal, stat returned %v", err)
				}
				checkPendingUpdates(t, ws, wantPending...)
				matches := artifactsBeside(t, ws, ".sandrun-sync-")
				// A failed apply keeps the created-file record of the new files
				// next to the pending list. Scenarios check it where they expect it.
				matches = slices.DeleteFunc(matches, func(name string) bool {
					return name == ws+pendingUpdatesSuffix || name == ws+createdFilesSuffix
				})
				if len(matches) != 0 {
					t.Fatalf("temporary files left: %v", matches)
				}
			}
			if _, err := sync(); err != nil {
				t.Fatal(err)
			}
			old := guestManifest(t, ds)
			distinct := false
			if former != incoming {
				_, err := os.Lstat(filepath.Join(ws, incoming))
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
				distinct = errors.Is(err, os.ErrNotExist)
				t.Logf("guest workspace keeps %s and %s distinct: %t", former, incoming, distinct)
			}
			git(t, dir, "rm", "-q", "--", former)
			if scenario == "ordinary deletion failure" {
				child = "unrelated.txt"
			}
			writeChild := filepath.Join(dir, child)
			if err := os.MkdirAll(filepath.Dir(writeChild), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(writeChild, []byte("new"), 0o644); err != nil {
				t.Fatal(err)
			}
			git(t, dir, "add", "--", child)
			if checkSpelling {
				if got := git(t, dir, "ls-files", "-z"); got != child+"\x00" {
					t.Fatalf("replacement Git path = %q, want %q", got, child)
				}
			}

			var guestOnly, linkTarget string
			var journaled []string
			strictFailure := scenario == "ordinary deletion failure"
			switch scenario {
			case "manifest write failure":
				srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
					if req.GetEnv()[guestEnvWorkspace] != "" && req.GetEnv()[guestEnvLock] == "" {
						srv.Fail(writeProc, connect.NewError(connect.CodePermissionDenied, errors.New("manifest write denied")))
					}
				}
				_, err := sync()
				srv.BeforeExec = nil
				if connect.CodeOf(err) != connect.CodePermissionDenied {
					t.Fatalf("manifest write error = %v", err)
				}
				if got := readGuest(t, ds, child); got != "new" {
					t.Fatalf("file after apply = %q", got)
				}
				if m := guestManifest(t, ds); m.Version != old.Version || !maps.Equal(m.Files, old.Files) {
					t.Fatalf("manifest after failed write = %+v, want %+v", m, old)
				}
				// The failed sync journals the replaced file and its new child.
				journaled = slices.Sorted(slices.Values([]string{former, child}))
				checkCleanup(journaled...)
				guestOnly = incoming + "/guest.txt"
				if err := os.WriteFile(filepath.Join(ws, child), []byte("guest edit"), 0o644); err != nil {
					t.Fatal(err)
				}
				if distinct {
					// A guest-created directory at the old spelling must still block deletion.
					if err := os.Mkdir(filepath.Join(ws, former), 0o755); err != nil {
						t.Fatal(err)
					}
					guestOnly = former + "/guest.txt"
					strictFailure = true
				}
			case "directory link", "ordinary deletion failure":
				if err := os.Remove(filepath.Join(ws, former)); err != nil {
					t.Fatal(err)
				}
				if scenario == "directory link" {
					linkTarget = t.TempDir()
					if err := os.WriteFile(filepath.Join(linkTarget, "keep.txt"), []byte("keep"), 0o644); err != nil {
						t.Fatal(err)
					}
					makeDirectoryLink(t, filepath.Join(ws, former), linkTarget)
				} else {
					if err := os.Mkdir(filepath.Join(ws, former), 0o755); err != nil {
						t.Fatal(err)
					}
					guestOnly = former + "/guest.txt"
				}
			}
			if guestOnly != "" {
				if err := os.WriteFile(filepath.Join(ws, guestOnly), []byte("keep"), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			res, err := sync()
			switch {
			case scenario == "ordinary deletion failure":
				checkCleanup(former)
			case strictFailure:
				// A failed apply keeps the pending list of the earlier failed sync.
				checkCleanup(journaled...)
			default:
				checkCleanup()
			}
			if guestOnly != "" && readGuest(t, ds, guestOnly) != "keep" {
				t.Fatal("sync changed a guest-only file")
			}
			if strictFailure {
				if connect.CodeOf(err) != connect.CodeInternal || !strings.Contains(err.Error(), "the guest apply command exited") {
					t.Fatalf("ordinary deletion should fail in guest apply, got %v", err)
				}
				if scenario == "manifest write failure" {
					if got := readGuest(t, ds, child); got != "guest edit" {
						t.Fatalf("archive extracted after a failed deletion, child = %q", got)
					}
				} else if _, err := os.Lstat(filepath.Join(ws, child)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("archive extracted after a failed deletion, stat returned %v", err)
				}
				if m := guestManifest(t, ds); m.Version != old.Version || !maps.Equal(m.Files, old.Files) {
					t.Fatalf("manifest after failed deletion = %+v, want %+v", m, old)
				}
				return
			}
			if err != nil || res.Uploaded != 1 || res.Deleted != 1 {
				t.Fatalf("file-to-directory sync = %+v, %v", res, err)
			}
			if got := readGuest(t, ds, child); got != "new" {
				t.Fatalf("file after sync = %q", got)
			}
			if distinct {
				if _, err := os.Lstat(filepath.Join(ws, former)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("old path was not removed, stat returned %v", err)
				}
			}
			if linkTarget != "" {
				if info, err := os.Lstat(filepath.Join(ws, incoming)); err != nil || !info.IsDir() {
					t.Fatalf("sync did not replace the symlink with a directory: %v, %v", info, err)
				}
				if data, err := os.ReadFile(filepath.Join(linkTarget, "keep.txt")); err != nil || string(data) != "keep" {
					t.Fatalf("symlink target changed: %q, %v", data, err)
				}
				if _, err := os.Lstat(filepath.Join(linkTarget, "nested")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("sync wrote through the symlink, stat returned %v", err)
				}
			}
			m := guestManifest(t, ds)
			if _, ok := m.Files[child]; !ok || len(m.Files) != 1 || m.Version != old.Version {
				t.Fatalf("manifest after sync = %+v", m)
			}
			writes, execs := srv.Calls(writeProc), srv.Calls(execProc)
			res, err = sync()
			if err != nil || res.Uploaded != 0 || res.Deleted != 0 || res.Skipped != 1 {
				t.Fatalf("unchanged sync = %+v, %v", res, err)
			}
			if srv.Calls(writeProc) != writes || srv.Calls(execProc)-execs != 2 {
				t.Fatal("unchanged sync must only run lock and cleanup commands without writing files")
			}
		})
	}
}

// hashTestReader also exposes WriterTo through strings.Reader. A copy that
// uses WriterTo would bypass Read and miss the cancellation.
type hashTestReader struct {
	*strings.Reader
	afterRead func()
	reads     int
}

func (r *hashTestReader) Read(p []byte) (int, error) {
	r.reads++
	n, err := r.Reader.Read(p[:1])
	r.afterRead()
	return n, err
}

func TestReadLocalFileHashCancellation(t *testing.T) {
	t.Parallel()
	for _, want := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(want.Error(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				afterRead := cancel
				if want == context.DeadlineExceeded {
					deadlineCtx, stop := context.WithTimeout(ctx, time.Second)
					defer stop()
					ctx = deadlineCtx
					afterRead = func() { <-deadlineCtx.Done() }
				}
				src := &hashTestReader{Reader: strings.NewReader("abc"), afterRead: afterRead}
				if _, _, err := hashLocalFile(ctx, src); err != want || src.reads != 1 {
					t.Fatalf("hash error = %v after %d reads, want %v after 1 read", err, src.reads, want)
				}
			})
		})
	}
}

func TestReadLocalFileHashWithLiveContext(t *testing.T) {
	t.Parallel()
	const text = "abc"
	src := &hashTestReader{Reader: strings.NewReader(text), afterRead: func() {}}
	size, digest, err := hashLocalFile(t.Context(), src)
	sum := sha256.Sum256([]byte(text))
	if err != nil || size != int64(len(text)) || digest != hex.EncodeToString(sum[:]) || src.reads != len(text)+1 {
		t.Fatalf("hash = (%d, %q, %v) after %d reads", size, digest, err, src.reads)
	}

	if _, _, err := hashLocalFile(t.Context(), iotest.ErrReader(io.ErrUnexpectedEOF)); err != io.ErrUnexpectedEOF {
		t.Fatalf("hash error = %v, want %v", err, io.ErrUnexpectedEOF)
	}
}

func TestReadLocalFileLookupError(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	root := openTestSyncRoot(t, t.TempDir())
	_, ok, err := readLocalFile(t.Context(), root, strings.Repeat("a", 4096), "", false)
	if ok || !errors.Is(err, syscall.ENAMETOOLONG) {
		t.Fatalf("readLocalFile = present %t, error %v, want ENAMETOOLONG", ok, err)
	}
}

func TestReadLocalFileRejectsSwapBeforeOpen(t *testing.T) {
	t.Parallel()
	root := openTestSyncRoot(t, t.TempDir())
	const name = "file.txt"
	if err := root.WriteFile(name, []byte("sample"), 0o644); err != nil {
		t.Fatal(err)
	}
	listed, err := root.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := replaceSyncTestFile(root.Name(), name, "saved.txt"); err != nil {
		t.Fatal(err)
	}

	file, err := openSyncFile(root, name, listed)
	if file != nil {
		file.Close()
		t.Fatal("opened a different file")
	}
	requireSyncFileChange(t, err, name, syncFileIdentityChanged)
}

func TestOpenSyncFileReportsPermissionError(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	root := openTestSyncRoot(t, t.TempDir())
	const name = "secret.txt"
	if err := root.WriteFile(name, []byte("sample"), 0o644); err != nil {
		t.Fatal(err)
	}
	listed, err := root.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	needUnreadableFile(t, filepath.Join(root.Name(), name))

	file, err := openSyncFile(root, name, listed)
	if file != nil {
		file.Close()
		t.Fatal("opened an unreadable file")
	}
	var changed *syncFileChangedError
	if errors.As(err, &changed) || !errors.Is(err, fs.ErrPermission) || !strings.Contains(err.Error(), name) {
		t.Fatalf("openSyncFile error = %v, want a permission error that names %q", err, name)
	}
}

func TestOpenSyncFileReportsChangeOfUnreadableFile(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	root := openTestSyncRoot(t, t.TempDir())
	const name = "secret.txt"
	if err := root.WriteFile(name, []byte("sample"), 0o644); err != nil {
		t.Fatal(err)
	}
	listed, err := root.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := replaceSyncTestFile(root.Name(), name, "saved.txt"); err != nil {
		t.Fatal(err)
	}
	needUnreadableFile(t, filepath.Join(root.Name(), name))

	// The replacement is a different file, so the change wins over the open error.
	_, err = openSyncFile(root, name, listed)
	requireSyncFileChange(t, err, name, syncFileIdentityChanged)
}

func TestOpenSyncFileReportsRemovedFile(t *testing.T) {
	t.Parallel()
	root := openTestSyncRoot(t, t.TempDir())
	const name = "gone.txt"
	if err := root.WriteFile(name, []byte("sample"), 0o644); err != nil {
		t.Fatal(err)
	}
	listed, err := root.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Remove(name); err != nil {
		t.Fatal(err)
	}
	_, err = openSyncFile(root, name, listed)
	requireSyncFileChange(t, err, name, syncFileIdentityChanged)
}

func TestSyncStopsBeforeUploadOnUnreadableFile(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	const name = "secret.txt"
	dir := newRepo(t, map[string]string{name: "sample", "other.txt": "other"}, nil, "")
	needUnreadableFile(t, filepath.Join(dir, name))

	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	_, err := c.Sync(t.Context(), params)
	var changed *syncFileChangedError
	if err == nil || errors.As(err, &changed) || !errors.Is(err, fs.ErrPermission) || !strings.Contains(err.Error(), name) {
		t.Fatalf("Sync error = %v, want a permission error that names %q", err, name)
	}
	if got := srv.Calls(writeProc); got != 0 {
		t.Fatalf("sync sent %d file writes after the scan failed", got)
	}
}

// needUnreadableFile removes all permissions from path. It skips the test when
// the process can still open the file, for example as root.
func needUnreadableFile(t *testing.T, path string) {
	t.Helper()
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	if f, err := os.Open(path); err == nil {
		f.Close()
		t.Skip("the process can read files without permissions")
	}
}

// Keep the old file allocated so the replacement has a different identity.
func replaceSyncTestFile(dir, name, saved string) error {
	if err := os.Rename(filepath.Join(dir, name), filepath.Join(dir, saved)); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name), []byte("sample"), 0o644)
}

func requireSyncFileChange(t *testing.T, err error, rel string, reason syncFileChange) {
	t.Helper()
	var changed *syncFileChangedError
	if !errors.As(err, &changed) || changed.rel != rel || changed.reason != reason ||
		err.Error() != "sandrun: "+rel+" changed during the sync; sync again" {
		t.Fatalf("sync error = %v, want change of %q with reason %s", err, rel, reason)
	}
}

func TestSyncRejectsLocalIdentityChangeBeforeUpload(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	const name = "source.txt"
	dir := newRepo(t, map[string]string{name: "sample"}, nil, "")
	var logs bytes.Buffer
	c.logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
		if req.GetEnv()[guestEnvLock] != "" && req.GetEnv()[guestEnvForce] != "" {
			if err := replaceSyncTestFile(dir, name, filepath.Join(".git", "saved.txt")); err != nil {
				t.Error(err)
			}
		}
	}

	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	_, err := c.Sync(t.Context(), params)
	requireSyncFileChange(t, err, name, syncFileIdentityChanged)
	if got := srv.Calls(writeProc); got != 0 {
		t.Fatalf("sync sent %d file writes after refusing the source file", got)
	}
	const message = "sandrun sync file changed after listing"
	var refusals int
	for _, line := range bytes.Split(bytes.TrimSpace(logs.Bytes()), []byte("\n")) {
		var record map[string]any
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatal(err)
		}
		if record["msg"] != message {
			continue
		}
		refusals++
		if record["level"] != "DEBUG" || record["reason"] != string(syncFileIdentityChanged) ||
			record["dev_session_id"] != ds.GetDevSessionId() || bytes.Contains(line, []byte(name)) {
			t.Errorf("unexpected refusal record %s", line)
		}
	}
	if refusals != 1 {
		t.Errorf("logged %d refusals, want 1", refusals)
	}
}

func TestPruneDirs(t *testing.T) {
	t.Parallel()
	changed := []localFile{{rel: "a"}, {rel: "x/y"}}
	got, aliases := pruneDirs([]string{"a/b/c/old", "a/d", "x/y/z", "other/dir/f", "a"}, changed, sandrunv1.GuestOs_GUEST_OS_LINUX)
	want := []string{"a/b/c", "a/b", "x/y", "a"}
	if !slices.Equal(got, want) || len(aliases) != 0 {
		t.Fatalf("pruneDirs = %q, %q; want %q and no aliases", got, aliases, want)
	}
}

func TestPruneDirsAliases(t *testing.T) {
	t.Parallel()
	deleted := []string{"Assets/nested/old.txt", "Assets/nested/another.txt", "Exact/sub/old.txt", "caf\u00e9/nested/old.txt"}
	changed := []localFile{{rel: "assets"}, {rel: "Exact"}, {rel: "cafe\u0301"}}
	wantExact := []string{"Exact/sub", "Exact"}
	for _, tc := range []struct {
		osys sandrunv1.GuestOs
		want []string
	}{
		{osys: sandrunv1.GuestOs_GUEST_OS_LINUX},
		{osys: sandrunv1.GuestOs_GUEST_OS_WINDOWS, want: []string{
			"Assets", "assets", "Assets/nested",
			"Assets", "assets", "Assets",
		}},
		{osys: sandrunv1.GuestOs_GUEST_OS_MACOS, want: []string{
			"Assets", "assets", "Assets/nested",
			"caf\u00e9", "cafe\u0301", "caf\u00e9/nested",
			"Assets", "assets", "Assets",
			"caf\u00e9", "cafe\u0301", "caf\u00e9",
		}},
	} {
		t.Run(tc.osys.String(), func(t *testing.T) {
			exact, aliases := pruneDirs(deleted, changed, tc.osys)
			if !slices.Equal(exact, wantExact) || !slices.Equal(aliases, tc.want) {
				t.Fatalf("pruneDirs = %q, %q; want %q, %q", exact, aliases, wantExact, tc.want)
			}
		})
	}
}

func TestPruneDirsApplyAliasRecords(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	dir := t.TempDir()
	ws := filepath.Join(dir, "work")
	old := "-Assets\n'"
	nested := old + "/nested\n'"
	if err := os.MkdirAll(filepath.Join(ws, nested), 0o755); err != nil {
		t.Fatal(err)
	}
	// A second spelling with ./ refers to the same directory on any volume.
	incoming := "./" + old
	list := filepath.Join(dir, "alias-prune-list")
	if err := os.WriteFile(list, pathList([]string{old, incoming, nested, old, incoming, old}, false), 0o644); err != nil {
		t.Fatal(err)
	}
	args, err := guestCommand(sandrunv1.GuestOs_GUEST_OS_MACOS, opApply)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(args[2], "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == "xargs" && slices.Contains(fields, "-x") {
			t.Fatalf("xargs -x splits NUL-separated alias records on macOS: %s", line)
		}
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), guestEnvWorkspace + "=" + ws, guestEnvAliasPrunes + "=" + list}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("prune alias directories: %v: %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(ws, old)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old directory was not removed: %v", err)
	}
}

// posixGuestOS matches the guest OS to the host tar used by the test server.
func posixGuestOS() sandrunv1.GuestOs {
	if runtime.GOOS == "darwin" {
		return sandrunv1.GuestOs_GUEST_OS_MACOS
	}
	return sandrunv1.GuestOs_GUEST_OS_LINUX
}

// tarOf builds an archive from headers; regular entries get body content.
func tarOf(t *testing.T, entries ...*tar.Header) *bytes.Reader {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, h := range entries {
		body := ""
		if h.Typeflag == tar.TypeReg {
			body = strings.Repeat("x", int(h.Size))
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if body != "" {
			_, _ = tw.Write([]byte(body))
		}
	}
	_ = tw.Close()
	return bytes.NewReader(b.Bytes())
}

func TestSyncPathListEncoding(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		windows bool
		paths   []string
		want    string
	}{
		{"Windows ordinary first", true, []string{"dir/plain", "\ufefflater"}, "\xef\xbb\xbfdir\\plain\n\ufefflater\n"},
		{"Windows U+FEFF first", true, []string{"\ufefffirst", "dir/\ufefflater"}, "\xef\xbb\xbf\ufefffirst\ndir\\\ufefflater\n"},
		{"POSIX", false, []string{"\ufefffirst", "dir/\ufefflater\nname"}, "\ufefffirst\x00dir/\ufefflater\nname\x00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := pathList(tc.paths, tc.windows); string(got) != tc.want {
				t.Errorf("path list = % x, want % x", got, tc.want)
			}
		})
	}
}

func TestSyncWindowsLinkListEncoding(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		first string
		want  string
	}{
		{"ordinary first", "plain", "\xef\xbb\xbfplain\ttarget\\file\n\ufefflater\ttarget\\\ufefffile\n"},
		{"U+FEFF first", "\ufefffirst", "\xef\xbb\xbf\ufefffirst\ttarget\\file\n\ufefflater\ttarget\\\ufefffile\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			links := []localFile{localSymlink(tc.first, "target/file"), localSymlink("\ufefflater", "target/\ufefffile")}
			if got := windowsLinkList(links); string(got) != tc.want {
				t.Errorf("link list = % x, want % x", got, tc.want)
			}
		})
	}
}

func TestGuestCommandsAndPaths(t *testing.T) {
	t.Parallel()
	cmd, err := guestCommand(sandrunv1.GuestOs_GUEST_OS_WINDOWS, opApply)
	if err != nil || cmd[0] != "powershell.exe" || cmd[len(cmd)-2] != "-EncodedCommand" {
		t.Fatalf("windows command %v %v", cmd, err)
	}
	if !strings.Contains(windowsScripts[opApply], `System32\tar.exe`) {
		t.Fatal("the Windows apply script does not use tar.exe")
	}
	cmd, _ = guestCommand(sandrunv1.GuestOs_GUEST_OS_LINUX, opLock)
	if cmd[0] != "sh" || cmd[1] != "-c" {
		t.Fatalf("posix command %v", cmd)
	}
	if _, err := guestCommand(sandrunv1.GuestOs_GUEST_OS_UNSPECIFIED, opLock); err == nil {
		t.Fatal("unspecified guest OS accepted")
	}
	win := &sandrunv1.DevSession{GuestOs: sandrunv1.GuestOs_GUEST_OS_WINDOWS, WorkspacePath: `C:\work\`}
	if got := guestSibling(win, lockSuffix); got != `C:\work.sandrun-sync.lock` {
		t.Fatalf("windows sibling %q", got)
	}
	if got := guestResolve(win, "out/bin"); got != `C:\work\out\bin` {
		t.Fatalf("windows resolve %q", got)
	}
	if got := guestResolve(win, `D:\x`); got != `D:\x` {
		t.Fatalf("windows absolute %q", got)
	}
	lin := &sandrunv1.DevSession{GuestOs: sandrunv1.GuestOs_GUEST_OS_LINUX, WorkspacePath: "/home/dev/work"}
	if got := guestSibling(lin, manifestSuffix); got != "/home/dev/work.sandrun-sync.json" {
		t.Fatalf("linux sibling %q", got)
	}
	if got := guestResolve(lin, "/tmp/x"); got != "/tmp/x" {
		t.Fatalf("linux absolute %q", got)
	}
}

// Keep the fake import used when tests are filtered.
var _ = sandruntest.DefaultAPIKey
