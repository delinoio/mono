// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// captureSize returns the total size of the artifacts that a capture of a
// guestOS guest must have written to dir. The guest OS and hasMemoryState
// select the required files, so a file that cannot be read fails the capture
// instead of publishing a snapshot that understates its size or cannot be
// restored. A nil stat means os.Stat.
func captureSize(dir string, guestOS ownsandv1.GuestOs, hasMemoryState bool, stat func(string) (os.FileInfo, error)) (int64, error) {
	if stat == nil {
		stat = os.Stat
	}
	var names []string
	if guestOS == ownsandv1.GuestOs_GUEST_OS_MACOS {
		// A macOS snapshot always keeps the machine identifier.
		names = []string{images.MacOSDisk, images.MacOSAuxStorage, images.MacOSHardwareModel, images.MacOSMachineID}
		if hasMemoryState {
			names = append(names, snapState)
		}
	} else {
		names = []string{snapDisk}
		if hasMemoryState {
			names = append(names, snapState, snapMachineID)
		}
	}
	var size int64
	for _, name := range names {
		st, err := stat(filepath.Join(dir, name))
		if err != nil {
			return 0, fmt.Errorf("vzrt: read the size of the snapshot artifact %q: %w", name, err)
		}
		size += st.Size()
	}
	return size, nil
}
