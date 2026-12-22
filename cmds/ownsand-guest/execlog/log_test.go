// SPDX-License-Identifier: FSL-1.1-ALv2

package execlog

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestBufferKeepsLastBytes(t *testing.T) {
	b := NewBuffer(4)
	b.Write([]byte("ab"))
	b.Write([]byte("cdef"))
	if b.Start() != 2 || b.End() != 6 {
		t.Fatalf("start %d end %d", b.Start(), b.End())
	}
	if got := b.Read(0, 10); string(got) != "cdef" {
		t.Fatalf("read from 0 = %q", got)
	}
	if got := b.Read(4, 1); string(got) != "e" {
		t.Fatalf("read from 4 = %q", got)
	}
	b.Write([]byte("0123456789"))
	if b.Start() != 12 || string(b.Read(12, 10)) != "6789" {
		t.Fatalf("large write: start %d data %q", b.Start(), b.Read(12, 10))
	}
	if b.Read(16, 1) != nil {
		t.Fatal("read at end returned data")
	}
}

func TestBufferCompactionKeepsData(t *testing.T) {
	b := NewBuffer(8)
	var all []byte
	for i := range 100 {
		chunk := []byte{byte(i), byte(i + 1), byte(i + 2)}
		all = append(all, chunk...)
		b.Write(chunk)
		if cap(b.data) > 2*8 {
			t.Fatalf("buffer grew to %d, want at most %d", cap(b.data), 2*8)
		}
	}
	if got, want := b.Read(b.Start(), 100), all[len(all)-8:]; !bytes.Equal(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func collect(t *testing.T, c *Cursor) []*ownsandv1.ExecEvent {
	t.Helper()
	var out []*ownsandv1.ExecEvent
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		ev, err := c.Next(ctx, 0)
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, ev)
	}
}

func exited(code int64) *ownsandv1.ExecEvent {
	return &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: code}}}}
}

func TestCursorSequence(t *testing.T) {
	l := New("e", 1<<20)
	now := time.Unix(100, 0)
	l.Start(now)
	l.WriteStdout(bytes.Repeat([]byte("a"), ChunkSize+10))
	l.WriteStderr([]byte("err"))
	l.Finish(exited(3), now)
	evs := collect(t, l.Cursor(0, 0))
	if evs[0].GetStarted().GetExecId() != "e" {
		t.Fatalf("first event %v", evs[0])
	}
	var out, errb []byte
	for _, ev := range evs[1 : len(evs)-1] {
		switch {
		case ev.GetStdout() != nil:
			if int64(len(out)) != ev.GetStdout().GetOffset() {
				t.Fatalf("stdout offset %d after %d bytes", ev.GetStdout().GetOffset(), len(out))
			}
			if len(ev.GetStdout().GetData()) > ChunkSize {
				t.Fatal("chunk too large")
			}
			out = append(out, ev.GetStdout().GetData()...)
		case ev.GetStderr() != nil:
			errb = append(errb, ev.GetStderr().GetData()...)
		default:
			t.Fatalf("unexpected event %v", ev)
		}
	}
	if len(out) != ChunkSize+10 || string(errb) != "err" {
		t.Fatalf("stdout %d bytes stderr %q", len(out), errb)
	}
	if evs[len(evs)-1].GetExited().GetExitCode() != 3 {
		t.Fatalf("last event %v", evs[len(evs)-1])
	}
}

func TestCursorTruncatedAfterStarted(t *testing.T) {
	l := New("e", 4)
	l.Start(time.Now())
	l.WriteStdout([]byte("0123456789"))
	l.Finish(exited(0), time.Now())
	evs := collect(t, l.Cursor(2, 0))
	if evs[1].GetOutputTruncated() == nil || evs[1].GetOutputTruncated().GetStdoutOffset() != 6 {
		t.Fatalf("second event %v", evs[1])
	}
	if string(evs[2].GetStdout().GetData()) != "6789" || evs[2].GetStdout().GetOffset() != 6 {
		t.Fatalf("third event %v", evs[2])
	}
	// From a current offset there is no truncation event.
	evs = collect(t, l.Cursor(8, 0))
	if evs[1].GetStdout().GetOffset() != 8 {
		t.Fatalf("attach from 8: %v", evs[1])
	}
}

func TestCursorNextPreservesReadyEventsOnCancellation(t *testing.T) {
	l := New("e", 64)
	l.Start(time.Now())
	l.WriteStdout([]byte("abc"))
	l.Finish(exited(3), time.Now())
	c := l.Cursor(0, 0)

	ctx := t.Context()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if ev, err := c.Next(canceled, 0); ev != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled before start: event %v, error %v", ev, err)
	}
	if ev, err := c.Next(ctx, 0); err != nil || ev.GetStarted().GetExecId() != "e" {
		t.Fatalf("retried start: event %v, error %v", ev, err)
	}

	expired, stop := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer stop()
	if ev, err := c.Next(expired, 0); ev != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expired before stdout: event %v, error %v", ev, err)
	}
	if stdout, stderr := c.Offsets(); stdout != 0 || stderr != 0 {
		t.Fatalf("offsets after deadline: stdout %d, stderr %d", stdout, stderr)
	}
	ev, err := c.Next(ctx, 0)
	if stdout := ev.GetStdout(); err != nil || stdout.GetOffset() != 0 || string(stdout.GetData()) != "abc" {
		t.Fatalf("retried stdout: event %v, error %v", ev, err)
	}

	if ev, err := c.Next(canceled, 0); ev != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled before exit: event %v, error %v", ev, err)
	}
	if ev, err := c.Next(ctx, 0); err != nil || ev.GetExited().GetExitCode() != 3 {
		t.Fatalf("retried exit: event %v, error %v", ev, err)
	}
	if ev, err := c.Next(canceled, 0); ev != nil || !errors.Is(err, io.EOF) {
		t.Fatalf("canceled after exit: event %v, error %v", ev, err)
	}
}

func TestCursorWaitsAndKeepalive(t *testing.T) {
	l := New("e", 64)
	c := l.Cursor(0, 0)
	ctx, cancelTimeout := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancelTimeout()
	go func() {
		time.Sleep(20 * time.Millisecond)
		l.Start(time.Now())
	}()
	ev, err := c.Next(ctx, 0)
	if err != nil || ev.GetStarted() == nil {
		t.Fatalf("started: %v %v", ev, err)
	}
	ev, err = c.Next(ctx, 10*time.Millisecond)
	if err != nil || ev.GetKeepalive() == nil {
		t.Fatalf("keepalive: %v %v", ev, err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.Next(cctx, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
}

// The timer and the change signal of a cursor can both be ready when Next
// resumes, and no test can force which one select picks. These cases call the
// timer branch directly, with the event already in the log.
func TestCursorExpiredKeepalivePrefersReadyEvent(t *testing.T) {
	// idle returns a log and a cursor that read the started event and found
	// nothing else.
	idle := func(t *testing.T) (*Log, *Cursor) {
		t.Helper()
		l := New("e", 8)
		l.Start(time.Now())
		c := l.Cursor(0, 0)
		if ev, err := c.Next(t.Context(), 0); err != nil || ev.GetStarted() == nil {
			t.Fatalf("started: %v %v", ev, err)
		}
		if ev, _ := c.TryNext(); ev != nil {
			t.Fatalf("event of an idle log: %v", ev)
		}
		return l, c
	}
	expire := func(t *testing.T, c *Cursor) *ownsandv1.ExecEvent {
		t.Helper()
		ev, err := c.expire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}

	t.Run("output", func(t *testing.T) {
		l, c := idle(t)
		l.WriteStdout([]byte("abc"))
		if ev := expire(t, c); string(ev.GetStdout().GetData()) != "abc" {
			t.Fatalf("expired with ready stdout: %v", ev)
		}
		if ev := expire(t, c); ev.GetKeepalive() == nil {
			t.Fatalf("expired after the output: %v", ev)
		}
	})
	t.Run("truncation", func(t *testing.T) {
		l, c := idle(t)
		l.WriteStdout([]byte("0123456789"))
		if ev := expire(t, c); ev.GetOutputTruncated().GetStdoutOffset() != 2 {
			t.Fatalf("expired with a ready gap: %v", ev)
		}
	})
	t.Run("final", func(t *testing.T) {
		l, c := idle(t)
		l.Finish(exited(3), time.Now())
		if ev := expire(t, c); ev.GetExited().GetExitCode() != 3 || !c.Done() {
			t.Fatalf("expired with a ready final event: %v", ev)
		}
		if ev, err := c.Next(t.Context(), time.Nanosecond); ev != nil || !errors.Is(err, io.EOF) {
			t.Fatalf("after the final event: %v %v", ev, err)
		}
	})
	t.Run("idle", func(t *testing.T) {
		_, c := idle(t)
		if ev := expire(t, c); ev.GetKeepalive() == nil {
			t.Fatalf("expired while idle: %v", ev)
		}
	})
	t.Run("canceled", func(t *testing.T) {
		l, c := idle(t)
		l.WriteStdout([]byte("abc"))
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if ev, err := c.expire(ctx); ev != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("expired and canceled: %v %v", ev, err)
		}
		if stdout, _ := c.Offsets(); stdout != 0 {
			t.Fatalf("stdout offset %d after cancellation", stdout)
		}
	})
}

func TestApplyDeduplicatesAndFillsGaps(t *testing.T) {
	l := New("e", 64)
	now := time.Now()
	l.Start(now)
	l.Apply(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Offset: 0, Data: []byte("abc")}}}, now)
	l.Apply(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Offset: 1, Data: []byte("bcd")}}}, now)
	if so, _ := l.Offsets(); so != 4 {
		t.Fatalf("stdout end %d", so)
	}
	// The overlapping chunk adds only its unseen byte, so the replay from
	// offset 0 reconstructs the stream without repeated or lost bytes.
	var replay []byte
	c := l.Cursor(0, 0)
	for {
		ev, _ := c.TryNext()
		if ev == nil {
			break
		}
		if out := ev.GetStdout(); out != nil {
			if int64(len(replay)) != out.GetOffset() {
				t.Fatalf("stdout offset %d after %d bytes", out.GetOffset(), len(replay))
			}
			replay = append(replay, out.GetData()...)
		}
	}
	if string(replay) != "abcd" {
		t.Fatalf("replay before gap %q", replay)
	}
	l.Apply(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Offset: 10, Data: []byte("x")}}}, now)
	if so, _ := l.Offsets(); so != 11 {
		t.Fatalf("stdout end after gap %d", so)
	}
	l.Apply(exited(1), now)
	evs := collect(t, l.Cursor(0, 0))
	if evs[0].GetStarted() == nil || evs[1].GetOutputTruncated().GetStdoutOffset() != 10 {
		t.Fatalf("events %v", evs)
	}
	// After the gap the replay starts at the gap offset with the new byte.
	if out := evs[2].GetStdout(); out == nil || out.GetOffset() != 10 || string(out.GetData()) != "x" {
		t.Fatalf("replay after gap %v", evs)
	}
	if !IsFinal(evs[len(evs)-1]) || l.Final() == nil {
		t.Fatal("missing final")
	}
}

func truncatedEvent(stdout, stderr int64) *ownsandv1.ExecEvent {
	return &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_OutputTruncated{
		OutputTruncated: &ownsandv1.ExecOutputTruncated{StdoutOffset: stdout, StderrOffset: stderr},
	}}
}

func TestApplyOutputTruncatedWithoutLaterChunk(t *testing.T) {
	l := New("e", 16)
	now := time.Now()
	l.Apply(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Started{Started: &ownsandv1.ExecStarted{ExecId: "e"}}}, now)
	l.Apply(truncatedEvent(100, 40), now)
	l.Apply(exited(0), now)
	if out, errOff := l.Offsets(); out != 100 || errOff != 40 {
		t.Fatalf("offsets %d, %d", out, errOff)
	}

	// A cursor before the gap learns about it before the final event.
	evs := collect(t, l.Cursor(0, 0))
	if len(evs) != 3 {
		t.Fatalf("events %v", evs)
	}
	tr := evs[1].GetOutputTruncated()
	if tr == nil || tr.GetStdoutOffset() != 100 || tr.GetStderrOffset() != 40 {
		t.Fatalf("second event %v", evs[1])
	}
	if evs[2].GetExited() == nil {
		t.Fatalf("last event %v", evs[2])
	}

	// A cursor at the gap continues normally.
	evs = collect(t, l.Cursor(100, 40))
	if len(evs) != 2 || evs[1].GetExited() == nil {
		t.Fatalf("cursor at gap: %v", evs)
	}
}

func TestApplyOutputTruncatedOneStream(t *testing.T) {
	l := New("e", 16)
	now := time.Now()
	l.Start(now)
	l.Apply(truncatedEvent(0, 7), now)
	l.Finish(exited(0), now)
	evs := collect(t, l.Cursor(0, 3))
	tr := evs[1].GetOutputTruncated()
	if tr == nil || tr.GetStdoutOffset() != 0 || tr.GetStderrOffset() != 7 {
		t.Fatalf("events %v", evs)
	}
	// Only stdout is current, but stderr is before the gap.
	evs = collect(t, l.Cursor(0, 7))
	if len(evs) != 2 {
		t.Fatalf("cursor beyond gap: %v", evs)
	}
}

func TestApplyOutputTruncatedIsMonotonic(t *testing.T) {
	l := New("e", 16)
	now := time.Now()
	l.Start(now)
	l.Apply(truncatedEvent(50, 50), now)
	l.Apply(truncatedEvent(10, 20), now) // older marker: no rewind
	l.Apply(truncatedEvent(50, 50), now) // repeated marker
	if out, errOff := l.Offsets(); out != 50 || errOff != 50 {
		t.Fatalf("offsets %d, %d", out, errOff)
	}
	// Output after the gap still lands at its offset, and a marker below
	// the kept end keeps the bytes.
	l.Apply(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Offset: 50, Data: []byte("abc")}}}, now)
	l.Apply(truncatedEvent(52, 0), now)
	if out, _ := l.Offsets(); out != 53 {
		t.Fatalf("stdout end %d", out)
	}
	l.Finish(exited(0), now)
	evs := collect(t, l.Cursor(50, 50))
	if len(evs) != 3 || string(evs[1].GetStdout().GetData()) != "abc" {
		t.Fatalf("events %v", evs)
	}
}

func TestApplyOutputTruncatedWakesWaitingCursor(t *testing.T) {
	l := New("e", 16)
	now := time.Now()
	l.Start(now)
	c := l.Cursor(0, 0)
	if ev, err := c.Next(t.Context(), 0); err != nil || ev.GetStarted() == nil {
		t.Fatalf("started: %v %v", ev, err)
	}
	// Capture the change channel of the idle cursor, then apply the marker
	// synchronously. The channel must be closed by the truncation itself, so
	// the test cannot pass by reading the new offsets before it waits.
	idle, ch := c.TryNext()
	if idle != nil || ch == nil {
		t.Fatalf("idle cursor: event %v, channel %v", idle, ch)
	}
	l.Apply(truncatedEvent(9, 0), now)
	select {
	case <-ch:
	default:
		t.Fatal("truncation did not notify the waiting cursor")
	}
	ev, err := c.Next(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if ev.GetOutputTruncated().GetStdoutOffset() != 9 || ev.GetOutputTruncated().GetStderrOffset() != 0 {
		t.Fatalf("event %v", ev)
	}
}
