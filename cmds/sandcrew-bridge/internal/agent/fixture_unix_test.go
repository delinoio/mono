// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package agent

import (
	"os"
	"os/exec"
	"syscall"
	"testing"

	"github.com/delinoio/mono/internal/procgroup"
)

// stopFixtureGroup is the cleanup of a fixture leader. It kills the group and
// reaps the leader only while the fixture still owns it. After a reap, the
// operating system can give the group ID to an unrelated process group.
func stopFixtureGroup(cmd *exec.Cmd, signal func(*os.Process, syscall.Signal) error, wait func() error) {
	if cmd.ProcessState != nil {
		return
	}
	_ = signal(cmd.Process, syscall.SIGKILL)
	_ = wait()
}

func TestStopFixtureGroupActsOnlyOnAnUnreleasedLeader(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		release         bool
		signals, waited int
	}{
		{"released", true, 0, 0},
		{"early failure", false, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cmd := exec.Command("sh", "-c", "sleep 60")
			if tc.release {
				cmd = exec.Command("sh", "-c", "exit 0")
			}
			procgroup.Set(cmd)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { stopFixtureGroup(cmd, procgroup.Signal, cmd.Wait) })
			if tc.release {
				newBackend(cmd).release()
			}

			var signals, waited int
			stopFixtureGroup(cmd, func(process *os.Process, sig syscall.Signal) error {
				signals++
				return procgroup.Signal(process, sig)
			}, func() error {
				waited++
				return cmd.Wait()
			})
			if signals != tc.signals || waited != tc.waited {
				t.Fatalf("signals = %d, waits = %d, want %d and %d", signals, waited, tc.signals, tc.waited)
			}
			if cmd.ProcessState == nil {
				t.Fatal("the leader was not reaped")
			}
		})
	}
}
