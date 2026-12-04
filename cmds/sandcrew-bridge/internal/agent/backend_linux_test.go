// SPDX-License-Identifier: Apache-2.0

//go:build linux

package agent

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/internal/procgroup"
)

func startLinuxBackend(t *testing.T, script string) (*exec.Cmd, linuxBackend, *os.File) {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	procgroup.Set(cmd)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout = writer
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	b := newBackend(cmd).(linuxBackend)
	t.Cleanup(func() {
		// Stop the group of this test by its leader PID, then reap once.
		_ = procgroup.Signal(cmd.Process, syscall.SIGKILL)
		reader.Close()
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	})
	return cmd, b, reader
}

// procState returns the state letter of pid, or 0 when /proc has no entry.
func procState(t *testing.T, pid int) byte {
	t.Helper()
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	state, _, ok := parseProcStat(data)
	if !ok {
		t.Fatalf("unparsable /proc stat %q", data)
	}
	return state
}

func TestLinuxObserveKeepsTheLeaderAndMatchesTheReapedStatus(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		want         Exit
	}{
		{"exit code", "exit 7", Exit{Code: 7}},
		{"zero", "exit 0", Exit{Code: 0}},
		{"killed by a signal", "kill -KILL $$", Exit{Code: -1, Signal: "killed"}},
		{"terminated by a signal", "kill -TERM $$", Exit{Code: -1, Signal: "terminated"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd, b, _ := startLinuxBackend(t, tc.script)
			exit, retained := b.observe()
			if !retained {
				t.Fatal("observe did not retain the exited leader")
			}
			if exit != tc.want {
				t.Fatalf("observed exit = %+v, want %+v", exit, tc.want)
			}
			// The leader is a zombie: its PID stays reserved.
			if state := procState(t, b.pid); state != 'Z' {
				t.Fatalf("leader state = %q after observe, want a zombie", state)
			}
			b.release()
			if state := procState(t, b.pid); state != 0 {
				t.Fatalf("leader state = %q after release, want it reaped", state)
			}
			if reaped := exitOf(cmd.ProcessState); reaped != exit {
				t.Fatalf("observed exit %+v differs from the reaped exit %+v", exit, reaped)
			}
		})
	}
}

func TestLinuxOthersAliveDoesNotCountTheRetainedLeader(t *testing.T) {
	// The tool stays in the group of the leader and prints its PID.
	_, b, out := startLinuxBackend(t, `sleep 60 & echo $!; exit 0`)
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	tool, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatal(err)
	}
	if _, retained := b.observe(); !retained {
		t.Fatal("observe did not retain the exited leader")
	}
	if !b.othersAlive() {
		t.Fatal("othersAlive() = false with a live tool in the group")
	}
	if err := b.signal(syscall.SIGKILL); err != nil {
		t.Fatalf("signal the retained group: %v", err)
	}
	// The killed tool can stay a zombie until init reaps it. A zombie
	// does not count, and neither does the zombie leader.
	deadline := time.Now().Add(5 * time.Second)
	for b.othersAlive() {
		if time.Now().After(deadline) {
			t.Fatalf("othersAlive() still true after SIGKILL (tool state %q)", procState(t, tool))
		}
		time.Sleep(10 * time.Millisecond)
	}
	b.release()
}

func TestLinuxEmptyGroupAfterNaturalExitFinishesEarly(t *testing.T) {
	// Not parallel: the process-wide killGrace stays at its default so
	// that an early finish is distinguishable from an escalation.
	process, err := ExecProcess("sh", []string{"-c", "exit 3"}, t.TempDir(), nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { process.Stdout().(*os.File).Close() })
	started := time.Now()
	if exit := process.Wait(); exit != (Exit{Code: 3}) {
		t.Fatalf("exit = %+v, want code 3", exit)
	}
	select {
	case <-process.Kill():
	case <-time.After(killGrace / 2):
		t.Fatal("the stop of an empty group waited for the grace period")
	}
	if elapsed := time.Since(started); elapsed >= killGrace/2 {
		t.Fatalf("stop took %s, want an early finish", elapsed)
	}
}

func TestLinuxLeaderStaysReservedUntilTheGroupIsGone(t *testing.T) {
	old := killGrace
	killGrace = time.Second
	defer func() { killGrace = old }()

	script := `(trap '' TERM; echo ready; exec sleep 60 2>/dev/null) & exit 5`
	process, err := ExecProcess("sh", []string{"-c", script}, t.TempDir(), nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	output := process.Stdout().(*os.File)
	defer output.Close()
	pid := process.(*execHandle).backend.(linuxBackend).pid
	if exit := process.Wait(); exit != (Exit{Code: 5}) {
		t.Fatalf("exit = %+v, want code 5", exit)
	}
	// The tool ignores SIGTERM, so the cleanup waits for the grace period.
	// The exited leader is a zombie for that whole time.
	stopped := process.Kill()
	for range 5 {
		select {
		case <-stopped:
			t.Fatal("the stop ended before the grace period")
		case <-time.After(50 * time.Millisecond):
		}
		if state := procState(t, pid); state != 'Z' {
			t.Fatalf("leader state = %q during the cleanup, want a zombie", state)
		}
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the stop did not complete")
	}
	if state := procState(t, pid); state != 0 {
		t.Fatalf("leader state = %q after the stop, want it reaped", state)
	}
	_ = output.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := bufio.NewReader(output).ReadString('\n'); err != nil {
		t.Fatalf("read tool readiness: %v", err)
	}
}
