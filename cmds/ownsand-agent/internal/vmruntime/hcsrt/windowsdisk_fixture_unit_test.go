// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"math"
	"strings"
	"testing"
)

func TestWindowsFixtureDiskFor(t *testing.T) {
	t.Parallel()

	const gib = int64(1) << 30
	const mib = int64(1) << 20
	for _, tc := range []struct {
		name          string
		diskBytes     int64
		wantRequest   int64
		wantThreshold int64
	}{
		{name: "default 32 GiB image", diskBytes: 32 * gib, wantRequest: 40, wantThreshold: 38},
		{name: "40 GiB image", diskBytes: 40 * gib, wantRequest: 48, wantThreshold: 46},
		{name: "48 GiB image", diskBytes: 48 * gib, wantRequest: 56, wantThreshold: 54},
		{name: "48 GiB and 1 MiB rounds up", diskBytes: 48*gib + mib, wantRequest: 57, wantThreshold: 55},
		{name: "one byte above 1 GiB", diskBytes: gib + 1, wantRequest: 10, wantThreshold: 8},
		{name: "largest image that fits twice", diskBytes: 92 * gib, wantRequest: 100, wantThreshold: 98},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := windowsFixtureDiskFor(tc.diskBytes)
			if err != nil {
				t.Fatalf("windowsFixtureDiskFor(%d): %v", tc.diskBytes, err)
			}
			if got.RequestGiB != tc.wantRequest || got.PartitionThresholdGiB != tc.wantThreshold {
				t.Fatalf("windowsFixtureDiskFor(%d) = %+v, want request %d and threshold %d", tc.diskBytes, got, tc.wantRequest, tc.wantThreshold)
			}
			if got.RequestGiB*windowsFixtureLiveSandboxes > windowsFixtureDeviceDiskGiB {
				t.Fatalf("request %d GiB does not fit twice in the %d GiB device budget", got.RequestGiB, windowsFixtureDeviceDiskGiB)
			}
			// The threshold must exceed the original virtual size so the
			// probe proves growth.
			if got.PartitionThresholdGiB*gib <= tc.diskBytes {
				t.Fatalf("threshold %d GiB does not exceed the image disk of %d bytes", got.PartitionThresholdGiB, tc.diskBytes)
			}
		})
	}

	for _, tc := range []struct {
		name      string
		diskBytes int64
		wantText  string
	}{
		{name: "92 GiB and 1 MiB", diskBytes: 92*gib + mib, wantText: "fixture limit of 92 GiB"},
		{name: "zero bytes", diskBytes: 0, wantText: "not above 1 GiB"},
		{name: "negative", diskBytes: -gib, wantText: "not above 1 GiB"},
		{name: "exactly 1 GiB", diskBytes: gib, wantText: "not above 1 GiB"},
		{name: "maximum signed 64-bit size", diskBytes: math.MaxInt64, wantText: "fixture limit of 92 GiB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := windowsFixtureDiskFor(tc.diskBytes)
			if err == nil {
				t.Fatalf("windowsFixtureDiskFor(%d) = %+v, want an error", tc.diskBytes, got)
			}
			if !strings.Contains(err.Error(), tc.wantText) {
				t.Fatalf("windowsFixtureDiskFor(%d) error %q does not contain %q", tc.diskBytes, err, tc.wantText)
			}
		})
	}
}
