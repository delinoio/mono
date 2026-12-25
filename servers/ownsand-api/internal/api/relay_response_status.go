// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"connectrpc.com/connect"
)

// relayWire is the wire protocol of a relay request. It decides where Connect
// writes the status of a call that ends before the handler runs.
type relayWire int

const (
	// relayWireConnectUnary is the Connect protocol of a unary RPC: an HTTP
	// error status and a JSON body with the code.
	relayWireConnectUnary relayWire = iota
	// relayWireConnectStream is the Connect protocol of a streaming RPC: an
	// end-of-stream envelope with a JSON error.
	relayWireConnectStream
	// relayWireGRPC is gRPC and gRPC-Web: the Grpc-Status header or trailer.
	relayWireGRPC
)

// relayWireOf returns the wire protocol of a request from its content type.
func relayWireOf(contentType string) relayWire {
	contentType = strings.ToLower(contentType)
	switch {
	case strings.HasPrefix(contentType, "application/connect+"):
		return relayWireConnectStream
	case strings.HasPrefix(contentType, "application/grpc"):
		return relayWireGRPC
	default:
		return relayWireConnectUnary
	}
}

const (
	// relayResponseCaptureLimit bounds the response bytes that relayResponse
	// keeps. A status that Connect writes for a rejected request is far
	// smaller. A response that outgrows the limit is a call with a payload
	// and has no rejection to report.
	relayResponseCaptureLimit = 16 << 10
	// connectEnvelopeCompressedFlag is the envelope flag of a compressed
	// message.
	connectEnvelopeCompressedFlag = 0b00000001
	grpcStatusHeader              = "Grpc-Status"
)

// relayResponse follows the start of the response that Connect writes for a
// relay RPC, so that the request gate can log the status that the client
// received for a request that Connect rejected before the handler ran (a body
// that cannot be read or decoded). Connect gives the gate no access to that
// status, because it closes the call with it after the gate returned.
type relayResponse struct {
	wire relayWire

	mu         sync.Mutex
	status     int
	body       []byte
	overflow   bool
	grpcStatus string
}

type relayResponseKey struct{}

func relayResponseFrom(ctx context.Context) *relayResponse {
	r, _ := ctx.Value(relayResponseKey{}).(*relayResponse)
	return r
}

func (r *relayResponse) wroteHeader(status int) {
	if status < http.StatusOK {
		return // An informational response is not the final status.
	}
	r.mu.Lock()
	if r.status == 0 {
		r.status = status
	}
	r.mu.Unlock()
}

func (r *relayResponse) wrote(p []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status == 0 {
		r.status = http.StatusOK
	}
	if room := relayResponseCaptureLimit - len(r.body); len(p) > room {
		r.overflow = true
		p = p[:room]
	}
	r.body = append(r.body, p...)
}

// flushed reads the gRPC status that Connect set in the header map (gRPC-Web
// trailers-only) or as a trailer (gRPC) before it flushes the response.
func (r *relayResponse) flushed(header http.Header) {
	if r.wire != relayWireGRPC {
		return
	}
	value := header.Get(grpcStatusHeader)
	if values := header[http.TrailerPrefix+grpcStatusHeader]; value == "" && len(values) > 0 {
		value = values[0]
	}
	if value == "" {
		return
	}
	r.mu.Lock()
	if r.grpcStatus == "" {
		r.grpcStatus = value
	}
	r.mu.Unlock()
}

// rejection returns the Connect code of an error status that Connect wrote
// at the start of the response, and false when the response has no error
// status so far or its status is not readable.
func (r *relayResponse) rejection() (connect.Code, bool) {
	if r == nil {
		return 0, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var (
		code connect.Code
		ok   bool
	)
	switch r.wire {
	case relayWireConnectUnary:
		if r.status >= http.StatusBadRequest {
			code, ok = connectErrorCode(r.body, false)
		}
	case relayWireConnectStream:
		code, ok = r.endStreamErrorCode()
	case relayWireGRPC:
		if n, err := strconv.Atoi(strings.TrimSpace(r.grpcStatus)); err == nil && n > 0 && n <= int(connect.CodeUnauthenticated) {
			code, ok = connect.Code(n), true
		}
	}
	return code, ok
}

// endStreamErrorCode reads the error of the end-of-stream envelope that must
// be the first message of the response. Connect compresses it when the
// client negotiated gzip.
func (r *relayResponse) endStreamErrorCode() (connect.Code, bool) {
	const prefix = 5
	if len(r.body) < prefix || r.body[0]&connectEndStreamFlag == 0 {
		return 0, false
	}
	size := binary.BigEndian.Uint32(r.body[1:prefix])
	if uint64(len(r.body)) < prefix+uint64(size) {
		return 0, false // The message outgrew the capture.
	}
	data := r.body[prefix : prefix+int(size)]
	if r.body[0]&connectEnvelopeCompressedFlag != 0 {
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return 0, false
		}
		defer zr.Close()
		if data, err = io.ReadAll(io.LimitReader(zr, relayResponseCaptureLimit)); err != nil {
			return 0, false
		}
	}
	return connectErrorCode(data, true)
}

// connectErrorCode reads the code of the Connect JSON error: at the top of a
// unary body, or under "error" in an end-of-stream message.
func connectErrorCode(data []byte, endStream bool) (connect.Code, bool) {
	var wire struct {
		Code  string `json:"code"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &wire) != nil {
		return 0, false
	}
	text := wire.Code
	if endStream {
		text = wire.Error.Code
	}
	var code connect.Code
	if code.UnmarshalText([]byte(text)) != nil {
		return 0, false
	}
	return code, true
}

// relayResponseWriter reports the response of a relay RPC to its relayResponse.
type relayResponseWriter struct {
	http.ResponseWriter
	resp *relayResponse
}

func (w *relayResponseWriter) WriteHeader(status int) {
	w.resp.wroteHeader(status)
	w.ResponseWriter.WriteHeader(status)
}

func (w *relayResponseWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.resp.wrote(p[:n])
	return n, err
}

// Flush keeps the server streams flushable; Connect requires it.
func (w *relayResponseWriter) Flush() {
	w.resp.flushed(w.ResponseWriter.Header())
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap gives http.ResponseController the underlying writer.
func (w *relayResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
