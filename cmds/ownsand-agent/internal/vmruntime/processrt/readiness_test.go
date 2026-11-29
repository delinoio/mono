// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"errors"
	"strings"
	"testing"
)

func TestWaitReadyResultRechecksExitAfterReadiness(t *testing.T) {
	t.Parallel()

	probeErr := errors.New("probe failed")
	for _, tc := range []struct {
		name     string
		readyErr error
		exit     bool
		wantErr  string
		wantIs   error
	}{
		{name: "closed exit with successful readiness", exit: true, wantErr: "processrt: guest helper exited during start"},
		{name: "open exit with successful readiness"},
		{name: "probe error", readyErr: probeErr, wantErr: "processrt: guest helper not ready", wantIs: probeErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ready := make(chan error, 1)
			ready <- tc.readyErr
			exited := make(chan struct{})
			if tc.exit {
				close(exited)
			}

			err := waitReadyResult(ready, exited)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("waitReadyResult() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || (tc.wantIs != nil && !errors.Is(err, tc.wantIs)) {
				t.Fatalf("waitReadyResult() = %v, want error containing %q and wrapping %v", err, tc.wantErr, tc.wantIs)
			}
		})
	}
}
