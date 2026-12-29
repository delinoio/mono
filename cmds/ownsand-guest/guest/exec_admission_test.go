// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package guest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestExecStartRequestAfterHelperRestartStartsNoSecondCommand checks that a
// replacement helper rejects the start request of an exec that the earlier
// helper admitted, because the agent sends that request again after a stream
// failed before any event arrived.
func TestExecStartRequestAfterHelperRestartStartsNoSecondCommand(t *testing.T) {
	t.Parallel()
	stateDir, dir := t.TempDir(), t.TempDir()
	runs := filepath.Join(dir, "runs")
	req := execReq(t, "/bin/sh", "-c", `echo run >> "$1"`, "sh", runs)

	first := newHarness(t, func(c *Config) { c.StateDir = stateDir })
	evs := first.runExec(req)
	if last := evs[len(evs)-1].GetExited(); last == nil || last.GetExitCode() != 0 {
		t.Fatalf("events %v", evs)
	}
	// The replacement helper starts after the earlier one released the state
	// directory, like the init process of a Linux guest restarts it.
	first.srv.execs.wg.Wait()
	first.srv.Close()

	second := newHarness(t, func(c *Config) { c.StateDir = stateDir })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s := second.open(ctx)
	defer s.s.CloseRequest()
	s.send(1, req)
	f := s.recv()
	if f.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("frame %v, want a NOT_FOUND error", f)
	}
	// An unrelated exec still starts.
	other := second.runExec(execReq(t, "/bin/sh", "-c", "exit 0"))
	if last := other[len(other)-1].GetExited(); last == nil {
		t.Fatalf("events %v", other)
	}
	out, err := os.ReadFile(runs)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(out), "run"); got != 1 {
		t.Fatalf("command ran %d times, want 1", got)
	}
}

// TestExecAdmissionEndsAfterRetention checks that the sweep removes the
// admission of an exec that it forgets, and the adopted admission of an
// earlier helper, so that the directory does not grow.
func TestExecAdmissionEndsAfterRetention(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	adopted := execAdmissionKey("earlier-helper-exec")
	dir := filepath.Join(stateDir, execAdmissionDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, adopted+execAdmissionSuffix), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(c *Config) { c.StateDir = stateDir })
	req := execReq(t, "/bin/sh", "-c", "exit 0")
	h.runExec(req)
	files := func() int {
		items, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		return len(items)
	}
	if got := files(); got != 2 {
		t.Fatalf("%d admission files, want 2", got)
	}
	h.srv.execs.sweep(h.clock.Now().Add(h.srv.execs.retention + time.Minute))
	if got := files(); got != 0 {
		t.Fatalf("%d admission files after the retention time, want 0", got)
	}
	// The retention time also ends the rejection of the adopted exec_id.
	if l, _ := h.srv.execs.start(&ownsandv1.ExecRequest{SandboxId: testSandbox, ExecId: "earlier-helper-exec", Command: []string{"/bin/sh", "-c", "exit 0"}}); l == nil {
		t.Fatal("an adopted exec_id is still rejected after the retention time")
	}
	h.srv.execs.wg.Wait()
}
