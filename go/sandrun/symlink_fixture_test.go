// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
)

// probeSymlinkCreation checks whether the host lets this process create a
// symbolic link of each requested kind (true is a directory link) in scratch,
// which must be on the volume that the fixture uses. It does not use the guest
// command, so a guest apply error cannot look like a host limitation.
//
// It returns denied when create reported an error that isPrivilegeDenied
// accepts, so the caller can skip. Any other error is returned as err and must
// fail the fixture.
func probeSymlinkCreation(scratch string, create func(oldname, newname string) error, isPrivilegeDenied func(error) bool, directoryKinds ...bool) (denied, err error) {
	seen := map[bool]bool{}
	for _, directory := range directoryKinds {
		if seen[directory] {
			continue
		}
		seen[directory] = true
		kind, target := "file", filepath.Join(scratch, "probe-file-target")
		if directory {
			kind, target = "directory", filepath.Join(scratch, "probe-directory-target")
		}
		if directory {
			err = os.Mkdir(target, 0o755)
		} else {
			err = os.WriteFile(target, []byte("probe"), 0o644)
		}
		if err != nil {
			return nil, fmt.Errorf("create the %s link probe target: %w", kind, err)
		}
		// A relative target is how the guest fixtures write most links.
		link := filepath.Join(scratch, "probe-"+kind+"-link")
		if err := create(filepath.Base(target), link); err != nil {
			if isPrivilegeDenied(err) {
				return fmt.Errorf("%s link: %w", kind, err), nil
			}
			return nil, fmt.Errorf("create a %s link on the fixture volume: %w", kind, err)
		}
	}
	return nil, nil
}

// linkApplyFailure reports a guest apply link failure marker in out as an error
// that names the affected link and its target. It returns nil when out has no
// marker. Call it only after probeSymlinkCreation found no privilege limit.
func linkApplyFailure(out []byte, link, target string) error {
	if !bytes.Contains(out, []byte(linkFailedPrefix)) {
		return nil
	}
	return fmt.Errorf("guest apply failed to create link %q -> %q on a host that creates symbolic links: %s", link, target, out)
}
