// SPDX-License-Identifier: Apache-2.0

//go:build !unix

package fsutil

import "os"

type tarDirectoryIdentity string

func identifyTarDirectory(_ *os.Root, path string) (tarDirectoryIdentity, error) {
	return tarDirectoryIdentity(path), nil
}
