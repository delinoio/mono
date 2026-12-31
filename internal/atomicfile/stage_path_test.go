// SPDX-License-Identifier: Apache-2.0

package atomicfile

import (
	"strings"
	"testing"
)

func TestWindowsStagePathNormalizesRelativeLongNames(t *testing.T) {
	t.Parallel()
	longWorkDir := `C:\` + strings.Repeat("deep", 70)
	longResolve := func(name string) (string, error) {
		return longWorkDir + `\` + strings.ReplaceAll(name, "/", `\`), nil
	}
	shortResolve := func(name string) (string, error) {
		return `C:\short\` + name, nil
	}
	cases := []struct {
		name    string
		arg     string
		resolve func(string) (string, error)
		want    string
	}{
		{
			name:    "relative short resolved under deep working directory",
			arg:     `p`,
			resolve: longResolve,
			want:    `\\?\` + longWorkDir + `\p`,
		},
		{
			name:    "relative long resolved under deep working directory",
			arg:     `sub/p`,
			resolve: longResolve,
			want:    `\\?\` + longWorkDir + `\sub\p`,
		},
		{
			name:    "relative short resolved short stays relative",
			arg:     `p`,
			resolve: shortResolve,
			want:    `p`,
		},
		{
			name: `absolute long normalized`,
			arg:  `C:/` + strings.Repeat("deep/", 60) + `p`,
			want: `\\?\C:\` + strings.Repeat(`deep\`, 60) + `p`,
		},
		{
			name: `UNC long`,
			arg:  `\\server\share\` + strings.Repeat(`dir\`, 80) + `p`,
			want: `\\?\UNC\server\share\` + strings.Repeat(`dir\`, 80) + `p`,
		},
		{
			name: `already extended preserved`,
			arg:  `\\?\C:\long\path`,
			want: `\\?\C:\long\path`,
		},
		{
			name: `device namespace preserved`,
			arg:  `\\.\PhysicalDrive0`,
			want: `\\.\PhysicalDrive0`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			resolve := tc.resolve
			if resolve == nil {
				resolve = longResolve
			}
			got := windowsStagePathWith(tc.arg, resolve)
			if got != tc.want {
				t.Fatalf("windowsStagePathWith(%q) = %q, want %q", tc.arg, got, tc.want)
			}
		})
	}
}
