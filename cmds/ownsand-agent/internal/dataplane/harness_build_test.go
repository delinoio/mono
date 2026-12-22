// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatalf("write build shim: %v", err)
	}
	return path
}

const (
	// shimExecAttempts bounds how often a test starts a shim that the kernel
	// reports as busy.
	shimExecAttempts = 50
	// shimExecBackoff is the pause between those attempts.
	shimExecBackoff = 10 * time.Millisecond
)

// retryShimBusy runs start until it stops failing with ETXTBSY ("text file
// busy"), and returns the last error.
//
// Workaround: the parallel shim tests each write an executable script and run
// it, while their siblings fork other processes. A forked child holds a copy
// of every open file descriptor until it calls exec, so it can hold the write
// descriptor of a shim that another test just wrote. Running that shim then
// fails at once with ETXTBSY, before the shim starts. Because the shim never
// ran, starting it again is safe. The scope is the shim starts in this file.
// Remove it when the shims no longer need to be written and run by
// concurrently forking tests, for example when the Go os/exec package retries
// ETXTBSY itself.
func retryShimBusy(start func() error) error {
	var err error
	for attempt := 0; attempt < shimExecAttempts; attempt++ {
		if err = start(); !errors.Is(err, syscall.ETXTBSY) {
			return err
		}
		time.Sleep(shimExecBackoff)
	}
	return err
}

// buildWithShim runs buildGuestHelper with a shim as the go command and starts
// the shim again when the kernel reports it as busy.
func buildWithShim(shim, output string, timeout, waitDelay time.Duration) error {
	return retryShimBusy(func() error {
		return buildGuestHelper(shim, output, timeout, waitDelay)
	})
}

// holderCleanupTimeout bounds how long a fixture waits for a released output
// holder to report completion.
const holderCleanupTimeout = 5 * time.Second

// holderTB is the part of testing.TB that an outputHolder uses. A narrow
// interface lets a test run the holder's cleanup against a stub.
type holderTB interface {
	Helper()
	Cleanup(func())
	Errorf(format string, args ...any)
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
func newOutputHolder(t holderTB, dir string) *outputHolder {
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

// cleanupRecorder is a holderTB that records cleanups and errors instead of
// running them, so a test can fail a setup on purpose.
type cleanupRecorder struct {
	cleanups []func()
	errs     []string
}

func (r *cleanupRecorder) Helper()                   {}
func (r *cleanupRecorder) Cleanup(f func())          { r.cleanups = append(r.cleanups, f) }
func (r *cleanupRecorder) Errorf(f string, a ...any) { r.errs = append(r.errs, fmt.Sprintf(f, a...)) }

// TestOutputHolderCleanupRunsAfterSetupFailure proves that the cleanup
// registered before launch releases a started holder when a later setup step
// fails and the fixture never reaches its own release.
func TestOutputHolderCleanupRunsAfterSetupFailure(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	recorder := &cleanupRecorder{}
	holder := newOutputHolder(recorder, dir)
	if len(recorder.cleanups) != 1 {
		t.Fatalf("registered %d cleanups, want 1 before launch", len(recorder.cleanups))
	}
	// The recorder never runs its cleanups by itself, so a Fatal below would
	// leave a started holder polling. Release it with the real test as well;
	// release is safe to repeat.
	t.Cleanup(func() {
		if err := holder.release(holderCleanupTimeout); err != nil {
			t.Errorf("release output holder: %v", err)
		}
	})

	shim := writeBuildShim(t, holder.shimScript())
	var cmd *exec.Cmd
	if err := retryShimBusy(func() error {
		cmd = exec.Command(shim)
		return cmd.Start()
	}); err != nil {
		t.Fatalf("start shim: %v", err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	deadline := time.Now().Add(holderCleanupTimeout)
	for !fileExists(holder.readyFile) {
		if time.Now().After(deadline) {
			t.Fatal("output holder was not ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if fileExists(holder.doneFile) {
		t.Fatal("output holder completed before the simulated setup failure")
	}

	// The setup fails here; only the registered cleanup runs.
	for _, cleanup := range recorder.cleanups {
		cleanup()
	}
	if len(recorder.errs) != 0 {
		t.Errorf("cleanup reported errors: %v", recorder.errs)
	}
	if !fileExists(holder.doneFile) {
		t.Error("cleanup did not release the output holder")
	}
}

// TestOutputHolderCleanupBeforeLaunch proves that the cleanup is harmless
// when setup fails before the shim launches the holder.
func TestOutputHolderCleanupBeforeLaunch(t *testing.T) {
	t.Parallel()
	recorder := &cleanupRecorder{}
	newOutputHolder(recorder, t.TempDir())
	for _, cleanup := range recorder.cleanups {
		cleanup()
	}
	if len(recorder.errs) != 0 {
		t.Errorf("cleanup reported errors: %v", recorder.errs)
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
