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
	helper, wait, err := startHelper(context.Background(), cmd, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("startHelper: %v", err)
	}
	exited := make(chan struct{})
	go func() {
		wait()
		close(exited)
	}()

	// The supervisor is the parent of the helper.
	out, err := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(helper.pid)).Output()
	if err != nil {
		t.Fatalf("find the supervisor of helper %d: %v", helper.pid, err)
	}
	supervisorPID, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("parse the supervisor PID %q: %v", out, err)
	}

	// A signal that the supervisor answers works before the freeze, so the
	// failure below is the freeze and not the fixture.
	if err := helper.signal(sigCont); err != nil {
		t.Fatalf("signal before the freeze: %v", err)
	}
	if err := syscall.Kill(supervisorPID, syscall.SIGSTOP); err != nil {
		t.Fatalf("stop the supervisor: %v", err)
	}
	// Continue the supervisor on every exit path. When it was already killed,
	// the error is irrelevant.
	t.Cleanup(func() { _ = syscall.Kill(supervisorPID, sigCont) })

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
	_ = syscall.Kill(supervisorPID, sigCont)
	select {
	case <-exited:
	case <-time.After(supervisorReapGrace + 15*time.Second):
		t.Fatal("the supervisor was not reaped after its signal channel broke")
	}
	// The helper died with its supervisor, or the supervisor was killed and
	// init reaps the helper; give that a moment before checking.
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(helper.pid, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if err := syscall.Kill(helper.pid, 0); err == nil {
		_ = syscall.Kill(helper.pid, syscall.SIGKILL)
		t.Fatalf("helper %d is still running after the channel broke", helper.pid)
	}
}
