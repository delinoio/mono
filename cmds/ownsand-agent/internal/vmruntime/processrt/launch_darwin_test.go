// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestStartHelperSignalBoundedWhenSupervisorStopsReplying starts a real
// supervisor and helper, then freezes the supervisor with SIGSTOP so that it
// cannot answer a signal. The signal must fail within the reply timeout, later
// signals must fail fast, and the helper must still be cleaned up.
func TestStartHelperSignalBoundedWhenSupervisorStopsReplying(t *testing.T) { //nolint:paralleltest // Not parallel: it shortens the package-level supervisorSignalTimeout.
	previous := supervisorSignalTimeout
	supervisorSignalTimeout = 300 * time.Millisecond
	t.Cleanup(func() { supervisorSignalTimeout = previous })

	cmd := exec.Command("sleep", "60")
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	helper, end, err := startHelper(context.Background(), cmd, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("startHelper: %v", err)
	}
	// The supervisor is the parent of the helper.
	out, err := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(helper.pid)).Output()
	if err != nil {
		t.Fatalf("find the supervisor of helper %d: %v", helper.pid, err)
	}
	supervisorPID, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("parse the supervisor PID %q: %v", out, err)
	}
	// Record the helper's identity while it is owned, so that the check after
	// the reap does not trust the bare PID.
	helperIdentity, err := processIdentity(helper.pid)
	if err != nil || helperIdentity == "" {
		t.Fatalf("identify helper %d: identity %q, err %v", helper.pid, helperIdentity, err)
	}

	supervisor := newFrozenSupervisor(supervisorPID)
	exited := make(chan struct{})
	go func() {
		<-end.done
		// Mark the reap before the test can observe it: from here on the
		// supervisor's PID is released and the test must not signal it.
		supervisor.markReaped()
		close(exited)
	}()

	// A signal that the supervisor answers works before the freeze, so the
	// failure below is the freeze and not the fixture.
	if err := helper.signal(sigCont); err != nil {
		t.Fatalf("signal before the freeze: %v", err)
	}
	if err := supervisor.freeze(); err != nil {
		t.Fatalf("stop the supervisor: %v", err)
	}
	// Continue the supervisor on an early failure. The cleanup does nothing
	// once the supervisor was reaped, because its PID is then released.
	supervisor.cleanupResume(t)

	start := time.Now()
	err = helper.signal(syscall.SIGSTOP)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("signal to a frozen supervisor = %v; want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("signal to a frozen supervisor blocked for %v", elapsed)
	}
	// The channel is broken: this signal must not read a stale reply.
	start = time.Now()
	if err := helper.signal(syscall.SIGKILL); !errors.Is(err, errHelperExited) {
		t.Fatalf("signal after the timeout = %v; want errHelperExited", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("signal after the timeout blocked for %v; want a fast failure", elapsed)
	}

	// Let the supervisor see EOF on its control pipe: it kills the helper and
	// exits, which the runtime observes through wait. If it stays stuck, the
	// abandon path kills it after supervisorReapGrace.
	supervisor.resume()
	select {
	case <-exited:
	case <-time.After(supervisorReapGrace + 15*time.Second):
		t.Fatal("the supervisor was not reaped after its signal channel broke")
	}
	// The helper died with its supervisor, or the supervisor was killed and
	// init reaps the helper; give that a moment before checking. The
	// supervisor is reaped, so the helper is checked by its recorded identity
	// and not by PID alone: a PID that now names another process is gone.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if identity, err := processIdentity(helper.pid); err == nil && identity != helperIdentity {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Re-check the identity right before the kill, so that the cleanup of a
	// failed run never signals an unrelated process that reused the PID.
	if identity, err := processIdentity(helper.pid); err == nil && identity == helperIdentity {
		_ = syscall.Kill(helper.pid, syscall.SIGKILL)
		t.Fatalf("helper %d is still running after the channel broke", helper.pid)
	}
}

// processIdentity returns the start time that identifies the process with pid,
// or "" when no such process exists. A PID alone does not identify a process
// after its parent released it: the kernel can reuse the number.
func processIdentity(pid int) (string, error) {
	out, err := exec.Command("ps", "-o", "lstart=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		// ps exits non-zero when the process does not exist.
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
