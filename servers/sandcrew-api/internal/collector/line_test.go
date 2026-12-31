// SPDX-License-Identifier: FSL-1.1-ALv2

package collector

import (
	"bytes"
	"context"
	"errors"
	"math"
	"runtime"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/delinoio/mono/internal/backoff"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/metrics"
)

func TestLogBehindStartsFreshBackoffAfterSequenceGap(t *testing.T) {
	t.Parallel()
	const minBackoff = 100 * time.Millisecond
	delay := backoff.Backoff{Min: minBackoff, Max: 800 * time.Millisecond}
	c := &Collector{streamGapThrottle: newRecoveryThrottle(delay), logBehindThrottle: newRecoveryThrottle(delay)}
	c.stored.Store(10)
	ctx := t.Context()

	if again, _, err := c.after(ctx, streamGap); err != nil || !again {
		t.Fatalf("first sequence-gap recovery got (%t, %v)", again, err)
	}
	start := time.Now()
	if again, _, err := c.after(ctx, streamGap); err != nil || !again {
		t.Fatalf("repeated sequence-gap recovery got (%t, %v)", again, err)
	}
	if elapsed := time.Since(start); elapsed < minBackoff*4/5 {
		t.Fatalf("sequence-gap retry did not establish backoff: %s", elapsed)
	}

	start = time.Now()
	if again, cause, err := c.after(ctx, logBehind); err != nil || !again || cause != metrics.ExecEnded {
		t.Fatalf("first log-behind recovery got (%t, %v, %v)", again, cause, err)
	}
	if elapsed := time.Since(start); elapsed >= minBackoff/2 {
		t.Fatalf("first log-behind recovery inherited sequence-gap backoff: %s", elapsed)
	}
}

func TestRecoveryThrottleCapsAndResetsWithVirtualSleep(t *testing.T) {
	t.Parallel()
	const minBackoff, maxBackoff = 10 * time.Millisecond, 40 * time.Millisecond
	throttle := newRecoveryThrottle(backoff.Backoff{Min: minBackoff, Max: maxBackoff})
	var waits []time.Duration
	sleep := func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}
	ctx := t.Context()
	if err := throttle.wait(ctx, 7, sleep); err != nil || len(waits) != 0 {
		t.Fatalf("first recovery waited: waits=%v err=%v", waits, err)
	}
	for range 4 {
		if err := throttle.wait(ctx, 7, sleep); err != nil {
			t.Fatal(err)
		}
	}
	if len(waits) != 4 || waits[0] < minBackoff*4/5 || waits[0] > minBackoff || waits[1] < minBackoff*8/5 || waits[1] > minBackoff*2 || waits[2] < maxBackoff*4/5 || waits[2] > maxBackoff || waits[3] > maxBackoff {
		t.Fatalf("backoff did not grow and cap: %v", waits)
	}
	if err := throttle.wait(ctx, 8, sleep); err != nil || len(waits) != 4 {
		t.Fatalf("new progress did not reset without waiting: waits=%v err=%v", waits, err)
	}
	if err := throttle.wait(ctx, 8, sleep); err != nil || len(waits) != 5 || waits[4] < minBackoff*4/5 || waits[4] > minBackoff {
		t.Fatalf("new failure did not restart at the minimum: waits=%v err=%v", waits, err)
	}
}

func TestRecoveryThrottleKeepsCauseHistorySeparate(t *testing.T) {
	t.Parallel()
	const minBackoff, maxBackoff = 10 * time.Millisecond, 40 * time.Millisecond
	delay := backoff.Backoff{Min: minBackoff, Max: maxBackoff}
	gap, logBehind := newRecoveryThrottle(delay), newRecoveryThrottle(delay)
	var waits []time.Duration
	sleep := func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}
	ctx := t.Context()
	if err := gap.wait(ctx, 11, sleep); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		if err := gap.wait(ctx, 11, sleep); err != nil {
			t.Fatal(err)
		}
	}
	count := len(waits)
	if err := logBehind.wait(ctx, 11, sleep); err != nil || len(waits) != count {
		t.Fatalf("first log-behind recovery inherited sequence-gap history: waits=%v err=%v", waits, err)
	}
	if err := logBehind.wait(ctx, 11, sleep); err != nil || len(waits) != count+1 || waits[count] < minBackoff*4/5 || waits[count] > minBackoff {
		t.Fatalf("repeated log-behind recovery did not start at the minimum: waits=%v err=%v", waits, err)
	}
}

func TestRecoveryThrottlePropagatesCancellation(t *testing.T) {
	t.Parallel()
	throttle := newRecoveryThrottle(backoff.Backoff{Min: time.Second, Max: 4 * time.Second})
	ctx, cancel := context.WithCancel(t.Context())
	if err := throttle.wait(ctx, 2, backoff.Sleep); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := throttle.wait(ctx, 2, backoff.Sleep); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
}

func TestLargeLineWaitCancellation(t *testing.T) {
	t.Parallel()
	largeLinePermit <- struct{}{}
	defer func() { <-largeLinePermit }()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	flushed, done := make(chan struct{}), make(chan error, 1)
	data := []byte(strings.Repeat(" ", largeLineBytes) + `{"credentialUpdate":{}}` + "\n")
	go func() {
		_, _, err := (&Collector{}).ingestLine(ctx, line{size: int64(len(data)), data: data}, metrics.Stream, func() error {
			close(flushed)
			return nil
		})
		done <- err
	}()
	select {
	case <-flushed:
	case <-time.After(5 * time.Second):
		t.Fatal("the collector did not flush before waiting")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the collector did not stop waiting")
	}
}

func TestSplitter(t *testing.T) {
	t.Parallel()
	type got struct {
		start, size int64
		data        string
	}
	input := "partial tail\nfirst\n\nthird" + strings.Repeat("x", 100) + "\nrest"
	for _, chunk := range []int{1, 3, 1000} {
		var s splitter
		s.reset(1000, true)
		var lines []got
		for data := []byte(input); len(data) > 0; {
			n := min(chunk, len(data))
			if err := s.write(data[:n], func(l line) error {
				lines = append(lines, got{l.start, l.size, string(l.data)})
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			data = data[n:]
		}
		if len(lines) != 3 || lines[0] != (got{1013, 6, "first\n"}) || lines[1] != (got{1019, 1, "\n"}) || lines[2].start != 1020 || lines[2].size != 106 {
			t.Fatal(chunk, lines)
		}
		if s.next() != 1000+int64(len(input)) || s.start != 1126 {
			t.Fatal(s.next(), s.start)
		}
	}
}

func TestLongLineMemory(t *testing.T) { //nolint:paralleltest // Not parallel: measures allocations across the process.
	var s splitter
	s.reset(0, false)
	chunk := bytes.Repeat([]byte("x"), 1<<20)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	count := 0
	emit := func(l line) error {
		count++
		if l.data != nil || l.size != 64<<20+1 {
			t.Fatal(l.size)
		}
		return nil
	}
	for range 64 {
		if err := s.write(chunk, emit); err != nil {
			t.Fatal(err)
		}
		if cap(s.buf) > 2*MaxLine {
			t.Fatal(cap(s.buf))
		}
	}
	runtime.ReadMemStats(&after)
	if n := after.TotalAlloc - before.TotalAlloc; n > 8*MaxLine {
		t.Fatal("allocated", n)
	}
	if err := s.write([]byte("\n"), emit); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestParse(t *testing.T) {
	t.Parallel()
	good := `{"sequence":"3","logEndOffset":"99","time":"2026-01-02T03:04:05Z","agentMessageChunk":{"content":{"text":"hi"}}}` + "\n"
	p := parse(line{start: 5, size: int64(len(good)), data: []byte(good)})
	if p.bad || p.end != 5+int64(len(good)) || p.stdoutOnly() {
		t.Fatal(p)
	}
	stored := new(pb.TranscriptEvent)
	if err := protojson.Unmarshal(p.encoded, stored); err != nil || stored.Sequence != 3 || stored.Time.AsTime().Year() != 2026 || stored.GetAgentMessageChunk().Content.GetText() != "hi" {
		t.Fatal(stored, err)
	}
	// A later minor version keeps its position.
	future := parse(line{data: []byte(`{"sequence":"4","futureEvent":{"a":1}}`)})
	if future.bad || protojson.Unmarshal(future.encoded, stored) != nil || stored.GetUnknownUpdate().GetSessionUpdate() != "sandcrew_unsupported_event" {
		t.Fatal(future)
	}
	for _, bad := range []string{"", " ", "[]", "x", `{"sequence":"-1"}`, `{"sequence":"9223372036854775808"}`, good[:20], strings.TrimSpace(good) + "{}"} {
		if p := parse(line{data: []byte(bad)}); !p.bad || p.reason != metrics.Unparsable {
			t.Fatal(bad)
		}
	}
	if p := parse(line{}); !p.bad || p.reason != metrics.LineTooLong {
		t.Fatal(p)
	}
	for _, only := range []string{`{"credentialUpdate":{"kind":3}}`, `{"sequence":"7","bridgeError":{"kind":"BRIDGE_ERROR_KIND_EVENT_LOG_WRITE_FAILED"}}`} {
		if p := parse(line{data: []byte(only)}); p.bad || !p.stdoutOnly() {
			t.Fatal(only)
		}
	}
	if p := parse(line{data: []byte(`{"sequence":"7","bridgeError":{"kind":"BRIDGE_ERROR_KIND_INPUT_INVALID"}}`)}); p.stdoutOnly() {
		t.Fatal("a logged error")
	}
}

// Every logged case keeps its content in the stored form.
func TestTranscriptEventCases(t *testing.T) {
	t.Parallel()
	fields := (&pb.BridgeEvent{}).ProtoReflect().Descriptor().Oneofs().ByName("event").Fields()
	for i := range fields.Len() {
		fd := fields.Get(i)
		ev := &pb.BridgeEvent{Sequence: 1}
		ev.ProtoReflect().Set(fd, ev.ProtoReflect().NewField(fd))
		out := transcriptEvent(ev)
		got := out.ProtoReflect().WhichOneof(out.ProtoReflect().Descriptor().Oneofs().ByName("event"))
		if fd.Name() == "credential_update" {
			continue
		}
		if got == nil || got.Number() != fd.Number() {
			t.Fatal(fd.Name(), got)
		}
	}
}

func TestIdentifier(t *testing.T) {
	t.Parallel()
	if got := *identifier("1.2\x00\n" + strings.Repeat("é", 200)); len([]rune(got)) != 100 || strings.ContainsAny(got, "\x00\n") {
		t.Fatal(got)
	}
	if d := age(time.Unix(math.MaxInt32, 0), &pb.BridgeEvent{}); d != 0 {
		t.Fatal(d)
	}
}
