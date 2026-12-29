// SPDX-License-Identifier: FSL-1.1-ALv2

package netstack

func newHostNameservers() func() []string {
	source := &resolvConfNameservers{path: "/etc/resolv.conf"}
	source.nameservers()
	return source.nameservers
}
