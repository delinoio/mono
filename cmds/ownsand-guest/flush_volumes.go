// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"
)

// The flush logic of the Windows guest helper lives in this file, apart from
// the Windows API calls of service_windows.go, so that tests drive it with a
// deterministic fake volumeAPI on every platform.

// driveTypeFixed is the value of DRIVE_FIXED that GetDriveType returns for a
// fixed disk.
const driveTypeFixed uint32 = 3

// volumeEnumerator walks the volumes of the machine (FindFirstVolume and
// FindNextVolume).
type volumeEnumerator interface {
	// next returns the GUID path of the next volume (`\\?\Volume{GUID}\`)
	// and io.EOF after the last volume. Any other error is an unexpected
	// enumeration failure, and next is not called again after it.
	next() (string, error)
	// close releases the enumeration handle. It is called once, also after
	// a failed next.
	close()
}

// volumeAPI is the seam between the flush logic and the Windows volume API.
type volumeAPI interface {
	enumerate() volumeEnumerator
	// mountPaths returns the drive-letter and folder paths of a volume, each
	// with a trailing backslash. A volume without a mount path returns none.
	mountPaths(volumeGUIDPath string) ([]string, error)
	// driveType returns the GetDriveType result for a mount root.
	driveType(root string) uint32
	// flush opens the volume by its GUID path without the trailing
	// backslash and calls FlushFileBuffers on the handle.
	flush(volumeDevicePath string) error
}

// flushVolumes flushes every mounted fixed volume once, whether it is
// reachable through a drive letter, a folder or both, and skips volumes that
// are not fixed or have no mount path. A failure on one volume is written to
// stderr and does not stop the other volumes. It returns the process exit
// code: 0 when every attempted flush succeeded and the enumeration ended
// normally, 1 otherwise.
func flushVolumes(api volumeAPI, stderr io.Writer) int {
	failed := 0
	e := api.enumerate()
	defer e.close()
	for {
		guidPath, err := e.next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			fmt.Fprintln(stderr, "ownsand-guest: list volumes:", err)
			failed++
			break
		}
		paths, err := api.mountPaths(guidPath)
		if err != nil {
			fmt.Fprintf(stderr, "ownsand-guest: list mount paths of %s: %v\n", guidPath, err)
			failed++
			continue
		}
		if len(paths) == 0 || api.driveType(paths[0]) != driveTypeFixed {
			continue
		}
		if err := api.flush(strings.TrimSuffix(guidPath, `\`)); err != nil {
			fmt.Fprintf(stderr, "ownsand-guest: flush %s (%s): %v\n", guidPath, paths[0], err)
			failed++
		}
	}
	if failed > 0 {
		return 1
	}
	return 0
}

// maxMountPathAttempts bounds the buffer growth of queryMountPaths when the
// mount paths of a volume change between two calls.
const maxMountPathAttempts = 8

// errMoreData marks the buffer-too-small result (ERROR_MORE_DATA) of a
// mount path query.
var errMoreData = errors.New("buffer too small for the mount paths")

// queryMountPaths runs get with a growing buffer and splits the double-NUL
// terminated multi-string result into paths. get fills buf, stores the
// required or written length in UTF-16 code units in n and returns
// errMoreData (possibly wrapped) when buf is too small.
func queryMountPaths(get func(buf []uint16, n *uint32) error) ([]string, error) {
	size := uint32(max(windowsMaxPath+1, 4))
	for range maxMountPathAttempts {
		buf := make([]uint16, size)
		var n uint32
		err := get(buf, &n)
		if err == nil {
			return splitMultiString(buf[:min(int(n), len(buf))]), nil
		}
		if !errors.Is(err, errMoreData) {
			return nil, err
		}
		// Use the length that the call returned, and grow when it does not
		// exceed the buffer, so the loop always makes progress.
		if n > size {
			size = n
		} else {
			size *= 2
		}
	}
	return nil, fmt.Errorf("mount paths kept changing after %d attempts: %w", maxMountPathAttempts, errMoreData)
}

// windowsMaxPath is MAX_PATH, the first buffer size for the mount paths of a
// volume.
const windowsMaxPath = 260

// splitMultiString splits a UTF-16 multi-string (strings separated by NUL,
// ended by an empty string) into its non-empty strings.
func splitMultiString(units []uint16) []string {
	var out []string
	start := 0
	for i, u := range units {
		if u != 0 {
			continue
		}
		if i > start {
			out = append(out, string(utf16.Decode(units[start:i])))
		}
		start = i + 1
	}
	if start < len(units) {
		out = append(out, string(utf16.Decode(units[start:])))
	}
	return out
}
