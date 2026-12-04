// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux

package guest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// writeMissingInterpreterScript writes an executable script whose shebang names
// an interpreter that does not exist, and returns the script path.
func writeMissingInterpreterScript(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "script")
	body := "#!" + filepath.Join(dir, "no-such-interpreter") + "\n"
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func lastFailure(t *testing.T, evs []*ownsandv1.ExecEvent) *ownsandv1.ExecFailed {
	t.Helper()
	f := evs[len(evs)-1].GetFailed()
	if f == nil {
		t.Fatalf("events %v: no failure", evs)
	}
	return f
}

func TestExecMissingInterpreterReportsOther(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	script := writeMissingInterpreterScript(t, dir)
	h := newHarness(t, nil)

	// Absolute program path.
	f := lastFailure(t, h.runExec(execReq(t, script)))
	if f.GetReason() != ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_OTHER {
		t.Fatalf("reason %v, message %q", f.GetReason(), f.GetMessage())
	}
	if f.GetMessage() != "program interpreter is not available" || strings.Contains(f.GetMessage(), dir) {
		t.Fatalf("message %q", f.GetMessage())
	}

	// Relative program path resolved in the working directory.
	req := execReq(t, "./script")
	req.WorkingDirectory = dir
	f = lastFailure(t, h.runExec(req))
	if f.GetReason() != ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_OTHER {
		t.Fatalf("relative: reason %v, message %q", f.GetReason(), f.GetMessage())
	}
}

func TestExecMissingProgramStillReportsNotFound(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	h := newHarness(t, nil)

	f := lastFailure(t, h.runExec(execReq(t, filepath.Join(dir, "absent"))))
	if f.GetReason() != ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND {
		t.Fatalf("reason %v, message %q", f.GetReason(), f.GetMessage())
	}
	req := execReq(t, "./absent")
	req.WorkingDirectory = dir
	f = lastFailure(t, h.runExec(req))
	if f.GetReason() != ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND {
		t.Fatalf("relative: reason %v, message %q", f.GetReason(), f.GetMessage())
	}
}
