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

// The Windows rooted-path rule is pure string logic, so this table runs on
// every platform. The native Windows fixtures cover the full FromWorkDir flow.
func TestWindowsRootedOnVolume(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, volume, path, want string
		ok                       bool
	}{
		{"backslash root", `C:`, `\checkout`, `C:\checkout`, true},
		{"slash root", `C:`, `/checkout`, `C:/checkout`, true},
		{"nested backslash", `C:`, `\artifacts\sample.txt`, `C:\artifacts\sample.txt`, true},
		{"nested slash", `C:`, `/artifacts/sample.txt`, `C:/artifacts/sample.txt`, true},
		{"bare root", `C:`, `\`, `C:\`, true},
		{"unc volume", `\\srv\share`, `\out.txt`, `\\srv\share\out.txt`, true},
		{"no working volume", ``, `\out.txt`, `\out.txt`, true},
		{"plain relative", `C:`, `checkout`, ``, false},
		{"unc path", `C:`, `\\srv\share\out.txt`, ``, false},
		{"unc slash path", `C:`, `//srv/share/out.txt`, ``, false},
		{"mixed double separator", `C:`, `\/srv`, ``, false},
		{"empty", `C:`, ``, ``, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := windowsRootedOnVolume(tt.volume, tt.path)
			if ok != tt.ok || got != tt.want {
				t.Errorf("windowsRootedOnVolume(%q, %q) = (%q, %v), want (%q, %v)", tt.volume, tt.path, got, ok, tt.want, tt.ok)
			}
		})
	}
}
