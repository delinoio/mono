// SPDX-License-Identifier: Apache-2.0

package syncpath

import (
	"path/filepath"
	"testing"
)

func TestFromWorkDirKeepsPlainPaths(t *testing.T) {
	t.Parallel()
	workDir := filepath.Join(t.TempDir(), "work")
	abs := filepath.Join(t.TempDir(), "abs")
	if got := FromWorkDir(workDir, ""); got != workDir {
		t.Errorf("empty path = %q, want %q", got, workDir)
	}
	if got := FromWorkDir(workDir, abs); got != abs {
		t.Errorf("absolute path = %q, want %q", got, abs)
	}
	want := filepath.Join(workDir, "sub", "dir")
	if got := FromWorkDir(workDir, filepath.Join("sub", "dir")); got != want {
		t.Errorf("relative path = %q, want %q", got, want)
	}
}
