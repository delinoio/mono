// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/config"
)

// blackholeAddr is in the TEST-NET-1 range of RFC 5737, which is not routed.
// A connect to it normally never completes the TCP handshake, so the dial
// itself blocks without any server that accepts the connection.
const blackholeAddr = "192.0.2.1:5432"

// TestMainExitsPromptlyWhenSignalledDuringBlackholedDial re-executes the test
// binary as the real process against an address that never answers the TCP
// handshake. A positive pool_min_conns starts a background dial that blocks
// before any socket is established, so the handshake cut does not apply. A
// signal during startup must still end the process with status 0 well before
// connect_timeout.
func TestMainExitsPromptlyWhenSignalledDuringBlackholedDial(t *testing.T) {
	const childEnv = "ACCOUNTS_API_TEST_BLACKHOLED_DIAL"
	if os.Getenv(childEnv) == "1" {
		main()
		os.Exit(0)
	}
	if runtime.GOOS == "windows" {
		t.Skip("sending SIGTERM to a subprocess requires POSIX signals")
	}
	// Some environments reject the connect at once (no route, firewall
	// reject). Skip there, because the dial would not stay in flight.
	probeCtx, cancelProbe := context.WithTimeout(context.Background(), time.Second)
	defer cancelProbe()
	probeStart := time.Now()
	if conn, err := (&net.Dialer{}).DialContext(probeCtx, "tcp", blackholeAddr); err == nil {
		_ = conn.Close()
		t.Skip("the test address accepted a connection")
	} else if time.Since(probeStart) < 900*time.Millisecond {
		t.Skipf("the test address is rejected at once, not blackholed: %v", err)
	}

	const connectTimeoutSeconds = 20
	url := "postgres://user@" + blackholeAddr +
		"/none?sslmode=disable&connect_timeout=20&pool_min_conns=1&pool_max_conns=2"
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(executable, "-test.run=^TestMainExitsPromptlyWhenSignalledDuringBlackholedDial$")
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

	// Give the child time to start its pool and the background dial. The dial
	// has no accept side to observe, so wait a fixed, short time.
	time.Sleep(2 * time.Second)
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
	t.Logf("child exited %v after SIGTERM", time.Since(start))
	logs := output.String()
	if status := cmd.ProcessState.ExitCode(); status != 0 {
		t.Errorf("exit status = %d, want 0; output: %s", status, logs)
	}
	for _, event := range []string{"server_started", "server_exited"} {
		if strings.Contains(logs, `"msg":"`+event+`"`) {
			t.Errorf("child logged %s: %s", event, logs)
		}
	}
}
