// SPDX-License-Identifier: FSL-1.1-ALv2

package launcher

import (
	"context"
	"errors"
	"os/exec"
	"testing"
)

func TestLauncherThreadRejectsEndedRequest(t *testing.T) {
	t.Parallel()

	requests := make(chan request)
	go thread(requests)
	defer close(requests)

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, expire := context.WithTimeout(context.Background(), 0)
	defer expire()
	for _, ctx := range []context.Context{canceled, expired} {
		cmd := exec.Command("/bin/true")
		done := make(chan error)
		requests <- request{ctx: ctx, cmd: cmd, done: done}
		err := <-done
		if cmd.Process != nil {
			_ = cmd.Wait()
			t.Fatal("launcher started a child with an ended context")
		}
		if !errors.Is(err, ctx.Err()) {
			t.Fatalf("launch error = %v, want %v", err, ctx.Err())
		}
	}
}

func TestLauncherSetsNoNewPrivileges(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("/bin/sh", "-c", "grep -Eq '^NoNewPrivs:[[:space:]]+1$' /proc/self/status")
	if err := StartContext(t.Context(), cmd); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("child did not inherit no_new_privs: %v", err)
	}
}
