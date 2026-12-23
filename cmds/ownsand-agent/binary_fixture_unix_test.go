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
			osFixtureEnv.killFixtureIfMatches(pid, sleepSeconds)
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

// fixtureWaitBudget is the shared budget of one fixture state wait.
const fixtureWaitBudget = 5 * time.Second

// fixtureProbeBudget bounds a single process probe outside a wait, such as the
// lookups of the cleanup functions and the fixture assertions.
const fixtureProbeBudget = 5 * time.Second

// fixturePollInterval is the pause between two probes of one wait. A wait caps
// the pause by the time left to its deadline.
const fixturePollInterval = 20 * time.Millisecond

// fixtureProbeFunc reports one ps field of a process. It must return when ctx
// ends.
type fixtureProbeFunc func(ctx context.Context, pid int, field string) (string, error)

// fixtureEnv holds the operating-system access of the fixture waits. The
// production value runs ps and the real clock; the unit tests replace it with a
// fake probe and a fake clock so that they start no process.
type fixtureEnv struct {
	probe  fixtureProbeFunc
	signal func(pid int, sig syscall.Signal) error
	now    func() time.Time
	sleep  func(d time.Duration)
}

var osFixtureEnv = fixtureEnv{
	probe:  psProbe,
	signal: syscall.Kill,
	now:    time.Now,
	sleep:  time.Sleep,
}

// fixtureProbeWaitDelay bounds how long a probe waits for the output pipes
// after ps exits or ctx ends. Without it, a descendant of ps that still holds a
// pipe delays the probe past its deadline.
const fixtureProbeWaitDelay = 500 * time.Millisecond

// psProbe runs ps for one field of one process. It kills ps when ctx ends.
func psProbe(ctx context.Context, pid int, field string) (string, error) {
	return commandProbe(ctx, "ps", "-ww", "-o", field+"=", "-p", strconv.Itoa(pid))
}

// commandProbe runs one probe command and returns its trimmed output. An
// incomplete observation, including exec.ErrWaitDelay for a pipe that stayed
// open, returns the error without the partial output.
func commandProbe(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = fixtureProbeWaitDelay
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// processField returns one ps field of a process, or "" when the process is
// gone, the probe fails or the probe does not finish within fixtureProbeBudget.
func processField(pid int, field string) string {
	value, _ := osFixtureEnv.boundedField(pid, field, fixtureProbeBudget)
	return value
}

// boundedField probes one field and cancels the probe after budget.
func (e fixtureEnv) boundedField(pid int, field string, budget time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	return e.probe(ctx, pid, field)
}

// killFixtureIfMatches kills pid only when its ps command line, probed within
// fixtureProbeBudget, contains identity. It does nothing when the probe fails,
// times out or returns another identity, so a reused PID is never killed.
func (e fixtureEnv) killFixtureIfMatches(pid int, identity string) {
	if pid <= 1 || identity == "" {
		return
	}
	command, err := e.boundedField(pid, "command", fixtureProbeBudget)
	if err != nil || !strings.Contains(command, identity) {
		return
	}
	_ = e.signal(pid, syscall.SIGKILL)
}

// waitState waits until the process is stopped or running, as stopped says.
// The probes share the wait's deadline: each probe is cancelled at the
// deadline, and a response that arrives at or after the deadline never passes.
// An empty state (a vanished process) and a zombie are not eligible.
func (e fixtureEnv) waitState(pid int, stopped bool, budget time.Duration) error {
	deadline := e.now().Add(budget)
	last := "no probe finished"
	for {
		if !e.now().Before(deadline) {
			return fmt.Errorf("fixture process %d state timed out after %s: %s; want stopped=%t", pid, budget, last, stopped)
		}
		ctx, cancel := context.WithDeadline(context.Background(), deadline)
		state, err := e.probe(ctx, pid, "stat")
		cancel()
		if !e.now().Before(deadline) {
			last = fmt.Sprintf("late response %q (error %v) at or after the deadline", state, err)
			continue
		}
		last = fmt.Sprintf("last state %q (error %v)", state, err)
		if err == nil && state != "" && !strings.HasPrefix(state, "Z") && strings.HasPrefix(state, "T") == stopped {
			return nil
		}
		e.sleep(min(fixturePollInterval, deadline.Sub(e.now())))
	}
}

// waitReaped waits until every pid is gone, with one deadline for all of them.
// A PID that is first seen gone after the deadline does not pass: a diagnostic
// probe can return late, and a later PID gets no time of its own. While a PID is
// alive, each iteration records its ps state as diagnostics. After the deadline
// it starts no probe: the error names the pending PID with the last diagnostics
// recorded.
func (e fixtureEnv) waitReaped(deadline time.Time, pids ...int) error {
	for _, pid := range pids {
		last := "no probe finished"
		for {
			// Signal 0 cannot block, so it may run once at the deadline.
			err := e.signal(pid, 0)
			gone := errors.Is(err, syscall.ESRCH)
			if gone && !e.now().After(deadline) {
				break
			}
			if !gone && err != nil {
				return fmt.Errorf("fixture process %d was not reaped: probe %v; %s", pid, err, last)
			}
			// A late ESRCH times out like a process that is still alive.
			if gone || !e.now().Before(deadline) {
				return fmt.Errorf("fixture process %d was not reaped before the deadline: %s", pid, last)
			}
			ctx, cancel := context.WithDeadline(context.Background(), deadline)
			state, probeErr := e.probe(ctx, pid, "stat")
			cancel()
			last = fmt.Sprintf("last state %q (error %v)", state, probeErr)
			if !e.now().Before(deadline) {
				last = fmt.Sprintf("late response %q (error %v) at or after the deadline", state, probeErr)
				continue
			}
			e.sleep(min(fixturePollInterval, deadline.Sub(e.now())))
		}
	}
	return nil
}

func waitFixtureState(t *testing.T, pid int, stopped bool) {
	t.Helper()
	if err := osFixtureEnv.waitState(pid, stopped, fixtureWaitBudget); err != nil {
		t.Fatal(err)
	}
}

func waitFixtureReaped(t *testing.T, deadline time.Time, pids ...int) {
	t.Helper()
	if err := osFixtureEnv.waitReaped(deadline, pids...); err != nil {
		t.Fatal(err)
	}
}
