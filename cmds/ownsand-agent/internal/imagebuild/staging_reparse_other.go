// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package imagebuild

import "errors"

// nameSurrogate is unreachable outside Windows: windowsJunctionCandidate
// reports no entry there.
func nameSurrogate(string) (bool, error) {
	return false, errors.ErrUnsupported
}
