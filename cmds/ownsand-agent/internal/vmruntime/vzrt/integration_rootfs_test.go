// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// rootfsGrowthMinKiB is the root file system capacity the guest must report
// after the 2 GiB disk was created. It allows for ext4 overhead on the 2 GiB
// disk, as in the Hyper-V test.
const rootfsGrowthMinKiB = 1536 * 1024

// requireRootfsBelowGrowthThreshold rejects a root file system image whose file
// length already reaches the capacity that checkLinuxRootfsGrowth requires: a
// guest that boots such an image reports the capacity without any growth, so
// the growth check could pass although the guest never resized its file system.
func requireRootfsBelowGrowthThreshold(size int64) error {
	const limit = int64(rootfsGrowthMinKiB) * 1024
	if size >= limit {
		return fmt.Errorf("the root file system image is %d bytes, which must stay below %d bytes (%d KiB) so that the growth check proves that the guest resized it: build a smaller image, for example with cmds/ownsand-agent/images/linux/build-image.sh <arch> <output-dir> 256", size, limit, rootfsGrowthMinKiB)
	}
	return nil
}

func TestRequireRootfsBelowGrowthThreshold(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int64
		pass bool
	}{
		{name: "256 MiB default image", size: 256 << 20, pass: true},
		{name: "1 GiB image", size: 1 << 30, pass: true},
		{name: "one byte below the threshold", size: 1610612735, pass: true},
		{name: "at the threshold", size: 1610612736},
		{name: "2 GiB image", size: 2147483648},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := requireRootfsBelowGrowthThreshold(tc.size)
			if tc.pass {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil {
				t.Fatalf("size %d was accepted", tc.size)
			}
			for _, want := range []string{strconv.FormatInt(tc.size, 10), "1610612736", "build-image.sh"} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error %q does not mention %q", err, want)
				}
			}
		})
	}
}

func checkLinuxRootfsGrowth(out string) error {
	const minKiB = rootfsGrowthMinKiB
	lines := strings.SplitN(out, "\n", 4)
	if len(lines) < 3 {
		return fmt.Errorf("missing df row: %q", out)
	}
	fields := strings.Fields(lines[2])
	if len(fields) < 2 {
		return fmt.Errorf("missing root file system capacity in df row: %q", out)
	}
	if blocks, err := strconv.ParseInt(fields[1], 10, 64); err != nil || blocks < minKiB {
		return fmt.Errorf("root file system did not report at least %d KiB: %q", minKiB, out)
	}
	return nil
}

func TestLinuxRootfsGrowth(t *testing.T) {
	const greeting = "hello\nLinux aarch64"
	for _, tc := range []struct {
		name string
		out  string
		pass bool
	}{
		{name: "missing row", out: greeting},
		{name: "missing capacity", out: greeting + "\n/dev/vda\nlo\n"},
		{name: "nonnumeric capacity", out: greeting + "\n/dev/vda unknown 200000 810000 20% /\nlo\n"},
		{name: "ungrown capacity", out: greeting + "\n/dev/vda 1010000 200000 810000 20% /\nlo\n"},
		{name: "just below minimum", out: greeting + "\n/dev/vda 1572863 200000 1372863 13% /\nlo\n"},
		{name: "at minimum", out: greeting + "\n/dev/vda 1572864 200000 1372864 13% /\nlo\n", pass: true},
		{name: "above minimum", out: greeting + "\n/dev/vda 2000000 200000 1800000 10% /\nlo\n", pass: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkLinuxRootfsGrowth(tc.out)
			if tc.pass {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), strconv.Quote(tc.out)) {
				t.Fatalf("expected an error with observed output %q, got %v", tc.out, err)
			}
		})
	}
}
