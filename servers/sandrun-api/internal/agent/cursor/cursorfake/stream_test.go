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
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCloseRejectsLateStream(t *testing.T) {
	t.Parallel()

	f := &Fake{Key: "test-key", Pool: "test-pool", streams: make(map[int]chan string), closing: make(chan struct{})}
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
// list's cursor, a silent request and an event before the list do not, and a
// cursor that the fake did not issue replays nothing.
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

	for _, tc := range []struct{ name, cursor, want string }{
		{name: "list cursor", cursor: page.StreamCursor, want: "bc-announced"},
		{name: "foreign cursor", cursor: "c0"},
	} {
		resp, err := openStream(ctx, f, tc.cursor)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if tc.want == "" {
			// A live event comes first when nothing replays.
			f.AddRequest("bc-live", true)
			tc.want = "bc-live"
		}
		var got []string
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() && len(got) == 0 {
			if data, ok := strings.CutPrefix(sc.Text(), "data: "); ok && strings.Contains(data, `"id"`) {
				var r Request
				if err := json.Unmarshal([]byte(data), &r); err != nil {
					t.Fatal(err)
				}
				got = append(got, r.ID)
			}
		}
		resp.Body.Close()
		if len(got) != 1 || got[0] != tc.want {
			t.Fatalf("%s: first event = %v, want %q", tc.name, got, tc.want)
		}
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
