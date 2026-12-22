// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"bytes"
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

// readPeerWithin reads len(want) bytes from the peer of a fixture write in
// the background and bounds the read with d. The returned channel receives nil
// when exactly want arrived, and a named error otherwise. It is buffered, so
// the read goroutine ends even if the caller never receives.
func readPeerWithin(peer net.Conn, want []byte, d time.Duration) <-chan error {
	result := make(chan error, 1)
	if err := peer.SetReadDeadline(time.Now().Add(d)); err != nil {
		result <- fmt.Errorf("set the peer read deadline: %w", err)
		return result
	}
	go func() {
		buf := make([]byte, len(want))
		n, err := io.ReadFull(peer, buf)
		switch {
		case errors.Is(err, os.ErrDeadlineExceeded):
			result <- fmt.Errorf("peer read timed out after %s with %d of %d bytes, so the data never arrived: %w", d, n, len(want), err)
		case err != nil:
			result <- fmt.Errorf("peer read failed with %d of %d bytes: %w", n, len(want), err)
		case !bytes.Equal(buf, want):
			result <- fmt.Errorf("the peer read %q, want %q", buf, want)
		default:
			result <- nil
		}
	}()
	return result
}

// A write that the peer reads succeeds.
func TestWriteWithinSucceedsWhenPeerReads(t *testing.T) {
	guest, runtimeSide := net.Pipe()
	defer guest.Close()
	defer runtimeSide.Close()
	data := []byte("data")
	got := readPeerWithin(runtimeSide, data, consoleFixtureBound)

	if err := writeWithin(guest, 1, data, consoleFixtureBound); err != nil {
		t.Fatalf("writeWithin failed: %v", err)
	}
	if err := <-got; err != nil {
		t.Fatal(err)
	}
}

// A write that reports success without sending data does not leave the peer
// read waiting: it fails at its deadline with a named error.
func TestReadPeerWithinFailsWhenNoDataArrives(t *testing.T) {
	guest, runtimeSide := net.Pipe()
	defer guest.Close()
	defer runtimeSide.Close()

	err := <-readPeerWithin(runtimeSide, []byte("data"), 20*time.Millisecond)
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("readPeerWithin did not return the deadline error: %v", err)
	}
	if !strings.Contains(err.Error(), "peer read timed out after 20ms with 0 of 4 bytes") {
		t.Fatalf("the error does not name the peer read: %q", err.Error())
	}
}
