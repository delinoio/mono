// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"errors"
	"strings"
	"testing"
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
	}{
		{name: "closed exit with successful readiness", exit: true, wantErr: "fcrt: firecracker exited during boot"},
		{name: "open exit with successful readiness"},
		{name: "probe error", readyErr: probeErr, wantErr: "fcrt: guest helper not ready", wantIs: probeErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ready := make(chan error, 1)
			ready <- tc.readyErr
			exited := make(chan struct{})
			if tc.exit {
				close(exited)
			}

			err := waitGuestResult(ready, exited)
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
