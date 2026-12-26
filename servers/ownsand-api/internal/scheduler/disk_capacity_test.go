// SPDX-License-Identifier: FSL-1.1-ALv2

package scheduler

import (
	"math"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestDiskCapacityCheck checks the transient disk rule over the whole range
// of the stored allocation, including values where the sum of the allocation
// and the request does not fit in a signed 64-bit integer. The free-disk
// sample of linuxDevice (100 GiB) stays large enough in every case, so only
// the logical disk limit decides.
func TestDiskCapacityCheck(t *testing.T) {
	const limit = 50
	for _, tc := range []struct {
		name      string
		allocated int64
		request   int64
		limit     int64
		want      Outcome
	}{
		{"empty device", 0, 10, limit, Eligible},
		{"exact fit", limit - 10, 10, limit, Eligible},
		{"one GiB over", limit - 9, 10, limit, Transient},
		{"allocation above a lowered limit", limit + 1, 10, limit, Transient},
		{"allocation of the largest int64", math.MaxInt64, 10, limit, Transient},
		{"sum beyond the largest int64", math.MaxInt64 - 1, 2, math.MaxInt64, Transient},
		{"largest allocation with the largest limit", math.MaxInt64, 1, math.MaxInt64, Transient},
		{"exact fit at the largest limit", math.MaxInt64 - 2, 2, math.MaxInt64, Eligible},
		{"one over at the largest limit", math.MaxInt64 - 1, 2, math.MaxInt64, Transient},
		{"request above the total", 0, limit + 1, limit, Permanent},
		{"request above the total with a huge allocation", math.MaxInt64, limit + 1, limit, Permanent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := linuxRequest()
			req.DiskGiB = tc.request
			d := linuxDevice("d")
			d.Limits.DiskGib = tc.limit
			d.Allocation = &ownsandv1.DeviceAllocation{DiskGib: tc.allocated}
			got, reason := Evaluate(req, d, now)
			if got != tc.want {
				t.Fatalf("Evaluate = %v (%q), want %v", got, reason, tc.want)
			}
			switch tc.want {
			case Transient:
				if reason != "running sandboxes hold the disk capacity" {
					t.Fatalf("reason = %q", reason)
				}
			case Permanent:
				if reason != "the request needs more disk than the device limit" {
					t.Fatalf("reason = %q", reason)
				}
			}
		})
	}

	// The physical free-disk check stays independent of the logical limit.
	req := linuxRequest()
	req.DiskGiB = 2
	d := linuxDevice("d")
	d.Capabilities.FreeDiskBytes = 1 << 30
	if got, reason := Evaluate(req, d, now); got != Transient || reason != "the device does not have enough free disk space" {
		t.Fatalf("Evaluate = %v (%q), want a transient free-disk result", got, reason)
	}

	// Place maps the outcomes to the API codes.
	d = linuxDevice("d")
	d.Limits.DiskGib = math.MaxInt64
	d.Allocation = &ownsandv1.DeviceAllocation{DiskGib: math.MaxInt64 - 1}
	if _, err := Place(req, []Device{d}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("sum beyond the largest int64: %v", err)
	}
	d.Limits.DiskGib = limit
	req.DiskGiB = limit + 1
	if _, err := Place(req, []Device{d}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("request above the total: %v", err)
	}
}
