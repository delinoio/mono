// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build ownsand_setup

package main

import _ "embed"

// The release build maps these files from the immutable input artifacts
// with a Go build overlay. A regular build cannot install a test payload.

//go:embed agent.exe
var executable []byte

//go:embed LICENSE
var license []byte

//go:embed GO-LICENSE
var goLicense []byte

//go:embed THIRD-PARTY-LICENSES.txt
var thirdParty []byte

func init() {
	agent = executable
	notices = map[string][]byte{"LICENSE": license, "GO-LICENSE": goLicense, "THIRD-PARTY-LICENSES.txt": thirdParty}
}
