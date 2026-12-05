// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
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

func TestWaitForProcessSandboxStarted(t *testing.T) {
	const (
		sandboxID = "sandbox-1"
		pid       = 123
		record    = `{"pid": 123, "msg": "process sandbox started", "sandbox_id": "sandbox-1"}` + "\n"
	)
	for _, tc := range []struct {
		name       string
		firstWrite string
	}{
		{name: "delayed record"},
		{name: "split record", firstWrite: record[:7]},
		{name: "delayed newline", firstWrite: strings.TrimSuffix(record, "\n")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const delay = 50 * time.Millisecond
				var logs logBuffer
				fmt.Fprint(&logs, tc.firstWrite)
				done := make(chan struct{})
				go func() {
					defer close(done)
					time.Sleep(delay)
					fmt.Fprint(&logs, record[len(tc.firstWrite):])
				}()
				start := time.Now()
				err := waitForProcessSandboxStarted(&logs, sandboxID, pid, time.Second)
				elapsed := time.Since(start)
				<-done
				if err != nil {
					t.Fatal(err)
				}
				if elapsed < delay {
					t.Fatalf("accepted a record before the final write after %s", elapsed)
				}
			})
		})
	}

	t.Run("unrelated records time out", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const timeout = 45 * time.Millisecond
			const stderr = `non-JSON stderr
{"msg":"process sandbox started","sandbox_id":"sandbox-1","pid":1234}
{"msg":"another event","sandbox_id":"sandbox-1","pid":123}
{"msg":"process sandbox started","sandbox_id":"other","pid":123}
{"msg":"process sandbox started","sandbox_id":"sandbox-1","pid":"123"}
{"msg":"process sandbox started","sandbox_id":"sandbox-1","pid":123.0}
`
			var logs logBuffer
			fmt.Fprint(&logs, stderr)
			start := time.Now()
			err := waitForProcessSandboxStarted(&logs, sandboxID, pid, timeout)
			if err == nil || !strings.Contains(err.Error(), `sandbox "sandbox-1" with guest PID 123`) ||
				!strings.Contains(err.Error(), stderr) {
				t.Fatalf("timeout error = %v, want sandbox ID, PID and stderr", err)
			}
			if elapsed := time.Since(start); elapsed != timeout {
				t.Fatalf("wait lasted %s, want %s", elapsed, timeout)
			}
			fmt.Fprint(&logs, record)
			if err := waitForProcessSandboxStarted(&logs, sandboxID, pid, timeout); err != nil {
				t.Fatal(err)
			}
		})
	})

	// The snapshot function stands in for a log read that stalls: the record
	// is complete and matching, but the read returns after the deadline.
	t.Run("record confirmed after the deadline is rejected", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const timeout = 45 * time.Millisecond
			start := time.Now()
			err := waitForProcessSandboxStartedFrom(func() string {
				time.Sleep(timeout + time.Millisecond)
				return record
			}, sandboxID, pid, timeout)
			if err == nil || !strings.Contains(err.Error(), `sandbox "sandbox-1" with guest PID 123`) ||
				!strings.Contains(err.Error(), record) {
				t.Fatalf("error = %v, want a timeout naming sandbox ID, PID and stderr", err)
			}
			if elapsed := time.Since(start); elapsed != timeout+time.Millisecond {
				t.Fatalf("wait lasted %s, want one snapshot of %s", elapsed, timeout+time.Millisecond)
			}
		})
	})

	t.Run("record confirmed within the deadline is accepted", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const timeout = 45 * time.Millisecond
			for _, snapshotTime := range []time.Duration{timeout - time.Millisecond, timeout} {
				start := time.Now()
				err := waitForProcessSandboxStartedFrom(func() string {
					time.Sleep(snapshotTime)
					return record
				}, sandboxID, pid, timeout)
				if err != nil {
					t.Fatalf("snapshot of %s: %v", snapshotTime, err)
				}
				if elapsed := time.Since(start); elapsed != snapshotTime {
					t.Fatalf("snapshot of %s: wait lasted %s", snapshotTime, elapsed)
				}
			}
		})
	})

	t.Run("record written after the deadline is rejected", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const timeout = 45 * time.Millisecond
			var logs logBuffer
			done := make(chan struct{})
			go func() {
				defer close(done)
				time.Sleep(timeout + time.Millisecond)
				fmt.Fprint(&logs, record)
			}()
			err := waitForProcessSandboxStarted(&logs, sandboxID, pid, timeout)
			<-done
			if err == nil {
				t.Fatal("accepted a record that appeared after the deadline")
			}
		})
	})
}
