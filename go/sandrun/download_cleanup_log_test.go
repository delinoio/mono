// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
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

// assertCleanupExitLog requires one clean-up failure record with a nonzero
// exit_code and no Connect code.
func assertCleanupExitLog(t *testing.T, logs, msg string) {
	t.Helper()
	for _, problem := range cleanupExitLogProblems(logs, msg) {
		t.Error(problem)
	}
}

// cleanupExitLogProblems returns every way logs deviates from exactly one
// msg record that has a nonzero exit_code and no Connect code. It is separate
// from assertCleanupExitLog so a test can check that the check rejects a
// record.
func cleanupExitLogProblems(logs, msg string) []string {
	var problems []string
	var found int
	for line := range strings.SplitSeq(logs, "\n") {
		if !strings.Contains(line, `"msg":"`+msg+`"`) {
			continue
		}
		found++
		if !strings.Contains(line, `"exit_code":`) || strings.Contains(line, `"exit_code":0`) {
			problems = append(problems, fmt.Sprintf("clean-up log %s lacks a nonzero exit_code", line))
		}
		if strings.Contains(line, `"code"`) {
			problems = append(problems, fmt.Sprintf("clean-up log %s has a code field for a command result", line))
		}
	}
	if found != 1 {
		problems = append(problems, fmt.Sprintf("found %d %q records in %s, want 1", found, msg, logs))
	}
	return problems
}

// TestCleanupExitLogRejectsInvalidRecords is the negative control for
// assertCleanupExitLog: a record that carries only a Connect code, an exit_code
// of zero, a missing record and a duplicate record must all be reported, and
// one record with a nonzero exit_code and no code must pass.
func TestCleanupExitLogRejectsInvalidRecords(t *testing.T) {
	t.Parallel()
	for _, msg := range []string{"sandrun sync clean-up failed", "sandrun download clean-up failed"} {
		valid := `{"level":"DEBUG","msg":"` + msg + `","exit_code":1}`
		cases := []struct {
			name, logs string
			wantOK     bool
		}{
			{"nonzero exit_code without code", valid + "\n", true},
			{"code only", `{"level":"DEBUG","msg":"` + msg + `","code":"permission_denied"}` + "\n", false},
			{"zero exit_code", `{"level":"DEBUG","msg":"` + msg + `","exit_code":0}` + "\n", false},
			{"exit_code with code", `{"level":"DEBUG","msg":"` + msg + `","exit_code":1,"code":"permission_denied"}` + "\n", false},
			{"missing record", `{"level":"DEBUG","msg":"other"}` + "\n", false},
			{"duplicate record", valid + "\n" + valid + "\n", false},
		}
		for _, tc := range cases {
			t.Run(msg+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				if got := cleanupExitLogProblems(tc.logs, msg); (len(got) == 0) != tc.wantOK {
					t.Errorf("cleanupExitLogProblems(%q) = %q, want ok=%v", tc.logs, got, tc.wantOK)
				}
			})
		}
	}
}
