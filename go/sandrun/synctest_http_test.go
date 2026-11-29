// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"net"
	"net/http"
	"sync"
	"testing"
)

// pipeListener is an in-memory net.Listener whose connections are net.Pipe
// pairs. Inside a synctest bubble, I/O on these connections blocks durably,
// unlike I/O on a loopback socket.
type pipeListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr{} }

func (l *pipeListener) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case l.conns <- server:
		return client, nil
	case <-l.done:
	case <-ctx.Done():
	}
	_ = client.Close()
	_ = server.Close()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, net.ErrClosed
}

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

// synctestHTTPClient returns an HTTP client whose requests handler serves
// over an in-memory network. Inside a synctest bubble, the fake clock then
// advances only when the client, the server and every timer wait, so
// connection setup and goroutine scheduling take no time. The client also
// works outside a bubble. Use it with a base URL that starts with http://.
func synctestHTTPClient(t *testing.T, handler http.Handler) *http.Client {
	t.Helper()
	l := &pipeListener{conns: make(chan net.Conn), done: make(chan struct{})}
	srv := &http.Server{Handler: handler, Protocols: new(http.Protocols)}
	srv.Protocols.SetUnencryptedHTTP2(true)
	go func() { _ = srv.Serve(l) }()
	// Like the default transport of an http:// base URL: HTTP/2 with prior
	// knowledge and no TLS.
	tr := &http.Transport{DialContext: l.dial, Protocols: new(http.Protocols)}
	tr.Protocols.SetUnencryptedHTTP2(true)
	// synctest.Test waits for every goroutine of the bubble, so close the
	// server, its connections and the client's idle connections.
	t.Cleanup(func() {
		tr.CloseIdleConnections()
		_ = srv.Close()
	})
	return &http.Client{Transport: tr}
}
