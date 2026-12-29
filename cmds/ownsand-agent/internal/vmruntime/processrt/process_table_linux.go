// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"syscall"
)

func listProcesses(ctx context.Context) ([]process, error) {
	proc, err := openVisibleProc()
	if err != nil {
		return nil, err
	}
	defer proc.Close()
	procs, err := readProcProcesses(ctx, proc)
	if err != nil {
		return nil, err
	}
	return procs, checkProcVisibility(proc)
}

func workerStopped(ctx context.Context, pid int) (bool, error) {
	return procThreadsStopped(ctx, pid)
}

// probeProcess observes pid in /proc. The start time is field 22 of
// /proc/<pid>/stat, in clock ticks since boot.
func probeProcess(ctx context.Context, pid int) (processProbe, error) {
	if err := ctx.Err(); err != nil {
		return processProbe{}, err
	}
	proc, err := openVisibleProc()
	if err != nil {
		return processProbe{}, err
	}
	defer proc.Close()
	data, err := readProcFile(proc, strconv.Itoa(pid)+"/stat")
	if visibilityErr := checkProcVisibility(proc); visibilityErr != nil {
		return processProbe{}, visibilityErr
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
		return processProbe{}, nil
	}
	if err != nil {
		return processProbe{}, fmt.Errorf("read stat of PID %d: %w", pid, err)
	}
	return parseProcProbe(data)
}

// parseProcProbe reads the state and the start time from the contents of
// /proc/<pid>/stat. The fields after the last ')' start at field 3 (state), so
// the start time (field 22) is the 20th of them.
func parseProcProbe(data []byte) (processProbe, error) {
	end := bytes.LastIndexByte(data, ')')
	if end < 0 {
		return processProbe{}, errors.New("no command name")
	}
	fields := bytes.Fields(data[end+1:])
	if len(fields) < 20 || len(fields[0]) != 1 {
		return processProbe{}, errors.New("missing state or start time")
	}
	return processProbe{exists: true, dead: fields[0][0] == 'Z' || fields[0][0] == 'X' || fields[0][0] == 'x', start: string(fields[19])}, nil
}

func listProcProcesses(ctx context.Context, procDir string) ([]process, error) {
	proc, err := os.Open(procDir)
	if err != nil {
		return nil, fmt.Errorf("open process directory: %w", err)
	}
	defer proc.Close()
	return readProcProcesses(ctx, proc)
}

func readProcProcesses(ctx context.Context, proc *os.File) ([]process, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entries, err := proc.ReadDir(-1)
	if err != nil {
		return nil, fmt.Errorf("list process directory: %w", err)
	}
	procs := make([]process, 0, len(entries))
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 || !entry.IsDir() {
			continue
		}
		data, err := readProcFile(proc, entry.Name()+"/stat")
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			// The process exited between the directory listing and the read.
			continue
		}
		if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
			// The kernel hides the details of processes of other users
			// (hidepid mounts). Record the PID without details so that
			// callers fail only when a process they require is unreadable.
			procs = append(procs, process{pid: pid, ppid: -1, pgid: -1, unreadable: true})
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read stat of PID %d: %w", pid, err)
		}
		p, err := parseProcProcess(pid, data)
		if err != nil {
			return nil, fmt.Errorf("parse stat of PID %d: %w", pid, err)
		}
		procs = append(procs, p)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return procs, nil
}

func parseProcProcess(pid int, data []byte) (process, error) {
	// The command name may contain spaces and parentheses. The fields after
	// its closing parenthesis begin with state, parent PID, and group ID.
	end := bytes.LastIndexByte(data, ')')
	if end < 0 {
		return process{}, errors.New("no command name")
	}
	fields := bytes.Fields(data[end+1:])
	if len(fields) < 3 || len(fields[0]) != 1 {
		return process{}, errors.New("missing state, parent PID, or group ID")
	}
	ppid, err := strconv.Atoi(string(fields[1]))
	if err != nil {
		return process{}, fmt.Errorf("invalid parent PID: %w", err)
	}
	pgid, err := strconv.Atoi(string(fields[2]))
	if err != nil {
		return process{}, fmt.Errorf("invalid group ID: %w", err)
	}
	return process{pid: pid, ppid: ppid, pgid: pgid}, nil
}
