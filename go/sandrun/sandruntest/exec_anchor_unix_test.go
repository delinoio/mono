// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package sandruntest

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// installPathTool links the host program name into dir, so a test can build a
// PATH that holds the tools it needs but does not contain /bin.
func installPathTool(t *testing.T, dir, name string) string {
	t.Helper()
	real, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("the host has no %s: %v", name, err)
	}
	path := filepath.Join(dir, name)
	if err := os.Symlink(real, path); err != nil {
		t.Fatal(err)
	}
	return path
}

func installFakeCat(t *testing.T, dir string) string { return installPathTool(t, dir, "cat") }

func TestFindExecAnchor(t *testing.T) {
	pathDir := t.TempDir()
	pathCat := installFakeCat(t, pathDir)
	t.Setenv("PATH", pathDir)

	preferred := filepath.Join(t.TempDir(), "preferred-cat")
	if err := os.WriteFile(preferred, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := findExecAnchor(preferred); err != nil || got != preferred {
		t.Errorf("findExecAnchor with an existing preferred anchor = %q, %v; want %q", got, err, preferred)
	}
	if got, err := findExecAnchor(filepath.Join(t.TempDir(), "missing")); err != nil || got != pathCat {
		t.Errorf("findExecAnchor with only a PATH cat = %q, %v; want %q", got, err, pathCat)
	}

	unusable := writeNonExecutableAnchor(t)
	if got, err := findExecAnchor(unusable); err != nil || got != pathCat {
		t.Errorf("findExecAnchor with a preferred anchor that cannot run = %q, %v; want %q", got, err, pathCat)
	}

	t.Setenv("PATH", t.TempDir())
	var unusableErr *execAnchorError
	if _, err := findExecAnchor(unusable); !errors.As(err, &unusableErr) {
		t.Errorf("findExecAnchor without any usable cat = %v, want an anchor error", err)
	}
	_, err := findExecAnchor(filepath.Join(t.TempDir(), "missing"))
	var anchorErr *execAnchorError
	if !errors.As(err, &anchorErr) || !strings.Contains(err.Error(), `"cat"`) {
		t.Fatalf("findExecAnchor without any cat = %v, want an anchor error that names cat", err)
	}
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
		t.Errorf("anchor error %v matches a requested-program failure", err)
	}
}

// writeNonExecutableAnchor returns a regular file without execute permission,
// which stands for a preferred anchor that the host cannot run.
func writeNonExecutableAnchor(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "preferred-cat")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestExecWithNonExecutablePreferredAnchor runs a command on a host whose
// preferred anchor exists but cannot run.
func TestExecWithNonExecutablePreferredAnchor(t *testing.T) {
	pathDir := t.TempDir()
	installFakeCat(t, pathDir)
	t.Setenv("PATH", pathDir)
	preferred := writeNonExecutableAnchor(t)
	s := New()
	t.Cleanup(s.Close)
	s.guest.resolveExecAnchor = func() (string, error) { return findExecAnchor(preferred) }
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, ds := createExecTestSession(t, ctx, s, t.TempDir())
	stream, err := client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
		OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(), ExecId: s.newID(),
		Command: []string{"/bin/sh", "-c", "exit 3"},
	}))
	events := receiveExecEvents(t, stream, err)
	if events[0].GetStarted() == nil || events[len(events)-1].GetExited().GetExitCode() != 3 {
		t.Fatalf("events = %v, want Started and exit code 3", events)
	}
}

// TestExecWithPathOnlyAnchor runs a command and a group cancellation on a host
// whose anchor is not /bin/cat.
func TestExecWithPathOnlyAnchor(t *testing.T) {
	pathDir := t.TempDir()
	pathCat := installFakeCat(t, pathDir)
	// The group fixture script starts sleep from the inherited PATH.
	installPathTool(t, pathDir, "sleep")
	t.Setenv("PATH", pathDir)
	s := New()
	t.Cleanup(s.Close)
	var resolved string
	s.guest.resolveExecAnchor = func() (string, error) {
		path, err := findExecAnchor(filepath.Join(t.TempDir(), "missing"))
		resolved = path
		return path, err
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	workspace := t.TempDir()
	client, ds := createExecTestSession(t, ctx, s, workspace)
	pids := newExecGroupPIDFile(t, workspace)

	// A command that exits starts, prints and exits through the PATH anchor.
	stream, err := client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
		OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(), ExecId: s.newID(),
		Command: []string{"/bin/sh", "-c", "printf hello; exit 3"},
	}))
	events := receiveExecEvents(t, stream, err)
	last := events[len(events)-1]
	if events[0].GetStarted() == nil || last.GetExited().GetExitCode() != 3 {
		t.Fatalf("events = %v, want Started and exit code 3", events)
	}
	if resolved != pathCat {
		t.Errorf("anchor = %q, want the PATH cat %q", resolved, pathCat)
	}

	// Closing the server cancels the whole group, including the descendant.
	stream, err = client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
		OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(), ExecId: streamTestExecID,
		Command: []string{"/bin/sh", "-c", execGroupSetup + "; wait"},
		Env:     map[string]string{"PID_FILE": pids.path},
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	leader, child := readExecGroupPIDs(t, pids.path)
	groupID, err := syscall.Getpgid(child)
	if err != nil {
		t.Fatal(err)
	}
	if groupID == leader || syscall.Kill(groupID, 0) != nil {
		t.Fatalf("process group %d has no running anchor for command %d", groupID, leader)
	}
	s.Close()
	final := s.guest.execs[streamTestExecID].final
	if got := final.GetExited().GetSignal(); got != int32(syscall.SIGKILL) {
		t.Errorf("terminal event = %v, want SIGKILL", final)
	}
	waitForExecTestProcessExit(t, leader)
	waitForExecTestProcessExit(t, child)
	pids.childExited = true
	if !errors.Is(syscall.Kill(groupID, 0), syscall.ESRCH) {
		t.Errorf("process group anchor %d was not reaped", groupID)
	}
}

func TestExecAnchorFailureIsNotProgramNotFound(t *testing.T) {
	t.Parallel()
	missingAnchor := filepath.Join(t.TempDir(), "missing-anchor")
	for _, tc := range []struct {
		name    string
		anchor  string
		resolve func() (string, error)
	}{
		{"unresolvable anchor", `"cat"`, func() (string, error) {
			return "", &execAnchorError{anchor: "cat", err: exec.ErrNotFound}
		}},
		{"anchor that cannot start", missingAnchor, func() (string, error) { return missingAnchor, nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := New()
			t.Cleanup(s.Close)
			s.guest.resolveExecAnchor = tc.resolve
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			workspace := t.TempDir()
			client, ds := createExecTestSession(t, ctx, s, workspace)
			stream, err := client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
				OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(), ExecId: s.newID(),
				Command: []string{"/bin/sh", "-c", "exit 0"},
			}))
			events := receiveExecEvents(t, stream, err)
			failed := events[len(events)-1].GetFailed()
			if failed.GetReason() != sandrunv1.ExecFailureReason_EXEC_FAILURE_REASON_OTHER ||
				!strings.Contains(failed.GetMessage(), "process group anchor") || !strings.Contains(failed.GetMessage(), tc.anchor) {
				t.Errorf("events = %v, want an OTHER failure that names the anchor", events)
			}
		})
	}
}

// TestExecMissingProgramWithPathOnlyAnchor checks that the anchor change keeps
// reporting a missing requested executable as PROGRAM_NOT_FOUND.
func TestExecMissingProgramWithPathOnlyAnchor(t *testing.T) {
	pathDir := t.TempDir()
	installFakeCat(t, pathDir)
	t.Setenv("PATH", pathDir)
	s := New()
	t.Cleanup(s.Close)
	s.guest.resolveExecAnchor = func() (string, error) { return findExecAnchor(filepath.Join(t.TempDir(), "missing")) }
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	workspace := t.TempDir()
	client, ds := createExecTestSession(t, ctx, s, workspace)
	for _, program := range []string{filepath.Join(workspace, "missing-program"), "sandruntest-missing-program"} {
		stream, err := client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
			OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(), ExecId: s.newID(),
			Command: []string{program},
		}))
		events := receiveExecEvents(t, stream, err)
		if got := events[len(events)-1].GetFailed().GetReason(); got != sandrunv1.ExecFailureReason_EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND {
			t.Errorf("program %q events = %v, want PROGRAM_NOT_FOUND", program, events)
		}
	}
}

// A group signal reaches the members one at a time. A shell that waits for a
// descendant must not report that wait as its own exit when the descendant dies
// first.
func TestExecGroupCancelKillsTheCommandBeforeItsDescendants(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("/bin/sh", "-c", `sleep 30 >/dev/null & echo "$!"; wait`)
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	group := &execGroup{}
	if err := group.start(t.Context(), cmd); err != nil {
		t.Fatal(err)
	}
	defer group.release()
	var descendant int
	if _, err := fmt.Fscan(output, &descendant); err != nil {
		t.Fatal(err)
	}
	group.signalGroup = func(pgid int) error {
		if err := syscall.Kill(descendant, syscall.SIGKILL); err != nil {
			t.Error(err)
		}
		// Deliver the other signals only after the shell had the time to end.
		for end := time.Now().Add(5 * time.Second); !execChildExited(cmd.Process.Pid, group.processStartTime); time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Error("the shell did not exit")
				break
			}
		}
		return syscall.Kill(-pgid, syscall.SIGKILL)
	}
	if err := group.cancel(true); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() || status.Signal() != syscall.SIGKILL {
		t.Fatalf("shell state = %v, want SIGKILL", cmd.ProcessState)
	}
}
