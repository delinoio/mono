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
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unsafe"

	"connectrpc.com/connect"
	"golang.org/x/sys/windows"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func holdWithoutDeleteSharing(t *testing.T, path string) *os.File {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("hold %s open: %v", path, err)
	}
	file := os.NewFile(uintptr(handle), path)
	t.Cleanup(func() { _ = file.Close() })
	return file
}

// runFixture runs a fixture child under the shared deadline. A timeout fails
// the test right away with the operation and the output captured so far, before
// the caller checks the exit code. Fatal runs the registered cleanups, so a
// handle that the test holds open is closed even when the child stalls.
func runFixture(t *testing.T, operation string, build func(ctx context.Context) *exec.Cmd) fixtureResult {
	t.Helper()
	res := runFixtureCommand(t.Context(), fixtureCommandTimeout, fixtureCommandWaitDelay, build)
	if res.TimedOut {
		t.Fatal(fixtureTimeoutError(operation, fixtureCommandTimeout, res))
	}
	return res
}

// requireWindowsSymlinks skips the test only when this host denies symbolic
// link creation with ERROR_PRIVILEGE_NOT_HELD. It probes with an independent
// os.Symlink call in a scratch directory on the fixture volume, not with the
// guest apply command, so a guest apply error cannot hide behind the skip.
// Any other probe error fails the test. Pass each link kind (true for a
// directory link) that the test creates.
func requireWindowsSymlinks(t *testing.T, directoryKinds ...bool) {
	t.Helper()
	denied, err := probeSymlinkCreation(t.TempDir(), os.Symlink, func(err error) bool {
		return errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD)
	}, directoryKinds...)
	if err != nil {
		t.Fatal(err)
	}
	if denied != nil {
		t.Skipf("this host denies symbolic link creation: %v", denied)
	}
}

func requireRemoved(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s should be removed, stat returned %v", path, err)
	}
}

func TestWindowsGuestSyncRetryFileToDirectory(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	const osys = sandrunv1.GuestOs_GUEST_OS_WINDOWS
	inherited := filepath.Join(t.TempDir(), "inherited-list")
	writeWindowsFixtureFile(t, inherited)
	t.Setenv(guestEnvAliasReplace, inherited)
	t.Run("exact", func(t *testing.T) {
		testSyncRetryFileToDirectory(t, osys, "top/-a with [space]", "top/-a with [space]", createWindowsJunction, nil)
	})
	t.Run("case-insensitive", func(t *testing.T) {
		testSyncRetryFileToDirectory(t, osys, "Assets", "assets", createWindowsJunction, func(t *testing.T, ws string) {
			probeWindowsCaseLookup(t, ws, false)
		})
	})
	t.Run("case-sensitive", func(t *testing.T) {
		testSyncRetryFileToDirectory(t, osys, "Assets", "assets", createWindowsJunction, enableWindowsCaseSensitiveLookup)
	})
	if got, err := os.ReadFile(inherited); err != nil || string(got) != "fixture" {
		t.Fatalf("sync touched the inherited alias replacement list: %q, %v", got, err)
	}
}

func createWindowsJunction(t *testing.T, link, target string) {
	t.Helper()
	// A junction is a directory reparse point and needs no symlink privilege.
	const script = `$ErrorActionPreference = 'Stop'
$parent = [System.IO.Path]::GetDirectoryName($env:SANDRUN_TEST_LINK)
$name = [System.IO.Path]::GetFileName($env:SANDRUN_TEST_LINK)
New-Item -ItemType Junction -Path $parent -Name $name -Value $env:SANDRUN_TEST_TARGET | Out-Null`
	res := runFixture(t, "create junction "+link, func(ctx context.Context) *exec.Cmd {
		cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-EncodedCommand", encodePowerShell(script))
		cmd.Env = append(os.Environ(), "SANDRUN_TEST_LINK="+link, "SANDRUN_TEST_TARGET="+target)
		return cmd
	})
	if res.Err != nil {
		t.Fatalf("create junction: %v: %s", res.Err, res.Output)
	}
}

func TestWindowsGuestSyncDirectoryAliasReplacement(t *testing.T) {
	t.Parallel()
	const osys = sandrunv1.GuestOs_GUEST_OS_WINDOWS
	t.Run("default", func(t *testing.T) {
		testSyncDirectoryAliasReplacement(t, osys, "Assets", "assets", nil)
	})
	t.Run("exact", func(t *testing.T) {
		testSyncDirectoryAliasReplacement(t, osys, "Assets", "Assets", nil)
	})
	t.Run("case-sensitive", func(t *testing.T) {
		testSyncDirectoryAliasReplacement(t, osys, "Assets", "assets", enableWindowsCaseSensitiveLookup)
	})
}

func enableWindowsCaseSensitiveLookup(t *testing.T, workspace string) {
	t.Helper()
	// A timeout fails the test. Only an error from fsutil itself skips it.
	res := runFixture(t, "enable case-sensitive lookup on "+workspace, func(ctx context.Context) *exec.Cmd {
		return exec.CommandContext(ctx, "fsutil.exe", "file", "setCaseSensitiveInfo", workspace, "enable")
	})
	if res.Err != nil {
		t.Skipf("enable case-sensitive NTFS lookup: %v: %s", res.Err, res.Output)
	}
	probeWindowsCaseLookup(t, workspace, true)
}

func probeWindowsCaseLookup(t *testing.T, workspace string, wantDistinct bool) {
	t.Helper()
	probe := filepath.Join(workspace, "Probe")
	if err := os.Mkdir(probe, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(filepath.Join(workspace, "probe"))
	if wantDistinct && !errors.Is(err, os.ErrNotExist) || !wantDistinct && err != nil {
		t.Fatalf("lookup with a different spelling returned %v, want distinct paths = %t", err, wantDistinct)
	}
	if err := os.Remove(probe); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsGuestSyncListPaths(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		paths []string
	}{
		{"single deletion", []string{"\ufeffnote.txt"}},
		{"U+FEFF first and later", []string{"\ufefffirst.txt", "\ufefflater.txt"}},
		{"ordinary first", []string{"plain.txt", "\ufefflater.txt"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_WINDOWS)
			ws := ds.GetWorkspacePath()
			dir := newRepo(t, nil, nil, "")
			// Seed an already synced workspace. A Windows tar.exe that cannot
			// decode a Unicode PAX path would otherwise block the deletion test.
			before := manifest{Version: manifestVersion, PathsValidated: true, Files: map[string]manifestEntry{}}
			for _, path := range tc.paths {
				writeWindowsFixtureFile(t, filepath.Join(ws, path))
				before.Files[path] = manifestEntry{Mode: modeFile}
			}
			writeWindowsFixtureFile(t, filepath.Join(ws, "note.txt"))
			body, err := json.Marshal(before)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(guestSibling(ds, manifestSuffix), body, 0o644); err != nil {
				t.Fatal(err)
			}

			p := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
			res, err := c.Sync(t.Context(), p)
			if err != nil || res.Deleted != len(tc.paths) || res.Uploaded != 0 {
				t.Fatalf("deletion sync = %+v, %v", res, err)
			}
			for _, path := range tc.paths {
				requireRemoved(t, filepath.Join(ws, path))
			}
			readGuest(t, ds, "note.txt")
			if files := guestManifest(t, ds).Files; len(files) != 0 {
				t.Fatalf("manifest contains deleted paths: %+v", files)
			}
		})
	}
}

func TestWindowsGuestApplyReplacementAndPruneListPaths(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, first string }{
		{"U+FEFF first", "\ufefffirst"},
		{"ordinary first", "plain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := t.TempDir()
			var replacements, aliases, prunes, aliasPrunes []string
			for _, prefix := range []string{tc.first, "\ufefflater"} {
				config, prune := prefix+"-config", prefix+"-prune"
				alias := prefix + "-alias"
				aliases = append(aliases, alias, strings.ToUpper(alias))
				aliasPrune := prefix + "-alias-prune"
				aliasPrunes = append(aliasPrunes, aliasPrune, strings.ToUpper(aliasPrune), aliasPrune)
				replacements = append(replacements, config)
				prunes = append(prunes, prune)
				writeWindowsFixtureFile(t, filepath.Join(ws, config))
				writeWindowsFixtureFile(t, filepath.Join(ws, alias))
				for _, name := range []string{prune, aliasPrune} {
					if err := os.Mkdir(filepath.Join(ws, name), 0o755); err != nil {
						t.Fatal(err)
					}
				}
			}
			lists := map[string][]byte{
				guestEnvReplaceFiles: pathList(replacements, true),
				guestEnvAliasReplace: pathList(aliases, true),
				guestEnvPrunes:       pathList(prunes, true),
				guestEnvAliasPrunes:  pathList(aliasPrunes, true),
			}
			applyWindowsSyncLists(t, ws, lists)
			for _, path := range prunes {
				requireRemoved(t, filepath.Join(ws, path))
			}
			for i := 0; i < len(aliasPrunes); i += 3 {
				requireRemoved(t, filepath.Join(ws, aliasPrunes[i]))
			}
			for i := 0; i < len(aliases); i += 2 {
				replacements = append(replacements, aliases[i])
			}
			for _, path := range replacements {
				// Materialize the directory that an intervening extraction
				// would create before the manifest write fails.
				if err := os.Mkdir(filepath.Join(ws, path), 0o755); err != nil {
					t.Fatalf("replacement did not remove %q: %v", path, err)
				}
				writeWindowsFixtureFile(t, filepath.Join(ws, path, "guest.txt"))
			}
			applyWindowsSyncLists(t, ws, lists)
			for _, path := range replacements {
				if got, err := os.ReadFile(filepath.Join(ws, path, "guest.txt")); err != nil || string(got) != "fixture" {
					t.Errorf("file under %q after retry = %q, %v", path, got, err)
				}
			}
		})
	}
}

func TestWindowsGuestApplyInvalidAliasReplacementRecords(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		paths []string
	}{
		{"odd path count", []string{"Assets", "assets", "Other"}},
		{"empty incoming path", []string{"Assets", "assets", "Other", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := t.TempDir()
			former := filepath.Join(ws, "Assets")
			writeWindowsFixtureFile(t, former)
			out, err := runWindowsSyncLists(t, ws, map[string][]byte{
				guestEnvAliasReplace: pathList(tc.paths, true),
			})
			if err == nil || !bytes.Contains(out, []byte("Incomplete sync alias replacement record")) {
				t.Fatalf("invalid replacement records: %v: %s", err, out)
			}
			if got, err := os.ReadFile(former); err != nil || string(got) != "fixture" {
				t.Fatalf("invalid list touched the former file: %q, %v", got, err)
			}
		})
	}
}

func TestWindowsGuestSyncReplaysRevertedSymlinkUpdate(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	target := filepath.Join(ws, "target.txt")
	writeWindowsFixtureFile(t, target)
	const link = "probe-link"
	requireWindowsSymlinks(t, false)
	// The replay fixture creates its links through guest apply. After the
	// independent probe, a link failure there fails the test.
	out := applyWindowsSyncLists(t, ws, map[string][]byte{
		guestEnvLinks: windowsLinkList([]localFile{localSymlink(link, target)}),
	})
	if err := linkApplyFailure(out, link, target); err != nil {
		t.Fatal(err)
	}
	testSyncReplaysRevertedSymlinkUpdate(t, sandrunv1.GuestOs_GUEST_OS_WINDOWS, false)
}

func TestWindowsGuestApplyLinkListPaths(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, first string }{
		{"U+FEFF first", "\ufefffirst"},
		{"ordinary first", "plain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := t.TempDir()
			target := filepath.Join(ws, "target.txt")
			writeWindowsFixtureFile(t, target)
			names := []string{tc.first, "\ufefflater"}
			links := make([]localFile, 0, len(names))
			for _, name := range names {
				// Apply removes this exact file before it attempts the link.
				// The removal is observable even without symlink privilege.
				writeWindowsFixtureFile(t, filepath.Join(ws, name))
				links = append(links, localSymlink(name, target))
			}
			out := applyWindowsSyncLists(t, ws, map[string][]byte{guestEnvLinks: windowsLinkList(links)})
			failed := 0
			for _, name := range names {
				got, err := os.Readlink(filepath.Join(ws, name))
				switch {
				case errors.Is(err, os.ErrNotExist):
					failed++
				case err != nil || got != target:
					t.Errorf("guest link %q target = %q, %v, want %q", name, got, err, target)
				}
			}
			if reported := bytes.Count(out, []byte("SANDRUN-LINK-FAILED ")); reported != failed {
				t.Fatalf("found %d link failure diagnostics for %d absent paths: %s", reported, failed, out)
			}
			t.Logf("created %d symbolic links and reported %d failures after removing the original paths", len(names)-failed, failed)
		})
	}
}

// TestWindowsGuestApplyKeepsRelativeLinkTargets checks that apply creates a
// link whose target is relative to the link's parent directory and keeps that
// target as written. Windows PowerShell 5.1 rejects a relative target in
// New-Item -ItemType SymbolicLink. The test skips only when an independent
// probe finds that the host denies symbolic link creation. A link failure that
// guest apply reports after the probe succeeded fails the test.
func TestWindowsGuestApplyKeepsRelativeLinkTargets(t *testing.T) {
	t.Parallel()
	requireWindowsSymlinks(t, false, true)
	ws := t.TempDir()
	writeWindowsFixtureFile(t, filepath.Join(ws, "target.txt"))
	if err := os.MkdirAll(filepath.Join(ws, "dir", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeWindowsFixtureFile(t, filepath.Join(ws, "dir", "inner.txt"))
	for _, tc := range []struct {
		link, target string
		isDir        bool
	}{
		{"sibling-link", "target.txt", false},
		{"dir/sub/up-link", "../../target.txt", false},
		{"dir-link", "dir", true},
		{"dir/sub/dir-up-link", "..", true},
		{"nested/new/link", "../../target.txt", false},
	} {
		out := applyWindowsSyncLists(t, ws, map[string][]byte{
			guestEnvLinks: windowsLinkList([]localFile{localSymlink(tc.link, tc.target)}),
		})
		if err := linkApplyFailure(out, tc.link, tc.target); err != nil {
			// Keep checking the other cases; their links were created.
			t.Error(err)
			continue
		}
		path := filepath.Join(ws, filepath.FromSlash(tc.link))
		wantTarget := filepath.FromSlash(tc.target)
		if got, err := os.Readlink(path); err != nil || got != wantTarget {
			t.Errorf("link %q target = %q, %v, want the relative target %q", tc.link, got, err, wantTarget)
		}
		info, err := os.Stat(path)
		if err != nil || info.IsDir() != tc.isDir {
			t.Errorf("link %q resolves to %v, %v, want directory = %t", tc.link, info, err, tc.isDir)
		}
	}
	if got, err := os.ReadFile(filepath.Join(ws, "dir", "sub", "up-link")); err != nil || string(got) != "fixture" {
		t.Errorf("read through the relative link = %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(ws, "dir-link", "inner.txt")); err != nil || string(got) != "fixture" {
		t.Errorf("read through the directory link = %q, %v", got, err)
	}
}

// TestWindowsGuestApplyTypesLinkChains lists every link before the link that
// it names, so each head of a chain to a directory is created while its target
// does not exist yet. The SDK sorts the list by path, which gives this order.
func TestWindowsGuestApplyTypesLinkChains(t *testing.T) {
	t.Parallel()
	requireWindowsSymlinks(t, false, true)
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, "dir", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeWindowsFixtureFile(t, filepath.Join(ws, "dir", "data"))
	writeWindowsFixtureFile(t, filepath.Join(ws, "dir", "sub", "data"))
	writeWindowsFixtureFile(t, filepath.Join(ws, "file.txt"))
	cases := []struct {
		link, target string
		isDir        bool
		// read is a path below the link that must be readable.
		read string
	}{
		{"a", "b", true, "data"},
		{"b", "y", true, "data"},
		{"c", "z/sub", true, "data"},
		{"direct-dir", "dir", true, "data"},
		{"direct-file", "file.txt", false, ""},
		{"file-chain", "y-file", false, ""},
		{"nested/a", "../z", true, "data"},
		{"y", "z", true, "data"},
		{"y-file", "file.txt", false, ""},
		{"z", "dir", true, "data"},
	}
	links := []localFile{localSymlink("dangling", "missing"), localSymlink("loop-a", "loop-b"), localSymlink("loop-b", "loop-a")}
	for _, tc := range cases {
		links = append(links, localSymlink(tc.link, tc.target))
	}
	slices.SortFunc(links, func(a, b localFile) int { return strings.Compare(a.rel, b.rel) })
	out := applyWindowsSyncLists(t, ws, map[string][]byte{guestEnvLinks: windowsLinkList(links)})
	if bytes.Contains(out, []byte(linkFailedPrefix)) {
		t.Fatalf("apply reported a link failure: %s", out)
	}
	for _, l := range links {
		if got, err := os.Readlink(filepath.Join(ws, filepath.FromSlash(l.rel))); err != nil || got != filepath.FromSlash(l.target) {
			t.Errorf("link %q target = %q, %v, want %q", l.rel, got, err, filepath.FromSlash(l.target))
		}
	}
	for _, tc := range cases {
		path := filepath.Join(ws, filepath.FromSlash(tc.link))
		if got := windowsDirectoryEntry(t, path); got != tc.isDir {
			t.Errorf("link %q has the directory type = %t, want %t", tc.link, got, tc.isDir)
		}
		content := filepath.Join(path, tc.read)
		if got, err := os.ReadFile(content); err != nil || string(got) != "fixture" {
			t.Errorf("read through link %q = %q, %v", tc.link, got, err)
		}
		// A file link to a directory can still open a path below it, but
		// Windows cannot list it.
		if tc.isDir {
			if _, err := os.ReadDir(path); err != nil {
				t.Errorf("list the directory through link %q: %v", tc.link, err)
			}
		}
	}
	if windowsDirectoryEntry(t, filepath.Join(ws, "dangling")) {
		t.Error("the dangling link should stay a file link")
	}
}

// TestWindowsGuestApplyReportsLinksToFailedLinks makes one link of a chain
// fail with a regular file in place of its parent directory. Apply cannot tell
// the type of the links that name it, so it removes and reports them for the
// next sync. A dangling link that does not name a failed link stays.
func TestWindowsGuestApplyReportsLinksToFailedLinks(t *testing.T) {
	t.Parallel()
	requireWindowsSymlinks(t, false, true)
	ws := t.TempDir()
	writeWindowsFixtureFile(t, filepath.Join(ws, "blocked"))
	out := applyWindowsSyncLists(t, ws, map[string][]byte{guestEnvLinks: windowsLinkList([]localFile{
		localSymlink("a", "b"),
		localSymlink("b", "blocked/z"),
		localSymlink("below", "blocked/z/sub"),
		localSymlink("blocked/z", "../dir"),
		localSymlink("dangling", "blocked/zz"),
	})})
	var scan linkFailureScan
	scan.write(out)
	scan.end()
	slices.Sort(scan.paths)
	want := []string{"a", "b", "below", `blocked\z`}
	if !slices.Equal(scan.paths, want) {
		t.Fatalf("reported links = %q, want %q: %s", scan.paths, want, out)
	}
	for _, name := range []string{"a", "b", "below"} {
		if _, err := os.Lstat(filepath.Join(ws, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("reported link %q should be removed, lstat returned %v", name, err)
		}
	}
	if got, err := os.Readlink(filepath.Join(ws, "dangling")); err != nil || got != `blocked\zz` {
		t.Errorf("dangling link = %q, %v", got, err)
	}
}

// windowsDirectoryEntry reports whether the entry at path itself, without
// following it, has the directory attribute.
func windowsDirectoryEntry(t *testing.T, path string) bool {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return isDirectorySymlink(info)
}

// TestWindowsGuestApplyReportsNonASCIILinkFailure checks that the failure
// record carries the path as UTF-8 bytes without a BOM, whatever code page the
// console uses. A file in place of the parent directory makes the link fail
// without depending on symbolic link privilege.
func TestWindowsGuestApplyReportsNonASCIILinkFailure(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	writeWindowsFixtureFile(t, filepath.Join(ws, "ファイル"))
	out := applyWindowsSyncLists(t, ws, map[string][]byte{
		guestEnvLinks: windowsLinkList([]localFile{localSymlink("ファイル/リンク", "target")}),
	})
	want := []byte("SANDRUN-LINK-FAILED ファイル\\リンク\n")
	if !bytes.Contains(bytes.ReplaceAll(out, []byte("\r\n"), []byte("\n")), want) || bytes.HasPrefix(out, []byte("\xef\xbb\xbf")) {
		t.Fatalf("link failure output = % x, want UTF-8 %q without a BOM", out, want)
	}
}

// TestWindowsGuestApplyLinkFailureNamesLinkAndTarget puts a regular file where
// the nested link's parent directory belongs. On a host that creates symbolic
// links, the guest apply failure that follows must name the link and target.
func TestWindowsGuestApplyLinkFailureNamesLinkAndTarget(t *testing.T) {
	t.Parallel()
	requireWindowsSymlinks(t, false)
	ws := t.TempDir()
	writeWindowsFixtureFile(t, filepath.Join(ws, "target.txt"))
	writeWindowsFixtureFile(t, filepath.Join(ws, "nested"))
	const link, target = "nested/new/link", "../../target.txt"
	out := applyWindowsSyncLists(t, ws, map[string][]byte{
		guestEnvLinks: windowsLinkList([]localFile{localSymlink(link, target)}),
	})
	err := linkApplyFailure(out, link, target)
	if err == nil || !strings.Contains(err.Error(), link) || !strings.Contains(err.Error(), target) {
		t.Fatalf("link failure = %v, want an error that names %q and %q", err, link, target)
	}
}

// TestWindowsGuestSyncKeepsFilesOutsideWorkspace seeds each guest metadata
// store with a path that has no slash-separated ".." element but that Windows
// resolves outside the workspace. An invalid manifest entry is ignored. An
// invalid pending update list or created-file record stops the sync.
func TestWindowsGuestSyncKeepsFilesOutsideWorkspace(t *testing.T) {
	t.Parallel()
	digest := sha256.Sum256([]byte("fixture"))
	for _, escape := range []string{`..\outside.txt`, `missing/..\..\outside.txt`} {
		for _, store := range []string{"manifest", "pending update list", "created-file record"} {
			t.Run(store+" "+escape, func(t *testing.T) {
				c, srv, org := newTestClient(t, "")
				ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_WINDOWS)
				ws := ds.GetWorkspacePath()
				outside := filepath.Join(filepath.Dir(ws), "outside.txt")
				writeWindowsFixtureFile(t, outside)
				writeWindowsFixtureFile(t, filepath.Join(ws, "managed.txt"))

				files := map[string]manifestEntry{"managed.txt": {Mode: modeFile}}
				if store == "manifest" {
					files[escape] = manifestEntry{Mode: modeFile}
				}
				body, err := json.Marshal(manifest{Version: manifestVersion, PathsValidated: true, Files: files})
				if err != nil {
					t.Fatal(err)
				}
				seeds := map[string][]byte{manifestSuffix: body}
				switch store {
				case "pending update list":
					seeds[pendingUpdatesSuffix] = []byte(escape + "\x00")
				case "created-file record":
					seeds[createdFilesSuffix] = []byte(escape + "\x00" + hex.EncodeToString(digest[:]) + "\x00")
				}
				for suffix, data := range seeds {
					if err := os.WriteFile(guestSibling(ds, suffix), data, 0o644); err != nil {
						t.Fatal(err)
					}
				}

				res, err := c.Sync(t.Context(), SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: newRepo(t, nil, nil, "")})
				if got, readErr := os.ReadFile(outside); readErr != nil || string(got) != "fixture" {
					t.Errorf("file outside the workspace = %q, %v; sync = %+v, %v", got, readErr, res, err)
				}
				if store == "manifest" {
					if err != nil || res.Deleted != 1 {
						t.Fatalf("sync = %+v, %v, want one managed deletion", res, err)
					}
					requireRemoved(t, filepath.Join(ws, "managed.txt"))
					if files := guestManifest(t, ds).Files; len(files) != 0 {
						t.Errorf("manifest keeps entries: %+v", files)
					}
					return
				}
				if connect.CodeOf(err) != connect.CodeFailedPrecondition {
					t.Fatalf("sync = %+v, %v, want failed_precondition", res, err)
				}
				readGuest(t, ds, "managed.txt")
				if _, err := os.Stat(ws + lockSuffix); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("sync lock should be released, stat returned %v", err)
				}
			})
		}
	}
}

// TestWindowsGuestApplyKeepsRemovalsInsideTheWorkspace runs the apply command
// on every removal list with paths below junctions that leave the workspace,
// including paths of MAX_PATH (260) or more characters.
func TestWindowsGuestApplyKeepsRemovalsInsideTheWorkspace(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	ws, outside, pruned := filepath.Join(root, "work"), filepath.Join(root, "outside"), filepath.Join(root, "pruned")
	long := strings.Repeat("d", 150) + "/" + strings.Repeat("f", 150)
	writeFiles(t, outside, map[string]string{
		"strict": "o", "replace": "o", "alias": "o", "nested": "o", "\u00fc [x]": "o", long: "o",
	})
	writeFiles(t, ws, map[string]string{"real/strict": "r", "real/replace": "r", "real/alias": "r"})
	outsideDirs := []string{"empty", "aliasDir", "replacedDir", "empty2", "aliasPrune"}
	for _, name := range outsideDirs {
		if err := os.Mkdir(filepath.Join(outside, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{filepath.Join(ws, "a"), filepath.Join(ws, "realEmpty"), pruned} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A junction directly below the workspace, one below a real directory, one
	// below a linked parent and two that are themselves the removed entries.
	createWindowsJunction(t, filepath.Join(ws, "data"), outside)
	createWindowsJunction(t, filepath.Join(ws, "a", "nested"), outside)
	createWindowsJunction(t, filepath.Join(outside, "sublink"), pruned)
	createWindowsJunction(t, filepath.Join(ws, "pruneLink"), pruned)
	createWindowsJunction(t, filepath.Join(ws, "replaceLink"), pruned)

	out := applyWindowsSyncLists(t, ws, map[string][]byte{
		guestEnvDeletes: pathList([]string{
			"real/strict", "data/strict", "a/nested/nested", "data/\u00fc [x]", "data/" + long, "data/missing",
		}, true),
		guestEnvAliasReplace: pathList([]string{
			"real/alias", "incoming", "data/alias", "data/ALIAS", "data/aliasDir", "data/ALIASDIR",
		}, true),
		guestEnvReplaceFiles: pathList([]string{
			"real/replace", "replaceLink", "data/replace", "data/replacedDir", "data/sublink",
		}, true),
		guestEnvPrunes:      pathList([]string{"realEmpty", "pruneLink", "data/empty", "a/nested/empty2"}, true),
		guestEnvAliasPrunes: pathList([]string{"real", "./real", "data/aliasPrune"}, true),
	})

	for _, name := range []string{"strict", "replace", "alias", "nested", "\u00fc [x]", long} {
		checkFileContent(t, filepath.Join(outside, filepath.FromSlash(name)), "o")
	}
	for _, name := range append(outsideDirs, "sublink") {
		if _, err := os.Lstat(filepath.Join(outside, name)); err != nil {
			t.Errorf("outside entry %s: %v", name, err)
		}
	}
	// Pruning keeps a junction, and replacing a junction unlinks it only.
	if _, err := os.Lstat(filepath.Join(ws, "pruneLink")); err != nil {
		t.Errorf("pruning should keep a junction: %v", err)
	}
	if _, err := os.Stat(pruned); err != nil {
		t.Errorf("junction target: %v", err)
	}
	for _, name := range []string{"real/strict", "real/replace", "real/alias", "realEmpty", "replaceLink"} {
		if _, err := os.Lstat(filepath.Join(ws, filepath.FromSlash(name))); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("in-workspace entry %s should be removed: %v", name, err)
		}
	}
	var scan linkFailureScan
	scan.write(out)
	scan.end()
	want := []string{
		"data/strict", "a/nested/nested", "data/\u00fc [x]", "data/" + long,
		"data/alias", "data/aliasDir", "data/replace", "data/sublink",
	}
	slices.Sort(want)
	slices.Sort(scan.skipped)
	if !slices.Equal(scan.skipped, want) || !scan.pruneDone || scan.lost {
		t.Errorf("scan = skipped %q done %v lost %v, want %q", scan.skipped, scan.pruneDone, scan.lost, want)
	}
}

// TestWindowsGuestSyncKeepsDeletionsInsideTheWorkspace replaces a guest
// directory with a junction that leaves the workspace and then deletes the
// files that the manifest lists below it.
func TestWindowsGuestSyncKeepsDeletionsInsideTheWorkspace(t *testing.T) {
	t.Parallel()
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_WINDOWS)
	ws := ds.GetWorkspacePath()
	dir := newRepo(t, map[string]string{
		"linked/deep/file.txt": "managed",
		"linked/file.txt":      "managed",
		"keep.txt":             "keep",
	}, nil, "")
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if _, err := c.Sync(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	writeFiles(t, outside, map[string]string{"deep/file.txt": "outside", "file.txt": "outside"})
	if err := os.RemoveAll(filepath.Join(ws, "linked")); err != nil {
		t.Fatal(err)
	}
	createWindowsJunction(t, filepath.Join(ws, "linked"), outside)
	if err := os.RemoveAll(filepath.Join(dir, "linked")); err != nil {
		t.Fatal(err)
	}

	res, err := c.Sync(t.Context(), params)
	if err != nil {
		t.Fatal(err)
	}
	checkFileContent(t, filepath.Join(outside, "deep", "file.txt"), "outside")
	checkFileContent(t, filepath.Join(outside, "file.txt"), "outside")
	if res.Deleted != 0 {
		t.Errorf("Deleted = %d, want 0", res.Deleted)
	}
	if len(res.Warnings) != 2 ||
		!strings.Contains(res.Warnings[0], `"linked/deep/file.txt": skipped deletion`) ||
		!strings.Contains(res.Warnings[1], `"linked/file.txt": skipped deletion`) ||
		!strings.Contains(res.Warnings[0], "junction") {
		t.Errorf("Warnings = %q", res.Warnings)
	}
	m := guestManifest(t, ds)
	if len(m.Files) != 1 || m.Files["keep.txt"] == (manifestEntry{}) {
		t.Errorf("manifest files = %v, want only keep.txt", m.Files)
	}
}

func writeWindowsFixtureFile(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("fixture"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// applyWindowsSyncLists runs the production PowerShell reader without
// extracting an archive, so the result depends on the list encoding.
func applyWindowsSyncLists(t *testing.T, workspace string, lists map[string][]byte) []byte {
	t.Helper()
	out, err := runWindowsSyncLists(t, workspace, lists)
	if err != nil {
		t.Fatalf("Windows apply failed: %v: %s", err, out)
	}
	return out
}

func runWindowsSyncLists(t *testing.T, workspace string, lists map[string][]byte) ([]byte, error) {
	t.Helper()
	args, err := guestCommand(sandrunv1.GuestOs_GUEST_OS_WINDOWS, opApply)
	if err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), guestEnvWorkspace+"="+workspace,
		guestEnvStaleManifest+"=", guestEnvArchive+"=")
	inputs := t.TempDir()
	for _, key := range []string{guestEnvDeletes, guestEnvReplaceFiles, guestEnvAliasReplace, guestEnvPrunes, guestEnvAliasPrunes, guestEnvLinks} {
		path := ""
		if data, ok := lists[key]; ok {
			path = filepath.Join(inputs, key)
			if err := os.WriteFile(path, data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		env = append(env, key+"="+path)
	}
	res := runFixture(t, "apply sync lists in "+workspace, func(ctx context.Context) *exec.Cmd {
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Env = env
		return cmd
	})
	return res.Output, res.Err
}

func TestWindowsGuestAliasPruneIdentity(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	ws := filepath.Join(root, "work")
	target := filepath.Join(root, "target")
	kept := []string{
		filepath.Join(ws, "old", "nested"),
		filepath.Join(ws, "distinct"),
		filepath.Join(ws, "assets"),
		filepath.Join(target, "nested"),
	}
	for _, p := range kept {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	junction := filepath.Join(ws, "assets", "junction")
	createWindowsJunction(t, junction, target)
	same := filepath.Join(ws, "same")
	if err := os.MkdirAll(filepath.Join(same, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	paths := []string{
		"old", "distinct", "old/nested",
		"old", "missing", "old/nested",
		"assets", "./assets", "assets/junction/nested",
		"assets", "./assets", "assets/junction",
		"same", "./same", "same/nested",
		"same", "./same", "same",
	}
	applyWindowsSyncLists(t, ws, map[string][]byte{guestEnvAliasPrunes: pathList(paths, true)})
	for _, p := range append(kept, junction) {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("alias pruning should preserve %s: %v", p, err)
		}
	}
	requireRemoved(t, same)
}

func TestWindowsGuestCleanup(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	for _, name := range []string{guestEnvArchive, guestEnvDeletes, guestEnvReplaceFiles, guestEnvAliasReplace, guestEnvPrunes, guestEnvAliasPrunes, guestEnvLinks, guestEnvLock, guestEnvPendingUpdates, guestEnvDLArchive, guestEnvCreatedRecord, guestEnvInspectList, guestEnvInspectResult} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	run := func(t *testing.T, op guestOp, env map[string]string, wantCode int) {
		t.Helper()
		args, err := guestCommand(sandrunv1.GuestOs_GUEST_OS_WINDOWS, op)
		if err != nil {
			t.Fatal(err)
		}
		res := runFixture(t, fmt.Sprintf("guest %v", op), func(ctx context.Context) *exec.Cmd {
			cmd := exec.CommandContext(ctx, args[0], args[1:]...)
			cmd.Env = os.Environ()
			for k, v := range env {
				cmd.Env = append(cmd.Env, k+"="+v)
			}
			return cmd
		})
		if res.ExitCode != wantCode {
			t.Fatalf("%v should exit %d, got %v: %s", op, wantCode, res.Err, res.Output)
		}
	}

	for _, blocked := range []string{guestEnvArchive, guestEnvAliasReplace, guestEnvAliasPrunes, guestEnvLock, guestEnvPendingUpdates, guestEnvCreatedRecord, guestEnvInspectList, guestEnvDLArchive} {
		t.Run(blocked, func(t *testing.T) {
			root := t.TempDir()
			op := opCleanup
			env := map[string]string{}
			if blocked == guestEnvDLArchive {
				op = opRemoveArchive
				env[guestEnvDLArchive] = filepath.Join(root, "download [archive].tar")
			} else {
				for _, key := range []string{guestEnvArchive, guestEnvDeletes, guestEnvReplaceFiles, guestEnvAliasReplace, guestEnvPrunes, guestEnvAliasPrunes, guestEnvLinks, guestEnvPendingUpdates, guestEnvCreatedRecord, guestEnvInspectList, guestEnvInspectResult} {
					env[key] = filepath.Join(root, key)
				}
				env[guestEnvLock] = filepath.Join(root, "lock")
				if err := os.Mkdir(env[guestEnvLock], 0o755); err != nil {
					t.Fatal(err)
				}
			}
			for k, path := range env {
				if k != guestEnvLock {
					if err := os.WriteFile(path, nil, 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}
			heldPath := env[blocked]
			if blocked == guestEnvLock {
				heldPath = filepath.Join(heldPath, "held")
				if err := os.WriteFile(heldPath, nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			held := holdWithoutDeleteSharing(t, heldPath)
			wantCode := 1
			if blocked == guestEnvPendingUpdates || blocked == guestEnvCreatedRecord {
				wantCode = exitPendingCleanupFailed
			}
			run(t, op, env, wantCode)
			if _, err := os.Stat(heldPath); err != nil {
				t.Fatalf("held path should remain: %v", err)
			}
			for key, path := range env {
				if key != blocked {
					requireRemoved(t, path)
				}
			}

			if err := held.Close(); err != nil {
				t.Fatal(err)
			}
			run(t, op, env, 0)
			requireRemoved(t, env[blocked])
			run(t, op, env, 0) // Paths already absent.
			run(t, op, nil, 0) // Paths unset.
		})
	}
}

// TestWindowsGuestCleanupAbsentPendingRecords covers the pending update list
// and the created-file record when their parent directory is missing. The
// production script must treat that like an absent file and not set the
// pending cleanup status bit, while a record that exists and cannot be removed
// still sets it, even next to a record whose parent is missing.
func TestWindowsGuestCleanupAbsentPendingRecords(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	for _, name := range []string{guestEnvArchive, guestEnvDeletes, guestEnvReplaceFiles, guestEnvAliasReplace, guestEnvPrunes, guestEnvAliasPrunes, guestEnvLinks, guestEnvLock, guestEnvPendingUpdates, guestEnvDLArchive, guestEnvCreatedRecord, guestEnvInspectList, guestEnvInspectResult} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	run := func(t *testing.T, env map[string]string, wantCode int) {
		t.Helper()
		args, err := guestCommand(sandrunv1.GuestOs_GUEST_OS_WINDOWS, opCleanup)
		if err != nil {
			t.Fatal(err)
		}
		res := runFixture(t, "guest cleanup", func(ctx context.Context) *exec.Cmd {
			cmd := exec.CommandContext(ctx, args[0], args[1:]...)
			cmd.Env = os.Environ()
			for k, v := range env {
				cmd.Env = append(cmd.Env, k+"="+v)
			}
			return cmd
		})
		if res.ExitCode != wantCode {
			t.Fatalf("cleanup should exit %d, got %v: %s", wantCode, res.Err, res.Output)
		}
		if wantCode == 0 && len(bytes.TrimSpace(res.Output)) != 0 {
			t.Errorf("cleanup should print no error, got %s", res.Output)
		}
	}

	for _, key := range []string{guestEnvPendingUpdates, guestEnvCreatedRecord} {
		t.Run(key+" under an absent parent", func(t *testing.T) {
			missing := filepath.Join(t.TempDir(), "missing parent")
			run(t, map[string]string{key: filepath.Join(missing, "record")}, 0)
		})
	}
	t.Run("both under an absent parent", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing parent")
		run(t, map[string]string{
			guestEnvPendingUpdates: filepath.Join(missing, "pending"),
			guestEnvCreatedRecord:  filepath.Join(missing, "created"),
		}, 0)
	})
	t.Run("removes an existing record next to an absent parent", func(t *testing.T) {
		root := t.TempDir()
		pending := filepath.Join(root, "pending")
		if err := os.WriteFile(pending, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		run(t, map[string]string{
			guestEnvPendingUpdates: pending,
			guestEnvCreatedRecord:  filepath.Join(root, "missing parent", "created"),
		}, 0)
		requireRemoved(t, pending)
	})
	t.Run("held record next to an absent parent", func(t *testing.T) {
		root := t.TempDir()
		created := filepath.Join(root, "created")
		if err := os.WriteFile(created, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		held := holdWithoutDeleteSharing(t, created)
		env := map[string]string{
			guestEnvPendingUpdates: filepath.Join(root, "missing parent", "pending"),
			guestEnvCreatedRecord:  created,
		}
		run(t, env, exitPendingCleanupFailed)
		if _, err := os.Stat(created); err != nil {
			t.Fatalf("held record should remain: %v", err)
		}
		if err := held.Close(); err != nil {
			t.Fatal(err)
		}
		run(t, env, 0)
		requireRemoved(t, created)
	})
}

// TestWindowsGuestCleanupSyncPendingList checks that sync still warns when the
// guest cannot remove an existing pending update list.
func TestWindowsGuestCleanupSyncPendingList(t *testing.T) {
	t.Parallel()
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_WINDOWS)
	dir := newRepo(t, map[string]string{"a.txt": "a"}, nil, "")
	pending := ds.GetWorkspacePath() + pendingUpdatesSuffix
	if err := os.WriteFile(pending, pathList([]string{"a.txt"}, false), 0o644); err != nil {
		t.Fatal(err)
	}
	var held *os.File
	res, err := c.Sync(t.Context(), SyncParams{
		OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir,
		Progress: func(p TransferProgress) {
			if p.Phase == TransferApplying {
				held = holdWithoutDeleteSharing(t, pending)
			}
		},
	})
	const warning = "the guest could not remove the pending sync updates; the next sync may upload those files again"
	if err != nil || res == nil || res.Uploaded != 1 || !slices.Contains(res.Warnings, warning) || len(res.Warnings) != 1 {
		t.Fatalf("sync = %+v, %v, want only the pending list warning", res, err)
	}
	if held == nil {
		t.Fatal("sync did not reach the apply phase")
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	requireRemoved(t, ds.GetWorkspacePath()+lockSuffix)
}

func TestWindowsGuestCleanupSyncResults(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"committed sync", "manifest write fails"} {
		t.Run(scenario, func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_WINDOWS)
			dir := newRepo(t, map[string]string{"a.txt": "a"}, nil, "")
			var logs bytes.Buffer
			c.logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			lock := guestSibling(ds, lockSuffix)
			var held *os.File
			params := SyncParams{
				OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir,
				Progress: func(p TransferProgress) {
					if p.Phase != TransferApplying {
						return
					}
					path := filepath.Join(lock, "held")
					if err := os.WriteFile(path, nil, 0o644); err != nil {
						t.Fatal(err)
					}
					held = holdWithoutDeleteSharing(t, path)
					if scenario == "manifest write fails" {
						srv.Fail(writeProc, connect.NewError(connect.CodePermissionDenied, errors.New("manifest write denied")))
					}
				},
			}
			ctx := context.Background()
			res, err := c.Sync(ctx, params)
			if scenario == "manifest write fails" {
				var connectErr *connect.Error
				if res != nil || !errors.As(err, &connectErr) || connectErr.Code() != connect.CodePermissionDenied || connectErr.Message() != "manifest write denied" {
					t.Fatalf("sync = %+v, %v, want manifest write error", res, err)
				}
				requireRemoved(t, guestSibling(ds, manifestSuffix))
				assertCleanupExitLog(t, logs.String(), "sandrun sync clean-up failed")
			} else {
				const warning = "the guest could not remove the sync archive or release the sync lock; the next sync may need force"
				if err != nil || res == nil || res.Uploaded != 1 || !slices.Contains(res.Warnings, warning) {
					t.Fatalf("sync = %+v, %v, want cleanup warning", res, err)
				}
				if m := guestManifest(t, ds); len(m.Files) != 1 || m.Files["a.txt"].Size != 1 {
					t.Fatalf("committed manifest = %+v", m)
				}
			}
			if readGuest(t, ds, "a.txt") != "a" {
				t.Fatal("sync did not apply the file")
			}
			if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("new"), 0o644); err != nil {
				t.Fatal(err)
			}
			params.Progress = nil
			if _, err := c.Sync(ctx, params); !errors.Is(err, ErrSyncLocked) || connect.CodeOf(err) != connect.CodeFailedPrecondition {
				t.Fatalf("retry with stale lock = %v, want ErrSyncLocked", err)
			}
			if err := held.Close(); err != nil {
				t.Fatal(err)
			}
			params.Force = true
			res, err = c.Sync(ctx, params)
			if err != nil || res == nil || res.Uploaded != 1 || len(res.Warnings) != 0 || readGuest(t, ds, "a.txt") != "new" {
				t.Fatalf("forced sync = %+v, %v", res, err)
			}
			requireRemoved(t, lock)
		})
	}
}

func TestWindowsGuestCleanupDownloadResult(t *testing.T) {
	t.Parallel()
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_WINDOWS)
	if err := os.WriteFile(filepath.Join(ds.GetWorkspacePath(), "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	c.logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	dest := filepath.Join(t.TempDir(), "download")
	var archive string
	res, err := c.Download(context.Background(), DownloadParams{
		OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: ".", LocalPath: dest,
		Progress: func(p TransferProgress) {
			// The SDK removes the guest archive right after it has read the
			// archive completely, before it reports the applying phase. Hold
			// the archive while it is still being read, on the first downloading
			// report.
			if p.Phase == TransferDownloading && archive == "" {
				archive = srv.ExecRequests()[0].GetEnv()[guestEnvDLArchive]
				holdWithoutDeleteSharing(t, archive)
			}
		},
	})
	if err != nil || res == nil || !res.Directory || res.Files != 1 {
		t.Fatalf("download = %+v, %v", res, err)
	}
	if content, err := os.ReadFile(filepath.Join(dest, "a.txt")); err != nil || string(content) != "a" {
		t.Fatalf("downloaded file = %q, %v", content, err)
	}
	assertCleanupExitLog(t, logs.String(), "sandrun download clean-up failed")
	if _, err := os.Stat(archive); err != nil {
		t.Errorf("held archive should remain: %v", err)
	}
}

// TestWindowsGuestInspect runs the inspect command in a temporary workspace
// and checks each state it reports, including the paths below a junction.
func TestWindowsGuestInspect(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	write := func(rel, contents string) {
		t.Helper()
		path := filepath.Join(ws, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("plain.txt", "plain")
	write("dir/nested [x].txt", "nested")
	write("real/inside.txt", "inside")
	createWindowsJunction(t, filepath.Join(ws, "linked"), filepath.Join(ws, "real"))

	entries := []string{
		"hplain.txt", "eplain.txt", "hdir/nested [x].txt", "hdir", "emissing.txt", "hmissing/child.txt",
		"hlinked/inside.txt", "elinked/inside.txt", "hlinked",
	}
	want := []string{
		"file " + digestOf("plain"), "file", "file " + digestOf("nested"), "other", "absent", "absent",
		"other", "other", "other",
	}
	if got := runWindowsInspect(t, ws, entries); !slices.Equal(got, want) {
		t.Fatalf("inspect results:\n got %q\nwant %q", got, want)
	}
}

// runWindowsInspect runs the production inspect command on entries of the
// workspace ws and returns its result lines.
func runWindowsInspect(t *testing.T, ws string, entries []string) []string {
	t.Helper()
	scratch := t.TempDir()
	list, result := filepath.Join(scratch, "list"), filepath.Join(scratch, "result")
	if err := os.WriteFile(list, pathList(entries, true), 0o644); err != nil {
		t.Fatal(err)
	}
	args, err := guestCommand(sandrunv1.GuestOs_GUEST_OS_WINDOWS, opInspect)
	if err != nil {
		t.Fatal(err)
	}
	res := runFixture(t, "guest inspect", func(ctx context.Context) *exec.Cmd {
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Env = append(os.Environ(),
			guestEnvInspectWorkspace+"="+ws, guestEnvInspectList+"="+list, guestEnvInspectResult+"="+result)
		return cmd
	})
	if res.Err != nil {
		t.Fatalf("inspect command: %v: %s", res.Err, res.Output)
	}
	body, err := os.ReadFile(result)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(body), "\n"), "\n")
}

// disableWindowsPrivileges disables the named privileges of the test process,
// which its child processes inherit, until the test ends. A privilege that the
// process does not hold stays as it is. The token belongs to the whole process,
// so a test that calls this must not run in parallel.
func disableWindowsPrivileges(t *testing.T, names ...string) {
	t.Helper()
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = token.Close() })
	for _, name := range names {
		wide, err := windows.UTF16PtrFromString(name)
		if err != nil {
			t.Fatal(err)
		}
		disabled := windows.Tokenprivileges{PrivilegeCount: 1}
		if err := windows.LookupPrivilegeValue(nil, wide, &disabled.Privileges[0].Luid); err != nil {
			t.Fatalf("look up %s: %v", name, err)
		}
		var previous windows.Tokenprivileges
		var size uint32
		if err := windows.AdjustTokenPrivileges(token, false, &disabled, uint32(unsafe.Sizeof(previous)), &previous, &size); err != nil {
			t.Fatalf("disable %s: %v", name, err)
		}
		// previous lists the privilege only if the call changed it.
		if previous.PrivilegeCount == 0 {
			continue
		}
		t.Cleanup(func() {
			if err := windows.AdjustTokenPrivileges(token, false, &previous, 0, nil, nil); err != nil {
				t.Errorf("restore %s: %v", name, err)
			}
		})
	}
}

// denyWindowsAccess denies the current user the icacls rights on path until the
// returned function or the test cleanup runs.
func denyWindowsAccess(t *testing.T, path, rights string) (restore func()) {
	t.Helper()
	// Workaround: the CI runs these tests from Git Bash, which enables the
	// backup and restore privileges of an elevated account. An enabled
	// privilege bypasses the deny entry. Remove this when every host that runs
	// these tests starts them with both privileges disabled.
	disableWindowsPrivileges(t, "SeBackupPrivilege", "SeRestorePrivilege")
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := "*" + user.User.Sid.String()
	icacls := func(args ...string) {
		t.Helper()
		// Not t.Context: it is already canceled when the cleanup runs.
		ctx, cancel := context.WithTimeout(context.Background(), fixtureCommandTimeout)
		defer cancel()
		if out, err := exec.CommandContext(ctx, "icacls.exe", append([]string{path}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("icacls %s %v: %v: %s", path, args, err, out)
		}
	}
	restore = func() {
		t.Helper()
		// The test can have removed the entry after it restored the access.
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			return
		}
		icacls("/remove:d", sid)
	}
	t.Cleanup(restore)
	icacls("/deny", sid+":("+rights+")")
	return restore
}

// denyWindowsAttributes makes the attribute lookup of path fail. NTFS grants
// that lookup through either the entry or the listing right of its parent, so
// both are denied. It confirms that the denial takes effect.
func denyWindowsAttributes(t *testing.T, path string) (restore func()) {
	t.Helper()
	// Deny the entry first. icacls can open it again only after its parent is
	// listable, so the restore and the cleanups run in the reverse order.
	restoreEntry := denyWindowsAccess(t, path, "RA")
	restoreParent := denyWindowsAccess(t, filepath.Dir(path), "RD")
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := windows.GetFileAttributes(name); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("attribute lookup of %s = %v, want access denied", path, err)
	}
	return func() {
		restoreParent()
		restoreEntry()
	}
}

func writeWindowsWorkspaceFile(t *testing.T, ws, rel, contents string) {
	t.Helper()
	path := filepath.Join(ws, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestWindowsGuestInspectAccessDenied checks that a lookup that Windows denies
// is not reported as absence, for the path itself and for one of its parents.
func TestWindowsGuestInspectAccessDenied(t *testing.T) { //nolint:paralleltest // Not parallel: changes the privileges of the test process.
	ws := t.TempDir()
	writeWindowsWorkspaceFile(t, ws, "locked/file.txt", "file")
	writeWindowsWorkspaceFile(t, ws, "locked/dir/child.txt", "child")
	writeWindowsWorkspaceFile(t, ws, "unreadable.txt", "secret")
	denyWindowsAttributes(t, filepath.Join(ws, "locked", "file.txt"))
	denyWindowsAttributes(t, filepath.Join(ws, "locked", "dir"))
	denyWindowsAccess(t, filepath.Join(ws, "unreadable.txt"), "RD")

	entries := []string{
		"hlocked/file.txt", "elocked/file.txt", "hlocked/dir/child.txt", "elocked/dir/child.txt",
		"hlocked/dir", "hunreadable.txt", "eunreadable.txt",
		// Windows still confirms absence in a directory that it cannot list.
		"elocked/missing.txt", "hlocked/missing/child.txt", "emissing.txt",
	}
	want := []string{
		"unverified", "unverified", "unverified", "unverified",
		"unverified", "unverified", "file",
		"absent", "absent", "absent",
	}
	if got := runWindowsInspect(t, ws, entries); !slices.Equal(got, want) {
		t.Fatalf("inspect results:\n got %q\nwant %q", got, want)
	}
}

// TestWindowsGuestInspectLongPath checks paths that exceed MAX_PATH, which
// Windows PowerShell 5.1 can report as not found although they exist. An
// existing file must be hashed, because an unverified file that an earlier
// failed sync created stops a sync that changes it.
func TestWindowsGuestInspectLongPath(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	segment := strings.Repeat("d", 100)
	parent := strings.Join([]string{segment, segment, segment}, "/")
	long := parent + "/file.txt"
	writeWindowsWorkspaceFile(t, ws, long, "long")

	got := runWindowsInspect(t, ws, []string{
		"h" + long, "e" + long, "h" + parent, "h" + parent + "/missing.txt", "emissing/" + long,
	})
	want := []string{"file " + digestOf("long"), "file", "other", "absent", "absent"}
	if !slices.Equal(got, want) {
		t.Fatalf("long paths = %q, want %q", got, want)
	}
}

// TestWindowsGuestSyncKeepsEvidenceWhenInspectionFails denies the inspect
// command access to a file that a failed sync created. The sync must keep the
// file and its record until a later sync can inspect the path again.
func TestWindowsGuestSyncKeepsEvidenceWhenInspectionFails(t *testing.T) { //nolint:paralleltest // Not parallel: changes the privileges of the test process.
	const rel, contents = "gen/new.txt", "created by the failed sync"
	for _, tc := range []struct {
		name string
		// denied is the workspace entry whose lookup Windows denies.
		denied string
	}{
		{name: "file", denied: rel},
		{name: "parent", denied: "gen"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_WINDOWS)
			f := &createdFixture{c: c, srv: srv, ds: ds, ws: ds.GetWorkspacePath()}
			f.dir = newRepo(t, map[string]string{createdTracked: "alpha"}, nil, "")
			f.params = SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: f.dir}
			if _, err := c.Sync(t.Context(), f.params); err != nil {
				t.Fatal(err)
			}
			f.before = guestManifest(t, ds)
			writeWindowsWorkspaceFile(t, f.dir, rel, contents)
			f.failManifestWrite()
			f.requireFailedSync(t, c, connect.CodePermissionDenied)
			f.requireGuestFile(t, rel, contents)
			f.removeLocal(t, rel)

			restore := denyWindowsAttributes(t, filepath.Join(f.ws, filepath.FromSlash(tc.denied)))
			res, err := f.freshClient(t).Sync(t.Context(), f.params)
			if err != nil || res.Deleted != 0 || res.Uploaded != 0 {
				t.Fatalf("sync with denied lookup = %+v, %v", res, err)
			}
			f.requireRecordOwns(t, rel, contents)

			restore()
			f.requireGuestFile(t, rel, contents)
			res, err = f.freshClient(t).Sync(t.Context(), f.params)
			if err != nil || res.Deleted != 1 || res.Uploaded != 0 {
				t.Fatalf("retry = %+v, %v, want one deletion", res, err)
			}
			f.requireGuestAbsent(t, rel)
			f.requireNoRecoveryData(t)
		})
	}
}

// setWindowsHidden marks path with the Hidden file attribute.
func setWindowsHidden(t *testing.T, path string) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	attrs, err := windows.GetFileAttributes(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetFileAttributes(name, attrs|windows.FILE_ATTRIBUTE_HIDDEN); err != nil {
		t.Fatal(err)
	}
}

// runWindowsProbe runs the production probe command against path. It returns
// the output, the exit code, and the path that the command uses for the
// archive of a directory. env adds variables to the guest environment.
func runWindowsProbe(t *testing.T, path string, env ...string) (string, int, string) {
	t.Helper()
	args, err := guestCommand(sandrunv1.GuestOs_GUEST_OS_WINDOWS, opProbe)
	if err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "probe.tar")
	res := runFixture(t, "guest probe "+path, func(ctx context.Context) *exec.Cmd {
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Env = append(append(os.Environ(), env...), guestEnvPath+"="+path, guestEnvDLArchive+"="+archive)
		return cmd
	})
	var exit *exec.ExitError
	switch {
	case res.Err == nil:
		return strings.TrimSpace(string(res.Stdout)), 0, archive
	case errors.As(res.Err, &exit):
		return strings.TrimSpace(string(res.Stdout)), exit.ExitCode(), archive
	default:
		t.Fatal(res.Err)
		return "", 0, ""
	}
}

// readTarFiles returns the contents of the regular files of a tar archive by
// their cleaned names.
func readTarFiles(t *testing.T, archive string) map[string]string {
	t.Helper()
	file, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	contents := map[string]string{}
	for tr := tar.NewReader(file); ; {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return contents
		}
		if err != nil {
			t.Fatal(err)
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		contents[path.Clean(header.Name)] = string(body)
	}
}

// TestWindowsGuestProbeHiddenFile runs the production probe command against
// files and directories with and without the Hidden attribute. The hidden
// entries must report the same result as the visible ones.
func TestWindowsGuestProbeHiddenFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	write := func(name string) string {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte("hello"), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	mkdir := func(name string) string {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "inner.txt"), []byte("inner"), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	visibleFile := write("visible.txt")
	hiddenFile := write("hidden.txt")
	setWindowsHidden(t, hiddenFile)
	visibleDir := mkdir("visible-dir")
	hiddenDir := mkdir("hidden-dir")
	setWindowsHidden(t, hiddenDir)

	for _, tc := range []struct {
		name string
		path string
		want string
		code int
	}{
		{name: "visible file", path: visibleFile, want: "file 5"},
		{name: "hidden file", path: hiddenFile, want: "file 5"},
		{name: "missing file", path: filepath.Join(root, "missing.txt"), code: exitNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, code, _ := runWindowsProbe(t, tc.path)
			if code != tc.code || out != tc.want {
				t.Fatalf("probe = %q exit %d, want %q exit %d", out, code, tc.want, tc.code)
			}
		})
	}
	// The archive size depends on the tar.exe version, so a directory reports
	// the size of the archive that this run wrote, not a fixed number.
	for _, tc := range []struct{ name, path string }{
		{name: "visible directory", path: visibleDir},
		{name: "hidden directory", path: hiddenDir},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, code, archive := runWindowsProbe(t, tc.path)
			info, err := os.Stat(archive)
			if err != nil {
				t.Fatalf("probe = %q exit %d, no archive: %v", out, code, err)
			}
			if want := "dir " + strconv.FormatInt(info.Size(), 10); code != 0 || out != want {
				t.Fatalf("probe = %q exit %d, want %q exit 0", out, code, want)
			}
			contents := readTarFiles(t, archive)
			if got, ok := contents["inner.txt"]; !ok || got != "inner" {
				t.Fatalf("archive files = %q, want inner.txt with content %q", contents, "inner")
			}
		})
	}
}

// TestWindowsGuestDownloadHiddenFile downloads a hidden regular file and a
// visible one through the production probe and checks both arrive with the
// same bytes.
func TestWindowsGuestDownloadHiddenFile(t *testing.T) {
	t.Parallel()
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_WINDOWS)
	ws := ds.GetWorkspacePath()
	for _, name := range []string{"visible.txt", "hidden.txt"} {
		if err := os.WriteFile(filepath.Join(ws, name), []byte("payload "+name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	setWindowsHidden(t, filepath.Join(ws, "hidden.txt"))
	for _, name := range []string{"visible.txt", "hidden.txt"} {
		t.Run(name, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "download.txt")
			res, err := c.Download(t.Context(), DownloadParams{
				OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: name, LocalPath: dest,
			})
			if err != nil || res == nil || res.Directory || res.Files != 1 {
				t.Fatalf("download = %+v, %v", res, err)
			}
			if got, err := os.ReadFile(dest); err != nil || string(got) != "payload "+name {
				t.Fatalf("downloaded bytes = %q, %v", got, err)
			}
		})
	}
}

// windowsLongParent is a slash-separated directory that is longer than
// MAX_PATH (260) characters below any workspace.
var windowsLongParent = strings.Repeat(strings.Repeat("d", 100)+"/", 2) + strings.Repeat("d", 100)

// windowsPathOfLength returns a path below root that has exactly length
// characters.
func windowsPathOfLength(t *testing.T, root string, length int) string {
	t.Helper()
	p := root
	for length-len(p) > 102 {
		p = filepath.Join(p, strings.Repeat("d", 100))
	}
	name := length - len(p) - 1
	if name < 1 {
		t.Fatalf("root %s leaves no room for a path of %d characters", root, length)
	}
	p = filepath.Join(p, strings.Repeat("f", name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestWindowsGuestProbeLongPath runs the production probe against paths of
// MAX_PATH (260) or more characters, which Windows PowerShell 5.1 reports as
// not found, and against 259-character paths.
func TestWindowsGuestProbeLongPath(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	long := func(rel string) string { return ws + `\` + filepath.FromSlash(windowsLongParent+"/"+rel) }
	// The probe passes the path of a long directory to cmd.exe, which must not
	// expand or split the characters of this name.
	const special = "a & %TEMP% ^! (x)"
	deep := "sub/" + strings.Repeat("e", 100) + "/deep.txt"
	for rel, contents := range map[string]string{
		"file.txt": "long", "hidden.txt": "long", "dir/inner.txt": "inner",
		"dir/" + deep: "deep", special + "/inner.txt": "inner", "hidden-dir/inner.txt": "inner",
	} {
		writeWindowsWorkspaceFile(t, ws, windowsLongParent+"/"+rel, contents)
	}
	setWindowsHidden(t, long("hidden.txt"))
	setWindowsHidden(t, long("hidden-dir"))
	limitFile := windowsPathOfLength(t, filepath.Join(ws, "limit-file"), 259)
	if err := os.WriteFile(limitFile, []byte("long"), 0o644); err != nil {
		t.Fatal(err)
	}
	limitDir := windowsPathOfLength(t, filepath.Join(ws, "limit-dir"), 259)
	if err := os.Mkdir(limitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(limitDir, "inner.txt"), []byte("inner"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Windows does not resolve these segments in the \\?\ form.
	dotted := ws + "/" + windowsLongParent + "/./missing/.."

	for _, tc := range []struct {
		name string
		path string
		want string
		code int
	}{
		{name: "file", path: long("file.txt"), want: "file 4"},
		{name: "hidden file", path: long("hidden.txt"), want: "file 4"},
		{name: "file with forward slashes and dot segments", path: dotted + "/file.txt", want: "file 4"},
		{name: "extended-length file", path: `\\?\` + long("file.txt"), want: "file 4"},
		{name: "259-character file", path: limitFile, want: "file 4"},
		{name: "missing file", path: long("missing.txt"), code: exitNotFound},
		{name: "missing parent", path: long("missing/file.txt"), code: exitNotFound},
		{name: "below a file", path: long("file.txt/child"), code: exitNotFound},
		{name: "file with a trailing separator", path: long("file.txt") + `\`, code: exitNotFound},
		{name: "wildcard", path: long("*"), code: exitNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if len(tc.path) < 259 {
				t.Fatalf("path has %d characters", len(tc.path))
			}
			out, code, _ := runWindowsProbe(t, tc.path)
			if code != tc.code || out != tc.want {
				t.Fatalf("probe = %q exit %d, want %q exit %d", out, code, tc.want, tc.code)
			}
		})
	}
	inner := map[string]string{"inner.txt": "inner"}
	all := map[string]string{"inner.txt": "inner", deep: "deep"}
	for _, tc := range []struct {
		name string
		path string
		want map[string]string
	}{
		{name: "directory", path: long("dir"), want: all},
		{name: "directory with dot segments", path: dotted + "/dir/", want: all},
		{name: "directory with cmd.exe characters", path: long(special), want: inner},
		{name: "hidden directory", path: long("hidden-dir"), want: inner},
		{name: "extended-length directory", path: `\\?\` + long("dir"), want: all},
		{name: "259-character directory", path: limitDir, want: inner},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			out, code, archive := runWindowsProbe(t, tc.path, "TEMP="+tmp, "TMP="+tmp)
			info, err := os.Stat(archive)
			if err != nil {
				t.Fatalf("probe = %q exit %d, no archive: %v", out, code, err)
			}
			if want := "dir " + strconv.FormatInt(info.Size(), 10); code != 0 || out != want {
				t.Fatalf("probe = %q exit %d, want %q exit 0", out, code, want)
			}
			if got := readTarFiles(t, archive); !maps.Equal(got, tc.want) {
				t.Fatalf("archive files = %q, want %q", got, tc.want)
			}
			// The temporary junction is gone, and its target is not.
			if left, err := filepath.Glob(filepath.Join(tmp, "sandrun-download-*")); err != nil || len(left) != 0 {
				t.Fatalf("temporary junctions = %q, %v", left, err)
			}
			if _, err := os.Stat(filepath.Join(filepath.Clean(tc.path), "inner.txt")); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestWindowsGuestDownloadLongPath downloads a file and a directory whose
// guest paths have MAX_PATH (260) or more characters, and checks that an
// absent path of that length is still reported as not found.
func TestWindowsGuestDownloadLongPath(t *testing.T) {
	t.Parallel()
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_WINDOWS)
	ws := ds.GetWorkspacePath()
	writeWindowsWorkspaceFile(t, ws, windowsLongParent+"/file.txt", "long")
	writeWindowsWorkspaceFile(t, ws, windowsLongParent+"/dir/inner.txt", "inner")
	download := func(t *testing.T, rel, dest string) (*DownloadResult, error) {
		t.Helper()
		return c.Download(t.Context(), DownloadParams{
			OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: windowsLongParent + "/" + rel, LocalPath: dest,
		})
	}
	requireContents := func(t *testing.T, path, want string) {
		t.Helper()
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("downloaded %q, %v, want %q", got, err, want)
		}
	}

	t.Run("file", func(t *testing.T) {
		dest := filepath.Join(t.TempDir(), "file.txt")
		res, err := download(t, "file.txt", dest)
		if err != nil || res.Directory || res.Files != 1 {
			t.Fatalf("download = %+v, %v", res, err)
		}
		requireContents(t, dest, "long")
	})
	t.Run("directory", func(t *testing.T) {
		dest := filepath.Join(t.TempDir(), "dir")
		res, err := download(t, "dir", dest)
		if err != nil || !res.Directory || res.Files != 1 {
			t.Fatalf("download = %+v, %v", res, err)
		}
		requireContents(t, filepath.Join(dest, "inner.txt"), "inner")
	})
	t.Run("missing", func(t *testing.T) {
		_, err := download(t, "missing.txt", filepath.Join(t.TempDir(), "missing.txt"))
		if connect.CodeOf(err) != connect.CodeNotFound || !strings.Contains(err.Error(), "does not exist") {
			t.Fatalf("download error = %v, want not_found", err)
		}
	})
}
