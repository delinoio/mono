// SPDX-License-Identifier: FSL-1.1-ALv2

package netpolicy

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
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

func TestRefreshCommandBoundsPipeDrain(t *testing.T) {
	dir := t.TempDir()
	holderPIDFile := filepath.Join(dir, "holder.pid")
	t.Setenv("PATH", dir)
	t.Setenv("REFRESH_HOLDER_PID", holderPIDFile)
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

// reapRefreshHolder kills the background holder that the pipe drain shim
// leaves behind and waits until it is gone, so no fixture process outlives the
// test whether it passed or failed.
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
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		t.Errorf("kill holder %d: %v", pid, err)
		return
	}
	deadline := time.Now().Add(5 * time.Second)
	for !refreshProcessGone(pid) {
		if time.Now().After(deadline) {
			t.Errorf("holder %d outlived the test", pid)
			return
		}
		time.Sleep(time.Millisecond)
	}
}

// refreshProcessGone reports whether the process no longer exists or is only a
// zombie that waits for its reaper.
func refreshProcessGone(pid int) bool {
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return true
	}
	// The state field follows the parenthesized command name.
	end := strings.LastIndexByte(string(stat), ')')
	fields := strings.Fields(string(stat)[end+1:])
	return len(fields) > 0 && fields[0] == "Z"
}
