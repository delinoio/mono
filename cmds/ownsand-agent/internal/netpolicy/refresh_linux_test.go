// SPDX-License-Identifier: FSL-1.1-ALv2

package netpolicy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestRunCancelsRefreshCommands(t *testing.T) {
	for _, phase := range []string{"route", "table probe", "rule apply"} {
		t.Run(phase, func(t *testing.T) {
			m, h := newFakeManager(t)
			applied, _ := useRealRefresh(m)
			mustAttach(t, m, "sandbox-a")
			initialRules := m.rules
			m.interval = time.Millisecond

			command := "nft"
			switch phase {
			case "route":
				command = "ip"
				m.hostRoutes = hostRoutes
			case "table probe":
				m.tableState = probeNftTable
			case "rule apply":
				m.hostRoutes = func(context.Context) ([]Route, []netip.Prefix, error) {
					return nil, []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24")}, nil
				}
				m.applyRules = applyNftRules
			}
			dir := t.TempDir()
			started := filepath.Join(dir, "started")
			release := filepath.Join(dir, "release")
			t.Setenv("PATH", dir)
			t.Setenv("REFRESH_STARTED", started)
			t.Setenv("REFRESH_RELEASE", release)
			writeRefreshShim(t, dir, command, `
echo "$$" > "$REFRESH_STARTED"
while [ ! -e "$REFRESH_RELEASE" ]; do /bin/sleep 0.05; done
`)
			ctx, cancel := context.WithCancel(t.Context())
			waitRun := startGatedWorker(t, func() {
				cancel()
				if err := os.WriteFile(release, nil, 0o600); err != nil {
					t.Error(err)
				}
			}, "canceled Run", func() error {
				m.Run(ctx)
				return nil
			})
			pid := waitForRefreshPID(t, started)
			cancel()
			_ = waitRun()

			if _, err := os.Stat(filepath.Join("/proc", pid)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("command %s was not reaped: %v", pid, err)
			}
			if strings.Contains(h.log(), "network policy refresh failed") {
				t.Fatal("worker logged normal shutdown as a refresh failure")
			}
			switch phase {
			case "rule apply":
				if m.rules != "" {
					t.Fatal("canceled apply left the rules cache valid")
				}
				useRealRefresh(m)
				if err := m.Refresh(); err != nil || m.rules != initialRules {
					t.Fatalf("direct refresh after canceled apply did not restore the rules: %v", err)
				}
			default:
				if len(applied()) != 1 || m.rules != initialRules {
					t.Fatal("canceled refresh changed the last successfully applied rules")
				}
			}
		})
	}
}

func TestRunCancelsRefreshWaitingForDirectApply(t *testing.T) {
	t.Parallel()
	m, _ := newFakeManager(t)
	useRealRefresh(m)
	mustAttach(t, m, "sandbox-a")
	m.interval = time.Millisecond
	m.hostRoutes = func(context.Context) ([]Route, []netip.Prefix, error) {
		return nil, []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24")}, nil
	}

	applying := make(chan struct{})
	release := make(chan struct{})
	open := onceFunc(release)
	m.applyRules = func(context.Context, string) error {
		close(applying)
		<-release
		return nil
	}
	waiting := make(chan struct{})
	markWaiting := onceFunc(waiting)
	m.beforeRefreshLock = func() {
		select {
		case <-applying:
			markWaiting()
		default:
		}
	}
	waitDirect := startGatedWorker(t, open, "direct refresh", m.Refresh)
	waitFor(t, applying, "direct apply")

	ctx, cancel := context.WithCancel(t.Context())
	waitRun := startGatedWorker(t, func() {
		cancel()
		open()
	}, "canceled Run", func() error {
		m.Run(ctx)
		return nil
	})
	waitFor(t, waiting, "periodic refresh at the gate")
	cancel()
	_ = waitRun()
	open()
	if err := waitDirect(); err != nil {
		t.Fatalf("direct refresh failed: %v", err)
	}
}

// refreshHolderEnv names the file in which the pipe drain shim records the PID
// of its background holder. The holder inherits the variable, which proves
// that a process with the recorded PID is that holder.
const refreshHolderEnv = "REFRESH_HOLDER_PID"

func TestRefreshCommandBoundsPipeDrain(t *testing.T) {
	dir := t.TempDir()
	holderPIDFile := filepath.Join(dir, "holder.pid")
	t.Setenv("PATH", dir)
	t.Setenv(refreshHolderEnv, holderPIDFile)
	// The shim leaves a background holder that inherits the stderr pipe and
	// records its PID before the shim exits, so the cleanup below can end it.
	writeRefreshShim(t, dir, "nft", `
/bin/sleep 6 &
echo "$!" > "$REFRESH_HOLDER_PID"
exit 0
`)
	t.Cleanup(func() { reapRefreshHolder(t, holderPIDFile) })
	if err := applyNftRules(t.Context(), ""); !errors.Is(err, exec.ErrWaitDelay) {
		t.Fatalf("apply returned %v, want %v", err, exec.ErrWaitDelay)
	}
}

func writeRefreshShim(t *testing.T, dir, name, script string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func waitForRefreshPID(t *testing.T, started string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		pid, err := os.ReadFile(started)
		if pid := strings.TrimSpace(string(pid)); err == nil && pid != "" {
			return pid
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the command to start")
		}
		time.Sleep(time.Millisecond)
	}
}

// refreshHolderOutcome is what killRefreshHolder found at the recorded PID.
type refreshHolderOutcome int

const (
	// refreshHolderExited means that no running process has the PID.
	refreshHolderExited refreshHolderOutcome = iota
	// refreshHolderReused means that another process has the PID. It gets no
	// signal.
	refreshHolderReused
	// refreshHolderKilled means that the holder ran and was killed.
	refreshHolderKilled
)

// reapRefreshHolder ends the background holder that the pipe drain shim
// leaves behind, so no fixture process outlives the test whether it passed or
// failed.
func reapRefreshHolder(t *testing.T, pidFile string) {
	t.Helper()
	raw, err := os.ReadFile(pidFile)
	if errors.Is(err, os.ErrNotExist) {
		return // The shim never started the holder.
	}
	if err != nil {
		t.Errorf("read holder PID: %v", err)
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		t.Errorf("invalid holder PID %q: %v", raw, err)
		return
	}
	outcome, err := killRefreshHolder(pid, pidFile)
	if err != nil {
		t.Errorf("end holder %d: %v", pid, err)
	}
	t.Logf("holder %d cleanup outcome %d", pid, outcome)
}

// killRefreshHolder kills the process pid only if it is the holder that
// recorded its PID in pidFile, and waits until it ended. The holder can have
// ended and been reaped before the cleanup, and the system can have given its
// PID to another process.
func killRefreshHolder(pid int, pidFile string) (refreshHolderOutcome, error) {
	// The descriptor stays bound to the process that has the PID now, so the
	// signal below cannot reach a later owner of the PID.
	fd, err := unix.PidfdOpen(pid, 0)
	if errors.Is(err, unix.ESRCH) {
		return refreshHolderExited, nil
	}
	if err != nil {
		return refreshHolderExited, fmt.Errorf("pidfd_open: %w", err)
	}
	defer unix.Close(fd)
	env, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "environ"))
	switch {
	case errors.Is(err, os.ErrNotExist), errors.Is(err, unix.ESRCH):
		return refreshHolderExited, nil
	case errors.Is(err, os.ErrPermission):
		// The holder runs as the test user, so its environment is readable.
		return refreshHolderReused, nil
	case err != nil:
		return refreshHolderExited, fmt.Errorf("read environment: %w", err)
	}
	if !slices.Contains(strings.Split(string(env), "\x00"), refreshHolderEnv+"="+pidFile) {
		return refreshHolderReused, nil
	}
	if err := unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0); err != nil {
		if errors.Is(err, unix.ESRCH) {
			return refreshHolderExited, nil
		}
		return refreshHolderExited, fmt.Errorf("kill: %w", err)
	}
	// The descriptor becomes readable when the process ends.
	deadline := time.Now().Add(5 * time.Second)
	for {
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		n, err := unix.Poll(fds, int(max(time.Until(deadline), 0).Milliseconds()))
		switch {
		case errors.Is(err, unix.EINTR):
		case err != nil:
			return refreshHolderKilled, fmt.Errorf("wait for the exit: %w", err)
		case n > 0:
			return refreshHolderKilled, nil
		default:
			return refreshHolderKilled, errors.New("it outlived the test")
		}
	}
}

// refreshStandIn is a process that echoes one line from its input and ends.
type refreshStandIn struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
}

// startRefreshStandIn starts a stand-in process with env added to its
// environment. It returns after the process runs its script.
func startRefreshStandIn(t *testing.T, env ...string) *refreshStandIn {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", `echo ready; read -r line; echo "$line"`)
	cmd.Env = append(os.Environ(), env...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	p := &refreshStandIn{cmd: cmd, stdin: stdin, stdout: bufio.NewReader(stdout)}
	p.expect(t, "ready")
	return p
}

func (p *refreshStandIn) expect(t *testing.T, want string) {
	t.Helper()
	line, err := p.stdout.ReadString('\n')
	if err != nil || line != want+"\n" {
		t.Fatalf("stand-in output %q, %v, want %q", line, err, want)
	}
}

// finish lets the stand-in end by itself, which fails if it got a signal.
func (p *refreshStandIn) finish(t *testing.T) {
	t.Helper()
	if _, err := io.WriteString(p.stdin, "alive\n"); err != nil {
		t.Fatal(err)
	}
	p.expect(t, "alive")
	if err := p.cmd.Wait(); err != nil {
		t.Fatalf("stand-in ended with %v", err)
	}
}

func TestKillRefreshHolderSignalsOnlyItsHolder(t *testing.T) {
	t.Parallel()
	pidFile := filepath.Join(t.TempDir(), "holder.pid")
	marker := refreshHolderEnv + "=" + pidFile
	kill := func(t *testing.T, pid int, want refreshHolderOutcome) {
		t.Helper()
		got, err := killRefreshHolder(pid, pidFile)
		if err != nil || got != want {
			t.Fatalf("killRefreshHolder = %d, %v, want %d", got, err, want)
		}
	}

	t.Run("live holder", func(t *testing.T) {
		holder := startRefreshStandIn(t, marker)
		kill(t, holder.cmd.Process.Pid, refreshHolderKilled)
		var exit *exec.ExitError
		if err := holder.cmd.Wait(); !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
			t.Fatalf("holder ended with %v, want SIGKILL", err)
		}
	})
	t.Run("expired holder", func(t *testing.T) {
		holder := startRefreshStandIn(t, marker)
		holder.finish(t)
		kill(t, holder.cmd.Process.Pid, refreshHolderExited)
	})
	// A process without the marker of this fixture stands for a process that
	// got the PID of the holder.
	t.Run("reused PID", func(t *testing.T) {
		other := startRefreshStandIn(t, marker+".other")
		kill(t, other.cmd.Process.Pid, refreshHolderReused)
		other.finish(t)
	})
}
