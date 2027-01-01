// SPDX-License-Identifier: FSL-1.1-ALv2

package packaging

import (
	"bytes"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestRemoveSetupScratchDirectoriesKeepsJunctionAndTarget(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	target := t.TempDir()
	keep := filepath.Join(target, "keep")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "setup-6")
	cmd := filepath.Join(root, "System32", "cmd.exe")
	if output, err := exec.Command(cmd, "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("junctions unavailable: %v: %s", err, output)
	}
	if leftovers := RemoveSetupScratchDirectories(dir, 0, nil, slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil))); len(leftovers) != 0 {
		t.Fatalf("leftovers = %v, want none", leftovers)
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatalf("junction after cleanup: %v", err)
	}
	if contents, err := os.ReadFile(keep); err != nil || string(contents) != "keep" {
		t.Fatalf("junction target after cleanup: got %q, %v", contents, err)
	}
}
