// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestMain isolates Git from the host for the whole test binary. A test that
// calls t.Setenv cannot run in parallel, so newRepo must not set these
// variables for each repository.
func TestMain(m *testing.M) {
	if err := isolateGitEnvironment(); err != nil {
		fmt.Fprintf(os.Stderr, "isolate the Git environment: %v\n", err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// isolateGitEnvironment removes the host's Git configuration from the process
// environment. The SDK's Git subprocesses inherit this environment too.
func isolateGitEnvironment() error {
	for _, v := range [][2]string{
		{"GIT_CONFIG_GLOBAL", os.DevNull},
		{"GIT_CONFIG_NOSYSTEM", "1"},
		// Skip the system attributes file, which GIT_CONFIG_NOSYSTEM does not cover.
		{"GIT_ATTR_NOSYSTEM", "1"},
	} {
		if err := os.Setenv(v[0], v[1]); err != nil {
			return err
		}
	}
	if _, err := exec.LookPath("git"); err != nil {
		// newRepo skips the tests that need Git.
		return nil
	}
	out, err := exec.Command("git", "rev-parse", "--local-env-vars").Output()
	if err != nil {
		return fmt.Errorf("list the repository variables: %w", err)
	}
	// "git rev-parse --local-env-vars" omits the identity variables. They
	// can override the identity of later commits or supply invalid dates.
	names := append(strings.Fields(string(out)),
		"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_AUTHOR_DATE",
		"GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL", "GIT_COMMITTER_DATE",
	)
	for _, name := range names {
		if err := os.Unsetenv(name); err != nil {
			return err
		}
	}
	return nil
}
