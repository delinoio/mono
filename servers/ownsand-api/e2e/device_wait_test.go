// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// observations is a controllable view of the control plane for
// awaitDeviceReconciled.
type observations struct {
	mu         sync.Mutex
	online     []string
	reconciled map[string]bool
	listErr    error
}

func (o *observations) list(context.Context) ([]string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.online...), o.listErr
}

func (o *observations) isReconciled(id string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.reconciled[id]
}

func (o *observations) set(f func(o *observations)) {
	o.mu.Lock()
	defer o.mu.Unlock()
	f(o)
}

func waitFor(t *testing.T, timeout time.Duration, o *observations, skip map[string]bool) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return awaitDeviceReconciled(ctx, time.Millisecond, skip, o.list, o.isReconciled, "api", nil)
}

func TestWaitDeviceOnlineWithoutReconciliationDoesNotReturn(t *testing.T) {
	t.Parallel()
	// Fake time: the first list observation is made before the 100 ms
	// deadline however long the real scheduler takes to run it, so the error
	// always names the ONLINE device instead of "no new device is ONLINE".
	synctest.Test(t, func(t *testing.T) {
		o := &observations{online: []string{"dev-1"}}
		id, err := waitFor(t, 100*time.Millisecond, o, nil)
		if err == nil {
			t.Fatalf("returned %q for a device that is only ONLINE", id)
		}
		for _, want := range []string{"dev-1", "ONLINE", "agent_state_report", "process api"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q does not contain %q", err, want)
			}
		}
	})
}

func TestWaitDeviceNotOnlineMessage(t *testing.T) {
	t.Parallel()
	o := &observations{}
	_, err := waitFor(t, 50*time.Millisecond, o, nil)
	if err == nil {
		t.Fatal("returned without an online device")
	}
	if !strings.Contains(err.Error(), "no new device is ONLINE") || strings.Contains(err.Error(), "agent_state_report") {
		t.Errorf("error %q does not name the missing ONLINE state only", err)
	}
}

func TestWaitDeviceIgnoresReconciliationOfOtherDevice(t *testing.T) {
	t.Parallel()
	// Fake time, as in TestWaitDeviceOnlineWithoutReconciliationDoesNotReturn.
	synctest.Test(t, func(t *testing.T) {
		o := &observations{online: []string{"dev-1", "dev-2"}, reconciled: map[string]bool{"dev-2": true}}
		// dev-2 is known (an earlier agent), so only dev-1 counts.
		_, err := waitFor(t, 100*time.Millisecond, o, map[string]bool{"dev-2": true})
		if err == nil || !strings.Contains(err.Error(), "dev-1") {
			t.Fatalf("err = %v, want a timeout that names dev-1", err)
		}
	})
}

func TestWaitDeviceReturnsAfterReconciliation(t *testing.T) {
	t.Parallel()
	o := &observations{online: []string{"dev-1"}, reconciled: map[string]bool{}}
	go func() {
		time.Sleep(30 * time.Millisecond)
		o.set(func(o *observations) { o.reconciled["dev-1"] = true })
	}()
	id, err := waitFor(t, 10*time.Second, o, nil)
	if err != nil || id != "dev-1" {
		t.Fatalf("got %q, %v; want dev-1", id, err)
	}
}

func TestWaitDeviceListErrorIsReturned(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	o := &observations{listErr: boom}
	_, err := waitFor(t, 10*time.Second, o, nil)
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want it to wrap %v", err, boom)
	}
}

func TestWaitDeviceReadinessAgentExit(t *testing.T) {
	t.Parallel()
	for _, mode := range []helperMode{helperFail, helperBlock} {
		t.Run(string(mode), func(t *testing.T) {
			bin, args := helperArgs()
			agent := startProcess(t, &logSink{}, "agent0", []string{envHelperMode + "=" + string(mode)}, bin, args...)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if mode == helperFail {
				select {
				case <-agent.done:
				case <-ctx.Done():
					t.Fatal("agent did not exit")
				}
			}

			id, err := awaitDeviceReconciled(ctx, time.Minute, nil,
				func(ctx context.Context) ([]string, error) {
					if mode == helperFail {
						t.Fatal("ListDevices ran after the agent exited")
					}
					if err := agent.cmd.Process.Kill(); err != nil {
						t.Fatalf("kill agent: %v", err)
					}
					<-ctx.Done()
					return nil, ctx.Err()
				},
				func(string) bool { return false }, "api", agent)
			var exitErr *exec.ExitError
			if id != "" || !errors.Is(err, errProcessExited) || !errors.As(err, &exitErr) {
				t.Fatalf("got ID %q and error %v, want the agent's exit error", id, err)
			}
			if !strings.Contains(err.Error(), "process agent0") || !strings.Contains(err.Error(), exitErr.Error()) {
				t.Fatalf("error %q lacks the agent name or exit cause", err)
			}
			if mode == helperFail && exitErr.ExitCode() != 1 {
				t.Errorf("exit code = %d, want 1", exitErr.ExitCode())
			}
			if ctx.Err() != nil {
				t.Fatalf("agent exit did not interrupt the readiness wait: %v", ctx.Err())
			}
		})
	}
}

func TestWaitDeviceReadinessDeadline(t *testing.T) {
	t.Parallel()
	const timeout = time.Second
	noOnline := []string{"no new device is ONLINE"}
	noReport := []string{"dev-1", "ONLINE", "could not confirm its agent_state_report within the wait", "process api"}
	for _, tc := range []struct {
		name                string
		cancelBeforeWait    bool
		withoutTimer        bool
		lateList            bool
		lateReconciliation  bool
		wantID              string
		wantErr             error
		wantDiagnosticParts []string
		wantListCalls       int
		wantReconcileCalls  int
	}{
		{name: "late list", lateList: true, wantErr: context.DeadlineExceeded, wantDiagnosticParts: noOnline, wantListCalls: 1},
		{name: "list at deadline before timer", withoutTimer: true, lateList: true, wantErr: context.DeadlineExceeded, wantDiagnosticParts: noOnline, wantListCalls: 1},
		{name: "late reconciliation", lateReconciliation: true, wantErr: context.DeadlineExceeded, wantDiagnosticParts: noReport, wantListCalls: 1, wantReconcileCalls: 1},
		{name: "reconciliation at deadline before timer", withoutTimer: true, lateReconciliation: true, wantErr: context.DeadlineExceeded, wantDiagnosticParts: noReport, wantListCalls: 1, wantReconcileCalls: 1},
		{name: "already canceled", cancelBeforeWait: true, wantErr: context.Canceled, wantDiagnosticParts: noOnline},
		{name: "timely success", wantID: "dev-1", wantListCalls: 1, wantReconcileCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), timeout)
				defer cancel()
				if tc.withoutTimer {
					ctx = deadlineWithoutTimer{t.Context(), time.Now().Add(timeout)}
				}
				if tc.cancelBeforeWait {
					cancel()
				}
				waitForDeadline := func() {
					if tc.withoutTimer {
						time.Sleep(timeout)
						return
					}
					<-ctx.Done()
				}
				listCalls, reconcileCalls := 0, 0
				id, err := awaitDeviceReconciled(ctx, time.Millisecond, nil,
					func(context.Context) ([]string, error) {
						listCalls++
						if tc.lateList {
							waitForDeadline()
						}
						return []string{"dev-1"}, nil
					},
					func(string) bool {
						reconcileCalls++
						if tc.lateReconciliation {
							waitForDeadline()
						}
						return true
					}, "api", nil)
				if id != tc.wantID || !errors.Is(err, tc.wantErr) {
					t.Errorf("got ID %q, error %v, want ID %q and error %v", id, err, tc.wantID, tc.wantErr)
				}
				for _, part := range tc.wantDiagnosticParts {
					if err == nil || !strings.Contains(err.Error(), part) {
						t.Errorf("error %v does not contain %q", err, part)
					}
				}
				if listCalls != tc.wantListCalls || reconcileCalls != tc.wantReconcileCalls {
					t.Errorf("got %d list and %d reconciliation calls, want %d and %d", listCalls, reconcileCalls, tc.wantListCalls, tc.wantReconcileCalls)
				}
			})
		})
	}
}

func TestWaitDeviceRemembersOnlineObservation(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
		defer cancel()
		listCalls := 0
		id, err := awaitDeviceReconciled(ctx, time.Second, nil, func(context.Context) ([]string, error) {
			listCalls++
			if listCalls == 1 {
				return []string{"dev-1"}, nil
			}
			return nil, nil
		}, func(string) bool { return false }, "api", nil)
		if id != "" || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "device dev-1 was observed ONLINE") {
			t.Errorf("got ID %q, error %v, want timeout that names the previously online device", id, err)
		}
		if listCalls != 2 {
			t.Errorf("got %d list calls, want 2", listCalls)
		}
	})
}

func TestLogSinkStateReportMatching(t *testing.T) {
	t.Parallel()
	logs := &logSink{}
	add := func(lines ...string) {
		logs.mu.Lock()
		logs.lines = append(logs.lines, lines...)
		logs.mu.Unlock()
	}
	add(
		`api: {"level":"INFO","msg":"agent_state_report","device_id":"dev-other","sandboxes":0}`,
		`api: {"level":"INFO","msg":"agent_state_report_device_removed","device_id":"dev-1"}`,
		`api: not json agent_state_report dev-1`,
		`api-restarted: {"level":"INFO","msg":"agent_state_report","device_id":"dev-1"}`,
		`agent0: {"level":"INFO","msg":"agent_state_report","device_id":"dev-1"}`,
	)
	// Only the earlier process (api) and other devices or events so far: the
	// current process api-restarted has a report for dev-1, api has none.
	if logs.hasStateReport("api", "dev-1") {
		t.Error("api must not match: its only dev-1 lines are another event and a non-JSON line")
	}
	if !logs.hasStateReport("api-restarted", "dev-1") {
		t.Error("api-restarted must match its own report")
	}
	if logs.hasStateReport("api-restarted", "dev-other") {
		t.Error("a report of an earlier process must not match the restarted process")
	}
	if !logs.hasStateReport("api", "dev-other") {
		t.Error("api must match its own report for dev-other")
	}
	if logs.hasStateReport("agent", "dev-1") {
		t.Error("a process name is matched exactly, not as a prefix")
	}
}

func TestWaitForFreshAgentStateReport(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		logs := &logSink{}
		const sourceReport = `api: {"msg":"agent_state_report","device_id":"source"}`
		const disconnect = `api: {"msg":"agent_channel_disconnected","device_id":"source","current":true}`
		appendLines(logs, sourceReport, disconnect)
		beforeKill := logs.position()
		appendLines(logs,
			`api: {"msg":"agent_channel_disconnected","device_id":"source","current":false}`,
			`api: {"msg":"agent_channel_disconnected","device_id":"destination","current":true}`,
			sourceReport,
			disconnect,
			`api: {"msg":"agent_state_report","device_id":"destination"}`,
			`api-previous: {"msg":"agent_state_report","device_id":"source"}`,
		)
		position, err := logs.waitForAgentChannelEvent(ctx, "api", "source", agentChannelDisconnected, beforeKill)
		if err != nil || position != beforeKill+4 {
			t.Fatalf("disconnect position = %d, err = %v, want position %d", position, err, beforeKill+4)
		}

		result := make(chan error, 1)
		go func() {
			_, err := logs.waitForAgentChannelEvent(ctx, "api", "source", agentStateReport, position)
			result <- err
		}()
		synctest.Wait()
		select {
		case err := <-result:
			t.Fatalf("wait returned before a fresh source report: %v", err)
		default:
		}

		appendLines(logs, sourceReport)
		if err := <-result; err != nil {
			t.Fatalf("wait failed after a fresh source report: %v", err)
		}
	})
}

func TestWaitForAgentChannelEventDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		logs := &logSink{}
		_, err := logs.waitForAgentChannelEvent(ctx, "api-restarted", "destination", agentStateReport, logs.position())
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("wait returned %v, want context deadline exceeded", err)
		}
		for _, want := range []string{"api-restarted", "destination", "agent_state_report"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q does not contain %q", err, want)
			}
		}
	})
}

func TestWaitForAgentConfigurationMatchesProcessAndLimits(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		logs := &logSink{}
		agent := &proc{name: "agent0", done: make(chan struct{})}
		limits := &ownsandv1.DeviceLimitsInput{VcpuCount: proto.Int32(8), MemoryMib: proto.Int64(16384), DiskGib: proto.Int64(100)}
		const matching = `{"msg":"configuration received","vcpu_limit":8,"memory_mib_limit":16384,"disk_gib_limit":100}`
		appendLines(logs,
			`agent0: {"msg":"configuration received","vcpu_limit":0,"memory_mib_limit":0,"disk_gib_limit":0}`,
			`agent0: {"msg":"configuration received","vcpu_limit":4,"memory_mib_limit":16384,"disk_gib_limit":100}`,
			`agent0: {"msg":"configuration received","vcpu_limit":8,"memory_mib_limit":4096,"disk_gib_limit":100}`,
			`agent0: {"msg":"configuration received","vcpu_limit":8,"memory_mib_limit":16384,"disk_gib_limit":20}`,
			`agent0: {"msg":"another event","vcpu_limit":8,"memory_mib_limit":16384,"disk_gib_limit":100}`,
			"agent0: invalid JSON "+matching,
			"agent01: "+matching,
		)

		result := make(chan error, 1)
		go func() { result <- logs.waitForAgentLimits(t.Context(), agent, "dev-1", limits) }()
		synctest.Wait()
		select {
		case err := <-result:
			t.Fatalf("wait returned before the target process logged the expected limits: %v", err)
		default:
		}

		appendLines(logs, "agent0: "+matching)
		if err := <-result; err != nil {
			t.Fatalf("wait failed after the target process logged the expected limits: %v", err)
		}
	})
}

func TestWaitForAgentConfigurationFailsWithoutMatch(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		signal  func(context.CancelFunc, chan struct{})
		cause   error
		elapsed time.Duration
	}{
		{name: "process exit", signal: func(_ context.CancelFunc, done chan struct{}) { close(done) }, cause: errProcessExited},
		{name: "startup canceled", signal: func(cancel context.CancelFunc, _ chan struct{}) { cancel() }, cause: context.Canceled},
		{name: "device readiness deadline", cause: context.DeadlineExceeded, elapsed: deviceWaitTimeout},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				logs := &logSink{}
				agent := &proc{name: "agent0", done: make(chan struct{})}
				limits := &ownsandv1.DeviceLimitsInput{VcpuCount: proto.Int32(8), MemoryMib: proto.Int64(16384), DiskGib: proto.Int64(100)}
				start := time.Now()
				result := make(chan error, 1)
				go func() { result <- logs.waitForAgentLimits(ctx, agent, "dev-1", limits) }()
				synctest.Wait()
				if tt.signal != nil {
					tt.signal(cancel, agent.done)
				}
				err := <-result
				if !errors.Is(err, tt.cause) {
					t.Fatalf("wait returned %v, want %v", err, tt.cause)
				}
				if elapsed := time.Since(start); elapsed != tt.elapsed {
					t.Errorf("wait failed after %v, want %v", elapsed, tt.elapsed)
				}
				for _, want := range []string{"dev-1", "agent0", "configuration received", "vcpu_limit=8", "memory_mib_limit=16384", "disk_gib_limit=100"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error %q does not contain %q", err, want)
					}
				}
			})
		})
	}
}

// scanStall is how long the agent limits cases below let a wait block in the
// log scan, which they hold on the sink mutex, before the context ends. The
// agent limits wait scans before it checks the context, so a sleep is enough
// to order them. The channel event waiter checks the context before the scan
// too, so its cases below use a scan hook that signals entry instead.
const scanStall = 150 * time.Millisecond

func TestWaitForLogMatchDuringScanRejectsEndedContext(t *testing.T) {
	t.Parallel()
	const configLine = `agent0: {"msg":"configuration received","vcpu_limit":8,"memory_mib_limit":16384,"disk_gib_limit":100}`
	const eventLine = `api: {"msg":"agent_state_report","device_id":"dev-1"}`
	limits := &ownsandv1.DeviceLimitsInput{VcpuCount: proto.Int32(8), MemoryMib: proto.Int64(16384), DiskGib: proto.Int64(100)}
	for _, tc := range []struct {
		name string
		// newContext returns the wait context and the function that ends it.
		newContext func(t *testing.T) (context.Context, func())
		want       error
	}{
		{name: "canceled during the scan", want: context.Canceled, newContext: func(t *testing.T) (context.Context, func()) {
			ctx, cancel := context.WithCancel(t.Context())
			return ctx, func() { time.Sleep(scanStall); cancel(); time.Sleep(scanStall) }
		}},
		{name: "deadline passes before the timer runs", want: context.DeadlineExceeded, newContext: func(t *testing.T) (context.Context, func()) {
			// The embedded context never fires, so only Deadline() can reveal the expiry.
			return deadlineWithoutTimer{t.Context(), time.Now().Add(scanStall)}, func() { time.Sleep(2 * scanStall) }
		}},
	} {
		t.Run("agent limits/"+tc.name, func(t *testing.T) {
			t.Parallel()
			logs := &logSink{}
			appendLines(logs, configLine, eventLine)
			ctx, endContext := tc.newContext(t)
			logs.mu.Lock()
			result := make(chan error, 1)
			go func() {
				result <- logs.waitForAgentLimits(ctx, &proc{name: "agent0", done: make(chan struct{})}, "dev-1", limits)
			}()
			endContext()
			logs.mu.Unlock()
			if err := <-result; !errors.Is(err, tc.want) {
				t.Fatalf("wait returned %v for a match found after the context ended, want %v", err, tc.want)
			}
		})
	}

	for _, tc := range []struct {
		name string
		// newContext returns the wait context, which the test ends through
		// end after the waiter entered the scan.
		newContext func(t *testing.T) (ctx context.Context, end func())
		want       error
	}{
		{name: "canceled during the scan", want: context.Canceled, newContext: func(t *testing.T) (context.Context, func()) {
			ctx, cancel := context.WithCancel(t.Context())
			return ctx, cancel
		}},
		{name: "deadline passes before the timer runs", want: context.DeadlineExceeded, newContext: func(t *testing.T) (context.Context, func()) {
			// The embedded context never fires and the fake clock reaches the
			// deadline while ctx.Err() is still nil, so only Deadline() can
			// reveal the expiry.
			const timeout = time.Minute
			ctx := deadlineWithoutTimer{t.Context(), time.Now().Add(timeout)}
			return ctx, func() { time.Sleep(2 * timeout) }
		}},
	} {
		t.Run("channel event/"+tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				logs := &logSink{}
				appendLines(logs, configLine, eventLine)
				ctx, endContext := tc.newContext(t)
				entered := make(chan struct{})
				release := make(chan struct{})
				// The hook signals that the waiter passed its context check
				// before the scan, then holds the scan until the context ended.
				scan := func(name, deviceID string, want agentChannelEvent, position int) (int, bool) {
					close(entered)
					<-release
					return logs.findAgentChannelEvent(name, deviceID, want, position)
				}
				result := make(chan error, 1)
				go func() {
					_, err := logs.waitForAgentChannelEventWith(ctx, scan, "api", "dev-1", agentStateReport, 0)
					result <- err
				}()
				<-entered
				if err := ctx.Err(); err != nil && tc.want == context.DeadlineExceeded {
					t.Fatalf("context ended with %v before the deadline case reached the deadline through Deadline() only", err)
				}
				endContext()
				close(release)
				if err := <-result; !errors.Is(err, tc.want) {
					t.Fatalf("wait returned %v for a match found after the context ended, want %v", err, tc.want)
				}
			})
		})
	}
}

func TestWaitForLogMatchBeforeDeadlineSucceeds(t *testing.T) {
	t.Parallel()
	ctx := deadlineWithoutTimer{t.Context(), time.Now().Add(time.Hour)}
	logs := &logSink{}
	appendLines(logs,
		`api: {"msg":"agent_state_report","device_id":"dev-1"}`,
		`agent0: {"msg":"configuration received","vcpu_limit":8,"memory_mib_limit":16384,"disk_gib_limit":100}`,
	)
	if next, err := logs.waitForAgentChannelEvent(ctx, "api", "dev-1", agentStateReport, 0); err != nil || next != 1 {
		t.Fatalf("channel wait returned position %d, error %v, want 1 and no error", next, err)
	}
	limits := &ownsandv1.DeviceLimitsInput{VcpuCount: proto.Int32(8), MemoryMib: proto.Int64(16384), DiskGib: proto.Int64(100)}
	if err := logs.waitForAgentLimits(ctx, &proc{name: "agent0", done: make(chan struct{})}, "dev-1", limits); err != nil {
		t.Fatalf("limits wait failed with an on-time match: %v", err)
	}
}
