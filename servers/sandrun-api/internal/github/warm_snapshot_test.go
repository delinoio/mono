// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"testing"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// TestWarmSnapshotDerivesEveryCountFromOneResponse checks the predicate that
// the warm pool tests poll with. It takes synthetic ListRunners responses, so
// each case is one response and the counts cannot come from different reads.
func TestWarmSnapshotDerivesEveryCountFromOneResponse(t *testing.T) {
	t.Parallel()
	waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	deleted := sandrunv1.RunnerState_RUNNER_STATE_DELETED
	runner := func(state sandrunv1.RunnerState, installation int64) *sandrunv1.Runner {
		return &sandrunv1.Runner{State: state, GithubInstallationId: installation}
	}
	tests := []struct {
		name        string
		runners     []*sandrunv1.Runner
		want501     int
		want502     int
		wantMatch   bool
		wantTotal   int
		wantWaiting int
	}{
		{
			name:      "one warm runner in each installation",
			runners:   []*sandrunv1.Runner{runner(waiting, 501), runner(waiting, 502)},
			want501:   1,
			want502:   1,
			wantMatch: true,
			wantTotal: 2, wantWaiting: 2,
		},
		{
			name:    "an ended runner counts in the total only",
			runners: []*sandrunv1.Runner{runner(waiting, 501), runner(waiting, 502), runner(deleted, 501)},
			want501: 1, want502: 1, wantMatch: true,
			wantTotal: 3, wantWaiting: 2,
		},
		{
			name:    "two runners in installation 501 do not match one",
			runners: []*sandrunv1.Runner{runner(waiting, 501), runner(waiting, 501), runner(waiting, 502)},
			want501: 1, want502: 1, wantMatch: false,
			wantTotal: 3, wantWaiting: 3,
		},
		{
			name:    "unequal pools match their own counts",
			runners: []*sandrunv1.Runner{runner(waiting, 501), runner(waiting, 501), runner(waiting, 502)},
			want501: 2, want502: 1, wantMatch: true,
			wantTotal: 3, wantWaiting: 3,
		},
		{
			name:    "a waiting runner of another installation breaks the overall count",
			runners: []*sandrunv1.Runner{runner(waiting, 501), runner(waiting, 502), runner(waiting, 0)},
			want501: 1, want502: 1, wantMatch: false,
			wantTotal: 3, wantWaiting: 3,
		},
		{
			name:    "a missing pool does not match",
			runners: []*sandrunv1.Runner{runner(waiting, 501)},
			want501: 1, want502: 1, wantMatch: false,
			wantTotal: 1, wantWaiting: 1,
		},
		{
			name:    "an empty response matches zero pools",
			runners: nil,
			want501: 0, want502: 0, wantMatch: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newWarmSnapshot(tt.runners)
			if got := s.hasPools(tt.want501, tt.want502); got != tt.wantMatch {
				t.Errorf("hasPools(%d, %d) = %v, want %v", tt.want501, tt.want502, got, tt.wantMatch)
			}
			if s.total != tt.wantTotal {
				t.Errorf("total = %d, want %d", s.total, tt.wantTotal)
			}
			if s.waiting != tt.wantWaiting {
				t.Errorf("waiting = %d, want %d", s.waiting, tt.wantWaiting)
			}
		})
	}
}
