// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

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
