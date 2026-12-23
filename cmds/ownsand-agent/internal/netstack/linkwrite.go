// SPDX-License-Identifier: FSL-1.1-ALv2

package netstack

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// guestLinkWriteTimeout bounds the send of one complete Ethernet frame to
// the guest link, including every retry after a full socket buffer. The switch
// of gvisor-tap-vsock writes to the link synchronously and under one write
// lock, and the stack sends the packets of every flow through that call, so
// a link that accepts no data would hold the relay of each flow that writes
// to the guest, and with it the admission slot of the flow, for as long as
// the stall lasts. The bound is far shorter than the 90-second UDP idle
// time and far longer than a healthy send, which completes at once.
const guestLinkWriteTimeout = 10 * time.Second

// guestLinkRetryPause is the wait between two sends of one frame after the
// kernel reported a full socket buffer, so the retries do not spin on the CPU.
const guestLinkRetryPause = time.Millisecond

// linkWriter bounds the frame writes to the guest link of one attachment.
// Network.Serve passes it to the switch instead of the connection.
//
// The switch calls Write once per frame, and again with the same frame after
// ENOBUFS, until it returns another result. fullBufferError makes the full
// buffer of the Windows link match ENOBUFS. linkWriter starts the time
// limit with the first call of a frame and keeps it across the retries. A
// write that exceeds the limit ends by the framing of the link:
//
//   - FramingDatagram: a datagram is sent whole or not at all, so the frame
//     is dropped, as a full network queue drops it, and Write reports
//     success. The attachment stays open, because the switch closes a
//     connection whose write failed and nothing attaches a datagram
//     connection again.
//   - FramingLengthPrefixed: the timeout can leave a part of the frame on
//     the stream, so the next frame would be read as part of it. Write
//     closes the connection and returns the timeout error. The switch then
//     disconnects, Serve returns, and the runtime attaches a new tunnel
//     connection, whose frame boundaries start clean.
//
// On Windows the write ends when the native I/O completes or is canceled;
// the deadline cancels the pending operation, and the byte count that the
// connection reports after the cancellation is only used for the log. The
// connection closes in every case in which a part of a frame may have gone
// out.
type linkWriter struct {
	net.Conn
	framing Framing
	timeout time.Duration
	logger  *slog.Logger

	// mu guards the state of the frame in flight. The switch serializes the
	// writes of all its connections, so mu is uncontended.
	mu sync.Mutex
	// retrying is set while the switch repeats the frame that started at
	// frameStart after ENOBUFS.
	retrying   bool
	frameStart time.Time

	// dropped counts datagram frames dropped since the previous log record,
	// and lastLog is the Unix nano time of that record.
	dropped atomic.Int64
	lastLog atomic.Int64

	noDeadline sync.Once
}

func newLinkWriter(conn net.Conn, framing Framing, timeout time.Duration, logger *slog.Logger) *linkWriter {
	return &linkWriter{Conn: conn, framing: framing, timeout: timeout, logger: logger}
}

// frameDeadline returns the deadline of the frame that this call writes.
func (w *linkWriter) frameDeadline() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.retrying {
		w.frameStart = time.Now()
	}
	return w.frameStart.Add(w.timeout)
}

func (w *linkWriter) setRetrying(retrying bool) {
	w.mu.Lock()
	w.retrying = retrying
	w.mu.Unlock()
}

// Write sends one frame within the time limit. See linkWriter.
func (w *linkWriter) Write(p []byte) (int, error) {
	deadline := w.frameDeadline()
	if err := w.Conn.SetWriteDeadline(deadline); err != nil {
		// Both attachments support deadlines. Without them the send cannot
		// be bounded, so keep the previous behavior and say so once.
		w.noDeadline.Do(func() {
			w.logger.Warn("guest link has no write deadline; sends are not bounded", "error", err)
		})
		w.setRetrying(false)
		return w.Conn.Write(p)
	}
	if !time.Now().Before(deadline) {
		w.setRetrying(false)
		return w.timedOut(0, len(p), os.ErrDeadlineExceeded)
	}
	n, err := w.Conn.Write(p)
	err = fullBufferError(n, err)
	switch {
	case err == nil:
		w.setRetrying(false)
		return n, nil
	case errors.Is(err, syscall.ENOBUFS):
		// The switch sends the same frame again. The deadline stays.
		w.setRetrying(true)
		time.Sleep(min(guestLinkRetryPause, max(time.Until(deadline), 0)))
		return n, err
	}
	w.setRetrying(false)
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return w.timedOut(n, len(p), err)
	}
	return n, err
}

// timedOut ends a frame write that exceeded the time limit, as described at
// linkWriter. n bytes of the size bytes of the frame were written.
func (w *linkWriter) timedOut(n, size int, err error) (int, error) {
	if w.framing == FramingDatagram {
		w.logDropped()
		return size, nil
	}
	w.logger.Warn("guest link send timed out; closing the tunnel connection for a new attachment",
		"timeout", w.timeout.String(), "written", n, "frame", size)
	_ = w.Conn.Close()
	return n, fmt.Errorf("netstack: guest link send exceeded %s: %w", w.timeout, err)
}

// logDropped counts a dropped datagram frame and logs the count at most once
// every flowRejectLogInterval, so a stalled link cannot flood the log.
func (w *linkWriter) logDropped() {
	count := w.dropped.Add(1)
	now := time.Now().UnixNano()
	last := w.lastLog.Load()
	if last != 0 && time.Duration(now-last) < flowRejectLogInterval {
		return
	}
	if !w.lastLog.CompareAndSwap(last, now) {
		return
	}
	w.dropped.Add(-count)
	w.logger.Warn("guest link send timed out; dropped frames",
		"timeout", w.timeout.String(), "dropped", count)
}
