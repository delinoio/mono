// SPDX-License-Identifier: FSL-1.1-ALv2

// Package gpt edits the GUID partition table of a raw disk image file. The
// macOS runtime and image build use it on guest disks without attaching
// them to the host: the image build removes the APFS recovery container
// behind the system container, and a sandbox create moves the backup table
// to the end of a grown disk, so the guest can grow its system container to
// the end of the disk. Editing the file needs no disk tool, and System
// Integrity Protection, which blocks erasing an APFS recovery store through
// diskutil, does not apply to a file.
//
// See https://uefi.org/specs/UEFI/2.10/05_GUID_Partition_Table_Format.html.
package gpt

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"os"
	"strings"
)

// SectorSize is the logical block size of the disk images.
const SectorSize = 512

// AppleAPFSRecovery is the partition type of an APFS recovery container.
const AppleAPFSRecovery = "52637672-7900-11AA-AA11-00306543ECAC"

const (
	signature  = "EFI PART"
	headerSize = 92
)

// maxEntryArrayBytes is the largest entry array (NumEntries x EntrySize
// bytes) that Read accepts, whatever the disk size is. It is a support limit
// of this package, not of the GPT format: the format sets no upper bound, and
// the limit equals the maximum of 4096 entries of the usual 128 bytes. The
// header fields that size the array come from the disk image, which a guest
// or an imported snapshot wrote, and a header checksum only proves that the
// header is self-consistent. Read checks the limit before it allocates the
// array, because a failed allocation of that size is a fatal Go runtime error
// that no code can recover from, and it ends the whole agent process.
const maxEntryArrayBytes = 512 << 10

// header is the GPT header (all fields little-endian).
type header struct {
	Signature      [8]byte
	Revision       uint32
	HeaderSize     uint32
	HeaderCRC      uint32
	Reserved       uint32
	CurrentLBA     uint64
	BackupLBA      uint64
	FirstUsableLBA uint64
	LastUsableLBA  uint64
	DiskGUID       [16]byte
	EntriesLBA     uint64
	NumEntries     uint32
	EntrySize      uint32
	EntriesCRC     uint32
}

// Partition is one used entry of the table.
type Partition struct {
	// Index is the position in the entry array (partition N is index N-1).
	Index    int
	TypeGUID string
	FirstLBA uint64
	LastLBA  uint64
}

// Table is a parsed partition table of a disk image.
type Table struct {
	hdr     header
	entries []byte
	sectors uint64
}

// guidString formats a GPT GUID (mixed-endian) as an uppercase string.
func guidString(b []byte) string {
	return strings.ToUpper(fmt.Sprintf("%08x-%04x-%04x-%x-%x",
		binary.LittleEndian.Uint32(b[0:4]), binary.LittleEndian.Uint16(b[4:6]),
		binary.LittleEndian.Uint16(b[6:8]), b[8:10], b[10:16]))
}

// parseHeader decodes and checks the GPT header in the sector buf: the
// signature, the header size, the header checksum and the reserved field, which
// the format requires to be zero.
func parseHeader(buf []byte) (header, error) {
	var h header
	if err := binary.Read(bytes.NewReader(buf[:headerSize]), binary.LittleEndian, &h); err != nil {
		return header{}, err
	}
	if string(h.Signature[:]) != signature || h.HeaderSize < headerSize || h.HeaderSize > SectorSize {
		return header{}, errors.New("gpt: the disk has no GUID partition table")
	}
	check := append([]byte(nil), buf[:h.HeaderSize]...)
	binary.LittleEndian.PutUint32(check[16:20], 0)
	if crc32.ChecksumIEEE(check) != h.HeaderCRC {
		return header{}, errors.New("gpt: the header checksum does not match")
	}
	if h.Reserved != 0 {
		return header{}, fmt.Errorf("gpt: the reserved field of the header is %#x, not zero", h.Reserved)
	}
	return h, nil
}

// entryArrayRange returns the byte length and the byte offset of the entry
// array that h declares on a disk of size bytes. It fails, without any disk
// access or allocation, when the array is larger than maxEntryArrayBytes,
// when its offset or its end cannot be represented, or when it does not lie
// inside the disk. All comparisons subtract on values that are already known
// to be in range, so no step can overflow.
func entryArrayRange(h header, size int64) (length int, offset int64, err error) {
	// Both factors are 32-bit values, so the product fits a uint64.
	total := uint64(h.NumEntries) * uint64(h.EntrySize)
	if total > maxEntryArrayBytes {
		return 0, 0, fmt.Errorf("gpt: unsupported entry array (%d entries of %d bytes: %d bytes exceed the limit of %d bytes)",
			h.NumEntries, h.EntrySize, total, maxEntryArrayBytes)
	}
	if size < 0 || h.EntriesLBA > uint64(math.MaxInt64)/SectorSize {
		return 0, 0, fmt.Errorf("gpt: the entry array starts at sector %d, which is not a valid disk offset", h.EntriesLBA)
	}
	start := h.EntriesLBA * SectorSize
	if start > uint64(size) || total > uint64(size)-start {
		return 0, 0, fmt.Errorf("gpt: the entry array (%d entries of %d bytes at sector %d) lies outside the disk of %d bytes",
			h.NumEntries, h.EntrySize, h.EntriesLBA, size)
	}
	return int(total), int64(start), nil
}

// Read parses the primary partition table of the disk image f.
func Read(f io.ReaderAt, size int64) (*Table, error) {
	if size%SectorSize != 0 || size < 34*SectorSize*2 {
		return nil, fmt.Errorf("gpt: disk size %d is not a valid GPT disk", size)
	}
	buf := make([]byte, SectorSize)
	if _, err := f.ReadAt(buf, SectorSize); err != nil {
		return nil, fmt.Errorf("gpt: read the header: %w", err)
	}
	h, err := parseHeader(buf)
	if err != nil {
		return nil, err
	}
	if h.EntrySize < 128 || h.EntrySize%8 != 0 || h.NumEntries == 0 || h.NumEntries > 4096 {
		return nil, fmt.Errorf("gpt: unsupported entry array (%d entries of %d bytes)", h.NumEntries, h.EntrySize)
	}
	length, offset, err := entryArrayRange(h, size)
	if err != nil {
		return nil, err
	}
	t := &Table{hdr: h, sectors: uint64(size / SectorSize)}
	if _, err := t.backupEntriesLBA(); err != nil {
		return nil, err
	}
	entries := make([]byte, length)
	if _, err := f.ReadAt(entries, offset); err != nil {
		return nil, fmt.Errorf("gpt: read the entries: %w", err)
	}
	if crc32.ChecksumIEEE(entries) != h.EntriesCRC {
		return nil, errors.New("gpt: the entry array checksum does not match")
	}
	t.entries = entries
	return t, nil
}

// Partitions returns the used entries.
func (t *Table) Partitions() []Partition {
	var parts []Partition
	for i := 0; i < int(t.hdr.NumEntries); i++ {
		e := t.entries[i*int(t.hdr.EntrySize):]
		if bytes.Equal(e[:16], make([]byte, 16)) {
			continue
		}
		parts = append(parts, Partition{Index: i, TypeGUID: guidString(e[:16]),
			FirstLBA: binary.LittleEndian.Uint64(e[32:40]), LastLBA: binary.LittleEndian.Uint64(e[40:48])})
	}
	return parts
}

// Remove clears the entry of a partition. The data of the partition stays
// on the disk as unallocated space.
func (t *Table) Remove(index int) {
	e := t.entries[index*int(t.hdr.EntrySize) : (index+1)*int(t.hdr.EntrySize)]
	clear(e)
}

// entrySectors is the number of sectors of the entry array.
func (t *Table) entrySectors() uint64 {
	n := uint64(t.hdr.NumEntries) * uint64(t.hdr.EntrySize)
	return (n + SectorSize - 1) / SectorSize
}

// backupEntriesLBA checks that the layout Write produces fits the disk and
// leaves a usable sector between the entry arrays.
func (t *Table) backupEntriesLBA() (uint64, error) {
	entrySectors := t.entrySectors()
	if t.sectors <= entrySectors+1 || t.sectors > math.MaxInt64/SectorSize {
		return 0, fmt.Errorf("gpt: disk of %d sectors cannot hold the backup table", t.sectors)
	}
	backupEntries := t.sectors - 1 - entrySectors
	primaryEntries := t.hdr.EntriesLBA
	if primaryEntries < 2 {
		return 0, fmt.Errorf("gpt: the primary entry array starts at sector %d before the end of the primary header", primaryEntries)
	}
	if primaryEntries >= backupEntries || entrySectors > backupEntries-primaryEntries {
		return 0, fmt.Errorf("gpt: the primary entry array at sector %d overlaps the backup layout starting at sector %d",
			primaryEntries, backupEntries)
	}
	if firstUsable := t.hdr.FirstUsableLBA; firstUsable < primaryEntries+entrySectors || firstUsable >= backupEntries {
		return 0, fmt.Errorf("gpt: the first usable sector %d is outside the range between the entry arrays", firstUsable)
	}
	return backupEntries, nil
}

// validatePartitionRanges checks that every used entry describes a range
// that lies inside the usable sectors, from the first usable sector of the
// header to lastUsable, and that it does not end before it starts. Both
// bounds are inclusive. It returns a gpt: error that names the partition
// number and the bounds, and it reads no disk.
func (t *Table) validatePartitionRanges(lastUsable uint64) error {
	firstUsable := t.hdr.FirstUsableLBA
	for _, p := range t.Partitions() {
		if p.FirstLBA > p.LastLBA {
			return fmt.Errorf("gpt: partition %d ends at sector %d before it starts at sector %d",
				p.Index+1, p.LastLBA, p.FirstLBA)
		}
		if p.FirstLBA < firstUsable || p.FirstLBA > lastUsable {
			return fmt.Errorf("gpt: partition %d starts at sector %d outside the usable sectors %d to %d",
				p.Index+1, p.FirstLBA, firstUsable, lastUsable)
		}
		if p.LastLBA > lastUsable {
			return fmt.Errorf("gpt: partition %d ends at sector %d after the last usable sector %d",
				p.Index+1, p.LastLBA, lastUsable)
		}
	}
	return nil
}

// Write writes the primary and the backup tables for a disk of the table's
// size: the backup header goes to the last sector and the backup entries
// right before it, and the last usable sector precedes them. It also updates
// the protective MBR to the disk size.
func (t *Table) Write(f io.WriterAt) error {
	backupEntries, err := t.backupEntriesLBA()
	if err != nil {
		return err
	}
	last := t.sectors - 1
	lastUsable := backupEntries - 1
	// Reject an out-of-range partition before the first write: the layout
	// below places the GPT structures in the sectors that such an entry
	// would claim as partition contents.
	if err := t.validatePartitionRanges(lastUsable); err != nil {
		return err
	}
	t.hdr.EntriesCRC = crc32.ChecksumIEEE(t.entries)
	t.hdr.LastUsableLBA = lastUsable

	primary := t.hdr
	primary.CurrentLBA, primary.BackupLBA = 1, last
	backup := t.hdr
	backup.CurrentLBA, backup.BackupLBA, backup.EntriesLBA = last, 1, backupEntries

	if _, err := f.WriteAt(t.entries, int64(primary.EntriesLBA)*SectorSize); err != nil {
		return err
	}
	if _, err := f.WriteAt(t.entries, int64(backupEntries)*SectorSize); err != nil {
		return err
	}
	for _, h := range []header{primary, backup} {
		b, err := encodeHeader(h)
		if err != nil {
			return err
		}
		if _, err := f.WriteAt(b, int64(h.CurrentLBA)*SectorSize); err != nil {
			return err
		}
	}
	return writeProtectiveMBR(f, t.sectors)
}

func encodeHeader(h header) ([]byte, error) {
	var buf bytes.Buffer
	h.HeaderCRC = 0
	if err := binary.Write(&buf, binary.LittleEndian, h); err != nil {
		return nil, err
	}
	b := make([]byte, SectorSize)
	copy(b, buf.Bytes())
	binary.LittleEndian.PutUint32(b[16:20], crc32.ChecksumIEEE(b[:h.HeaderSize]))
	return b, nil
}

// writeProtectiveMBR sets the size of the protective partition (type 0xEE)
// of the MBR to the disk size, capped at the 32-bit maximum.
func writeProtectiveMBR(f io.WriterAt, sectors uint64) error {
	r, ok := f.(io.ReaderAt)
	if !ok {
		return nil
	}
	mbr := make([]byte, SectorSize)
	if _, err := r.ReadAt(mbr, 0); err != nil {
		return err
	}
	if mbr[510] != 0x55 || mbr[511] != 0xAA {
		return nil
	}
	for i := 0; i < 4; i++ {
		entry := mbr[446+16*i:]
		if entry[4] != 0xEE {
			continue
		}
		size := min(sectors-1, 0xFFFFFFFF)
		binary.LittleEndian.PutUint32(entry[12:16], uint32(size))
		_, err := f.WriteAt(mbr, 0)
		return err
	}
	return nil
}

// verify reads the primary and the backup table back from the disk and
// checks that each header is valid, that each entry array matches the
// checksum of its header and that both arrays hold exactly the entries of t,
// so a write that damaged an entry array fails instead of leaving a table
// that a tool or the guest rejects. It also checks that the two headers
// describe one disk: both carry the disk GUID of t, each header names the
// sector of the other header (the primary header names the last sector and
// the backup header names sector 1), both declare the entry count and the
// entry size of t, and each header points at
// its own entry array (the primary array where t has it and the backup array
// at the location that Write uses), so a backup header that points at the
// primary array does not pass as an independent copy. Both headers also
// declare the first usable sector of t and end the usable range right before
// the backup entry array, so a range that disagrees with the other header or
// overlaps the backup array does not pass.
func (t *Table) verify(r io.ReaderAt) error {
	last := t.sectors - 1
	backupEntries, err := t.backupEntriesLBA()
	if err != nil {
		return err
	}
	for _, c := range []struct {
		name       string
		headerLBA  uint64
		otherLBA   uint64
		entriesLBA uint64
	}{{"primary", 1, last, t.hdr.EntriesLBA}, {"backup", last, 1, backupEntries}} {
		buf := make([]byte, SectorSize)
		if _, err := r.ReadAt(buf, int64(c.headerLBA)*SectorSize); err != nil {
			return fmt.Errorf("gpt: verify the %s header: %w", c.name, err)
		}
		h, err := parseHeader(buf)
		if err != nil {
			return fmt.Errorf("gpt: verify the %s header: %w", c.name, err)
		}
		if h.CurrentLBA != c.headerLBA {
			return fmt.Errorf("gpt: the %s header is at sector %d but claims sector %d", c.name, c.headerLBA, h.CurrentLBA)
		}
		if h.BackupLBA != c.otherLBA {
			return fmt.Errorf("gpt: the %s header names sector %d as the location of the other header, not sector %d",
				c.name, h.BackupLBA, c.otherLBA)
		}
		if h.DiskGUID != t.hdr.DiskGUID {
			return fmt.Errorf("gpt: the %s header has disk GUID %s but the partition table has %s",
				c.name, guidString(h.DiskGUID[:]), guidString(t.hdr.DiskGUID[:]))
		}
		if h.EntriesLBA != c.entriesLBA {
			return fmt.Errorf("gpt: the %s header places its entry array at sector %d, not at sector %d",
				c.name, h.EntriesLBA, c.entriesLBA)
		}
		// The usable range must be the one of t and must end right before
		// the backup entry array. A header whose range ends later overlaps
		// the backup array, and one that disagrees with the other header
		// describes another disk layout.
		if h.FirstUsableLBA != t.hdr.FirstUsableLBA {
			return fmt.Errorf("gpt: the %s header declares sector %d as the first usable sector but the partition table has sector %d",
				c.name, h.FirstUsableLBA, t.hdr.FirstUsableLBA)
		}
		if h.LastUsableLBA != backupEntries-1 {
			return fmt.Errorf("gpt: the %s header declares sector %d as the last usable sector, not sector %d before the backup entry array",
				c.name, h.LastUsableLBA, backupEntries-1)
		}
		// Compare the two fields one by one: a header can declare another
		// entry layout with the same product, which would read as the right
		// number of bytes but split them into other entries.
		if h.NumEntries != t.hdr.NumEntries {
			return fmt.Errorf("gpt: the %s header declares %d entries but the partition table has %d",
				c.name, h.NumEntries, t.hdr.NumEntries)
		}
		if h.EntrySize != t.hdr.EntrySize {
			return fmt.Errorf("gpt: the %s header declares an entry size of %d bytes but the partition table has %d bytes",
				c.name, h.EntrySize, t.hdr.EntrySize)
		}
		entries := make([]byte, len(t.entries))
		if _, err := r.ReadAt(entries, int64(h.EntriesLBA)*SectorSize); err != nil {
			return fmt.Errorf("gpt: verify the %s entries: %w", c.name, err)
		}
		if crc32.ChecksumIEEE(entries) != h.EntriesCRC {
			return fmt.Errorf("gpt: the %s entry array on the disk does not match the checksum of its header", c.name)
		}
		if !bytes.Equal(entries, t.entries) {
			return fmt.Errorf("gpt: the %s entry array on the disk differs from the partition table", c.name)
		}
	}
	return nil
}

// overlapsLayout reports whether sector lba holds a structure of the layout
// that Write produces: the protective MBR, the primary header and entries,
// the backup entries and header, or a sector of a used partition.
func (t *Table) overlapsLayout(lba uint64) bool {
	last := t.sectors - 1
	primaryEntries := t.hdr.EntriesLBA
	if lba <= 1 || lba >= last-t.entrySectors() ||
		(lba >= primaryEntries && lba < primaryEntries+t.entrySectors()) {
		return true
	}
	for _, p := range t.Partitions() {
		if lba >= p.FirstLBA && lba <= p.LastLBA {
			return true
		}
	}
	return false
}

// confirmBackupHeader reports whether sector lba of r holds the backup header
// of t before a resize: a valid header at that sector that names itself as
// current, names sector 1 as the other header and carries the disk GUID of
// t. A sector outside the disk or in the protective MBR or primary header
// area, a read failure or any mismatch returns false.
func (t *Table) confirmBackupHeader(r io.ReaderAt, lba uint64) bool {
	if lba <= 1 || lba >= t.sectors {
		return false
	}
	buf := make([]byte, SectorSize)
	if _, err := r.ReadAt(buf, int64(lba)*SectorSize); err != nil {
		return false
	}
	h, err := parseHeader(buf)
	if err != nil {
		return false
	}
	return h.CurrentLBA == lba && h.BackupLBA == 1 && h.DiskGUID == t.hdr.DiskGUID
}

// RemoveTrailing removes the partitions of the type typeGUID that follow the
// last partition of another type, so that partition can grow, and returns
// how many it removed.
func RemoveTrailing(path, typeGUID string) (int, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	t, err := Read(f, st.Size())
	if err != nil {
		return 0, err
	}
	var lastOther uint64
	for _, p := range t.Partitions() {
		if p.TypeGUID != strings.ToUpper(typeGUID) && p.LastLBA > lastOther {
			lastOther = p.LastLBA
		}
	}
	removed := 0
	for _, p := range t.Partitions() {
		if p.TypeGUID == strings.ToUpper(typeGUID) && p.FirstLBA > lastOther {
			t.Remove(p.Index)
			removed++
		}
	}
	if removed == 0 {
		return 0, nil
	}
	if err := t.Write(f); err != nil {
		return 0, err
	}
	if err := t.verify(f); err != nil {
		return 0, err
	}
	return removed, f.Sync()
}

// Fit rewrites the table of the disk image at path for its current size,
// after the file grew: the backup table moves to the new end and the free
// space becomes usable.
func Fit(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	t, err := Read(f, st.Size())
	if err != nil {
		return err
	}
	last := t.sectors - 1
	lastUsable := last - t.entrySectors() - 1
	// A grown disk still describes its old end: its primary header names an
	// older sector as the backup header and ends the usable range before it,
	// and the new last sector holds no table. Any one of these facts at the
	// current end shows that the disk already has the requested size. No
	// single primary header field decides it, because a header that is wrong
	// in that field would then take the grow path and be overwritten.
	if t.hdr.BackupLBA == last || t.hdr.LastUsableLBA == lastUsable || t.confirmBackupHeader(f, last) {
		// The disk already has the requested size, so nothing is written.
		// Read checked only the primary table; verify (read-only) checks
		// that the backup header and entry array are intact too, so a
		// damaged backup table fails here and not later in the guest.
		// The same disk must also keep every used entry inside the usable
		// range, which neither Read nor verify checks.
		if err := t.validatePartitionRanges(lastUsable); err != nil {
			return err
		}
		return t.verify(f)
	}
	// The old backup location comes from the primary header, which only
	// proves that the header is self-consistent. Confirm, before Write can
	// change the disk, that the sector holds the backup header of this table;
	// otherwise the clearing below could overwrite unrelated bytes of the
	// image, so it is skipped.
	oldBackupConfirmed := t.confirmBackupHeader(f, t.hdr.BackupLBA)
	oldBackup := t.hdr.BackupLBA
	if err := t.Write(f); err != nil {
		return err
	}
	// Clear the old backup header, which now lies in the free space, so no
	// tool mistakes it for a table. When the disk grew by no more than the
	// entry array, that sector lies inside the new backup entry array, which
	// Write has just filled; clearing it would corrupt the array.
	if oldBackupConfirmed && !t.overlapsLayout(oldBackup) {
		if _, err := f.WriteAt(make([]byte, SectorSize), int64(oldBackup)*SectorSize); err != nil {
			return err
		}
	}
	if err := t.verify(f); err != nil {
		return err
	}
	return f.Sync()
}
