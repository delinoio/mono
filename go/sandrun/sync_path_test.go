// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"unicode/utf8"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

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

func TestSyncIgnoresUnvalidatedManifest(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	for _, scenario := range []struct {
		name              string
		localHasPath      bool
		clearMarkerOnLock bool
	}{
		{name: "rebuild from local files"},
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
			for name, contents := range map[string]string{"ok.txt": "ok", replacement: "guest created"} {
				if err := os.WriteFile(filepath.Join(ws, name), []byte(contents), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			// Some filesystems reject non-UTF-8 names. Only the raw file check needs one.
			rawErr := os.WriteFile(filepath.Join(ws, raw), []byte("old local"), 0o644)
			if rawErr != nil && !errors.Is(rawErr, fs.ErrInvalid) && !errors.Is(rawErr, fs.ErrNotExist) && !errors.Is(rawErr, syscall.EILSEQ) {
				t.Fatal(rawErr)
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
			rec := &tempListRecorder{DevSessionServiceClient: c.devSessions, acknowledged: map[string]int64{}}
			c.devSessions = rec
			res, err := c.Sync(ctx, params)
			if err != nil {
				t.Fatal(err)
			}
			archive, inspect := rec.acknowledged[".tar"], rec.acknowledged[".inspect"]
			if archive == 0 || inspect == 0 || res.BytesSent != archive+inspect {
				t.Fatalf("BytesSent = %d, want %d archive + %d inspect", res.BytesSent, archive, inspect)
			}
			next := guestManifest(t, ds)
			if !next.PathsValidated || next.Version != manifestVersion || next.Files["ok.txt"] != m.Files["ok.txt"] {
				t.Fatalf("updated manifest = %+v", next)
			}
			if res.Deleted != 0 || res.Skipped != 0 || readGuest(t, ds, "ok.txt") != "ok" {
				t.Fatalf("sync must reupload ok.txt without deleting or skipping files: %+v", res)
			}
			if rawErr == nil && readGuest(t, ds, raw) != "old local" {
				t.Fatal("sync must preserve the raw-byte guest file")
			}
			if scenario.localHasPath {
				if res.Uploaded != 2 || len(res.Warnings) != 0 || next.Files[replacement].Mode != modeFile ||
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
			if res.Uploaded != 1 || len(res.Warnings) != 0 || len(next.Files) != 1 ||
				readGuest(t, ds, replacement) != "guest created" {
				t.Fatalf("sync must preserve the guest file and rebuild the manifest: %+v, manifest %+v", res, next)
			}
			res, err = c.Sync(ctx, params)
			if err != nil || res.Uploaded != 0 || res.Deleted != 0 || res.Skipped != 1 || len(res.Warnings) != 0 {
				t.Fatalf("unchanged sync after dropping the stale entry = %+v, %v", res, err)
			}
		})
	}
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
