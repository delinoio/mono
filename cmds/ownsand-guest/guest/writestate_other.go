// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !unix && !windows

package guest

import (
	"errors"
	"io/fs"
	"os"
)

// fileIdentity is not implemented on this platform. An identity is required
// to create a recoverable staging file. Implement it with the first guest
// image for this platform.
type fileIdentity struct {
	Device uint64 `json:"device"`
	Index  uint64 `json:"index"`
}

// isAbsentError reports whether err shows that the looked-up path does not exist.
func isAbsentError(err error) bool { return errors.Is(err, fs.ErrNotExist) }

func identityOfFile(*os.File) (fileIdentity, error) { return fileIdentity{}, errors.ErrUnsupported }

func identityOfPath(string) (fileIdentity, error) { return fileIdentity{}, errors.ErrUnsupported }

func publishWriteFile(*writeEntry, fileIdentity) error { return errors.ErrUnsupported }

// syncDirectoryEntries does nothing on this platform, which has no known
// directory flush. Implement it with the first guest image for this platform.
func syncDirectoryEntries(string) error { return nil }
