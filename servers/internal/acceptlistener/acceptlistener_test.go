// SPDX-License-Identifier: FSL-1.1-ALv2

package acceptlistener

import (
	"errors"
	"net"
	"testing"
)

type result struct {
	conn net.Conn
	err  error
}

// scriptedListener returns its results in order from Accept.
type scriptedListener struct {
	net.Listener
	results []result
}

func (l *scriptedListener) Accept() (net.Conn, error) {
	next := l.results[0]
	l.results = l.results[1:]
	return next.conn, next.err
}

func TestListenerKeepsFirstPermanentAcceptError(t *testing.T) {
	t.Parallel()
	server, client := net.Pipe()
	t.Cleanup(func() {
		_ = server.Close()
		_ = client.Close()
	})
	first := errors.New("first permanent accept error")
	second := errors.New("second permanent accept error")
	closed := &net.OpError{Op: "accept", Net: "tcp", Err: net.ErrClosed}
	temporary := &net.DNSError{Err: "temporary accept error", IsTemporary: true}

	for _, tc := range []struct {
		name    string
		results []result
		want    error
	}{
		{name: "connection", results: []result{{conn: server}}},
		{name: "listener closed", results: []result{{err: net.ErrClosed}}},
		{name: "wrapped listener closure", results: []result{{err: closed}}},
		{name: "temporary failure", results: []result{{err: temporary}}},
		{name: "permanent failure", results: []result{{err: first}}, want: first},
		{name: "failures after retried ones", results: []result{{err: temporary}, {conn: server}, {err: first}}, want: first},
		{name: "first permanent failure wins", results: []result{{err: first}, {err: second}, {err: net.ErrClosed}}, want: first},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := &Listener{Listener: &scriptedListener{results: append([]result(nil), tc.results...)}}
			for _, want := range tc.results {
				conn, err := l.Accept()
				if conn != want.conn || err != want.err {
					t.Fatalf("Accept = (%v, %v), want (%v, %v)", conn, err, want.conn, want.err)
				}
			}
			if got := l.Err(); got != tc.want {
				t.Fatalf("Err = %v, want %v", got, tc.want)
			}
		})
	}
}
