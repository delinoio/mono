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
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"
	"unicode/utf8"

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

func TestTransferWithoutWorkspace(t *testing.T) {
	t.Parallel()
	guestOS := sandrunv1.GuestOs_GUEST_OS_LINUX
	switch runtime.GOOS {
	case "windows":
		guestOS = sandrunv1.GuestOs_GUEST_OS_WINDOWS
	case "darwin":
		guestOS = sandrunv1.GuestOs_GUEST_OS_MACOS
	}
	for _, tc := range []struct {
		name           string
		force          bool
		removeManifest bool
		breakArchive   bool
		pendingUpdates bool
	}{
		{name: "prior manifest"},
		{name: "prior manifest and pending updates", pendingUpdates: true},
		{name: "force", force: true},
		{name: "manifest removed", removeManifest: true},
		{name: "force and manifest removed", force: true, removeManifest: true},
		{name: "retry after apply fails", breakArchive: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, guestOS)
			ws := ds.GetWorkspacePath()
			dir := newRepo(t, map[string]string{"a.txt": "unchanged"}, nil, "")
			params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
			if _, err := c.Sync(t.Context(), params); err != nil {
				t.Fatal(err)
			}
			prior := guestManifest(t, ds)
			if err := os.RemoveAll(ws); err != nil {
				t.Fatal(err)
			}
			if tc.removeManifest {
				if err := os.Remove(ws + manifestSuffix); err != nil {
					t.Fatal(err)
				}
			}
			if tc.pendingUpdates {
				if err := os.WriteFile(ws+pendingUpdatesSuffix, pathList([]string{"a.txt"}, false), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("added"), 0o644); err != nil {
				t.Fatal(err)
			}
			params.Force = tc.force
			if tc.breakArchive {
				srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
					env := req.GetEnv()
					if archive := env[guestEnvArchive]; archive != "" && env[guestEnvWorkspace] != "" {
						if err := os.WriteFile(archive, []byte("invalid tar"), 0o644); err != nil {
							t.Error(err)
						}
					}
				}
				_, err := c.Sync(t.Context(), params)
				srv.BeforeExec = nil
				if connect.CodeOf(err) != connect.CodeInternal {
					t.Fatalf("sync with corrupt archive = %v, want apply failure", err)
				}
				if info, err := os.Stat(ws); err != nil || !info.IsDir() {
					t.Fatalf("workspace should exist after failed apply: %v", err)
				}
				if _, err := os.Stat(ws + manifestSuffix); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("stale manifest survived failed apply: %v", err)
				}
			}
			res, err := c.Sync(t.Context(), params)
			if err != nil || res.Uploaded != 2 || res.Skipped != 0 {
				t.Fatalf("restoring the workspace = %+v, %v", res, err)
			}
			if a, b := readGuest(t, ds, "a.txt"), readGuest(t, ds, "b.txt"); a != "unchanged" || b != "added" {
				t.Fatalf("restored files = %q and %q", a, b)
			}
			m := guestManifest(t, ds)
			bHash := sha256.Sum256([]byte("added"))
			if len(m.Files) != 2 || m.Files["a.txt"] != prior.Files["a.txt"] ||
				m.Files["b.txt"] != (manifestEntry{Size: 5, SHA256: hex.EncodeToString(bHash[:]), Mode: modeFile}) {
				t.Fatalf("restored manifest = %+v", m)
			}
			requireTransferWorkingDirectories(t, ds, srv)
			checkPendingUpdates(t, ws)
		})
	}

	t.Run("download", func(t *testing.T) {
		c, srv, org := newTestClient(t, "")
		ds := newSession(t, c, srv, org, guestOS)
		ws := ds.GetWorkspacePath()
		if err := os.RemoveAll(ws); err != nil {
			t.Fatal(err)
		}
		local := t.TempDir()
		for _, p := range []string{"missing.txt", filepath.Join(ws, "missing.txt")} {
			_, err := c.Download(t.Context(), DownloadParams{
				OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: p,
				LocalPath: filepath.Join(local, "missing.txt"),
			})
			if connect.CodeOf(err) != connect.CodeNotFound {
				t.Fatalf("download of %q = %v, want not_found", p, err)
			}
		}

		outside := t.TempDir()
		file := filepath.Join(outside, "result.txt")
		if err := os.WriteFile(file, []byte("built"), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			guestPath string
			dest      string
			file      string
		}{
			{guestPath: file, dest: "file", file: "file"},
			{guestPath: outside, dest: "directory", file: filepath.Join("directory", "result.txt")},
		} {
			_, err := c.Download(t.Context(), DownloadParams{
				OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: tc.guestPath,
				LocalPath: filepath.Join(local, tc.dest),
			})
			if err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(filepath.Join(local, tc.file)); err != nil || string(got) != "built" {
				t.Fatalf("downloaded file = %q, %v", got, err)
			}
		}
		requireTransferWorkingDirectories(t, ds, srv)

		// A user command with no working directory still receives the workspace.
		if err := os.Mkdir(ws, 0o755); err != nil {
			t.Fatal(err)
		}
		command := []string{"pwd"}
		if guestOS == sandrunv1.GuestOs_GUEST_OS_WINDOWS {
			command = []string{"cmd.exe", "/d", "/c", "cd"}
		}
		var output collected
		res, err := c.Exec(t.Context(), ExecParams{
			OrganizationID: org, DevSessionID: ds.GetDevSessionId(), Command: command, OnEvent: output.on,
		})
		if err != nil || res.ExitCode == nil || *res.ExitCode != 0 {
			t.Fatalf("user command = %+v, %v", res, err)
		}
		reqs := srv.ExecRequests()
		if got := reqs[len(reqs)-1].GetWorkingDirectory(); got != "" {
			t.Fatalf("user working directory in request = %q, want empty", got)
		}
		dir, err := os.Stat(strings.TrimSpace(output.stdout.String()))
		want, wantErr := os.Stat(ws)
		if err != nil || wantErr != nil || !os.SameFile(dir, want) {
			t.Fatalf("user command ran in %q, want %q", output.stdout.String(), ws)
		}
	})

	t.Run("missing workspace parent", func(t *testing.T) {
		c, srv, org := newTestClient(t, "")
		ds := newSession(t, c, srv, org, guestOS)
		parent := filepath.Dir(ds.GetWorkspacePath())
		if err := os.RemoveAll(parent); err != nil {
			t.Fatal(err)
		}
		dir := newRepo(t, map[string]string{"a.txt": "a"}, nil, "")
		_, err := c.Sync(t.Context(), SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
		if connect.CodeOf(err) != connect.CodeInternal {
			t.Fatalf("sync without workspace parent = %v, want lock failure", err)
		}
		if _, err := os.Stat(parent); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("sync recreated the workspace parent: %v", err)
		}
		requireTransferWorkingDirectories(t, ds, srv)
	})
}

func requireTransferWorkingDirectories(t *testing.T, ds *sandrunv1.DevSession, srv *sandruntest.Server) {
	t.Helper()
	want := "/"
	if ds.GetGuestOs() == sandrunv1.GuestOs_GUEST_OS_WINDOWS {
		want = filepath.VolumeName(ds.GetWorkspacePath()) + `\`
	}
	reqs := srv.ExecRequests()
	if len(reqs) == 0 {
		t.Fatal("transfer sent no guest exec requests")
	}
	for _, req := range reqs {
		if got := req.GetWorkingDirectory(); got != want {
			t.Fatalf("transfer working directory = %q, want %q", got, want)
		}
	}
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
	if plan, err := planSync(local, old, nil, sandrunv1.GuestOs_GUEST_OS_LINUX); err != nil || !plan.empty() {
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

func TestSyncCaseCollisionsAndWindowsNames(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ctx := context.Background()
	// The colliding paths exist only on a case-sensitive local file system.
	// On a case-insensitive one (the default on macOS) the second write
	// replaces the first file, so there is no collision to detect.
	if !caseSensitiveDir(t, t.TempDir()) {
		t.Log("the local file system ignores case; the case collision checks are skipped")
	} else {
		testSyncCaseCollisions(t, c, srv, org)
	}

	writes := srv.Calls(writeProc)
	invalid := newRepo(t, map[string]string{"con.txt": "x", "a:b.txt": "x", "trailing. ": "x", "ok.txt": "x", "dir/AUX": "x"}, nil, "")
	win := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_WINDOWS)
	_, err := c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: win.GetDevSessionId(), LocalDir: invalid})
	var pe *PathRuleError
	if !errors.As(err, &pe) || pe.Rule != PathRuleInvalidWindowsName || len(pe.Paths) != 4 {
		t.Fatalf("invalid names error = %v", err)
	}
	if srv.Calls(writeProc) != writes {
		t.Fatal("a rejected sync uploaded")
	}
}

func TestValidRelPath(t *testing.T) {
	t.Parallel()

	for _, p := range []string{
		"a", "a/b", "a/b.txt", ".hidden", "a/.b", `a\b`, "C:x", "...", "a/...",
		"bad\xffname.txt", "dir/\xfe\xff", ".\xff",
	} {
		if !validRelPath(p) {
			t.Errorf("validRelPath(%q) = false, want true", p)
		}
	}
	for _, p := range []string{
		"", ".", "..", "./a", "a/.", "a/./b", "a/..", "a/../b", "../a", "/a", "a/", "a//b", "a\x00b", "\x00",
		"dir/\xff/..", "/\xff", "dir/\xff\x00",
	} {
		if validRelPath(p) {
			t.Errorf("validRelPath(%q) = true, want false", p)
		}
	}
}

func TestSyncInvalidUTF8(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	dir := newRepo(t, map[string]string{"ok.txt": "ok"}, nil, "")
	const bad = "bad\xffname.txt"
	badPath := filepath.Join(dir, bad)
	if err := os.WriteFile(badPath, []byte("new"), 0o644); err != nil {
		if errors.Is(err, fs.ErrInvalid) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.EILSEQ) {
			t.Skipf("the local file system rejected a non-UTF-8 file name: %v", err)
		}
		t.Fatal(err)
	}
	if got := PathRuleInvalidUTF8.String(); got != "invalid_utf8" {
		t.Fatalf("rule identifier = %q", got)
	}
	linux := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	for _, guestOS := range []sandrunv1.GuestOs{
		sandrunv1.GuestOs_GUEST_OS_LINUX, sandrunv1.GuestOs_GUEST_OS_MACOS, sandrunv1.GuestOs_GUEST_OS_WINDOWS,
	} {
		t.Run(guestOS.String(), func(t *testing.T) {
			ds := linux
			if guestOS != sandrunv1.GuestOs_GUEST_OS_LINUX {
				ds = newSession(t, c, srv, org, guestOS)
			}
			reads, writes, execs := len(srv.ReadRequests()), srv.Calls(writeProc), srv.Calls(execProc)
			_, err := c.Sync(context.Background(), SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir, Force: true})
			var pe *PathRuleError
			if connect.CodeOf(err) != connect.CodeFailedPrecondition || !errors.As(err, &pe) ||
				pe.Rule != PathRuleInvalidUTF8 || len(pe.Paths) != 1 || !slices.Equal(pe.Paths[0], []string{bad}) {
				t.Fatalf("invalid UTF-8 error = %v, path error = %+v", err, pe)
			}
			if msg := err.Error(); !utf8.ValidString(msg) || !strings.Contains(msg, strconv.Quote(bad)) {
				t.Fatalf("error must quote the path and contain valid UTF-8: %q", msg)
			}
			if len(srv.ReadRequests()) != reads || srv.Calls(writeProc) != writes || srv.Calls(execProc) != execs {
				t.Fatal("a rejected sync read or wrote files or ran guest commands")
			}
			if _, err := os.Stat(ds.GetWorkspacePath() + manifestSuffix); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("manifest must be absent after rejection: %v", err)
			}
		})
	}

	const valid = "ü.txt"
	if err := os.Rename(badPath, filepath.Join(dir, valid)); err != nil {
		t.Fatal(err)
	}
	params := SyncParams{OrganizationID: org, DevSessionID: linux.GetDevSessionId(), LocalDir: dir}
	res, err := c.Sync(context.Background(), params)
	if err != nil || res.Uploaded != 2 || res.Deleted != 0 || res.Skipped != 0 {
		t.Fatalf("sync after rename = %+v, %v", res, err)
	}
	writes, execs := srv.Calls(writeProc), srv.Calls(execProc)
	for range 2 {
		res, err = c.Sync(context.Background(), params)
		if err != nil || res.Uploaded != 0 || res.Deleted != 0 || res.Skipped != 2 || res.BytesSent != 0 {
			t.Fatalf("unchanged sync = %+v, %v", res, err)
		}
	}
	if srv.Calls(writeProc) != writes || srv.Calls(execProc)-execs != 4 {
		t.Fatal("each unchanged sync must only run lock and cleanup commands without writing files")
	}
	if m := guestManifest(t, linux); !m.PathsValidated || m.Files[valid].Mode != modeFile {
		t.Fatalf("manifest did not record the valid path %q: %+v", valid, m)
	}
}

func TestSyncLegacyAmbiguousUTF8Manifest(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	for _, scenario := range []struct {
		name              string
		localHasPath      bool
		clearMarkerOnLock bool
	}{
		{name: "drop stale entry without applying"},
		{name: "replan when only the validation marker changes", clearMarkerOnLock: true},
		{name: "reupload matching local file before managing it", localHasPath: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			ws := ds.GetWorkspacePath()
			const raw = "entry-\xff.txt"
			const replacement = "entry-\ufffd.txt"
			tracked := map[string]string{"ok.txt": "ok"}
			if scenario.localHasPath {
				tracked[replacement] = "old local"
			}
			dir := newRepo(t, tracked, nil, "")
			for name, contents := range map[string]string{"ok.txt": "ok", replacement: "guest created", raw: "old local"} {
				if err := os.WriteFile(filepath.Join(ws, name), []byte(contents), 0o644); err != nil {
					if name == raw && (errors.Is(err, fs.ErrInvalid) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.EILSEQ)) {
						t.Skipf("the guest file system rejected a non-UTF-8 file name: %v", err)
					}
					t.Fatal(err)
				}
			}
			okHash := sha256.Sum256([]byte("ok"))
			oldHash := sha256.Sum256([]byte("old local"))
			m := manifest{
				Version: manifestVersion,
				Files: map[string]manifestEntry{
					"ok.txt":    {Size: 2, SHA256: hex.EncodeToString(okHash[:]), Mode: modeFile},
					replacement: {Size: 9, SHA256: hex.EncodeToString(oldHash[:]), Mode: modeFile},
				},
				PathsValidated: scenario.clearMarkerOnLock,
			}
			writeManifest := func(m manifest) error {
				body, err := json.Marshal(m)
				if err != nil {
					return err
				}
				return os.WriteFile(ws+manifestSuffix, body, 0o644)
			}
			if err := writeManifest(m); err != nil {
				t.Fatal(err)
			}
			if scenario.clearMarkerOnLock {
				cleared := false
				srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
					if req.GetEnv()[guestEnvForce] != "" && !cleared {
						cleared = true
						legacy := m
						legacy.PathsValidated = false
						if err := writeManifest(legacy); err != nil {
							t.Error(err)
						}
					}
				}
			}
			ctx := context.Background()
			params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
			writes, execs := srv.Calls(writeProc), srv.Calls(execProc)
			res, err := c.Sync(ctx, params)
			if err != nil {
				t.Fatal(err)
			}
			next := guestManifest(t, ds)
			if !next.PathsValidated || next.Version != manifestVersion || next.Files["ok.txt"].Mode != modeFile {
				t.Fatalf("updated manifest = %+v", next)
			}
			if res.Deleted != 0 || res.Skipped != 1 || readGuest(t, ds, raw) != "old local" {
				t.Fatalf("sync must preserve the raw-byte guest file and skip ok.txt: %+v", res)
			}
			if scenario.localHasPath {
				if res.Uploaded != 1 || len(res.Warnings) != 0 || next.Files[replacement].Mode != modeFile ||
					readGuest(t, ds, replacement) != "old local" {
					t.Fatalf("sync must reupload the selected U+FFFD path: %+v, manifest %+v", res, next)
				}
				if err := os.Remove(filepath.Join(dir, replacement)); err != nil {
					t.Fatal(err)
				}
				res, err = c.Sync(ctx, params)
				if err != nil || res.Deleted != 1 || len(res.Warnings) != 0 {
					t.Fatalf("deletion from a validated manifest = %+v, %v", res, err)
				}
				if _, err := os.Stat(filepath.Join(ws, replacement)); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("validated U+FFFD path must be deleted: %v", err)
				}
				return
			}
			if res.Uploaded != 0 || res.BytesSent != 0 || len(res.Warnings) != 1 ||
				!strings.Contains(res.Warnings[0], strconv.Quote(replacement)) || len(next.Files) != 1 ||
				readGuest(t, ds, replacement) != "guest created" {
				t.Fatalf("sync must warn, preserve the guest file and drop the stale entry: %+v, manifest %+v", res, next)
			}
			if srv.Calls(writeProc)-writes != 1 || srv.Calls(execProc)-execs != 2 {
				t.Fatal("a manifest-only update must write the manifest and only run lock and cleanup commands")
			}
			res, err = c.Sync(ctx, params)
			if err != nil || res.Uploaded != 0 || res.Deleted != 0 || res.Skipped != 1 || len(res.Warnings) != 0 {
				t.Fatalf("unchanged sync after dropping the stale entry = %+v, %v", res, err)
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

func testSyncCaseCollisions(t *testing.T, c *Client, srv *sandruntest.Server, org string) {
	t.Helper()
	ctx := context.Background()
	collide := newRepo(t, map[string]string{"Readme.md": "1", "README.md": "2", "Src/a.go": "a", "src/b.go": "b"}, nil, "")
	for _, os := range []sandrunv1.GuestOs{sandrunv1.GuestOs_GUEST_OS_MACOS, sandrunv1.GuestOs_GUEST_OS_WINDOWS} {
		ds := newSession(t, c, srv, org, os)
		_, err := c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: collide})
		var pe *PathRuleError
		if !errors.As(err, &pe) || pe.Rule != PathRuleCaseCollision || len(pe.Paths) != 2 {
			t.Fatalf("%s: case collision error = %v", os, err)
		}
		if !strings.Contains(err.Error(), "README.md and Readme.md") {
			t.Fatalf("message %q", err.Error())
		}
	}
	// Linux keeps case: the same tree syncs.
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	if _, err := c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: collide}); err != nil {
		t.Fatal(err)
	}

}

func TestInvalidWindowsPath(t *testing.T) {
	t.Parallel()
	for p, want := range map[string]bool{
		"ok.txt": false, "dir/file.go": false, "CON": true, "con.txt": true, "lpt1.log": true, "COM9": true,
		"a<b": true, "a|b": true, "x?": true, "x*": true, `a"b`: true, "end.": true, "end ": true, "a\x01b": true,
		"console.txt": false, "aux-file": false,
	} {
		if got := invalidWindowsPath(p); got != want {
			t.Errorf("invalidWindowsPath(%q) = %v, want %v", p, got, want)
		}
	}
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

func TestSyncRestoresRevertedFileAfterManifestWriteFailure(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	ws := ds.GetWorkspacePath()
	const tracked = "tracked.txt"
	dir := newRepo(t, map[string]string{tracked: "alpha"}, nil, "")
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if _, err := c.Sync(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	before := guestManifest(t, ds)
	if err := os.WriteFile(filepath.Join(ws, "build.log"), []byte("guest output"), 0o644); err != nil {
		t.Fatal(err)
	}
	setLocal := func(contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, tracked), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
		env := req.GetEnv()
		if env[guestEnvWorkspace] == ws && env[guestEnvLock] == "" {
			srv.Fail(writeProc, connect.NewError(connect.CodePermissionDenied, errors.New("manifest write denied")))
		}
	}
	setLocal("bravo")
	if res, err := c.Sync(t.Context(), params); res != nil || connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("sync with failed manifest write = %+v, %v", res, err)
	}
	if got := readGuest(t, ds, tracked); got != "bravo" {
		t.Fatalf("guest file after failed manifest write = %q", got)
	}
	if got := guestManifest(t, ds); !maps.Equal(got.Files, before.Files) {
		t.Fatalf("manifest after failed write = %+v, want %+v", got, before)
	}
	if _, err := os.Stat(ws + lockSuffix); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("lock after failed manifest write: %v", err)
	}
	checkPendingUpdates(t, ws, tracked)

	setLocal("alpha")
	srv.BeforeExec = nil
	fresh, err := New(Options{BaseURL: srv.URL, APIKey: srv.AccessToken})
	if err != nil {
		t.Fatal(err)
	}
	res, err := fresh.Sync(t.Context(), params)
	if got := readGuest(t, ds, tracked); err != nil || res == nil || res.Uploaded != 1 || got != "alpha" {
		t.Fatalf("sync after reverting local bytes = %+v, %v, guest file = %q", res, err, got)
	}
	if got := guestManifest(t, ds); !maps.Equal(got.Files, before.Files) {
		t.Fatalf("manifest after retry = %+v, want %+v", got, before)
	}
	if got := readGuest(t, ds, "build.log"); got != "guest output" {
		t.Fatalf("guest-only file after retry = %q", got)
	}
	checkPendingUpdates(t, ws)
	writes := srv.Calls(writeProc)
	res, err = fresh.Sync(t.Context(), params)
	if err != nil || res == nil || res.Uploaded != 0 || res.Skipped != 1 || res.BytesSent != 0 || srv.Calls(writeProc) != writes {
		t.Fatalf("unchanged sync after repair = %+v, %v", res, err)
	}
}

func TestSyncReplaysRevertedSymlinkUpdate(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	t.Run("linux/retarget link", func(t *testing.T) {
		testSyncReplaysRevertedSymlinkUpdate(t, sandrunv1.GuestOs_GUEST_OS_LINUX, false)
	})
	t.Run("linux/replace regular file", func(t *testing.T) {
		testSyncReplaysRevertedSymlinkUpdate(t, sandrunv1.GuestOs_GUEST_OS_LINUX, true)
	})
	t.Run("macos/retarget link", func(t *testing.T) {
		testSyncReplaysRevertedSymlinkUpdate(t, sandrunv1.GuestOs_GUEST_OS_MACOS, false)
	})
}

func testSyncReplaysRevertedSymlinkUpdate(t *testing.T, guestOS sandrunv1.GuestOs, regular bool) {
	t.Helper()
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, guestOS)
	ws := ds.GetWorkspacePath()
	const link = "link"
	targets := map[string]string{"a.txt": "target A", "b.txt": "target B"}
	a, b := "a.txt", "b.txt"
	windows := guestOS == sandrunv1.GuestOs_GUEST_OS_WINDOWS
	var dir string
	if windows {
		a, b = filepath.Join(ws, a), filepath.Join(ws, b)
		dir = newGitSymlinkPlaceholder(t, a)
	} else {
		dir = newRepo(t, map[string]string{link: "original file"}, nil, "")
	}
	for name, content := range targets {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	local := filepath.Join(dir, link)
	setLocalLink := func(target string) {
		t.Helper()
		if windows {
			if err := os.WriteFile(local, []byte(target), 0o644); err != nil {
				t.Fatal(err)
			}
			return
		}
		if err := os.Remove(local); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, local); err != nil {
			t.Fatal(err)
		}
	}
	if !regular && !windows {
		setLocalLink(a)
	}

	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	initial, err := c.Sync(t.Context(), params)
	if err != nil || initial == nil || initial.Uploaded != len(targets)+1 || len(initial.Warnings) != 0 {
		t.Fatalf("initial sync = %+v, %v", initial, err)
	}
	before := guestManifest(t, ds)
	sentinel := filepath.Join(ws, "guest-output")
	if err := os.WriteFile(sentinel, []byte("build output"), 0o644); err != nil {
		t.Fatal(err)
	}
	checkOriginal := func() {
		t.Helper()
		if regular {
			fi, err := os.Lstat(filepath.Join(ws, link))
			if err != nil || !fi.Mode().IsRegular() || readGuest(t, ds, link) != "original file" {
				t.Fatalf("guest path should be the original regular file: %v, %v", fi, err)
			}
		} else if got, err := os.Readlink(filepath.Join(ws, link)); err != nil || got != a {
			t.Fatalf("guest link = %q, %v, want %q", got, err, a)
		}
		if got := guestManifest(t, ds); !maps.Equal(got.Files, before.Files) {
			t.Fatalf("manifest = %+v, want %+v", got, before)
		}
	}

	setLocalLink(b)
	pendingDenied := errors.New("pending write denied")
	// The archive or Windows link list fits in one chunk. Deny the next write.
	srv.Fail(writeProc, nil, connect.NewError(connect.CodePermissionDenied, pendingDenied))
	execs := srv.Calls(execProc)
	if res, err := c.Sync(t.Context(), params); res != nil || connect.CodeOf(err) != connect.CodePermissionDenied || !strings.Contains(err.Error(), pendingDenied.Error()) {
		t.Fatalf("sync with failed pending write = %+v, %v", res, err)
	}
	if got := srv.Calls(execProc) - execs; got != 2 {
		t.Fatalf("exec count = %d, want lock and cleanup only", got)
	}
	checkOriginal()
	checkPendingUpdates(t, ws)

	manifestDenied := errors.New("manifest write denied")
	srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
		env := req.GetEnv()
		if env[guestEnvWorkspace] == ws && env[guestEnvLock] == "" {
			srv.Fail(writeProc, connect.NewError(connect.CodePermissionDenied, manifestDenied))
		}
	}
	if res, err := c.Sync(t.Context(), params); res != nil || connect.CodeOf(err) != connect.CodePermissionDenied || !strings.Contains(err.Error(), manifestDenied.Error()) {
		t.Fatalf("sync with failed manifest write = %+v, %v", res, err)
	}
	srv.BeforeExec = nil
	if got, err := os.Readlink(filepath.Join(ws, link)); err != nil || got != b {
		t.Fatalf("guest link after failed publication = %q, %v, want %q", got, err, b)
	}
	if got := guestManifest(t, ds); !maps.Equal(got.Files, before.Files) {
		t.Fatalf("manifest after failed publication = %+v, want %+v", got, before)
	}
	if _, err := os.Stat(ws + lockSuffix); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("lock after failed publication: %v", err)
	}
	checkPendingUpdates(t, ws, link)

	if regular {
		if err := os.Remove(local); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(local, []byte("original file"), 0o644); err != nil {
			t.Fatal(err)
		}
	} else {
		setLocalLink(a)
	}
	fresh, err := New(Options{BaseURL: srv.URL, APIKey: srv.AccessToken})
	if err != nil {
		t.Fatal(err)
	}
	res, err := fresh.Sync(t.Context(), params)
	if err != nil || res == nil || res.Uploaded != 1 || len(res.Warnings) != 0 {
		t.Fatalf("sync after reverting local path = %+v, %v", res, err)
	}
	checkOriginal()
	checkPendingUpdates(t, ws)
	for name, content := range targets {
		if got := readGuest(t, ds, name); got != content {
			t.Errorf("guest target %q = %q, want %q", name, got, content)
		}
	}
	if got := readGuest(t, ds, "guest-output"); got != "build output" {
		t.Errorf("guest-only output = %q", got)
	}
	writes := srv.Calls(writeProc)
	res, err = fresh.Sync(t.Context(), params)
	if err != nil || res == nil || res.Uploaded != 0 || res.Skipped != len(targets)+1 || res.BytesSent != 0 || srv.Calls(writeProc) != writes {
		t.Fatalf("unchanged sync after repair = %+v, %v", res, err)
	}
}

func TestSyncRetriesDeletionAfterManifestWriteFailure(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	for _, tc := range []struct {
		name    string
		mode    fs.FileMode
		restore bool
		link    bool
	}{
		{name: "restore regular file", mode: 0o644, restore: true},
		{name: "restore executable file", mode: 0o755, restore: true},
		{name: "file still absent", mode: 0o644},
		{name: "restore symbolic link", restore: true, link: true},
		{name: "symbolic link still absent", link: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			ws := ds.GetWorkspacePath()
			const tracked = "tracked.txt"
			const target = "target.txt"
			dir := newRepo(t, map[string]string{tracked: "alpha", target: "link target"}, nil, "")
			localPath := filepath.Join(dir, tracked)
			guestPath := filepath.Join(ws, tracked)
			if tc.link {
				if err := os.Remove(localPath); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, localPath); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Chmod(localPath, tc.mode); err != nil {
				t.Fatal(err)
			}
			params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
			if _, err := c.Sync(t.Context(), params); err != nil {
				t.Fatal(err)
			}
			manifestPath := ws + manifestSuffix
			before, err := os.ReadFile(manifestPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(ws, "build.log"), []byte("guest output"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(localPath); err != nil {
				t.Fatal(err)
			}
			const message = "manifest write denied"
			srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
				env := req.GetEnv()
				if env[guestEnvWorkspace] == ws && env[guestEnvDeletes] != "" && env[guestEnvLock] == "" {
					srv.Fail(writeProc, connect.NewError(connect.CodePermissionDenied, errors.New(message)))
				}
			}
			if res, err := c.Sync(t.Context(), params); res != nil || connect.CodeOf(err) != connect.CodePermissionDenied || !strings.Contains(err.Error(), message) {
				t.Fatalf("sync with failed manifest write = %+v, %v", res, err)
			}
			if _, err := os.Lstat(guestPath); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("guest file after failed manifest write: %v", err)
			}
			if got, err := os.ReadFile(manifestPath); err != nil || !bytes.Equal(got, before) {
				t.Fatalf("manifest after failed write = %q, %v, want %q", got, err, before)
			}
			if _, err := os.Stat(ws + lockSuffix); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("lock after failed manifest write: %v", err)
			}
			checkPendingUpdates(t, ws, tracked)

			if tc.restore && tc.link {
				if err := os.Symlink(target, localPath); err != nil {
					t.Fatal(err)
				}
			} else if tc.restore {
				if err := os.WriteFile(localPath, []byte("alpha"), tc.mode); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(localPath, tc.mode); err != nil {
					t.Fatal(err)
				}
			}
			srv.BeforeExec = nil
			fresh, err := New(Options{BaseURL: srv.URL, APIKey: srv.AccessToken})
			if err != nil {
				t.Fatal(err)
			}
			res, err := fresh.Sync(t.Context(), params)
			if err != nil {
				t.Fatal(err)
			}
			if tc.restore && tc.link {
				if got, err := os.Readlink(guestPath); err != nil || got != target || res.Uploaded != 1 || res.Deleted != 0 {
					t.Fatalf("sync after restoring local link = %+v, guest link %q, %v, want %q", res, got, err, target)
				}
				if got := readGuest(t, ds, tracked); got != "link target" {
					t.Fatalf("guest link target contents = %q", got)
				}
			} else if tc.restore {
				if res.Uploaded != 1 || res.Deleted != 0 || readGuest(t, ds, tracked) != "alpha" {
					t.Fatalf("sync after restoring local file = %+v", res)
				}
				if info, err := os.Stat(guestPath); err != nil || info.Mode().Perm() != tc.mode {
					t.Fatalf("guest file info after retry = %v, %v, want mode %04o", info, err, tc.mode)
				}
			} else {
				if res.Uploaded != 0 || res.Deleted != 1 {
					t.Fatalf("sync with local file still absent = %+v", res)
				}
				if _, err := os.Lstat(guestPath); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("guest file after confirming deletion: %v", err)
				}
			}
			if tc.link {
				if got := readGuest(t, ds, target); got != "link target" {
					t.Fatalf("guest link target after retry = %q", got)
				}
			}
			if _, present := guestManifest(t, ds).Files[tracked]; present != tc.restore {
				t.Fatalf("manifest entry present = %t, want %t", present, tc.restore)
			}
			if got := readGuest(t, ds, "build.log"); got != "guest output" {
				t.Fatalf("guest-only file after retry = %q", got)
			}
			checkPendingUpdates(t, ws)
			writes := srv.Calls(writeProc)
			res, err = fresh.Sync(t.Context(), params)
			if err != nil || res.Uploaded != 0 || res.Deleted != 0 || res.BytesSent != 0 || srv.Calls(writeProc) != writes {
				t.Fatalf("unchanged sync after retry = %+v, %v", res, err)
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

func TestSyncRetainsPendingUpdatesAcrossManifestWriteFailures(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	ws := ds.GetWorkspacePath()
	dir := newRepo(t, map[string]string{"a.txt": "alpha", "b.txt": "alpha", "delete.txt": "old"}, nil, "")
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if _, err := c.Sync(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	before := guestManifest(t, ds)
	setLocal := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, path), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
		env := req.GetEnv()
		if env[guestEnvWorkspace] == ws && env[guestEnvLock] == "" {
			srv.Fail(writeProc, connect.NewError(connect.CodePermissionDenied, errors.New("manifest write denied")))
		}
	}
	setLocal("a.txt", "bravo")
	if _, err := c.Sync(t.Context(), params); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("first manifest write error = %v", err)
	}
	checkPendingUpdates(t, ws, "a.txt")

	setLocal("a.txt", "alpha")
	setLocal("b.txt", "bravo")
	git(t, dir, "rm", "-q", "delete.txt")
	if _, err := c.Sync(t.Context(), params); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("second manifest write error = %v", err)
	}
	checkPendingUpdates(t, ws, "a.txt", "b.txt", "delete.txt")
	if readGuest(t, ds, "a.txt") != "alpha" || readGuest(t, ds, "b.txt") != "bravo" {
		t.Fatal("second apply did not send the reverted file and the new change")
	}
	if got := guestManifest(t, ds); !maps.Equal(got.Files, before.Files) {
		t.Fatalf("manifest after second failure = %+v, want %+v", got, before)
	}

	srv.BeforeExec = nil
	setLocal("b.txt", "alpha")
	res, err := c.Sync(t.Context(), params)
	if err != nil || res.Uploaded != 2 || res.Deleted != 1 || readGuest(t, ds, "b.txt") != "alpha" {
		t.Fatalf("sync after two publication failures = %+v, %v", res, err)
	}
	delete(before.Files, "delete.txt")
	if got := guestManifest(t, ds); !maps.Equal(got.Files, before.Files) {
		t.Fatalf("manifest after recovery = %+v, want %+v", got, before)
	}
	checkPendingUpdates(t, ws)
}

func TestSyncStopsBeforeApplyOnPendingUpdateError(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	for _, tc := range []struct {
		name string
		code connect.Code
		data []byte
	}{
		{name: "read denied", code: connect.CodePermissionDenied},
		{name: "write denied", code: connect.CodePermissionDenied},
		{name: "deletion write denied", code: connect.CodePermissionDenied},
		{name: "malformed list", code: connect.CodeFailedPrecondition, data: []byte("a.txt")},
		{name: "oversized list", code: connect.CodeFailedPrecondition, data: pathList([]string{strings.Repeat("x", 512)}, false)},
		{name: "oversized union", code: connect.CodeFailedPrecondition, data: pathList([]string{strings.Repeat("x", 511)}, false)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			ws := ds.GetWorkspacePath()
			dir := newRepo(t, map[string]string{"a.txt": "alpha"}, nil, "")
			params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
			if _, err := c.Sync(t.Context(), params); err != nil {
				t.Fatal(err)
			}
			before := guestManifest(t, ds)
			deleting := tc.name == "deletion write denied"
			localPath := filepath.Join(dir, "a.txt")
			if deleting {
				if err := os.Remove(localPath); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.WriteFile(localPath, []byte("bravo"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if tc.data != nil {
				if err := os.WriteFile(ws+pendingUpdatesSuffix, tc.data, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			denied := connect.NewError(connect.CodePermissionDenied, errors.New("pending updates denied"))
			if deleting {
				// Let the deletion list write succeed, then reject the pending list write.
				srv.Fail(writeProc, nil, denied)
			}
			uploading := false
			params.Progress = func(p TransferProgress) {
				if p.Phase != TransferUploading {
					return
				}
				uploading = true
				if tc.name == "write denied" {
					// The archive fits in one chunk. The pending update list is the next write.
					srv.Fail(writeProc, denied)
				}
			}
			srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
				env := req.GetEnv()
				if env[guestEnvWorkspace] == ws && env[guestEnvLock] == "" {
					t.Error("sync ran apply with unconfirmed pending updates")
				}
				if tc.name == "read denied" && env[guestEnvForce] != "" {
					// The pending update read follows the manifest read under the lock.
					srv.Fail(sandrunv1connect.DevSessionServiceReadDevSessionFileProcedure, nil, denied)
				}
			}
			res, err := c.sync(t.Context(), params, 512)
			if res != nil || connect.CodeOf(err) != tc.code || !strings.Contains(err.Error(), "pending update") {
				t.Fatalf("sync with pending update error = %+v, %v", res, err)
			}
			if tc.name == "oversized union" {
				// The exact-size list (511 bytes plus the terminator) fits the 512-byte
				// limit, so the read accepts it and sync reaches the archive upload.
				// Only the union with the changed path is rejected, at write time.
				if !uploading {
					t.Error("sync rejected the exact-size pending list before the upload")
				}
				if !strings.Contains(err.Error(), "sync pending updates exceed the size limit of 512 bytes") {
					t.Errorf("oversized union returned: %v", err)
				}
			}
			if tc.name == "oversized list" && !strings.Contains(err.Error(), "sync pending updates exceed the size limit of 512 bytes") {
				t.Errorf("oversized guest pending list returned: %v", err)
			}
			if got := readGuest(t, ds, "a.txt"); got != "alpha" {
				t.Fatalf("guest file changed after pending update error: %q", got)
			}
			if got := guestManifest(t, ds); !maps.Equal(got.Files, before.Files) {
				t.Fatalf("manifest changed after pending update error: %+v", got)
			}
			if _, err := os.Stat(ws + lockSuffix); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("lock after pending update error: %v", err)
			}
			if tc.data != nil {
				got, err := os.ReadFile(ws + pendingUpdatesSuffix)
				if err != nil || !bytes.Equal(got, tc.data) {
					t.Fatalf("invalid pending file changed: %q, %v", got, err)
				}
				if err := os.Remove(ws + pendingUpdatesSuffix); err != nil {
					t.Fatal(err)
				}
			}
			srv.BeforeExec = nil
			params.Progress = nil
			res, err = c.Sync(t.Context(), params)
			if err != nil {
				t.Fatal(err)
			}
			if deleting {
				if res.Uploaded != 0 || res.Deleted != 1 {
					t.Fatalf("deletion after pending update error = %+v", res)
				}
				if _, err := os.Lstat(filepath.Join(ws, "a.txt")); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("guest file after deletion: %v", err)
				}
			} else if res.Uploaded != 1 || readGuest(t, ds, "a.txt") != "bravo" {
				t.Fatalf("sync after pending update error = %+v, %v", res, err)
			}
			checkPendingUpdates(t, ws)
			writes := srv.Calls(writeProc)
			res, err = c.Sync(t.Context(), params)
			if err != nil || res.Uploaded != 0 || srv.Calls(writeProc) != writes {
				t.Fatalf("unchanged sync after repair = %+v, %v", res, err)
			}
		})
	}
}

// pendingWriteRecorder counts the attempts to write the pending update list,
// which a later removal of the list would hide from a check of the final state.
type pendingWriteRecorder struct {
	sandrunv1connect.DevSessionServiceClient
	attempts int
}

func (r *pendingWriteRecorder) WriteDevSessionFile(ctx context.Context, req *connect.Request[sandrunv1.WriteDevSessionFileRequest]) (*connect.Response[sandrunv1.WriteDevSessionFileResponse], error) {
	if strings.HasSuffix(req.Msg.GetPath(), pendingUpdatesSuffix) {
		r.attempts++
	}
	return r.DevSessionServiceClient.WriteDevSessionFile(ctx, req)
}

func TestSyncAcceptsExactSizePendingListWithoutGrowth(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	ws := ds.GetWorkspacePath()
	dir := newRepo(t, map[string]string{"a.txt": "alpha"}, nil, "")
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if _, err := c.Sync(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("bravo"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The list holds exactly 512 bytes and already names the changed path, so
	// the union does not grow and sync must not rewrite or reject it.
	// Split the second path into segments below the 255-byte file name limit.
	other := strings.Join([]string{strings.Repeat("x", 100), strings.Repeat("y", 100), strings.Repeat("z", 100), strings.Repeat("w", 100), strings.Repeat("v", 101)}, "/")
	list := pathList([]string{"a.txt", other}, false)
	if len(list) != 512 {
		t.Fatalf("pending list size = %d, want 512", len(list))
	}
	if err := os.WriteFile(ws+pendingUpdatesSuffix, list, 0o644); err != nil {
		t.Fatal(err)
	}
	recorder := &pendingWriteRecorder{DevSessionServiceClient: c.devSessions}
	c.devSessions = recorder
	res, err := c.sync(t.Context(), params, 512)
	if err != nil || res.Uploaded != 1 || readGuest(t, ds, "a.txt") != "bravo" {
		t.Fatalf("sync with exact-size pending list = %+v, %v", res, err)
	}
	if recorder.attempts != 0 {
		t.Fatalf("pending list write attempts = %d, want 0", recorder.attempts)
	}
	checkPendingUpdates(t, ws)
}

func TestSyncWarnsWhenPendingUpdatesCannotBeRemoved(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	ws := ds.GetWorkspacePath()
	dir := newRepo(t, map[string]string{"a.txt": "alpha"}, nil, "")
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if _, err := c.Sync(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("bravo"), 0o644); err != nil {
		t.Fatal(err)
	}
	pending := ws + pendingUpdatesSuffix
	srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
		if req.GetEnv()[guestEnvPendingUpdates] == pending {
			if err := os.Rename(pending, pending+".saved"); err != nil {
				t.Error(err)
				return
			}
			// rm -f fails on a directory even when the test runs as root.
			if err := os.Mkdir(pending, 0o755); err != nil {
				t.Error(err)
			}
		}
	}
	res, err := c.Sync(t.Context(), params)
	const warning = "the guest could not remove the pending sync updates; the next sync may upload those files again"
	if err != nil || res.Uploaded != 1 || !slices.Equal(res.Warnings, []string{warning}) || readGuest(t, ds, "a.txt") != "bravo" {
		t.Fatalf("sync with pending update cleanup failure = %+v, %v", res, err)
	}
	if _, err := os.Stat(ws + lockSuffix); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("lock after pending update cleanup failure: %v", err)
	}
	sum := sha256.Sum256([]byte("bravo"))
	if got := guestManifest(t, ds).Files["a.txt"].SHA256; got != hex.EncodeToString(sum[:]) {
		t.Fatalf("manifest after pending update cleanup failure contains digest %q", got)
	}
	if err := os.Remove(pending); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(pending+".saved", pending); err != nil {
		t.Fatal(err)
	}
	srv.BeforeExec = nil
	res, err = c.Sync(t.Context(), params)
	if err != nil || res.Uploaded != 1 || len(res.Warnings) != 0 {
		t.Fatalf("sync after pending update cleanup failure = %+v, %v", res, err)
	}
	checkPendingUpdates(t, ws)
}

func TestSyncApplyDirectoryMode(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	needPOSIX(t)
	tarBin, err := exec.LookPath("tar")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LC_ALL", "C")
	t.Setenv("TAR_OPTIONS", "")
	t.Setenv("SANDRUN_TEST_REAL_TAR", tarBin)

	for _, tc := range []struct {
		name            string
		versionResponse string
	}{
		{name: "GNU tar"},
		{name: "BSD version", versionResponse: "printf '%s\\n' 'bsdtar 3.7.2'; exit 0"},
		{name: "failed version probe", versionResponse: "printf '%s\\n' 'tar (GNU tar) 1.35'; exit 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := "#!/bin/sh\numask 022\n"
			if tc.versionResponse == "" {
				if version, err := exec.Command(tarBin, "--version").Output(); err != nil || !bytes.HasPrefix(version, []byte("tar (GNU tar) ")) {
					t.Skipf("requires GNU tar: %q (%v)", version, err)
				}
			} else {
				script += `if [ "$1" = --version ]; then
  ` + tc.versionResponse + `
fi
if [ "$#" -ne 5 ] || [ "$1 $2 $3 $4" != "-x -m -o -f" ]; then
  printf 'unexpected extraction arguments: %s\n' "$*" >&2
  exit 1
fi
`
			}
			script += "exec \"$SANDRUN_TEST_REAL_TAR\" \"$@\"\n"
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "tar"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			ws := ds.GetWorkspacePath()
			const tracked = "private/tracked.txt"
			const tool = "new/nested/tool"
			dir := newRepo(t, map[string]string{tracked: "old"}, nil, "")
			params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
			if _, err := c.Sync(t.Context(), params); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(filepath.Join(ws, "private"), 0o700); err != nil {
				t.Fatal(err)
			}
			const changed = "changed\x00\r\n"
			if err := os.WriteFile(filepath.Join(dir, tracked), []byte(changed), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, tool)), 0o755); err != nil {
				t.Fatal(err)
			}
			const executable = "#!/bin/sh\nprintf 'synced'\n"
			toolPath := filepath.Join(dir, tool)
			if err := os.WriteFile(toolPath, []byte(executable), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(toolPath, 0o755); err != nil {
				t.Fatal(err)
			}
			if res, err := c.Sync(t.Context(), params); err != nil || res.Uploaded != 2 {
				t.Fatalf("incremental sync = %+v, %v, want two uploaded files", res, err)
			}
			if got := readGuest(t, ds, tracked); got != changed {
				t.Errorf("updated file = %q, want %q", got, changed)
			}
			if got := readGuest(t, ds, tool); got != executable {
				t.Errorf("new executable = %q, want %q", got, executable)
			}
			modes := map[string]fs.FileMode{"new": 0o755, "new/nested": 0o755, tool: 0o755}
			if tc.versionResponse == "" {
				modes["private"] = 0o700
			}
			for path, want := range modes {
				info, err := os.Stat(filepath.Join(ws, path))
				if err != nil {
					t.Fatal(err)
				}
				if got := info.Mode().Perm(); got != want {
					t.Errorf("%s mode = %04o, want %04o", path, got, want)
				}
			}
		})
	}
}

func TestSyncRetryFileToDirectory(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	// Exercise a nested archive parent with a leading dash and a newline.
	testSyncRetryFileToDirectory(t, sandrunv1.GuestOs_GUEST_OS_LINUX, "-a with space\n", "-a with space\n", func(t *testing.T, link, target string) {
		t.Helper()
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}, nil)
}

func TestSyncRetryFileToDirectoryCaseOnly(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	testSyncRetryFileToDirectory(t, sandrunv1.GuestOs_GUEST_OS_MACOS, "Assets", "assets", func(t *testing.T, link, target string) {
		t.Helper()
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}, nil)
}

func TestSyncRetryFileToDirectoryNormalization(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	testSyncRetryFileToDirectory(t, sandrunv1.GuestOs_GUEST_OS_MACOS, "caf\u00e9", "cafe\u0301", func(t *testing.T, link, target string) {
		t.Helper()
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}, nil)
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

// TestSyncReplacesDirectoryWithFile checks that a synced directory that
// became a file locally is replaced in the guest: the deletions leave empty
// directories, which the apply command removes before the extraction, but
// it keeps a directory that holds files that the guest created.
func TestSyncReplacesDirectoryWithFile(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ctx := context.Background()
	for _, guestFile := range []bool{false, true} {
		ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
		dir := newRepo(t, map[string]string{"a/b/old": "old", "a/c": "c", "keep.txt": "k"}, nil, "")
		if _, err := c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}); err != nil {
			t.Fatal(err)
		}
		if guestFile {
			if err := os.WriteFile(filepath.Join(ds.GetWorkspacePath(), "a/b/guest.txt"), []byte("guest"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		git(t, dir, "rm", "-q", "-r", "a")
		if err := os.WriteFile(filepath.Join(dir, "a"), []byte("now a file"), 0o644); err != nil {
			t.Fatal(err)
		}
		git(t, dir, "add", "a")
		res, err := c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
		if guestFile {
			if err == nil {
				t.Fatal("the sync removed a directory that holds a guest file")
			}
			if readGuest(t, ds, "a/b/guest.txt") != "guest" {
				t.Fatal("the guest file is gone")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if res.Uploaded != 1 || res.Deleted != 2 || readGuest(t, ds, "a") != "now a file" {
			t.Fatalf("sync = %+v", res)
		}
		if matches := artifactsBeside(t, ds.GetWorkspacePath(), ".sandrun-sync-"); len(matches) != 0 {
			t.Fatalf("temporary files left: %v", matches)
		}
	}
}

func TestSyncUnstagedDirectoryToFile(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ctx := context.Background()
	for _, scenario := range []struct {
		name      string
		guestFile bool
	}{
		{name: "empty after deletion"},
		{name: "guest file blocks replacement", guestFile: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			dir := newRepo(t, map[string]string{"a/b/old": "old", "a/c": "c", "keep.txt": "k"}, nil, "")
			params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
			if _, err := c.Sync(ctx, params); err != nil {
				t.Fatal(err)
			}
			before := guestManifest(t, ds)
			if scenario.guestFile {
				if err := os.WriteFile(filepath.Join(ds.GetWorkspacePath(), "a/b/guest.txt"), []byte("guest"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			replacement := filepath.Join(dir, "a")
			if err := os.RemoveAll(replacement); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(replacement, []byte("now a file"), 0o644); err != nil {
				t.Fatal(err)
			}
			listed := strings.Split(strings.TrimSpace(git(t, dir, "ls-files", "--cached", "--others", "--exclude-standard")), "\n")
			for _, p := range []string{"a", "a/b/old", "a/c"} {
				if !slices.Contains(listed, p) {
					t.Fatalf("git omitted %q from %v", p, listed)
				}
			}

			res, err := c.Sync(ctx, params)
			git(t, dir, "diff", "--cached", "--quiet")
			after := guestManifest(t, ds)
			if scenario.guestFile {
				if connect.CodeOf(err) != connect.CodeInternal || !strings.Contains(err.Error(), "guest apply command") {
					t.Fatalf("sync = %+v, %v, want guest apply error", res, err)
				}
				if got := readGuest(t, ds, "a/b/guest.txt"); got != "guest" {
					t.Fatalf("guest file content = %q", got)
				}
				if after.Version != before.Version || after.PathsValidated != before.PathsValidated || !maps.Equal(after.Files, before.Files) {
					t.Fatalf("manifest after failed replacement = %+v, want %+v", after, before)
				}
				return
			}
			if err != nil || res.Uploaded != 1 || res.Deleted != 2 {
				t.Fatalf("sync = %+v, %v", res, err)
			}
			if readGuest(t, ds, "a") != "now a file" || readGuest(t, ds, "keep.txt") != "k" {
				t.Fatal("guest has unexpected file contents")
			}
			if len(after.Files) != 2 || after.Files["a"].Mode != modeFile || after.Files["keep.txt"] != before.Files["keep.txt"] {
				t.Fatalf("manifest after replacement = %+v", after)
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

// TestSyncPlansAgainUnderTheLock starts with a matching manifest. Another
// sync replaces a.txt and the manifest before this sync takes the lock.
func TestSyncPlansAgainUnderTheLock(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	ws := ds.GetWorkspacePath()
	dir := newRepo(t, map[string]string{"a.txt": "v1"}, nil, "")
	ctx := context.Background()
	if _, err := c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}); err != nil {
		t.Fatal(err)
	}
	want := guestManifest(t, ds)
	// Build the other sync's manifest here: the callback below runs on the fake
	// server's request goroutine, where t.Fatal must not be called.
	replaced := manifest{Version: want.Version, PathsValidated: want.PathsValidated, Files: maps.Clone(want.Files)}
	sum := sha256.Sum256([]byte("v2"))
	replaced.Files["a.txt"] = manifestEntry{Size: 2, SHA256: hex.EncodeToString(sum[:]), Mode: modeFile}
	replacedBody, err := json.Marshal(replaced)
	if err != nil {
		t.Fatal(err)
	}
	var (
		mu       sync.Mutex
		other    bool
		writeErr error
	)
	srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
		mu.Lock()
		defer mu.Unlock()
		if other || req.GetEnv()[guestEnvLock] == "" || req.GetEnv()[guestEnvForce] == "" {
			return
		}
		// The other sync ends just before this sync takes the lock.
		other = true
		writeErr = errors.Join(
			os.WriteFile(filepath.Join(ws, "a.txt"), []byte("v2"), 0o644),
			os.WriteFile(ws+manifestSuffix, replacedBody, 0o644),
		)
	}
	res, err := c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
	mu.Lock()
	tookLock, failure := other, writeErr
	mu.Unlock()
	// Report the fixture's own failure first: it explains any sync error below.
	if failure != nil {
		t.Fatalf("replacing the guest files before the lock failed: %v (sync error: %v)", failure, err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if !tookLock {
		t.Fatal("the sync took no lock")
	}
	if res.Uploaded != 1 || readGuest(t, ds, "a.txt") != "v1" {
		t.Fatalf("sync = %+v, a.txt = %q", res, readGuest(t, ds, "a.txt"))
	}
	if m := guestManifest(t, ds); !maps.Equal(m.Files, want.Files) {
		t.Fatalf("manifest = %+v, want %+v", m, want)
	}
	if _, err := os.Stat(ws + lockSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the sync kept its lock")
	}
}

func TestSyncUnchangedTakesLock(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	const warning = "the guest could not release the sync lock; the next sync may need force"
	for _, tc := range []struct {
		name        string
		existing    bool
		force       bool
		failCleanup bool
	}{
		{name: "held lock", existing: true},
		{name: "force stale lock", existing: true, force: true},
		{name: "cleanup failure", failCleanup: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			dir := newRepo(t, map[string]string{"a.txt": "v1"}, nil, "")
			params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
			if _, err := c.Sync(ctx, params); err != nil {
				t.Fatal(err)
			}
			ws := ds.GetWorkspacePath()
			lock := ws + lockSuffix
			marker := filepath.Join(lock, "existing")
			if tc.existing {
				if err := os.Mkdir(lock, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(marker, nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			readsBefore := len(srv.ReadRequests())
			execsBefore := srv.Calls(execProc)
			writesBefore := srv.Calls(writeProc)
			srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
				env := req.GetEnv()
				switch {
				case env[guestEnvLock] == lock && env[guestEnvForce] != "":
					if n := len(srv.ReadRequests()) - readsBefore; n != 1 {
						t.Errorf("manifest reads before lock = %d, want 1", n)
					}
					if (env[guestEnvForce] == "1") != tc.force {
						t.Errorf("force lock value = %q, force = %t", env[guestEnvForce], tc.force)
					}
					if tc.failCleanup {
						srv.Fail(execProc, connect.NewError(connect.CodePermissionDenied, errors.New("cleanup denied")))
					}
				case env[guestEnvLock] == lock && env[guestEnvWorkspace] == "":
					if reads := srv.ReadRequests()[readsBefore:]; len(reads) != 4 || reads[1].GetPath() != ws+manifestSuffix || reads[2].GetPath() != ws+pendingUpdatesSuffix || reads[3].GetPath() != ws+createdFilesSuffix {
						t.Errorf("expected a second manifest read, a pending update read and a created-file record read before cleanup, got %v", reads)
					}
					if _, err := os.Stat(lock); err != nil {
						t.Errorf("lock before cleanup: %v", err)
					}
					if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
						t.Errorf("stale lock marker before cleanup: %v", err)
					}
				default:
					t.Error("unchanged sync ran an unexpected guest command")
				}
			}
			var phases []TransferPhase
			params.Force = tc.force
			params.Progress = func(p TransferProgress) { phases = append(phases, p.Phase) }
			res, err := c.Sync(ctx, params)
			if srv.Calls(writeProc) != writesBefore {
				t.Fatal("unchanged sync wrote to the guest")
			}
			if tc.existing && !tc.force {
				if res != nil || !errors.Is(err, ErrSyncLocked) || connect.CodeOf(err) != connect.CodeFailedPrecondition {
					t.Fatalf("locked sync = %+v, %v", res, err)
				}
				if _, err := os.Stat(marker); err != nil {
					t.Fatalf("existing lock marker: %v", err)
				}
				return
			}
			if err != nil || res.Uploaded != 0 || res.Deleted != 0 || res.Skipped != 1 || res.BytesSent != 0 {
				t.Fatalf("unchanged sync = %+v, %v", res, err)
			}
			if n := srv.Calls(execProc) - execsBefore; n != 2 {
				t.Fatalf("guest commands = %d, want lock and cleanup", n)
			}
			if !slices.Equal(phases, []TransferPhase{TransferPreparing, TransferDone}) {
				t.Fatalf("unchanged sync phases = %v", phases)
			}
			_, statErr := os.Stat(lock)
			if tc.failCleanup {
				if !slices.Equal(res.Warnings, []string{warning}) || statErr != nil {
					t.Fatalf("cleanup failure warnings = %v, lock stat = %v", res.Warnings, statErr)
				}
			} else if len(res.Warnings) != 0 || !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("cleanup warnings = %v, lock stat = %v", res.Warnings, statErr)
			}
		})
	}
}

func TestSyncCleanupAfterCallerCancellation(t *testing.T) {
	t.Parallel()
	guestOS := sandrunv1.GuestOs_GUEST_OS_LINUX
	if runtime.GOOS == "windows" {
		guestOS = sandrunv1.GuestOs_GUEST_OS_WINDOWS
	}
	for _, tc := range []struct {
		name        string
		changed     bool
		failCleanup bool
		warnings    []string
	}{
		{name: "unchanged"},
		{name: "changed", changed: true},
		{name: "unchanged cleanup fails", failCleanup: true, warnings: []string{
			"the guest could not release the sync lock; the next sync may need force",
		}},
		{name: "changed cleanup fails", changed: true, failCleanup: true, warnings: []string{
			"the guest could not remove the sync archive or release the sync lock; the next sync may need force",
			"the guest could not remove the pending sync updates; the next sync may upload those files again",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, guestOS)
			params := SyncParams{
				OrganizationID: org, DevSessionID: ds.GetDevSessionId(),
				LocalDir: newRepo(t, map[string]string{"a.txt": "old"}, nil, ""),
			}
			if _, err := c.Sync(t.Context(), params); err != nil {
				t.Fatal(err)
			}
			contents, uploaded, skipped := "old", 0, 1
			if tc.changed {
				contents, uploaded, skipped = "new contents", 1, 0
				if err := os.WriteFile(filepath.Join(params.LocalDir, "a.txt"), []byte(contents), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			type contextKey struct{}
			value := new(int)
			parent, cancel := context.WithTimeout(context.WithValue(t.Context(), contextKey{}, value), 10*time.Second)
			defer cancel()
			syncCtx := &cancelAfterTransferCheck{Context: parent, cancel: cancel}
			workspace := ds.GetWorkspacePath()
			var progress []TransferProgress
			var cleanupCalls int
			params.Progress = func(p TransferProgress) { progress = append(progress, p) }
			fault := &syncCleanupCancellation{
				caller: syncCtx, changed: tc.changed, manifestPath: workspace + manifestSuffix,
				onCleanup: func(ctx context.Context, req *sandrunv1.ExecDevSessionRequest) {
					cleanupCalls++
					deadline, ok := ctx.Deadline()
					callerDeadline, _ := parent.Deadline()
					if parent.Err() != context.Canceled || ctx.Err() != nil || ctx.Value(contextKey{}) != value ||
						!ok || !deadline.After(callerDeadline) || time.Until(deadline) > 30*time.Second {
						t.Errorf("cleanup context: caller error = %v, error = %v, deadline = %v, value = %v",
							parent.Err(), ctx.Err(), deadline, ctx.Value(contextKey{}))
					}
					if len(progress) == 0 || progress[len(progress)-1].Phase == TransferDone {
						t.Errorf("progress before cleanup = %v", progress)
					}
					paths := []string{workspace + lockSuffix}
					if tc.changed {
						paths = append(paths, workspace+pendingUpdatesSuffix, req.GetEnv()[guestEnvArchive])
					}
					for _, path := range paths {
						if _, err := os.Stat(path); err != nil {
							t.Errorf("expected %q before cleanup: %v", path, err)
						}
					}
					if tc.failCleanup {
						srv.Fail(execProc, connect.NewError(connect.CodePermissionDenied, errors.New("cleanup denied")))
					}
				},
			}
			c.devSessions = sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, srv.URL,
				connect.WithInterceptors(&authInterceptor{client: c}, fault))
			res, err := c.Sync(syncCtx, params)
			if err != nil || res == nil || res.Uploaded != uploaded || res.Skipped != skipped || res.Deleted != 0 ||
				(res.BytesSent > 0) != tc.changed || !slices.Equal(res.Warnings, tc.warnings) {
				t.Fatalf("sync = %+v, %v", res, err)
			}
			if cleanupCalls != 1 {
				t.Fatalf("cleanup calls = %d, want 1", cleanupCalls)
			}
			done := TransferProgress{Phase: TransferDone, BytesDone: res.BytesSent, BytesTotal: res.BytesSent}
			if len(progress) == 0 || progress[len(progress)-1] != done {
				t.Errorf("progress = %v, want final event %+v", progress, done)
			}
			if got := readGuest(t, ds, "a.txt"); got != contents {
				t.Errorf("guest a.txt = %q, want %q", got, contents)
			}
			if got := guestManifest(t, ds).Files["a.txt"].Size; got != int64(len(contents)) {
				t.Errorf("manifest a.txt size = %d, want %d", got, len(contents))
			}
			if tc.failCleanup {
				return
			}
			for _, path := range []string{workspace + lockSuffix, workspace + pendingUpdatesSuffix} {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("stat after cleanup of %q = %v, want not exist", path, err)
				}
			}
			if paths := artifactsBeside(t, workspace, ".sandrun-sync-"); len(paths) != 0 {
				t.Errorf("temporary sync files after cleanup = %v", paths)
			}
			c.devSessions = sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, srv.URL,
				connect.WithInterceptors(&authInterceptor{client: c}))
			retry, err := c.Sync(t.Context(), params)
			if err != nil || retry == nil || retry.Skipped != 1 || len(retry.Warnings) != 0 {
				t.Fatalf("unforced sync after cleanup = %+v, %v", retry, err)
			}
		})
	}
}

type cancelAfterTransferCheck struct {
	context.Context
	cancel context.CancelFunc
	armed  atomic.Bool
}

func (c *cancelAfterTransferCheck) Deadline() (time.Time, bool) {
	deadline, ok := c.Context.Deadline()
	// The transfer checks the caller's deadline just after checking Err.
	// Cancel here so the caller ends after the completed RPC's error check.
	if c.armed.Swap(false) {
		c.cancel()
	}
	return deadline, ok
}

type syncCleanupCancellation struct {
	caller       *cancelAfterTransferCheck
	changed      bool
	manifestPath string
	notFound     atomic.Int32
	onCleanup    func(context.Context, *sandrunv1.ExecDevSessionRequest)
}

func (f *syncCleanupCancellation) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		res, err := next(ctx, req)
		if write, ok := req.Any().(*sandrunv1.WriteDevSessionFileRequest); ok &&
			err == nil && write.GetPath() == f.manifestPath && write.GetFinal() && f.changed {
			f.caller.armed.Store(true)
		}
		return res, err
	}
}

func (*syncCleanupCancellation) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

func (f *syncCleanupCancellation) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, spec connect.Spec) connect.StreamingClientConn {
		return &syncCleanupCancellationConn{StreamingClientConn: next(ctx, spec), ctx: ctx, fault: f}
	}
}

type syncCleanupCancellationConn struct {
	connect.StreamingClientConn
	ctx   context.Context
	fault *syncCleanupCancellation
}

func (c *syncCleanupCancellationConn) Send(msg any) error {
	if req, ok := msg.(*sandrunv1.ExecDevSessionRequest); ok {
		env := req.GetEnv()
		if env[guestEnvLock] != "" && env[guestEnvForce] == "" {
			c.fault.onCleanup(c.ctx, req)
		}
	}
	return c.StreamingClientConn.Send(msg)
}

func (c *syncCleanupCancellationConn) Receive(msg any) error {
	err := c.StreamingClientConn.Receive(msg)
	if _, ok := msg.(*sandrunv1.ReadDevSessionFileResponse); ok && !c.fault.changed && connect.CodeOf(err) == connect.CodeNotFound {
		// The unchanged sync's last read finds no created-file record. The
		// read before it finds no pending updates.
		if c.fault.notFound.Add(1) == 2 {
			c.fault.caller.armed.Store(true)
		}
	}
	return err
}

func TestPOSIXSyncCleanup(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	for _, scenario := range []struct {
		name        string
		archiveDir  bool
		lockDotPath bool
	}{
		{name: "archive removal fails", archiveDir: true},
		{name: "missing and empty paths"},
		{name: "lock removal fails", lockDotPath: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			dir := t.TempDir()
			archive := filepath.Join(dir, "archive.tar")
			lock := filepath.Join(dir, "lock")
			if err := os.Mkdir(lock, 0o755); err != nil {
				t.Fatal(err)
			}
			if scenario.archiveDir {
				if err := os.Mkdir(archive, 0o755); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(archive, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			lockArg := lock
			if scenario.lockDotPath {
				lockArg += "/."
			}
			args, err := guestCommand(sandrunv1.GuestOs_GUEST_OS_LINUX, opCleanup)
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(args[0], args[1:]...)
			cmd.Env = []string{
				"PATH=" + os.Getenv("PATH"),
				guestEnvArchive + "=" + archive,
				guestEnvLock + "=" + lockArg,
			}
			for _, key := range []string{guestEnvDeletes, guestEnvReplaceFiles, guestEnvAliasReplace, guestEnvPrunes, guestEnvAliasPrunes} {
				path := filepath.Join(dir, key)
				if scenario.archiveDir {
					if err := os.WriteFile(path, nil, 0o644); err != nil {
						t.Fatal(err)
					}
					cmd.Env = append(cmd.Env, key+"="+path)
				} else if key == guestEnvDeletes {
					cmd.Env = append(cmd.Env, key+"="+path)
				} else if key == guestEnvReplaceFiles {
					cmd.Env = append(cmd.Env, key+"=")
				}
			}
			out, err := cmd.CombinedOutput()
			var exitErr *exec.ExitError
			if scenario.archiveDir || scenario.lockDotPath {
				if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
					t.Errorf("cleanup should exit 1, got %v: %s", err, out)
				}
			} else if err != nil {
				t.Errorf("cleanup should succeed, got %v: %s", err, out)
			}
			var leftovers []string
			if scenario.archiveDir {
				leftovers = append(leftovers, filepath.Base(archive))
			}
			if scenario.lockDotPath {
				leftovers = append(leftovers, filepath.Base(lock))
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, entry := range entries {
				names = append(names, entry.Name())
			}
			if !slices.Equal(names, leftovers) {
				t.Errorf("remaining paths = %v, want %v", names, leftovers)
			}
		})
	}
}

func TestSyncCleanupWarnings(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	for _, scenario := range []string{"committed sync", "manifest write fails"} {
		t.Run(scenario, func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			dir := newRepo(t, map[string]string{"a.txt": "a"}, nil, "")
			var logs bytes.Buffer
			c.logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
				env := req.GetEnv()
				if env[guestEnvWorkspace] != "" && env[guestEnvLock] == "" && scenario == "manifest write fails" {
					srv.Fail(writeProc, connect.NewError(connect.CodePermissionDenied, errors.New("manifest write denied")))
				}
				if archive := env[guestEnvArchive]; archive != "" && env[guestEnvLock] != "" && env[guestEnvForce] == "" && env[guestEnvWorkspace] == "" {
					// rm -f fails on a directory even when the test runs as root.
					if err := os.Remove(archive); err != nil {
						t.Error(err)
						return
					}
					if err := os.Mkdir(archive, 0o755); err != nil {
						t.Error(err)
					}
				}
			}
			res, err := c.Sync(context.Background(), SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
			ws := ds.GetWorkspacePath()
			if scenario == "manifest write fails" {
				var connectErr *connect.Error
				if res != nil || !errors.As(err, &connectErr) || connectErr.Code() != connect.CodePermissionDenied || connectErr.Message() != "manifest write denied" {
					t.Fatalf("sync = %+v, %v, want manifest write error", res, err)
				}
				if _, err := os.Stat(ws + manifestSuffix); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("manifest after failed write: %v", err)
				}
				assertCleanupExitLog(t, logs.String(), "sandrun sync clean-up failed")
			} else {
				if err != nil || res == nil || res.Uploaded != 1 {
					t.Fatalf("sync = %+v, %v", res, err)
				}
				const warning = "the guest could not remove the sync archive or release the sync lock; the next sync may need force"
				if !slices.Contains(res.Warnings, warning) {
					t.Errorf("cleanup warning missing from %v", res.Warnings)
				}
				if m := guestManifest(t, ds); m.Version != manifestVersion || len(m.Files) != 1 || m.Files["a.txt"].Size != 1 {
					t.Errorf("committed manifest = %+v", m)
				}
			}
			if got := readGuest(t, ds, "a.txt"); got != "a" {
				t.Errorf("applied file = %q", got)
			}
			if _, err := os.Stat(ws + lockSuffix); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("sync lock should be removed, got %v", err)
			}
		})
	}
}

func TestSyncLockAndRestartAfterStoppedSync(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	dir := newRepo(t, map[string]string{"a.txt": "a", "b.txt": "b"}, nil, "")
	ctx := context.Background()

	// A lock that a stopped sync left.
	lock := ds.GetWorkspacePath() + lockSuffix
	if err := os.Mkdir(lock, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
	if !errors.Is(err, ErrSyncLocked) || connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("locked sync = %v", err)
	}
	if _, err := os.Stat(lock); err != nil {
		t.Fatal("a locked sync removed the other sync's lock")
	}
	if srv.Calls(writeProc) != 0 {
		t.Fatal("a locked sync uploaded")
	}

	// A sync that stops during the upload leaves the old (missing)
	// manifest and releases its lock; the next sync sends everything.
	srv.Fail(writeProc, connect.NewError(connect.CodePermissionDenied, errors.New("stopped")))
	_, err = c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir, Force: true})
	if connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("stopped sync = %v", err)
	}
	if _, err := os.Stat(ds.GetWorkspacePath() + manifestSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a stopped sync wrote the manifest")
	}
	if _, err := os.Stat(lock); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a failed sync kept its lock")
	}
	res, err := c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
	if err != nil || res.Uploaded != 2 {
		t.Fatalf("restart = %+v %v", res, err)
	}

	// An unreadable manifest counts as empty.
	if err := os.WriteFile(ds.GetWorkspacePath()+manifestSuffix, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err = c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
	if err != nil || res.Uploaded != 2 {
		t.Fatalf("sync after a broken manifest = %+v %v", res, err)
	}

	// A session that is not running fails before any guest command.
	srv.SetSessionState(ds.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_STARTING)
	if _, err := c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("sync of a starting session = %v", err)
	}
}

func TestSyncLockAcquisitionStreamLoss(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	needPOSIX(t)
	unrelated := filepath.Join(t.TempDir(), "unrelated")
	if err := os.WriteFile(unrelated, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(guestEnvAliasReplace, unrelated)
	t.Setenv(guestEnvPendingUpdates, unrelated)
	for _, tc := range []struct {
		name     string
		exitCode int64
		unknown  bool
	}{
		{name: "existing workspace", exitCode: 0},
		{name: "missing workspace", exitCode: exitWorkspaceMissing},
		{name: "contention", exitCode: exitLocked},
		{name: "unavailable replay", exitCode: 0, unknown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
			defer stop()
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			ws := ds.GetWorkspacePath()
			lock := ws + lockSuffix
			manifestPath := ws + manifestSuffix
			params := SyncParams{
				OrganizationID: org, DevSessionID: ds.GetDevSessionId(),
				LocalDir: newRepo(t, map[string]string{"a.txt": "previous"}, nil, ""),
			}
			if _, err := c.Sync(ctx, params); err != nil {
				t.Fatal(err)
			}
			previous, err := os.ReadFile(manifestPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(params.LocalDir, "a.txt"), []byte("pending"), 0o644); err != nil {
				t.Fatal(err)
			}
			missing := tc.exitCode == exitWorkspaceMissing
			if missing {
				if err := os.RemoveAll(ws); err != nil {
					t.Fatal(err)
				}
			}
			if tc.exitCode == exitLocked {
				if err := os.Mkdir(lock, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(lock, "owner"), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}

			attachProc := sandrunv1connect.DevSessionServiceAttachDevSessionExecProcedure
			if tc.unknown {
				srv.Fail(attachProc, connect.NewError(connect.CodeNotFound, errors.New("exec unknown")))
			}
			syncCtx, cancelSync := context.WithCancel(ctx)
			defer cancelSync()
			fault := &syncLockStreamFault{ctx: syncCtx, cancel: cancelSync}
			c.devSessions = sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, srv.URL,
				connect.WithInterceptors(&authInterceptor{client: c}, fault))

			commands, writes, attaches := len(srv.ExecRequests()), srv.Calls(writeProc), srv.Calls(attachProc)
			res, err := c.Sync(syncCtx, params)
			var streamErr *ExecStreamError
			if res != nil || !errors.As(err, &streamErr) || !errors.Is(err, context.Canceled) || !streamErr.Started {
				t.Fatalf("sync = %+v, %v, want original stream cancellation after Started", res, err)
			}
			if !fault.withheld || fault.exitCode != tc.exitCode {
				t.Fatalf("withheld exit = %t and code = %d, want code %d", fault.withheld, fault.exitCode, tc.exitCode)
			}
			if got := srv.Calls(attachProc) - attaches; got != 1 {
				t.Fatalf("attach calls = %d, want 1", got)
			}
			if got := srv.Calls(writeProc) - writes; got != 0 {
				t.Fatalf("interrupted sync made %d write calls", got)
			}
			requests := srv.ExecRequests()[commands:]
			acquired := !tc.unknown && tc.exitCode != exitLocked
			wantCommands := 1
			if acquired {
				wantCommands++
			}
			if len(requests) != wantCommands || requests[0].GetExecId() != streamErr.ExecID {
				t.Fatalf("sync issued %d commands, want %d starting with the original lock exec", len(requests), wantCommands)
			}
			if acquired && !maps.Equal(requests[1].GetEnv(), map[string]string{
				guestEnvLock: lock, guestEnvAliasReplace: "", guestEnvPendingUpdates: "",
				guestEnvCreatedRecord: "", guestEnvInspectList: "", guestEnvInspectResult: "",
			}) {
				t.Fatal("recovery cleanup must target only the lock and ignore inherited lists")
			}
			if got, err := os.ReadFile(unrelated); err != nil || string(got) != "keep" {
				t.Fatalf("sync touched an inherited list: %q, %v", got, err)
			}
			_, statErr := os.Stat(lock)
			if acquired && !errors.Is(statErr, os.ErrNotExist) || !acquired && statErr != nil {
				t.Fatalf("lock stat = %v, confirmed acquisition = %t", statErr, acquired)
			}
			current, err := os.ReadFile(manifestPath)
			if err != nil || !bytes.Equal(current, previous) {
				t.Fatalf("manifest changed after interrupted acquisition: read error = %v", err)
			}
			if missing {
				if _, err := os.Stat(ws); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("interrupted acquisition restored workspace: %v", err)
				}
			} else if got := readGuest(t, ds, "a.txt"); got != "previous" {
				t.Fatalf("interrupted acquisition changed the guest file to %q", got)
			}
			if !acquired {
				if tc.exitCode == exitLocked {
					if _, err := os.Stat(filepath.Join(lock, "owner")); err != nil {
						t.Fatalf("other sync's lock marker: %v", err)
					}
				}
				if _, err := c.Sync(ctx, params); !errors.Is(err, ErrSyncLocked) {
					t.Fatalf("retry with retained lock = %v, want ErrSyncLocked", err)
				}
				return
			}
			if res, err := c.Sync(ctx, params); err != nil || res.Uploaded != 1 {
				t.Fatalf("ordinary retry = %+v, %v", res, err)
			}
			if got := readGuest(t, ds, "a.txt"); got != "pending" {
				t.Errorf("guest file after retry = %q, want pending", got)
			}
		})
	}
}

type syncLockStreamFault struct {
	ctx      context.Context
	cancel   context.CancelFunc
	withheld bool
	exitCode int64
}

func (*syncLockStreamFault) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc { return next }

func (*syncLockStreamFault) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

func (f *syncLockStreamFault) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, spec connect.Spec) connect.StreamingClientConn {
		conn := next(ctx, spec)
		if ctx == f.ctx && spec.Procedure == execProc {
			return &syncLockStreamConn{StreamingClientConn: conn, fault: f}
		}
		return conn
	}
}

type syncLockStreamConn struct {
	connect.StreamingClientConn
	fault *syncLockStreamFault
}

func (c *syncLockStreamConn) Receive(msg any) error {
	if err := c.StreamingClientConn.Receive(msg); err != nil {
		return err
	}
	if exited := msg.(*sandrunv1.ExecDevSessionResponse).GetEvent().GetExited(); exited != nil {
		// The real guest command ended. Cancel before the SDK receives Exited
		// and let the fixture replay the original result through Attach.
		c.fault.withheld, c.fault.exitCode = true, exited.GetExitCode()
		c.fault.cancel()
		return context.Canceled
	}
	return nil
}

type syncLockAttachTimeout struct {
	sandrunv1connect.DevSessionServiceClient
	req *sandrunv1.AttachDevSessionExecRequest
}

func (a *syncLockAttachTimeout) AttachDevSessionExec(ctx context.Context, req *connect.Request[sandrunv1.AttachDevSessionExecRequest]) (*connect.ServerStreamForClient[sandrunv1.AttachDevSessionExecResponse], error) {
	a.req = req.Msg
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestSyncLockAcquisitionRecoveryTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		attach := &syncLockAttachTimeout{}
		c := &Client{devSessions: attach, logger: slog.New(slog.DiscardHandler)}
		ds := &sandrunv1.DevSession{OrganizationId: "org", DevSessionId: "session"}
		streamErr := &ExecStreamError{ExecID: "lock-exec", StdoutOffset: 9, StderrOffset: 7}
		start := time.Now()
		if c.syncLockAcquired(ctx, ds, streamErr) {
			t.Fatal("timeout confirmed acquisition")
		}
		if elapsed := time.Since(start); elapsed != 30*time.Second {
			t.Errorf("recovery elapsed = %v, want 30s", elapsed)
		}
		req := attach.req
		if req.GetOrganizationId() != "org" || req.GetDevSessionId() != "session" ||
			req.GetExecId() != "lock-exec" || req.GetStdoutOffset() != 9 || req.GetStderrOffset() != 7 {
			t.Errorf("recovery attached with unexpected request: %v", req)
		}
	})
}

func TestSyncApplyStreamLoss(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	needPOSIX(t)
	for _, tc := range []struct {
		name    string
		unknown bool
	}{
		{name: "terminal"},
		{name: "unknown", unknown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
			defer stop()
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			params := func(content string) SyncParams {
				return SyncParams{
					OrganizationID: org, DevSessionID: ds.GetDevSessionId(),
					LocalDir: newRepo(t, map[string]string{"a.txt": content}, nil, ""),
				}
			}
			initial, first, second := params("initial"), params("first"), params("second")
			if err := os.WriteFile(filepath.Join(initial.LocalDir, "obsolete.txt"), []byte("obsolete"), 0o644); err != nil {
				t.Fatal(err)
			}
			lock := ds.GetWorkspacePath() + lockSuffix
			var manifestAtCleanup atomic.Pointer[manifest]
			srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
				env := req.GetEnv()
				if env[guestEnvLock] != lock || env[guestEnvArchive] == "" {
					return
				}
				body, err := os.ReadFile(ds.GetWorkspacePath() + manifestSuffix)
				if err != nil {
					t.Error(err)
					return
				}
				var published manifest
				if err := json.Unmarshal(body, &published); err != nil {
					t.Error(err)
					return
				}
				manifestAtCleanup.Store(&published)
			}
			if _, err := c.Sync(ctx, initial); err != nil {
				t.Fatal(err)
			}
			old := guestManifest(t, ds)
			requireOldManifest := func() {
				t.Helper()
				if got := guestManifest(t, ds); !maps.Equal(got.Files, old.Files) {
					t.Fatalf("manifest entries changed before a successful sync: %+v", got.Files)
				}
			}

			// Run the actual apply script and hold tar just before extraction.
			// Its process remains alive when the client cancels the stream.
			tarBin, err := exec.LookPath("tar")
			if err != nil {
				t.Fatal(err)
			}
			gate := t.TempDir()
			script := `#!/bin/sh
set -eu
if [ "$1" = --version ]; then exec "$SANDRUN_TEST_REAL_TAR" "$@"; fi
: > "$SANDRUN_TEST_GATE/started"
while [ ! -f "$SANDRUN_TEST_GATE/release" ]; do sleep 0.02; done
exec "$SANDRUN_TEST_REAL_TAR" "$@"
`
			if err := os.WriteFile(filepath.Join(gate, "tar"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SANDRUN_TEST_GATE", gate)
			t.Setenv("SANDRUN_TEST_REAL_TAR", tarBin)
			t.Setenv("PATH", gate+string(os.PathListSeparator)+os.Getenv("PATH"))

			syncErr := make(chan error, 1)
			applyCtx, cancelApply := context.WithCancel(ctx)
			defer cancelApply()
			go func() {
				_, err := c.Sync(applyCtx, first)
				syncErr <- err
			}()
			waitFor := func(description string, ready func() bool) {
				t.Helper()
				ticker := time.NewTicker(5 * time.Millisecond)
				defer ticker.Stop()
				for !ready() {
					select {
					case err := <-syncErr:
						t.Fatalf("sync returned before %s: %v", description, err)
					case <-ctx.Done():
						t.Fatalf("waiting for %s: %v", description, ctx.Err())
					case <-ticker.C:
					}
				}
			}
			waitFor("apply to reach tar", func() bool {
				_, err := os.Stat(filepath.Join(gate, "started"))
				return err == nil
			})
			requests := srv.ExecRequests()
			apply := requests[len(requests)-1]
			archive, deletes := apply.GetEnv()[guestEnvArchive], apply.GetEnv()[guestEnvDeletes]
			if archive == "" || deletes == "" {
				t.Fatal("the apply request needs an archive and deletion list")
			}
			retainedPaths := []string{lock, archive, deletes}
			attachProc := sandrunv1connect.DevSessionServiceAttachDevSessionExecProcedure
			attachments := srv.Calls(attachProc)
			if tc.unknown {
				srv.Fail(attachProc, connect.NewError(connect.CodeNotFound, errors.New("exec unknown")))
			}
			cancelApply()
			requireCanceled := func() {
				t.Helper()
				select {
				case err := <-syncErr:
					var streamErr *ExecStreamError
					if !errors.As(err, &streamErr) || !errors.Is(err, context.Canceled) || streamErr.ExecID != apply.GetExecId() {
						t.Fatalf("sync returned %v, want original cancellation for apply %s", err, apply.GetExecId())
					}
				case <-ctx.Done():
					t.Fatalf("canceled sync did not return: %v", ctx.Err())
				}
			}
			if tc.unknown {
				requireCanceled()
			} else {
				waitFor("SDK to attach to apply", func() bool { return srv.Calls(attachProc) > attachments })
			}

			for _, path := range retainedPaths {
				if _, err := os.Stat(path); err != nil {
					t.Fatalf("apply still needs %s: %v", path, err)
				}
			}
			writes := srv.Calls(writeProc)
			if _, err := c.Sync(ctx, second); !errors.Is(err, ErrSyncLocked) {
				t.Fatalf("concurrent sync returned %v, want ErrSyncLocked", err)
			}
			if got := srv.Calls(writeProc); got != writes {
				t.Errorf("concurrent sync issued %d write calls", got-writes)
			}
			requireOldManifest()
			if err := os.WriteFile(filepath.Join(gate, "release"), nil, 0o644); err != nil {
				t.Fatal(err)
			}

			if tc.unknown {
				// The test observes apply directly so it can verify that a
				// command with an unknown outcome could still write.
				result, err := c.AttachExec(ctx, AttachParams{
					OrganizationID: org, DevSessionID: ds.GetDevSessionId(), ExecID: apply.GetExecId(),
				})
				if err != nil || result.Kind != ExecResultExited {
					t.Fatalf("observe original apply = %+v, %v", result, err)
				}
			} else {
				requireCanceled()
			}
			if got := readGuest(t, ds, "a.txt"); got != "first" {
				t.Fatalf("original apply wrote %q, want first", got)
			}
			requireOldManifest()
			applyCount := 0
			for _, req := range srv.ExecRequests() {
				if req.GetEnv()[guestEnvArchive] != "" && req.GetEnv()[guestEnvWorkspace] != "" {
					applyCount++
				}
			}
			if applyCount != 2 { // Initial sync and the canceled sync each applied once.
				t.Errorf("got %d apply commands, want 2", applyCount)
			}
			for _, path := range retainedPaths {
				_, err := os.Stat(path)
				if tc.unknown && err != nil || !tc.unknown && !errors.Is(err, os.ErrNotExist) {
					t.Errorf("stat %s after %s outcome: %v", path, tc.name, err)
				}
			}
			if tc.unknown {
				return
			}
			if res, err := c.Sync(ctx, second); err != nil || res.Uploaded != 1 {
				t.Fatalf("retry sync = %+v, %v", res, err)
			}
			if got := readGuest(t, ds, "a.txt"); got != "second" {
				t.Errorf("retry wrote %q, want second", got)
			}
			if _, err := os.Stat(lock); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("lock after successful retry: %v", err)
			}
			hash := sha256.Sum256([]byte("second"))
			if m := manifestAtCleanup.Load(); m == nil || m.Files["a.txt"].SHA256 != hex.EncodeToString(hash[:]) {
				t.Errorf("manifest at lock release = %+v, want second file hash", m)
			}
		})
	}
}

// posixGuestOS matches the guest OS to the host tar used by the test server.
func posixGuestOS() sandrunv1.GuestOs {
	if runtime.GOOS == "darwin" {
		return sandrunv1.GuestOs_GUEST_OS_MACOS
	}
	return sandrunv1.GuestOs_GUEST_OS_LINUX
}

func TestDownloadFileAndDirectory(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, posixGuestOS())
	ws := ds.GetWorkspacePath()
	mustWrite := func(p, content string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(filepath.Join(ws, "out/bin/app"), "binary", 0o755)
	mustWrite(filepath.Join(ws, "out/report.txt"), "report", 0o644)
	if err := os.Symlink("bin/app", filepath.Join(ws, "out/current")); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	local := t.TempDir()

	res, err := c.Download(ctx, DownloadParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: "out", LocalPath: filepath.Join(local, "result")})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Directory || res.Files != 3 || res.Bytes != int64(len("binary")+len("report")) {
		t.Fatalf("directory download = %+v", res)
	}
	if b, _ := os.ReadFile(filepath.Join(local, "result/bin/app")); string(b) != "binary" {
		t.Fatal("downloaded content differs")
	}
	if target, err := os.Readlink(filepath.Join(local, "result/current")); err != nil || target != "bin/app" {
		t.Fatalf("downloaded link %q %v", target, err)
	}
	if matches := artifactsBeside(t, ws, ".sandrun-download-"); len(matches) != 0 {
		t.Fatalf("guest archive left: %v", matches)
	}
	if matches := artifactsIn(t, local, ".sandrun-download-"); len(matches) != 0 {
		t.Fatalf("local temporary files left: %v", matches)
	}

	// A second download replaces the destination.
	mustWrite(filepath.Join(ws, "out/report.txt"), "report 2", 0o644)
	if _, err := c.Download(ctx, DownloadParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: ws + "/out", LocalPath: filepath.Join(local, "result")}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(local, "result/report.txt")); string(b) != "report 2" {
		t.Fatal("replaced content differs")
	}

	res, err = c.Download(ctx, DownloadParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: "out/report.txt", LocalPath: filepath.Join(local, "nested/report.txt")})
	if err != nil || res.Directory || res.Files != 1 {
		t.Fatalf("file download = %+v %v", res, err)
	}
	if b, _ := os.ReadFile(filepath.Join(local, "nested/report.txt")); string(b) != "report 2" {
		t.Fatal("file content differs")
	}

	t.Run("failed installation", func(t *testing.T) {
		parent := t.TempDir()
		dest := filepath.Join(parent, "result")
		mustWrite(dest, "old", 0o644)
		var staged string
		var phases []TransferPhase
		res, err := c.Download(t.Context(), DownloadParams{
			OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: "out/report.txt", LocalPath: dest,
			Progress: func(p TransferProgress) {
				phases = append(phases, p.Phase)
				if p.Phase == TransferDownloading && staged == "" {
					// Remove the staged file after it receives data and before installation.
					dirs := artifactsIn(t, parent, ".sandrun-download-")
					if len(dirs) != 1 {
						t.Fatalf("staging directories = %v", dirs)
					}
					staged = filepath.Join(dirs[0], "result")
					if err := os.Remove(staged); err != nil {
						t.Fatal(err)
					}
				}
			},
		})
		var renameErr *os.LinkError
		if res != nil || !errors.Is(err, os.ErrNotExist) || !errors.As(err, &renameErr) ||
			renameErr.Old != staged || renameErr.New != dest || slices.Contains(phases, TransferDone) {
			t.Fatalf("failed installation = %+v, %v, phases %v", res, err, phases)
		}
		if contents, err := os.ReadFile(dest); err != nil || string(contents) != "old" {
			t.Fatalf("restored destination = %q, %v", contents, err)
		}
	})

	mustWrite(filepath.Join(ws, "empty"), "", 0o644)
	empty := filepath.Join(local, "empty")
	res, err = c.Download(ctx, DownloadParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: "empty", LocalPath: empty})
	if err != nil || res.Directory || res.Files != 1 || res.Bytes != 0 {
		t.Fatalf("empty file download = %+v, %v", res, err)
	}
	if info, err := os.Stat(empty); err != nil || info.Size() != 0 {
		t.Fatalf("empty file info = %v, %v", info, err)
	}

	_, err = c.Download(ctx, DownloadParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: "missing", LocalPath: filepath.Join(local, "x")})
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("missing guest path = %v", err)
	}
	if _, err := os.Stat(filepath.Join(local, "x")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a failed download created the destination")
	}

	// A file over the limit is rejected before it is read.
	big := filepath.Join(ws, "big.bin")
	f, err := os.Create(big)
	if err != nil {
		t.Fatalf("create oversized download fixture %q: %v", big, err)
	}
	truncateErr := f.Truncate(DownloadFileLimit + 1)
	closeErr := f.Close()
	if truncateErr != nil {
		t.Fatalf("truncate oversized download fixture %q: %v", big, truncateErr)
	}
	if closeErr != nil {
		t.Fatalf("close oversized download fixture %q: %v", big, closeErr)
	}
	reads := srv.Calls("/delino.sandrun.v1.DevSessionService/ReadDevSessionFile")
	_, err = c.Download(ctx, DownloadParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: "big.bin", LocalPath: filepath.Join(local, "big")})
	var le *LimitError
	if !errors.As(err, &le) || connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("download over the limit = %v", err)
	}
	if srv.Calls("/delino.sandrun.v1.DevSessionService/ReadDevSessionFile") != reads {
		t.Fatal("a download over the limit read the file")
	}
}

func TestDownloadProbeSizeFailure(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	needPOSIX(t)
	bin := t.TempDir()
	const diagnostic = "fixture wc failure"
	const wc = `#!/bin/sh
if [ -d "$SANDRUN_DOWNLOAD_PATH" ] && [ ! -s "$SANDRUN_DOWNLOAD_ARCHIVE" ]; then
  exit 99
fi
printf '%s\n' 'fixture wc failure' >&2
exit 7
`
	if err := os.WriteFile(filepath.Join(bin, "wc"), []byte(wc), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, posixGuestOS())
	ws := ds.GetWorkspacePath()
	if err := os.Mkdir(filepath.Join(ws, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "file"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"file", "dir"} {
		t.Run(name, func(t *testing.T) {
			probe, err := c.runGuest(t.Context(), ds, opProbe, map[string]string{
				guestEnvPath: filepath.Join(ws, name), guestEnvDLArchive: filepath.Join(t.TempDir(), "probe.tar"),
			}, guestScanPaths{})
			if err != nil {
				t.Fatal(err)
			}
			if probe.exitCode == 0 || len(probe.stdout) != 0 || strings.TrimSpace(string(probe.stderr)) != diagnostic {
				t.Fatalf("probe exit = %d, stdout = %q, stderr = %q", probe.exitCode, probe.stdout, probe.stderr)
			}

			dest := filepath.Join(t.TempDir(), "result")
			res, err := c.Download(t.Context(), DownloadParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: name, LocalPath: dest})
			if res != nil || connect.CodeOf(err) != connect.CodeInternal || !strings.Contains(err.Error(), diagnostic) {
				t.Fatalf("failed download = %+v, %v", res, err)
			}
			if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed download destination stat = %v", err)
			}
			if matches := artifactsBeside(t, ws, ".sandrun-download-"); len(matches) != 0 {
				t.Fatalf("remaining guest archives = %v", matches)
			}
		})
	}
}

func TestDownloadHardLinkFallback(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, posixGuestOS())
	guest := filepath.Join(ds.GetWorkspacePath(), "out")
	if err := os.Mkdir(guest, 0o755); err != nil {
		t.Fatal(err)
	}
	const content = "linked content"
	const size = int64(len(content))
	source := filepath.Join(guest, "source")
	if err := os.WriteFile(source, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	names := []string{"source", "link1", "link2"}
	for _, name := range names[1:] {
		if err := os.Link(source, filepath.Join(guest, name)); err != nil {
			t.Skipf("guest fixture needs hard links: %v", err)
		}
	}
	unavailable := func(*os.Root, string, string) error { return errors.ErrUnsupported }
	for _, tc := range []struct {
		name       string
		extractor  archiveExtractor
		wantBytes  int64
		wantLinked bool
		wantTotal  int64
	}{
		{name: "hard link", wantBytes: size, wantLinked: true},
		{name: "fallback at limit", extractor: archiveExtractor{fileLimit: size, totalLimit: 3 * size, link: unavailable}, wantBytes: 3 * size},
		{name: "fallback over limit", extractor: archiveExtractor{fileLimit: size, totalLimit: 2 * size, link: unavailable}, wantTotal: 3 * size},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			dest := filepath.Join(parent, "result")
			if err := os.Mkdir(dest, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dest, "old"), []byte("previous"), 0o644); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			params := DownloadParams{
				OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: "out", LocalPath: dest,
			}
			download := c.Download
			if tc.extractor.link != nil {
				download = func(ctx context.Context, p DownloadParams) (*DownloadResult, error) {
					return c.download(ctx, p, downloadLimits{file: DownloadFileLimit, total: DownloadTotalLimit}, tc.extractor)
				}
			}
			res, err := download(ctx, params)
			if entries, err := os.ReadDir(parent); err != nil || len(entries) != 1 || entries[0].Name() != "result" {
				t.Fatalf("destination parent entries = %v, %v", entries, err)
			}
			if tc.wantTotal > 0 {
				var limit *LimitError
				if res != nil || connect.CodeOf(err) != connect.CodeFailedPrecondition || !errors.As(err, &limit) || limit.Total != tc.wantTotal {
					t.Fatalf("over-limit download = %+v, %v", res, err)
				}
				if entries, err := os.ReadDir(dest); err != nil || len(entries) != 1 || entries[0].Name() != "old" {
					t.Fatalf("original destination entries = %v, %v", entries, err)
				}
				if b, err := os.ReadFile(filepath.Join(dest, "old")); err != nil || string(b) != "previous" {
					t.Fatalf("original destination = %q, %v", b, err)
				}
				return
			}
			if err != nil || res == nil || !res.Directory || res.Files != len(names) || res.Bytes != tc.wantBytes {
				t.Fatalf("directory download = %+v, %v", res, err)
			}
			infos := make([]fs.FileInfo, 0, len(names))
			for _, name := range names {
				p := filepath.Join(dest, name)
				if b, err := os.ReadFile(p); err != nil || string(b) != content {
					t.Fatalf("%s content = %q, %v", name, b, err)
				}
				info, err := os.Stat(p)
				if err != nil {
					t.Fatal(err)
				}
				for _, previous := range infos {
					if os.SameFile(previous, info) != tc.wantLinked {
						t.Errorf("same file (%s, %s) should be %t", previous.Name(), info.Name(), tc.wantLinked)
					}
				}
				infos = append(infos, info)
			}
		})
	}
}

func TestDownloadBackupCleanup(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, posixGuestOS())
	guest := filepath.Join(ds.GetWorkspacePath(), "out")
	if err := os.Mkdir(guest, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(guest, "new.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A FIFO gives the archive an unsupported entry and an extraction warning.
	if out, err := exec.Command("mkfifo", filepath.Join(guest, "pipe")).CombinedOutput(); err != nil {
		t.Fatalf("mkfifo: %v: %s", err, out)
	}
	const extractionWarning = "pipe: skipped an archive entry of an unsupported type"

	for _, tc := range []struct {
		name string
		mode os.FileMode
	}{
		{name: "cleanup succeeds", mode: 0o755},
		{name: "cleanup denied", mode: 0o555},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cleanupDenied := tc.mode == 0o555
			if cleanupDenied && os.Geteuid() == 0 {
				t.Skip("the cleanup failure requires an unprivileged user")
			}
			parent := t.TempDir()
			dest := filepath.Join(parent, "result")
			const oldDir = "restricted"
			if err := os.MkdirAll(filepath.Join(dest, oldDir), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dest, oldDir, "old.txt"), []byte("old"), 0o644); err != nil {
				t.Fatal(err)
			}
			// The cleanup lists the backup directories itself, so it restores their
			// permissions even when the test fails before it records them.
			t.Cleanup(func() {
				paths := []string{dest}
				for _, dir := range artifactsIn(t, parent, ".sandrun-old-") {
					paths = append(paths, filepath.Join(dir, "previous"))
				}
				for _, path := range paths {
					err := os.Chmod(filepath.Join(path, oldDir), 0o755)
					if err != nil && !errors.Is(err, os.ErrNotExist) {
						t.Error(err)
					}
				}
			})
			if err := os.Chmod(filepath.Join(dest, oldDir), tc.mode); err != nil {
				t.Fatal(err)
			}
			var done int
			res, err := c.Download(t.Context(), DownloadParams{
				OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: "out", LocalPath: dest,
				Progress: func(p TransferProgress) {
					if p.Phase == TransferDone {
						done++
					}
				},
			})
			var backups []string
			for _, dir := range artifactsIn(t, parent, ".sandrun-old-") {
				backups = append(backups, filepath.Join(dir, "previous"))
			}
			if err != nil || res == nil || res.LocalPath != dest || !res.Directory ||
				res.Files != 1 || res.Bytes != 3 || done != 1 {
				t.Fatalf("download = %+v, %v, completion events %d", res, err, done)
			}
			if contents, err := os.ReadFile(filepath.Join(dest, "new.txt")); err != nil || string(contents) != "new" {
				t.Fatalf("new content = %q, %v", contents, err)
			}
			if !cleanupDenied {
				if len(backups) != 0 || !slices.Equal(res.Warnings, []string{extractionWarning}) {
					t.Fatalf("backups = %v, warnings = %v", backups, res.Warnings)
				}
				return
			}
			if len(backups) != 1 || len(res.Warnings) != 2 || res.Warnings[0] != extractionWarning ||
				!strings.Contains(res.Warnings[1], strconv.Quote(backups[0])) ||
				!strings.Contains(res.Warnings[1], os.ErrPermission.Error()) {
				t.Fatalf("backups = %v, warnings = %v", backups, res.Warnings)
			}
			if contents, err := os.ReadFile(filepath.Join(backups[0], oldDir, "old.txt")); err != nil || string(contents) != "old" {
				t.Fatalf("old content = %q, %v", contents, err)
			}
		})
	}
}

func TestDownloadAtFilenameLimit(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, posixGuestOS())
	ws := ds.GetWorkspacePath()
	if err := os.Mkdir(filepath.Join(ws, "tree"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"file", "tree/new.txt"} {
		if err := os.WriteFile(filepath.Join(ws, path), []byte("new"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Use the full 255-byte basename allowed by common POSIX filesystems.
	name := strings.Repeat("a", 255)
	for _, tc := range []struct {
		name, guest, oldPath, newPath string
		failRead                      bool
	}{
		{name: "replace file", guest: "file", oldPath: ".", newPath: "."},
		{name: "replace directory", guest: "tree", oldPath: "old.txt", newPath: "new.txt"},
		{name: "install file", guest: "file", newPath: "."},
		{name: "failed transfer", guest: "file", oldPath: ".", failRead: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			dest := filepath.Join(parent, name)
			if tc.oldPath != "" {
				old := filepath.Join(dest, tc.oldPath)
				if err := os.MkdirAll(filepath.Dir(old), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(old, []byte("old"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if tc.failRead {
				srv.Fail("/delino.sandrun.v1.DevSessionService/ReadDevSessionFile",
					connect.NewError(connect.CodePermissionDenied, errors.New("transfer stopped")))
			}
			res, err := c.Download(t.Context(), DownloadParams{
				OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: tc.guest, LocalPath: dest,
			})
			if tc.failRead {
				if connect.CodeOf(err) != connect.CodePermissionDenied {
					t.Fatalf("failed transfer = %v", err)
				}
				if contents, err := os.ReadFile(dest); err != nil || string(contents) != "old" {
					t.Fatalf("destination after failed transfer = %q, %v", contents, err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if res.LocalPath != dest || res.Directory != (tc.guest == "tree") || res.Files != 1 || res.Bytes != 3 {
					t.Fatalf("download result = %+v", res)
				}
				if contents, err := os.ReadFile(filepath.Join(dest, tc.newPath)); err != nil || string(contents) != "new" {
					t.Fatalf("downloaded content = %q, %v", contents, err)
				}
				if res.Directory {
					if entries, err := os.ReadDir(dest); err != nil || len(entries) != 1 || entries[0].Name() != tc.newPath {
						t.Fatalf("destination entries = %v, %v", entries, err)
					}
				}
			}
			entries, err := os.ReadDir(parent)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Name() != name {
				t.Fatalf("unexpected destination parent entries: %v", entries)
			}
		})
	}
}

func TestReplacePathRollback(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		blockRestore bool
	}{
		{name: "restore destination"},
		{name: "retain backup", blockRestore: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			dest := filepath.Join(parent, "result")
			staged := filepath.Join(parent, "missing")
			if err := os.WriteFile(dest, []byte("old"), 0o644); err != nil {
				t.Fatal(err)
			}

			var backup string
			rename := func(from, to string) error {
				if from == dest {
					backup = to
				}
				if from == staged && tc.blockRestore {
					// A directory appears after the old file moved aside.
					if err := os.Mkdir(dest, 0o755); err != nil {
						t.Fatal(err)
					}
				}
				return os.Rename(from, to)
			}
			warning, err := replacePath(t.Context(), staged, dest, rename)
			if warning != "" || !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("publication warning = %q, error = %v", warning, err)
			}
			if backup == "" {
				t.Fatal("the destination was not backed up")
			}
			old := dest
			if tc.blockRestore {
				if !strings.Contains(err.Error(), strconv.Quote(backup)) {
					t.Fatalf("error does not report the backup path %q: %v", backup, err)
				}
				old = backup
			} else if _, err := os.Lstat(filepath.Dir(backup)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("backup directory remains: %v", err)
			}
			if contents, err := os.ReadFile(old); err != nil || string(contents) != "old" {
				t.Fatalf("old content = %q, %v", contents, err)
			}
		})
	}
}

func TestReplacePathSerializesPublication(t *testing.T) {
	t.Parallel()
	for _, spelling := range []string{"same path", "relative path", "parent symlink"} {
		t.Run(spelling, func(t *testing.T) {
			parent := t.TempDir()
			dest := filepath.Join(parent, "result")
			input := dest
			switch spelling {
			case "relative path":
				wd, err := os.Getwd()
				if err != nil {
					t.Fatal(err)
				}
				input, err = filepath.Rel(wd, dest)
				if err != nil {
					t.Skipf("cannot address the destination relative to the working directory: %v", err)
				}
			case "parent symlink":
				alias := filepath.Join(t.TempDir(), "alias")
				if err := os.Symlink(parent, alias); err != nil {
					if runtime.GOOS == "windows" {
						t.Skipf("cannot create a directory symlink: %v", err)
					}
					t.Fatal(err)
				}
				input = filepath.Join(alias, "result")
			}
			winnerDest, err := prepareDownloadDestination(input)
			if err != nil {
				t.Fatal(err)
			}
			stagedDir := filepath.Join(parent, "staged-dir")
			if err := os.Mkdir(stagedDir, 0o755); err != nil {
				t.Fatal(err)
			}
			stagedFile := filepath.Join(parent, "staged-file")
			stagedOther := filepath.Join(parent, "staged-other")
			otherDest := filepath.Join(parent, "other")
			for path, value := range map[string]string{dest: "old", stagedFile: "winner", stagedOther: "independent"} {
				if err := os.WriteFile(path, []byte(value), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			synctest.Test(t, func(t *testing.T) {
				paused := make(chan struct{})
				resume := make(chan struct{})
				dirDone := make(chan error, 1)
				winnerDone := make(chan error, 1)
				otherDone := make(chan error, 1)
				canceledDone := make(chan error, 1)
				publishErr := errors.New("directory publication failed")
				go func() {
					_, err := replacePath(t.Context(), stagedDir, dest, func(from, to string) error {
						if from == stagedDir {
							close(paused)
							<-resume
							return publishErr
						}
						return os.Rename(from, to)
					})
					dirDone <- err
				}()
				select {
				case <-paused:
				case err := <-dirDone:
					t.Fatalf("directory publication did not reach the rename barrier: %v", err)
				}
				go func() {
					_, err := replacePath(t.Context(), stagedFile, winnerDest, os.Rename)
					winnerDone <- err
				}()
				go func() {
					_, err := replacePath(t.Context(), stagedOther, otherDest, os.Rename)
					otherDone <- err
				}()
				waitCtx, cancel := context.WithCancel(t.Context())
				defer cancel()
				go func() {
					_, err := replacePath(waitCtx, stagedFile, winnerDest, func(_, _ string) error {
						return errors.New("canceled publication tried to rename a file")
					})
					canceledDone <- err
				}()

				synctest.Wait()
				if len(winnerDone) != 0 {
					t.Error("file publication completed before rollback")
				}
				if len(otherDone) == 0 {
					t.Error("an independent destination could not publish during rollback")
				}
				cancel()
				synctest.Wait()
				if len(canceledDone) == 0 {
					t.Error("a canceled publication kept waiting for rollback")
				}
				close(resume)

				if err := <-canceledDone; !errors.Is(err, context.Canceled) {
					t.Errorf("canceled publication error = %v, want context cancellation", err)
				}
				if err := <-dirDone; !errors.Is(err, publishErr) {
					t.Errorf("directory publication error = %v, want %v", err, publishErr)
				}
				if err := <-winnerDone; err != nil {
					t.Errorf("file publication error = %v", err)
				}
				if err := <-otherDone; err != nil {
					t.Errorf("independent publication error = %v", err)
				}
				if content, err := os.ReadFile(dest); err != nil || string(content) != "winner" {
					t.Errorf("destination = %q, %v, want winner", content, err)
				}
				if content, err := os.ReadFile(otherDest); err != nil || string(content) != "independent" {
					t.Errorf("independent destination = %q, %v, want independent", content, err)
				}
			})
		})
	}
}

// TestDownloadResumeKeepsReadID checks that a resumed download keeps one
// read ID and reads the original snapshot after the guest file changes.
func TestDownloadResumeKeepsReadID(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	srv.ReadStreamChunkLimit = 1
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	guestFile := filepath.Join(ds.GetWorkspacePath(), "data.bin")
	size := 2*ChunkSize + 10
	original := bytes.Repeat([]byte("a"), size)
	replacement := bytes.Repeat([]byte("b"), size)
	if err := os.WriteFile(guestFile, original, 0o644); err != nil {
		t.Fatal(err)
	}
	changed := false
	local := filepath.Join(t.TempDir(), "data.bin")
	_, err := c.Download(context.Background(), DownloadParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: "data.bin", LocalPath: local, Progress: func(p TransferProgress) {
		if p.Phase != TransferDownloading || p.BytesDone <= 0 || changed {
			return
		}
		reads := srv.ReadRequests()
		if len(reads) != 1 {
			t.Fatalf("before source replacement, got %d read requests, want 1", len(reads))
		}
		if reads[0].GetPath() != guestFile || reads[0].GetOffset() != 0 {
			t.Fatalf("initial request path = %q, offset = %d, want %q at offset 0", reads[0].GetPath(), reads[0].GetOffset(), guestFile)
		}
		if err := os.WriteFile(guestFile, replacement, 0o644); err != nil {
			t.Fatalf("replace guest source: %v", err)
		}
		changed = true
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("guest source was not replaced during download")
	}
	gotSource, err := os.ReadFile(guestFile)
	if err != nil {
		t.Fatalf("read replaced guest source: %v", err)
	}
	if !bytes.Equal(gotSource, replacement) {
		t.Fatal("guest source does not contain the replacement bytes")
	}
	gotLocal, err := os.ReadFile(local)
	if err != nil {
		t.Fatalf("read downloaded file: %v", err)
	}
	if !bytes.Equal(gotLocal, original) {
		t.Fatal("resumed download does not contain the original bytes")
	}
	reads := srv.ReadRequests()
	wantOffsets := []int64{0, ChunkSize, 2 * ChunkSize, int64(size)}
	if len(reads) != len(wantOffsets) {
		t.Fatalf("got %d read requests, want %d", len(reads), len(wantOffsets))
	}
	id := reads[0].GetReadId()
	if id == "" {
		t.Fatal("initial read ID is empty")
	}
	for i, read := range reads {
		if read.GetPath() != guestFile || read.GetOffset() != wantOffsets[i] || read.GetReadId() != id {
			t.Fatalf("read %d: path = %q, offset = %d, ID = %q, want %q, %d, %q", i, read.GetPath(), read.GetOffset(), read.GetReadId(), guestFile, wantOffsets[i], id)
		}
	}
}

// TestSyncArchiveRejectsChangedFiles checks that the archive fails when a
// file changed after it was hashed: same size with other bytes, or more
// bytes.
func TestSyncArchiveRejectsChangedFiles(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	for name, content := range map[string]string{"same size": "bbbb", "grown": "aaaaa", "shrunk": "aaa"} {
		dir := newRepo(t, map[string]string{"f.txt": "aaaa"}, nil, "")
		root := openTestSyncRoot(t, dir)
		local, err := listLocalFiles(t.Context(), root, sandrunv1.GuestOs_GUEST_OS_LINUX)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		if err := writeSyncArchive(t.Context(), &b, root, local.files, false); err == nil || !strings.Contains(err.Error(), "changed during the sync") {
			t.Errorf("%s: archive of a changed file = %v", name, err)
		}
	}
	dir := newRepo(t, map[string]string{"f.txt": "aaaa"}, nil, "")
	root := openTestSyncRoot(t, dir)
	local, err := listLocalFiles(t.Context(), root, sandrunv1.GuestOs_GUEST_OS_LINUX)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := writeSyncArchive(t.Context(), &b, root, local.files, false); err != nil {
		t.Fatalf("archive of an unchanged file = %v", err)
	}
}

func TestSyncArchiveRejectsLinkedPaths(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	const rel = "src/file.txt"
	for _, replaced := range []string{rel, "src"} {
		t.Run(replaced, func(t *testing.T) {
			dir := newRepo(t, map[string]string{rel: "sample"}, nil, "")
			root := openTestSyncRoot(t, dir)
			local, err := listLocalFiles(t.Context(), root, sandrunv1.GuestOs_GUEST_OS_LINUX)
			if err != nil {
				t.Fatal(err)
			}
			name := filepath.FromSlash(replaced)
			if err := root.Rename(name, name+".saved"); err != nil {
				t.Fatal(err)
			}
			// The link resolves to the listed identity inside the fixture.
			// The archive must still require a regular path.
			if err := root.Symlink(filepath.Base(name)+".saved", name); err != nil {
				t.Fatal(err)
			}
			file, err := openSyncFile(root, rel, local.files[0].identity)
			if file != nil {
				file.Close()
				t.Fatal("opened a symbolic link path as a regular file")
			}
			requireSyncFileChange(t, err, rel, syncFileIdentityChanged)

			var b bytes.Buffer
			err = writeSyncArchive(t.Context(), &b, root, local.files, false)
			requireSyncFileChange(t, err, rel, syncFileIdentityChanged)
			tr := tar.NewReader(&b)
			for {
				header, err := tr.Next()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				if header.Typeflag != tar.TypeDir {
					t.Fatalf("archive emitted a header for %q", header.Name)
				}
			}
		})
	}
}

func TestSyncArchiveLinkTargetCharset(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		target  string
		charset string
	}{
		{name: "valid UTF-8", target: "dest-\uFFFD"},
		{name: "invalid UTF-8", target: "dest-\xff", charset: "BINARY"},
		{name: "long invalid UTF-8", target: strings.Repeat("a", 100) + "\xff", charset: "BINARY"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := []localFile{{rel: "link", target: tc.target, entry: manifestEntry{Mode: modeSymlink}}}
			var b bytes.Buffer
			if err := writeSyncArchive(t.Context(), &b, nil, files, false); err != nil {
				t.Fatal(err)
			}
			header, err := tar.NewReader(&b).Next()
			if err != nil {
				t.Fatal(err)
			}
			if header.Typeflag != tar.TypeSymlink || header.Linkname != tc.target {
				t.Fatalf("tar entry type = %q, link target = %x, want symlink with target %x", header.Typeflag, header.Linkname, tc.target)
			}
			if got := header.PAXRecords["hdrcharset"]; got != tc.charset {
				t.Errorf("PAX hdrcharset = %q, want %q", got, tc.charset)
			}
		})
	}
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

func TestExtractRejectsPathTraversal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	extractor := archiveExtractor{fileLimit: 100, totalLimit: 1000, link: (*os.Root).Link}
	cases := map[string][]*tar.Header{
		"absolute":        {{Typeflag: tar.TypeReg, Name: "/etc/passwd", Size: 1, Mode: 0o644}},
		"parent":          {{Typeflag: tar.TypeReg, Name: "../escape", Size: 1, Mode: 0o644}},
		"nested parent":   {{Typeflag: tar.TypeReg, Name: "a/../../escape", Size: 1, Mode: 0o644}},
		"link outside":    {{Typeflag: tar.TypeSymlink, Name: "l", Linkname: "../../etc"}},
		"absolute link":   {{Typeflag: tar.TypeSymlink, Name: "l", Linkname: "/etc"}},
		"hard link out":   {{Typeflag: tar.TypeLink, Name: "h", Linkname: "../x"}},
		"hard link miss":  {{Typeflag: tar.TypeLink, Name: "h", Linkname: "missing"}},
		"through symlink": {{Typeflag: tar.TypeSymlink, Name: "l", Linkname: "."}, {Typeflag: tar.TypeReg, Name: "l/../../x", Size: 1, Mode: 0o644}},
	}
	for name, entries := range cases {
		parent := t.TempDir()
		dir := filepath.Join(parent, "dest")
		_ = os.Mkdir(dir, 0o755)
		if _, err := extractor.extractArchive(ctx, tarOf(t, entries...), dir); err == nil {
			t.Errorf("%s: extraction accepted the archive", name)
		}
		if _, err := os.Stat(filepath.Join(parent, "escape")); err == nil {
			t.Errorf("%s: a file escaped the destination", name)
		}
	}

	// Links that pass the text check but leave the destination once the
	// other links of the archive are resolved.
	for name, entries := range map[string][]*tar.Header{
		"link in a linked directory": {
			{Typeflag: tar.TypeDir, Name: "a/", Mode: 0o755},
			{Typeflag: tar.TypeSymlink, Name: "a/b", Linkname: ".."},
			{Typeflag: tar.TypeSymlink, Name: "a/b/l", Linkname: "../x"},
		},
		"target through a link": {
			{Typeflag: tar.TypeDir, Name: "a/", Mode: 0o755},
			{Typeflag: tar.TypeSymlink, Name: "a/b", Linkname: ".."},
			{Typeflag: tar.TypeSymlink, Name: "l", Linkname: "a/b/../../x"},
		},
		"two links in one directory": {
			{Typeflag: tar.TypeDir, Name: "a/", Mode: 0o755},
			{Typeflag: tar.TypeSymlink, Name: "a/p", Linkname: ".."},
			{Typeflag: tar.TypeSymlink, Name: "a/q", Linkname: "p/.."},
		},
	} {
		dir := filepath.Join(t.TempDir(), "dest")
		_ = os.Mkdir(dir, 0o755)
		if _, err := extractor.extractArchive(ctx, tarOf(t, entries...), dir); err == nil || !strings.Contains(err.Error(), "resolves outside") {
			t.Errorf("%s: extraction = %v", name, err)
		}
	}
	// Chained links that stay inside are kept.
	inside := t.TempDir()
	if _, err := extractor.extractArchive(ctx, tarOf(t,
		&tar.Header{Typeflag: tar.TypeReg, Name: "d/e/f", Size: 1, Mode: 0o644},
		&tar.Header{Typeflag: tar.TypeSymlink, Name: "l1", Linkname: "d/e"},
		&tar.Header{Typeflag: tar.TypeSymlink, Name: "l2", Linkname: "l1/../e/f"},
		&tar.Header{Typeflag: tar.TypeSymlink, Name: "dangling", Linkname: "l1/missing/x"},
	), inside); err != nil {
		t.Fatalf("links inside: %v", err)
	}

	// Entry limits are checked during extraction.
	extractor.fileLimit, extractor.totalLimit = 10, 15
	var le *LimitError
	if _, err := extractor.extractArchive(ctx, tarOf(t, &tar.Header{Typeflag: tar.TypeReg, Name: "big", Size: 11, Mode: 0o644}), t.TempDir()); !errors.As(err, &le) {
		t.Fatalf("file limit: %v", err)
	}
	if _, err := extractor.extractArchive(ctx, tarOf(t,
		&tar.Header{Typeflag: tar.TypeReg, Name: "a", Size: 8, Mode: 0o644},
		&tar.Header{Typeflag: tar.TypeReg, Name: "b", Size: 8, Mode: 0o644},
	), t.TempDir()); !errors.As(err, &le) || le.Total != 16 {
		t.Fatalf("total limit: %v", err)
	}
}

// TestExtractValidArchive extracts an archive of a directory, a regular file,
// a hard link, a symbolic link and a FIFO. The symbolic link is created only
// when the destination supports it; a host that denies symbolic links must
// keep the other entries and report one warning for the link.
func TestExtractValidArchive(t *testing.T) {
	t.Parallel()

	entries := func() io.Reader {
		return tarOf(t,
			&tar.Header{Typeflag: tar.TypeDir, Name: "./", Mode: 0o755},
			&tar.Header{Typeflag: tar.TypeReg, Name: "./a/f", Size: 3, Mode: 0o644},
			&tar.Header{Typeflag: tar.TypeLink, Name: "./a/g", Linkname: "./a/f"},
			&tar.Header{Typeflag: tar.TypeSymlink, Name: "./a/l", Linkname: "f"},
			&tar.Header{Typeflag: tar.TypeFifo, Name: "./fifo"},
		)
	}
	const fifoWarning = "fifo: skipped an archive entry of an unsupported type"

	t.Run("symlinks available", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		if err := os.Symlink("probe-target", filepath.Join(dir, "probe")); err != nil {
			t.Skipf("this destination does not support symbolic links: %v", err)
		}
		if err := os.Remove(filepath.Join(dir, "probe")); err != nil {
			t.Fatal(err)
		}
		extractor := archiveExtractor{fileLimit: 100, totalLimit: 1000, link: (*os.Root).Link}
		st, err := extractor.extractArchive(t.Context(), entries(), dir)
		if err != nil || st.files != 3 || !slices.Equal(st.warnings, []string{fifoWarning}) {
			t.Fatalf("valid archive: %+v %v", st, err)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, "a/g")); string(b) != "xxx" {
			t.Fatal("hard link content")
		}
		if target, err := os.Readlink(filepath.Join(dir, "a/l")); err != nil || target != "f" {
			t.Fatalf("symbolic link = %q, %v", target, err)
		}
	})

	t.Run("symlinks unavailable", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		extractor := archiveExtractor{
			fileLimit: 100, totalLimit: 1000, link: (*os.Root).Link,
			symlink: func(*os.Root, string, string) error { return os.ErrPermission },
		}
		st, err := extractor.extractArchive(t.Context(), entries(), dir)
		// The denied symbolic link is the only entry that is not counted.
		if err != nil || st.files != 2 ||
			!slices.Equal(st.warnings, []string{"a/l: the symbolic link could not be created", fifoWarning}) {
			t.Fatalf("valid archive without symbolic links: %+v %v", st, err)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, "a/g")); string(b) != "xxx" {
			t.Fatal("hard link content")
		}
		if _, err := os.Lstat(filepath.Join(dir, "a/l")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("failed symbolic link creation left an entry: %v", err)
		}
	})
}

func TestExtractHardLinkLimits(t *testing.T) {
	t.Parallel()
	extractor := archiveExtractor{fileLimit: 8, totalLimit: 12}
	st := &extractStats{bytes: 4}
	called := false
	write := func() error {
		called = true
		return nil
	}
	var limit *LimitError
	err := extractor.writeFile(st, "copy", 9, write)
	if !errors.As(err, &limit) || !slices.Equal(limit.Paths, []PathSize{{Path: "copy", Size: 9}}) || called || st.bytes != 4 {
		t.Fatalf("per-file limit: error = %v, writer called = %t, bytes = %d", err, called, st.bytes)
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("source", []byte("too large"), 0o644); err != nil {
		t.Fatal(err)
	}
	err = extractor.copyFile(t.Context(), root, st, "source", "copy")
	if !errors.As(err, &limit) || !slices.Equal(limit.Paths, []PathSize{{Path: "copy", Size: 9}}) || st.bytes != 4 {
		t.Fatalf("fallback per-file limit: error = %v, bytes = %d", err, st.bytes)
	}
	if _, err := root.Stat("copy"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("rejected copy exists: stat error = %v", err)
	}
	err = extractor.writeFile(st, "copy", 8, func() error { return fs.ErrPermission })
	if !errors.Is(err, fs.ErrPermission) || st.bytes != 4 {
		t.Fatalf("write failure: error = %v, bytes = %d", err, st.bytes)
	}
	err = extractor.writeFile(st, "copy", 8, write)
	if err != nil || !called || st.bytes != 12 {
		t.Fatalf("exact limit: error = %v, writer called = %t, bytes = %d", err, called, st.bytes)
	}
	called = false
	err = extractor.writeFile(st, "next-copy", 1, write)
	if !errors.As(err, &limit) || limit.Total != 13 || called || st.bytes != 12 {
		t.Fatalf("total limit: error = %v, writer called = %t, bytes = %d", err, called, st.bytes)
	}
}

func TestLinkFailureScan(t *testing.T) {
	t.Parallel()
	var s linkFailureScan
	for _, chunk := range []string{"noise\nSANDRUN-LINK-", "FAILED a\\l1\r\n", "SANDRUN-LINK-FAILED b\n", "SANDRUN-LINK-FAILED last"} {
		s.write([]byte(chunk))
	}
	s.end()
	if !slices.Equal(s.paths, []string{`a\l1`, "b", "last"}) || s.lost {
		t.Fatalf("scan = %q lost %v", s.paths, s.lost)
	}
	var long linkFailureScan
	long.write([]byte(linkFailedPrefix + strings.Repeat("x", guestOutputLimit) + "\nSANDRUN-LINK-FAILED c\n"))
	long.end()
	if !slices.Equal(long.paths, []string{"c"}) || !long.lost {
		t.Fatalf("long line scan = %q lost %v", long.paths, long.lost)
	}
}

func TestLinkFailureScanHandlesPaddedSentPath(t *testing.T) {
	t.Parallel()
	link := localSymlink("sent/link", "target")
	var scan linkFailureScan
	scan.expect(guestScanPaths{links: []localFile{link}})
	scan.write(paddedLinkFailureLine(link.rel))
	if !slices.Equal(scan.paths, []string{link.rel}) || scan.lost {
		t.Fatalf("padded sent marker = %q, lost %v", scan.paths, scan.lost)
	}
}

func BenchmarkLinkFailureScanPaddedDuplicatePath(b *testing.B) {
	link := localSymlink("sent/link", "target")
	line := paddedLinkFailureLine(link.rel)
	var scan linkFailureScan
	scan.expect(guestScanPaths{links: []localFile{link}})
	b.ReportAllocs()
	b.SetBytes(int64(len(line)))
	b.ResetTimer()
	for range b.N {
		scan.write(line)
	}
}

func paddedLinkFailureLine(path string) []byte {
	line := []byte(linkFailedPrefix + path)
	line = append(line, bytes.Repeat([]byte{'\r'}, guestOutputLimit-len(line))...)
	return append(line, '\n')
}

// TestRunGuestReadsEveryLinkFailure checks that the link failures after
// the captured start of stdout are not lost.
func TestRunGuestReadsEveryLinkFailure(t *testing.T) { //nolint:paralleltest // Not parallel: replaces a guest script.
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	saved := posixScripts[opApply]
	t.Cleanup(func() { posixScripts[opApply] = saved })
	const n = 5000
	posixScripts[opApply] = `i=0; while [ $i -lt 5000 ]; do echo "SANDRUN-LINK-FAILED dir/link-$i"; i=$((i+1)); done`
	links := make([]localFile, n)
	for i := range n {
		links[i] = localSymlink(fmt.Sprintf("dir/link-%d", i), "target")
	}
	r, err := c.runGuest(context.Background(), ds, opApply, map[string]string{}, guestScanPaths{links: links})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.stdout) > guestOutputLimit+ChunkSize || len(r.linkFailures) != n || r.outputLost || r.linkFailures[n-1] != "dir/link-4999" {
		t.Fatalf("captured %d bytes, %d link failures, lost %v", len(r.stdout), len(r.linkFailures), r.outputLost)
	}
}

func TestRunGuestRetainsOnlySentMarkerPathsOnce(t *testing.T) { //nolint:paralleltest // Not parallel: replaces a guest script.
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	saved := posixScripts[opApply]
	t.Cleanup(func() { posixScripts[opApply] = saved })
	posixScripts[opApply] = `i=0; while [ $i -lt 2000 ]; do echo "SANDRUN-LINK-FAILED sent\\link"; echo "SANDRUN-LINK-FAILED unknown-$i"; echo "SANDRUN-DELETE-SKIPPED 6f6c642f66696c65"; echo "SANDRUN-DELETE-SKIPPED 6e6f742d73656e74"; i=$((i+1)); done`
	r, err := c.runGuest(context.Background(), ds, opApply, map[string]string{}, guestScanPaths{
		links:    []localFile{localSymlink("sent/link", "target")},
		removals: []string{"old/file"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.linkFailures, []string{"sent/link"}) || !slices.Equal(r.skippedPaths, []string{"old/file"}) || r.outputLost {
		t.Fatalf("retained markers: links %q skipped %q lost %v", r.linkFailures, r.skippedPaths, r.outputLost)
	}
}

// TestWindowsApplyScriptCreatesLinksNatively guards the Windows apply script
// against a return to New-Item -ItemType SymbolicLink, which Windows
// PowerShell 5.1 rejects for a relative target. The Windows fixtures run the
// script itself.
func TestWindowsApplyScriptCreatesLinksNatively(t *testing.T) {
	t.Parallel()
	script := windowsScripts[opApply]
	if strings.Contains(script, "SymbolicLink -Path") || !strings.Contains(script, "[SandRunSymbolicLink]::Create($t, $parts[1])") {
		t.Fatal("the Windows apply script must create links with CreateSymbolicLinkW and the verbatim target")
	}
}

func TestLinkOutcome(t *testing.T) {
	t.Parallel()
	links := []localFile{{rel: "a/l1"}, {rel: "l2"}, {rel: "l3"}}
	failed, warnings := linkOutcome(links, &guestResult{linkFailures: []string{`a\l1`, "a/l1", "not-sent"}})
	if len(failed) != 1 || !failed["a/l1"] || len(warnings) != 1 {
		t.Fatalf("failed %v warnings %q", failed, warnings)
	}
	// Incomplete output: no link counts as created.
	failed, warnings = linkOutcome(links, &guestResult{linkFailures: []string{"l2"}, outputLost: true})
	if len(failed) != 3 || len(warnings) != 3 {
		t.Fatalf("incomplete output: failed %v warnings %q", failed, warnings)
	}
}

func TestLinkOutcomeInSyncManifest(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_WINDOWS)
	ws := ds.GetWorkspacePath()
	dir := newRepo(t, nil, nil, "")
	for name, target := range map[string]string{"link": "target", "リンク": "other"} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}

	// Start with pending links that match the last published manifest. The
	// non-ASCII link fails; its report carries UTF-8 bytes as the Windows
	// guest script writes them, whatever code page the guest console uses.
	body, err := json.Marshal(manifest{
		Version: manifestVersion, PathsValidated: true,
		Files: map[string]manifestEntry{
			"link": localSymlink("link", "target").entry,
			"リンク":  localSymlink("リンク", "other").entry,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string][]byte{
		ws + manifestSuffix:            body,
		ws + pendingUpdatesSuffix:      pathList([]string{"link", "リンク"}, false),
		filepath.Join(ws, "fail-link"): nil,
	} {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Emulate Windows apply and fail the first attempt to recreate the link.
	bin := t.TempDir()
	script := `#!/bin/sh
set -eu
if [ -n "${SANDRUN_SYNC_FORCE-}" ]; then
    mkdir "$SANDRUN_SYNC_LOCK"
elif [ -n "${SANDRUN_SYNC_WORKSPACE-}" ]; then
    test -s "$SANDRUN_SYNC_LINK_LIST"
    ln -s target "$SANDRUN_SYNC_WORKSPACE/link"
    if [ -f "$SANDRUN_SYNC_WORKSPACE/fail-link" ]; then
        rm "$SANDRUN_SYNC_WORKSPACE/fail-link"
        printf 'SANDRUN-LINK-FAILED \343\203\252\343\203\263\343\202\257\n'
    else
        ln -s other "$SANDRUN_SYNC_WORKSPACE/リンク"
    fi
else
    rm -f "$SANDRUN_SYNC_LINK_LIST" "$SANDRUN_SYNC_PENDING_UPDATES"
    rmdir "$SANDRUN_SYNC_LOCK"
fi
`
	if err := os.WriteFile(filepath.Join(bin, "powershell.exe"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	res, err := c.Sync(context.Background(), params)
	if err != nil || res.Uploaded != 1 || !slices.Equal(res.Warnings, []string{"リンク: the guest could not create the symbolic link"}) {
		t.Fatalf("sync with a failed Windows link = %+v, %v", res, err)
	}
	if m := guestManifest(t, ds); len(m.Files) != 1 || m.Files["link"] != localSymlink("link", "target").entry {
		t.Fatalf("manifest after a failed non-ASCII link: %+v", m)
	}
	checkPendingUpdates(t, ws)
	if err := os.Remove(filepath.Join(ws, "link")); err != nil {
		t.Fatal(err)
	}
	res, err = c.Sync(t.Context(), params)
	if err != nil || res == nil || res.Uploaded != 1 || len(res.Warnings) != 0 {
		t.Fatalf("sync after a failed Windows link = %+v, %v", res, err)
	}
	if got := guestManifest(t, ds).Files["リンク"]; got != localSymlink("リンク", "other").entry {
		t.Fatalf("manifest entry after retry = %+v", got)
	}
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

func TestSyncKeepsFilesBelowNewlySkippedDirectory(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ctx := context.Background()
	dir := newRepo(t, map[string]string{
		"sub/a.txt":       "a",
		"sub/deep/c.txt":  "c",
		"sub-other/b.txt": "b",
		"keep.txt":        "keep",
		"gone.txt":        "gone",
	}, nil, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if _, err := c.Sync(ctx, params); err != nil {
		t.Fatal(err)
	}

	// Turn sub into an untracked nested repository that keeps its files.
	git(t, dir, "rm", "-r", "-q", "--cached", "sub")
	git(t, dir, "init", "-q", "--template=", "--object-format=sha1", filepath.Join(dir, "sub"))

	// A sync that changes nothing else leaves the guest and manifest alone.
	res, err := c.Sync(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	if res.Deleted != 0 || res.Uploaded != 0 || !slices.Equal(res.Submodules, []string{"sub"}) {
		t.Fatalf("first sync after skipping = %+v", res)
	}
	if got := readGuest(t, ds, "sub/a.txt"); got != "a" {
		t.Fatalf("sub/a.txt = %q", got)
	}

	// An unrelated change forces manifest publication.
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "sub-other", "b.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err = c.Sync(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	// The files outside the skipped subtree are deleted, including the one
	// in the sibling directory with the common name prefix.
	if res.Deleted != 2 || res.Uploaded != 1 {
		t.Fatalf("second sync = %+v", res)
	}
	for _, rel := range []string{"sub/a.txt", "sub/deep/c.txt"} {
		if _, err := os.Stat(filepath.Join(ds.GetWorkspacePath(), rel)); err != nil {
			t.Fatalf("guest lost %s: %v", rel, err)
		}
	}
	for _, rel := range []string{"gone.txt", "sub-other/b.txt"} {
		if _, err := os.Stat(filepath.Join(ds.GetWorkspacePath(), rel)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("guest kept %s: %v", rel, err)
		}
	}
	m := guestManifest(t, ds)
	for _, rel := range []string{"sub/a.txt", "sub/deep/c.txt", "keep.txt"} {
		if _, ok := m.Files[rel]; !ok {
			t.Fatalf("manifest lost %s: %v", rel, m.Files)
		}
	}
	for _, rel := range []string{"gone.txt", "sub-other/b.txt"} {
		if _, ok := m.Files[rel]; ok {
			t.Fatalf("manifest kept %s", rel)
		}
	}
}

// TestSyncSkipsNestedWorktreesTrackedByOuterIndex covers a nested repository
// and a linked worktree whose files the outer index still tracks. Git lists
// such files as ordinary cached paths without a directory marker.
func TestSyncSkipsNestedWorktreesTrackedByOuterIndex(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ctx := context.Background()
	dir := newRepo(t, map[string]string{
		"keep.txt":        "keep",
		"sub/a.txt":       "a",
		"sub/deep/c.txt":  "c",
		"sub-other/b.txt": "b",
		"wt/tracked.txt":  "tracked",
	}, nil, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)

	// Turn sub into a nested repository while the outer index keeps its files.
	git(t, dir, "init", "-q", "--template=", "--object-format=sha1", filepath.Join(dir, "sub"))

	// Replace wt with a linked worktree of another repository, which has a
	// ".git" file, while the outer index keeps wt/tracked.txt.
	other := newRepo(t, map[string]string{"tracked.txt": "linked"}, nil, "")
	if err := os.RemoveAll(filepath.Join(dir, "wt")); err != nil {
		t.Fatal(err)
	}
	git(t, other, "worktree", "add", "-q", "--detach", filepath.Join(dir, "wt"))
	if info, err := os.Lstat(filepath.Join(dir, "wt", ".git")); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("fixture setup: wt/.git is not a gitfile: %v", err)
	}

	res, err := c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if res.Uploaded != 2 || res.Skipped != 2 || !slices.Equal(res.Submodules, []string{"sub", "wt"}) {
		t.Fatalf("sync = %+v", res)
	}
	if got := readGuest(t, ds, "keep.txt"); got != "keep" {
		t.Fatalf("keep.txt = %q", got)
	}
	if got := readGuest(t, ds, "sub-other/b.txt"); got != "b" {
		t.Fatalf("sub-other/b.txt = %q", got)
	}
	m := guestManifest(t, ds)
	for _, rel := range []string{"sub/a.txt", "sub/deep/c.txt", "wt/tracked.txt", "sub/.git", "wt/.git"} {
		if _, ok := m.Files[rel]; ok {
			t.Fatalf("manifest has nested worktree path %s: %v", rel, m.Files)
		}
		if _, err := os.Lstat(filepath.Join(ds.GetWorkspacePath(), filepath.FromSlash(rel))); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("guest has nested worktree path %s: %v", rel, err)
		}
	}
}

// TestSyncDeletesTrackedPathsBelowSymlinkToNestedWorktree covers a tracked
// directory that a symbolic link replaces. The paths below the link are missing
// locally, also when the link resolves to a nested repository or linked
// worktree: a symbolic link is not the root of a nested worktree.
func TestSyncDeletesTrackedPathsBelowSymlinkToNestedWorktree(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	initRepo := func(t *testing.T, dir, target string) {
		t.Helper()
		git(t, dir, "init", "-q", "--template=", "--object-format=sha1", filepath.Join(dir, filepath.FromSlash(target)))
	}
	for _, tc := range []struct {
		name string
		// tracked is the path below vendor that the outer index tracks.
		tracked string
		// worktree makes a directory below the sync root a Git working tree.
		worktree func(t *testing.T, dir, target string)
		// root is the directory that worktree converts, or "" for none.
		root     string
		uploaded int
	}{
		{name: "nested repository", tracked: "vendor/x.txt", root: "nested", worktree: initRepo, uploaded: 1},
		{name: "linked worktree", tracked: "vendor/x.txt", root: "nested", uploaded: 1, worktree: func(t *testing.T, dir, target string) {
			t.Helper()
			other := newRepo(t, map[string]string{"other.txt": "other"}, nil, "")
			git(t, other, "worktree", "add", "-q", "--force", "--detach", filepath.Join(dir, target))
		}},
		// nested itself is a plain directory here, so sync also uploads
		// nested/n.txt.
		{name: "nested repository below the link", tracked: "vendor/sub/x.txt", root: "nested/sub", worktree: initRepo, uploaded: 2},
		// The link and nested/n.txt.
		{name: "plain directory", tracked: "vendor/x.txt", uploaded: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			requireSymlinks(t)
			c, srv, org := newTestClient(t, "")
			ctx := context.Background()
			dir := newRepo(t, map[string]string{"a.txt": "a", tc.tracked: "x"}, nil, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
			if _, err := c.Sync(ctx, params); err != nil {
				t.Fatal(err)
			}

			if err := os.RemoveAll(filepath.Join(dir, "vendor")); err != nil {
				t.Fatal(err)
			}
			var skipped []string
			if tc.root != "" {
				tc.worktree(t, dir, tc.root)
				skipped = []string{tc.root}
			}
			if err := os.MkdirAll(filepath.Join(dir, "nested"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "nested", "n.txt"), []byte("n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("nested", filepath.Join(dir, "vendor")); err != nil {
				t.Fatal(err)
			}

			// The second and third sync have no further local change.
			for i, want := range []struct{ uploaded, deleted int }{{tc.uploaded, 1}, {0, 0}, {0, 0}} {
				res, err := c.Sync(ctx, params)
				if err != nil {
					t.Fatalf("sync %d: %v", i+1, err)
				}
				if res.Uploaded != want.uploaded || res.Deleted != want.deleted || !slices.Equal(res.Submodules, skipped) {
					t.Fatalf("sync %d = %+v", i+1, res)
				}
				guestLink := filepath.Join(ds.GetWorkspacePath(), "vendor")
				if target, err := os.Readlink(guestLink); err != nil || target != "nested" {
					t.Fatalf("sync %d: guest vendor link = %q, %v", i+1, target, err)
				}
				m := guestManifest(t, ds)
				if _, ok := m.Files[tc.tracked]; ok {
					t.Fatalf("sync %d: manifest kept %s: %v", i+1, tc.tracked, m.Files)
				}
			}
			// Without the link, the guest resolves the tracked path to nothing,
			// so this also covers a file that moved into the link target.
			if _, err := os.Lstat(filepath.Join(ds.GetWorkspacePath(), filepath.FromSlash(tc.tracked))); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("guest kept %s: %v", tc.tracked, err)
			}
		})
	}
}

func TestSyncOmitsLocalFilesBelowCaseAliasedSkippedRoot(t *testing.T) { //nolint:paralleltest // Not parallel: configures a fake PowerShell command on POSIX.
	for _, tc := range []struct {
		name       string
		osys       sandrunv1.GuestOs
		brokenLink bool
		wantFile   bool
	}{
		{name: "Linux", osys: sandrunv1.GuestOs_GUEST_OS_LINUX, wantFile: true},
		{name: "macOS", osys: sandrunv1.GuestOs_GUEST_OS_MACOS},
		{name: "Windows", osys: sandrunv1.GuestOs_GUEST_OS_WINDOWS},
		{name: "macOS skips empty link placeholder", osys: sandrunv1.GuestOs_GUEST_OS_MACOS, brokenLink: true},
		{name: "Windows skips empty link placeholder", osys: sandrunv1.GuestOs_GUEST_OS_WINDOWS, brokenLink: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.osys != sandrunv1.GuestOs_GUEST_OS_WINDOWS {
				needPOSIX(t)
			} else if runtime.GOOS != "windows" {
				// The fake guest starts local processes. On POSIX, stand in
				// for the Windows commands on an empty workspace.
				bin := t.TempDir()
				script := `#!/bin/sh
set -eu
if [ -n "${SANDRUN_SYNC_FORCE-}" ]; then
    mkdir "$SANDRUN_SYNC_LOCK"
elif [ -n "${SANDRUN_SYNC_INSPECT_LIST-}" ] && [ -n "${SANDRUN_SYNC_INSPECT_WORKSPACE-}" ]; then
    awk '{print "absent"}' "$SANDRUN_SYNC_INSPECT_LIST" > "$SANDRUN_SYNC_INSPECT_RESULT"
elif [ -n "${SANDRUN_SYNC_WORKSPACE-}" ]; then
    tar -xf "$SANDRUN_SYNC_ARCHIVE" -C "$SANDRUN_SYNC_WORKSPACE"
else
    rm -f "$SANDRUN_SYNC_ARCHIVE" "$SANDRUN_SYNC_CREATED_RECORD" "$SANDRUN_SYNC_INSPECT_LIST" "$SANDRUN_SYNC_INSPECT_RESULT"
    rmdir "$SANDRUN_SYNC_LOCK"
fi
`
				if err := os.WriteFile(filepath.Join(bin, "powershell.exe"), []byte(script), 0o755); err != nil {
					t.Fatal(err)
				}
				t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			}

			const sibling = "sub-other/b.txt"
			aliased := "sub/a.txt"
			if tc.brokenLink {
				// Git lists this spelling before the skipped gitlink.
				aliased = "SUB/a.txt"
			}
			dir := newRepo(t, map[string]string{aliased: "local", sibling: "sibling"}, nil, "")
			git(t, dir, "update-index", "--add", "--cacheinfo", "160000,0123456789012345678901234567890123456789,Sub")
			if tc.brokenLink {
				oid := strings.TrimSpace(git(t, dir, "rev-parse", ":"+aliased))
				git(t, dir, "update-index", "--cacheinfo", "120000,"+oid+","+aliased)
				git(t, dir, "config", "core.symlinks", "false")
				if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(aliased)), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, tc.osys)

			res, err := c.Sync(t.Context(), SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
			if err != nil {
				t.Fatal(err)
			}
			wantPaths := []string{sibling}
			if tc.wantFile {
				wantPaths = append(wantPaths, aliased)
			}
			if res.Uploaded != len(wantPaths) || res.Deleted != 0 || res.Skipped != 1 || len(res.Warnings) != 0 || !slices.Equal(res.Submodules, []string{"Sub"}) {
				t.Errorf("sync = %+v, want %d uploads and skipped Sub", res, len(wantPaths))
			}
			if got := slices.Sorted(maps.Keys(guestManifest(t, ds).Files)); !slices.Equal(got, wantPaths) {
				t.Errorf("manifest paths = %q, want %q", got, wantPaths)
			}
			if got := readGuest(t, ds, sibling); got != "sibling" {
				t.Errorf("%s = %q, want sibling", sibling, got)
			}
			if tc.wantFile {
				if got := readGuest(t, ds, aliased); got != "local" {
					t.Errorf("%s = %q, want local", aliased, got)
				}
			} else if _, err := os.Lstat(filepath.Join(ds.GetWorkspacePath(), filepath.FromSlash(aliased))); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("guest lookup of %s = %v, want absent", aliased, err)
			}
		})
	}
}

func TestPlanSyncBoundaryOfSkippedDirectory(t *testing.T) {
	t.Parallel()
	entry := manifestEntry{Mode: modeFile, Size: 1}
	old := manifest{Files: map[string]manifestEntry{
		"sub":             entry,
		"sub/a.txt":       entry,
		"sub-other/b.txt": entry,
		"other.txt":       entry,
	}}
	plan, err := planSync(&localList{skipped: []string{"sub"}}, old, nil, sandrunv1.GuestOs_GUEST_OS_LINUX)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"other.txt", "sub-other/b.txt"}; !slices.Equal(plan.deleted, want) {
		t.Fatalf("deleted = %v, want %v", plan.deleted, want)
	}
	if len(plan.kept) != 2 || plan.kept["sub/a.txt"] != entry || plan.kept["sub"] != entry {
		t.Fatalf("kept = %v", plan.kept)
	}
	// The candidate manifest carries the entries and counts them in the size check.
	next, body, err := candidateManifest(&localList{skipped: []string{"sub"}}, plan.kept, plan.keptAmbiguous, 1<<20)
	if err != nil || len(next.Files) != 2 {
		t.Fatalf("candidate = %v, %v", next.Files, err)
	}
	if _, _, err := candidateManifest(&localList{}, plan.kept, plan.keptAmbiguous, int64(len(body))-1); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("size check: %v", err)
	}
}

// TestPlanSyncMatchesSkippedRootsByGuestPathKey checks that a
// case-insensitive guest keeps the manifest entries below a differently spelled
// skipped root, while a Linux guest compares exact spellings.
func TestPlanSyncMatchesSkippedRootsByGuestPathKey(t *testing.T) {
	t.Parallel()
	const linux, macos, windows = sandrunv1.GuestOs_GUEST_OS_LINUX, sandrunv1.GuestOs_GUEST_OS_MACOS, sandrunv1.GuestOs_GUEST_OS_WINDOWS
	paths := []string{"Sub/same.txt", "sub", "sub/a.txt", "SUB/deep/b.txt", "sub-other/c.txt", "caf\u00e9/d.txt"}
	skipped := []string{"Sub", "cafe\u0301"}
	for _, tc := range []struct {
		name string
		osys sandrunv1.GuestOs
		kept []string
	}{
		{name: "Linux", osys: linux, kept: []string{"Sub/same.txt"}},
		{name: "macOS", osys: macos, kept: []string{"SUB/deep/b.txt", "Sub/same.txt", "caf\u00e9/d.txt", "sub", "sub/a.txt"}},
		{name: "Windows", osys: windows, kept: []string{"SUB/deep/b.txt", "Sub/same.txt", "sub", "sub/a.txt"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			old := manifest{PathsValidated: true, Files: map[string]manifestEntry{}}
			for _, rel := range paths {
				old.Files[rel] = manifestEntry{Mode: modeFile, Size: 1}
			}
			plan, err := planSync(&localList{skipped: skipped}, old, nil, tc.osys)
			if err != nil {
				t.Fatal(err)
			}
			if got := slices.Sorted(maps.Keys(plan.kept)); !slices.Equal(got, tc.kept) {
				t.Fatalf("kept = %q, want %q", got, tc.kept)
			}
			var deleted []string
			for _, rel := range slices.Sorted(maps.Keys(old.Files)) {
				if !slices.Contains(tc.kept, rel) {
					deleted = append(deleted, rel)
				}
			}
			if !slices.Equal(plan.deleted, deleted) {
				t.Fatalf("deleted = %q, want %q", plan.deleted, deleted)
			}
		})
	}
}

// TestSyncKeepsFilesBelowCaseAliasedSkippedRoot checks that a macOS guest
// keeps the published files below a skipped root that the local tree spells
// differently, and carries their entries into the next manifest.
func TestSyncKeepsFilesBelowCaseAliasedSkippedRoot(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	dir := newRepo(t, map[string]string{"sub/file.txt": "sub", "sub-other/file.txt": "other", "keep.txt": "keep"}, nil, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_MACOS)
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if _, err := c.Sync(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	published := guestManifest(t, ds).Files["sub/file.txt"]

	git(t, dir, "rm", "-r", "-q", "--cached", "sub", "sub-other")
	if err := os.RemoveAll(filepath.Join(dir, "sub-other")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "sub"), filepath.Join(dir, "Sub")); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "init", "-q", "--template=", "--object-format=sha1", filepath.Join(dir, "Sub"))

	res, err := c.Sync(t.Context(), params)
	if err != nil || res.Deleted != 1 || res.Uploaded != 0 || !slices.Equal(res.Submodules, []string{"Sub"}) {
		t.Fatalf("sync = %+v, %v", res, err)
	}
	if got := readGuest(t, ds, "sub/file.txt"); got != "sub" {
		t.Fatalf("sub/file.txt = %q", got)
	}
	m := guestManifest(t, ds)
	if got := slices.Sorted(maps.Keys(m.Files)); !slices.Equal(got, []string{"keep.txt", "sub/file.txt"}) || m.Files["sub/file.txt"] != published {
		t.Fatalf("manifest = %+v", m.Files)
	}
}

// TestPlanSyncKeepsAmbiguityOfSkippedLegacyEntries checks that the candidate
// manifest only carries the validation marker when no carried entry is
// ambiguous under the previous manifest.
func TestPlanSyncKeepsAmbiguityOfSkippedLegacyEntries(t *testing.T) {
	t.Parallel()
	entry := manifestEntry{Mode: modeFile, Size: 1}
	for _, tc := range []struct {
		name          string
		validated     bool
		skipped       []string
		local         []string
		wantAmbiguous bool
	}{
		{name: "legacy entry below skipped directory", skipped: []string{"sub"}, wantAmbiguous: true},
		{name: "legacy entry that is the skipped path", skipped: []string{"sub/bad-\ufffd.txt"}, wantAmbiguous: true},
		{name: "validated manifest carries the entry", validated: true, skipped: []string{"sub"}},
		{name: "legacy entry outside the skipped directory", skipped: []string{"other"}},
		{name: "legacy entry that the local tree selects", skipped: []string{"other"}, local: []string{"sub/bad-\ufffd.txt"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			old := manifest{PathsValidated: tc.validated, Files: map[string]manifestEntry{
				"sub/bad-\ufffd.txt": entry,
				"sub/ok.txt":         entry,
			}}
			local := &localList{skipped: tc.skipped}
			for _, rel := range tc.local {
				local.files = append(local.files, localFile{rel: rel, entry: entry})
			}
			plan, err := planSync(local, old, nil, sandrunv1.GuestOs_GUEST_OS_LINUX)
			if err != nil {
				t.Fatal(err)
			}
			if plan.keptAmbiguous != tc.wantAmbiguous {
				t.Fatalf("keptAmbiguous = %v, want %v", plan.keptAmbiguous, tc.wantAmbiguous)
			}
			next, _, err := candidateManifest(local, plan.kept, plan.keptAmbiguous, 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			if next.PathsValidated == tc.wantAmbiguous {
				t.Fatalf("PathsValidated = %v with keptAmbiguous = %v", next.PathsValidated, tc.wantAmbiguous)
			}
		})
	}
}

// TestSyncLegacyAmbiguousEntryStaysAmbiguousBelowSkippedDirectory checks
// that publishing a manifest while a directory is skipped does not validate a
// legacy path that contains U+FFFD, so the path is not planned for deletion
// when its directory returns to the local file list.
func TestSyncLegacyAmbiguousEntryStaysAmbiguousBelowSkippedDirectory(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ctx := context.Background()
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	ws := ds.GetWorkspacePath()
	const replacement = "sub/entry-\ufffd.txt"
	dir := newRepo(t, map[string]string{"ok.txt": "ok", "sub/a.txt": "a"}, nil, "")
	if err := os.MkdirAll(filepath.Join(ws, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	entries := map[string]manifestEntry{}
	for name, contents := range map[string]string{"ok.txt": "ok", "sub/a.txt": "a", replacement: "guest created"} {
		if err := os.WriteFile(filepath.Join(ws, name), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(contents))
		entries[name] = manifestEntry{Size: int64(len(contents)), SHA256: hex.EncodeToString(sum[:]), Mode: modeFile}
	}
	// A manifest from an older client has no validation marker.
	body, err := json.Marshal(manifest{Version: manifestVersion, Files: entries})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ws+manifestSuffix, body, 0o644); err != nil {
		t.Fatal(err)
	}
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}

	// Skip sub and force a publication with an unrelated change.
	git(t, dir, "rm", "-r", "-q", "--cached", "sub")
	git(t, dir, "init", "-q", "--template=", "--object-format=sha1", filepath.Join(dir, "sub"))
	if err := os.WriteFile(filepath.Join(dir, "ok.txt"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := c.Sync(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	if res.Uploaded != 1 || res.Deleted != 0 || len(res.Warnings) != 0 {
		t.Fatalf("sync while sub is skipped = %+v", res)
	}
	m := guestManifest(t, ds)
	if m.PathsValidated || m.Files[replacement].Mode != modeFile || m.Files["sub/a.txt"].Mode != modeFile {
		t.Fatalf("the published manifest must stay unvalidated and carry the entries: %+v", m)
	}

	// Select sub again without the ambiguous path.
	if err := os.RemoveAll(filepath.Join(dir, "sub", ".git")); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "sub")
	res, err = c.Sync(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	if res.Deleted != 0 || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], strconv.Quote(replacement)) {
		t.Fatalf("the returning ambiguous path must warn and not count as deleted: %+v", res)
	}
	if got := readGuest(t, ds, replacement); got != "guest created" {
		t.Fatalf("guest file = %q", got)
	}
	m = guestManifest(t, ds)
	if _, ok := m.Files[replacement]; ok || !m.PathsValidated {
		t.Fatalf("the warning must drop the entry and validate the manifest: %+v", m)
	}
}

// errCountingContext reports a caller error from Err once it has been called
// more than liveCalls times. It makes the caller's cancellation or deadline
// land after a chosen number of context checks, without timing.
type errCountingContext struct {
	context.Context
	liveCalls int
	err       error
	calls     int
}

func (c *errCountingContext) Err() error {
	c.calls++
	if c.calls > c.liveCalls {
		return c.err
	}
	return nil
}

func TestListLocalFilesCallerContextWinsOverFileError(t *testing.T) {
	t.Parallel()
	dir := newRepo(t, map[string]string{"tracked.txt": "tracked"}, nil, "")

	// A closed root makes every lookup fail with a local filesystem error.
	closedRoot := func(t *testing.T) *os.Root {
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := root.Close(); err != nil {
			t.Fatal(err)
		}
		return root
	}

	// Count the context checks up to the file's lookup. A tracked file that
	// is missing on disk is skipped without reading it, so a scan of it makes
	// exactly those checks, the last at the top of the file's iteration.
	if err := os.Remove(filepath.Join(dir, "tracked.txt")); err != nil {
		t.Fatal(err)
	}
	counting := &errCountingContext{Context: t.Context(), liveCalls: 1 << 30}
	if list, err := listLocalFiles(counting, openTestSyncRoot(t, dir), sandrunv1.GuestOs_GUEST_OS_LINUX); err != nil || len(list.files) != 0 {
		t.Fatalf("scan with a missing file = (%+v, %v), want no files", list, err)
	}
	liveCalls := counting.calls

	t.Run("live context keeps the file error", func(t *testing.T) {
		_, err := listLocalFiles(t.Context(), closedRoot(t), sandrunv1.GuestOs_GUEST_OS_LINUX)
		if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("listLocalFiles error = %v, want the filesystem error", err)
		}
	})

	for _, want := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(want.Error(), func(t *testing.T) {
			ctx := &errCountingContext{Context: t.Context(), liveCalls: liveCalls, err: want}
			list, err := listLocalFiles(ctx, closedRoot(t), sandrunv1.GuestOs_GUEST_OS_LINUX)
			if list != nil || err != want {
				t.Fatalf("listLocalFiles = (%+v, %v), want (nil, %v)", list, err, want)
			}
		})
	}
}
