// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// tickDispatchHook runs beforeWorker once when Tick logs that it claimed an
// end. Tick logs after it released the manager lock and before it starts the
// end worker, so beforeWorker runs while the end is queued with the reason
// that the tick selected.
type tickDispatchHook struct {
	slog.Handler
	beforeWorker func()
}

func (h *tickDispatchHook) Handle(_ context.Context, record slog.Record) error {
	// Only Tick logs these messages, on the goroutine that called it. Check
	// the message first, because end workers log concurrently.
	switch record.Message {
	case "sandbox TTL expired", "retrying sandbox cleanup":
		if run := h.beforeWorker; run != nil {
			h.beforeWorker = nil
			run()
		}
	}
	return nil
}

// TestQueuedTTLEndKeepsRecordedReason covers a caller delete that runs between
// the selection of a TTL end by Tick and the queued cleanup.
func TestQueuedTTLEndKeepsRecordedReason(t *testing.T) {
	t.Parallel()
	const (
		idleExpired = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED
		maxExpired  = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED
		byCaller    = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER
	)
	for _, tc := range []struct {
		name      string
		idle, max time.Duration
		// failedTTLEnd first records the TTL reason in a failed end, so that
		// the queued end is a retry.
		failedTTLEnd bool
		// callerDelete runs a caller delete while the end is queued. Its
		// runtime stop fails unless callerStops is set.
		callerDelete bool
		callerStops  bool
		want         ownsandv1.SandboxEndReason
		wantDeletes  int
	}{
		{name: "failed caller delete before idle cleanup", idle: 10 * time.Minute, max: time.Hour, callerDelete: true, want: byCaller, wantDeletes: 2},
		{name: "failed caller delete before max cleanup", idle: 10 * time.Minute, max: 10 * time.Minute, callerDelete: true, want: byCaller, wantDeletes: 2},
		{name: "failed caller delete before TTL retry", idle: 10 * time.Minute, max: time.Hour, failedTTLEnd: true, callerDelete: true, want: byCaller, wantDeletes: 3},
		{name: "successful caller delete before cleanup", idle: 10 * time.Minute, max: time.Hour, callerDelete: true, callerStops: true, want: byCaller, wantDeletes: 1},
		{name: "idle cleanup without caller delete", idle: 10 * time.Minute, max: time.Hour, want: idleExpired, wantDeletes: 1},
		{name: "max cleanup without caller delete", idle: 10 * time.Minute, max: 10 * time.Minute, want: maxExpired, wantDeletes: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hook := &tickDispatchHook{Handler: slog.NewTextHandler(io.Discard, nil)}
			e := newEnvWithLogger(t, slog.New(hook))
			id := e.create(tc.idle, tc.max).GetSandboxId()
			e.clk.Advance(11 * time.Minute)
			setDeleteFails := func(n int) {
				e.rt.mu.Lock()
				defer e.rt.mu.Unlock()
				e.rt.deleteFails = n
			}
			if tc.failedTTLEnd {
				setDeleteFails(1)
				e.m.Tick(t.Context(), false)
				waitFor(t, func() bool {
					e.m.mu.Lock()
					defer e.m.mu.Unlock()
					sb := e.m.sandboxes[id]
					return !sb.ending && sb.rec.State == ownsandv1.SandboxState_SANDBOX_STATE_DELETING
				})
			}
			var terminalRevision uint64
			if tc.callerDelete {
				hook.beforeWorker = func() {
					if !tc.callerStops {
						setDeleteFails(1)
					}
					entry, err := e.m.Delete(t.Context(), &ownsandv1.DeleteSandboxCommand{SandboxId: id})
					if tc.callerStops {
						if err != nil {
							t.Errorf("caller delete: %v", err)
							return
						}
						terminalRevision = entry.GetRevision().GetCounter()
					} else if err == nil {
						t.Error("caller delete succeeded despite the stop failure")
					}
				}
			}
			e.m.Tick(t.Context(), false)
			if hook.beforeWorker != nil {
				t.Fatal("Tick did not queue an end")
			}
			// Close waits for the queued end.
			if err := closeWithin(e.m, e.closeTimeout()); err != nil {
				t.Fatal(err)
			}

			var stored Record
			if err := e.st.LoadSandboxes(func(data []byte) error { return json.Unmarshal(data, &stored) }); err != nil {
				t.Fatal(err)
			}
			if stored.State != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || stored.EndReason != tc.want {
				t.Fatalf("stored record state %v reason %v, want DELETED %v", stored.State, stored.EndReason, tc.want)
			}
			if tc.callerStops && stored.Revision != terminalRevision {
				t.Errorf("queued end changed the terminal revision %d to %d", terminalRevision, stored.Revision)
			}
			entries := e.out.entriesOf(id)
			last := entries[len(entries)-1]
			if last.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || last.GetEndReason() != tc.want {
				t.Errorf("last reported state %v reason %v, want DELETED %v", last.GetState(), last.GetEndReason(), tc.want)
			}
			if got := endReason(e.m, id); got != tc.want {
				t.Errorf("end reason %v, want %v", got, tc.want)
			}
			e.ex.mu.Lock()
			ended := e.ex.ended[id]
			e.ex.mu.Unlock()
			if ended != tc.want {
				t.Errorf("exec tracker end reason %v, want %v", ended, tc.want)
			}
			if calls := e.rt.deleteCallCount(); calls != tc.wantDeletes {
				t.Errorf("runtime Delete calls %d, want %d", calls, tc.wantDeletes)
			}
		})
	}
}
