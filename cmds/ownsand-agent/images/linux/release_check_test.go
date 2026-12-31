// SPDX-License-Identifier: FSL-1.1-ALv2

package linux

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestReleaseChecksCleanStagedRoot(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Linux release workflow")
	}
	root := t.TempDir()
	for _, dir := range []string{"dev", "tmp"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const chroot = `#!/usr/bin/env bash
set -euo pipefail
[[ -f "$1/dev/null" && ! -s "$1/dev/null" ]]
case "$2" in
  /bin/sh)
    [[ "$4" == *"git --version"* ]]
    echo git
    ;;
  /usr/local/bin/sje)
    [[ "$3" == run && -s "$1$4" ]]
    echo "$STUB_RESULT"
    ;;
  *) exit 1 ;;
esac
`
	if err := writeFixtureScript(filepath.Join(root, "chroot"), []byte(chroot), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, result := range []string{"42", "wrong"} {
		cmd := exec.CommandContext(t.Context(), "bash", "release-check.sh", root)
		cmd.Env = append(os.Environ(), "PATH="+root+":"+os.Getenv("PATH"), "STUB_RESULT="+result)
		out, err := cmd.CombinedOutput()
		if (err == nil) != (result == "42") || string(out) != "git\n" {
			t.Fatalf("probe result %s: %v, %s", result, err, out)
		}
		for _, dir := range []string{"dev", "tmp"} {
			files, err := os.ReadDir(filepath.Join(root, dir))
			if err != nil || len(files) != 0 {
				t.Fatalf("staged %s after probes: %v, %v", dir, files, err)
			}
		}
	}
}
