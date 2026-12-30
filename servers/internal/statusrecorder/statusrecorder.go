// SPDX-License-Identifier: FSL-1.1-ALv2

// Package statusrecorder records what an HTTP handler sends through its
// response writer, for the request logs and spans of the servers.
package statusrecorder

import (
	"bufio"
	"errors"
	"net"
	"net/http"
)

// maxCommitStatus is the highest status code net/http accepts in WriteHeader
// (see checkWriteHeaderCode in net/http/server.go).
const maxCommitStatus = 999

// Recorder is a response writer that records the status and the body size. It
// keeps the flush and hijack methods of the writer that it wraps, and Unwrap
// gives http.ResponseController the rest.
type Recorder struct {
	http.ResponseWriter
	status      int
	bytes       int
	wroteHeader bool
	hijacked    bool
}

// New returns a Recorder that writes to w.
func New(w http.ResponseWriter) *Recorder {
	return &Recorder{ResponseWriter: w, status: http.StatusOK}
}

// Status is the first committed status, matching what net/http sends to the
// client, or 200 while nothing is committed.
func (r *Recorder) Status() int { return r.status }

// WroteHeader reports whether a header has been committed, by the first
// WriteHeader call with a final status, by a Write or by a flush.
func (r *Recorder) WroteHeader() bool { return r.wroteHeader }

// Hijacked reports that the handler took over the connection: net/http then
// sends nothing and tracks no response, so the recorder cannot know what
// status, if any, the client received, and it stops recording statuses.
func (r *Recorder) Hijacked() bool { return r.hijacked }

// Bytes counts the response body bytes that net/http accepted from the
// handler. It equals what the client receives for a response that completes.
// net/http buffers the response and discards the buffered part when the handler
// panics or the client disconnects, so the count can exceed what the client
// received. net/http also accepts and discards the body of a HEAD response.
func (r *Recorder) Bytes() int { return r.bytes }

// WriteHeader records a status that net/http commits and passes it on.
func (r *Recorder) WriteHeader(status int) {
	// net/http sends informational 1xx headers (except 101 Switching Protocols)
	// without committing the final status, so they must not be recorded. It
	// commits only codes from 100 to 999 and panics on any other code before it
	// writes a response, so such a code is never committed: leaving it
	// unrecorded lets the panic fallback of a caller report 500.
	if status >= http.StatusContinue && status <= maxCommitStatus &&
		(status >= http.StatusOK || status == http.StatusSwitchingProtocols) {
		r.commitStatus(status)
	}
	r.ResponseWriter.WriteHeader(status)
}

// Write passes the body on. An implicit WriteHeader(200) commits the default
// status, except after a hijack, when net/http rejects the write with
// http.ErrHijacked.
func (r *Recorder) Write(body []byte) (int, error) {
	r.commitStatus(http.StatusOK)
	n, err := r.ResponseWriter.Write(body)
	r.bytes += n
	return n, err
}

// commitStatus records status as the committed status unless a status is
// already committed or the connection was hijacked, which keeps the
// first-committed-status rule.
func (r *Recorder) commitStatus(status int) {
	if !r.hijacked && !r.wroteHeader {
		r.status = status
		r.wroteHeader = true
	}
}

// FlushError sends buffered data to the client. net/http commits the response
// header on the first flush, with 200 when no status was written, so the
// recorder must observe it: http.ResponseController would otherwise reach the
// underlying writer through Unwrap, and a caller would report 500 after a later
// handler panic for a status the client already received. It delegates through
// a ResponseController so a wrapped inner writer still works, and records the
// status only when the inner writer supports flushing.
func (r *Recorder) FlushError() error {
	err := http.NewResponseController(r.ResponseWriter).Flush()
	if !errors.Is(err, http.ErrNotSupported) {
		r.commitStatus(http.StatusOK)
	}
	return err
}

// Flush implements http.Flusher for handlers that assert that interface
// instead of using http.ResponseController. It ignores the error, as
// http.Flusher has no way to return it.
func (r *Recorder) Flush() { _ = r.FlushError() }

// Hijack takes over the connection. A hijack only transfers the connection: the
// handler may then send a 101 switch, a raw response with any other status, or
// nothing, and the recorder cannot observe which. A successful hijack therefore
// records the takeover separately from the committed status and commits no
// status itself. A failed hijack (an unsupported writer or HTTP/2) leaves the
// state unchanged.
func (r *Recorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(r.ResponseWriter).Hijack()
	if err == nil {
		r.hijacked = true
	}
	return conn, rw, err
}

// Unwrap lets http.ResponseController reach the underlying writer for the
// operations that Recorder does not implement itself.
func (r *Recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }
