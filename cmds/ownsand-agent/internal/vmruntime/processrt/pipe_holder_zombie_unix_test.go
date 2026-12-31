// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// TestHolderGoneTreatsAZombieAsGone checks the cleanup rule for a killed pipe
// holder that nobody reaps (for example in a container whose init process
// does not reap orphans): the holder is a zombie, kill(pid, 0) still
// succeeds for it, and holderGone must still report it as gone, while a
// running process is not gone.
func TestHolderGoneTreatsAZombieAsGone(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	reaped := false
	t.Cleanup(func() {
		if !reaped {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	if holderGone(pid) {
		t.Fatal("holderGone reports a running process as gone")
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	// The test process is the parent and has not waited, so the killed child
	// stays a zombie until Wait.
	deadline := time.Now().Add(5 * time.Second)
	for !holderGone(pid) {
		if time.Now().After(deadline) {
			t.Fatal("holderGone does not report an unreaped killed process as gone")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("the killed process is not a zombie any more (kill 0: %v), so the test does not cover the zombie case", err)
	}
	_ = cmd.Wait()
	reaped = true
	if !holderGone(pid) {
		t.Fatal("holderGone reports a reaped process as running")
	}
}
