// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"slices"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestExecDeliverChunkRanges checks the range rules of one exec output chunk:
// valid contiguous chunks, valid overlaps and ordinary gaps keep their
// delivery, and a negative offset or an end beyond the int64 range ends the
// attempt with a terminal error before the duplicate check and before any
// byte reaches the caller.
func TestExecDeliverChunkRanges(t *testing.T) {
	t.Parallel()
	type event struct {
		kind   ExecEventKind
		offset int64
		data   string
		from   int64
		to     int64
	}
	cases := []struct {
		name           string
		cur            int64
		off            int64
		data           string
		wantCur        int64
		wantEvents     []event
		wantInvalid    bool
		wantIncomplete bool
	}{
		{name: "contiguous", cur: 4, off: 4, data: "efg", wantCur: 7, wantEvents: []event{{kind: ExecEventStdout, offset: 4, data: "efg"}}},
		{name: "partly overlapping", cur: 4, off: 2, data: "cdefg", wantCur: 7, wantEvents: []event{{kind: ExecEventStdout, offset: 4, data: "efg"}}},
		{name: "wholly duplicate", cur: 4, off: 0, data: "abcd", wantCur: 4},
		{name: "duplicate that ends before the offset", cur: 4, off: 1, data: "bc", wantCur: 4},
		{name: "empty at the offset", cur: 4, off: 4, data: "", wantCur: 4},
		{name: "gap", cur: 4, off: 6, data: "gh", wantCur: 8, wantIncomplete: true, wantEvents: []event{
			{kind: ExecEventOutputTruncated, from: 4, to: 6},
			{kind: ExecEventStdout, offset: 6, data: "gh"},
		}},
		{name: "end at the maximum", cur: math.MaxInt64 - 3, off: math.MaxInt64 - 3, data: "abc", wantCur: math.MaxInt64, wantEvents: []event{{kind: ExecEventStdout, offset: math.MaxInt64 - 3, data: "abc"}}},
		{name: "gap that ends at the maximum", cur: 0, off: math.MaxInt64 - 1, data: "a", wantCur: math.MaxInt64, wantIncomplete: true, wantEvents: []event{
			{kind: ExecEventOutputTruncated, from: 0, to: math.MaxInt64 - 1},
			{kind: ExecEventStdout, offset: math.MaxInt64 - 1, data: "a"},
		}},
		{name: "end overflows", cur: 0, off: math.MaxInt64, data: "a", wantInvalid: true, wantIncomplete: true},
		{name: "end overflows by two bytes", cur: 0, off: math.MaxInt64 - 1, data: "ab", wantInvalid: true, wantIncomplete: true},
		{name: "end overflows after a long stream", cur: math.MaxInt64 - 10, off: math.MaxInt64 - 2, data: "abc", wantInvalid: true, wantIncomplete: true},
		{name: "negative offset ending at the stream offset", cur: 0, off: -1, data: "x", wantInvalid: true, wantIncomplete: true},
		{name: "negative offset ending after the stream offset", cur: 0, off: -1, data: "xy", wantInvalid: true, wantIncomplete: true},
		{name: "negative offset with empty data", cur: 0, off: -1, data: "", wantInvalid: true, wantIncomplete: true},
		{name: "minimum offset", cur: 0, off: math.MinInt64, data: "abc", wantInvalid: true, wantIncomplete: true},
	}
	for _, kind := range []ExecEventKind{ExecEventStdout, ExecEventStderr} {
		for _, tc := range cases {
			t.Run(fmt.Sprintf("%s/%s", kind, tc.name), func(t *testing.T) {
				t.Parallel()
				op := &execOp{
					s:      &Sandbox{c: &Client{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}, id: "sandbox"},
					execID: "exec",
					rec:    newRecovery(time.Minute),
				}
				var got []ExecEvent
				emit := func(e ExecEvent) bool {
					got = append(got, e)
					return true
				}
				cur := tc.cur
				var at attempt
				ok := op.deliver(context.Background(), kind, &cur, &ownsandv1.ExecOutput{Offset: tc.off, Data: []byte(tc.data)}, &at, emit)
				if tc.wantInvalid {
					if ok {
						t.Fatal("deliver continued after an invalid range")
					}
					if !errors.Is(at.err, errInvalidOutputRange) {
						t.Fatalf("attempt error = %v, want errInvalidOutputRange", at.err)
					}
					if k, _ := classify(context.Background(), at.err); k != failTerminal {
						t.Fatalf("classify = %v, want failTerminal", k)
					}
					if cur != tc.cur {
						t.Fatalf("offset moved to %d, want %d", cur, tc.cur)
					}
				} else {
					if !ok || at.err != nil {
						t.Fatalf("deliver = %v, error = %v, want to continue", ok, at.err)
					}
					if cur != tc.wantCur {
						t.Fatalf("offset = %d, want %d", cur, tc.wantCur)
					}
				}
				if op.incomplete != tc.wantIncomplete {
					t.Fatalf("incomplete = %v, want %v", op.incomplete, tc.wantIncomplete)
				}
				var want []ExecEvent
				for _, e := range tc.wantEvents {
					ev := ExecEvent{Kind: e.kind, Offset: e.offset, Data: []byte(e.data)}
					if e.kind == ExecEventOutputTruncated {
						ev.Data = nil
						r := ByteRange{From: e.from, To: e.to}
						if kind == ExecEventStdout {
							ev.MissingStdout = r
						} else {
							ev.MissingStderr = r
						}
					} else {
						ev.Kind = kind
					}
					want = append(want, ev)
				}
				if len(got) != len(want) {
					t.Fatalf("events = %+v, want %+v", got, want)
				}
				for i := range want {
					if got[i].Kind != want[i].Kind || got[i].Offset != want[i].Offset || string(got[i].Data) != string(want[i].Data) ||
						got[i].MissingStdout != want[i].MissingStdout || got[i].MissingStderr != want[i].MissingStderr {
						t.Fatalf("event %d = %+v, want %+v", i, got[i], want[i])
					}
				}
			})
		}
	}
}

// TestExecInvalidOutputRange sends an output chunk with an invalid range
// followed by an exited event. Neither transport may report a result: the
// operation ends with a data path error, delivers no output of the chunk, and
// the later exit cannot present the output as complete.
func TestExecInvalidOutputRange(t *testing.T) {
	t.Parallel()
	biases := []struct {
		name string
		bias int64
	}{
		{name: "end-overflows", bias: math.MaxInt64},
		{name: "negative-offset", bias: -1},
	}
	for _, tr := range []Transport{TransportRelay, TransportPeerToPeer} {
		for _, method := range []string{"Exec", "AttachExec"} {
			for _, kind := range []ExecEventKind{ExecEventStdout, ExecEventStderr} {
				for _, b := range biases {
					t.Run(fmt.Sprintf("%s/%s/%s/%s", tr, method, kind, b.name), func(t *testing.T) {
						t.Parallel()
						testExecInvalidOutputRange(t, tr, method, kind, b.bias)
					})
				}
			}
		}
	}
}

func testExecInvalidOutputRange(t *testing.T, tr Transport, method string, kind ExecEventKind, bias int64) {
	t.Helper()
	streamIndex := 0
	if kind == ExecEventStderr {
		streamIndex = 1
	}
	cp := newFakeCP(t)
	cp.agent.execOutputOffsetBias = bias
	cp.agent.run = func(_ []string, e *fakeExec) {
		e.write(streamIndex, []byte("x"))
		e.finish(exitedEvent(0))
	}
	s := cp.handle(t, cp.client(t, tr))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	r := &recorder{}
	var res *ExecResult
	var err error
	if method == "Exec" {
		res, err = s.Exec(ctx, ExecParams{Command: []string{"x"}, OnEvent: r.on})
	} else {
		id := "019c7aa6-e577-7c23-a0fa-6b1f02f04894"
		cp.agent.startExec(cp, &ownsandv1.ExecRequest{ExecId: id, Command: []string{"x"}})
		res, err = s.AttachExec(ctx, id, AttachParams{OnEvent: r.on})
	}
	if res != nil {
		t.Errorf("result = %+v, want none", res)
	}
	var dpe *DataPathError
	if !errors.As(err, &dpe) || !errors.Is(err, errInvalidOutputRange) {
		t.Fatalf("error = %v, want a DataPathError that wraps errInvalidOutputRange", err)
	}
	if want := []ExecEventKind{ExecEventStarted}; !slices.Equal(r.kinds, want) {
		t.Errorf("events = %v, want %v", r.kinds, want)
	}
	if r.stdout.Len() != 0 || r.stderr.Len() != 0 {
		t.Errorf("delivered stdout %q and stderr %q, want none", r.stdout.String(), r.stderr.String())
	}

	cp.mu.Lock()
	relayCalls := slices.Clone(cp.relayLog)
	peerCalls := cp.p2pRequests
	cp.mu.Unlock()
	// The error is terminal: no recovery attempt follows it.
	if tr == TransportRelay {
		if !slices.Equal(relayCalls, []string{method}) || peerCalls != 0 {
			t.Errorf("relay calls = %v, peer calls = %d, want one relay %s", relayCalls, peerCalls, method)
		}
	} else if len(relayCalls) != 0 || peerCalls != 1 {
		t.Errorf("relay calls = %v, peer calls = %d, want one peer call", relayCalls, peerCalls)
	}
}
