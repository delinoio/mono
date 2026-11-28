// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package imagebuild

import "fmt"

func windowsBuilder() (imageBuilder, error) {
	return nil, fmt.Errorf("%w: Windows images are built on a Windows host with Hyper-V", ErrUnsupported)
}
