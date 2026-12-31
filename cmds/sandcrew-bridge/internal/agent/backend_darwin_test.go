// SPDX-License-Identifier: Apache-2.0

//go:build darwin

package agent

import (
	"bufio"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/internal/procgroup"
	"golang.org/x/sys/unix"
)

// These tests need a macOS host: the backend reads the process table that
// only macOS provides. They mirror backend_linux_test.go.

func startDarwinBackend(t *testing.T, script string) (*exec.Cmd, darwinBackend, *os.File) {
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
	b := newBackend(cmd).(darwinBackend)
	t.Cleanup(func() {
		stopFixtureGroup(cmd)
		reader.Close()
	})
	return cmd, b, reader
}

// processStateOf returns the process table state of pid, or 0 when the table
// has no entry.
func processStateOf(pid int) int8 {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return 0
	}
	return kp.Proc.P_stat
}

func TestDarwinObserveKeepsTheLeaderAndMatchesTheReapedStatus(t *testing.T) {
	t.Parallel()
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
			cmd, b, _ := startDarwinBackend(t, tc.script)
			exit, observed, err := b.observe()
			if observed != observationRetained || err != nil {
				t.Fatal("observe did not retain the exited leader")
			}
			if exit != tc.want {
				t.Fatalf("observed exit = %+v, want %+v", exit, tc.want)
			}
			if state := processStateOf(b.pid); state != processStateZombie {
				t.Fatalf("leader state = %d after observe, want a zombie", state)
			}
			b.release()
			if state := processStateOf(b.pid); state != 0 {
				t.Fatalf("leader state = %d after release, want it reaped", state)
			}
			if reaped := exitOf(cmd.ProcessState); reaped != exit {
				t.Fatalf("observed exit %+v differs from the reaped exit %+v", exit, reaped)
			}
		})
	}
}

func TestDarwinOthersAliveDoesNotCountTheRetainedLeader(t *testing.T) {
	t.Parallel()
	_, b, out := startDarwinBackend(t, `sleep 60 & echo $!; exit 0`)
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if _, err := strconv.Atoi(strings.TrimSpace(line)); err != nil {
		t.Fatal(err)
	}
	if _, observed, err := b.observe(); observed != observationRetained {
		t.Fatalf("observe did not retain the exited leader: %d, %v", observed, err)
	}
	if !b.othersAlive() {
		t.Fatal("othersAlive() = false with a live tool in the group")
	}
	if err := b.signal(syscall.SIGKILL); err != nil {
		t.Fatalf("signal the retained group: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for b.othersAlive() {
		if time.Now().After(deadline) {
			t.Fatal("othersAlive() still true after SIGKILL")
		}
		time.Sleep(10 * time.Millisecond)
	}
	b.release()
}

func TestDarwinOthersAliveConfirmsEmptyGroup(t *testing.T) {
	t.Parallel()
	const leaderPID = 100
	leader := unix.KinfoProc{Proc: unix.ExternProc{P_pid: leaderPID, P_stat: processStateZombie}}
	zombie := unix.KinfoProc{Proc: unix.ExternProc{P_pid: 101, P_stat: processStateZombie}}
	live := unix.KinfoProc{Proc: unix.ExternProc{P_pid: 102, P_stat: 2}}
	type listing struct {
		members []unix.KinfoProc
		err     error
	}
	for _, tc := range []struct {
		name     string
		listings []listing
		wantLive bool
	}{
		{
			name: "live child on second listing",
			listings: []listing{
				{members: []unix.KinfoProc{leader}},
				{members: []unix.KinfoProc{leader, live}},
			},
			wantLive: true,
		},
		{
			name: "only zombies on both listings",
			listings: []listing{
				{members: []unix.KinfoProc{leader, zombie}},
				{members: []unix.KinfoProc{leader, zombie}},
			},
		},
		{
			name: "second listing fails",
			listings: []listing{
				{members: []unix.KinfoProc{leader}},
				{err: syscall.EIO},
			},
			wantLive: true,
		},
		{
			name:     "live child on first listing",
			listings: []listing{{members: []unix.KinfoProc{leader, live}}},
			wantLive: true,
		},
		{
			name:     "first listing fails",
			listings: []listing{{err: syscall.EIO}},
			wantLive: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads := 0
			b := darwinBackend{
				unixBackend: unixBackend{pid: leaderPID},
				listGroup: func(pgid int) ([]unix.KinfoProc, error) {
					if pgid != leaderPID {
						t.Fatalf("listed group %d, want %d", pgid, leaderPID)
					}
					if reads == len(tc.listings) {
						t.Fatalf("unexpected listing after %d reads", reads)
					}
					result := tc.listings[reads]
					reads++
					return result.members, result.err
				},
			}
			if got := b.othersAlive(); got != tc.wantLive {
				t.Errorf("othersAlive() = %t, want %t", got, tc.wantLive)
			}
			if reads != len(tc.listings) {
				t.Errorf("listed group %d times, want %d", reads, len(tc.listings))
			}
		})
	}
}

func TestDarwinEmptyGroupAfterNaturalExitFinishesEarly(t *testing.T) {
	t.Parallel()
	process, err := ExecProcess("sh", []string{"-c", "exit 3"}, t.TempDir(), nil, nil)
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
