// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"testing"
)

// guestSyncFailedMessage is the warning the runtime logs when the guest
// flush before a pause does not complete with a zero exit.
const guestSyncFailedMessage = "guest sync before pause failed"

// captureHandler is a slog.Handler that keeps every record in memory. Tests
// match records by level and message, never by their formatted text.
type captureHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *captureHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *captureHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}

// The runtime logger does not add attributes or groups through the handler,
// so a derived handler can share the same record list.
func (h *captureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureHandler) WithGroup(string) slog.Handler      { return h }

// matching returns the records that have the level and the message.
func (h *captureHandler) matching(level slog.Level, msg string) []slog.Record {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []slog.Record
	for _, r := range h.records {
		if r.Level == level && r.Message == msg {
			out = append(out, r)
		}
	}
	return out
}

// count returns how many records have the level and the message.
func (h *captureHandler) count(level slog.Level, msg string) int {
	return len(h.matching(level, msg))
}

// attr returns the value of the attribute with the key and whether the record
// has it.
func attr(r slog.Record, key string) (slog.Value, bool) {
	var (
		value slog.Value
		found bool
	)
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == key {
			value, found = a.Value, true
		}
		return !found
	})
	return value, found
}

// attrError returns the error attribute of the record, or nil when the
// attribute is missing or does not hold an error.
func attrError(r slog.Record) error {
	value, ok := attr(r, "error")
	if !ok {
		return nil
	}
	err, _ := value.Any().(error)
	return err
}

// newCapturingRuntime returns a runtime that logs into the returned handler.
func newCapturingRuntime(t *testing.T) (*Runtime, *captureHandler) {
	t.Helper()
	h := &captureHandler{}
	r, err := New(Options{Logger: slog.New(h)})
	if err != nil {
		t.Fatal(err)
	}
	return r, h
}

// newFlushCheckedRuntime returns a runtime for a test that expects every
// guest flush to succeed: the test fails at cleanup if the runtime logged
// that a guest sync failed, because Pause only logs that failure and goes on.
func newFlushCheckedRuntime(t *testing.T) *Runtime {
	t.Helper()
	r, h := newCapturingRuntime(t)
	t.Cleanup(func() {
		if n := h.count(slog.LevelWarn, guestSyncFailedMessage); n != 0 {
			t.Errorf("the runtime logged %q %d time(s), want none", guestSyncFailedMessage, n)
		}
	})
	return r
}

// guestSyncMissingStatusError is the error the guest sync reports when the
// guest ends the flush without an exit status.
const guestSyncMissingStatusError = "the command exited without a status"

// The guest sync warning names the cause of the failure. A guest that ends the
// flush without an exit status logs the missing-status error once, a stream that
// ends before any exit event logs a different error, and a zero exit logs no
// warning. In every case the runtime flushes before it sends the pause.
func TestPauseLogsGuestSyncWithoutExitStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// omitExitStatus and endStreamEarly configure the fake guest.
		omitExitStatus bool
		endStreamEarly bool
		// wantWarning is whether the runtime logs the generic sync warning.
		wantWarning bool
		// wantMissingStatus is whether that warning carries the missing-status
		// error.
		wantMissingStatus bool
	}{
		{name: "no exit status", omitExitStatus: true, wantWarning: true, wantMissingStatus: true},
		{name: "stream ends before an exit event", endStreamEarly: true, wantWarning: true},
		{name: "zero exit code"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, h := newCapturingRuntime(t)
			rec := &recorder{omitExitStatus: tc.omitExitStatus, endStreamEarly: tc.endStreamEarly}
			v := startFakeVM(t, r, "s6", rec)
			if err := r.Pause(context.Background(), v); err != nil {
				t.Fatal(err)
			}
			if want := []string{"exec sync", `api PATCH /vm {"state":"Paused"}`}; !slices.Equal(rec.list(), want) {
				t.Fatalf("pause events %q, want %q", rec.list(), want)
			}
			warnings := h.matching(slog.LevelWarn, guestSyncFailedMessage)
			if !tc.wantWarning {
				if len(warnings) != 0 {
					t.Fatalf("%d %q warnings, want none: %v", len(warnings), guestSyncFailedMessage, attrError(warnings[0]))
				}
				return
			}
			if len(warnings) != 1 {
				t.Fatalf("%d %q warnings, want 1", len(warnings), guestSyncFailedMessage)
			}
			if id, _ := attr(warnings[0], "sandbox_id"); id.String() != "s6" {
				t.Fatalf("warning sandbox_id %q, want s6", id.String())
			}
			err := attrError(warnings[0])
			if err == nil {
				t.Fatal("the sync warning has no error attribute")
			}
			if got := err.Error() == guestSyncMissingStatusError; got != tc.wantMissingStatus {
				t.Fatalf("warning error %q matches the missing-status error = %v, want %v", err, got, tc.wantMissingStatus)
			}
		})
	}
}
