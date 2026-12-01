// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !unix && !windows

package guest

import (
	"errors"
	"os"
)

func checkWriteWorkspaceAccess(*os.File) error { return errors.ErrUnsupported }
