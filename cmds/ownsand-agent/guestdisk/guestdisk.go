// SPDX-License-Identifier: FSL-1.1-ALv2

// Package guestdisk defines the guest disk control endpoint.
package guestdisk

import "time"

// Port is the vsock port of GuestDiskService in a guest.
const Port = 1026

// BootFlag enables GuestDiskService in Linux guest init.
const BootFlag = "ownsand.disk_freeze=1"

// WindowsPauseBudget is shorter than the Windows VSS provider hold.
const WindowsPauseBudget = 5 * time.Second

// WindowsHold limits the wait inside CommitSnapshots to less than 10 seconds.
const WindowsHold = 8 * time.Second
