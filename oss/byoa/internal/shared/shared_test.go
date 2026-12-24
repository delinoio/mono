// SPDX-License-Identifier: Apache-2.0

package shared

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/delinoio/mono/oss/byoa/internal/agenttest"
	"github.com/delinoio/mono/oss/byoa/internal/install"
	"github.com/delinoio/mono/oss/byoa/internal/process"
	"github.com/delinoio/mono/oss/byoa/internal/rpc"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

func TestMain(m *testing.M) {
	agenttest.Main(m, func(c *agenttest.Conn) {
		for {
			request, ok := c.Read()
			if !ok {
				if c.Scenario == "stubborn" {
					time.Sleep(time.Hour)
				}
				return
			}
			switch request["method"] {
			case "pid":
				c.Reply(request, os.Getpid())
			case "exit":
				os.Exit(3)
			}
		}
	})
}

type ignore struct{}

func (ignore) Notify(string, json.RawMessage) {}
func (ignore) Request(*rpc.Request)           {}

func newPool(t *testing.T, scenario string, idle time.Duration) (*Pool[*rpc.Conn], *agenttest.Agent) {
	t.Helper()
	fake := agenttest.Install(t, scenario, "1.2.3")
	pool := New(Config[*rpc.Conn]{
		Finder: &install.Finder{Command: "fake", Selected: fake.Path, MinimumVersion: "1.0.0"},
		Args:   []string{"server"},
		Connect: func(_ context.Context, p *process.Process) (*rpc.Conn, error) {
			if scenario == "bad handshake" {
				return nil, io.ErrUnexpectedEOF
			}
			return rpc.New(p.Stdout, p.Stdin, ignore{}), nil
		},
		Logger:      slog.New(slog.DiscardHandler),
		IdleTimeout: idle,
	})
	t.Cleanup(pool.Close)
	return pool, fake
}

func acquire(t *testing.T, pool *Pool[*rpc.Conn], fresh bool) (*Lease[*rpc.Conn], int) {
	t.Helper()
	lease, err := pool.Acquire(t.Context(), fresh)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	if err := lease.Client.Call(t.Context(), "pid", nil, &pid); err != nil {
		t.Fatal(err)
	}
	return lease, pid
}

func TestUsersShareOneProcess(t *testing.T) {
	pool, fake := newPool(t, "normal", 0)
	first, pid := acquire(t, pool, false)
	second, other := acquire(t, pool, true)
	if pid != other {
		t.Error("a process with an active user was replaced")
	}
	first.Release()
	first.Release()
	third, other := acquire(t, pool, true)
	if pid != other {
		t.Error("a second Release counted twice")
	}
	second.Release()
	third.Release()
	reused, other := acquire(t, pool, false)
	if pid != other {
		t.Error("an idle process was not used again")
	}
	reused.Release()
	replaced, other := acquire(t, pool, true)
	defer replaced.Release()
	if pid == other {
		t.Error("an idle process was not replaced")
	}
	// The earlier process ended before the new one started.
	if got := fake.Log(t, ""); !slices.Equal(got, []string{"start server", "end", "start server"}) {
		t.Errorf("log %q", got)
	}
}

func TestIdleProcessStops(t *testing.T) {
	pool, _ := newPool(t, "normal", 50*time.Millisecond)
	lease, _ := acquire(t, pool, false)
	time.Sleep(150 * time.Millisecond)
	select {
	case <-lease.Process.Exited():
		t.Fatal("a process with a user stopped")
	default:
	}
	lease.Release()
	select {
	case <-lease.Process.Exited():
	case <-time.After(agenttest.Timeout):
		t.Fatal("the idle process still runs")
	}
}

func TestEndedProcessIsNotUsedAgain(t *testing.T) {
	pool, _ := newPool(t, "normal", 0)
	lease, pid := acquire(t, pool, false)
	if err := lease.Client.Call(t.Context(), "exit", nil, nil); !errors.Is(err, rpc.ErrClosed) {
		t.Fatalf("call of an ended process: %v", err)
	}
	next, other := acquire(t, pool, false)
	defer next.Release()
	if pid == other {
		t.Error("the ended process was used again")
	}
	lease.Release()
}

func TestStopKillsAProgramThatStaysOpen(t *testing.T) {
	pool, _ := newPool(t, "stubborn", 0)
	lease, _ := acquire(t, pool, false)
	begin := time.Now()
	lease.Abandon(process.StopCancelTimeout)
	if waited := time.Since(begin); waited < process.StopTimeout || waited > process.StopTimeout+agenttest.Timeout {
		t.Errorf("the kill came after %v", waited)
	}
	select {
	case <-lease.Process.Exited():
	default:
		t.Error("the program still runs")
	}
}

func TestStartFailures(t *testing.T) {
	pool, _ := newPool(t, "bad handshake", 0)
	if _, err := pool.Acquire(t.Context(), false); agenttest.Code(err) != byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED {
		t.Errorf("bad handshake: %v", err)
	}
	pool.config.Finder = &install.Finder{Command: "fake", Selected: pool.config.Finder.Selected, MinimumVersion: "2.0.0"}
	if _, err := pool.Acquire(t.Context(), false); agenttest.Code(err) != byoav1.ErrorCode_ERROR_CODE_AGENT_INCOMPATIBLE {
		t.Errorf("old version: %v", err)
	}
	pool.config.Finder = &install.Finder{Command: "fake", Selected: pool.config.Finder.Selected + strconv.Itoa(1)}
	if _, err := pool.Acquire(t.Context(), false); agenttest.Code(err) != byoav1.ErrorCode_ERROR_CODE_AGENT_NOT_INSTALLED {
		t.Errorf("no program: %v", err)
	}
	pool.Close()
	pool.config.Finder = &install.Finder{Command: "fake", Selected: pool.config.Finder.Selected[:len(pool.config.Finder.Selected)-1], MinimumVersion: "1.0.0"}
	if _, err := pool.Acquire(t.Context(), false); agenttest.Code(err) != byoav1.ErrorCode_ERROR_CODE_CANCELLED {
		t.Errorf("after the shutdown: %v", err)
	}
}
