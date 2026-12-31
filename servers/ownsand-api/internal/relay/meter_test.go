// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"context"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// waitWrote waits until the fake writer wrote the frame want, skipping the
// frames that it wrote before (such as the stream open frame). It fails the
// test when the writer does not write want within the timeout.
func waitWrote(t *testing.T, wrote <-chan *ownsandv1.DataFrame, want *ownsandv1.DataFrame, within time.Duration) {
	t.Helper()
	timeout := time.After(within)
	for {
		select {
		case f := <-wrote:
			if f == want {
				return
			}
		case <-timeout:
			t.Fatal("the writer did not write the expected frame")
		}
	}
}

// reportSink records the wire writes that a SendMetered report callback
// receives. Its callback only appends under a mutex, so it never blocks the
// writer goroutine however often the connection invokes it.
type reportSink struct {
	mu     sync.Mutex
	writes []WireWrite
}

func (r *reportSink) report(writes []WireWrite) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.writes = append(r.writes, writes...)
}

func (r *reportSink) snapshot() []WireWrite {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]WireWrite(nil), r.writes...)
}

// waitReports waits until the sink holds at least n writes and returns them.
func (r *reportSink) waitReports(t *testing.T, n int, within time.Duration) []WireWrite {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		if got := r.snapshot(); len(got) >= n {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("the metered frame was not reported (want %d reports)", n)
		}
		time.Sleep(time.Millisecond)
	}
}

// connectEnvelopeBytes is the Connect and gRPC message envelope that precedes
// each message: one flag byte and a 4-byte big-endian length. The test keeps
// its own copy so that a wrong envelopePrefix in production code fails the
// fallback case instead of being mirrored by the expectation.
const connectEnvelopeBytes = 1 + 4

// TestSendMeteredReportsWireBytes checks that a metered frame reports the
// bytes that its send wrote on the connection, exactly once, and only that
// frame.
func TestSendMeteredReportsWireBytes(t *testing.T) {
	t.Parallel()
	for _, withMeter := range []bool{true, false} {
		// The fake recv never delivers a frame. On the system clock, the idle
		// check would close the connection IdleTimeout after Run started, and
		// on a busy machine that can happen before the writer sends the
		// metered frame: the frame is then never written or reported. The
		// stepClock stands still, so the idle check and keepalives never fire.
		c, _ := newIdleTestConn(t)
		var onWritten func([]WireWrite)
		if withMeter {
			c.SetWireWriteMeter(func(send func() error, observe func([]WireWrite)) error {
				onWritten = observe
				defer func() { onWritten = nil }()
				return send()
			})
		}
		// The fake writer writes a 7-byte header and the frame encoding, and
		// publishes each frame it wrote so the test can wait for it.
		wrote := make(chan *ownsandv1.DataFrame, 16)
		send := func(f *ownsandv1.DataFrame) error {
			if onWritten != nil {
				onWritten([]WireWrite{{Bytes: 7 + int64(proto.Size(f)), At: time.Now()}})
			}
			wrote <- f
			return nil
		}
		done := runConn(c, blockingRecv(c), send)
		s := openStream(t, c)
		f := acceptedFrame(s)
		var sink reportSink
		if err := s.SendMetered(context.Background(), f, sink.report); err != nil {
			t.Fatal(err)
		}
		// A report only counts when the writer wrote the metered frame: a
		// report with the right byte count but no write of f must fail.
		waitWrote(t, wrote, f, time.Second)
		want := 7 + int64(proto.Size(f))
		if !withMeter {
			want = int64(proto.Size(&ownsandv1.ConnectResponse{Frame: f})) + connectEnvelopeBytes
		}
		reports := sink.waitReports(t, 1, time.Second)
		if len(reports) != 1 {
			t.Fatalf("transport meter %v: report has %d samples, want exactly 1", withMeter, len(reports))
		}
		if reports[0].Bytes != want {
			t.Fatalf("transport meter %v: metered %d bytes, want %d", withMeter, reports[0].Bytes, want)
		}
		// An unmetered frame reports nothing. Wait until the writer wrote it
		// before closing: Close cancels the connection context, and a frame
		// that is still queued could be discarded, which would pass the check
		// below without the frame ever being written.
		unmetered := acceptedFrame(s)
		if err := s.Send(context.Background(), unmetered); err != nil {
			t.Fatal(err)
		}
		waitWrote(t, wrote, unmetered, time.Second)
		c.Close(ErrConnClosed)
		waitRun(t, done, time.Second)
		if got := sink.snapshot(); len(got) != 1 {
			t.Fatalf("transport meter %v: %d reports for the metered frame and the unmetered frame, want exactly 1", withMeter, len(got))
		}
	}
}

// TestSendMeteredReportCallbackNeverBlocksWriter checks that the connection
// still shuts down when the report callback is invoked more often than a
// small buffered sink could hold. A callback that blocks on a full channel
// would strand the writer inside the observer, and a context cancellation
// cannot release a channel send.
func TestSendMeteredReportCallbackNeverBlocksWriter(t *testing.T) {
	t.Parallel()
	const reportsPerFrame = 5
	c, _ := newIdleTestConn(t)
	var onWritten func([]WireWrite)
	c.SetWireWriteMeter(func(send func() error, observe func([]WireWrite)) error {
		onWritten = observe
		defer func() { onWritten = nil }()
		return send()
	})
	wrote := make(chan *ownsandv1.DataFrame, 16)
	send := func(f *ownsandv1.DataFrame) error {
		if onWritten != nil {
			for range reportsPerFrame {
				onWritten([]WireWrite{{Bytes: 7 + int64(proto.Size(f)), At: time.Now()}})
			}
		}
		wrote <- f
		return nil
	}
	done := runConn(c, blockingRecv(c), send)
	s := openStream(t, c)
	f := acceptedFrame(s)
	var sink reportSink
	if err := s.SendMetered(context.Background(), f, sink.report); err != nil {
		t.Fatal(err)
	}
	sink.waitReports(t, reportsPerFrame, time.Second)
	waitWrote(t, wrote, f, time.Second)
	c.Close(ErrConnClosed)
	waitRun(t, done, time.Second)
	if got := sink.snapshot(); len(got) != reportsPerFrame {
		t.Fatalf("recorded %d reports, want %d", len(got), reportsPerFrame)
	}
}
