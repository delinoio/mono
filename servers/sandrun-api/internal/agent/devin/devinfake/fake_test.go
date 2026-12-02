// SPDX-License-Identifier: FSL-1.1-ALv2

package devinfake

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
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
			lastCursor: "page-2",
		},
		{
			name:       "delete the first two sessions",
			sessionIDs: []string{"ses-1", "ses-2", "ses-3"},
			delete:     true,
			lastCursor: "page-3",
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
	}{
		{
			name: "delete",
			remove: func(t *testing.T, fake *Fake) {
				fake.DeleteSession("ses-1")
			},
		},
		{
			name: "forget",
			remove: func(t *testing.T, fake *Fake) {
				fake.Forget("ses-1")
			},
		},
		{
			name: "release a terminated session",
			remove: func(t *testing.T, fake *Fake) {
				const acceptor = `{"acceptor_id":"test-acceptor"}`
				queueRequest(t, fake, http.MethodPost, "/ses-1/claim", acceptor, http.StatusOK, nil)
				fake.SetSessionStatusSilently("ses-1", "terminated")
				queueRequest(t, fake, http.MethodPost, "/ses-1/release", acceptor, http.StatusNoContent, nil)
			},
		},
		{name: "replace without deletion"},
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
			checkQueuePage(t, fake, cursor, "ses-1", "page-3", false, 2)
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
		fake.EndStreams()
		if _, err := io.Copy(io.Discard, res.Body); err != nil {
			t.Fatalf("watch at %q failed to end cleanly: %v", cursor, err)
		}
	}
}

func watchRequest(t *testing.T, ctx context.Context, fake *Fake, cursor string) *http.Request {
	t.Helper()
	query := url.Values{"watch": {"true"}, "cursor": {cursor}}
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

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, fake.Server.URL+"/opbeta/outposts/devins?watch=true", nil)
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

func TestGatedWatchReleaseStillStreamsFirstEvent(t *testing.T) {
	t.Parallel()

	fake := New(t, "token", "outpost")
	ready := make(chan struct{})
	fake.GateNextWatch(ready)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, fake.Server.URL+"/opbeta/outposts/devins?watch=true", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	fake.AddSession("ses-1", true)
	close(ready)

	buf := make([]byte, 5)
	if _, err := io.ReadFull(resp.Body, buf); err != nil {
		t.Fatalf("read first event: %v", err)
	}
	if string(buf) != "data:" {
		t.Fatalf("first bytes = %q, want data event", buf)
	}
}
