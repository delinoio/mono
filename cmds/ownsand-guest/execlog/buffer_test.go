// SPDX-License-Identifier: FSL-1.1-ALv2

package execlog

import (
	"bytes"
	"testing"
)

// checkBuffer asserts the backing-capacity bound and compares the buffer with
// a reference of everything written so far.
func checkBuffer(t *testing.T, b *Buffer, all []byte, base int64, capacity int) {
	t.Helper()
	if got := cap(b.data); got > 2*capacity {
		t.Fatalf("backing capacity %d exceeds twice the capacity %d", got, 2*capacity)
	}
	wantEnd := base + int64(len(all))
	if b.End() != wantEnd {
		t.Fatalf("end %d, want %d", b.End(), wantEnd)
	}
	kept := min(len(all), capacity)
	if b.Start() != wantEnd-int64(kept) {
		t.Fatalf("start %d, want %d", b.Start(), wantEnd-int64(kept))
	}
	if got, want := b.Read(b.Start(), len(all)+1), all[len(all)-kept:]; !bytes.Equal(got, want) {
		t.Fatalf("kept bytes differ: got %d bytes, want %d bytes", len(got), len(want))
	}
}

// TestBufferBackingCapacityAtProductionSize writes 32 MiB in 64 KiB chunks
// through a buffer of the production size. An append-based Write grew the
// backing array to 20144128 bytes, above the 16 MiB bound.
func TestBufferBackingCapacityAtProductionSize(t *testing.T) {
	t.Parallel()
	const chunk = 64 << 10
	b := NewBuffer(KeptOutputBytes)
	var all []byte
	for i := range 512 {
		p := bytes.Repeat([]byte{byte(i)}, chunk)
		b.Write(p)
		all = append(all, p...)
		if got := cap(b.data); got > 2*KeptOutputBytes {
			t.Fatalf("write %d: backing capacity %d exceeds %d", i, got, 2*KeptOutputBytes)
		}
	}
	checkBuffer(t, b, all, 0, KeptOutputBytes)
	if b.Start() != 24<<20 || b.End() != 32<<20 {
		t.Fatalf("start %d end %d", b.Start(), b.End())
	}
}

// TestBufferBackingCapacityUnevenChunks mixes chunk sizes below, at and above
// the capacity and checks the bound and the kept bytes after every write.
func TestBufferBackingCapacityUnevenChunks(t *testing.T) {
	t.Parallel()
	const capacity = 8
	sizes := []int{1, 3, 7, 2, 5, 7, 7, 1, 8, 9, 3, 15, 4, 6, 7, 7, 7, 2, 20, 1}
	b := NewBuffer(capacity)
	var all []byte
	next := byte(0)
	for _, n := range sizes {
		p := make([]byte, n)
		for i := range p {
			p[i] = next
			next++
		}
		b.Write(p)
		all = append(all, p...)
		checkBuffer(t, b, all, 0, capacity)
	}
}

// TestBufferSkipToThenWrite checks that a skip beyond the end restarts the
// buffer at the new offset and later writes keep the bound and the offsets.
func TestBufferSkipToThenWrite(t *testing.T) {
	t.Parallel()
	const capacity = 8
	b := NewBuffer(capacity)
	b.Write([]byte("abcdefg"))
	b.SkipTo(100)
	if b.Start() != 100 || b.End() != 100 || b.Read(100, 1) != nil {
		t.Fatalf("after skip: start %d end %d", b.Start(), b.End())
	}
	var all []byte
	for _, p := range []string{"xy", "zzzzz", "0123456789", "q", "rstuvwx"} {
		b.Write([]byte(p))
		all = append(all, p...)
		checkBuffer(t, b, all, 100, capacity)
	}
	b.SkipTo(50)
	checkBuffer(t, b, all, 100, capacity)
}
