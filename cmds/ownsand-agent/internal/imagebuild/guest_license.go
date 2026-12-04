// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import _ "embed"

// guestLicense is the license of the guest helper. A guest image that contains
// the helper carries it (see the repository license contract), so the macOS
// and Windows builders install it next to the helper. The agent runs outside a
// checkout, and go:embed cannot read ../../../ownsand-guest/LICENSE, so this
// package keeps a copy. TestGuestLicenseCopyMatchesTheSource fails when the
// copy differs from cmds/ownsand-guest/LICENSE: after a license change, copy
// that file over ownsand-guest-license.txt in the same change set.
//
//go:embed ownsand-guest-license.txt
var guestLicense []byte
