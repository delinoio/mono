// SPDX-License-Identifier: FSL-1.1-ALv2

// Package version holds the running agent version. Compare versions with
// github.com/delinoio/mono/internal/semver.
package version

const developmentVersion = "0.0.0-dev"

// Version is the running agent version. Release builds set it with
// -ldflags "-X github.com/delinoio/mono/cmds/ownsand-agent/internal/version.Version=<version>".
var Version = developmentVersion

// IsDevelopment identifies an unversioned build used by the test harness.
func IsDevelopment() bool { return Version == developmentVersion }
