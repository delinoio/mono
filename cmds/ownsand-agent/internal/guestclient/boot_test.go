// SPDX-License-Identifier: FSL-1.1-ALv2

package guestclient

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

var errTestExited = errors.New("test: the VM stopped during boot")

var testBootErrors = BootErrors{NotReady: "test: guest helper not ready", Exited: errTestExited}

func TestCheckExit(t *testing.T) {
	t.Parallel()

	exited := make(chan struct{})
	if err := CheckExit(exited, errTestExited); err != nil {
		t.Errorf("CheckExit() with exit open = %v, want nil", err)
	}

	close(exited)
	if err := CheckExit(exited, errTestExited); !errors.Is(err, errTestExited) {
		t.Errorf("CheckExit() with exit closed = %v, want %v", err, errTestExited)
	}
}

// With exitAfterReady the exit channel is open while the select chooses the
// readiness result and is closed only afterwards, so only the recheck in
// bootResult can report the exit. Removing that recheck makes this test fail
// every time.
func TestBootResultRechecksExitAfterReadiness(t *testing.T) {
	t.Parallel()

	probeErr := errors.New("probe failed")
	for _, tc := range []struct {
		name     string
		readyErr error
		// exitAfterReady closes the exit channel only after the readiness
		// result was received.
		exitAfterReady bool
		wantSeam       bool
		wantErr        string
		wantIs         error
	}{
		{name: "exit after readiness", exitAfterReady: true, wantSeam: true, wantErr: "test: the VM stopped during boot", wantIs: errTestExited},
		{name: "exit still open", wantSeam: true},
		{name: "probe error skips the seam", readyErr: probeErr, wantErr: "test: guest helper not ready: probe failed", wantIs: probeErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ready := make(chan error, 1)
			ready <- tc.readyErr
			exited := make(chan struct{})
			called := false

			err := bootResult(ready, exited, testBootErrors, func() {
				called = true
				if tc.exitAfterReady {
					close(exited)
				}
			})

			if called != tc.wantSeam {
				t.Errorf("afterReady called = %t, want %t", called, tc.wantSeam)
			}
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("bootResult() = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, tc.wantIs) || err.Error() != tc.wantErr {
				t.Fatalf("bootResult() = %v, want %q wrapping %v", err, tc.wantErr, tc.wantIs)
			}
		})
	}
}

// The readiness probe already succeeded and the VM has already exited. The
// select picks a ready branch at random, so only the exit recheck after a
// successful probe makes the result deterministic. The loop makes a missing
// recheck fail with probability 1 - 2^-iterations.
func TestBootResultReadyAndExitedSimultaneously(t *testing.T) {
	t.Parallel()

	const iterations = 1000
	for i := 0; i < iterations; i++ {
		ready := make(chan error, 1)
		ready <- nil
		exited := make(chan struct{})
		close(exited)
		if err := BootResult(ready, exited, testBootErrors); !errors.Is(err, errTestExited) {
			t.Fatalf("iteration %d: BootResult() with ready delivered and exit closed = %v, want %v", i, err, errTestExited)
		}
	}
}

func TestBootResultProbeAndExit(t *testing.T) {
	t.Parallel()

	t.Run("successful probe", func(t *testing.T) {
		t.Parallel()
		ready := make(chan error, 1)
		ready <- nil
		if err := BootResult(ready, make(chan struct{}), testBootErrors); err != nil {
			t.Errorf("BootResult() = %v, want nil", err)
		}
	})

	t.Run("probe error", func(t *testing.T) {
		t.Parallel()
		probeErr := errors.New("probe failed")
		ready := make(chan error, 1)
		ready <- probeErr
		err := BootResult(ready, make(chan struct{}), testBootErrors)
		if !errors.Is(err, probeErr) || err.Error() != "test: guest helper not ready: probe failed" {
			t.Errorf("BootResult() = %v, want a wrapped probe error", err)
		}
	})

	t.Run("direct exit", func(t *testing.T) {
		t.Parallel()
		exited := make(chan struct{})
		close(exited)
		if err := BootResult(nil, exited, testBootErrors); !errors.Is(err, errTestExited) {
			t.Errorf("BootResult() = %v, want %v", err, errTestExited)
		}
	})
}

func TestWaitBootEndsAtItsTimeout(t *testing.T) {
	t.Parallel()

	dialErr := errors.New("no guest yet")
	dial := func(context.Context) (net.Conn, error) { return nil, dialErr }
	err := WaitBoot(context.Background(), dial, make(chan struct{}), 250*time.Millisecond, testBootErrors)
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, dialErr) {
		t.Errorf("WaitBoot() = %v, want the timeout joined with the last probe error", err)
	}
}

func TestWaitBootEndsWhenTheVMExits(t *testing.T) {
	t.Parallel()

	exited := make(chan struct{})
	close(exited)
	dial := func(context.Context) (net.Conn, error) { return nil, errors.New("no guest") }
	if err := WaitBoot(context.Background(), dial, exited, time.Minute, testBootErrors); !errors.Is(err, errTestExited) {
		t.Errorf("WaitBoot() = %v, want %v", err, errTestExited)
	}
}
