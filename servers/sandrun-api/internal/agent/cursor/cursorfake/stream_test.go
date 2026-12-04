// SPDX-License-Identifier: FSL-1.1-ALv2

package cursorfake

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCloseRejectsLateStream(t *testing.T) {
	t.Parallel()

	f := &Fake{Key: "test-key", Pool: "test-pool", streams: make(map[int]*streamQueue), closing: make(chan struct{})}
	entered := make(chan struct{})
	resume := make(chan struct{})
	f.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("cursor") != "late" {
			f.serve(w, r)
			return
		}
		close(entered)
		select {
		case <-resume:
			f.serve(w, r)
		case <-r.Context().Done():
		}
	}))
	listener := &closeSignalingListener{Listener: f.Server.Listener, closed: make(chan struct{})}
	f.Server.Listener = listener
	f.Server.Start()
	t.Cleanup(f.Server.Close)

	// Keep the client connected until after the shutdown assertions.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	waitCtx, stopWaiting := context.WithTimeout(t.Context(), 3*time.Second)
	defer stopWaiting()
	active, err := openStream(waitCtx, f, "active")
	if err != nil {
		t.Fatal(err)
	}
	defer active.Body.Close()
	if active.StatusCode != http.StatusOK {
		t.Fatalf("active stream status = %d, want %d", active.StatusCode, http.StatusOK)
	}
	response := make(chan error, 1)
	go func() {
		resp, err := openStream(ctx, f, "late")
		if err == nil {
			defer resp.Body.Close()
			_, err = io.Copy(io.Discard, resp.Body)
			if err == nil && resp.StatusCode != http.StatusServiceUnavailable {
				err = fmt.Errorf("late stream status = %d, want %d", resp.StatusCode, http.StatusServiceUnavailable)
			}
		}
		response <- err
	}()
	waitForSignal(t, waitCtx, entered, "request to enter the handler")

	closed := make(chan struct{})
	go func() {
		f.close()
		close(closed)
	}()
	waitForSignal(t, waitCtx, listener.closed, "listener to close")
	close(resume)
	waitForSignal(t, waitCtx, closed, "fake cleanup to return with the client connected")
	if _, err := io.Copy(io.Discard, active.Body); err != nil {
		t.Fatalf("drain active stream: %v", err)
	}

	select {
	case err := <-response:
		if err != nil {
			t.Fatal(err)
		}
	case <-waitCtx.Done():
		t.Fatal("timed out waiting for the late stream response")
	}
}

func TestDropStreamsAllowsReconnect(t *testing.T) {
	t.Parallel()

	f := New(t, "test-key", "test-pool")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	// Exercise the same fake twice and verify that each stream opens and ends.
	for attempt := 1; attempt <= 2; attempt++ {
		resp, err := openStream(ctx, f, "cursor")
		if err != nil {
			t.Fatalf("open stream %d: %v", attempt, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("stream %d status = %d, want %d", attempt, resp.StatusCode, http.StatusOK)
		}
		// A handler that returns headers and exits at once would also pass the
		// status check, so require the fake to still hold the stream.
		waitForStreams(t, ctx, f, 1)
		f.DropStreams()
		if _, err := io.Copy(io.Discard, resp.Body); err != nil {
			t.Fatalf("drain stream %d: %v", attempt, err)
		}
		waitForStreams(t, ctx, f, 0)
	}
}

// waitForStreams polls until the fake holds want open streams or ctx ends.
func waitForStreams(t *testing.T, ctx context.Context, f *Fake, want int) {
	t.Helper()
	for f.Streams() != want {
		select {
		case <-ctx.Done():
			t.Fatalf("Streams() = %d, want %d", f.Streams(), want)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// TestStreamReplaysEventsAnnouncedAfterList covers the list-to-watch interval:
// a request announced after a list shows up on a stream opened with that
// list's cursor exactly once, a silent request and an event before the list do
// not, and a cursor that the fake did not issue replays nothing. Each case
// reads the whole replay sequence up to a live marker event.
func TestStreamReplaysEventsAnnouncedAfterList(t *testing.T) {
	t.Parallel()

	f := New(t, "test-key", "test-pool")
	f.AddRequest("bc-before", true)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.Server.URL+"/v0/private-workers/pending-requests?pool="+f.Pool, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth(f.Key, "")
	res, err := f.Server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var page Page
	err = json.NewDecoder(res.Body).Decode(&page)
	res.Body.Close()
	if err != nil || page.StreamCursor == "" {
		t.Fatalf("list cursor = %q, err %v", page.StreamCursor, err)
	}
	f.AddRequest("bc-announced", true)
	f.AddRequest("bc-silent", false)

	// The fake writes the replay backlog before it consumes live events, so a
	// live marker announced after the stream opens ends the replay window:
	// everything before the marker is the complete replay sequence.
	const marker = "bc-marker"
	for _, tc := range []struct {
		name, cursor string
		want         []string
	}{
		{name: "list cursor", cursor: page.StreamCursor, want: []string{"bc-announced"}},
		{name: "foreign cursor", cursor: "c0", want: nil},
	} {
		resp, err := openStream(ctx, f, tc.cursor)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		// The stream must be registered before the marker is announced, so the
		// marker is a live event that follows the replayed backlog.
		waitForStreams(t, ctx, f, 1)
		f.AddRequest(marker, true)

		var before []string
		sawMarker := false
		sc := bufio.NewScanner(resp.Body)
		for !sawMarker && sc.Scan() {
			data, ok := strings.CutPrefix(sc.Text(), "data: ")
			if !ok || !strings.Contains(data, `"id"`) {
				continue
			}
			var r Request
			if err := json.Unmarshal([]byte(data), &r); err != nil {
				t.Fatal(err)
			}
			if r.ID == marker {
				sawMarker = true
				break
			}
			before = append(before, r.ID)
		}
		scanErr := sc.Err()
		resp.Body.Close()
		if !sawMarker {
			// The 3s context bounds the read, so a missing marker fails here
			// instead of hanging.
			t.Fatalf("%s: live marker %q never arrived (events before the end: %v, scan error: %v)", tc.name, marker, before, scanErr)
		}
		if !slices.Equal(before, tc.want) {
			t.Fatalf("%s: replayed events before the marker = %v, want %v", tc.name, before, tc.want)
		}
		// The marker stays in the log for the next case; wait for the closed
		// stream to leave before the next case counts streams again.
		waitForStreams(t, ctx, f, 0)
	}
}

func openStream(ctx context.Context, f *Fake, cursor string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		f.Server.URL+"/v0/private-workers/pending-requests/stream?pool="+f.Pool+"&cursor="+cursor, nil)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(f.Key, "")
	return f.Server.Client().Do(req)
}

func waitForSignal(t *testing.T, ctx context.Context, signal <-chan struct{}, event string) {
	t.Helper()
	select {
	case <-signal:
	case <-ctx.Done():
		t.Fatalf("timed out waiting for %s", event)
	}
}

type closeSignalingListener struct {
	net.Listener
	closed chan struct{}
	once   sync.Once
}

func (l *closeSignalingListener) Close() error {
	err := l.Listener.Close()
	l.once.Do(func() { close(l.closed) })
	return err
}

// TestStreamDeliversBurstLargerThanBufferInFull covers a subscriber that
// reads slowly while the fake announces many events: the client reads nothing
// until the whole burst is announced, and the burst is large enough to fill the
// loopback socket buffers, so the stream handler blocks in a write. Every
// announced event must still arrive, in order, and a deliberately silent
// request (announce=false, a dropped event) must never arrive on the stream.
func TestStreamDeliversBurstLargerThanBufferInFull(t *testing.T) {
	t.Parallel()

	const (
		burst   = 1000
		padding = 16 * 1024
	)
	f := New(t, "test-key", "test-pool")
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	resp, err := openStream(ctx, f, "cursor")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	waitForStreams(t, ctx, f, 1)

	pad := strings.Repeat("x", padding)
	var want []string
	for i := range burst {
		id := fmt.Sprintf("bc-%04d-%s", i, pad)
		if i == burst/2 {
			// The deliberate-loss control sits inside the burst.
			f.AddRequest("bc-silent", false)
		}
		f.AddRequest(id, true)
		want = append(want, id)
	}
	f.AddRequest("bc-sentinel", true)
	want = append(want, "bc-sentinel")

	var got []string
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 4*padding)
	for sc.Scan() && (len(got) == 0 || got[len(got)-1] != "bc-sentinel") {
		data, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok || !strings.Contains(data, `"id"`) {
			continue
		}
		var r Request
		if err := json.Unmarshal([]byte(data), &r); err != nil {
			t.Fatal(err)
		}
		got = append(got, r.ID)
	}
	if len(got) != len(want) {
		t.Fatalf("received %d announced events, want %d (the burst plus the sentinel)", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("event %d = %.16q, want %.16q: the stream lost or reordered an announced event", i, got[i], want[i])
		}
	}
}

// TestSendRawToStreamsQueuesForEveryStream checks that a raw frame sent
// while a stream handler is busy still reaches the stream, so the returned
// count is a delivery guarantee and not a snapshot of free buffer slots.
func TestSendRawToStreamsQueuesForEveryStream(t *testing.T) {
	t.Parallel()

	f := New(t, "test-key", "test-pool")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	resp, err := openStream(ctx, f, "cursor")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	waitForStreams(t, ctx, f, 1)

	const frames = 200
	for i := range frames {
		if sent := f.SendRawToStreams(fmt.Sprintf(": raw-%d\n\n", i)); sent != 1 {
			t.Fatalf("SendRawToStreams #%d = %d, want 1", i, sent)
		}
	}
	next := 0
	sc := bufio.NewScanner(resp.Body)
	for next < frames && sc.Scan() {
		if sc.Text() == fmt.Sprintf(": raw-%d", next) {
			next++
		}
	}
	if next != frames {
		t.Fatalf("received %d raw frames in order, want %d", next, frames)
	}
}

// TestDropStreamsDeliversQueuedEvents checks that events announced before a
// drop reach the client before its stream ends.
func TestDropStreamsDeliversQueuedEvents(t *testing.T) {
	t.Parallel()

	f := New(t, "test-key", "test-pool")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	resp, err := openStream(ctx, f, "cursor")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	waitForStreams(t, ctx, f, 1)

	const events = 100
	for i := range events {
		f.AddRequest(fmt.Sprintf("bc-%d", i), true)
	}
	f.DropStreams()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read dropped stream: %v", err)
	}
	if got := strings.Count(string(body), "event: created\n"); got != events {
		t.Fatalf("received %d created events before the drop, want %d", got, events)
	}
}
