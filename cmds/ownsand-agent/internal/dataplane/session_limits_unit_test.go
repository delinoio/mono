// SPDX-License-Identifier: FSL-1.1-ALv2

package dataplane

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestSessionLimitsDefaults(t *testing.T) {
	t.Parallel()
	dp := New(Options{})
	t.Cleanup(dp.Close)

	got := SessionLimits{}.withDefaults()
	if got != (SessionLimits{MaxStreamsPerSession: 64, MaxSessions: 256}) {
		t.Fatalf("defaults %+v", got)
	}
	set := SessionLimits{MaxStreamsPerSession: 3, MaxSessions: 5}.withDefaults()
	if set != (SessionLimits{MaxStreamsPerSession: 3, MaxSessions: 5}) {
		t.Fatalf("explicit limits changed: %+v", set)
	}
	if got := dp.limits; got != DefaultSessionLimits() {
		t.Fatalf("data plane limits %+v", got)
	}
}

// documentedLimitRejectInterval is the documented rate limit of the capacity
// warning. The tests spell it out instead of reading limitRejectLogInterval,
// so a change of the production constant fails them.
const documentedLimitRejectInterval = 5 * time.Second

// The rejection log writes the first record at once, then at most one record
// per interval and kind, and carries the count of the suppressed rejections.
func TestLimitRejectLogRateLimit(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	var l limitRejectLog
	start := time.Unix(1_700_000_000, 0)
	if !l.note(logger, start, "stream", "s1", "b1", 64) {
		t.Fatal("first rejection not logged")
	}
	if l.note(logger, start.Add(5*time.Second-time.Nanosecond), "stream", "s1", "b1", 64) {
		t.Fatal("rejection 1ns before the 5s boundary logged")
	}
	if l.note(logger, start.Add(time.Second), "stream", "s2", "b1", 64) {
		t.Fatal("rejection inside the interval logged")
	}
	if !l.note(logger, start.Add(5*time.Second), "stream", "s3", "b1", 64) {
		t.Fatal("rejection at the 5s boundary not logged")
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d records, want 2: %s", len(lines), buf.String())
	}
	for _, want := range []string{`"session_id":"s3"`, `"sandbox_id":"b1"`, `"limit":64`, `"rejected":3`, `"kind":"stream"`} {
		if !strings.Contains(lines[1], want) {
			t.Fatalf("record %s lacks %s", lines[1], want)
		}
	}
}

// The data plane keeps one counter per kind: a session warning never
// suppresses a stream warning and the other way around, and each record counts
// only the rejections of its own kind.
func TestLimitRejectLogKindsAreIndependent(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	dp := New(Options{})
	t.Cleanup(dp.Close)
	start := time.Unix(1_700_000_000, 0)
	at := func(d time.Duration) time.Time { return start.Add(d) }
	session := func(d time.Duration) bool {
		return dp.sessionRejected.note(logger, at(d), "session", "s", "b", 256)
	}
	stream := func(d time.Duration) bool {
		return dp.streamRejected.note(logger, at(d), "stream", "s", "b", 64)
	}
	steps := []struct {
		name string
		do   func() bool
		want bool
	}{
		{"first session rejection", func() bool { return session(0) }, true},
		// The session warning at 0s must not suppress the first stream one.
		{"first stream rejection after a session warning", func() bool { return stream(time.Second) }, true},
		{"session inside its window", func() bool { return session(2 * time.Second) }, false},
		{"stream inside its window", func() bool { return stream(3 * time.Second) }, false},
		{"second session inside its window", func() bool { return session(documentedLimitRejectInterval - time.Nanosecond) }, false},
		{"session at its boundary", func() bool { return session(documentedLimitRejectInterval) }, true},
		// The stream window started at 1s, so 5s is still inside it even
		// though a session warning was just logged.
		{"stream inside its window after a session warning", func() bool { return stream(documentedLimitRejectInterval) }, false},
		{"stream 1ns before its boundary", func() bool { return stream(time.Second + documentedLimitRejectInterval - time.Nanosecond) }, false},
		{"stream at its boundary", func() bool { return stream(time.Second + documentedLimitRejectInterval) }, true},
		// A stream warning must not suppress the next session warning.
		{"session inside its second window", func() bool { return session(6 * time.Second) }, false},
		{"session at its second boundary", func() bool { return session(2 * documentedLimitRejectInterval) }, true},
	}
	for _, step := range steps {
		if got := step.do(); got != step.want {
			t.Fatalf("%s: logged = %v, want %v", step.name, got, step.want)
		}
	}
	type record struct {
		Kind     string `json:"kind"`
		Rejected int    `json:"rejected"`
	}
	var got []record
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var r record
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("record %q: %v", line, err)
		}
		got = append(got, r)
	}
	want := []record{
		{"session", 1},
		{"stream", 1},
		{"session", 3},
		{"stream", 4},
		{"session", 2},
	}
	if len(got) != len(want) {
		t.Fatalf("%d records, want %d: %s", len(got), len(want), buf.String())
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("record %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}
