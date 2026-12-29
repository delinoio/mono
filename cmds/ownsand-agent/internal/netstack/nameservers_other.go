// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !darwin && !windows

package netstack

// The userspace gateway is a macOS and Windows runtime component.
func newHostNameservers() func() []string { return nil }
