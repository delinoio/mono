// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
)

// failingProbeRemoval records the probe directories it is asked to remove and
// reports a failure without removing them. The test removes the directories.
type failingProbeRemoval struct {
	err    error
	probes []string
}

func (f *failingProbeRemoval) remove(probe string) error {
	f.probes = append(f.probes, probe)
	return f.err
}

// withProbeRemoval replaces removeProbeDir for one test.
func withProbeRemoval(t *testing.T, remove func(string) error) {
	t.Helper()
	original := removeProbeDir
	removeProbeDir = remove
	t.Cleanup(func() { removeProbeDir = original })
}

// needDistinctNames skips a test on a volume that cannot prove that names
// which differ in case stay separate, because the download would then wait
// for the other reservation instead of probing.
func needDistinctNames(t *testing.T, dir string) {
	t.Helper()
	if distinct, _ := namesProvablyDistinct(dir); !distinct {
		t.Skip("this volume does not keep names that differ in case apart")
	}
}

// reserveCaseAlias holds a reservation for an alias of the destination name,
// which makes a download to dest compare names and therefore probe the
// volume. The alias reservation is released when the test ends.
func reserveCaseAlias(t *testing.T, dest string) {
	t.Helper()
	alias := filepath.Join(filepath.Dir(dest), strings.ToUpper(filepath.Base(dest)))
	held, err := reserveDownloadDestination(t.Context(), alias)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(held.release)
}

func TestDownloadReportsProbeRemovalFailureAsWarning(t *testing.T) { //nolint:paralleltest // Not parallel: replaces removeProbeDir.
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, posixGuestOS())
	if err := os.WriteFile(filepath.Join(ds.GetWorkspacePath(), "guest.txt"), []byte("downloaded"), 0o600); err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	dest := filepath.Join(parent, "out.txt")
	needDistinctNames(t, parent)
	var logs bytes.Buffer
	c.logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	removal := &failingProbeRemoval{err: errors.New("the probe directory is busy")}
	withProbeRemoval(t, removal.remove)
	reserveCaseAlias(t, dest)

	res, err := c.Download(t.Context(), DownloadParams{
		OrganizationID: org, DevSessionID: ds.GetDevSessionId(),
		GuestPath: "guest.txt", LocalPath: dest,
	})
	for _, probe := range removal.probes {
		t.Cleanup(func() { _ = os.RemoveAll(probe) })
	}
	if err != nil || res == nil || res.Files != 1 || res.Bytes != int64(len("downloaded")) || res.LocalPath != dest {
		t.Fatalf("download = %+v, %v, want an unchanged successful result", res, err)
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != "downloaded" {
		t.Errorf("downloaded file = %q, %v", got, err)
	}
	// The other reservation probes the same directory, but its owner is not
	// part of this download. Exactly the probe of this download is reported.
	var reported []string
	for _, probe := range removal.probes {
		if strings.Contains(strings.Join(res.Warnings, "\n"), probe) {
			reported = append(reported, probe)
		}
	}
	if len(res.Warnings) != 1 || len(reported) != 1 || !strings.Contains(res.Warnings[0], "the probe directory is busy") ||
		!strings.HasPrefix(filepath.Base(reported[0]), ".sandrun-probe-") {
		t.Fatalf("warnings = %q (probes %v), want one naming a retained probe directory and the removal error", res.Warnings, removal.probes)
	}
	if _, err := os.Lstat(reported[0]); err != nil {
		t.Errorf("the reported probe directory does not exist: %v", err)
	}
	if !strings.Contains(logs.String(), `"level":"WARN"`) || !strings.Contains(logs.String(), reported[0]) ||
		!strings.Contains(logs.String(), "the probe directory is busy") {
		t.Errorf("logs = %s, want a warning with the probe path and the removal error", logs.String())
	}
}

func TestDownloadHasNoProbeWarningWhenRemovalSucceeds(t *testing.T) { //nolint:paralleltest // Not parallel: replaces removeProbeDir.
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, posixGuestOS())
	if err := os.WriteFile(filepath.Join(ds.GetWorkspacePath(), "guest.txt"), []byte("downloaded"), 0o600); err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	dest := filepath.Join(parent, "out.txt")
	needDistinctNames(t, parent)
	probes := 0
	withProbeRemoval(t, func(probe string) error {
		probes++
		return os.RemoveAll(probe)
	})
	reserveCaseAlias(t, dest)

	res, err := c.Download(t.Context(), DownloadParams{
		OrganizationID: org, DevSessionID: ds.GetDevSessionId(),
		GuestPath: "guest.txt", LocalPath: dest,
	})
	if err != nil || res == nil || len(res.Warnings) != 0 {
		t.Fatalf("download = %+v, %v, want no warnings", res, err)
	}
	if probes == 0 {
		t.Fatal("the download did not probe the volume, so the test checks nothing")
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != "downloaded" {
		t.Errorf("downloaded file = %q, %v", got, err)
	}
	if entries, err := os.ReadDir(parent); err != nil || len(entries) != 1 {
		t.Errorf("parent entries = %v, %v, want only the result", entries, err)
	}
}

func TestDownloadKeepsOriginalErrorWhenProbeRemovalFails(t *testing.T) { //nolint:paralleltest // Not parallel: replaces removeProbeDir.
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, posixGuestOS())
	guest := filepath.Join(ds.GetWorkspacePath(), "out")
	if err := os.Mkdir(guest, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(guest, "file"), []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	dest := filepath.Join(parent, "result")
	needDistinctNames(t, parent)
	removal := &failingProbeRemoval{err: errors.New("the probe directory is busy")}
	withProbeRemoval(t, removal.remove)
	reserveCaseAlias(t, dest)

	// A total limit below the extracted size fails the download after the
	// probe, with a Connect error.
	_, err := c.download(t.Context(), DownloadParams{
		OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: "out", LocalPath: dest,
	}, downloadLimits{file: DownloadFileLimit, total: DownloadTotalLimit},
		archiveExtractor{fileLimit: DownloadFileLimit, totalLimit: 1, link: (*os.Root).Link})
	for _, probe := range removal.probes {
		t.Cleanup(func() { _ = os.RemoveAll(probe) })
	}
	var limitErr *LimitError
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || !errors.As(err, &limitErr) {
		t.Fatalf("download error = %v (code %v), want failed_precondition wrapping *LimitError", err, connect.CodeOf(err))
	}
	if !errors.Is(err, removal.err) || !strings.Contains(err.Error(), ".sandrun-probe-") {
		t.Errorf("error %q does not name a probe directory and wrap the removal error", err)
	}
}
