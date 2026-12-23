// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// imageFIFOChildEnv marks the agent CLI child of TestImageBuildRejectsHelperFIFO.
// The `--` separator alone does not identify the child, because a direct test
// binary invocation can also have it.
const imageFIFOChildEnv = "OWNSAND_AGENT_TEST_IMAGE_FIFO_CHILD"

func TestImageBuildRejectsHelperFIFO(t *testing.T) {
	if os.Getenv(imageFIFOChildEnv) == "1" && len(os.Args) > 2 && os.Args[2] == "--" {
		clearAgentEnv(t)
		os.Exit(run(os.Args[3:], nil, os.Stdout, os.Stderr))
	}
	t.Parallel()

	root := t.TempDir()
	fifo := filepath.Join(root, "helper.fifo")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "helper-link")
	if err := os.Symlink(fifo, link); err != nil {
		t.Fatal(err)
	}
	absent := filepath.Join(root, "absent")
	existing := filepath.Join(root, "existing")
	if err := os.Mkdir(existing, 0o700); err != nil {
		t.Fatal(err)
	}
	// A state open would change this directory to 0700.
	if err := os.Chmod(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(existing, "sentinel")
	if err := os.WriteFile(sentinel, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, target := range []struct {
		name string
		args []string
	}{
		{name: "macos", args: []string{"--os", "macos"}},
		{name: "windows", args: []string{"--os", "windows", "--iso", "placeholder.iso"}},
	} {
		t.Run(target.name, func(t *testing.T) {
			for _, path := range []string{fifo, link} {
				for _, state := range []string{absent, existing} {
					ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
					args := []string{"-test.run=^TestImageBuildRejectsHelperFIFO$", "--",
						"image", "build", "--guest-binary", path, "--state-dir", state, "--no-color"}
					cmd := exec.CommandContext(ctx, os.Args[0], append(args, target.args...)...)
					cmd.Env = append(os.Environ(), imageFIFOChildEnv+"=1")
					out, err := cmd.CombinedOutput()
					cancel()
					exit, ok := errors.AsType[*exec.ExitError](err)
					if !ok || exit.ExitCode() != exitUsage || !strings.Contains(string(out), path) ||
						!strings.Contains(string(out), "a regular executable file is required") {
						t.Fatalf("helper %s, state %s: got %v and %q, want exit %d and a regular-file diagnostic", path, state, err, out, exitUsage)
					}
					if _, err := os.Lstat(absent); !os.IsNotExist(err) {
						t.Fatalf("absent state path changed: %v", err)
					}
					info, err := os.Stat(existing)
					if err != nil || info.Mode().Perm() != 0o755 {
						t.Fatalf("state permissions changed: %v, %v", info, err)
					}
					entries, err := os.ReadDir(existing)
					if err != nil || len(entries) != 1 || entries[0].Name() != "sentinel" {
						t.Fatalf("state entries changed: %v, %v", entries, err)
					}
					if data, err := os.ReadFile(sentinel); err != nil || string(data) != "keep" {
						t.Fatalf("state sentinel changed: %q, %v", data, err)
					}
				}
			}
		})
	}
}
