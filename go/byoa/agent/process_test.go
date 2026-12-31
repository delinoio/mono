// SPDX-License-Identifier: Apache-2.0

package agent_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/go/byoa/agent"
	"github.com/delinoio/mono/go/byoa/byoatest"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

func TestMain(m *testing.M) {
	byoatest.Main(m, map[string]func([]string){
		"version": func(arguments []string) {
			if len(arguments) == 1 && arguments[0] == "--version" {
				fmt.Println("fake-agent v1.2.3 (build 9)")
			}
		},
		// A program that reports each start in a file and prints no version.
		"unknown version": func([]string) {
			file, err := os.OpenFile(os.Getenv("BYOA_FAKE_STARTS"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			if err != nil {
				os.Exit(2)
			}
			_, _ = file.WriteString("x")
			_ = file.Close()
			fmt.Println("no version")
		},
		// A server that ignores the end of its input and has a child.
		"stubborn": func([]string) {
			child := byoatest.Child()
			if child.Start() != nil {
				os.Exit(2)
			}
			fmt.Println("{}")
			time.Sleep(time.Hour)
		},
		// An agent that ends in order but leaves a child.
		"careless": func([]string) {
			if byoatest.Child().Start() != nil {
				os.Exit(2)
			}
			fmt.Println("{}")
			_, _ = io.Copy(io.Discard, os.Stdin)
		},
		// An agent that never reads its input.
		"deaf":             func([]string) { time.Sleep(time.Hour) },
		"child":            func([]string) { time.Sleep(time.Hour) },
		"stuck initialize": stuckInitialize,
		"rpc": func([]string) {
			stream := byoatest.NewStream()
			fmt.Println("a notice that is not JSON")
			for message := stream.Read(); message != nil; message = stream.Read() {
				switch message["method"] {
				case "echo":
					stream.Write(byoatest.Message{"method": "before", "params": 1},
						byoatest.Message{"id": message["id"], "result": message["params"]})
				case "ask":
					// Returns the raw answer to a question.
					stream.Write(byoatest.Message{"id": "q", "method": "question"})
					stream.Write(byoatest.Message{"id": message["id"], "result": stream.Read()})
				case "fail":
					stream.Write(byoatest.Message{"id": message["id"], "error": byoatest.Message{"code": -5, "message": "private"}})
				case "exit":
					os.Exit(7)
				}
			}
		},
		"login": func([]string) {
			fmt.Println("\x1b[1mOpen\x1b[0m https://example.com")
			fmt.Fprintln(os.Stderr, "waiting")
			if os.Getenv("BYOA_FAKE_WAIT") != "" {
				time.Sleep(time.Hour)
			}
		},
	})
}

func program(override string) *agent.Program {
	return &agent.Program{Agent: byoav1.Agent_AGENT_CODEX, Name: "fake-agent", Minimum: "1.2.0", Override: override, Log: byoatest.Log()}
}

// install puts an executable file in a directory. The search never runs it.
func install(t *testing.T, directory, name string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestProgramFindOrder(t *testing.T) {
	selected, onPath, home := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", onPath)
	if _, found := program("").Find(); found {
		t.Fatal("found a program that is not installed")
	}
	known := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(known, 0o755); err != nil {
		t.Fatal(err)
	}
	knownPath := install(t, known, "fake-agent")
	if got, _ := program("").Find(); got.Path != knownPath {
		t.Errorf("known directory: %q", got.Path)
	}
	pathPath := install(t, onPath, "fake-agent")
	if got, _ := program("").Find(); got.Path != pathPath {
		t.Errorf("PATH: %q", got.Path)
	}
	selectedPath := install(t, selected, "other-name")
	if got, _ := program(selectedPath).Find(); got.Path != selectedPath {
		t.Errorf("selected path: %q", got.Path)
	}
	// A wrong selected path does not fall back to another program.
	if _, found := program(filepath.Join(selected, "missing")).Find(); found {
		t.Error("used another program than the selected one")
	}
}

func TestProgramVersion(t *testing.T) { //nolint:paralleltest // Not parallel: byoatest.Use changes the process environment.
	p := program(byoatest.Use(t, "version"))
	got := p.Inspect(t.Context())
	if got.State != byoav1.InstallState_INSTALL_STATE_INSTALLED || got.Version != "1.2.3" {
		t.Fatalf("installation = %+v", got)
	}
	p.Minimum = "1.3.0"
	if got := p.Inspect(t.Context()); got.State != byoav1.InstallState_INSTALL_STATE_INCOMPATIBLE {
		t.Fatalf("old version: %+v", got)
	}
	if _, err := p.Require(t.Context()); agent.ProtoError(err).GetCode() != byoav1.ErrorCode_ERROR_CODE_AGENT_INCOMPATIBLE {
		t.Fatalf("old version: %v", err)
	}
}

func TestProgramKeepsUnknownVersion(t *testing.T) {
	starts := filepath.Join(t.TempDir(), "starts")
	t.Setenv("BYOA_FAKE_STARTS", starts)
	p := program(byoatest.Use(t, "unknown version"))
	// A cancelled check gives no result to keep.
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	p.Inspect(cancelled)
	for range 3 {
		if got := p.Inspect(t.Context()); got.State != byoav1.InstallState_INSTALL_STATE_INSTALLED || got.Version != "" {
			t.Fatalf("installation = %+v", got)
		}
	}
	if got, err := os.ReadFile(starts); err != nil || string(got) != "x" {
		t.Fatalf("starts = %q, %v", got, err)
	}
}

func start(t *testing.T, name string) *agent.Process {
	t.Helper()
	executable, _ := program(byoatest.Use(t, name)).Find()
	process, err := agent.StartProcess(agent.ProcessOptions{Agent: byoav1.Agent_AGENT_CODEX, Executable: executable, Log: byoatest.Log()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { process.Kill(agent.StopShutdown) })
	return process
}

func TestEndOfProcessEndsChildren(t *testing.T) { //nolint:paralleltest // Not parallel: start changes the process environment.
	for name, stop := range map[string]func(*agent.Process){
		"stubborn": func(p *agent.Process) { p.Kill(agent.StopCancelFailed) },
		"careless": func(p *agent.Process) { p.Stop(agent.StopFinished) },
	} {
		t.Run(name, func(t *testing.T) {
			if name == "careless" && runtime.GOOS == "windows" {
				t.Skip("Windows has no process group that outlives its leader")
			}
			process := start(t, name)
			if _, err := process.ReadLine(); err != nil {
				t.Fatal(err)
			}
			stop(process)
			// The child has the same stdout, so its end closes the stream. byoa
			// closes its own side only later and with another error.
			if _, err := process.ReadLine(); !errors.Is(err, io.EOF) {
				t.Fatalf("a child still has the output open: %v", err)
			}
		})
	}
}

func TestConn(t *testing.T) { //nolint:paralleltest // Not parallel: start changes the process environment.
	var before atomic.Int32
	conn := agent.NewConn(start(t, "rpc"), "", func(message agent.Incoming) {
		if message.Method == "before" {
			before.Add(1)
		}
	})
	var echoed string
	if err := conn.Call(t.Context(), "echo", "text", &echoed); err != nil || echoed != "text" {
		t.Fatalf("echo = %q, %v", echoed, err)
	}
	if before.Load() != 1 {
		t.Error("the reply arrived before the notification was handled")
	}
	err := conn.Call(t.Context(), "fail", nil, nil)
	var rejected *agent.RPCError
	if !errors.As(err, &rejected) || rejected.Code != -5 {
		t.Fatalf("fail = %v", err)
	}
	if text := agent.ProtoError(agent.Failure("fail", err)).GetMessage(); text != "the agent rejected fail with error -5" {
		t.Errorf("message = %q", text)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := conn.Call(ctx, "ignored", nil, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled call = %v", err)
	}
	if err := conn.Call(t.Context(), "exit", nil, nil); !errors.Is(err, agent.ErrConnectionClosed) {
		t.Errorf("exit = %v", err)
	}
	<-conn.Closed()
}

func TestCallEndsWithItsContextDuringWrite(t *testing.T) { //nolint:paralleltest // Not parallel: start changes the process environment.
	conn := agent.NewConn(start(t, "deaf"), "", func(agent.Incoming) {})
	large := strings.Repeat("x", 8<<20)
	for range 3 {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		started := time.Now()
		err := conn.Call(ctx, "large", large, nil)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > 15*time.Second {
			t.Fatalf("call = %v after %v", err, time.Since(started))
		}
	}
}

func TestBlockedInputEndsProcess(t *testing.T) { //nolint:paralleltest // Not parallel: start changes the process environment.
	defer agent.SetWriteTimeout(50 * time.Millisecond)()
	conn := agent.NewConn(start(t, "deaf"), "", func(agent.Incoming) {})
	err := conn.Call(t.Context(), "large", strings.Repeat("x", 8<<20), nil)
	if !errors.Is(err, agent.ErrConnectionClosed) {
		t.Fatalf("call = %v", err)
	}
	<-conn.Exited()
}

func TestReplyHasNullResult(t *testing.T) { //nolint:paralleltest // Not parallel: start changes the process environment.
	var conn *agent.Conn
	ready := make(chan struct{})
	conn = agent.NewConn(start(t, "rpc"), "2.0", func(message agent.Incoming) {
		<-ready
		conn.Reply(message.ID, nil)
	})
	close(ready)
	var answer map[string]any
	if err := conn.Call(t.Context(), "ask", nil, &answer); err != nil {
		t.Fatal(err)
	}
	if result, found := answer["result"]; !found || result != nil || answer["id"] != "q" {
		t.Fatalf("answer = %v", answer)
	}
}

func TestFollow(t *testing.T) { //nolint:paralleltest // Not parallel: byoatest.Use changes the process environment.
	path := byoatest.Use(t, "login")
	var lines []string
	if err := agent.Follow(t.Context(), path, nil, func(line string) { lines = append(lines, line) }); err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 || lines[0] != "Open https://example.com" || lines[1] != "waiting" {
		t.Fatalf("lines = %q", lines)
	}
	t.Setenv("BYOA_FAKE_WAIT", "1")
	ctx, cancel := context.WithCancel(t.Context())
	if err := agent.Follow(ctx, path, nil, func(string) { cancel() }); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled login = %v", err)
	}
}

// connection is a Pooled without a process.
type connection struct {
	closed chan struct{}
	reason atomic.Value
}

func (c *connection) Closed() <-chan struct{} { return c.closed }

func (c *connection) Stop(reason agent.StopReason) { c.reason.Store(reason) }

func newPool(t *testing.T) *agent.Pool[*connection] {
	p := program(byoatest.Use(t, "version"))
	p.Version(t.Context(), func() agent.Executable { found, _ := p.Find(); return found }())
	return agent.NewPool(p, func(context.Context, agent.Executable) (*connection, error) {
		return &connection{closed: make(chan struct{})}, nil
	})
}

func acquire(t *testing.T, pool *agent.Pool[*connection], fresh bool) (*connection, func()) {
	t.Helper()
	c, release, err := pool.Acquire(t.Context(), fresh)
	if err != nil {
		t.Fatal(err)
	}
	return c, release
}

func TestPoolReplacesOnlyIdleConnections(t *testing.T) { //nolint:paralleltest // Not parallel: newPool changes the process environment.
	pool := newPool(t)
	first, releaseFirst := acquire(t, pool, false)
	busy, releaseBusy := acquire(t, pool, true)
	if busy != first {
		t.Fatal("replaced a connection in use")
	}
	releaseBusy()
	releaseBusy() // A second release has no effect.
	if again, release := acquire(t, pool, true); again != first {
		t.Fatal("replaced a connection in use after a double release")
	} else {
		release()
	}
	releaseFirst()
	if same, release := acquire(t, pool, false); same != first {
		t.Fatal("did not reuse the idle connection")
	} else {
		release()
	}
	second, release := acquire(t, pool, true)
	if second == first {
		t.Fatal("did not replace the idle connection")
	}
	pool.Retire()
	if same, releaseSame := acquire(t, pool, false); same != second {
		t.Fatal("retired a connection in use")
	} else {
		releaseSame()
	}
	release()
	third, release := acquire(t, pool, false)
	if third == second {
		t.Fatal("reused a retired connection")
	}
	close(third.closed)
	if fourth, releaseFourth := acquire(t, pool, false); fourth == third {
		t.Fatal("reused a closed connection")
	} else {
		releaseFourth()
	}
	release()
	pool.Close()
	if first.reason.Load() != agent.StopReplaced {
		t.Errorf("reason = %v", first.reason.Load())
	}
	if _, _, err := pool.Acquire(t.Context(), false); !errors.Is(err, context.Canceled) {
		t.Errorf("a closed pool returned %v", err)
	}
}

func TestPoolStopsIdleConnection(t *testing.T) { //nolint:paralleltest // Not parallel: byoatest.Use changes the process environment.
	p := program(byoatest.Use(t, "version"))
	executable, _ := p.Find()
	p.Version(t.Context(), executable)
	synctest.Test(t, func(t *testing.T) {
		pool := agent.NewPool(p, func(context.Context, agent.Executable) (*connection, error) {
			return &connection{closed: make(chan struct{})}, nil
		})
		first, release, err := pool.Acquire(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * agent.IdleTimeout)
		release()
		time.Sleep(agent.IdleTimeout - time.Second)
		synctest.Wait()
		if first.reason.Load() != nil {
			t.Fatal("stopped before the idle time ended")
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if first.reason.Load() != agent.StopIdle {
			t.Fatalf("reason = %v", first.reason.Load())
		}
	})
}
