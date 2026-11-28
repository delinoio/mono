// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !(darwin && cgo && arm64)

package imagebuild

import "fmt"

func macOSBuilder() (imageBuilder, error) {
	return nil, fmt.Errorf("%w: macOS images are built on an Apple silicon Mac by an agent built with cgo", ErrUnsupported)
}
