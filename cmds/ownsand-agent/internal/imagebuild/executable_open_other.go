// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !unix

package imagebuild

import "os"

func openExecutableFile(path string) (*os.File, error) {
	return os.Open(path)
}
