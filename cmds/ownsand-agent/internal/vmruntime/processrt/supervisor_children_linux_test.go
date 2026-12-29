// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"syscall"
	"testing"
	"time"
)

func TestSupervisorVerifiesAdoptionWithPIDOnlyInventory(t *testing.T) {
	t.Parallel()
	const helper, worker = 101, 102
	var inventories int
	var signaled []int
	err := scanSupervisorChildren(t.Context(), func(context.Context) ([]int, error) {
		inventories++
		if inventories == 1 {
			return []int{helper}, nil
		}
		// The helper became waitable after the first inventory and its
		// orphan was adopted. The original child remains unreaped.
		return []int{helper, worker}, nil
	}, func(pid int) (bool, error) {
		if pid == worker && len(signaled) == 0 {
			signaled = append(signaled, pid)
			return true, nil
		}
		return false, nil
	})
	if err != nil || inventories != 5 || !slices.Equal(signaled, []int{worker}) {
		t.Fatalf("cleanup = %v after %d inventories and signals %v; want the adopted worker killed and its exit confirmed", err, inventories, signaled)
	}
}

func TestSupervisorRetainsProofAcrossCleanupTimeout(t *testing.T) {
	t.Parallel()
	helper := exec.Command("true")
	helper.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := helper.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = helper.Wait() })
	pid := helper.Process.Pid
	waitState(t, "unreaped helper", pid, "")
	anchor, err := probeProcess(t.Context(), pid)
	if err != nil || !anchor.exists || !anchor.dead || anchor.start == "" {
		t.Fatalf("helper session anchor = %+v, %v; want the unreaped helper", anchor, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	attempts := 0
	retries := 0
	err = retryGuestSessionCleanup(ctx, time.Second, func(attemptCtx context.Context) error {
		attempts++
		if attempts == 1 {
			if !errors.Is(attemptCtx.Err(), context.Canceled) {
				t.Error("initial verification did not use its expired context")
			}
			return context.DeadlineExceeded
		}
		if attemptCtx.Err() != nil {
			t.Errorf("retry inherited the expired attempt: %v", attemptCtx.Err())
		}
		current, err := probeProcess(attemptCtx, pid)
		if err != nil || current != anchor {
			t.Errorf("retry lost the original session anchor: %+v, %v", current, err)
		}
		return scanSupervisorChildren(attemptCtx, func(context.Context) ([]int, error) {
			return []int{pid}, nil
		}, func(child int) (bool, error) {
			return killAdoptedChild(pid, child)
		})
	}, func() bool {
		retries++
		return retries == 1
	})
	if err != nil || attempts != 2 || retries != 1 {
		t.Fatalf("cleanup = %v after %d attempts and %d retries; want a successful second attempt", err, attempts, retries)
	}
}

func TestSupervisorLifecycleDistinguishesCleanupFromAgentExit(t *testing.T) {
	t.Parallel()
	supervisor, agent, err := newSupervisorLifecycle()
	if err != nil {
		t.Fatal(err)
	}
	defer supervisor.Close()
	defer agent.Close()
	if supervisorCleanupStarted(agent) {
		t.Fatal("supervisor reported cleanup before sending its notice")
	}
	notifySupervisorCleanup(supervisor)
	if !supervisorCleanupStarted(agent) {
		t.Fatal("agent did not observe cleanup")
	}
	if !waitSupervisorRetry(supervisor) {
		t.Fatal("cleanup notice prevented retry while the agent was still alive")
	}
	_ = agent.Close()
	if waitSupervisorRetry(supervisor) {
		t.Fatal("supervisor would retry with no agent")
	}
}
