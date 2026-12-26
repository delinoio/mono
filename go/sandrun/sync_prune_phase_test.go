// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// retainedDataGuidance is the text of the retained-data diagnostic that a
// failed prune step gets.
const retainedDataGuidance = "may hold data that the sync did not create"

// failExtraction wraps the POSIX apply command so that tar fails like a full
// guest volume after the prune steps. The returned function restores the
// command; the test cleanup calls it too.
func failExtraction(t *testing.T) (restore func()) {
	t.Helper()
	saved := posixScripts[opApply]
	posixScripts[opApply] = `tar() { echo 'tar: write error: No space left on device' >&2; return 2; }
` + saved
	restore = func() { posixScripts[opApply] = saved }
	t.Cleanup(restore)
	return restore
}

// TestSyncReportsExtractionFailureAfterPrune checks that a failure after a
// successful prune is not reported as retained guest data, while data that
// blocks the prune keeps that diagnostic.
func TestSyncReportsExtractionFailureAfterPrune(t *testing.T) { //nolint:paralleltest // Not parallel: replaces a guest script.
	needPOSIX(t)
	const (
		tracked = "tracked"
		child   = "tracked/child.txt"
	)
	for _, tc := range []struct {
		name string
		// guestData is a file that the guest holds below the directory, or "".
		guestData string
	}{
		{name: "extraction fails after the prune"},
		{name: "retained data blocks the prune", guestData: "guest-only.log"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			ws := ds.GetWorkspacePath()
			dir := newRepo(t, map[string]string{tracked: "original file"}, nil, "")
			params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
			if _, err := c.Sync(t.Context(), params); err != nil {
				t.Fatal(err)
			}
			before := guestManifest(t, ds)
			local := filepath.Join(dir, tracked)

			// A sync that fails to publish leaves the directory and its child
			// on the guest.
			if err := os.Remove(local); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(local, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(child)), []byte("new child"), 0o644); err != nil {
				t.Fatal(err)
			}
			srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
				env := req.GetEnv()
				if env[guestEnvWorkspace] == ws && env[guestEnvLock] == "" {
					srv.Fail(writeProc, connect.NewError(connect.CodePermissionDenied, errors.New("manifest write denied")))
				}
			}
			if res, err := c.Sync(t.Context(), params); res != nil || connect.CodeOf(err) != connect.CodePermissionDenied {
				t.Fatalf("sync with failed manifest write = %+v, %v", res, err)
			}
			srv.BeforeExec = nil

			// The retry restores the file. The tar command of its apply fails.
			if tc.guestData != "" {
				if err := os.WriteFile(filepath.Join(ws, tracked, tc.guestData), []byte("guest data"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.RemoveAll(local); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(local, []byte("original file"), 0o644); err != nil {
				t.Fatal(err)
			}
			fresh, err := New(Options{BaseURL: srv.URL, APIKey: srv.AccessToken})
			if err != nil {
				t.Fatal(err)
			}
			restore := failExtraction(t)
			res, err := fresh.Sync(t.Context(), params)
			if res != nil || err == nil {
				t.Fatalf("sync with failing extraction = %+v, %v", res, err)
			}
			if tc.guestData != "" {
				// The prune step failed first, so retained data is the cause.
				if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), retainedDataGuidance) || !strings.Contains(err.Error(), tracked) {
					t.Fatalf("sync that keeps guest-only data = %v", err)
				}
				if got := readGuest(t, ds, "tracked/"+tc.guestData); got != "guest data" {
					t.Fatalf("guest-only data after conflict = %q", got)
				}
				return
			}
			if connect.CodeOf(err) != connect.CodeInternal ||
				!strings.Contains(err.Error(), "tar: write error: No space left on device") ||
				strings.Contains(err.Error(), retainedDataGuidance) {
				t.Fatalf("sync after a successful prune = %v, want an internal extraction error", err)
			}
			// The prune removed the stale child and directory, and the
			// manifest and pending list still describe the unpublished state.
			if _, err := os.Lstat(filepath.Join(ws, tracked)); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("the sync should remove the directory that it created: %v", err)
			}
			if got := guestManifest(t, ds); !maps.Equal(got.Files, before.Files) {
				t.Fatalf("manifest after failed extraction = %+v, want %+v", got.Files, before.Files)
			}
			checkPendingUpdates(t, ws, tracked, child)

			// The retry with a working tar restores the tracked file.
			restore()
			res, err = fresh.Sync(t.Context(), params)
			if err != nil || res == nil || res.Uploaded != 1 || res.Deleted != 0 {
				t.Fatalf("retry with extraction = %+v, %v", res, err)
			}
			if got := readGuest(t, ds, tracked); got != "original file" {
				t.Fatalf("guest file after retry = %q", got)
			}
			checkPendingUpdates(t, ws)
		})
	}
}

// TestApplyScriptsReportPruneCompletion checks that both apply commands write
// pruneDoneLine after the prune steps and before extraction, so the host can
// tell the prune outcome from a later failure.
func TestApplyScriptsReportPruneCompletion(t *testing.T) {
	t.Parallel()
	posix := posixScripts[opApply]
	windows := windowsScripts[opApply]
	for _, tc := range []struct {
		name, script, prune, extract string
	}{
		{"posix", posix, `SANDRUN_SYNC_PRUNE_ALIAS_LIST"` + "\nfi\n", "tar_version="},
		{"windows", windows, `[System.IO.Directory]::Delete((Join-Path $ws $dir))`, `tar.exe`},
	} {
		done := strings.Index(tc.script, pruneDoneLine)
		if done < 0 || strings.Count(tc.script, pruneDoneLine) != 1 {
			t.Fatalf("%s apply script writes %q %d times, want once", tc.name, pruneDoneLine, strings.Count(tc.script, pruneDoneLine))
		}
		if p := strings.Index(tc.script, tc.prune); p < 0 || p > done {
			t.Fatalf("%s apply script writes %q before the prune steps end", tc.name, pruneDoneLine)
		}
		if x := strings.Index(tc.script, tc.extract); x < 0 || x < done {
			t.Fatalf("%s apply script writes %q after extraction starts", tc.name, pruneDoneLine)
		}
	}
}

func TestPruneDoneScan(t *testing.T) {
	t.Parallel()
	var s linkFailureScan
	for _, chunk := range []string{"noise\nSANDRUN-PRUNE-", "DONE\r\n", "SANDRUN-LINK-FAILED a\n"} {
		s.write([]byte(chunk))
	}
	s.end()
	if !s.pruneDone || len(s.paths) != 1 || s.lost {
		t.Fatalf("scan = done %v paths %q lost %v", s.pruneDone, s.paths, s.lost)
	}
	var last linkFailureScan
	last.write([]byte(pruneDoneLine))
	last.end()
	if !last.pruneDone {
		t.Fatal("a final line without a newline is not recognized")
	}
	var other linkFailureScan
	other.write([]byte("x SANDRUN-PRUNE-DONE\nSANDRUN-PRUNE-DONE x\n"))
	other.end()
	if other.pruneDone {
		t.Fatal("a line that only contains the marker counts as done")
	}
}
