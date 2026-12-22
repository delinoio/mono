// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"testing"
	"time"
)

// TestRecorderSealAndClose checks that the final snapshot contains every
// count added before it and that a count added after it is dropped with a
// log record, not kept in memory.
func TestRecorderSealAndClose(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	r := NewRecorder(slog.New(slog.NewJSONHandler(&logs, nil)))
	org := "0190f3a4-0000-7000-8000-000000000001"
	at := time.Date(2026, 11, 21, 10, 2, 0, 0, time.UTC)
	r.Add(org, classA, at, 2)
	if err := r.sealBatch(true, at); err != nil {
		t.Fatal(err)
	}
	batch := r.firstPending()
	if batch == nil {
		t.Fatal("final batch is missing from the pending queue after the final seal")
	}
	counts := batch.counts
	if got := counts[counterKey{org, classA, WindowStart(at).Unix()}]; got != 2 {
		t.Fatalf("final snapshot = %v, want 2 for the counter", counts)
	}
	logs.Reset()
	r.Add(org, classA, at, 7)
	if n := r.Pending(); n != 1 {
		t.Fatalf("pending after close = %d, want 1 (only the final batch)", n)
	}
	type lateUsageLog struct {
		Message        string `json:"msg"`
		OrganizationID string `json:"organization_id"`
		Meter          string `json:"meter"`
		WindowStart    string `json:"window_start"`
		Quantity       int64  `json:"quantity"`
	}
	decoder := json.NewDecoder(&logs)
	var got lateUsageLog
	if err := decoder.Decode(&got); err != nil {
		t.Fatalf("decode first late usage log: %v", err)
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		t.Fatalf("expected exactly one late usage log record, got extra data %q or error %v", extra, err)
	}
	want := lateUsageLog{
		Message:        "billing_usage_dropped_after_final_flush",
		OrganizationID: org,
		Meter:          "ownsand.class_a_rpc",
		WindowStart:    "2026-11-21T10:00:00Z",
		Quantity:       7,
	}
	if got != want {
		t.Errorf("late usage log = %+v, want %+v", got, want)
	}
	// A failed final flush keeps its batch; the recorder stays closed.
	r.Add(org, classA, at, 1)
	if got := r.firstPending(); got != batch || got.counts[counterKey{org, classA, WindowStart(at).Unix()}] != 2 {
		t.Errorf("pending batch = %+v, want the final batch with 2", got)
	}
	if n := r.Pending(); n != 1 {
		t.Errorf("pending after a late add = %d, want 1", n)
	}
}

// TestRecorderCloseKeepsPendingBatches checks that the final seal appends its
// batch after an older batch that no flush has applied yet. The older batch
// keeps its receipt ID and counts.
func TestRecorderCloseKeepsPendingBatches(t *testing.T) {
	t.Parallel()
	r := NewRecorder(slog.New(slog.DiscardHandler))
	org := "0190f3a4-0000-7000-8000-000000000001"
	at := time.Date(2026, 11, 21, 10, 2, 0, 0, time.UTC)
	key := counterKey{org, classA, WindowStart(at).Unix()}
	r.Add(org, classA, at, 2)
	if err := r.sealBatch(false, at); err != nil {
		t.Fatal(err)
	}
	older := r.firstPending()
	if older == nil {
		t.Fatal("older batch is missing from the pending queue after the first seal")
	}
	olderID := older.id
	r.Add(org, classA, at, 5)
	if err := r.sealBatch(true, at); err != nil {
		t.Fatal(err)
	}
	first := r.firstPending()
	if first == nil {
		t.Fatal("older batch is missing from the pending queue after the final seal")
	}
	if want := (map[counterKey]int64{key: 2}); first.id != olderID || !maps.Equal(first.counts, want) {
		t.Fatalf("first pending batch = %q %v, want the older batch %q %v", first.id, first.counts, olderID, want)
	}
	r.ack(first)
	final := r.firstPending()
	if final == nil {
		t.Fatal("final batch is missing from the pending queue after the older batch was acknowledged")
	}
	if want := (map[counterKey]int64{key: 5}); final.id == olderID || !maps.Equal(final.counts, want) {
		t.Errorf("final batch = %q %v, want an ID other than %q and %v", final.id, final.counts, olderID, want)
	}
}

// TestRecorderCloseEmpty checks that the final seal closes a recorder that
// has no live counters.
func TestRecorderCloseEmpty(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	r := NewRecorder(slog.New(slog.NewJSONHandler(&logs, nil)))
	at := time.Date(2026, 11, 21, 10, 2, 0, 0, time.UTC)
	if err := r.sealBatch(true, at); err != nil {
		t.Fatal(err)
	}
	r.Add("0190f3a4-0000-7000-8000-000000000001", classA, at, 7)
	if n := r.Pending(); n != 0 {
		t.Errorf("pending after a late add = %d, want 0", n)
	}
	var got struct {
		Message string `json:"msg"`
	}
	if err := json.Unmarshal(logs.Bytes(), &got); err != nil {
		t.Fatalf("decode late usage log %q: %v", logs.String(), err)
	}
	if got.Message != "billing_usage_dropped_after_final_flush" {
		t.Errorf("late usage log message = %q, want billing_usage_dropped_after_final_flush", got.Message)
	}
}
