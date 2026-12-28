// SPDX-License-Identifier: FSL-1.1-ALv2

package management

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type pipeListener struct {
	conns  chan net.Conn
	closed chan struct{}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error   { close(l.closed); return nil }
func (l *pipeListener) Addr() net.Addr { return retryAddr("fake") }

func TestRetryListenerAcceptsAfterTheNameIsReleased(t *testing.T) {
	inner := &pipeListener{conns: make(chan net.Conn, 1), closed: make(chan struct{})}
	var released atomic.Bool
	var log bytes.Buffer
	l := newRetryListener("fake-pipe", func() (net.Listener, error) {
		if !released.Load() {
			return nil, errors.New("access is denied")
		}
		return inner, nil
	}, slog.New(slog.NewJSONHandler(&log, nil)), time.Millisecond, 5*time.Millisecond)
	if got := log.String(); !strings.Contains(got, "desktop_listener_unavailable") || !strings.Contains(got, "fake-pipe") {
		t.Fatalf("startup log: %s", got)
	}
	accepted := make(chan error, 1)
	go func() {
		c, err := l.Accept()
		if err == nil {
			c.Close()
		}
		accepted <- err
	}()
	time.Sleep(20 * time.Millisecond)
	client, server := net.Pipe()
	defer client.Close()
	inner.conns <- server
	select {
	case err := <-accepted:
		t.Fatalf("accepted while the name was held: %v", err)
	default:
	}
	released.Store(true)
	select {
	case err := <-accepted:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no connection after the name was released")
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("accept after close: %v", err)
	}
	select {
	case <-inner.closed:
	default:
		t.Fatal("the opened listener stayed open")
	}
}

func TestRetryListenerCloseEndsAPendingRetry(t *testing.T) {
	l := newRetryListener("fake-pipe", func() (net.Listener, error) {
		return nil, errors.New("access is denied")
	}, slog.New(slog.NewJSONHandler(io.Discard, nil)), time.Hour, time.Hour)
	accepted := make(chan error, 1)
	go func() {
		_, err := l.Accept()
		accepted <- err
	}()
	time.Sleep(10 * time.Millisecond)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-accepted:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("accept: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("close did not end the retry")
	}
}
