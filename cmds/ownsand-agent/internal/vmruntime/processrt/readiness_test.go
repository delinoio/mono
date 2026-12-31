// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"context"
	"errors"
	"log/slog"
	"os/exec"
	"strings"
	"syscall"
	"testing"
)

// The shared readiness result is tested in guestclient. These tests check the
// errors that Create of this runtime gives to it. The fake launch starts no
// helper, so nothing answers the readiness probe.
func TestCreateReportsHelperExitDuringStart(t *testing.T) { //nolint:paralleltest // Not parallel: see below.
	// Not parallel: abandonTestRuntime sets TMPDIR.
	rt, spec := abandonTestRuntime(t, func(context.Context, *exec.Cmd, *slog.Logger) (helperProcess, helperEnd, error) {
		return helperProcess{}, settledEnd(helperExitVerified), nil
	})
	_, err := rt.Create(context.Background(), spec)
	if !errors.Is(err, errHelperExitedDuringStart) {
		t.Fatalf("Create error = %v; want %v", err, errHelperExitedDuringStart)
	}
}

func TestCreateReportsHelperNotReady(t *testing.T) { //nolint:paralleltest // Not parallel: see below.
	// Not parallel: abandonTestRuntime sets TMPDIR.
	done := make(chan helperExit, 1)
	rt, spec := abandonTestRuntime(t, func(context.Context, *exec.Cmd, *slog.Logger) (helperProcess, helperEnd, error) {
		// The fake helper exits only when the cleanup of the failed start
		// signals it, so the probe error is the only result of the wait.
		helper := helperProcess{signal: func(syscall.Signal) error {
			done <- helperExitVerified
			return nil
		}}
		return helper, helperEnd{done: done}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := rt.Create(ctx, spec)
	if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "processrt: guest helper not ready: ") {
		t.Fatalf("Create error = %v; want the not-ready error that wraps %v", err, context.Canceled)
	}
}
