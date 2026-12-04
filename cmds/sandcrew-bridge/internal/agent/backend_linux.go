// SPDX-License-Identifier: Apache-2.0

//go:build linux

package agent

import (
	"bytes"
	"errors"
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
type linuxBackend struct{ unixBackend }

func newBackend(cmd *exec.Cmd) groupBackend {
	return linuxBackend{newUnixBackend(cmd)}
}

// Linux reports the child state change code in si_code.
const (
	cldExited = 1
	cldKilled = 2
	cldDumped = 3
)

func (b linuxBackend) observe() (Exit, bool) {
	var info unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, b.pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if err == nil {
			break
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		// The leader cannot be observed (ECHILD). Reap it with the
		// command so that its resources are released; nothing is left
		// to retain.
		return reapExit(b.cmd), false
	}
	return exitOfSiginfo(&info), true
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

// othersAlive scans /proc for a process of the group other than the leader. A
// zombie does not count: the retained leader is one, and a zombie member is
// gone for the purpose of the cleanup. It answers true when /proc cannot be
// read, which leaves the group to the SIGTERM and SIGKILL sequence.
func (b linuxBackend) othersAlive() bool {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return true
	}
	found := false
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid == b.pid {
			continue
		}
		data, err := os.ReadFile("/proc/" + entry.Name() + "/stat")
		if err != nil {
			// The process ended between the listing and the read.
			continue
		}
		state, pgrp, ok := parseProcStat(data)
		if !ok {
			// An unknown format: keep the group.
			found = true
			continue
		}
		if pgrp == b.pid && state != 'Z' && state != 'X' {
			return true
		}
	}
	return found
}

// parseProcStat returns the state and the process group of a /proc/<pid>/stat
// record: "pid (comm) state ppid pgrp ...". The command name can hold spaces
// and parentheses, so the fields start after the last ")".
func parseProcStat(data []byte) (state byte, pgrp int, ok bool) {
	end := bytes.LastIndexByte(data, ')')
	if end < 0 {
		return 0, 0, false
	}
	fields := bytes.Fields(data[end+1:])
	if len(fields) < 3 || len(fields[0]) != 1 {
		return 0, 0, false
	}
	pgrp, err := strconv.Atoi(string(fields[2]))
	if err != nil {
		return 0, 0, false
	}
	return fields[0][0], pgrp, true
}

func (b linuxBackend) release() { _ = b.cmd.Wait() }
