// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// startExecFixture starts an exec in the guest that listens on socketPath. It
// returns the PIDs of the exec worker and of its sleeping child.
func startExecFixture(t *testing.T, sandboxID, socketPath, fixtureDir string) (worker, child int) {
	t.Helper()
	// Give the sleeper a unique duration argument so fallback cleanup can
	// identify it by command line even if the shell already exited. Do not use
	// a uniquely named symlink to sleep instead: where sleep is a multicall
	// binary (uutils coreutils on Ubuntu 26.04), it dispatches on argv[0], and
	// an unknown name exits at once. Remove this note if the fixture stops
	// running a multicall-capable utility.
	sleepSeconds := strconv.Itoa(200000 + int(time.Now().UnixNano()%700000))
	marker := filepath.Join(fixtureDir, "exec-pids")
	readPIDs := func() (int, int, error) {
		data, err := os.ReadFile(marker)
		if err != nil {
			return 0, 0, err
		}
		var worker, child int
		_, err = fmt.Sscanf(string(data), "%d %d\n", &worker, &child)
		return worker, child, err
	}
	t.Cleanup(func() {
		worker, child, err := readPIDs()
		if err != nil {
			return
		}
		for _, pid := range []int{child, worker} {
			if pid > 1 && strings.Contains(processField(pid, "command"), sleepSeconds) {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})

	const script = `/bin/sleep "$1" &
printf '%s %s\n' "$$" "$!" > "$2"
wait`
	var dialer net.Dialer
	client := guestclient.New(func(ctx context.Context) (net.Conn, error) {
		return dialer.DialContext(ctx, "unix", socketPath)
	})
	t.Cleanup(client.Close)
	ctx, cancel := context.WithTimeout(t.Context(), binaryAgentTimeout)
	t.Cleanup(cancel)
	stream := client.Serve(ctx)
	t.Cleanup(func() { _ = stream.CloseResponse() })
	execID, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	req := &ownsandv1.ExecRequest{
		OrganizationId: "0192f4b6-7c3a-7def-8abc-0123456789ab",
		SandboxId:      sandboxID,
		ExecId:         execID,
		Command:        []string{"/bin/sh", "-c", script, "fixture-exec", sleepSeconds, marker},
		BindingSalt:    make([]byte, 32),
	}
	if err := stream.Send(&ownsandv1.ServeRequest{Frame: datapath.MustNewFrame(1, sandboxID, req)}); err != nil {
		t.Fatal(err)
	}
	for ctx.Err() == nil {
		worker, child, err := readPIDs()
		if err == nil && worker > 1 && child > 1 {
			return worker, child
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("exec worker did not record its PID and child PID")
	return 0, 0
}

func runBinarySandboxCommand(t *testing.T, cp *testcp.Server, cmd *ownsandv1.AgentCommand, want ownsandv1.SandboxState) {
	t.Helper()
	cmd.CommandId, _ = uuidv7.NewString()
	if !cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Command{Command: cmd}}) {
		t.Fatal("send lifecycle command: agent channel is closed")
	}
	res := cp.CommandResult(binaryAgentTimeout, cmd.CommandId)
	if res.GetError() != nil || res.GetSandbox().GetSandbox().GetState() != want {
		t.Fatalf("%T result = %v; want %s", cmd.GetCommand(), res, want)
	}
}

func processField(pid int, field string) string {
	out, _ := exec.Command("ps", "-ww", "-o", field+"=", "-p", strconv.Itoa(pid)).Output()
	return strings.TrimSpace(string(out))
}

func waitFixtureState(t *testing.T, pid int, stopped bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var state string
	for time.Now().Before(deadline) {
		state = processField(pid, "stat")
		if state != "" && !strings.HasPrefix(state, "Z") && strings.HasPrefix(state, "T") == stopped {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("fixture process %d state %q; want stopped=%t", pid, state, stopped)
}

func waitFixtureReaped(t *testing.T, deadline time.Time, pids ...int) {
	t.Helper()
	for _, pid := range pids {
		for {
			err := syscall.Kill(pid, 0)
			if errors.Is(err, syscall.ESRCH) {
				break
			}
			if err != nil || !time.Now().Before(deadline) {
				t.Fatalf("fixture process %d was not reaped: state %q, probe %v", pid, processField(pid, "stat"), err)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}
