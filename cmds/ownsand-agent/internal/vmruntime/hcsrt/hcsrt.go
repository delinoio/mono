// SPDX-License-Identifier: FSL-1.1-ALv2

// Package hcsrt is the Windows sandbox runtime: one Hyper-V VM per sandbox,
// created through the Host Compute Service (HCS) API of computecore.dll. It
// boots the Linux base image with the HCS Linux direct kernel boot (console
// on COM1, root on the synthetic SCSI disk), reaches the guest helper over a
// Hyper-V socket (vsock in the Linux guest), and carries the Ethernet frames
// of OUTBOUND sandboxes over a second Hyper-V socket to a userspace network
// stack (package netstack), so the agent applies the network policy to
// every guest connection. No Hyper-V network adapter or virtual switch is
// used. Each compute system is created with
// ShouldTerminateOnLastHandleClosed and the agent holds its only handle, so
// the VM ends with the agent process.
//
// Windows guests boot the Windows base image (a dynamic VHDX that
// `ownsand-agent image build` makes, see package imagebuild) with the
// Hyper-V UEFI firmware; their guest helper is a LocalSystem service that
// listens on the Hyper-V socket service ID of vsock port GuestPort. Windows
// guests run only with network mode NONE in this version.
//
// The agent must run elevated (as an Administrator or SYSTEM) on a host with
// Hyper-V enabled.
//
// See docs/cmds-ownsand-agent-foundation.md.
package hcsrt

import (
	"log/slog"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// Vsock ports of the guest. A Linux guest sees Hyper-V sockets as AF_VSOCK;
// port N is the Hyper-V socket service ID {N:08x}-facb-11e6-bd58-64006a7986d3.
const (
	// GuestPort is the port of the guest helper.
	GuestPort = 1024
	// TunnelPort is the port of the network tunnel of OUTBOUND sandboxes
	// (see cmds/ownsand-guest/tunnel_linux.go).
	TunnelPort = 1025
)

// Owner is the HCS owner of the agent's compute systems. A restarted agent
// finds compute systems that outlived an earlier agent process by it.
const Owner = "ownsand-agent"

// systemIDPrefix prefixes the sandbox ID in the compute system ID.
const systemIDPrefix = "ownsand-"

// File names inside a VM directory and a snapshot directory. A Windows
// snapshot also holds a copy of the image.json of its base image, so its
// resource minimums outlive an image rebuild.
const (
	diskFile        = "disk.vhd"
	windowsDiskFile = "disk.vhdx"
	consoleFile     = "console.log"
	snapDisk        = "disk.vhd"
	snapWindowsDisk = "disk.vhdx"
)

// CheckID names the hypervisor checks of the runtime.
const (
	checkHyperV       = "hyper-v"
	checkImage        = "linux-base-image"
	checkWindowsImage = "windows-base-image"
	checkNetwork      = "outbound-network"
	// checkMemoryStatePause is present only when the runtime offers the
	// memory-state pause (Options.MemoryStatePause).
	checkMemoryStatePause = vmruntime.CheckMemoryStatePause
)

// Windows guest helper installation of the Windows base image. The image
// build installs the helper at WindowsGuestBinary and registers it as the
// auto-start LocalSystem service WindowsGuestService with
// WindowsGuestListen, the Hyper-V socket service ID that the runtime dials
// (winio.VsockServiceID(GuestPort)). It also installs the license of the
// helper at WindowsGuestLicense.
const (
	WindowsGuestBinary  = `C:\Program Files\OwnSand\ownsand-guest.exe`
	WindowsGuestLicense = `C:\Program Files\OwnSand\ownsand-guest-LICENSE.txt`
	WindowsGuestService = "ownsand-guest"
	WindowsGuestListen  = "hvsock://00000400-facb-11e6-bd58-64006a7986d3"
)

// Options configure the runtime.
type Options struct {
	// Kernel and Rootfs are the Linux base image: the uncompressed x86_64
	// vmlinux and the ext4 root file system.
	Kernel string
	Rootfs string
	// WindowsImage is the Windows base image directory (images/windows;
	// see package images).
	WindowsImage string
	// VMsDir holds the VM directories (<state>/vms).
	VMsDir string
	// Owner is the HCS owner of the compute systems of this runtime. Empty
	// selects Owner, the owner of the device agent's sandboxes. A runtime
	// with a distinct owner (such as an opt-in integration fixture) creates,
	// discovers and stops only compute systems of that owner.
	Owner string
	// MemoryStatePause offers the memory-state pause: Capabilities reports the
	// check memory-state-pause and PauseToMemoryState accepts a VM. The agent
	// contract allows the check only for a runtime whose save and restore were
	// verified on a real host, so the agent leaves this off until
	// TestHyperVMemoryStatePause passed there. A saved state restores
	// regardless of it.
	MemoryStatePause bool
	Logger           *slog.Logger
}
