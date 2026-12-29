// SPDX-License-Identifier: Apache-2.0

//go:build linux

package agent

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// linuxBackend observes the leader exit with waitid(WEXITED|WNOWAIT), which
// leaves the exited leader unreaped. A zombie leader keeps its PID, and so its
// process group ID, reserved: until release, a group probe or signal cannot
// reach an unrelated group that reuses the number.
type linuxBackend struct {
	unixBackend
	proc procReader
}

func newBackend(cmd *exec.Cmd) groupBackend {
	return linuxBackend{unixBackend: newUnixBackend(cmd), proc: osProc{}}
}

// Linux reports the child state change code in si_code.
const (
	cldExited = 1
	cldKilled = 2
	cldDumped = 3
)

func (b linuxBackend) observe() (Exit, observation, error) {
	var info unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, b.pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if err == nil {
			break
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		// The leader cannot be observed (ECHILD: something else reaped
		// it).
		return Exit{}, observationLost, fmt.Errorf("waitid: %w", err)
	}
	return exitOfSiginfo(&info), observationRetained, nil
}

// exitOfSiginfo reads the exit state of a SIGCHLD-style siginfo. x/sys leaves
// the union that holds si_status opaque. The union starts after si_signo,
// si_errno and si_code, aligned to the pointer size (16 bytes on 64-bit and
// 12 bytes on 32-bit Linux), and begins with si_pid, si_uid and si_status.
func exitOfSiginfo(info *unix.Siginfo) Exit {
	header := 12
	if unsafe.Sizeof(uintptr(0)) == 8 {
		header = 16
	}
	status := *(*int32)(unsafe.Add(unsafe.Pointer(info), header+8))
	switch info.Code {
	case cldKilled, cldDumped:
		return Exit{Code: -1, Signal: syscall.Signal(status).String()}
	default:
		return Exit{Code: int(status)}
	}
}

// procReader is the view of the process table that othersAlive scans. The
// tests replace it to make a process end, or a zombie appear, between the
// listing and the read.
type procReader interface {
	// list returns the entry names of the process table directory.
	list() ([]string, error)
	// pgid returns the process group of a listed process. It is a single
	// system call, far cheaper than a /proc read, so the window between the
	// listing and the read stays small when the host starts and ends many
	// processes. It fails with ESRCH when the process has ended.
	pgid(pid int) (int, error)
	// stat returns the stat record of one listed entry.
	stat(name string) ([]byte, error)
}

// osProc reads the real /proc.
type osProc struct{}

func (osProc) list() ([]string, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name()
	}
	return names, nil
}

func (osProc) pgid(pid int) (int, error) { return unix.Getpgid(pid) }

func (osProc) stat(name string) ([]byte, error) {
	return os.ReadFile("/proc/" + name + "/stat")
}

// maxGroupScans bounds the passes of one othersAlive call. A pass is repeated
// only when the process table changed under it (see scanGroup), which is rare
// on a quiet host. A pass reads the state of the group members only; for every
// other process it reads just the group, so it is short. On a host where
// processes keep ending during every pass, the bound keeps the probe finite.
// After the last pass the group counts as alive, which leaves it to the SIGTERM
// and SIGKILL sequence; the next poll of the cleanup probes again, and the
// SIGKILL at the end of the grace period ends the group at the latest. Remove
// the bound only if the Linux backend gets an atomic membership query (for
// example a pidfd or cgroup based one).
const maxGroupScans = 16

// othersAlive scans /proc for a process of the group other than the leader. A
// zombie member with no remaining threads is gone for the purpose of the
// cleanup. It answers true when /proc cannot be read, which leaves the group
// to the SIGTERM and SIGKILL sequence.
//
// One pass over /proc is not atomic with fork: a member that ends after the
// listing, and the listing does not hold its child, hides a live descendant.
// A pass that finds no live member but saw an unsettled process vanish (the
// read of its group fails with ESRCH), or a zombie member that no earlier pass
// saw, is therefore repeated (at most maxGroupScans passes, then true). A
// process that a pass saw outside the group or as a zombie member cannot fork
// a member, so its later exit or reap changes nothing. Its process ID can name
// a new member in a later pass, though, so every pass reads the group of every
// listed process again. (A process outside the group that joins it with
// setpgid and then forks is not handled; the agent tools do not do that.) A
// group that holds only zombies ends after its second pass.
func (b linuxBackend) othersAlive() bool {
	history := scanHistory{ended: map[int]bool{}, zombies: map[processIdentity]bool{}}
	for range maxGroupScans {
		alive, changed := b.scanGroup(history)
		if alive {
			return true
		}
		if !changed {
			return false
		}
	}
	return true
}

// processIdentity names one process across passes. A process ID alone does
// not: the kernel reuses it after a reap. The start time tells the two apart.
type processIdentity struct {
	pid   int
	start uint64 // clock ticks after boot, from the stat record
}

// scanHistory is what the passes of one othersAlive call remember.
type scanHistory struct {
	// ended holds the process IDs that a pass saw outside the group or as a
	// zombie member. A later read of such an ID that finds no process does
	// not count as a change. That read cannot tell the earlier process from a
	// new one that got the ID and ended again, which needs the kernel to
	// cycle through all process IDs between two passes.
	ended map[int]bool
	// zombies holds the zombie members that a pass saw.
	zombies map[processIdentity]bool
}

// scanGroup makes one pass over /proc. alive reports a live member of the
// group other than the leader, or a state that cannot be judged. changed
// reports that the pass cannot prove the group empty: a listed process ended
// before the read of its group, a member ended before the read of its state,
// or a zombie member appeared that no earlier pass saw. It adds what it saw to
// history.
func (b linuxBackend) scanGroup(history scanHistory) (alive, changed bool) {
	names, err := b.proc.list()
	if err != nil {
		return true, false
	}
	for _, name := range names {
		pid, err := strconv.Atoi(name)
		if err != nil || pid == b.pid {
			continue
		}
		pgrp, err := b.proc.pgid(pid)
		if err != nil {
			if errors.Is(err, syscall.ESRCH) && !history.ended[pid] {
				// The process ended between the listing and the read.
				// It may have been a member that forked a child after
				// the listing.
				changed = true
			}
			continue
		}
		if pgrp != b.pid {
			history.ended[pid] = true
			continue
		}
		data, err := b.proc.stat(name)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
				// A member ended before its state was read.
				changed = true
				continue
			}
			// A member whose state cannot be read: keep the group.
			return true, false
		}
		stat, ok := parseProcStat(data)
		if !ok {
			// An unknown format: keep the group.
			return true, false
		}
		// The state describes the main thread, which can exit while other
		// threads of the same process are still running.
		if (stat.state != 'Z' && stat.state != 'X') || stat.threads > 1 {
			return true, false
		}
		if zombie := (processIdentity{pid: pid, start: stat.start}); !history.zombies[zombie] {
			history.zombies[zombie] = true
			changed = true
		}
		history.ended[pid] = true
	}
	return false, changed
}

type procStat struct {
	state   byte
	pgrp    int
	threads uint64
	start   uint64
}

// parseProcStat reads a /proc/<pid>/stat record. The command name can hold
// spaces and parentheses, so the fields start after the last ")".
func parseProcStat(data []byte) (procStat, bool) {
	end := bytes.LastIndexByte(data, ')')
	if end < 0 {
		return procStat{}, false
	}
	// fields[0] is field 3 of the record.
	fields := bytes.Fields(data[end+1:])
	if len(fields) < 20 || len(fields[0]) != 1 {
		return procStat{}, false
	}
	pgrp, err := strconv.Atoi(string(fields[2]))
	if err != nil {
		return procStat{}, false
	}
	threads, err := strconv.ParseUint(string(fields[17]), 10, 64) // num_threads, field 20
	if err != nil {
		return procStat{}, false
	}
	start, err := strconv.ParseUint(string(fields[19]), 10, 64) // starttime, field 22
	if err != nil {
		return procStat{}, false
	}
	return procStat{state: fields[0][0], pgrp: pgrp, threads: threads, start: start}, true
}

func (b linuxBackend) release() { _ = b.cmd.Wait() }
