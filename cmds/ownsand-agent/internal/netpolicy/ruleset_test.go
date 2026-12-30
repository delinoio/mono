// SPDX-License-Identifier: FSL-1.1-ALv2

package netpolicy

import "net/netip"

// Ruleset returns the ruleset without forwarding guard rules.
func Ruleset(v4, v6 []netip.Prefix, assignments []TapGateway) string {
	return ruleset(v4, v6, assignments, "")
}
