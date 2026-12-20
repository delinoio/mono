// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"path/filepath"
	"strings"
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

func TestUTF16UnitsCountsCodeUnitsNotBytes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		in   string
		want int
	}{
		{"empty", "", 0},
		{"ascii", "abc", 3},
		{"hangul_three_bytes_one_unit", "한글", 2},
		{"emoji_four_bytes_two_units", "🙂", 2},
		{"mixed", `C:\r한🙂\src`, 11},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := utf16Units(tc.in); got != tc.want {
				t.Fatalf("utf16Units(%q) = %d, want %d", tc.in, got, tc.want)
			}
		})
	}
}

func TestExceedsWin32LimitCountsTheTerminatingNUL(t *testing.T) {
	t.Parallel()
	// 259 units plus the NUL fill MAX_PATH exactly; 260 units do not fit.
	if exceedsWin32Limit(strings.Repeat("a", win32MaxPath-1)) {
		t.Error("a 259-unit path with its NUL fits in MAX_PATH but is reported as exceeding it")
	}
	if !exceedsWin32Limit(strings.Repeat("a", win32MaxPath)) {
		t.Error("a 260-unit path with its NUL does not fit in MAX_PATH but is reported as fitting")
	}
	// 100 three-byte runes are 300 bytes but 100 units, so they fit.
	if exceedsWin32Limit(strings.Repeat("한", 100)) {
		t.Error("a 100-unit multibyte path is reported as exceeding MAX_PATH because of its byte length")
	}
	// 130 emoji are 520 bytes and 260 units, so they do not fit.
	if !exceedsWin32Limit(strings.Repeat("🙂", 130)) {
		t.Error("a 260-unit emoji path is reported as fitting in MAX_PATH")
	}
}

func TestLongPathDirExceedsTheLimitForAsciiAndMultibyteRoots(t *testing.T) {
	t.Parallel()
	const margin = 40
	for _, tc := range []struct {
		name          string
		base, segment string
	}{
		{"ascii", filepath.Join("root", "base"), strings.Repeat("d", 50)},
		{"hangul_root", filepath.Join("root", strings.Repeat("한", 90)), strings.Repeat("d", 50)},
		{"emoji_root", filepath.Join("root", strings.Repeat("🙂", 45)), strings.Repeat("d", 50)},
		{"hangul_segments", filepath.Join("root", "한글"), strings.Repeat("한", 50)},
		{"emoji_segments", filepath.Join("root", "🙂"), strings.Repeat("🙂", 25)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := longPathDir(t, tc.base, tc.segment, "src", margin)
			if got := utf16Units(dir); got < win32MaxPath+margin {
				t.Errorf("directory has %d UTF-16 units, want at least %d", got, win32MaxPath+margin)
			}
			for _, leaf := range []string{"src", "dst"} {
				path := filepath.Join(dir, leaf)
				if !exceedsWin32Limit(path) {
					t.Errorf("%s path has %d UTF-16 units plus NUL, which fits in MAX_PATH", leaf, utf16Units(path))
				}
			}
			// A byte-length measure would have stopped early for the multibyte
			// cases: the directory must have more bytes than units there.
			if strings.ContainsFunc(tc.base+tc.segment, func(r rune) bool { return r > 0x7f }) && len(dir) <= utf16Units(dir) {
				t.Errorf("multibyte directory has %d bytes and %d units, want more bytes than units", len(dir), utf16Units(dir))
			}
		})
	}
}
