// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"path/filepath"
	"testing"
	utf16enc "unicode/utf16"
)

// win32MaxPath is the Win32 MAX_PATH limit in UTF-16 code units, including the
// terminating NUL. It is defined here, and not read from golang.org/x/sys/windows,
// so that the fixture arithmetic below runs on every platform.
const win32MaxPath = 260

// utf16Units returns the number of UTF-16 code units that the Win32 API sees
// for s. len(s) counts UTF-8 bytes instead, which is wrong for any non-ASCII
// path: a Hangul rune is three bytes but one unit, and an emoji is four bytes
// but a two-unit surrogate pair.
func utf16Units(s string) int {
	return len(utf16enc.Encode([]rune(s)))
}

// exceedsWin32Limit reports whether path, with its terminating NUL, does not
// fit in MAX_PATH UTF-16 code units, so that CopyFileExW rejects it unless it
// carries the extended-length prefix.
func exceedsWin32Limit(path string) bool {
	return utf16Units(path)+1 > win32MaxPath
}

// longPathDir returns base joined with as many repetitions of segment as it
// takes for both the directory and the file leaf inside it to exceed the
// Win32 limit with margin UTF-16 units to spare. It measures UTF-16 units and
// not bytes, so a multibyte base or segment does not leave a path "long" in
// bytes but under the limit in units. It does not touch the file system.
func longPathDir(t *testing.T, base, segment, leaf string, margin int) string {
	t.Helper()
	if utf16Units(segment) == 0 {
		t.Fatal("long path segment must not be empty")
	}
	dir := base
	for utf16Units(dir) < win32MaxPath+margin || !exceedsWin32Limit(filepath.Join(dir, leaf)) {
		dir = filepath.Join(dir, segment)
	}
	return dir
}
