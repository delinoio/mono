// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

func waitForProcessSandboxStarted(logs *logBuffer, sandboxID string, pid int, timeout time.Duration) error {
	return waitForProcessSandboxStartedFrom(logs.String, sandboxID, pid, timeout)
}

// waitForProcessSandboxStartedFrom polls snapshot for the launch record of the
// guest. A matching record counts only when the snapshot that contains it was
// confirmed within the budget: a snapshot that returns after the deadline
// reports a timeout even if it holds the record.
func waitForProcessSandboxStartedFrom(snapshot func() string, sandboxID string, pid int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		stderr := snapshot()
		// The deadline is read after the snapshot, so the time that the
		// snapshot itself took counts against the budget.
		remaining := time.Until(deadline)
		if remaining >= 0 && hasProcessSandboxStartedRecord(stderr, sandboxID, pid) {
			return nil
		}
		if remaining <= 0 {
			return fmt.Errorf("timed out waiting for process sandbox started for sandbox %q with guest PID %d\nstderr:\n%s", sandboxID, pid, stderr)
		}
		time.Sleep(min(20*time.Millisecond, remaining))
	}
}

func hasProcessSandboxStartedRecord(stderr, sandboxID string, pid int) bool {
	for line := range strings.Lines(stderr) {
		// The stderr copier can expose a record before its newline arrives.
		if !strings.HasSuffix(line, "\n") {
			return false
		}
		var event struct {
			Message   string `json:"msg"`
			SandboxID string `json:"sandbox_id"`
			PID       int    `json:"pid"`
		}
		if json.Unmarshal([]byte(line), &event) == nil &&
			event.Message == "process sandbox started" && event.SandboxID == sandboxID && event.PID == pid {
			return true
		}
	}
	return false
}
