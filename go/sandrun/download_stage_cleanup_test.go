// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
)

// failingStageRemoval records the staging directory it is asked to remove and
// reports a failure without removing it. The test removes the directory.
type failingStageRemoval struct {
	err    error
	stages []string
}

func (f *failingStageRemoval) remove(stage string) error {
	f.stages = append(f.stages, stage)
	return f.err
}

func TestDownloadReportsStageRemovalFailureAsWarning(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, posixGuestOS())
	if err := os.WriteFile(filepath.Join(ds.GetWorkspacePath(), "guest.txt"), []byte("downloaded"), 0o600); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	c.logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	removal := &failingStageRemoval{err: errors.New("the archive is still open")}
	dest := filepath.Join(t.TempDir(), "out.txt")
	res, err := c.download(t.Context(), DownloadParams{
		OrganizationID: org, DevSessionID: ds.GetDevSessionId(),
		GuestPath: "guest.txt", LocalPath: dest,
	}, downloadLimits{file: DownloadFileLimit, total: DownloadTotalLimit, removeStage: removal.remove},
		archiveExtractor{fileLimit: DownloadFileLimit, totalLimit: DownloadTotalLimit, link: (*os.Root).Link})
	if len(removal.stages) != 1 {
		t.Fatalf("removal calls = %v, want one", removal.stages)
	}
	t.Cleanup(func() { _ = os.RemoveAll(removal.stages[0]) })
	if err != nil || res == nil || res.Files != 1 || res.Bytes != int64(len("downloaded")) || res.LocalPath != dest {
		t.Fatalf("download = %+v, %v, want an unchanged successful result", res, err)
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != "downloaded" {
		t.Errorf("downloaded file = %q, %v", got, err)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], removal.stages[0]) ||
		!strings.Contains(res.Warnings[0], "the archive is still open") {
		t.Errorf("warnings = %q, want one naming the stage %s and the removal error", res.Warnings, removal.stages[0])
	}
	if !strings.Contains(logs.String(), `"level":"WARN"`) || !strings.Contains(logs.String(), "the archive is still open") {
		t.Errorf("logs = %s, want a warning with the removal error", logs.String())
	}
}

func TestDownloadKeepsOriginalErrorWhenStageRemovalFails(t *testing.T) {
	t.Parallel()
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
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	removal := &failingStageRemoval{err: errors.New("the archive is still open")}
	dest := filepath.Join(t.TempDir(), "result")
	res, err := c.download(ctx, DownloadParams{
		OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: "out", LocalPath: dest,
		Progress: func(tp TransferProgress) {
			if tp.Phase == TransferApplying {
				cancel()
			}
		},
	}, downloadLimits{file: DownloadFileLimit, total: DownloadTotalLimit, removeStage: removal.remove},
		archiveExtractor{fileLimit: DownloadFileLimit, totalLimit: DownloadTotalLimit, link: (*os.Root).Link})
	if len(removal.stages) != 1 {
		t.Fatalf("removal calls = %v, want one", removal.stages)
	}
	t.Cleanup(func() { _ = os.RemoveAll(removal.stages[0]) })
	if res != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("download = %+v, %v, want context.Canceled", res, err)
	}
	if !errors.Is(err, removal.err) {
		t.Errorf("error %v does not wrap the removal error", err)
	}
	if !strings.Contains(err.Error(), removal.stages[0]) || !strings.Contains(err.Error(), "the archive is still open") {
		t.Errorf("error %q does not name the stage %s and the removal error", err, removal.stages[0])
	}
	if _, statErr := os.Lstat(dest); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("destination stat = %v, want not exist", statErr)
	}
}

func TestDownloadKeepsConnectCodeWhenStageRemovalFails(t *testing.T) {
	t.Parallel()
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
	removal := &failingStageRemoval{err: errors.New("the archive is still open")}
	// A total limit below the extracted size fails the download after the
	// stage exists, with a Connect error.
	_, err := c.download(t.Context(), DownloadParams{
		OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: "out",
		LocalPath: filepath.Join(t.TempDir(), "result"),
	}, downloadLimits{file: DownloadFileLimit, total: DownloadTotalLimit, removeStage: removal.remove},
		archiveExtractor{fileLimit: DownloadFileLimit, totalLimit: 1, link: (*os.Root).Link})
	for _, stage := range removal.stages {
		t.Cleanup(func() { _ = os.RemoveAll(stage) })
	}
	var limitErr *LimitError
	if len(removal.stages) != 1 || connect.CodeOf(err) != connect.CodeFailedPrecondition || !errors.As(err, &limitErr) {
		t.Fatalf("download error = %v (code %v, stages %v), want failed_precondition wrapping *LimitError", err, connect.CodeOf(err), removal.stages)
	}
	if !strings.Contains(err.Error(), removal.stages[0]) {
		t.Errorf("error %q does not name the stage %s", err, removal.stages[0])
	}
}

func TestDownloadRemovesStageOnNormalRuns(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, posixGuestOS())
	if err := os.WriteFile(filepath.Join(ds.GetWorkspacePath(), "guest.txt"), []byte("downloaded"), 0o600); err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	res, err := c.Download(t.Context(), DownloadParams{
		OrganizationID: org, DevSessionID: ds.GetDevSessionId(),
		GuestPath: "guest.txt", LocalPath: filepath.Join(parent, "out.txt"),
	})
	if err != nil || res == nil || len(res.Warnings) != 0 {
		t.Fatalf("download = %+v, %v, want no warnings", res, err)
	}
	if entries, err := os.ReadDir(parent); err != nil || len(entries) != 1 {
		t.Errorf("parent entries = %v, %v, want only the result", entries, err)
	}
}
