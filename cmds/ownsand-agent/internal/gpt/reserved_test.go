// SPDX-License-Identifier: FSL-1.1-ALv2

package gpt

import (
	"bytes"
	"encoding/binary"
	"os"
	"strings"
	"testing"
)

// reservedOf reads the reserved field of the header at sector lba straight from
// the bytes of the disk, at its fixed offset.
func reservedOf(t *testing.T, f *os.File, lba uint64) uint32 {
	t.Helper()
	buf := make([]byte, 4)
	if _, err := f.ReadAt(buf, int64(lba)*SectorSize+20); err != nil {
		t.Fatal(err)
	}
	return binary.LittleEndian.Uint32(buf)
}

// TestFitRejectsNonzeroReservedField checks that Fit returns a gpt error, and
// leaves the disk unchanged, when a header with a valid checksum has a nonzero
// reserved field: either header of a disk that already has the requested size,
// or the primary header of a grown disk, whose value Write would otherwise copy
// into both headers.
func TestFitRejectsNonzeroReservedField(t *testing.T) {
	t.Parallel()
	const sectors = 1 << 14
	for _, c := range []struct {
		name      string
		headerLBA uint64
		grow      uint64
	}{
		{"primary header at the current size", 1, 0},
		{"backup header at the current size", sectors - 1, 0},
		{"primary header of a grown disk", 1, sectors},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := newDisk(t, sectors)
			rewriteHeaderAt(t, path, c.headerLBA, func(h *header) { h.Reserved = 1 })
			f, err := os.OpenFile(path, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := f.Truncate(int64(sectors+c.grow) * SectorSize); err != nil {
				t.Fatal(err)
			}
			before := diskDigest(t, f)
			if err := Fit(path); err == nil || !strings.HasPrefix(err.Error(), "gpt:") || !strings.Contains(err.Error(), "reserved field") {
				t.Fatalf("Fit = %v, want a gpt error about the reserved field", err)
			}
			if diskDigest(t, f) != before {
				t.Fatal("Fit changed the disk")
			}
		})
	}
}

// TestFitLeavesReservedFieldZero checks that growing a valid disk leaves the
// reserved field of both headers zero.
func TestFitLeavesReservedFieldZero(t *testing.T) {
	t.Parallel()
	const sectors = 1 << 14
	path := newDisk(t, sectors)
	if err := os.Truncate(path, 2*sectors*SectorSize); err != nil {
		t.Fatal(err)
	}
	if err := Fit(path); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, lba := range []uint64{1, 2*sectors - 1} {
		if got := reservedOf(t, f, lba); got != 0 {
			t.Errorf("reserved field of the header at sector %d is %#x", lba, got)
		}
	}
}

// TestFitKeepsOldBackupHeaderWithNonzeroReservedField checks that an old backup
// header with a nonzero reserved field does not confirm its sector: Fit grows
// the table and leaves the bytes of that sector unchanged.
func TestFitKeepsOldBackupHeaderWithNonzeroReservedField(t *testing.T) {
	t.Parallel()
	const sectors = 1 << 14
	const oldBackup = sectors - 1
	path := newDisk(t, sectors)
	rewriteHeaderAt(t, path, oldBackup, func(h *header) { h.Reserved = 1 })
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	want := make([]byte, SectorSize)
	if _, err := f.ReadAt(want, oldBackup*SectorSize); err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(2 * sectors * SectorSize); err != nil {
		t.Fatal(err)
	}
	if err := Fit(path); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, SectorSize)
	if _, err := f.ReadAt(got, oldBackup*SectorSize); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("Fit changed the sector of an unconfirmed old backup header")
	}
}
