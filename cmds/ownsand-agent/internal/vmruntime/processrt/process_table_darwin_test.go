// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"errors"
	"os/exec"
	"testing"
	"time"
)

// TestListProcessesBoundsOutputWait checks that a descendant of ps that holds
// the output pipe cannot block the listing past psWaitDelay, and that the
// incomplete listing is an error.
func TestListProcessesBoundsOutputWait(t *testing.T) { //nolint:paralleltest // Not parallel: t.Setenv changes PATH.
	installPSFixture(t, pipeHoldingPSScript(t))
	t.Setenv("PSFIXTURE_OUTPUT", "1 0 1")
	start := time.Now()
	procs, err := listProcesses(context.Background())
	if elapsed := time.Since(start); elapsed >= 3*time.Second {
		t.Fatalf("listProcesses blocked for %v; want about psWaitDelay (%v)", elapsed, psWaitDelay)
	}
	if procs != nil || !errors.Is(err, exec.ErrWaitDelay) {
		t.Fatalf("listProcesses = %v, %v; want nil, exec.ErrWaitDelay", procs, err)
	}
}
