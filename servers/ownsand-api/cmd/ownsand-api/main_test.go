// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

// TestServeH2CAndShutdown checks that the server speaks HTTP/2 without TLS
// (prior knowledge), which the bidirectional streams need behind Caddy, and
// that a cancelled context drains it.
func TestServeH2CAndShutdown(t *testing.T) {
	t.Parallel()
	const (
		requestTimeout = 5 * time.Second
		drainTimeout   = time.Second
		joinTimeout    = 5 * time.Second
	)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	srv := newServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.Proto)
	}), logger)
	ctx, cancel := context.WithCancel(context.Background())
	drained := false
	done := make(chan error, 1)
	stopAndJoin := sync.OnceFunc(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("serve: %v", err)
			}
			if !drained {
				t.Error("beforeDrain did not run")
			}
		case <-time.After(joinTimeout):
			t.Errorf("serve did not stop within %s after cancellation", joinTimeout)
			_ = srv.Close()
			_ = listener.Close()
		}
	})
	t.Cleanup(stopAndJoin)

	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	client := &http.Client{
		Transport: &http.Transport{Protocols: &protocols},
		Timeout:   requestTimeout,
	}
	t.Cleanup(client.CloseIdleConnections)
	go func() {
		done <- serve(ctx, func() {}, srv, listener, logger, drainTimeout, func() { drained = true })
	}()

	resp, err := client.Get("http://" + listener.Addr().String() + "/")
	if err != nil {
		t.Fatalf("request h2c response: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	if string(body) != "HTTP/2.0" {
		t.Fatalf("protocol = %q", body)
	}
	stopAndJoin()
}

// TestServerClosesConnectionWithBlockedWrites checks that the server bounds a
// socket write that blocks: a relay connection whose peer stopped draining
// its socket would otherwise keep its writer, and the Connect handler that
// waits for it, forever. A peer that keeps reading stays connected, however
// long its response takes.
func TestServerClosesConnectionWithBlockedWrites(t *testing.T) {
	t.Parallel()
	const (
		// testWriteByteTimeout replaces writeByteTimeout on the served server
		// so that the test does not wait for the production value.
		testWriteByteTimeout = time.Second
		// closeMargin is the time beyond the timeout that the server gets to
		// close a blocked connection. A write that made some progress when its
		// deadline ends starts a new deadline, and the kernel still accepts a
		// few bytes for a while after the peer stops reading: on Linux
		// loopback the server closes after three timeouts. The margin covers
		// those deadlines and a loaded test machine.
		closeMargin = 10 * time.Second
	)

	srv := newServer(http.NotFoundHandler(), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if srv.HTTP2 == nil || srv.HTTP2.WriteByteTimeout != writeByteTimeout || writeByteTimeout <= 0 {
		t.Fatalf("HTTP2 config = %+v, want WriteByteTimeout %v", srv.HTTP2, writeByteTimeout)
	}

	t.Run("blocked writes", func(t *testing.T) {
		const responseSize = 16 << 20
		server := startLargeResponseServer(t, testWriteByteTimeout, responseSize)
		started := time.Now()
		// The client sends its request and then reads nothing, so the socket
		// buffers fill and the server's writes block.
		conn, _ := requestOverH2C(t, server.addr)

		select {
		case <-server.connClosed:
		case <-time.After(testWriteByteTimeout + closeMargin):
			t.Fatalf("server kept a connection with blocked writes for %v (write byte timeout %v)", testWriteByteTimeout+closeMargin, testWriteByteTimeout)
		}
		// An earlier closure has another cause than the write byte timeout.
		if elapsed := time.Since(started); elapsed < testWriteByteTimeout {
			t.Fatalf("server closed the connection after %v, before the write byte timeout %v", elapsed, testWriteByteTimeout)
		}
		// The client gets what the socket buffers hold, then the end of the
		// connection: EOF or a reset, not its own read deadline.
		if err := conn.SetReadDeadline(time.Now().Add(closeMargin)); err != nil {
			t.Fatal(err)
		}
		received, err := io.Copy(io.Discard, conn)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("client did not observe the closure: %v", err)
		}
		if received >= responseSize {
			t.Fatalf("client received %d bytes, want less than the %d byte response", received, responseSize)
		}
	})

	t.Run("peer that keeps reading", func(t *testing.T) {
		// The client reads readStep bytes every readPause, so the response
		// takes several times the write byte timeout while the socket never
		// stays blocked for that long.
		const (
			responseSize = 4 << 20
			readStep     = 128 << 10
			readPause    = 100 * time.Millisecond
		)
		server := startLargeResponseServer(t, testWriteByteTimeout, responseSize)
		conn, framer := requestOverH2C(t, server.addr)
		if err := conn.SetReadDeadline(time.Now().Add(30 * time.Second)); err != nil {
			t.Fatal(err)
		}

		received, nextPause := 0, readStep
		for ended := false; !ended; {
			frame, err := framer.ReadFrame()
			if err != nil {
				t.Fatalf("read frame after %d response bytes: %v", received, err)
			}
			switch frame := frame.(type) {
			case *http2.DataFrame:
				received += len(frame.Data())
				ended = frame.StreamEnded()
			case *http2.RSTStreamFrame:
				t.Fatalf("stream reset after %d response bytes: %v", received, frame.ErrCode)
			case *http2.GoAwayFrame:
				t.Fatalf("connection going away after %d response bytes: %v", received, frame.ErrCode)
			}
			if received >= nextPause {
				time.Sleep(readPause)
				nextPause += readStep
			}
		}
		if received != responseSize {
			t.Fatalf("received %d response bytes, want %d", received, responseSize)
		}
		// Without this the response could fit in the socket buffers and prove
		// nothing about a long transfer.
		if wrote := <-server.responseWritten; wrote <= testWriteByteTimeout {
			t.Fatalf("server wrote the response in %v, want longer than the write byte timeout %v", wrote, testWriteByteTimeout)
		}

		select {
		case <-server.connClosed:
			t.Fatal("server closed the connection of a peer that reads its response")
		case <-time.After(2 * testWriteByteTimeout):
		}
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		select {
		case <-server.connClosed:
		case <-time.After(closeMargin):
			t.Fatal("server did not close the connection after the client closed it")
		}
	})
}

// socketBufferSize keeps the socket buffers of both ends much smaller than
// the responses of the write byte timeout test.
const socketBufferSize = 256 << 10

// largeResponseServer is a running server from newServer that answers every
// request with a response of a fixed size. It serves one client connection.
type largeResponseServer struct {
	addr string
	// connClosed is closed when the server closes the accepted connection.
	connClosed <-chan struct{}
	// responseWritten receives the time the handler took to write a whole
	// response.
	responseWritten <-chan time.Duration
}

// startLargeResponseServer serves a newServer server through serve, as
// production does, with only its write byte timeout shortened.
func startLargeResponseServer(t *testing.T, timeout time.Duration, responseSize int) largeResponseServer {
	t.Helper()
	const (
		drainTimeout = time.Second
		joinTimeout  = 5 * time.Second
	)
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener := &closeRecordingListener{Listener: tcp, connClosed: make(chan struct{})}
	written := make(chan time.Duration, 1)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	srv := newServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		started := time.Now()
		chunk := make([]byte, 32<<10)
		for remaining := responseSize; remaining > 0; remaining -= len(chunk) {
			if _, err := w.Write(chunk[:min(len(chunk), remaining)]); err != nil {
				return
			}
		}
		written <- time.Since(started)
	}), logger)
	srv.HTTP2.WriteByteTimeout = timeout

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, func() {}, srv, listener, logger, drainTimeout, func() {})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("serve: %v", err)
			}
		case <-time.After(joinTimeout):
			t.Errorf("serve did not stop within %s after cancellation", joinTimeout)
			_ = srv.Close()
			_ = tcp.Close()
		}
	})
	return largeResponseServer{addr: tcp.Addr().String(), connClosed: listener.connClosed, responseWritten: written}
}

// requestOverH2C opens an HTTP/2 connection without TLS and sends one GET
// request. It reads nothing, so the caller decides how the response is
// drained. The stream and connection windows are large enough that only the
// socket holds back the server.
func requestOverH2C(t *testing.T, addr string) (net.Conn, *http2.Framer) {
	t.Helper()
	const window = 1 << 30
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.(*net.TCPConn).SetReadBuffer(socketBufferSize); err != nil {
		t.Fatal(err)
	}

	var headers bytes.Buffer
	encoder := hpack.NewEncoder(&headers)
	for _, field := range []hpack.HeaderField{
		{Name: ":method", Value: http.MethodGet},
		{Name: ":scheme", Value: "http"},
		{Name: ":authority", Value: addr},
		{Name: ":path", Value: "/"},
	} {
		if err := encoder.WriteField(field); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := io.WriteString(conn, http2.ClientPreface); err != nil {
		t.Fatal(err)
	}
	framer := http2.NewFramer(conn, conn)
	if err := framer.WriteSettings(http2.Setting{ID: http2.SettingInitialWindowSize, Val: window}); err != nil {
		t.Fatal(err)
	}
	if err := framer.WriteWindowUpdate(0, window); err != nil {
		t.Fatal(err)
	}
	if err := framer.WriteHeaders(http2.HeadersFrameParam{StreamID: 1, BlockFragment: headers.Bytes(), EndStream: true, EndHeaders: true}); err != nil {
		t.Fatal(err)
	}
	return conn, framer
}

// closeRecordingListener reports when the server closes the connection it
// accepted and limits that connection's send buffer. It serves one client
// connection.
type closeRecordingListener struct {
	net.Listener
	connClosed chan struct{}
}

func (l *closeRecordingListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	if err := conn.(*net.TCPConn).SetWriteBuffer(socketBufferSize); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return &closeRecordingConn{Conn: conn, closed: sync.OnceFunc(func() { close(l.connClosed) })}, nil
}

type closeRecordingConn struct {
	net.Conn
	closed func()
}

func (c *closeRecordingConn) Close() error {
	err := c.Conn.Close()
	c.closed()
	return err
}
