// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// Not parallel: shortStopTimeout changes the shared HCS exit timeout.
func TestBuildVMCloseReportsUnconfirmedStop(t *testing.T) {
	shortStopTimeout(t)
	termErr := errors.New("terminate failed")
	cases := []struct {
		name          string
		alreadyExited bool
		exitOnStop    bool
		terminateErr  error
	}{
		{name: "guest shutdown", alreadyExited: true},
		{name: "confirmed termination", exitOnStop: true},
		{name: "terminate error with confirmed exit", exitOnStop: true, terminateErr: termErr},
		{name: "exit confirmation times out"},
		{name: "termination fails and exit confirmation times out", terminateErr: termErr},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			terminateCalls := 0
			sys := fakeSystem(func(s *system) error {
				terminateCalls++
				if tc.exitOnStop {
					notifySystem(s, hcsEventSystemExited)
				}
				return tc.terminateErr
			})
			registerFakeCallback(t, sys)
			if tc.alreadyExited {
				notifySystem(sys, hcsEventSystemExited)
			}
			vm := &BuildVM{sys: sys, stop: make(chan struct{}), console: make(chan struct{})}
			close(vm.console)

			err := vm.Close()
			if tc.alreadyExited || tc.exitOnStop {
				if err != nil {
					t.Fatalf("Close = %v after confirmed exit", err)
				}
			} else {
				if !errors.Is(err, context.DeadlineExceeded) ||
					!strings.Contains(err.Error(), `stop of build VM "fake" is unconfirmed`) {
					t.Fatalf("Close = %v, want the confirmation timeout and VM ID", err)
				}
				if tc.terminateErr != nil && !errors.Is(err, tc.terminateErr) {
					t.Errorf("Close = %v, want the termination error", err)
				}
				requireOpenSignal(t, vm.Exited(), "exit confirmation")
			}
			waitForSignal(t, sys.closed, "HCS handle closed")
			waitForSignal(t, vm.stop, "console stop")

			if again := vm.Close(); again != err {
				t.Errorf("second Close = %v, want the first result %v", again, err)
			}
			wantCalls := 1
			if tc.alreadyExited {
				wantCalls = 0
			}
			if terminateCalls != wantCalls {
				t.Errorf("terminate called %d times, want %d", terminateCalls, wantCalls)
			}
		})
	}
}
