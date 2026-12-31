// SPDX-License-Identifier: FSL-1.1-ALv2

package devsession

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

func TestMkdirCommand(t *testing.T) {
	t.Parallel()
	t.Run("Windows", func(t *testing.T) {
		got := MkdirCommand(sandrunv1.GuestOs_GUEST_OS_WINDOWS, `C:\Users\O'Brien’s test\ws`)
		want := []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
			`$workspace = 'C:\Users\O''Brien’’s test\ws'; ` +
				`if (-not (Test-Path -LiteralPath $workspace)) { New-Item -ItemType Directory -Force -Path $workspace -ErrorAction Stop | Out-Null }; ` +
				`if (-not (Test-Path -LiteralPath $workspace -PathType Container)) { throw 'The workspace path is not a directory.' }`}
		if !slices.Equal(got, want) {
			t.Fatalf("MkdirCommand = %q, want %q", got, want)
		}
	})

	const path = "/home/O’Brien/work space"
	for _, guest := range []sandrunv1.GuestOs{sandrunv1.GuestOs_GUEST_OS_LINUX, sandrunv1.GuestOs_GUEST_OS_MACOS} {
		got := MkdirCommand(guest, path)
		want := []string{"mkdir", "-p", "--", path}
		if !slices.Equal(got, want) {
			t.Errorf("MkdirCommand(%v) = %q, want %q", guest, got, want)
		}
	}
}

func TestMkdirCommandWindowsFilesystem(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("requires Windows PowerShell")
	}
	run := func(path string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(t.Context(), prepareTimeout)
		defer cancel()
		command := MkdirCommand(sandrunv1.GuestOs_GUEST_OS_WINDOWS, path)
		out, err := exec.CommandContext(ctx, command[0], command[1:]...).CombinedOutput()
		if ctx.Err() != nil {
			t.Fatalf("PowerShell did not finish for %q: %v, output %s", path, ctx.Err(), out)
		}
		return out, err
	}
	const sentinel = "sentinel"
	root := t.TempDir()
	collision := filepath.Join(root, "workspace")
	if err := os.WriteFile(collision, []byte(sentinel), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := run(collision)
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() <= 0 {
		t.Fatalf("workspace file: expected a nonzero PowerShell exit, got %v, output %s", err, out)
	}
	if info, err := os.Stat(collision); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("workspace file after preparation: %v, %v", info, err)
	}
	if got, err := os.ReadFile(collision); err != nil || string(got) != sentinel {
		t.Fatalf("workspace file after preparation: contents %q, error %v", got, err)
	}

	parent := filepath.Join(root, "O'Brien test")
	workspace := filepath.Join(parent, "workspace")
	if out, err := run(workspace); err != nil {
		t.Fatalf("missing workspace: %v, output %s", err, out)
	}
	for _, path := range []string{parent, workspace} {
		if info, err := os.Stat(path); err != nil || !info.IsDir() {
			t.Fatalf("expected directory %q: %v, %v", path, info, err)
		}
	}
	file := filepath.Join(workspace, "sentinel")
	if err := os.WriteFile(file, []byte(sentinel), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := run(workspace); err != nil {
		t.Fatalf("existing workspace: %v, output %s", err, out)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != sentinel {
		t.Fatalf("file in existing workspace: contents %q, error %v", got, err)
	}
}

// TestSandboxEndedReasons maps the OwnSand end reasons to the outcome of a dev
// session and its runner.
func TestSandboxEndedReasons(t *testing.T) {
	t.Parallel()
	for reason, want := range map[ownsandv1.SandboxEndReason]work.RequestEnd{
		ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED: {State: sandrunv1.RequestState_REQUEST_STATE_ENDED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_SESSION_TTL_EXPIRED},
		ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED:  {State: sandrunv1.RequestState_REQUEST_STATE_ENDED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_SESSION_TTL_EXPIRED},
		ownsandv1.SandboxEndReason_SANDBOX_END_REASON_QUEUE_EXPIRED:    {State: sandrunv1.RequestState_REQUEST_STATE_EXPIRED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT},
		ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CANCELED:         {State: sandrunv1.RequestState_REQUEST_STATE_CANCELED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE},
		ownsandv1.SandboxEndReason_SANDBOX_END_REASON_RESTORE_FAILED:   {State: sandrunv1.RequestState_REQUEST_STATE_FAILED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_RESTORE_FAILED},
		ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE:   {State: sandrunv1.RequestState_REQUEST_STATE_FAILED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST},
		ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DEVICE_REMOVED:   {State: sandrunv1.RequestState_REQUEST_STATE_FAILED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST},
		ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED:      {State: sandrunv1.RequestState_REQUEST_STATE_FAILED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST},
	} {
		got := Adapter{}.SandboxEnded(nil, reason)
		runner := sandrunv1.RunnerState_RUNNER_STATE_FAILED
		if want.State != sandrunv1.RequestState_REQUEST_STATE_FAILED {
			runner = sandrunv1.RunnerState_RUNNER_STATE_DELETED
		}
		if got.Request != want || got.RunnerState != runner || got.KeepRequest || got.RunnerReason != sandrunv1.RunnerEndReason_RUNNER_END_REASON_SANDBOX_ENDED {
			t.Errorf("%v: %+v, want request %+v and runner %v", reason, got, want, runner)
		}
	}
}
