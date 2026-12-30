// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"errors"
	"strings"
	"testing"
	"time"
)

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
