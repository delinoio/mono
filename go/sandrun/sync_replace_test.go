// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"context"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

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
