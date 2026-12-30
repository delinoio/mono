// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"path/filepath"
	"testing"
)

func TestLauncherCommand(t *testing.T) {
	t.Parallel()
	dir := `C:\Program Files\OwnSand Agent`
	launcher := filepath.Join(dir, "ownsand-service.exe")
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{[]string{launcher, "service", "launch", "run"}, true},
		{[]string{launcher, "run"}, false},
		{[]string{`D:\ownsand-agent.exe`, "run"}, false},
		{[]string{`D:\ownsand-service.exe`, "service", "launch", "run"}, false},
		{[]string{launcher, "service", "launch", "run", "--no-color"}, false},
		{nil, false},
	} {
		if got := isLauncherCommand(tc.args, dir); got != tc.want {
			t.Errorf("isLauncherCommand(%q) = %v, want %v", tc.args, got, tc.want)
		}
	}
}
