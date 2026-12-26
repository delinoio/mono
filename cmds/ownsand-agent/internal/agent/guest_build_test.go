// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// writeBuildShim writes an executable shell script that stands in for the go
// command and returns its path.
func writeBuildShim(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "go")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n[ \"$1\" = --warm-up ] && exit 0\n"+script), 0o755); err != nil {
		t.Fatalf("write build shim: %v", err)
	}
	// On macOS the first launch of a newly written script can exceed the
	// probe deadline. Remove this no-op once first launches reliably fit it.
	if runtime.GOOS == "darwin" {
		if err := exec.CommandContext(t.Context(), path, "--warm-up").Run(); err != nil {
			t.Fatalf("warm up test script: %v", err)
		}
	}
	return path
}

const (
	// shimExecAttempts bounds how often a test starts a shim that the kernel
	// reports as busy.
	shimExecAttempts = 50
	// shimExecBackoff is the pause between those attempts.
	shimExecBackoff = 10 * time.Millisecond
	// holderCleanupTimeout bounds how long a fixture waits for a released
	// output holder to report completion.
	holderCleanupTimeout = 5 * time.Second
)

// buildWithShim runs buildGuestHelper with a shim as the go command and starts
// the shim again when the kernel reports it as busy.
//
// Workaround: the parallel shim tests each write an executable script and run
// it, while their siblings and the other tests of this package fork processes.
// A forked child holds a copy of every open file descriptor until it calls
// exec, so it can hold the write descriptor of a shim that another test just
// wrote. Running that shim then fails at once with ETXTBSY ("text file busy"),
// before the shim starts. Because the shim never ran, starting it again is
// safe. The scope is the shim starts in this file. Remove it when the shims no
// longer need to be written and run by concurrently forking tests, for example
// when the Go os/exec package retries ETXTBSY itself.
func buildWithShim(shim, output string, timeout, waitDelay time.Duration) error {
	var err error
	for attempt := 0; attempt < shimExecAttempts; attempt++ {
		if err = buildGuestHelper(shim, output, timeout, waitDelay); !errors.Is(err, syscall.ETXTBSY) {
			return err
		}
		time.Sleep(shimExecBackoff)
	}
	return err
}

// outputHolder is a synthetic child process that keeps the output pipe of a
// build shim open until the test releases it. The holder runs as a background
// job of the shim, so it is a distinct process that survives when the shim is
// killed, and it signals readiness through a file. The test owns the release
// file, and the holder writes a done file when it exits after the release.
type outputHolder struct {
	pidFile     string
	readyFile   string
	releaseFile string
	doneFile    string
}

// newOutputHolder returns a holder whose files live in dir and registers the
// cleanup that releases it. Call it before the shim launches, so that a
// failure at any later point still releases the holder.
func newOutputHolder(t *testing.T, dir string) *outputHolder {
	t.Helper()
	h := &outputHolder{
		pidFile:     filepath.Join(dir, "holder.pid"),
		readyFile:   filepath.Join(dir, "holder.ready"),
		releaseFile: filepath.Join(dir, "holder.release"),
		doneFile:    filepath.Join(dir, "holder.done"),
	}
	t.Cleanup(func() {
		if err := h.release(holderCleanupTimeout); err != nil {
			t.Errorf("release output holder: %v", err)
		}
	})
	return h
}

// shimScript returns a build shim body that prints partial output, starts the
// holder in the background, and waits until the holder is ready. The shell
// then blocks in wait, so it never replaces itself with the holder.
func (h *outputHolder) shimScript() string {
	return "echo partial-build-output\n" +
		"sh -c ': > \"$1\"; while [ ! -e \"$2\" ]; do sleep 0.02; done; : > \"$3\"' holder " +
		"'" + h.readyFile + "' '" + h.releaseFile + "' '" + h.doneFile + "' &\n" +
		"echo $! > '" + h.pidFile + "'\n" +
		"while [ ! -e '" + h.readyFile + "' ]; do sleep 0.02; done\n" +
		"wait\n"
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// release lets the holder exit and waits up to wait for it to report
// completion. A holder that does not complete is killed and reported as an
// error. Release is safe to call more than once and before the holder
// launched.
func (h *outputHolder) release(wait time.Duration) error {
	if err := os.WriteFile(h.releaseFile, nil, 0o644); err != nil {
		return fmt.Errorf("write release file: %w", err)
	}
	raw, err := os.ReadFile(h.pidFile)
	if err != nil {
		// The shim never reached the point where it launched the holder.
		return nil
	}
	deadline := time.Now().Add(wait)
	for !fileExists(h.doneFile) {
		if time.Now().After(deadline) {
			if pid, perr := strconv.Atoi(strings.TrimSpace(string(raw))); perr == nil && pid > 0 {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
			return fmt.Errorf("holder did not complete within %s after release", wait)
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}

// TestBuildGuestHelperTimesOutOnStalledBuild proves that a build that never
// returns is bounded. The shim prints partial output and then waits while a
// distinct holder child keeps the output pipe open after the shell is killed,
// so the test also covers the wait delay.
func TestBuildGuestHelperTimesOutOnStalledBuild(t *testing.T) {
	t.Parallel()
	const (
		timeout   = 2 * time.Second
		waitDelay = 300 * time.Millisecond
	)
	dir := t.TempDir()
	holder := newOutputHolder(t, dir)
	shim := writeBuildShim(t, holder.shimScript())
	start := time.Now()
	err := buildWithShim(shim, filepath.Join(dir, "out"), timeout, waitDelay)
	elapsed := time.Since(start)

	// The holder must have held the pipe through the timeout result. It
	// signalled readiness, it is still running, and Wait returned only after
	// the wait delay ran out, which a closed pipe would have made immediate.
	if !fileExists(holder.readyFile) {
		t.Fatal("output holder was not ready before the build timed out")
	}
	if fileExists(holder.doneFile) {
		t.Fatal("output holder exited before the timeout result was checked")
	}
	if elapsed < timeout+waitDelay {
		t.Errorf("stalled build failed after %s, want at least %s while the holder keeps the pipe open", elapsed, timeout+waitDelay)
	}

	if err == nil {
		t.Fatal("stalled build returned no error")
	}
	for _, want := range []string{"timed out after 2s", "partial-build-output"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
	if elapsed > 20*time.Second {
		t.Errorf("stalled build took %s to fail, want it bounded by the deadline plus wait delay", elapsed)
	}

	if err := holder.release(holderCleanupTimeout); err != nil {
		t.Errorf("release output holder: %v", err)
	}
	if !fileExists(holder.doneFile) {
		t.Error("output holder did not report completion after release")
	}
}

// TestBuildGuestHelperReportsFailureWithoutTimeoutDiagnostic proves that an
// ordinary failed build keeps its output and is not reported as a timeout.
func TestBuildGuestHelperReportsFailureWithoutTimeoutDiagnostic(t *testing.T) {
	t.Parallel()
	shim := writeBuildShim(t, "echo compile-error-output >&2\nexit 3\n")
	err := buildWithShim(shim, filepath.Join(t.TempDir(), "out"), time.Minute, time.Second)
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
	if err := buildWithShim(shim, filepath.Join(t.TempDir(), "out"), time.Minute, time.Second); err != nil {
		t.Fatalf("build: %v", err)
	}
}
