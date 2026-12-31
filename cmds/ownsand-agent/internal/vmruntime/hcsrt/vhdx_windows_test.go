// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/Microsoft/go-winio/vhd"
)

// This test creates real virtual disks. Run it on a Windows host that has
// virtdisk.dll (Hyper-V is not needed) with OWNSAND_HV_TEST_VHDX=1.
func TestVHDXProviderSubtype(t *testing.T) {
	t.Parallel()
	if os.Getenv("OWNSAND_HV_TEST_VHDX") != "1" {
		t.Skip("set OWNSAND_HV_TEST_VHDX=1 on a Windows host")
	}
	dir := t.TempDir()
	parent := filepath.Join(dir, "parent.vhdx")
	child := filepath.Join(dir, "child.vhdx")
	handle, err := vhd.CreateVirtualDisk(parent, vhd.VirtualDiskAccessNone, vhd.CreateVirtualDiskFlagNone,
		&vhd.CreateVirtualDiskParameters{Version: 2, Version2: vhd.CreateVersion2{MaximumSize: 1 << 30}})
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.CloseHandle(handle); err != nil {
		t.Fatal(err)
	}
	if err := vhd.CreateDiffVhd(child, parent, 1); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		path string
		want vhdProviderSubtype
	}{
		{"dynamic", parent, vhdProviderSubtypeDynamic},
		{"differencing", child, vhdProviderSubtypeDifferencing},
	} {
		got, err := vhdxProviderSubtype(tc.path)
		if err != nil || vhdProviderSubtype(got) != tc.want {
			t.Fatalf("%s: vhdxProviderSubtype = %d, %v, want %d", tc.name, got, err, tc.want)
		}
	}

	// The parent is gone. The check still works because it opens no parent,
	// while an open without NO_PARENTS resolves the chain and fails.
	if err := os.Remove(parent); err != nil {
		t.Fatal(err)
	}
	got, err := vhdxProviderSubtype(child)
	if err != nil || vhdProviderSubtype(got) != vhdProviderSubtypeDifferencing {
		t.Fatalf("child without parent: vhdxProviderSubtype = %d, %v, want %d", got, err, vhdProviderSubtypeDifferencing)
	}
	if size, err := VHDXSize(child); err == nil {
		t.Fatalf("VHDXSize of a child without its parent = %d, want an error from the parent chain", size)
	}
}
