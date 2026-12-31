// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
)

// TestBinaryClosedStdout runs the built binary with a standard output pipe
// whose reader is closed. The command must exit 1 with its write diagnostic
// and must not die from SIGPIPE.
func TestBinaryClosedStdout(t *testing.T) {
	t.Parallel()
	binary := filepath.Join(t.TempDir(), "ownsand-agent")
	if output, err := exec.CommandContext(t.Context(), "go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build ownsand-agent: %v\n%s", err, output)
	}
	stateDir := t.TempDir()
	st, err := store.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveIdentity(&store.Identity{DeviceID: "dev-1", OrganizationID: "org-1", PrivateKeySeed: make([]byte, 32)}); err != nil {
		t.Fatal(err)
	}
	env := append(withoutAgentEnv(os.Environ()), "OWNSAND_AGENT_STATE_DIR="+stateDir, "OWNSAND_AGENT_RUNTIME=process", "NO_COLOR=1")

	for _, tc := range []struct {
		name      string
		args      []string
		diagnosis string
	}{
		{"version", []string{"version"}, "write version"},
		{"service print", []string{"service", "print"}, "write service definition"},
		{"status", []string{"status"}, "write status"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatalf("create stdout pipe: %v", err)
			}
			defer writer.Close()
			if err := reader.Close(); err != nil {
				t.Fatalf("close stdout reader: %v", err)
			}
			var stderr bytes.Buffer
			cmd := exec.CommandContext(t.Context(), binary, tc.args...)
			cmd.Env = env
			cmd.Stdout = writer
			cmd.Stderr = &stderr
			var exitErr *exec.ExitError
			if err := cmd.Run(); !errors.As(err, &exitErr) || exitErr.ExitCode() != exitError {
				t.Fatalf("%v with closed stdout: %v, want normal exit %d (stderr %q)", tc.args, err, exitError, stderr.String())
			}
			if got := stderr.String(); !strings.Contains(got, tc.diagnosis) || !strings.Contains(got, unix.EPIPE.Error()) {
				t.Errorf("stderr %q, want %q and %q", got, tc.diagnosis, unix.EPIPE.Error())
			}

			// Control: a healthy pipe keeps the documented behavior.
			var stdout bytes.Buffer
			healthy := exec.CommandContext(t.Context(), binary, tc.args...)
			healthy.Env = env
			healthy.Stdout = &stdout
			stderr.Reset()
			healthy.Stderr = &stderr
			if err := healthy.Run(); err != nil || stdout.Len() == 0 || stderr.Len() != 0 {
				t.Fatalf("%v with a healthy pipe: %v, stdout %q, stderr %q", tc.args, err, stdout.String(), stderr.String())
			}
		})
	}
}
