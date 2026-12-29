// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
)

func TestKillSessionMemberIgnoresReusedLeaderPID(t *testing.T) {
	t.Parallel()
	bystander := exec.Command("sleep", "60")
	bystander.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := bystander.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = bystander.Process.Kill()
		_ = bystander.Wait()
	})
	pid := bystander.Process.Pid
	pending, err := killSessionMember(t.Context(), identifiedProcess{pid: pid, start: "earlier"}, pid)
	if err != nil || pending {
		t.Fatalf("cleanup of reused session ID %d = %v, %v; want no signal", pid, pending, err)
	}
}

func TestDeleteKillsExecWorkersAfterSupervisorKill(t *testing.T) {
	rt := newRuntime(t)
	v := createSandbox(t, rt).(*vm)
	shell, sleeper := startWorker(t, v)
	for _, pid := range []int{shell, sleeper} {
		worker, err := os.FindProcess(pid)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = worker.Kill()
			_ = worker.Release()
		})
	}
	procs, err := listProcesses(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var supervisorPID int
	for _, p := range procs {
		if p.pid == v.helper.pid {
			supervisorPID = p.ppid
			break
		}
	}
	if supervisorPID <= 1 || supervisorPID == os.Getpid() {
		t.Fatalf("could not identify the supervisor of helper %d: parent PID %d", v.helper.pid, supervisorPID)
	}
	if err := syscall.Kill(supervisorPID, syscall.SIGKILL); err != nil {
		t.Fatalf("kill supervisor: %v", err)
	}
	select {
	case <-v.completion():
	case <-t.Context().Done():
		t.Fatal("supervisor completion was not reported")
	}

	if err := rt.Delete(t.Context(), v.SandboxID()); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	mustNotExist(t, v.dir)
	for _, pid := range []int{shell, sleeper} {
		waitState(t, "worker after Delete", pid, "")
	}
}
