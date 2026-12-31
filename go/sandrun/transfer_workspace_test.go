// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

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
