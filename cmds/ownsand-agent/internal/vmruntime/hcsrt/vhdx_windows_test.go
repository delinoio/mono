// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/Microsoft/go-winio/vhd"
)

func TestVHDXProviderSubtype(t *testing.T) {
	if os.Getenv("OWNSAND_HV_TEST_BUILD_VM") != "1" {
		t.Skip("set OWNSAND_HV_TEST_BUILD_VM=1 on an elevated Hyper-V host")
	}
	if err := CheckHost(); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	newDisk := func(name string, flags vhd.CreateVirtualDiskFlag) string {
		t.Helper()
		path := filepath.Join(dir, name)
		handle, err := vhd.CreateVirtualDisk(path, vhd.VirtualDiskAccessNone, flags,
			&vhd.CreateVirtualDiskParameters{Version: 2, Version2: vhd.CreateVersion2{MaximumSize: 64 << 20}})
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.CloseHandle(handle); err != nil {
			t.Fatal(err)
		}
		return path
	}
	checkSubtype := func(path string, want uint32) {
		t.Helper()
		if subtype, err := vhdxProviderSubtype(path); err != nil || subtype != want {
			t.Fatalf("VHDX subtype of %s = %d, %v, want %d", filepath.Base(path), subtype, err, want)
		}
	}

	fixed := newDisk("fixed.vhdx", vhd.CreateVirtualDiskFlagFullPhysicalAllocation)
	checkSubtype(fixed, uint32(vhdProviderSubtypeFixed))
	parent := newDisk("dynamic.vhdx", vhd.CreateVirtualDiskFlagNone)
	checkSubtype(parent, uint32(vhdProviderSubtypeDynamic))

	const differencingSubtype = 4
	child := filepath.Join(dir, "child.vhdx")
	if err := vhd.CreateDiffVhd(child, parent, 1); err != nil {
		t.Fatal(err)
	}
	checkSubtype(child, differencingSubtype)
	if err := os.Remove(parent); err != nil {
		t.Fatal(err)
	}
	checkSubtype(child, differencingSubtype)
	if _, err := VHDXSize(child); err == nil {
		t.Fatal("normal size query succeeded with a missing parent disk")
	}
}
