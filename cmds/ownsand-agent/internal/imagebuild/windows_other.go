// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package imagebuild

import (
	"errors"
	"fmt"
)

func windowsBuilder() (imageBuilder, error) {
	return nil, fmt.Errorf("%w: Windows images are built on a Windows host with Hyper-V", ErrUnsupported)
}

// probeWindowsNativeMachine exists so that the shared probe variable compiles
// on every host; windowsBuilder rejects non-Windows hosts before it is used.
func probeWindowsNativeMachine() (uint16, error) {
	return 0, errors.New("the host is not Windows")
}
