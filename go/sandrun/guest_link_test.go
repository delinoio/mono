// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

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
