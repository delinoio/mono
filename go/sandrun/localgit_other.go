// SPDX-License-Identifier: Apache-2.0

//go:build !unix

package sandrun

import (
	"context"
	"os"
	"os/exec"
)

// gitDirCommand returns a Git command that works in dirPath. These systems do
// not start a process in an open directory, so only checkSyncRoot detects a
// directory that changed.
func gitDirCommand(ctx context.Context, _ *os.File, dirPath string, args []string) (*exec.Cmd, gitOutputFunc, error) {
	return exec.CommandContext(ctx, "git", append([]string{"-C", dirPath}, args...)...), plainGitOutput, nil
}
