// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package netstack

// hostNameservers is nil outside Windows: the DNS service of
// gvisor-tap-vsock reads /etc/resolv.conf, which these hosts have, so
// every query goes to it unchanged. See dnsforward.go.
var hostNameservers func() []string
