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

// symlinkDotDotFixture returns a directory spelling that leaves a symlink
// through dot-dot, and the directory that the kernel resolves it to. A lexical
// cleanup of the spelling names base instead, which is a different directory.
func symlinkDotDotFixture(t *testing.T) (base, spelling, resolved string) {
	t.Helper()
	base = t.TempDir()
	resolved = filepath.Join(base, "real")
	if err := os.MkdirAll(filepath.Join(resolved, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(resolved, "sub"), filepath.Join(base, "link")); err != nil {
		t.Fatal(err)
	}
	// filepath.Join would clean the dot-dot component away.
	return base, base + "/link/..", resolved
}

func TestExecMissingInterpreterThroughSymlinkDotDot(t *testing.T) {
	t.Parallel()
	base, spelling, resolved := symlinkDotDotFixture(t)
	writeMissingInterpreterScript(t, resolved)
	h := newHarness(t, nil)

	for name, c := range map[string]struct{ program, dir string }{
		"working directory": {program: "./script", dir: spelling},
		"program path":      {program: "link/../script", dir: base},
	} {
		req := execReq(t, c.program)
		req.WorkingDirectory = c.dir
		f := lastFailure(t, h.runExec(req))
		if f.GetReason() != ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_OTHER ||
			f.GetMessage() != "program interpreter is not available" {
			t.Errorf("%s: reason %v, message %q", name, f.GetReason(), f.GetMessage())
		}
	}
}

func TestExecMissingProgramThroughSymlinkDotDotReportsNotFound(t *testing.T) {
	t.Parallel()
	base, spelling, _ := symlinkDotDotFixture(t)
	// The script exists only where a lexically cleaned path would look.
	writeMissingInterpreterScript(t, base)
	h := newHarness(t, nil)

	for name, c := range map[string]struct{ program, dir string }{
		"working directory": {program: "./script", dir: spelling},
		"program path":      {program: "link/../script", dir: base},
	} {
		req := execReq(t, c.program)
		req.WorkingDirectory = c.dir
		f := lastFailure(t, h.runExec(req))
		if f.GetReason() != ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND {
			t.Errorf("%s: reason %v, message %q", name, f.GetReason(), f.GetMessage())
		}
	}
}
