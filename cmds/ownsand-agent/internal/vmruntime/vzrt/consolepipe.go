// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt

import (
	"io"
	"os"
	"sync/atomic"
	"time"
)

// abortJoinTimeout bounds how long abort waits for the drain goroutine after
// it closed the reader. A goroutine that is blocked in a read exits at once.
// A goroutine that is blocked in the destination Write does not, so abort must
// not wait for it without a bound.
const abortJoinTimeout = 100 * time.Millisecond

// gatedWriter is a log that evaluates a cancel gate inside its own write
// order. *vmruntime.CappedLog implements it.
type gatedWriter interface {
	// WriteUnless consumes p without writing it when canceled reports true.
	// It evaluates canceled after the write holds its place in the write order
	// and before it writes any byte.
	WriteUnless(p []byte, canceled func() bool) (int, error)
}

// writeUnless writes p to log unless canceled reports true. A log that
// implements gatedWriter evaluates canceled in its own write order, so a write
// that waits behind another write sees a detach that happens while it waits.
// For any other log, the gate is checked once before the write, which leaves a
// window between the check and the entry into the log; only a gatedWriter
// closes it.
func writeUnless(log io.Writer, p []byte, canceled func() bool) (int, error) {
	if g, ok := log.(gatedWriter); ok {
		return g.WriteUnless(p, canceled)
	}
	if canceled() {
		return len(p), nil
	}
	return log.Write(p)
}

// attemptWriter gates the writes of one console drain to the shared log. After
// detach, it consumes and discards every later write, so an abandoned drain
// cannot write into the log of a later attempt. This includes a write that
// was already called but has not entered the log yet, for example because it
// waits behind a blocked write of the log: it checks the detach again when it
// gets its turn.
type attemptWriter struct {
	log      io.Writer
	detached atomic.Bool
}

// Write forwards p to the log until detach. It always reports len(p) consumed
// bytes after detach.
func (w *attemptWriter) Write(p []byte) (int, error) {
	return writeUnless(w.log, p, w.detached.Load)
}

// detach stops all later writes to the log. It never blocks, so it is safe
// while a Write to the log is blocked. The one Write that already entered the
// log cannot be canceled; it ends when the log returns.
func (w *attemptWriter) detach() { w.detached.Store(true) }

// consoleDrain owns the output pipe of one VM attempt.
type consoleDrain struct {
	reader    *os.File
	writer    *attemptWriter
	done      chan struct{}
	abandoned atomic.Bool
}

// discardWhilePending is the log of a drain that started while the log write
// of an earlier, abandoned drain was still pending. A capped log orders its
// writers, so a write behind the pending one would block and the new attempt
// would stop draining its pipe. Until the earlier drain ends, it consumes and
// discards every write; after that, it forwards to the log. It discards rather
// than buffers, so a log that never returns costs no memory.
type discardWhilePending struct {
	log io.Writer
	// pending is closed when the abandoned drain ended. It must not be nil.
	pending <-chan struct{}
}

// Write forwards p to the log after pending is closed. Before that, it reports
// len(p) consumed bytes and writes nothing.
func (w *discardWhilePending) Write(p []byte) (int, error) {
	return w.WriteUnless(p, func() bool { return false })
}

// WriteUnless is Write with a cancel gate that is passed on to the log, so a
// drain that wraps this writer keeps the gate inside the write order of the
// log. It makes discardWhilePending a gatedWriter.
func (w *discardWhilePending) WriteUnless(p []byte, canceled func() bool) (int, error) {
	select {
	case <-w.pending:
		return writeUnless(w.log, p, canceled)
	default:
		return len(p), nil
	}
}

// startConsoleDrain copies guest output to the capped log. The log consumes
// bytes above the cap so the guest can continue writing to the pipe.
func startConsoleDrain(reader *os.File, log io.Writer) *consoleDrain {
	drain := &consoleDrain{
		reader: reader,
		writer: &attemptWriter{log: log},
		done:   make(chan struct{}),
	}
	go func() {
		defer close(drain.done)
		defer reader.Close()
		_, _ = io.Copy(drain.writer, reader)
	}()
	return drain
}

// finish waits for EOF after VM termination. If the framework keeps the write
// end open, or the log does not accept a write, finish aborts the drain after
// timeout. The return takes at most timeout plus abortJoinTimeout.
func (d *consoleDrain) finish(timeout time.Duration) (timedOut bool) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-d.done:
		return false
	case <-timer.C:
		d.abort()
		return true
	}
}

// abort detaches the drain from the log, closes the reader to interrupt a
// pending read, and waits up to abortJoinTimeout for the goroutine. When the
// goroutine is still blocked in the destination Write, abort abandons it: it
// exits after that Write returns and writes nothing more to the log.
func (d *consoleDrain) abort() {
	d.writer.detach()
	_ = d.reader.Close()
	timer := time.NewTimer(abortJoinTimeout)
	defer timer.Stop()
	select {
	case <-d.done:
	case <-timer.C:
		d.abandoned.Store(true)
	}
}

// wasAbandoned reports whether abort returned before the drain goroutine
// exited.
func (d *consoleDrain) wasAbandoned() bool { return d.abandoned.Load() }
