// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
)

func TestBridgeStopsLinuxToolWhoseMainThreadExited(t *testing.T) {
	t.Parallel()
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("the native pthread fixture needs a C compiler")
	}
	dir := t.TempDir()
	fixture := filepath.Join(dir, "tool")
	compile := exec.Command(cc, "-pthread", "testdata/thread-group-member.c", "-o", fixture)
	if output, err := compile.CombinedOutput(); err != nil {
		t.Fatalf("compile the pthread fixture: %v\n%s", err, output)
	}
	pidFile := filepath.Join(dir, "adapter-pid")
	const adapter = `
printf '%s\n' "$$" > "$1"
IFS= read -r line || exit 1
echo '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
IFS= read -r line || exit 1
echo '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"fixture"}}'
IFS= read -r line
exit 7
`
	h := newHarness(t)
	h.cfg.StartAgent = func(_ context.Context, launch Launch) (agent.Agent, error) {
		process, err := agent.ExecProcess("sh", []string{"-c", adapter, "adapter", pidFile}, launch.Dir, launch.Env, launch.Stderr)
		if err != nil {
			return nil, err
		}
		return agent.NewACPAgent(process, agent.ACPOptions{Handler: launch.Handler}), nil
	}
	h.run()
	idle := h.waitIdle()
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pgid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pgid <= 0 {
		t.Fatalf("invalid adapter group ID %q", data)
	}
	// The test owns the tool directly, so it can reap it even when the bridge
	// abandons the group. The tool joins only this adapter's isolated group.
	tool := exec.Command(fixture)
	tool.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: pgid}
	output, err := tool.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := tool.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if tool.ProcessState == nil {
			_ = tool.Process.Kill()
			_ = tool.Wait()
		}
	})
	statPath := "/proc/" + strconv.Itoa(tool.Process.Pid) + "/stat"
	deadline := time.Now().Add(5 * time.Second)
	for {
		stat, err := os.ReadFile(statPath)
		if err != nil {
			t.Fatal(err)
		}
		_, fields, _ := strings.Cut(string(stat), ") ")
		if strings.HasPrefix(fields, "Z ") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("tool main thread did not become a zombie: %s", stat)
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := output.(*os.File).SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	h.cancel()
	var signal [1]byte
	if _, err := io.ReadFull(output, signal[:]); err != nil || signal[0] != 'T' {
		t.Fatalf("tool did not receive SIGTERM: %q, %v", signal, err)
	}
	select {
	case code := <-h.done:
		h.done <- code
		t.Fatal("bridge stopped during the SIGTERM grace period with a live tool")
	case <-time.After(100 * time.Millisecond):
	}
	for _, event := range h.events()[idle+1:] {
		if event.GetAgentExited() != nil {
			t.Fatal("bridge reported agent_exited while the tool was still running")
		}
	}
	if _, err := io.ReadFull(output, signal[:]); err != io.EOF {
		t.Fatalf("tool liveness pipe did not close after escalation: %v", err)
	}
	if err := tool.Wait(); err == nil {
		t.Fatal("tool exited successfully, want SIGKILL")
	}
	if status := tool.ProcessState.Sys().(syscall.WaitStatus); status.Signal() != syscall.SIGKILL {
		t.Fatalf("tool wait status = %v, want SIGKILL", status)
	}
	if code := h.wait(); code != ExitAgentExited {
		t.Fatalf("bridge exit code = %d, want %d", code, ExitAgentExited)
	}
	events := h.events()
	if events[len(events)-1].GetAgentExited() == nil {
		t.Fatalf("final event is not agent_exited: %v", kinds(events))
	}
}
