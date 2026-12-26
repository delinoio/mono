// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func TestDownloadCleanupFailureLogsExitCode(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, posixGuestOS())
	if err := os.WriteFile(filepath.Join(ds.GetWorkspacePath(), "guest.txt"), []byte("downloaded"), 0o600); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	c.logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
		env := req.GetEnv()
		if archive := env[guestEnvDLArchive]; archive != "" && env[guestEnvPath] == "" {
			// rm -f fails on a directory even when the test runs as root.
			if err := os.Remove(archive); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Error(err)
				return
			}
			if err := os.Mkdir(archive, 0o755); err != nil {
				t.Error(err)
			}
		}
	}
	dest := filepath.Join(t.TempDir(), "out.txt")
	res, err := c.Download(t.Context(), DownloadParams{
		OrganizationID: org, DevSessionID: ds.GetDevSessionId(),
		GuestPath: "guest.txt", LocalPath: dest,
	})
	if err != nil || res == nil || res.Files != 1 || res.Bytes != int64(len("downloaded")) || len(res.Warnings) != 0 {
		t.Fatalf("download = %+v, %v, want an unchanged successful result", res, err)
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != "downloaded" {
		t.Errorf("downloaded file = %q, %v", got, err)
	}
	assertCleanupExitLog(t, logs.String(), "sandrun download clean-up failed")
}

// assertCleanupExitLog requires one DEBUG clean-up failure record with a
// numeric nonzero exit_code and no top-level Connect code.
func assertCleanupExitLog(t *testing.T, logs, msg string) {
	t.Helper()
	for _, problem := range cleanupExitLogProblems(logs, msg) {
		t.Error(problem)
	}
}

// cleanupExitLogProblems returns every way logs, a slog JSON handler output,
// deviates from exactly one msg record at level DEBUG that has a numeric
// nonzero exit_code and no top-level Connect code.
func cleanupExitLogProblems(logs, msg string) []string {
	var problems []string
	var found int
	for line := range strings.SplitSeq(logs, "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			problems = append(problems, fmt.Sprintf("log line %s is not a JSON record: %v", line, err))
			continue
		}
		if record[slog.MessageKey] != msg {
			continue
		}
		found++
		if record[slog.LevelKey] != slog.LevelDebug.String() {
			problems = append(problems, fmt.Sprintf("clean-up log %s is not at level DEBUG", line))
		}
		if exitCode, ok := record["exit_code"].(float64); !ok || exitCode == 0 {
			problems = append(problems, fmt.Sprintf("clean-up log %s lacks a numeric nonzero exit_code", line))
		}
		if _, ok := record["code"]; ok {
			problems = append(problems, fmt.Sprintf("clean-up log %s has a code field for a command result", line))
		}
	}
	if found != 1 {
		problems = append(problems, fmt.Sprintf("found %d %q records in %s, want 1", found, msg, logs))
	}
	return problems
}
