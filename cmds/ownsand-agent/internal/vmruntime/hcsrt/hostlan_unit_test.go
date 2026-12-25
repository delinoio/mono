// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"net"
)

// pickHostLANAddress returns an IPv4 address of a host interface that is not
// loopback or link-local, which the OUTBOUND policy of the Hyper-V integration
// test must block. override, when it is not empty, wins. When no address is
// eligible, the address is empty and reason says why, so that the test can
// name the host LAN case that it did not perform.
func pickHostLANAddress(override string, addrs []net.Addr, addrsErr error) (addr, reason string) {
	if override != "" {
		return override, ""
	}
	if addrsErr != nil {
		return "", "listing the host interface addresses failed: " + addrsErr.Error()
	}
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		if ip := ipn.IP.To4(); ip != nil && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
			return ip.String(), ""
		}
	}
	return "", "the host has no non-loopback, non-link-local IPv4 interface address"
}
