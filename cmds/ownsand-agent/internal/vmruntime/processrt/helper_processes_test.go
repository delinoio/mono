// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"os/exec"
	"testing"
)

// TestHelperProcessesOfFindsALongPathProcessAtNarrowWidth starts a process
// whose command line holds a sandbox path longer than 80 columns and checks
// that the listing finds it while it runs and not after it ended, whatever
// COLUMNS says.
func TestHelperProcessesOfFindsALongPathProcessAtNarrowWidth(t *testing.T) {
	// Not parallel: t.Setenv changes the environment of the ps child process.
	for _, columns := range []string{"80", "1000"} {
		t.Run("COLUMNS="+columns, func(t *testing.T) {
			t.Setenv("COLUMNS", columns)
			dir := longSandboxDir(t)
			// The directory is an argument of the shell, so it ends the
			// command line, beyond column 80. The shell loops instead of
			// running a single command: a shell that ends in one command
			// may exec it (macOS does) and replace its own argv, which would
			// drop the directory from the process listing.
			cmd := exec.Command("sh", "-c", "while :; do sleep 1; done", "sh", "--state-dir="+dir)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			var reaped bool
			stop := func() {
				if !reaped {
					reaped = true
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
			}
			t.Cleanup(stop)
			if lines := helperProcessesOf(t, dir); len(lines) != 1 {
				t.Fatalf("helperProcessesOf while the process runs = %q; want one line", lines)
			}
			stop()
			if lines := helperProcessesOf(t, dir); len(lines) != 0 {
				t.Fatalf("helperProcessesOf after the process ended = %q; want none", lines)
			}
		})
	}
}
