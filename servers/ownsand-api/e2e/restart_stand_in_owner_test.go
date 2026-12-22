// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"context"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"
)

// Environment of the owner scenario of TestRestartStandInStopsWhenOwnerIsKilled.
const (
	envStandInOwnerAddr = "OWNSAND_E2E_STAND_IN_OWNER_ADDR"
	// standInReleaseBudget bounds the wait for the stand-in to release its
	// listener after its owner was killed.
	standInReleaseBudget = 10 * time.Second
)

// TestRestartStandInStopsWhenOwnerIsKilled requires that the serving stand-in
// stops and releases its listener when the diagnostic subprocess that
// launched it is killed while it still waits for readiness. The kill is what
// exec.CommandContext does when the 30-second deadline of
// TestLifecycleHyperVRestartDiagnostics expires before the subprocess can
// run its test cleanup, which would stop the stand-in.
func TestRestartStandInStopsWhenOwnerIsKilled(t *testing.T) {
	t.Parallel()
	if addr := os.Getenv(envStandInOwnerAddr); addr != "" {
		// Owner scenario, run in the subprocess. The stand-in listens on
		// addr, but the poll expects it on another address, so the
		// restart keeps polling until the budget ends or this process dies.
		bins, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		s := &stack{t: t, logs: &logSink{}, bins: bins}
		s.apiURL = "http://" + freeTCPPort(t)
		s.apiEnv = []string{"ADDR=" + addr, envRestartStandIn + "=serve"}
		s.restartAPI(t)
		return
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bins := t.TempDir()
	copyRestartStandIn(t, bins, "ownsand-api")
	addr := freeTCPPort(t)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestRestartStandInStopsWhenOwnerIsKilled$")
	cmd.Dir = bins
	cmd.Env = append(cmd.Environ(), envStandInOwnerAddr+"="+addr)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(waited)
	}()
	defer func() {
		cancel()
		<-waited
	}()

	// The stand-in listens while its owner polls for readiness.
	listening := false
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); {
		select {
		case <-waited:
			t.Fatal("the owner exited before the stand-in listened")
		default:
		}
		if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
			_ = c.Close()
			listening = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !listening {
		t.Fatalf("the stand-in did not listen on %s", addr)
	}
	select {
	case <-waited:
		t.Fatal("the owner exited although the stand-in is not ready")
	default:
	}

	cancel()
	<-waited
	released := false
	for deadline := time.Now().Add(standInReleaseBudget); time.Now().Before(deadline); {
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			released = true
			break
		}
		_ = c.Close()
		time.Sleep(50 * time.Millisecond)
	}
	if !released {
		t.Fatalf("the stand-in still listens on %s %s after its owner was killed", addr, standInReleaseBudget)
	}
}
