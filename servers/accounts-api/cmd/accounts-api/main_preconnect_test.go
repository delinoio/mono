// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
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

// TestPreconnectExitDeadlineRejectsExitAtConnectTimeout checks the exit window
// of the fixture above: a child that exits only when the stalled connection
// reaches connect_timeout is outside the window, also when the parent sent the
// signal late, and a child that exits promptly after the signal is inside it.
func TestPreconnectExitDeadlineRejectsExitAtConnectTimeout(t *testing.T) {
	t.Parallel()

	const connectTimeout = 20 * time.Second
	firstAccept := time.Unix(1_700_000_000, 0)
	deadline := preconnectExitDeadline(firstAccept, connectTimeout)
	for _, tc := range []struct {
		name       string
		signalAt   time.Duration
		exitAfter  time.Duration
		wantInside bool
	}{
		{name: "prompt exit after an immediate signal", signalAt: 0, exitAfter: 100 * time.Millisecond, wantInside: true},
		{name: "prompt exit after a delayed signal", signalAt: 5 * time.Second, exitAfter: 100 * time.Millisecond, wantInside: true},
		{name: "exit at connect timeout after an immediate signal", signalAt: 0, exitAfter: connectTimeout, wantInside: false},
		{name: "exit at connect timeout after a delayed signal", signalAt: 12 * time.Second, exitAfter: connectTimeout - 12*time.Second, wantInside: false},
	} {
		exitAt := firstAccept.Add(tc.signalAt + tc.exitAfter)
		if inside := !exitAt.After(deadline); inside != tc.wantInside {
			t.Errorf("%s: exit %v after the first connection inside window = %v, want %v",
				tc.name, exitAt.Sub(firstAccept), inside, tc.wantInside)
		}
	}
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
	server := &stalledPostgres{listener: listener}
	var (
		mu    sync.Mutex
		conns []net.Conn
	)
	t.Cleanup(func() {
		_ = listener.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range conns {
			_ = conn.Close()
		}
	})
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			server.firstAccept.CompareAndSwap(0, time.Now().UnixNano())
			// Hold the connection open and never reply.
			mu.Lock()
			conns = append(conns, conn)
			mu.Unlock()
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
