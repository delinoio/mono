// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func TestRecoverSessionRejectsUnprovenSessionWithReapedLeader(t *testing.T) {
	t.Parallel()
	leader := exec.Command("sh", "-c", "sleep 60 >/dev/null 2>&1 & echo $!")
	leader.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	output, err := leader.Output()
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(output)))
	if err != nil {
		t.Fatal(err)
	}
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0)
		_ = unix.Close(fd)
	})
	sid := leader.ProcessState.Pid()
	if got, err := unix.Getsid(pid); got != sid || err != nil {
		t.Fatalf("fixture session = %d, %v; want %d", got, err, sid)
	}
	cleanup := guestCleanup{}
	if err := cleanup.recoverSession(t.Context(), identifiedProcess{pid: sid, start: "earlier"}, nil, 0); !errors.Is(err, errSessionReservationLost) {
		t.Errorf("cleanup returned %v for an unproven session", err)
	}
	waitState(t, "unrelated session member", pid, "S", "R")
}

func TestRecoverSessionRepeatsListingAfterFork(t *testing.T) {
	t.Parallel()
	secondScan := errors.New("second scan")
	calls := 0
	list := func(context.Context) ([]int, error) {
		calls++
		if calls == 2 {
			return nil, secondScan
		}
		return []int{4242}, nil
	}
	var starts uint64
	err := scanGuestSession(t.Context(), list, func() (uint64, error) {
		starts++
		return starts, nil
	}, func() error { return nil }, func(int) (bool, error) {
		// The only listed member exited before it could be inspected.
		return false, nil
	})
	if !errors.Is(err, secondScan) {
		t.Fatalf("cleanup returned %v after %d scans; want the follow-up scan", err, calls)
	}
}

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
	pending, err := killSessionMember(pid, pid, func() error { return errSessionReservationLost })
	if !errors.Is(err, errSessionReservationLost) || pending {
		t.Fatalf("cleanup of reused session ID %d = %v, %v; want an unconfirmed result and no signal", pid, pending, err)
	}
}

func TestSignalLinuxWorkersRequiresKeeperAfterBindingTarget(t *testing.T) {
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
	checks := 0
	err := signalLinuxWorkerInventory(t.Context(), []process{{pid: pid, pgid: pid}}, []int{pid}, sigKill, pid, func() error {
		checks++
		if checks == 1 {
			return nil
		}
		return errSessionReservationLost
	})
	if !errors.Is(err, errSessionReservationLost) {
		t.Fatalf("signal returned %v after the keeper exited", err)
	}
	waitState(t, "process with recycled group ID", pid, "R", "S")
}

func TestScanGuestSessionKeepsCheckingSignaledMember(t *testing.T) {
	t.Parallel()
	const pid = 4242
	checks := 0
	err := scanGuestSession(t.Context(), func(context.Context) ([]int, error) {
		return []int{pid}, nil
	}, func() (uint64, error) {
		return 10, nil
	}, func() error { return nil }, func(gotPID int) (bool, error) {
		if gotPID != pid {
			t.Errorf("examined PID %d; want %d", gotPID, pid)
		}
		checks++
		// A successful SIGKILL call only queues the signal. A member of the
		// same group can still be running on the next pass.
		return checks < 3, nil
	})
	if err != nil || checks != 3 {
		t.Fatalf("session cleanup = %v after %d checks; want verified exit on the third check", err, checks)
	}
}

func TestDeleteCleansSessionAfterKeeperExit(t *testing.T) {
	t.Parallel()
	for _, duringListing := range []bool{false, true} {
		name := "before Delete"
		if duringListing {
			name = "during worker listing"
		}
		t.Run(name, func(t *testing.T) {
			rt := newRuntime(t)
			rt.logger = slog.New(slog.NewTextHandler(t.Output(), nil))
			v := createSandbox(t, rt).(*vm)
			shell, sleeper := startWorker(t, v)
			bystander := exec.Command("sleep", "60")
			bystander.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			if err := bystander.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = bystander.Process.Kill()
				_ = bystander.Wait()
			})
			procs, err := listProcesses(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			var keeper int
			for _, p := range procs {
				if v.helper.excludeProcess(p) {
					keeper = p.pid
					break
				}
			}
			if keeper <= 1 {
				t.Fatal("guest session keeper was not identified")
			}
			keeperProcess, err := os.FindProcess(keeper)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = keeperProcess.Release() })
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
			killKeeper := func() {
				if err := keeperProcess.Kill(); err != nil {
					t.Fatalf("kill keeper: %v", err)
				}
				waitState(t, "session keeper", keeper, "")
			}
			if duringListing {
				v.listProcesses = func(ctx context.Context) ([]process, error) {
					v.listProcesses = nil
					killKeeper()
					return listProcesses(ctx)
				}
			} else {
				killKeeper()
			}
			if err := rt.Delete(t.Context(), v.SandboxID()); err != nil {
				t.Fatalf("Delete after keeper exit: %v", err)
			}
			mustNotExist(t, v.dir)
			waitState(t, "shell after Delete", shell, "")
			waitState(t, "sleep after Delete", sleeper, "")
			waitState(t, "unrelated process after Delete", bystander.Process.Pid, "R", "S")
		})
	}
}

func TestDeleteKillsExecWorkersAfterSupervisorKill(t *testing.T) {
	t.Parallel()
	rt := newRuntime(t)
	rt.logger = slog.New(slog.NewTextHandler(t.Output(), nil))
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
	var supervisorPID, keeperPID int
	for _, p := range procs {
		if p.pid == v.helper.pid {
			supervisorPID = p.ppid
		}
		if v.helper.excludeProcess(p) {
			keeperPID = p.pid
		}
	}
	if supervisorPID <= 1 || supervisorPID == os.Getpid() {
		t.Fatalf("could not identify the supervisor of helper %d: parent PID %d", v.helper.pid, supervisorPID)
	}
	if keeperPID <= 1 {
		t.Fatal("guest session keeper was not identified")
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
	for _, pid := range []int{shell, sleeper, keeperPID} {
		waitState(t, "guest session member after Delete", pid, "")
	}
}
