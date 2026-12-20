// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"os/exec"
	"testing"
	"time"
)

func TestChildTerminatedLiveZombieAndGone(t *testing.T) {
	t.Parallel()
	// A live child that blocks on stdin is not terminated.
	live := exec.Command("cat")
	stdin, err := live.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := live.Start(); err != nil {
		t.Fatal(err)
	}
	if exited, err := childTerminated(live.Process.Pid); exited || err != nil {
		t.Fatalf("childTerminated(live) = %v, %v, want false, nil", exited, err)
	}

	// Closing stdin ends the child. Until Wait collects it, it is a zombie.
	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		exited, err := childTerminated(live.Process.Pid)
		if err != nil {
			t.Fatalf("childTerminated(zombie) error = %v", err)
		}
		if exited {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("childTerminated did not report the uncollected child as terminated")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// After Wait collects it, the /proc entry is gone, which also counts.
	if err := live.Wait(); err != nil {
		t.Fatal(err)
	}
	if exited, err := childTerminated(live.Process.Pid); !exited || err != nil {
		t.Fatalf("childTerminated(collected) = %v, %v, want true, nil", exited, err)
	}
}
