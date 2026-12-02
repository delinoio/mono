// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package main

import "testing"

// requireTrustedStatusFixture is a no-op here: the state directory uses the
// permissions of the process owner on these platforms.
func requireTrustedStatusFixture(*testing.T) {}
