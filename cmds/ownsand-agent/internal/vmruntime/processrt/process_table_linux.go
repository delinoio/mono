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
	return listProcProcesses(ctx, "/proc")
}

func workerStopped(ctx context.Context, pid int) (bool, error) {
	return procThreadsStopped(ctx, pid)
}

func listProcProcesses(ctx context.Context, procDir string) ([]process, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(procDir)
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
		data, err := os.ReadFile(procDir + "/" + entry.Name() + "/stat")
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			// The process exited between the directory listing and the read.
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
