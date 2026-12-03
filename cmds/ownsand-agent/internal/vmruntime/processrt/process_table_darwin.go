// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"fmt"
)

func listProcesses(ctx context.Context) ([]process, error) {
	ctx, cancel := context.WithTimeout(ctx, psTimeout)
	defer cancel()
	out, err := runPS(ctx, "-A", "-o", "pid=,ppid=,pgid=")
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	return parseProcessList(out)
}

func workerStopped(ctx context.Context, pid int) (bool, error) {
	return psStopped(ctx, pid)
}
