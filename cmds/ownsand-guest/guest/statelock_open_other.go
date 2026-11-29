// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !unix

package guest

import (
	"os"
	"path/filepath"
)

func openStateLockFile(dir string) (*os.File, error) {
	return os.OpenFile(filepath.Join(dir, stateLockName), os.O_RDWR|os.O_CREATE, stateLockMode)
}
