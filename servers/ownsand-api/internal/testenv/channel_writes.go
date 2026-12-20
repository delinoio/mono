// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// channelWrites observes the response writes of the agent channel streams.
//
// The server writer of a channel is the only goroutine that writes the
// response of its stream. A write that started and has not returned means
// that the writer is inside the transport, so it cannot dequeue the next
// envelope. Over HTTP/2 such a write returns only when the client grants
// flow-control credit, and a fake agent that does not read grants none.
// Observing the write is therefore a direct measure of "the writer is blocked
// by the withheld credit", which the elapsed time of a failed send is not: a
// writer that the scheduler delays looks the same to a sender that waits for
// room.
//
// A stream is identified by the Authorization header of its request, the same
// credential that its fake agent opened it with. When several streams use one
// credential, the latest request is the current one.
type channelWrites struct {
	// seq numbers the observed write calls. The first call has the number 1,
	// so 0 never names a write.
	seq atomic.Uint64

	mu      sync.Mutex
	streams map[string]*channelWriteStream
	holds   map[string]*writeHold
}

// channelWriteStream is the write state of one agent channel stream.
type channelWriteStream struct {
	// inFlight is the number of the write call that has started and has not
	// returned, or 0.
	inFlight atomic.Uint64
}

// writeHold delays the writes of the streams of one credential until it is
// released. It models a writer that the scheduler does not run.
type writeHold struct {
	released chan struct{}
	once     sync.Once
}

func (h *writeHold) release() { h.once.Do(func() { close(h.released) }) }

// wrap observes the writes of the agent channel streams that next serves.
// Requests for other procedures pass through untouched.
func (w *channelWrites) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != ownsandv1connect.AgentServiceChannelProcedure {
			next.ServeHTTP(rw, r)
			return
		}
		key := r.Header.Get("Authorization")
		stream := &channelWriteStream{}
		w.mu.Lock()
		if w.streams == nil {
			w.streams = map[string]*channelWriteStream{}
		}
		w.streams[key] = stream
		w.mu.Unlock()
		next.ServeHTTP(&observedWriter{ResponseWriter: rw, taps: w, key: key, stream: stream, done: r.Context().Done()}, r)
	})
}

// inFlight returns the number of the write call that the latest stream of
// key has in flight, or 0.
func (w *channelWrites) inFlight(key string) uint64 {
	w.mu.Lock()
	stream := w.streams[key]
	w.mu.Unlock()
	if stream == nil {
		return 0
	}
	return stream.inFlight.Load()
}

// hold delays the writes of the streams of key, existing and later ones,
// until release. Calling release more than once is harmless.
func (w *channelWrites) hold(key string) (release func()) {
	h := &writeHold{released: make(chan struct{})}
	w.mu.Lock()
	if w.holds == nil {
		w.holds = map[string]*writeHold{}
	}
	w.holds[key] = h
	w.mu.Unlock()
	return h.release
}

func (w *channelWrites) holdFor(key string) *writeHold {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.holds[key]
}

// observedWriter records the write calls of one stream. Unwrap exposes the
// real writer, so the response controller of the handler (the stalled-write
// abort) reaches the transport.
type observedWriter struct {
	http.ResponseWriter
	taps   *channelWrites
	key    string
	stream *channelWriteStream
	// done ends when the request ends, which releases a held write.
	done <-chan struct{}
}

func (w *observedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// observe runs call as one observed write. A hold delays the call before it
// counts as in flight, as a writer that was not scheduled has not started it.
func (w *observedWriter) observe(call func()) {
	if h := w.taps.holdFor(w.key); h != nil {
		select {
		case <-h.released:
		case <-w.done:
		}
	}
	n := w.taps.seq.Add(1)
	w.stream.inFlight.Store(n)
	defer w.stream.inFlight.CompareAndSwap(n, 0)
	call()
}

func (w *observedWriter) Write(p []byte) (n int, err error) {
	w.observe(func() { n, err = w.ResponseWriter.Write(p) })
	return n, err
}

func (w *observedWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		w.observe(f.Flush)
	}
}
