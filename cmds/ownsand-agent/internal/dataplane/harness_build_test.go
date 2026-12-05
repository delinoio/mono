// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeBuildShim writes an executable shell script that stands in for the go
// command and returns its path.
func writeBuildShim(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "go")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatalf("write build shim: %v", err)
	}
	return path
}

// TestBuildGuestHelperTimesOutOnStalledBuild proves that a build that never
// returns is bounded. The shim prints partial output and then blocks in a
// child process that keeps the output pipe open after the shell is killed, so
// the test also covers the wait delay.
func TestBuildGuestHelperTimesOutOnStalledBuild(t *testing.T) {
	t.Parallel()
	shim := writeBuildShim(t, "echo partial-build-output\nsleep 60\n")
	start := time.Now()
	err := buildGuestHelper(shim, filepath.Join(t.TempDir(), "out"), 300*time.Millisecond, 300*time.Millisecond)
	if err == nil {
		t.Fatal("stalled build returned no error")
	}
	for _, want := range []string{"timed out after 300ms", "partial-build-output"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
	if elapsed := time.Since(start); elapsed > 20*time.Second {
		t.Errorf("stalled build took %s to fail, want it bounded by the deadline plus wait delay", elapsed)
	}
}

// TestBuildGuestHelperReportsFailureWithoutTimeoutDiagnostic proves that an
// ordinary failed build keeps its output and is not reported as a timeout.
func TestBuildGuestHelperReportsFailureWithoutTimeoutDiagnostic(t *testing.T) {
	t.Parallel()
	shim := writeBuildShim(t, "echo compile-error-output >&2\nexit 3\n")
	err := buildGuestHelper(shim, filepath.Join(t.TempDir(), "out"), time.Minute, time.Second)
	if err == nil {
		t.Fatal("failed build returned no error")
	}
	if strings.Contains(err.Error(), "timed out") {
		t.Errorf("error %q reports a timeout for an ordinary failure", err)
	}
	if !strings.Contains(err.Error(), "compile-error-output") {
		t.Errorf("error %q does not contain the build output", err)
	}
}

// TestBuildGuestHelperSucceeds proves that a build that finishes in time
// returns no error.
func TestBuildGuestHelperSucceeds(t *testing.T) {
	t.Parallel()
	shim := writeBuildShim(t, "exit 0\n")
	if err := buildGuestHelper(shim, filepath.Join(t.TempDir(), "out"), time.Minute, time.Second); err != nil {
		t.Fatalf("build: %v", err)
	}
}
