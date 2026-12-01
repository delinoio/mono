// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"fmt"
	"syscall"
	"unsafe"

	"github.com/Microsoft/go-winio/vhd"
	"golang.org/x/sys/windows"
)

// go-winio binds creation, opening and attachment of virtual disks.
// The metadata query and resize procedures of virtdisk.dll are bound here.
var (
	modVirtDisk                   = windows.NewLazySystemDLL("virtdisk.dll")
	procGetVirtualDiskInformation = modVirtDisk.NewProc("GetVirtualDiskInformation")
	procResizeVirtualDisk         = modVirtDisk.NewProc("ResizeVirtualDisk")
)

const (
	getVirtualDiskInfoSize            = 1 // GET_VIRTUAL_DISK_INFO_SIZE
	getVirtualDiskInfoProviderSubtype = 7 // GET_VIRTUAL_DISK_INFO_PROVIDER_SUBTYPE
)

type vhdProviderSubtype uint32

const (
	vhdProviderSubtypeFixed   vhdProviderSubtype = 2
	vhdProviderSubtypeDynamic vhdProviderSubtype = 3
)

// virtualDiskSizeInfo is GET_VIRTUAL_DISK_INFO with its Size member.
type virtualDiskSizeInfo struct {
	Version      uint32
	_            uint32
	VirtualSize  uint64
	PhysicalSize uint64
	BlockSize    uint32
	SectorSize   uint32
}

// virtualDiskProviderSubtypeInfo is GET_VIRTUAL_DISK_INFO with its
// ProviderSubtype member. The union starts at byte 8 and occupies 24 bytes.
type virtualDiskProviderSubtypeInfo struct {
	Version         uint32
	_               uint32
	ProviderSubtype uint32
	_               [20]byte
}

func vhdxProviderSubtype(path string) (uint32, error) {
	// The disk may come from an imported snapshot. Prevent Windows from
	// resolving its parent paths while checking whether it is self-contained.
	h, err := vhd.OpenVirtualDiskWithParameters(path, vhd.VirtualDiskAccessNone, vhd.OpenVirtualDiskFlagNoParents,
		&vhd.OpenVirtualDiskParameters{Version: 2})
	if err != nil {
		return 0, fmt.Errorf("hcsrt: OpenVirtualDisk: %w", err)
	}
	defer syscall.CloseHandle(h)

	info := virtualDiskProviderSubtypeInfo{Version: getVirtualDiskInfoProviderSubtype}
	size := uint32(unsafe.Sizeof(info))
	r, _, _ := procGetVirtualDiskInformation.Call(uintptr(h), uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&info)), 0)
	if r != 0 {
		return 0, fmt.Errorf("hcsrt: GetVirtualDiskInformation: %w", syscall.Errno(r))
	}
	return info.ProviderSubtype, nil
}

// resizeVirtualDiskParameters is RESIZE_VIRTUAL_DISK_PARAMETERS version 1.
type resizeVirtualDiskParameters struct {
	Version uint32
	_       uint32
	NewSize uint64
}

// openVHDX opens a virtual disk for metadata operations. Resize needs a
// handle that OpenVirtualDisk version 2 opened with no access mask.
func openVHDX(path string) (syscall.Handle, error) {
	h, err := vhd.OpenVirtualDiskWithParameters(path, vhd.VirtualDiskAccessNone, vhd.OpenVirtualDiskFlagNone,
		&vhd.OpenVirtualDiskParameters{Version: 2})
	if err != nil {
		return 0, fmt.Errorf("hcsrt: open %s: %w", path, err)
	}
	return h, nil
}

// vhdxSize returns the virtual size of an open virtual disk.
func vhdxSize(h syscall.Handle) (uint64, error) {
	info := virtualDiskSizeInfo{Version: getVirtualDiskInfoSize}
	size := uint32(unsafe.Sizeof(info))
	r, _, _ := procGetVirtualDiskInformation.Call(uintptr(h), uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&info)), 0)
	if r != 0 {
		return 0, fmt.Errorf("hcsrt: GetVirtualDiskInformation: %w", syscall.Errno(r))
	}
	return info.VirtualSize, nil
}

// growVHDX grows the virtual disk at path to at least size bytes (rounded
// up to 1 MiB) and returns its virtual size; the guest grows its Windows
// partition into the new space at boot. A size below the virtual size of
// the disk fails with an error that wraps vmruntime.ErrUnsupported (see
// checkWindowsDiskSize) before the disk changes: a VHDX cannot shrink below
// its partitions, and keeping the larger disk would give the guest more
// capacity than the sandbox reserves.
func growVHDX(path string, size int64) (int64, error) {
	h, err := openVHDX(path)
	if err != nil {
		return 0, err
	}
	defer syscall.CloseHandle(h)
	cur, err := vhdxSize(h)
	if err != nil {
		return 0, err
	}
	if err := checkWindowsDiskSize(size, int64(cur)); err != nil {
		return 0, err
	}
	want := (uint64(size) + vhdAlign - 1) / vhdAlign * vhdAlign
	if want == cur {
		return int64(cur), nil
	}
	params := resizeVirtualDiskParameters{Version: 1, NewSize: want}
	// RESIZE_VIRTUAL_DISK_FLAG_NONE, synchronous (no OVERLAPPED).
	r, _, _ := procResizeVirtualDisk.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&params)), 0)
	if r != 0 {
		return 0, fmt.Errorf("hcsrt: resize %s to %d bytes: %w", path, want, syscall.Errno(r))
	}
	return int64(want), nil
}

// VHDXSize returns the virtual size of the virtual disk at path.
func VHDXSize(path string) (int64, error) {
	h, err := openVHDX(path)
	if err != nil {
		return 0, err
	}
	defer syscall.CloseHandle(h)
	n, err := vhdxSize(h)
	return int64(n), err
}
