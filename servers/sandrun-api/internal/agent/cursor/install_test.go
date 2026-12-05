// SPDX-License-Identifier: FSL-1.1-ALv2

package cursor

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
)

func TestInstallScriptPOSIX(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test")
	}
	for _, tc := range []struct {
		name           string
		stagingFails   bool
		downloadCode   int
		installer      string
		preinstalled   bool
		staleCLI       bool
		wantCode       int
		wantBashCalled bool
	}{
		{name: "failed staging", stagingFails: true, wantCode: 12},
		{name: "failed download", downloadCode: 22, wantCode: 12},
		{name: "partial download", downloadCode: 18, installer: ": > \"$HOME/marker\"\nexit 0\n", wantCode: 12},
		{name: "failed installer", installer: "exit 5", wantCode: 12, wantBashCalled: true},
		{name: "missing CLI", installer: "exit 0", wantCode: 13, wantBashCalled: true},
		{name: "installed CLI", installer: `printf '#!/bin/sh\nexit 0\n' > "$HOME/.local/bin/agent"
chmod +x "$HOME/.local/bin/agent"`, wantBashCalled: true},
		// A broken `agent` later on PATH is remembered by the shell's command
		// hash when the first probe runs it. The final probe must still reach
		// the working launcher the installer put earlier on PATH.
		{name: "installed CLI before a broken CLI on PATH", staleCLI: true, installer: `printf '#!/bin/sh\nexit 0\n' > "$HOME/.local/bin/agent"
chmod +x "$HOME/.local/bin/agent"`, wantBashCalled: true},
		{name: "broken CLI on PATH without a new CLI", staleCLI: true, installer: "exit 0", wantCode: 13, wantBashCalled: true},
		{name: "preinstalled CLI", preinstalled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			bin := filepath.Join(home, ".local", "bin")
			tmp := filepath.Join(home, "installer files")
			for _, dir := range []string{bin, tmp} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}

			stub := func(name, body string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			stub("curl", `: > "$HOME/curl.called"
if [ "${3:-}" = -o ]; then
  printf '%s' "$INSTALLER" > "$4"
else
  printf '%s' "$INSTALLER"
fi
exit "$DOWNLOAD_CODE"`)
			stub("bash", `: > "$HOME/bash.called"
exec /bin/sh "$@"`)
			if tc.preinstalled {
				stub("agent", "exit 0")
			}
			path := bin
			if tc.staleCLI {
				stale := filepath.Join(home, "stale bin")
				if err := os.MkdirAll(stale, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(stale, "agent"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
					t.Fatal(err)
				}
				path = bin + string(os.PathListSeparator) + stale
			}
			commands := []string{"rm", "chmod"}
			if tc.stagingFails {
				stub("mktemp", "exit 1")
			} else {
				commands = append(commands, "mktemp")
			}
			for _, name := range commands {
				target, err := exec.LookPath(name)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, filepath.Join(bin, name)); err != nil {
					t.Fatal(err)
				}
			}

			guest := sandrunv1.GuestOs_GUEST_OS_LINUX
			command := agent.Command(guest, InstallScript(guest))
			cmd := exec.Command(command[0], command[1:]...)
			cmd.Env = []string{
				"HOME=" + home,
				"PATH=" + path,
				"TMPDIR=" + tmp,
				"INSTALLER=" + tc.installer,
				"DOWNLOAD_CODE=" + strconv.Itoa(tc.downloadCode),
			}
			out, err := cmd.CombinedOutput()
			var exitErr *exec.ExitError
			code := 0
			if errors.As(err, &exitErr) {
				code = exitErr.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if code != tc.wantCode {
				t.Errorf("exit code = %d, want %d; output: %s", code, tc.wantCode, out)
			}
			for name, want := range map[string]bool{
				"curl.called": !tc.preinstalled && !tc.stagingFails,
				"bash.called": tc.wantBashCalled,
				"marker":      false,
			} {
				_, err := os.Stat(filepath.Join(home, name))
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
				if exists := err == nil; exists != want {
					t.Errorf("%s exists = %t, want %t", name, exists, want)
				}
			}
			files, err := os.ReadDir(tmp)
			if err != nil {
				t.Fatal(err)
			}
			if len(files) != 0 {
				t.Errorf("temporary files remain: %v", files)
			}
		})
	}
}
