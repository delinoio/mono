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

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/metrics"
)

func TestLargeLineWaitCancellation(t *testing.T) {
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

func TestLongLineMemory(t *testing.T) {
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
	if got := *identifier("1.2\x00\n" + strings.Repeat("é", 200)); len([]rune(got)) != 100 || strings.ContainsAny(got, "\x00\n") {
		t.Fatal(got)
	}
	if d := age(time.Unix(math.MaxInt32, 0), &pb.BridgeEvent{}); d != 0 {
		t.Fatal(d)
	}
}
