// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"fmt"
	"strconv"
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

// probeProcess observes pid with `ps -o stat=,lstart= -p`. lstart is the start
// time with a resolution of one second.
func probeProcess(ctx context.Context, pid int) (processProbe, error) {
	ctx, cancel := context.WithTimeout(ctx, psTimeout)
	defer cancel()
	out, err := runPS(ctx, "-o", "stat=,lstart=", "-p", strconv.Itoa(pid))
	return parsePSProbe(out, err, ctx.Err())
}
