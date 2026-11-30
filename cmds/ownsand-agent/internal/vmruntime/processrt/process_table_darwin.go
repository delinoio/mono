// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"fmt"
	"os/exec"
)

func listProcesses(ctx context.Context) ([]process, error) {
	ctx, cancel := context.WithTimeout(ctx, psTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-A", "-o", "pid=,ppid=,pgid=").Output()
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	return parseProcessList(out)
}

func workerStopped(ctx context.Context, pid int) (bool, error) {
	return psStopped(ctx, pid)
}
