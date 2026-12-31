// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/config"
)

// preconnectExitMargin is how long before the connect_timeout of the first
// stalled connection the child must have exited. It leaves room for process
// teardown on a loaded runner while staying far from the timeout itself.
const preconnectExitMargin = 5 * time.Second

// preconnectExitDeadline returns the latest time at which a child that
// cancels its stalled connection attempts promptly has exited, measured from
// the first accepted connection.
func preconnectExitDeadline(firstAccept time.Time, connectTimeout time.Duration) time.Time {
	return firstAccept.Add(connectTimeout - preconnectExitMargin)
}

// stalledPostgres is a loopback TCP server that accepts connections and never
// replies, so every PostgreSQL connection attempt to it blocks in the startup
// handshake until its connect_timeout.
type stalledPostgres struct {
	listener net.Listener
	// firstAccept holds the UnixNano time of the first accepted connection,
	// or 0 while none was accepted.
	firstAccept atomic.Int64
}

// newStalledPostgres starts a stalled server that the test closes on cleanup.
func newStalledPostgres(t *testing.T) *stalledPostgres {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return serveStalledPostgres(t, listener)
}

// serveStalledPostgres is newStalledPostgres on a caller-provided listener.
func serveStalledPostgres(t *testing.T, listener net.Listener) *stalledPostgres {
	t.Helper()
	server := &stalledPostgres{listener: listener}
	// Only the accept loop appends to conns, and the cleanup reads it after
	// the loop ended.
	var conns []net.Conn
	acceptDone := make(chan struct{})
	t.Cleanup(func() {
		_ = listener.Close()
		// The loop can still hold a connection that Accept returned before
		// the listener closed, so wait until it recorded that connection.
		<-acceptDone
		for _, conn := range conns {
			_ = conn.Close()
		}
	})
	go func() {
		defer close(acceptDone)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			server.firstAccept.CompareAndSwap(0, time.Now().UnixNano())
			// Hold the connection open and never reply.
			conns = append(conns, conn)
		}
	}()
	return server
}

// url returns a connection URL for the server with the given connect_timeout
// and pool settings.
func (s *stalledPostgres) url(connectTimeoutSeconds int, minConns string) string {
	return "postgres://user@" + s.listener.Addr().String() +
		"/none?sslmode=disable&connect_timeout=" + strconv.Itoa(connectTimeoutSeconds) +
		"&pool_min_conns=" + minConns + "&pool_max_conns=2"
}

// firstAcceptTime returns the time of the first accepted connection and
// whether there was one.
func (s *stalledPostgres) firstAcceptTime() (time.Time, bool) {
	nanos := s.firstAccept.Load()
	if nanos == 0 {
		return time.Time{}, false
	}
	return time.Unix(0, nanos), true
}

// stagedListener reports the progress of the accept loop of a stalled server.
// Only that loop calls Accept.
type stagedListener struct {
	net.Listener
	// holdUntilClose keeps the accepted connection inside Accept until Close
	// started, so the loop records it while the cleanup already runs.
	holdUntilClose bool
	// accepted is closed when the first connection was accepted, and recorded
	// when the loop asks for the next one.
	accepted, recorded, closed chan struct{}
	calls                      int
}

func (l *stagedListener) Accept() (net.Conn, error) {
	l.calls++
	if l.calls == 2 {
		close(l.recorded)
	}
	conn, err := l.Listener.Accept()
	if err != nil || l.calls != 1 {
		return conn, err
	}
	close(l.accepted)
	if l.holdUntilClose {
		<-l.closed
		// Gives a cleanup that does not wait for the accept loop the time to
		// finish before the connection is recorded.
		time.Sleep(100 * time.Millisecond)
	}
	return conn, nil
}

func (l *stagedListener) Close() error {
	err := l.Listener.Close()
	close(l.closed)
	return err
}

// The cleanup of the stalled server closes every accepted connection, also one
// that the accept loop records only after the cleanup started.
func TestStalledPostgresCleanupClosesAcceptedConnections(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		holdUntilClose bool
	}{
		{name: "recorded before cleanup"},
		{name: "recorded during cleanup", holdUntilClose: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var client net.Conn
			// The cleanup of the server runs when this subtest ends.
			t.Run("server", func(t *testing.T) {
				inner, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				listener := &stagedListener{
					Listener:       inner,
					holdUntilClose: tc.holdUntilClose,
					accepted:       make(chan struct{}),
					recorded:       make(chan struct{}),
					closed:         make(chan struct{}),
				}
				serveStalledPostgres(t, listener)
				client, err = net.Dial("tcp", inner.Addr().String())
				if err != nil {
					t.Fatal(err)
				}
				reached := listener.recorded
				if tc.holdUntilClose {
					reached = listener.accepted
				}
				select {
				case <-reached:
				case <-time.After(10 * time.Second):
					t.Fatal("the server did not accept the connection")
				}
			})
			if client == nil {
				t.FailNow()
			}
			defer func() { _ = client.Close() }()

			// Neither side sends data, so the read ends before its deadline
			// only when the server side is closed.
			if err := client.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := client.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
				t.Fatalf("read after cleanup = %v, want EOF from the closed server side", err)
			}
		})
	}
}

// TestMainExitsPromptlyWhenSignalledDuringStalledPreconnect re-executes the
// test binary as the real process against TCP servers that accept
// connections and never reply. A positive pool_min_conns starts background
// connection attempts that block in the startup handshake until
// connect_timeout. A signal during startup must still end the process with
// status 0 well before that timeout, and without server_started.
//
// Startup migrations are enabled. Without DIRECT_DATABASE_URL a migration
// connection comes from the request pool and shares its listener, so a
// migration accept alone could release the signal gate while no background
// preconnect was ever observed. The positive case therefore sends migration
// connections to a separate stalled server through DIRECT_DATABASE_URL and
// sends the signal only after the request-pool server accepted a connection,
// which only a background preconnect of the pool can cause. The zero-minimum
// case has no preconnect and keeps the single stalled server, so that it
// covers the cancellation of a stalled startup migration.
//
// The exit deadline is measured from the first connection accepted by the
// request-pool server, which is never later than the moment the
// connect_timeout clock of the earliest pool attempt starts running out. A
// child that only exits when that attempt times out therefore fails the
// fixture however long the parent took to send the signal, and a delay in the
// parent only shortens the allowed window.
func TestMainExitsPromptlyWhenSignalledDuringStalledPreconnect(t *testing.T) {
	t.Parallel()
	const childEnv = "ACCOUNTS_API_TEST_STALLED_PRECONNECT"
	if os.Getenv(childEnv) == "1" {
		main()
		os.Exit(0)
	}
	if runtime.GOOS == "windows" {
		t.Skip("sending SIGTERM to a subprocess requires POSIX signals")
	}

	const connectTimeoutSeconds = 20
	connectTimeout := connectTimeoutSeconds * time.Second
	for _, tc := range []struct {
		name     string
		minConns string
		// separateMigrations sends migration connections to their own
		// stalled server through DIRECT_DATABASE_URL.
		separateMigrations bool
	}{
		{name: "positive pool minimum", minConns: "1", separateMigrations: true},
		{name: "zero pool minimum", minConns: "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := newStalledPostgres(t)
			env := runEnv("127.0.0.1:0")
			env["DATABASE_URL"] = pool.url(connectTimeoutSeconds, tc.minConns)
			if tc.separateMigrations {
				env[config.EnvDirectDatabaseURL] = newStalledPostgres(t).url(connectTimeoutSeconds, "0")
			}
			env["RUN_MIGRATIONS"] = "true"
			env[config.EnvLogLevel] = "info"
			env[childEnv] = "1"

			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(executable, "-test.run=^TestMainExitsPromptlyWhenSignalledDuringStalledPreconnect$")
			cmd.Env = make([]string, 0, len(env))
			for name, value := range env {
				cmd.Env = append(cmd.Env, name+"="+value)
			}
			var output syncBuffer
			cmd.Stdout, cmd.Stderr = &output, &output
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			exited := make(chan error, 1)
			go func() { exited <- cmd.Wait() }()
			defer func() {
				_ = cmd.Process.Kill()
			}()

			// Gate the signal on the request-pool server only. In the positive
			// case migrations use the other server, so only a background
			// preconnect of the pool can release the gate. The zero-minimum
			// pool opens no background connection, and the startup migration
			// that shares the pool server releases it.
			var first time.Time
			acceptDeadline := time.Now().Add(10 * time.Second)
			for {
				var ok bool
				if first, ok = pool.firstAcceptTime(); ok {
					break
				}
				if time.Now().After(acceptDeadline) {
					t.Fatalf("child never dialed the stalled request pool; output: %s", output.String())
				}
				time.Sleep(10 * time.Millisecond)
			}
			exitBy := preconnectExitDeadline(first, connectTimeout)
			start := time.Now()
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			select {
			case <-exited:
			case <-time.After(time.Until(exitBy)):
				t.Fatalf("child still running %v after SIGTERM and %v after the first connection, "+
					"want an exit at least %v before connect_timeout; output: %s",
					time.Since(start), time.Since(first), preconnectExitMargin, output.String())
			}
			logs := output.String()
			if status := cmd.ProcessState.ExitCode(); status != 0 {
				t.Errorf("exit status = %d, want 0; output: %s", status, logs)
			}
			for _, event := range []string{"server_started", "server_exited"} {
				if strings.Contains(logs, `"msg":"`+event+`"`) {
					t.Errorf("child logged %s: %s", event, logs)
				}
			}
		})
	}
}
