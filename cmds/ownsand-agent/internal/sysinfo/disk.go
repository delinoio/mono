// SPDX-License-Identifier: FSL-1.1-ALv2

package sysinfo

import (
	"math"
	"strings"
)

// availBytes converts the statfs available block count of an unprivileged
// user into bytes.
//
// The unit of the block counts (f_bavail, f_bfree and f_blocks) differs by
// platform: Linux reports them in units of the fragment size (f_frsize), which
// can be smaller than the preferred I/O block size (f_bsize), for example 4096
// against 131072 on some network and FUSE file systems; macOS reports them in
// units of f_bsize. A caller passes the fragment size when the platform has
// one (zero when it does not) and the block size, and a fragment size above
// zero wins over the block size.
func availBytes(bavail uint64, bsize, frsize int64) int64 {
	unit := bsize
	if frsize > 0 {
		unit = frsize
	}
	return clampFreeBytes(bavail, unit)
}

// clampFreeBytes converts an unsigned count to the signed byte capacity.
func clampFreeBytes(count uint64, unit int64) int64 {
	if unit <= 0 {
		return 0
	}
	if count > uint64(math.MaxInt64/unit) {
		return math.MaxInt64
	}
	return int64(count) * unit
}

// withUNCTrailingSeparator returns dir with a trailing backslash when dir is a
// Windows UNC path (`\\server\share` or `\\server\share\dir`) that lacks one.
//
// GetDiskFreeSpaceEx accepts a UNC directory only with a trailing backslash
// and fails for the same path without it. Local paths, including drive-letter
// and extended-length (`\\?\` and `\\.\`) forms, and paths that already end
// in a separator are returned unchanged. The function is pure so tests run on
// every platform; only the Windows probe calls it.
func withUNCTrailingSeparator(dir string) string {
	if !strings.HasPrefix(dir, `\\`) || strings.HasPrefix(dir, `\\?\`) || strings.HasPrefix(dir, `\\.\`) {
		return dir
	}
	// A UNC path needs a server and a share: `\\server\share`.
	rest := dir[2:]
	server, share, ok := strings.Cut(rest, `\`)
	if !ok || server == "" || share == "" {
		return dir
	}
	if strings.HasSuffix(dir, `\`) || strings.HasSuffix(dir, "/") {
		return dir
	}
	return dir + `\`
}
