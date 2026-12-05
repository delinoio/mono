// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestWaitGuestResultRechecksExitAfterReadiness(t *testing.T) {
	t.Parallel()

	probeErr := errors.New("probe failed")
	for _, tc := range []struct {
		name     string
		readyErr error
		exit     bool
		wantErr  string
		wantIs   error
		// exitAfterReady keeps exited open when the wait starts and closes it
		// after the readiness receive, so only the recheck can observe it.
		exitAfterReady bool
	}{
		{name: "closed exit with successful readiness", exit: true, wantErr: "hcsrt: the VM stopped during boot"},
		{name: "exit confirmed after successful readiness", exitAfterReady: true, wantErr: "hcsrt: the VM stopped during boot"},
		{name: "open exit with successful readiness"},
		{name: "probe error", readyErr: probeErr, wantErr: "hcsrt: guest helper not ready", wantIs: probeErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ready := make(chan error, 1)
			ready <- tc.readyErr
			exited := make(chan struct{})
			if tc.exit {
				close(exited)
			}

			var afterReady func()
			if tc.exitAfterReady {
				afterReady = func() { close(exited) }
			}
			err := waitGuestResultWith(ready, exited, afterReady)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("waitGuestResult() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || (tc.wantIs != nil && !errors.Is(err, tc.wantIs)) {
				t.Fatalf("waitGuestResult() = %v, want error containing %q and wrapping %v", err, tc.wantErr, tc.wantIs)
			}
		})
	}
}

func TestBuildReadyResultRechecksExitAfterSuccess(t *testing.T) {
	t.Parallel()

	probeErr := errors.New("probe failed")
	for _, tc := range []struct {
		name    string
		err     error
		exit    bool
		want    string
		wantErr string
	}{
		{name: "running VM returns the helper version", want: "v1.2.3"},
		{name: "confirmed exit after success is rejected", exit: true, wantErr: "the build VM stopped before its guest helper answered"},
		{name: "probe error is wrapped", err: probeErr, wantErr: "the guest helper did not answer within 5s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			exited := make(chan struct{})
			if tc.exit {
				close(exited)
			}
			got, err := buildReadyResult("v1.2.3", tc.err, exited, 5*time.Second)
			if tc.wantErr == "" {
				if err != nil || got != tc.want {
					t.Fatalf("buildReadyResult() = %q, %v, want %q, nil", got, err, tc.want)
				}
				return
			}
			if err == nil || got != "" || !strings.Contains(err.Error(), tc.wantErr) || (tc.err != nil && !errors.Is(err, tc.err)) {
				t.Fatalf("buildReadyResult() = %q, %v, want empty version and error containing %q", got, err, tc.wantErr)
			}
		})
	}
}
