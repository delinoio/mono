// SPDX-License-Identifier: FSL-1.1-ALv2

// Package execlog keeps the recent output and the result of one exec and
// turns them into the ordered ExecEvent sequence of the protos contract. The
// guest helper uses it for the processes it runs, and the device agent uses
// it for the output it keeps for AttachExec. Output is sandbox content:
// nothing in this package logs it.
package execlog

// Buffer keeps the last Capacity bytes of one output stream (stdout or
// stderr) together with their absolute byte offsets in the stream. It is not
// safe for concurrent use; Log serializes access.
type Buffer struct {
	capacity int
	data     []byte // data[head:] holds the bytes [start, end)
	head     int
	start    int64
	end      int64
}

// NewBuffer returns an empty buffer that keeps at most capacity bytes.
func NewBuffer(capacity int) *Buffer {
	if capacity <= 0 {
		panic("execlog: buffer capacity must be positive")
	}
	return &Buffer{capacity: capacity}
}

// minBackingCapacity is the smallest backing array Write allocates, so small
// writes do not reallocate on every call while the buffer is still filling.
const minBackingCapacity = 64

// Write appends p to the stream and drops the oldest bytes beyond the
// capacity. The backing array never exceeds twice the capacity: Write grows it
// explicitly instead of relying on append's growth, which can over-allocate
// past that bound.
func (b *Buffer) Write(p []byte) {
	b.end += int64(len(p))
	if len(p) >= b.capacity {
		// Only the last capacity bytes can be kept; they replace everything.
		p = p[len(p)-b.capacity:]
		b.data = b.data[:0]
		b.head = 0
	}
	b.reserve(len(p))
	b.data = append(b.data, p...)
	if kept := len(b.data) - b.head; kept > b.capacity {
		drop := kept - b.capacity
		b.head += drop
		b.start += int64(drop)
	}
	b.start = max(b.start, b.end-int64(b.capacity))
}

// reserve makes room for n more bytes behind the kept bytes without letting
// the backing array exceed twice the capacity. The kept bytes plus n never
// exceed that bound: the kept bytes are at most the capacity before a write,
// and n is below the capacity (or equal to it for a replacing write, which
// leaves no kept bytes).
func (b *Buffer) reserve(n int) {
	if len(b.data)+n <= cap(b.data) {
		return
	}
	kept := b.data[b.head:]
	limit := 2 * b.capacity
	if cap(b.data) >= limit {
		// The array is already at its bound: reclaim the dropped prefix.
		// Each compaction follows at least capacity bytes of writes.
		m := copy(b.data, kept)
		b.data = b.data[:m]
		b.head = 0
		return
	}
	need := len(kept) + n
	newCap := min(max(need, 2*cap(b.data), minBackingCapacity), limit)
	grown := make([]byte, len(kept), newCap)
	copy(grown, kept)
	b.data = grown
	b.head = 0
}

// SkipTo records that the bytes before off are no longer available. When off
// is beyond End, the kept bytes are dropped and the buffer restarts empty at
// off. An offset at or before End changes nothing, so the offsets only move
// forward.
func (b *Buffer) SkipTo(off int64) {
	if off <= b.end {
		return
	}
	*b = Buffer{capacity: b.capacity, start: off, end: off}
}

// Start returns the offset of the oldest kept byte.
func (b *Buffer) Start() int64 { return b.start }

// End returns the total number of bytes written to the stream.
func (b *Buffer) End() int64 { return b.end }

// Read returns a copy of at most max kept bytes from offset off. It returns
// nil when off is at or beyond End. The caller must not ask for an offset
// before Start.
func (b *Buffer) Read(off int64, max int) []byte {
	if off < b.start {
		off = b.start
	}
	if off >= b.end || max <= 0 {
		return nil
	}
	i := b.head + int(off-b.start)
	n := min(max, len(b.data)-i)
	out := make([]byte, n)
	copy(out, b.data[i:i+n])
	return out
}
