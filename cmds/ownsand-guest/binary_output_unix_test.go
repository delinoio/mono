// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// TestBinaryVersionStdout runs the built binary with a standard output pipe.
// With a closed reader, --version must exit 1 with its write diagnostic and
// must not die from SIGPIPE.
func TestBinaryVersionStdout(t *testing.T) {
	t.Parallel()
	binary := filepath.Join(t.TempDir(), "ownsand-guest")
	if output, err := exec.CommandContext(t.Context(), "go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build ownsand-guest: %v\n%s", err, output)
	}

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("create stdout pipe: %v", err)
	}
	defer writer.Close()
	if err := reader.Close(); err != nil {
		t.Fatalf("close stdout reader: %v", err)
	}
	var stderr bytes.Buffer
	cmd := exec.CommandContext(t.Context(), binary, "--version")
	cmd.Stdout = writer
	cmd.Stderr = &stderr
	var exitErr *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		t.Fatalf("--version with closed stdout: %v, want normal exit 1 (stderr %q)", err, stderr.String())
	}
	if got, want := stderr.String(), "ownsand-guest: write version: write: "+unix.EPIPE.Error()+"\n"; got != want {
		t.Errorf("stderr %q, want %q", got, want)
	}

	// Control: a healthy pipe keeps the documented behavior.
	var stdout bytes.Buffer
	healthy := exec.CommandContext(t.Context(), binary, "--version")
	healthy.Stdout = &stdout
	stderr.Reset()
	healthy.Stderr = &stderr
	if err := healthy.Run(); err != nil || stdout.String() != "dev\n" || stderr.Len() != 0 {
		t.Fatalf("--version with a healthy pipe: %v, stdout %q, stderr %q", err, stdout.String(), stderr.String())
	}
}
