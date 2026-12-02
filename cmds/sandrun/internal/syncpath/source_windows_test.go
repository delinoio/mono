// SPDX-License-Identifier: Apache-2.0

//go:build windows

package syncpath

import (
	"path/filepath"
	"testing"
)

// Drive-relative paths only exist on Windows, so these fixtures run natively there.
func TestFromWorkDirDriveRelative(t *testing.T) {
	t.Parallel()
	workDir := `C:\work\repo`
	tests := []struct{ name, path, want string }{
		{"same drive", `C:checkout`, `C:\work\repo\checkout`},
		{"same drive nested", `C:out\sub`, `C:\work\repo\out\sub`},
		{"same drive parent", `C:..\sibling`, `C:\work\sibling`},
		{"same drive other case", `c:checkout`, `C:\work\repo\checkout`},
		{"same drive bare", `C:`, `C:\work\repo`},
		{"absolute", `C:\abs\dir`, `C:\abs\dir`},
		{"ordinary relative", `checkout`, `C:\work\repo\checkout`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := FromWorkDir(workDir, tt.path); got != tt.want {
				t.Errorf("FromWorkDir(%q, %q) = %q, want %q", workDir, tt.path, got, tt.want)
			}
		})
	}
}

// A different drive resolves against that drive's current directory, which the
// operating system owns; the helper must defer to filepath.Abs and never prefix
// the working directory.
func TestFromWorkDirOtherDrive(t *testing.T) {
	t.Parallel()
	workDir := `C:\work\repo`
	want, err := filepath.Abs(`D:checkout`)
	if err != nil {
		t.Fatal(err)
	}
	if got := FromWorkDir(workDir, `D:checkout`); got != want {
		t.Errorf("FromWorkDir other drive = %q, want %q", got, want)
	}
}
