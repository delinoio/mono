// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux

package guest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const (
	recordHelperStateEnv = "OWNSAND_EXEC_RECORD_TEST_STATE"
	recordHelperGraceEnv = "OWNSAND_EXEC_RECORD_TEST_GRACE"
)

func execRecordNames(t *testing.T, stateDir string) []string {
	t.Helper()
	items, err := os.ReadDir(filepath.Join(stateDir, execRecordDir))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, item := range items {
		names = append(names, item.Name())
	}
	return names
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(execFixtureBound)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func hasExecRecord(t *testing.T, stateDir string, phase execPhase) bool {
	t.Helper()
	names := execRecordNames(t, stateDir)
	return len(names) == 1 && strings.HasSuffix(names[0], phase.suffix())
}

// runRecordHelper is the guest helper process that the test kills. It runs the
// script with a timeout and never returns by itself.
func runRecordHelper(t *testing.T, stateDir string) {
	grace, err := time.ParseDuration(os.Getenv(recordHelperGraceEnv))
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New(Config{StateDir: stateDir, Clock: ClockModeIgnore, execKillGrace: grace})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.execs.start(&ownsandv1.ExecRequest{
		SandboxId: testSandbox, ExecId: os.Getenv("EXEC_ID"),
		Command: []string{"/bin/sh", "-c", os.Getenv("SCRIPT")},
		Timeout: durationpb.New(time.Second),
	})
	time.Sleep(time.Minute)
}

// killedHelper starts a helper process that runs script, waits until the
// script wrote a pid and the record reached phase, and then kills the helper.
func killedHelper(t *testing.T, script string, helperGrace time.Duration, phase execPhase, beforeKill func(pid int)) (stateDir, execID, dir string, pid int) {
	t.Helper()
	stateDir, dir, execID = t.TempDir(), t.TempDir(), newID(t)
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestExecTimeoutSurvivesHelperExit$")
	cmd.Env = append(os.Environ(), recordHelperStateEnv+"="+stateDir, recordHelperGraceEnv+"="+helperGrace.String(),
		"EXEC_ID="+execID, "SCRIPT="+script, "DIR="+dir)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	pid = readPidFile(t, filepath.Join(dir, "pid"))
	group, err := syscall.Getpgid(pid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-group, syscall.SIGKILL) })
	eventually(t, "the exec record", func() bool { return hasExecRecord(t, stateDir, phase) })
	if beforeKill != nil {
		beforeKill(group)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if !pidRunning(pid) {
		t.Fatal("the command ended with the helper, so the fixture proves nothing")
	}
	return stateDir, execID, dir, pid
}

func replacementHelper(t *testing.T, stateDir string, grace time.Duration) *Server {
	t.Helper()
	srv, err := New(Config{StateDir: stateDir, Clock: ClockModeIgnore, execKillGrace: grace})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	return srv
}

// A command keeps running when its guest helper is killed. The replacement
// helper enforces its timeout and does not start it again.
func TestExecTimeoutSurvivesHelperExit(t *testing.T) {
	if stateDir := os.Getenv(recordHelperStateEnv); stateDir != "" {
		runRecordHelper(t, stateDir)
		return
	}
	t.Parallel()
	for _, tc := range []struct{ name, script string }{
		{"stops on SIGTERM", `echo x >>"$DIR/starts"; echo $$ >"$DIR/pid"; exec sleep 60`},
		{"ignores SIGTERM", `trap "" TERM; echo x >>"$DIR/starts"; echo $$ >"$DIR/pid"; exec sleep 60`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stateDir, execID, dir, pid := killedHelper(t, tc.script, time.Second, execPhaseArmed, nil)
			srv := replacementHelper(t, stateDir, 500*time.Millisecond)
			eventually(t, "the recovered timeout", func() bool { return !pidRunning(pid) })
			eventually(t, "the record removal", func() bool { return len(execRecordNames(t, stateDir)) == 0 })
			if _, ok := srv.execs.lookup(execID); ok {
				t.Fatal("the replacement helper knows the exec")
			}
			if got, err := os.ReadFile(filepath.Join(dir, "starts")); err != nil || string(got) != "x\n" {
				t.Fatalf("command starts = %q, %v", got, err)
			}
		})
	}

	// The leader exits on SIGTERM and leaves a member of its group that
	// ignores it. The helper is killed before its pending SIGKILL.
	t.Run("killed during the grace period", func(t *testing.T) {
		t.Parallel()
		script := `trap 'exit 0' TERM
sh -c 'trap "" TERM; echo $$ >"$DIR/pid"; exec sleep 60' >/dev/null 2>&1 &
while :; do sleep 0.05; done`
		stateDir, _, _, pid := killedHelper(t, script, time.Minute, execPhaseTerminating, func(leader int) {
			eventually(t, "the leader exit", func() bool { return !pidRunning(leader) })
		})
		replacementHelper(t, stateDir, 500*time.Millisecond)
		eventually(t, "the recovered SIGKILL", func() bool { return !pidRunning(pid) })
		eventually(t, "the record removal", func() bool { return len(execRecordNames(t, stateDir)) == 0 })
	})
}

// A replacement helper signals only the command that a record describes.
func TestExecTimeoutRecoveryLeavesOtherProcesses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// leaderExits ends the command before its deadline, while a member
		// of its group keeps running.
		leaderExits bool
		change      func(*execRecordData)
	}{
		{name: "record of another boot", change: func(d *execRecordData) { d.BootID = "other" }},
		{name: "reused process ID", change: func(d *execRecordData) { d.StartTicks++ }},
		{name: "command ended before its timeout", leaderExits: true, change: func(*execRecordData) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stateDir, dir := t.TempDir(), t.TempDir()
			pidFile := filepath.Join(dir, "pid")
			script := `echo $$ >"$PID_FILE"; exec sleep 60`
			if tc.leaderExits {
				script = `sleep 60 >/dev/null 2>&1 & echo $! >"$PID_FILE"`
			}
			cmd := exec.Command("/bin/sh", "-c", script)
			cmd.Env = append(os.Environ(), "PID_FILE="+pidFile)
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				_ = cmd.Wait()
			})
			pid := readPidFile(t, pidFile)

			first := replacementHelper(t, stateDir, time.Second)
			record := first.execs.records.prepare("exec-"+strconv.Itoa(cmd.Process.Pid), cmd.Process.Pid, 0, first.logger)
			if record == nil {
				t.Fatal("no record")
			}
			tc.change(&record.data)
			record.persist()
			if tc.leaderExits {
				if err := cmd.Wait(); err != nil {
					t.Fatal(err)
				}
			}
			if err := first.Close(); err != nil {
				t.Fatal(err)
			}

			replacementHelper(t, stateDir, time.Second)
			eventually(t, "the record removal", func() bool { return len(execRecordNames(t, stateDir)) == 0 })
			if !pidRunning(pid) {
				t.Fatal("recovery signaled an unrelated process")
			}
		})
	}
}

// A helper that stays alive retires its records, after a command ended and
// after its own timeout.
func TestExecTimeoutRecordRetired(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		cmd      []string
		timeout  time.Duration
		timedOut bool
	}{
		{name: "completion", cmd: []string{"/bin/sh", "-c", "exit 0"}, timeout: time.Minute},
		{name: "timeout", cmd: []string{"/bin/sleep", "60"}, timeout: 100 * time.Millisecond, timedOut: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, nil)
			req := execReq(t, tc.cmd...)
			req.Timeout = durationpb.New(tc.timeout)
			evs := h.startExecWithin(req)()
			if got := evs[len(evs)-1].GetExited().GetTimedOut(); got != tc.timedOut {
				t.Fatalf("timed_out = %v, want %v", got, tc.timedOut)
			}
			eventually(t, "the record removal", func() bool { return len(execRecordNames(t, h.srv.cfg.StateDir)) == 0 })
		})
	}
}
