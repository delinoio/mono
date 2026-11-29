// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/delinoio/mono/go/ownsand"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func TestStartScriptWindowsPowerShell(t *testing.T) {
	t.Parallel()
	const stderr = "runner stderr fixture"
	for _, tc := range []struct {
		name     string
		fixture  string
		exitCode int64
		stderr   string
	}{
		{name: "missing executable", exitCode: 1},
		{name: "exit zero", fixture: "@exit /b 0\r\n"},
		{name: "exit seven", fixture: "@exit /b 7\r\n", exitCode: 7},
		{name: "stderr with exit zero", fixture: "@echo " + stderr + " 1>&2\r\n@exit /b 0\r\n", stderr: stderr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			program := filepath.Join(dir, "missing.exe")
			if tc.fixture != "" {
				program = filepath.Join(dir, "runner.cmd")
				if err := os.WriteFile(program, []byte(tc.fixture), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(dir, CredentialFile), []byte("fixture"), 0o600); err != nil {
				t.Fatal(err)
			}
			args := Command(windows, StartScript(windows, Program{
				Dir: dir, CredentialEnv: "SANDRUN_TEST_CREDENTIAL", Args: []string{program},
			}))
			out, err := exec.CommandContext(t.Context(), args[0], args[1:]...).CombinedOutput()
			var code int64
			if err != nil {
				var exit *exec.ExitError
				if !errors.As(err, &exit) {
					t.Fatal(err)
				}
				code = int64(exit.ExitCode())
			}
			if code != tc.exitCode {
				t.Fatalf("PowerShell exit code = %d, want %d. Output: %s", code, tc.exitCode, out)
			}

			wantState, wantReason := sandrunv1.RequestState_REQUEST_STATE_ENDED, sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED
			if tc.exitCode != 0 {
				wantState, wantReason = sandrunv1.RequestState_REQUEST_STATE_FAILED, sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST
			}
			end, keep := (&Adapter{}).ProgramExited(nil, &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: &code})
			if keep || end.State != wantState || end.Reason != wantReason {
				t.Fatalf("ProgramExited = (%+v, %t), want %s / %s and keep=false", end, keep, wantState, wantReason)
			}

			if tc.stderr != "" {
				log, err := os.ReadFile(filepath.Join(dir, LogFile))
				if err != nil {
					t.Fatal(err)
				}
				// Windows PowerShell redirection writes UTF-16LE. Match the ASCII marker.
				if !strings.Contains(strings.ReplaceAll(string(log), "\x00", ""), tc.stderr) {
					t.Fatalf("runner log does not contain %q", tc.stderr)
				}
				if len(out) != 0 {
					t.Fatalf("stderr reached the exec stream: %s", out)
				}
			}
		})
	}
}
