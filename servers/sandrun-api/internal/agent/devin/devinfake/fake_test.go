// SPDX-License-Identifier: FSL-1.1-ALv2

package devinfake

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDefaultQueuePageAfterMutation(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		sessionIDs []string
		delete     bool
		lastCursor string
	}{
		{
			name:       "claim the first session",
			sessionIDs: []string{"ses-1", "ses-2"},
			lastCursor: "page-2@1",
		},
		{
			name:       "delete the first two sessions",
			sessionIDs: []string{"ses-1", "ses-2", "ses-3"},
			delete:     true,
			lastCursor: "page-3@1",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := New(t, "token", "outpost")
			for _, sid := range tc.sessionIDs {
				fake.AddSession(sid, false)
			}
			cursor := checkQueuePage(t, fake, "", tc.sessionIDs[0], "page-1", true, len(tc.sessionIDs))
			if tc.delete {
				fake.Forget("ses-1")
				fake.DeleteSession("ses-2")
			} else {
				queueRequest(t, fake, http.MethodPost, "/ses-1/claim", `{"acceptor_id":"test-acceptor"}`, http.StatusOK, nil)
			}
			checkQueuePage(t, fake, cursor, tc.sessionIDs[len(tc.sessionIDs)-1], tc.lastCursor, false, 1)
		})
	}
}

func TestDefaultQueuePageAfterRecreation(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		remove func(*testing.T, *Fake)
		// lastCursor carries the number of events announced by remove.
		lastCursor string
	}{
		{
			name:       "delete",
			lastCursor: "page-3@1",
			remove: func(t *testing.T, fake *Fake) {
				fake.DeleteSession("ses-1")
			},
		},
		{
			name:       "forget",
			lastCursor: "page-3@0",
			remove: func(t *testing.T, fake *Fake) {
				fake.Forget("ses-1")
			},
		},
		{
			name:       "release a terminated session",
			lastCursor: "page-3@2",
			remove: func(t *testing.T, fake *Fake) {
				const acceptor = `{"acceptor_id":"test-acceptor"}`
				queueRequest(t, fake, http.MethodPost, "/ses-1/claim", acceptor, http.StatusOK, nil)
				fake.SetSessionStatusSilently("ses-1", "terminated")
				queueRequest(t, fake, http.MethodPost, "/ses-1/release", acceptor, http.StatusNoContent, nil)
			},
		},
		{name: "replace without deletion", lastCursor: "page-3@0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := New(t, "token", "outpost")
			fake.AddSession("ses-1", false)
			fake.AddSession("ses-2", false)
			if tc.remove != nil {
				tc.remove(t, fake)
			}
			fake.AddSession("ses-1", false)

			cursor := checkQueuePage(t, fake, "", "ses-2", "page-2", true, 2)
			checkQueuePage(t, fake, cursor, "ses-1", tc.lastCursor, false, 2)
		})
	}
}

func queueRequest(t *testing.T, fake *Fake, method, suffix, body string, wantStatus int, response any) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, fake.Server.URL+"/opbeta/outposts/devins"+suffix, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+fake.Token)
	req.Header.Set("Content-Type", "application/json")
	res, err := fake.Server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != wantStatus {
		t.Fatalf("%s %s: status = %d, want %d", method, suffix, res.StatusCode, wantStatus)
	}
	if response != nil {
		if err := json.NewDecoder(res.Body).Decode(response); err != nil {
			t.Fatal(err)
		}
	}
}

// TestOperatorMessageBodyDecoding covers the operator-message route: a body
// that does not decode answers 400 and leaves the history unchanged, and a
// valid string answers 200 and is recorded once.
func TestOperatorMessageBodyDecoding(t *testing.T) {
	t.Parallel()

	fake := New(t, "token", "outpost")
	fake.AddSession("ses-1", false)
	const route = "/ses-1/operator-message"

	queueRequest(t, fake, http.MethodPost, route, `{"message":"fixture message"}`, http.StatusOK, nil)
	want := []string{"fixture message"}
	if got := fake.Messages("ses-1"); !slices.Equal(got, want) {
		t.Fatalf("messages after a valid body = %q, want %q", got, want)
	}

	for _, tc := range []struct{ name, body string }{
		{name: "number message", body: `{"message":12}`},
		{name: "incomplete JSON", body: `{"message":`},
		{name: "empty body", body: ``},
	} {
		queueRequest(t, fake, http.MethodPost, route, tc.body, http.StatusBadRequest, nil)
		if got := fake.Messages("ses-1"); !slices.Equal(got, want) {
			t.Fatalf("%s: messages = %q, want %q unchanged", tc.name, got, want)
		}
	}
}

// TestFirstReleaseMessageCountOrdersMessageAndRelease covers the snapshot of
// the operator messages at the first release call: it counts the messages that
// arrived before that call, ignores later ones and later release calls, and is
// absent until a release call arrives.
func TestFirstReleaseMessageCountOrdersMessageAndRelease(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		order []string
		want  int
	}{
		{name: "message before release", order: []string{"operator-message", "release", "release"}, want: 1},
		{name: "release before message", order: []string{"release", "operator-message", "release"}, want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := New(t, "token", "outpost")
			fake.AddSession("ses-1", false)
			fake.FailReleases(true)
			if _, ok := fake.FirstReleaseMessageCount("ses-1"); ok {
				t.Fatal("a first release message count exists before any release call")
			}
			for _, action := range tc.order {
				wantStatus := http.StatusOK
				if action == "release" {
					wantStatus = http.StatusServiceUnavailable
				}
				queueRequest(t, fake, http.MethodPost, "/ses-1/"+action, `{"acceptor_id":"test-acceptor","message":"hello"}`, wantStatus, nil)
			}
			if got, ok := fake.FirstReleaseMessageCount("ses-1"); !ok || got != tc.want {
				t.Fatalf("first release message count = %d, %v; want %d, true", got, ok, tc.want)
			}
			if got := len(fake.Messages("ses-1")); got != 1 {
				t.Fatalf("messages = %d, want 1", got)
			}
			if got := fake.ReleaseAttempts("ses-1"); got != 2 {
				t.Fatalf("release attempts = %d, want 2", got)
			}
		})
	}
}

// TestWatchReplaysEventsAnnouncedAfterList covers the list-to-watch interval:
// a session announced after the last list page shows up on a watch opened
// with that page's cursor, a silent change does not, and a cursor of another
// shape replays nothing. Each case announces a live session after the replay
// and requires it as the next event, so an extra replayed event (a silent
// operation that publishes) appears before it and fails the case.
func TestWatchReplaysEventsAnnouncedAfterList(t *testing.T) {
	t.Parallel()

	fake := New(t, "token", "outpost")
	fake.AddSession("ses-before", true)
	cursor := checkQueuePage(t, fake, "", "ses-before", "page-1@1", false, 1)
	fake.AddSession("ses-announced", true)
	fake.AddSession("ses-silent", false)
	fake.SetSessionStatusSilently("ses-before", "running")

	for _, tc := range []struct {
		name   string
		cursor string
		// replayed lists the events the watch replays before any live event.
		replayed []string
		// live is the session announced once the watch is open. It is the
		// only event that follows the replay.
		live string
	}{
		{name: "list cursor", cursor: cursor, replayed: []string{"ses-announced"}, live: "ses-live-list"},
		{name: "foreign cursor", cursor: "current", live: "ses-live-foreign"},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		res, err := fake.Server.Client().Do(watchRequest(t, ctx, fake, tc.cursor))
		if err != nil {
			cancel()
			t.Fatalf("%s: %v", tc.name, err)
		}
		events := readEventSessions(t, res.Body)
		var got []string
		for range tc.replayed {
			got = append(got, <-events)
		}
		if strings.Join(got, ",") != strings.Join(tc.replayed, ",") {
			t.Fatalf("%s: replayed %v, want %v", tc.name, got, tc.replayed)
		}
		// The watch is registered once the response arrives, so this live
		// event follows the replay backlog. An empty ID is a closed channel
		// (the stream ended or the deadline passed).
		fake.AddSession(tc.live, true)
		if next := <-events; next != tc.live {
			t.Fatalf("%s: event after the replay = %q, want the live %q", tc.name, next, tc.live)
		}
		cancel()
		res.Body.Close()
	}
}

// readEventSessions returns the session IDs of the watch events in order.
func readEventSessions(t *testing.T, body io.Reader) <-chan string {
	t.Helper()
	out := make(chan string, 16)
	go func() {
		defer close(out)
		sc := bufio.NewScanner(body)
		for sc.Scan() {
			data, ok := strings.CutPrefix(sc.Text(), "data: ")
			if !ok {
				continue
			}
			var ev struct {
				Object struct {
					Metadata struct {
						ID string `json:"session_id"`
					}
				}
			}
			if err := json.Unmarshal([]byte(data), &ev); err == nil {
				out <- ev.Object.Metadata.ID
			}
		}
	}()
	return out
}

func checkQueuePage(t *testing.T, fake *Fake, cursor, wantID, wantCursor string, wantNext bool, wantTotal int) string {
	t.Helper()
	query := url.Values{"outpost": {fake.OutpostID}, "phase": {"pending"}, "cursor": {cursor}}
	var page struct {
		Items []struct {
			Metadata struct {
				ID string `json:"session_id"`
			}
		}
		Cursor  string
		HasNext bool `json:"has_next_page"`
		Total   int
	}
	queueRequest(t, fake, http.MethodGet, "?"+query.Encode(), "", http.StatusOK, &page)
	if len(page.Items) != 1 || page.Items[0].Metadata.ID != wantID {
		t.Fatalf("page at %q has items %+v, want only %q", cursor, page.Items, wantID)
	}
	if page.Cursor != wantCursor || page.HasNext != wantNext || page.Total != wantTotal {
		t.Fatalf("page at %q has cursor %q, next %t and total %d, want %q, %t and %d", cursor, page.Cursor, page.HasNext, page.Total, wantCursor, wantNext, wantTotal)
	}
	return page.Cursor
}

func TestCloseRejectsLateWatch(t *testing.T) {
	t.Parallel()

	fake := &Fake{Token: "token", streams: make(map[int]*stream)}
	accepted := make(chan struct{})
	proceed := make(chan struct{})
	release := sync.OnceFunc(func() { close(proceed) })
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("cursor") == "late" {
			close(accepted)
			<-proceed
		}
		fake.serve(w, r)
	}))
	closing := make(chan struct{})
	server.Listener = &closeSignalListener{Listener: server.Listener, signal: sync.OnceFunc(func() { close(closing) })}
	server.Start()
	fake.Server = server
	t.Cleanup(fake.close)

	defer release()
	currentCtx, cancelCurrent := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancelCurrent()
	current, err := server.Client().Do(watchRequest(t, currentCtx, fake, "current"))
	if err != nil {
		t.Fatal(err)
	}
	defer current.Body.Close()
	if current.StatusCode != http.StatusOK || current.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("current watch did not open: %s, %q", current.Status, current.Header.Get("Content-Type"))
	}

	lateCtx, cancelLate := context.WithCancel(t.Context())
	defer cancelLate()
	late := watchRequest(t, lateCtx, fake, "late")
	type watchResult struct {
		status      int
		contentType string
		err         error
	}
	response := make(chan watchResult, 1)
	go func() {
		res, err := server.Client().Do(late)
		if err != nil {
			response <- watchResult{err: err}
			return
		}
		defer res.Body.Close()
		_, err = io.Copy(io.Discard, res.Body)
		response <- watchResult{status: res.StatusCode, contentType: res.Header.Get("Content-Type"), err: err}
	}()

	await := func(ch <-chan struct{}, event string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for %s", event)
		}
	}
	await(accepted, "the late request to reach the handler")
	done := make(chan struct{})
	go func() {
		fake.close()
		close(done)
	}()
	await(closing, "the listener to close")
	release()
	await(done, "fake cleanup with both clients still live")

	select {
	case result := <-response:
		if result.err != nil || result.status != http.StatusServiceUnavailable || result.contentType == "text/event-stream" {
			t.Fatalf("late watch response = %+v, want a completed HTTP 503 without SSE", result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for the late watch response")
	}
	if _, err := io.Copy(io.Discard, current.Body); err != nil {
		t.Fatalf("current watch failed to end cleanly: %v", err)
	}
	if cursors := fake.WatchCursors(); len(cursors) != 1 || cursors[0] != "current" {
		t.Fatalf("registered watch cursors = %v, want [current]", cursors)
	}
}

func TestCloseReleasesDelayedScriptedWatchFailure(t *testing.T) {
	t.Parallel()

	const delay = time.Hour
	for _, tc := range []struct {
		name        string
		script      func(*Fake)
		consumed    func(*Fake) bool
		wantStatus  int
		wantContent string
		wantBody    string
	}{
		{
			name:        "HTML maintenance page",
			script:      func(f *Fake) { f.ServeHTMLWatches(1) },
			consumed:    func(f *Fake) bool { return f.htmlWatches == 0 },
			wantStatus:  http.StatusOK,
			wantContent: "text/html",
			wantBody:    "<html>Maintenance</html>",
		},
		{
			name:        "503 response",
			script:      func(f *Fake) { f.FailWatches(1) },
			consumed:    func(f *Fake) bool { return f.failWatch == 0 },
			wantStatus:  http.StatusServiceUnavailable,
			wantContent: "application/json",
			wantBody:    `{"error":"unavailable"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fake := New(t, "token", "outpost")
			fake.DelayFailedWatches(delay)
			tc.script(fake)

			// The client context bounds the fixture, so a regression fails the
			// test instead of waiting for the full scripted delay.
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			type result struct {
				status      int
				contentType string
				body        string
				err         error
			}
			response := make(chan result, 1)
			go func() {
				res, err := fake.Server.Client().Do(watchRequest(t, ctx, fake, ""))
				if err != nil {
					response <- result{err: err}
					return
				}
				defer res.Body.Close()
				body, err := io.ReadAll(res.Body)
				response <- result{status: res.StatusCode, contentType: res.Header.Get("Content-Type"), body: strings.TrimSpace(string(body)), err: err}
			}()

			// The handler consumes the scripted failure in the same critical
			// section that picks the delay, so this shows it entered the
			// delayed branch while the client is still waiting.
			for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
				fake.mu.Lock()
				entered := tc.consumed(fake)
				fake.mu.Unlock()
				if entered {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("timed out waiting for the handler to enter the delayed branch")
				}
			}
			select {
			case res := <-response:
				t.Fatalf("watch returned before the fake closed: %+v", res)
			default:
			}

			started := time.Now()
			closed := make(chan struct{})
			go func() {
				fake.close()
				close(closed)
			}()
			select {
			case <-closed:
			case <-time.After(5 * time.Second):
				t.Fatalf("close waited for the %s scripted delay", delay)
			}
			if elapsed := time.Since(started); elapsed > 5*time.Second {
				t.Fatalf("close took %s, want a prompt return before the %s delay", elapsed, delay)
			}

			res := <-response
			if res.err != nil || res.status != tc.wantStatus || res.contentType != tc.wantContent || res.body != tc.wantBody {
				t.Fatalf("live client received %+v, want status %d, content type %q and body %q", res, tc.wantStatus, tc.wantContent, tc.wantBody)
			}
			if times := fake.FailedWatchTimes(); len(times) != 1 {
				t.Fatalf("recorded %d failed watch times, want 1", len(times))
			}

			// Cleanup runs close again, and repeated cleanup must not panic.
			fake.close()
		})
	}
}

func TestSleepKeepsOrdinaryDelay(t *testing.T) {
	t.Parallel()

	fake := New(t, "token", "outpost")
	fake.DelayFailedWatches(50 * time.Millisecond)
	fake.FailWatches(1)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	started := time.Now()
	res, err := fake.Server.Client().Do(watchRequest(t, ctx, fake, ""))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if elapsed := time.Since(started); elapsed < 50*time.Millisecond {
		t.Fatalf("scripted failure arrived after %s, want at least the 50ms delay", elapsed)
	}
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", res.StatusCode, http.StatusServiceUnavailable)
	}
}

func TestWatchSubscribesOnlyForItsOutpost(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		query     func(fake *Fake) url.Values
		subscribe bool
	}{
		{"expected outpost", func(f *Fake) url.Values { return url.Values{"watch": {"true"}, "outpost": {f.OutpostID}} }, true},
		{"omitted outpost", func(*Fake) url.Values { return url.Values{"watch": {"true"}} }, false},
		{"different outpost", func(*Fake) url.Values { return url.Values{"watch": {"true"}, "outpost": {"outpost_env-other"}} }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fake := New(t, "token", "outpost")
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, fake.Server.URL+"/opbeta/outposts/devins?"+tc.query(fake).Encode(), nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer token")
			res, err := fake.Server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()

			if !tc.subscribe {
				if res.StatusCode != http.StatusBadRequest || res.Header.Get("Content-Type") == "text/event-stream" {
					t.Fatalf("watch = %s %q, want a 400 without SSE", res.Status, res.Header.Get("Content-Type"))
				}
				if n := fake.Streams(); n != 0 {
					t.Fatalf("Streams() = %d, want 0", n)
				}
				if got := fake.WatchOutposts(); len(got) != 0 {
					t.Fatalf("WatchOutposts() = %v, want none", got)
				}
				return
			}
			if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "text/event-stream" {
				t.Fatalf("watch = %s %q, want an SSE stream", res.Status, res.Header.Get("Content-Type"))
			}
			waitForStreams(t, ctx, fake, 1)
			fake.AddSession("ses-1", true)
			buf := make([]byte, 5)
			if _, err := io.ReadFull(res.Body, buf); err != nil || string(buf) != "data:" {
				t.Fatalf("first event = %q, %v, want a data event", buf, err)
			}
			if got := fake.WatchOutposts(); !slices.Equal(got, []string{fake.OutpostID}) {
				t.Fatalf("WatchOutposts() = %v, want [%s]", got, fake.OutpostID)
			}
		})
	}
}

func TestEndStreamsAllowsAnotherWatch(t *testing.T) {
	t.Parallel()

	fake := New(t, "token", "outpost")
	for _, cursor := range []string{"first", "second"} {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		res, err := fake.Server.Client().Do(watchRequest(t, ctx, fake, cursor))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "text/event-stream" {
			t.Fatalf("watch at %q did not open: %s, %q", cursor, res.Status, res.Header.Get("Content-Type"))
		}
		// A handler that returns headers and exits at once would also pass the
		// status check, so require the fake to still hold the stream.
		waitForStreams(t, ctx, fake, 1)
		fake.EndStreams()
		if _, err := io.Copy(io.Discard, res.Body); err != nil {
			t.Fatalf("watch at %q failed to end cleanly: %v", cursor, err)
		}
		waitForStreams(t, ctx, fake, 0)
	}
}

// waitForStreams polls until the fake holds want open streams or ctx ends.
func waitForStreams(t *testing.T, ctx context.Context, fake *Fake, want int) {
	t.Helper()
	for fake.Streams() != want {
		select {
		case <-ctx.Done():
			t.Fatalf("Streams() = %d, want %d", fake.Streams(), want)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func watchRequest(t *testing.T, ctx context.Context, fake *Fake, cursor string) *http.Request {
	t.Helper()
	query := url.Values{"watch": {"true"}, "outpost": {fake.OutpostID}, "cursor": {cursor}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fake.Server.URL+"/opbeta/outposts/devins?"+query.Encode(), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+fake.Token)
	return req
}

type closeSignalListener struct {
	net.Listener
	signal func()
}

func (l *closeSignalListener) Close() error {
	err := l.Listener.Close()
	l.signal()
	return err
}

func TestEndStreamsUnblocksGatedWatch(t *testing.T) {
	t.Parallel()

	fake := New(t, "token", "outpost")
	ready := make(chan struct{}) // Never released: only EndStreams may unblock the handler.
	fake.GateNextWatch(ready)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, fake.Server.URL+"/opbeta/outposts/devins?watch=true&outpost="+url.QueryEscape(fake.OutpostID), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if fake.Streams() != 1 {
		t.Fatalf("Streams() = %d, want 1", fake.Streams())
	}

	fake.EndStreams()

	done := make(chan error, 1)
	go func() {
		_, err := io.ReadAll(resp.Body)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("read watch body: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("gated watch stayed open after EndStreams")
	}
}

// TestEndStreamsDeliversEventsOfReleasedGate releases the gate and ends the
// streams before the handler waits at the gate, so both are ready when it
// does. The handler must still deliver the replay and then the queued events.
func TestEndStreamsDeliversEventsOfReleasedGate(t *testing.T) {
	t.Parallel()

	// A handler that lets select choose between the gate and the stream end
	// passes one attempt in two, so repeat to make such a failure certain.
	for range 32 {
		fake := New(t, "token", "outpost")
		fake.AddSession("ses-replay-1", true)
		fake.AddSession("ses-replay-2", true)
		ready := make(chan struct{})
		fake.GateNextWatch(ready)
		fake.beforeGateWait = func() {
			fake.AddSession("ses-queued-1", true)
			fake.AddSession("ses-queued-2", true)
			close(ready)
			fake.EndStreams()
		}

		// The cursor of a list taken before the replayed events.
		resp, cancel := openGatedWatch(t, fake, "page-0@0")
		var got []string
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			payload, ok := strings.CutPrefix(scanner.Text(), "data: ")
			if !ok {
				continue
			}
			var event struct {
				Object struct {
					Metadata struct {
						SessionID string `json:"session_id"`
					} `json:"metadata"`
				} `json:"object"`
			}
			if err := json.Unmarshal([]byte(payload), &event); err != nil {
				t.Fatalf("decode watch event: %v", err)
			}
			got = append(got, event.Object.Metadata.SessionID)
		}
		// A nil error means that the body ended with EOF.
		if err := scanner.Err(); err != nil {
			t.Fatalf("read watch events: %v", err)
		}
		want := []string{"ses-replay-1", "ses-replay-2", "ses-queued-1", "ses-queued-2"}
		if !slices.Equal(got, want) {
			t.Fatalf("watch delivered %v, want %v", got, want)
		}
		cancel()
		resp.Body.Close()
	}
}

// TestCloseUnblocksGatedWatch checks that close ends a watch whose gate is
// never released, without delivering the events held at that gate.
func TestCloseUnblocksGatedWatch(t *testing.T) {
	t.Parallel()

	fake, _, resp := newGatedWatch(t)
	fake.AddSession("ses-1", true)
	fake.close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read watch body: %v", err)
	}
	if len(body) != 0 {
		t.Fatalf("watch delivered %q through a gate that stayed closed", body)
	}
}

// newGatedWatch gates the next watch of a fresh fake and opens it through
// openGatedWatch, whose request deadline makes a missing first event fail the
// test instead of blocking until the package timeout. It returns the fake, the
// channel that releases the gate and the response.
func newGatedWatch(t *testing.T) (*Fake, chan struct{}, *http.Response) {
	t.Helper()

	fake := New(t, "token", "outpost")
	ready := make(chan struct{})
	fake.GateNextWatch(ready)
	resp, _ := openGatedWatch(t, fake, "")
	return fake, ready, resp
}

// firstWatchSessionID returns the session id of the first data event on a
// watch body. It fails when the body ends, or the request deadline expires,
// before a data event arrives.
func firstWatchSessionID(body io.Reader) (string, error) {
	scanner := bufio.NewScanner(body)
	for scanner.Scan() {
		payload, ok := strings.CutPrefix(scanner.Text(), "data: ")
		if !ok {
			continue
		}
		var event struct {
			Object struct {
				Metadata struct {
					SessionID string `json:"session_id"`
				} `json:"metadata"`
			} `json:"object"`
		}
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			return "", fmt.Errorf("decode first event: %w", err)
		}
		return event.Object.Metadata.SessionID, nil
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("read first event: %w", err)
	}
	return "", errors.New("watch ended without a data event")
}

func TestGatedWatchReleaseStillStreamsFirstEvent(t *testing.T) {
	t.Parallel()

	fake, ready, resp := newGatedWatch(t)

	fake.AddSession("ses-1", true)
	close(ready)

	got, err := firstWatchSessionID(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if got != "ses-1" {
		t.Fatalf("first event session = %q, want %q", got, "ses-1")
	}
}

// TestFirstWatchSessionIDRejectsMissingAndUnrelatedEvents checks that the
// first-event helper behind the test above fails on a watch that ends without
// an event and reports the session of an unrelated event.
func TestFirstWatchSessionIDRejectsMissingAndUnrelatedEvents(t *testing.T) {
	t.Parallel()

	t.Run("missing event", func(t *testing.T) {
		t.Parallel()

		fake, ready, resp := newGatedWatch(t)
		close(ready)
		fake.EndStreams()

		if got, err := firstWatchSessionID(resp.Body); err == nil {
			t.Fatalf("first event session = %q, want an error for a watch without events", got)
		}
	})

	t.Run("unrelated session", func(t *testing.T) {
		t.Parallel()

		fake, ready, resp := newGatedWatch(t)
		fake.AddSession("ses-other", true)
		close(ready)

		got, err := firstWatchSessionID(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if got == "ses-1" {
			t.Fatalf("first event session = %q, want an unrelated session", got)
		}
	})
}

// TestGatedWatchKeepsEveryAnnouncedEventInOrder holds a watch at its gate,
// announces more events than the old 64-slot live queue held, and checks that
// the watch delivers all of them in order, followed by a final marker, once
// the gate opens. It then checks that EndStreams still ends the handler.
func TestGatedWatchKeepsEveryAnnouncedEventInOrder(t *testing.T) {
	t.Parallel()

	const announced = 200 // more than the 64 events a bounded live queue held

	fake := New(t, "token", "outpost")
	ready := make(chan struct{})
	fake.GateNextWatch(ready)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, fake.Server.URL+"/opbeta/outposts/devins?watch=true&outpost="+url.QueryEscape(fake.OutpostID), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if fake.Streams() != 1 {
		t.Fatalf("Streams() = %d, want 1", fake.Streams())
	}

	want := make([]string, 0, announced+1)
	for i := range announced {
		sid := "ses-" + strconv.Itoa(i)
		want = append(want, sid)
		fake.AddSession(sid, true)
	}
	const marker = "ses-marker"
	want = append(want, marker)
	fake.AddSession(marker, true)
	close(ready)

	type result struct {
		got []string
		err error
	}
	done := make(chan result, 1)
	go func() {
		var got []string
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			payload, ok := strings.CutPrefix(scanner.Text(), "data: ")
			if !ok {
				continue
			}
			var event struct {
				Object struct {
					Metadata struct {
						SessionID string `json:"session_id"`
					} `json:"metadata"`
				} `json:"object"`
			}
			if err := json.Unmarshal([]byte(payload), &event); err != nil {
				done <- result{got: got, err: err}
				return
			}
			got = append(got, event.Object.Metadata.SessionID)
			if event.Object.Metadata.SessionID == marker {
				break
			}
		}
		done <- result{got: got, err: scanner.Err()}
	}()
	select {
	case res := <-done:
		if res.err != nil {
			t.Fatalf("read watch events: %v", res.err)
		}
		if !slices.Equal(res.got, want) {
			t.Fatalf("watch delivered %d events, want %d in order ending with %q; got %v", len(res.got), len(want), marker, res.got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("watch did not deliver every announced event and the marker")
	}

	// EndStreams still ends the handler after a large backlog.
	fake.EndStreams()
	ended := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, resp.Body)
		ended <- err
	}()
	select {
	case err := <-ended:
		if err != nil {
			t.Fatalf("read watch body after EndStreams: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watch stayed open after EndStreams")
	}
}

func openGatedWatch(t *testing.T, fake *Fake, cursor string) (*http.Response, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	target := fake.Server.URL + "/opbeta/outposts/devins?watch=true&outpost=" + url.QueryEscape(fake.OutpostID)
	if cursor != "" {
		target += "&cursor=" + url.QueryEscape(cursor)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		resp.Body.Close()
	})
	return resp, cancel
}

// A gated watch used to hold 64 events in a fixed buffer and drop the rest.
func TestGatedWatchDeliversEveryAnnouncedEventInOrder(t *testing.T) {
	t.Parallel()

	const sessions = 65 // One more than the old per-watch buffer of 64.
	fake := New(t, "token", "outpost")
	ready := make(chan struct{})
	fake.GateNextWatch(ready)
	resp, _ := openGatedWatch(t, fake, "")

	for i := range sessions {
		fake.AddSession(fmt.Sprintf("ses-%03d", i), true)
	}
	close(ready)

	events := readEventSessions(t, resp.Body)
	for i := range sessions {
		want := fmt.Sprintf("ses-%03d", i)
		select {
		case got, ok := <-events:
			if !ok {
				t.Fatalf("watch ended after %d events, want %d", i, sessions)
			}
			if got != want {
				t.Fatalf("event %d = %q, want %q", i, got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("read %d of %d events before the timeout", i, sessions)
		}
	}
	fake.AddSession("ses-live", true)
	select {
	case got := <-events:
		if got != "ses-live" {
			t.Fatalf("live event = %q, want ses-live", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no live event after the gated queue drained")
	}
}

func TestGatedWatchDeliversReplayBacklogBeforeQueuedEvents(t *testing.T) {
	t.Parallel()

	fake := New(t, "token", "outpost")
	// A list cursor carries the event sequence at list time; the session
	// announced after it is replayed to a watch that opens with it.
	fake.mu.Lock()
	cursor := fmt.Sprintf("page-0%s%d", eventSeqSeparator, fake.seq)
	fake.mu.Unlock()
	fake.AddSession("ses-replay", true)

	ready := make(chan struct{})
	fake.GateNextWatch(ready)
	resp, _ := openGatedWatch(t, fake, cursor)
	for i := range 3 {
		fake.AddSession(fmt.Sprintf("ses-queued-%d", i), true)
	}
	close(ready)

	events := readEventSessions(t, resp.Body)
	for _, want := range []string{"ses-replay", "ses-queued-0", "ses-queued-1", "ses-queued-2"} {
		select {
		case got := <-events:
			if got != want {
				t.Fatalf("event = %q, want %q", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no %q event before the timeout", want)
		}
	}
}

func TestEndStreamsUnblocksGatedWatchWithQueuedEvents(t *testing.T) {
	t.Parallel()

	fake := New(t, "token", "outpost")
	ready := make(chan struct{}) // Never released: only EndStreams may unblock the handler.
	fake.GateNextWatch(ready)
	resp, _ := openGatedWatch(t, fake, "")

	for i := range 65 {
		fake.AddSession(fmt.Sprintf("ses-%03d", i), true)
	}
	fake.EndStreams()

	done := make(chan error, 1)
	go func() {
		_, err := io.ReadAll(resp.Body)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("read watch body: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("gated watch with queued events stayed open after EndStreams")
	}
}

// TestGateLookupsHoldsOnlyGatedEntryLookups checks that a lookup gate holds the
// lookups of its entry until release or until the client gives up, and leaves
// the lookups of other entries and other calls alone.
func TestGateLookupsHoldsOnlyGatedEntryLookups(t *testing.T) {
	t.Parallel()
	fake := New(t, "token", "outpost")
	fake.AddSession("ses-gated", false)
	fake.AddSession("ses-free", false)
	gate := fake.GateLookups("ses-gated")
	lookup := func(ctx context.Context, sid string) (int, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fake.Server.URL+"/opbeta/outposts/devins/"+sid, nil)
		if err != nil {
			return 0, err
		}
		req.Header.Set("Authorization", "Bearer token")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, err
		}
		defer resp.Body.Close()
		return resp.StatusCode, nil
	}

	if status, err := lookup(t.Context(), "ses-free"); err != nil || status != http.StatusOK {
		t.Fatalf("lookup of an ungated entry = %d, %v", status, err)
	}
	// A canceled client request ends the held lookup.
	ctx, cancel := context.WithCancel(t.Context())
	canceled := make(chan error, 1)
	go func() {
		_, err := lookup(ctx, "ses-gated")
		canceled <- err
	}()
	<-gate.Entered()
	if status, err := lookup(t.Context(), "ses-free"); err != nil || status != http.StatusOK {
		t.Fatalf("lookup of an ungated entry while one is held = %d, %v", status, err)
	}
	cancel()
	if err := <-canceled; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled lookup = %v, want context canceled", err)
	}
	select {
	case <-gate.Canceled():
	case <-time.After(5 * time.Second):
		t.Fatal("the gate did not record the canceled lookup")
	}

	// Release lets a held lookup and later lookups through.
	released := make(chan int, 1)
	go func() {
		status, _ := lookup(t.Context(), "ses-gated")
		released <- status
	}()
	deadline := time.Now().Add(5 * time.Second)
	for gate.Lookups() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	gate.Release()
	if status := <-released; status != http.StatusOK {
		t.Fatalf("released lookup = %d, want 200", status)
	}
	if status, err := lookup(t.Context(), "ses-gated"); err != nil || status != http.StatusOK {
		t.Fatalf("lookup after release = %d, %v", status, err)
	}
}

// TestAddedTokenAuthenticatesAndIsRecorded covers a second API token: the fake
// accepts it besides Token, rejects any other token, and records which token
// made each claim.
func TestAddedTokenAuthenticatesAndIsRecorded(t *testing.T) {
	t.Parallel()
	fake := New(t, "primary", "outpost")
	fake.AddToken("secondary")
	fake.AddSession("ses-1", false)
	claim := func(token string) int {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, fake.Server.URL+"/opbeta/outposts/devins/ses-1/claim",
			strings.NewReader(`{"acceptor_id":"acceptor"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := fake.Server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		return res.StatusCode
	}
	for _, tc := range []struct {
		token string
		want  int
	}{{"primary", http.StatusOK}, {"secondary", http.StatusOK}, {"unknown", http.StatusUnauthorized}, {"", http.StatusUnauthorized}} {
		if got := claim(tc.token); got != tc.want {
			t.Fatalf("claim with token %q: status = %d, want %d", tc.token, got, tc.want)
		}
	}
	if got, want := fake.ClaimTokens("ses-1"), []string{"primary", "secondary"}; !slices.Equal(got, want) {
		t.Fatalf("claim tokens = %v, want %v", got, want)
	}
}
