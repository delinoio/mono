// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import "testing"

func TestOrganizationDeletionSlotRelease(t *testing.T) {
	t.Parallel()

	service := &Service{organizationDeletionCapacity: 1}
	if !service.tryOrganizationDeletionSlot() {
		t.Fatal("first slot was unavailable")
	}
	if service.tryOrganizationDeletionSlot() {
		t.Fatal("took another slot at capacity")
	}
	<-service.organizationDeletionSlots
	if !service.tryOrganizationDeletionSlot() {
		t.Fatal("released slot was unavailable")
	}
}
