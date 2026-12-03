// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import "time"

// SetFixtureRPCTimeout replaces the fixture helper bound for one test and
// returns the restore function.
func SetFixtureRPCTimeout(d time.Duration) (restore func()) {
	old := fixtureRPCTimeout
	fixtureRPCTimeout = d
	return func() { fixtureRPCTimeout = old }
}
