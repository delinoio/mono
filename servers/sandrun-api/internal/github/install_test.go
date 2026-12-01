// SPDX-License-Identifier: FSL-1.1-ALv2

package github

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func TestInstallCommandUnixCacheFileTypes(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix cache test requires /bin/sh")
	}
	for _, tc := range []struct {
		name        string
		directory   string
		nonExecFile string
		wantExit    int
	}{
		{name: "cached"},
		{name: "launcher-directory", directory: "run.sh", wantExit: 17},
		{name: "listener-directory", directory: "bin/Runner.Listener", wantExit: 17},
		{name: "launcher-not-executable", nonExecFile: "run.sh", wantExit: 17},
		{name: "listener-not-executable", nonExecFile: "bin/Runner.Listener", wantExit: 17},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "bin"), 0o700); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"run.sh", "bin/Runner.Listener"} {
				path := filepath.Join(dir, name)
				if name == tc.directory {
					if err := os.Mkdir(path, 0o700); err != nil {
						t.Fatal(err)
					}
					continue
				}
				mode := os.FileMode(0o700)
				if name == tc.nonExecFile {
					mode = 0o600
				}
				if err := os.WriteFile(path, nil, mode); err != nil {
					t.Fatal(err)
				}
			}
			install := InstallCommand(sandrunv1.GuestOs_GUEST_OS_LINUX)
			// Stop before downloading if the installer rejects the cache.
			script := "curl() { return 17; }\n" + strings.Replace(install[2], "dir="+unixRunnerDir, `dir="$SANDRUN_TEST_RUNNER_DIR"`, 1)
			cmd := exec.CommandContext(t.Context(), install[0], install[1], script)
			cmd.Env = append(os.Environ(), "SANDRUN_TEST_RUNNER_DIR="+dir)
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if tc.wantExit == 0 && err == nil || errors.As(err, &exit) && exit.ExitCode() == tc.wantExit {
				return
			}
			t.Fatalf("installer error = %v, want exit %d\n%s", err, tc.wantExit, out)
		})
	}
}

// TestRunnerChecksums fails when Renovate (or a person) changes the pinned
// runner version without the checksums of the new release archives.
func TestRunnerChecksums(t *testing.T) {
	t.Parallel()
	if RunnerVersion != runnerChecksumsVersion {
		t.Fatalf("RunnerVersion %s has no checksums (runnerSHA256 is for %s): copy the sha256 values of the six archives from the release notes of v%s",
			RunnerVersion, runnerChecksumsVersion, RunnerVersion)
	}
	for _, platform := range []string{"linux-x64", "linux-arm64", "osx-x64", "osx-arm64", "win-x64", "win-arm64"} {
		if sum := runnerSHA256[platform]; len(sum) != 64 || strings.Trim(sum, "0123456789abcdef") != "" {
			t.Errorf("%s: invalid sha256 %q", platform, sum)
		}
	}
}

func TestInstallAndStartCommands(t *testing.T) {
	t.Parallel()
	releaseURL := "https://github.com/actions/runner/releases/download/v" + RunnerVersion + "/"
	for _, tc := range []struct {
		guest       sandrunv1.GuestOs
		program     string
		asset, sums []string
		start       string
	}{
		{sandrunv1.GuestOs_GUEST_OS_LINUX, "/bin/sh", []string{"actions-runner-linux-$arch-" + RunnerVersion + ".tar.gz", "installdependencies.sh", "/opt/actions-runner"},
			[]string{runnerSHA256["linux-x64"], runnerSHA256["linux-arm64"]}, "./run.sh --jitconfig"},
		{sandrunv1.GuestOs_GUEST_OS_MACOS, "/bin/sh", []string{"actions-runner-osx-$arch-" + RunnerVersion + ".tar.gz", "/opt/actions-runner"},
			[]string{runnerSHA256["osx-x64"], runnerSHA256["osx-arm64"]}, "./run.sh --jitconfig"},
		{sandrunv1.GuestOs_GUEST_OS_WINDOWS, "powershell.exe", []string{"actions-runner-win-$a-" + RunnerVersion + ".zip", `C:\actions-runner`, "Get-FileHash", "Set-Acl"},
			[]string{runnerSHA256["win-x64"], runnerSHA256["win-arm64"]}, "run.cmd --jitconfig"},
	} {
		install := InstallCommand(tc.guest)
		joined := strings.Join(install, " ")
		if install[0] != tc.program || !strings.Contains(joined, releaseURL) {
			t.Errorf("%v install %v", tc.guest, install)
		}
		for _, s := range append(tc.asset, tc.sums...) {
			if !strings.Contains(joined, s) {
				t.Errorf("%v install lacks %q", tc.guest, s)
			}
		}
		if tc.guest == sandrunv1.GuestOs_GUEST_OS_MACOS && strings.Contains(joined, "installdependencies") {
			t.Error("macOS runs the Linux dependency installer")
		}
		start := strings.Join(StartCommand(tc.guest), " ")
		if !strings.Contains(start, tc.start) || !strings.Contains(start, JITFilePath(tc.guest)) || !strings.Contains(start, logFileName) {
			t.Errorf("%v start %q", tc.guest, start)
		}
	}
	if JITFilePath(sandrunv1.GuestOs_GUEST_OS_WINDOWS) != `C:\actions-runner\.sandrun-jitconfig` || LogFilePath(sandrunv1.GuestOs_GUEST_OS_LINUX) != "/opt/actions-runner/sandrun-runner.log" {
		t.Fatal("paths")
	}
}
