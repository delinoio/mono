// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/config"
)

// TestMainExitsPromptlyWhenSignalledDuringStalledPreconnect re-executes the
// test binary as the real process against a TCP server that accepts
// connections and never replies. A positive pool_min_conns starts background
// connection attempts that block in the startup handshake until
// connect_timeout. A signal during startup must still end the process with
// status 0 well before that timeout, and without server_started.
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
	for _, tc := range []struct {
		name     string
		minConns string
	}{
		{name: "positive pool minimum", minConns: "1"},
		{name: "zero pool minimum", minConns: "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			var accepted atomic.Int32
			go func() {
				for {
					conn, err := listener.Accept()
					if err != nil {
						return
					}
					accepted.Add(1)
					// Hold the connection open and never reply.
					defer conn.Close()
				}
			}()

			url := "postgres://user@" + listener.Addr().String() +
				"/none?sslmode=disable&connect_timeout=20&pool_min_conns=" + tc.minConns + "&pool_max_conns=2"
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(executable, "-test.run=^TestMainExitsPromptlyWhenSignalledDuringStalledPreconnect$")
			env := runEnv("127.0.0.1:0")
			env["DATABASE_URL"] = url
			env["RUN_MIGRATIONS"] = "true"
			env[config.EnvLogLevel] = "info"
			env[childEnv] = "1"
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

			deadline := time.Now().Add(10 * time.Second)
			for accepted.Load() == 0 {
				if time.Now().After(deadline) {
					t.Fatalf("child never dialed the stalled server; output: %s", output.String())
				}
				time.Sleep(10 * time.Millisecond)
			}
			start := time.Now()
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			select {
			case <-exited:
			case <-time.After(connectTimeoutSeconds * time.Second / 2):
				t.Fatalf("child still running %v after SIGTERM, want an exit before connect_timeout; output: %s",
					time.Since(start), output.String())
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
