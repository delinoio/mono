// SPDX-License-Identifier: Apache-2.0

package agent_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProgramFindSkipsCurrentDirectory(t *testing.T) {
	for _, test := range []struct {
		name string
		// Which directories have a program besides the current directory.
		onPath, known bool
	}{
		{name: "later PATH entry", onPath: true, known: true},
		{name: "known directory", known: true},
		{name: "nowhere else"},
	} {
		t.Run(test.name, func(t *testing.T) {
			current, onPath, home := t.TempDir(), t.TempDir(), t.TempDir()
			t.Chdir(current)
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("APPDATA", home)
			t.Setenv("LOCALAPPDATA", home)
			// "." and the empty entry both mean the current directory.
			t.Setenv("PATH", strings.Join([]string{".", "", onPath}, string(os.PathListSeparator)))
			install(t, current, "fake-agent")
			var want string
			if test.known {
				known := filepath.Join(home, ".local", "bin")
				if err := os.MkdirAll(known, 0o755); err != nil {
					t.Fatal(err)
				}
				want = install(t, known, "fake-agent")
			}
			if test.onPath {
				want = install(t, onPath, "fake-agent")
			}
			got, found := program("").Find()
			if found != (want != "") || got.Path != want {
				t.Errorf("Find() = %q, %t, want %q", got.Path, found, want)
			}
		})
	}
}
