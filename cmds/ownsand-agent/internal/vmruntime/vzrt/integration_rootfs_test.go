// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt_test

import (
	"fmt"
	"strconv"
	"strings"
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
