// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/config"
	"github.com/delinoio/mono/servers/accounts-api/internal/db"
)

// blackholeAddr is in the TEST-NET-1 range of RFC 5737. The held dial never
// opens a socket, so no packet goes to it.
const blackholeAddr = "192.0.2.1:5432"

// The child writes these lines to stderr when a dial of its pool enters the
// hold and when the pool cancels that dial.
const (
	heldDialEntered  = "test_held_dial_entered"
	heldDialCanceled = "test_held_dial_canceled"
)

// holdChildDials makes run open its pool with a dial that stays in flight,
// like a connect that never completes the TCP handshake, until the pool
// cancels it. Only the re-executed child calls it.
func holdChildDials() {
	openDatabase = func(ctx context.Context, url, directURL string) (*db.DB, error) {
		return db.OpenWithDial(ctx, url, directURL, func(ctx context.Context, _, _ string) (net.Conn, error) {
			fmt.Fprintln(os.Stderr, heldDialEntered)
			<-ctx.Done()
			fmt.Fprintln(os.Stderr, heldDialCanceled)
			return nil, ctx.Err()
		})
	}
}

// awaitHeldDials is the readiness check of the child. It waits until want
// dials have entered the hold, and returns an error when the child exits or
// limit passes first. exited must be closed when the child has exited.
func awaitHeldDials(exited <-chan struct{}, output *syncBuffer, want int, limit time.Duration) error {
	deadline := time.After(limit)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		got := strings.Count(output.String(), heldDialEntered)
		if got >= want {
			return nil
		}
		select {
		case <-exited:
			return fmt.Errorf("child exited with %d of %d dials held", got, want)
		case <-deadline:
			return fmt.Errorf("%d of %d dials held after %v", got, want, limit)
		case <-ticker.C:
		}
	}
}

// TestMainExitsPromptlyWhenSignalledDuringBlackholedDial re-executes the test
// binary as the real process with a dial that never completes. A positive
// pool_min_conns starts a background dial that blocks before any socket is
// established, so the handshake cut does not apply. A signal during startup
// must still end the process with status 0 well before connect_timeout.
//
// With pool_min_conns=1, two dials are held during startup: the background
// one of the pool and the one that the migration needs for its first
// connection. The signal is sent only after both are observed. Without the
// background dial only the migration's dial is held, which the readiness
// check must reject.
func TestMainExitsPromptlyWhenSignalledDuringBlackholedDial(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openDatabase.
	const childEnv = "ACCOUNTS_API_TEST_BLACKHOLED_DIAL"
	if os.Getenv(childEnv) == "1" {
		holdChildDials()
		main()
		os.Exit(0)
	}
	if runtime.GOOS == "windows" {
		t.Skip("sending SIGTERM to a subprocess requires POSIX signals")
	}

	const (
		wantHeldDials = 2
		// readyLimit only has to exceed the startup of the child on a loaded
		// runner.
		readyLimit = 30 * time.Second
		// exitLimit is far below connect_timeout, so only the cancellation
		// by the shutdown can end the held dials in time.
		exitLimit = 10 * time.Second
	)
	startChild := func(t *testing.T, poolMinConns int) (*exec.Cmd, <-chan struct{}, *syncBuffer) {
		t.Helper()
		executable, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(executable, "-test.run=^TestMainExitsPromptlyWhenSignalledDuringBlackholedDial$")
		env := runEnv("127.0.0.1:0")
		env["DATABASE_URL"] = fmt.Sprintf(
			"postgres://user@%s/none?sslmode=disable&connect_timeout=300&pool_min_conns=%d&pool_max_conns=2",
			blackholeAddr, poolMinConns)
		env["RUN_MIGRATIONS"] = "true"
		env[config.EnvLogLevel] = "info"
		env[childEnv] = "1"
		cmd.Env = make([]string, 0, len(env))
		for name, value := range env {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
		output := &syncBuffer{}
		cmd.Stdout, cmd.Stderr = output, output
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		exited := make(chan struct{})
		go func() {
			// The exit status is read from cmd.ProcessState.
			_ = cmd.Wait()
			close(exited)
		}()
		t.Cleanup(func() {
			_ = cmd.Process.Kill()
			<-exited
		})
		return cmd, exited, output
	}

	t.Run("pending background dial", func(t *testing.T) {
		cmd, exited, output := startChild(t, 1)
		if err := awaitHeldDials(exited, output, wantHeldDials, readyLimit); err != nil {
			t.Fatalf("readiness: %v; output: %s", err, output.String())
		}

		start := time.Now()
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		select {
		case <-exited:
		case <-time.After(exitLimit):
			t.Fatalf("child still running %v after SIGTERM, want an exit before connect_timeout; output: %s",
				time.Since(start), output.String())
		}
		t.Logf("child exited %v after SIGTERM", time.Since(start))
		logs := output.String()
		if status := cmd.ProcessState.ExitCode(); status != 0 {
			t.Errorf("exit status = %d, want 0; output: %s", status, logs)
		}
		if got := strings.Count(logs, heldDialCanceled); got != wantHeldDials {
			t.Errorf("canceled dials = %d, want %d; output: %s", got, wantHeldDials, logs)
		}
		for _, event := range []string{"server_started", "server_exited"} {
			if strings.Contains(logs, `"msg":"`+event+`"`) {
				t.Errorf("child logged %s: %s", event, logs)
			}
		}
	})

	t.Run("skipped background dial fails readiness", func(t *testing.T) {
		_, exited, output := startChild(t, 0)
		// First wait for the migration's dial, so the failure below cannot
		// come from a child that is still starting.
		if err := awaitHeldDials(exited, output, 1, readyLimit); err != nil {
			t.Fatalf("readiness: %v; output: %s", err, output.String())
		}
		// The pool would start a background dial before the migration runs,
		// so a short wait is enough.
		if err := awaitHeldDials(exited, output, wantHeldDials, 2*time.Second); err == nil {
			t.Fatalf("readiness passed without the background dial; output: %s", output.String())
		}
	})
}
