// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"fmt"
	"slices"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func checkVirtualizationEntitlementCapabilities(caps *ownsandv1.DeviceCapabilities, wantEntitlement bool) error {
	checks := caps.GetHypervisorChecks()
	check := func(id string) *ownsandv1.HypervisorCheck {
		for _, row := range checks {
			if row.GetCheckId() == id {
				return row
			}
		}
		return nil
	}
	entitlement := check("virtualization-entitlement")
	if entitlement == nil {
		return fmt.Errorf("missing virtualization-entitlement check")
	}
	if entitlement.GetPassed() != wantEntitlement {
		return fmt.Errorf("virtualization-entitlement passed = %t, want %t", entitlement.GetPassed(), wantEntitlement)
	}
	if !check("linux-base-image").GetPassed() {
		return fmt.Errorf("linux-base-image check must pass")
	}
	framework := check("virtualization-framework")
	if framework == nil {
		return fmt.Errorf("missing virtualization-framework check")
	}
	guests, images := caps.GetGuestOses(), caps.GetBuiltBaseImages()
	if framework.GetPassed() && wantEntitlement {
		if !slices.Contains(guests, ownsandv1.GuestOs_GUEST_OS_LINUX) || !slices.Contains(images, ownsandv1.BaseImage_BASE_IMAGE_LINUX) {
			return fmt.Errorf("missing Linux guest or image support: guests = %v, images = %v", guests, images)
		}
	} else if len(guests) != 0 || len(images) != 0 || caps.GetMacosGuestsSupported() {
		return fmt.Errorf("unexpected support with framework available = %t and entitlement enabled = %t: guests = %v, images = %v, macOS guests = %t",
			framework.GetPassed(), wantEntitlement, guests, images, caps.GetMacosGuestsSupported())
	}
	return nil
}
