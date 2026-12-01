// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

// consoleFixtureBound is the failure bound of one accept or one guest write
// in the console fixtures. A passing test never waits for it: it only turns a
// hang, for example a runtime that never dials, into a named failure. It is
// generous, so it does not depend on the timer granularity of the host or on
// the load of CI.
const consoleFixtureBound = 30 * time.Second

// consoleFixtureProbeBound limits the wait for a closure check.
const consoleFixtureProbeBound = 10 * time.Second

// errConsoleFixtureTimeout marks an accept or a write that exceeded its bound.
var errConsoleFixtureTimeout = errors.New("console fixture timeout")

// acceptWithin accepts one connection on l and fails after d. The error names
// the attempt number. On timeout, it closes the listener and returns
// errConsoleFixtureTimeout. The accept goroutine closes any late connection.
func acceptWithin(l net.Listener, attempt int, d time.Duration) (net.Conn, error) {
	type result struct {
		conn net.Conn
		err  error
	}
	// A send transfers ownership only when the caller receives the result.
	results := make(chan result)
	abandoned := make(chan struct{})
	go func() {
		conn, err := l.Accept()
		select {
		case results <- result{conn, err}:
		case <-abandoned:
			if conn != nil {
				conn.Close()
			}
		}
	}()

	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case r := <-results:
		if r.err != nil {
			return nil, fmt.Errorf("accept attempt %d failed: %w", attempt, r.err)
		}
		return r.conn, nil
	case <-timer.C:
		close(abandoned)
		l.Close()
		return nil, fmt.Errorf("accept attempt %d timed out after %s: %w", attempt, d, errConsoleFixtureTimeout)
	}
}

// writeWithin writes data to conn and fails after d. The error names the
// attempt number, and conn is closed when the write times out. It returns
// errConsoleFixtureTimeout for a timeout.
func writeWithin(conn net.Conn, attempt int, data []byte, d time.Duration) error {
	if err := conn.SetWriteDeadline(time.Now().Add(d)); err != nil {
		conn.Close()
		return fmt.Errorf("guest write attempt %d: set the write deadline: %w", attempt, err)
	}
	_, err := conn.Write(data)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, os.ErrDeadlineExceeded):
		conn.Close()
		return fmt.Errorf("guest write attempt %d timed out after %s, so the console copy may have stopped draining the pipe: %w", attempt, d, errConsoleFixtureTimeout)
	default:
		return fmt.Errorf("guest write attempt %d failed: %w", attempt, err)
	}
}

// An accept that nobody answers fails with the attempt number and closes the
// listener.
func TestAcceptWithinTimeoutNamesAttemptAndClosesListener(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	_, err = acceptWithin(l, 2, 20*time.Millisecond)
	if !errors.Is(err, errConsoleFixtureTimeout) {
		t.Fatalf("acceptWithin did not return the timeout error: %v", err)
	}
	if !strings.Contains(err.Error(), "accept attempt 2 timed out") {
		t.Fatalf("the error does not name the attempt: %q", err.Error())
	}
	timer := time.NewTimer(consoleFixtureProbeBound)
	defer timer.Stop()
	probeResult := make(chan error, 1)
	go func() {
		conn, err := l.Accept()
		if conn != nil {
			conn.Close()
		}
		probeResult <- err
	}()

	select {
	case err := <-probeResult:
		if err == nil {
			t.Fatal("listener closure check accepted a connection")
		}
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("listener closure check returned %v, want net.ErrClosed", err)
		}
	case <-timer.C:
		t.Fatalf("listener closure check timed out after %s", consoleFixtureProbeBound)
	}
}

type gatedAcceptListener struct {
	release <-chan struct{}
	conn    net.Conn
}

func (l gatedAcceptListener) Accept() (net.Conn, error) {
	<-l.release
	return l.conn, nil
}

// Close leaves the in-flight Accept blocked until the test releases it.
func (l gatedAcceptListener) Close() error   { return nil }
func (l gatedAcceptListener) Addr() net.Addr { return l.conn.LocalAddr() }

func TestAcceptWithinClosesLateConnection(t *testing.T) {
	accepted, peer := net.Pipe()
	defer accepted.Close()
	defer peer.Close()
	release := make(chan struct{})
	l := gatedAcceptListener{release: release, conn: accepted}

	conn, err := acceptWithin(l, 1, 20*time.Millisecond)
	deadlineErr := peer.SetReadDeadline(time.Now().Add(consoleFixtureProbeBound))
	close(release)
	if conn != nil || !errors.Is(err, errConsoleFixtureTimeout) {
		t.Fatalf("acceptWithin = (%v, %v), want (nil, timeout)", conn, err)
	}
	if deadlineErr != nil {
		t.Fatalf("set peer read deadline: %v", deadlineErr)
	}
	var buf [1]byte
	if n, err := peer.Read(buf[:]); n != 0 || err != io.EOF {
		t.Fatalf("peer read after accept timeout = (%d, %v), want (0, EOF)", n, err)
	}
}

// A connection that arrives before the bound remains usable.
func TestAcceptWithinReturnsConnection(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	client, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	conn, err := acceptWithin(l, 1, consoleFixtureBound)
	if err != nil {
		t.Fatalf("acceptWithin failed: %v", err)
	}
	defer conn.Close()

	if err := writeWithin(conn, 1, []byte("x"), consoleFixtureBound); err != nil {
		t.Fatalf("write to accepted connection: %v", err)
	}
	if err := client.SetReadDeadline(time.Now().Add(consoleFixtureBound)); err != nil {
		t.Fatalf("set client read deadline: %v", err)
	}
	var buf [1]byte
	if _, err := io.ReadFull(client, buf[:]); err != nil || buf[0] != 'x' {
		t.Fatalf("read from client = (%q, %v), want ('x', nil)", buf[0], err)
	}
}

// A write to a peer that does not read fails at the deadline, names the
// attempt and closes the connection. net.Pipe has no buffer, so a write
// blocks until the peer reads.
func TestWriteWithinTimeoutNamesAttemptAndClosesConn(t *testing.T) {
	guest, runtimeSide := net.Pipe()
	defer guest.Close()
	defer runtimeSide.Close()

	if err := runtimeSide.SetReadDeadline(time.Now().Add(consoleFixtureProbeBound)); err != nil {
		t.Fatalf("set peer read deadline: %v", err)
	}

	err := writeWithin(guest, 3, []byte("data"), 20*time.Millisecond)
	if !errors.Is(err, errConsoleFixtureTimeout) {
		t.Fatalf("writeWithin did not return the timeout error: %v", err)
	}
	if !strings.Contains(err.Error(), "guest write attempt 3 timed out") {
		t.Fatalf("the error does not name the attempt: %q", err.Error())
	}
	var buf [1]byte
	if n, err := runtimeSide.Read(buf[:]); n != 0 || err != io.EOF {
		t.Fatalf("peer read after write timeout = (%d, %v), want (0, EOF)", n, err)
	}
}

// A write that the peer reads succeeds.
func TestWriteWithinSucceedsWhenPeerReads(t *testing.T) {
	guest, runtimeSide := net.Pipe()
	defer guest.Close()
	defer runtimeSide.Close()
	got := make(chan int, 1)
	go func() {
		buf := make([]byte, 16)
		n, _ := runtimeSide.Read(buf)
		got <- n
	}()

	if err := writeWithin(guest, 1, []byte("data"), consoleFixtureBound); err != nil {
		t.Fatalf("writeWithin failed: %v", err)
	}
	if n := <-got; n != 4 {
		t.Fatalf("the peer read %d bytes, want 4", n)
	}
}
