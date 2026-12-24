// SPDX-License-Identifier: Apache-2.0

package cli

import "github.com/delinoio/mono/oss/byoa/agent"

// Drivers returns the driver of each enabled agent in the order of the
// protocol. No driver exists yet.
func Drivers(DriverOptions) []agent.Driver {
	return nil
}
