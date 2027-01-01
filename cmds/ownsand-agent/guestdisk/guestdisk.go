// SPDX-License-Identifier: FSL-1.1-ALv2

// Package guestdisk defines the Firecracker guest disk control endpoint.
package guestdisk

// Port is the vsock port of GuestDiskService in the Linux guest init process.
const Port = 1026

// BootFlag enables GuestDiskService for Firecracker OUTBOUND guests.
const BootFlag = "ownsand.disk_freeze=1"
