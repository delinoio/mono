// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestDownloadParentExcludesOverlappingArchive downloads a workspace and,
// while that download still reads its guest archive, the workspace parent.
// The guest archive sits beside the workspace, so the parent probe must not
// pack it. The test runs the real POSIX probe with the tar of the machine.
func TestDownloadParentExcludesOverlappingArchive(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	for _, tc := range []struct {
		name    string
		overlap bool
	}{
		{name: "with an overlapping download", overlap: true},
		{name: "without an overlapping download"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, posixGuestOS())
			ws := ds.GetWorkspacePath()
			parent := filepath.Dir(ws)
			for path, content := range map[string]string{
				filepath.Join(ws, "report.txt"):         "workspace report",
				filepath.Join(ws, "nested/deep.txt"):    "deep",
				filepath.Join(parent, "sibling.txt"):    "sibling",
				filepath.Join(parent, "other/leaf.txt"): "leaf",
			} {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			local := t.TempDir()
			parentDest := filepath.Join(local, "parent")
			wsDest := filepath.Join(local, "workspace")
			downloadParent := func() {
				t.Helper()
				res, err := c.Download(t.Context(), DownloadParams{
					OrganizationID: org, DevSessionID: ds.GetDevSessionId(),
					GuestPath: parent, LocalPath: parentDest,
				})
				if err != nil || !res.Directory {
					t.Fatalf("parent download = %+v, %v", res, err)
				}
			}

			var held bool
			params := DownloadParams{
				OrganizationID: org, DevSessionID: ds.GetDevSessionId(),
				GuestPath: ws, LocalPath: wsDest,
			}
			if tc.overlap {
				params.Progress = func(p TransferProgress) {
					if p.Phase != TransferDownloading || held {
						return
					}
					// The first download still reads its guest archive.
					held = true
					if matches := artifactsBeside(t, ws, ".sandrun-download-"); len(matches) != 1 {
						t.Errorf("guest archives while the first download reads = %v, want one", matches)
					}
					downloadParent()
				}
			}
			res, err := c.Download(t.Context(), params)
			if err != nil || !res.Directory {
				t.Fatalf("workspace download = %+v, %v", res, err)
			}
			if tc.overlap {
				if !held {
					t.Fatal("the workspace download never reported reading")
				}
			} else {
				downloadParent()
			}

			for path, want := range map[string]string{
				filepath.Join(wsDest, "report.txt"):               "workspace report",
				filepath.Join(wsDest, "nested/deep.txt"):          "deep",
				filepath.Join(parentDest, "sibling.txt"):          "sibling",
				filepath.Join(parentDest, "other/leaf.txt"):       "leaf",
				filepath.Join(parentDest, "work/report.txt"):      "workspace report",
				filepath.Join(parentDest, "work/nested/deep.txt"): "deep",
			} {
				if got, err := os.ReadFile(path); err != nil || string(got) != want {
					t.Errorf("%s = %q, %v, want %q", path, got, err, want)
				}
			}
			var names []string
			entries, err := os.ReadDir(parentDest)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				names = append(names, entry.Name())
			}
			slices.Sort(names)
			if want := []string{"other", "sibling.txt", "work"}; !slices.Equal(names, want) {
				t.Errorf("parent result entries = %v, want %v", names, want)
			}
			// Both downloads retire their guest archives.
			if matches := artifactsIn(t, parent, filepath.Base(ws)+".sandrun-download-"); len(matches) != 0 {
				t.Errorf("guest archives left: %v", matches)
			}
			for _, dir := range []string{local} {
				if matches := artifactsIn(t, dir, ".sandrun-download-"); len(matches) != 0 {
					t.Errorf("local staging left: %v", matches)
				}
			}
		})
	}
}

// TestDownloadProbeKeepsOrdinaryArchiveNames requires the probe exclusion to
// leave files alone whose names only resemble the temporary archive.
func TestDownloadProbeKeepsOrdinaryArchiveNames(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, posixGuestOS())
	ws := ds.GetWorkspacePath()
	kept := []string{"backup.sandrun-download-notes.tar", "x.sandrun-download-.tar", "data.tar"}
	for _, name := range kept {
		if err := os.WriteFile(filepath.Join(ws, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dest := filepath.Join(t.TempDir(), "result")
	if _, err := c.Download(t.Context(), DownloadParams{
		OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: ws, LocalPath: dest,
	}); err != nil {
		t.Fatal(err)
	}
	for _, name := range kept {
		if got, err := os.ReadFile(filepath.Join(dest, name)); err != nil || string(got) != name {
			t.Errorf("%s = %q, %v", name, got, err)
		}
	}
	if strings.Contains(downloadArchiveExclude, "'") {
		t.Fatal("the exclusion pattern must not contain a single quote")
	}
}
