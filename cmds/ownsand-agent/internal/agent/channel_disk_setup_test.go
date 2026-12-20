// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"errors"
	"sync/atomic"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestNewDiskSetupComplete(t *testing.T) {
	t.Parallel()
	caps := func(ids ...string) *ownsandv1.DeviceCapabilities {
		return &ownsandv1.DeviceCapabilities{DiskSetupCompleteSandboxIds: ids}
	}
	tests := []struct {
		name          string
		current, last *ownsandv1.DeviceCapabilities
		want          bool
	}{
		{name: "nothing listed", current: caps(), last: caps()},
		{name: "a newly listed sandbox", current: caps("a"), last: caps(), want: true},
		{name: "the same list", current: caps("a", "b"), last: caps("a", "b")},
		{name: "one more sandbox", current: caps("a", "b"), last: caps("a"), want: true},
		{name: "a sandbox left the list", current: caps("a"), last: caps("a", "b")},
		{name: "no last report", current: caps("a"), want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := newDiskSetupComplete(tc.current, tc.last); got != tc.want {
				t.Fatalf("newDiskSetupComplete = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestSampleFreeDiskPairsTheList checks that a failed free-disk measurement
// reports no sandbox as set up, because a failed measurement credits nothing,
// and that an idle agent lists none.
func TestSampleFreeDiskPairsTheList(t *testing.T) {
	t.Parallel()
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	var fail atomic.Bool
	a := newAgent(t, cp, st, id, func(opts *Options) {
		opts.FreeDisk = func() (int64, error) {
			if fail.Load() {
				return 0, errors.New("statfs failed")
			}
			return 7 << 30, nil
		}
	})
	t.Cleanup(a.shutdown)

	ids, free := a.sampleFreeDisk()
	if len(ids) != 0 || free != 7<<30 {
		t.Fatalf("idle agent sample = (%v, %d), want no sandbox and 7 GiB", ids, free)
	}
	report, _ := a.sampleCapabilities(t.Context())
	if got := report.GetCapabilities().GetDiskSetupCompleteSandboxIds(); len(got) != 0 {
		t.Fatalf("capability report lists %v, want none", got)
	}
	fail.Store(true)
	if ids, free = a.sampleFreeDisk(); ids != nil || free != 0 {
		t.Fatalf("failed measurement = (%v, %d), want no sandbox and 0 bytes", ids, free)
	}
}
