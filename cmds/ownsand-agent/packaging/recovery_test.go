// SPDX-License-Identifier: FSL-1.1-ALv2

package packaging

import (
	"errors"
	"testing"
)

type fakeSetupService struct {
	starts   int
	startErr error
}

func (s *fakeSetupService) Start() error {
	s.starts++
	return s.startErr
}

func TestRestartAfterSetupError(t *testing.T) {
	t.Parallel()
	queryErr := errors.New("service status query failed")
	startErr := errors.New("service start failed")

	for _, tc := range []struct {
		name         string
		setupErr     error
		wasRunning   bool
		startErr     error
		wantStart    bool
		wantSetupErr error
		wantStartErr error
	}{
		{name: "failed setup after stop", setupErr: queryErr, wasRunning: true, wantStart: true, wantSetupErr: queryErr},
		{name: "failed setup before stop", setupErr: queryErr, wantSetupErr: queryErr},
		{name: "successful setup", wasRunning: true},
		{name: "preserve restart error", setupErr: queryErr, wasRunning: true, startErr: startErr, wantStart: true, wantSetupErr: queryErr, wantStartErr: startErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotErr := tc.setupErr
			wasRunning := tc.wasRunning
			service := &fakeSetupService{startErr: tc.startErr}
			RestartAfterSetupError(&gotErr, &wasRunning, service.Start)

			wantStarts := 0
			if tc.wantStart {
				wantStarts = 1
			}
			if service.starts != wantStarts {
				t.Fatalf("start calls = %d, want %d", service.starts, wantStarts)
			}
			if tc.wantSetupErr == nil && tc.wantStartErr == nil && gotErr != nil {
				t.Fatalf("error = %v, want nil", gotErr)
			}
			if tc.wantSetupErr != nil && !errors.Is(gotErr, tc.wantSetupErr) {
				t.Fatalf("error %v does not contain setup error %v", gotErr, tc.wantSetupErr)
			}
			if tc.wantStartErr != nil && !errors.Is(gotErr, tc.wantStartErr) {
				t.Fatalf("error %v does not contain restart error %v", gotErr, tc.wantStartErr)
			}
		})
	}
}
