// SPDX-License-Identifier: FSL-1.1-ALv2

package vendorhttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"
)

func TestReadEvents(t *testing.T) {
	body := ": connected\n\nevent: created\nid: c1\ndata: {\"id\":\"a\",\ndata: \"x\":1}\n\nevent: heartbeat\ndata: {}\n\nid: c2\n\ndata: plain\n\n"
	var got []Event
	if err := ReadEvents(strings.NewReader(body), func(e Event) error { got = append(got, e); return nil }); err != nil {
		t.Fatal(err)
	}
	want := []Event{
		{ID: "c1", Name: "created", Data: []byte("{\"id\":\"a\",\n\"x\":1}")},
		{ID: "c1", Name: "heartbeat", Data: []byte("{}")},
		{ID: "c2", Name: "message", Data: []byte("plain")},
	}
	if len(got) != len(want) {
		t.Fatalf("events %+v", got)
	}
	for i := range want {
		if got[i].ID != want[i].ID || got[i].Name != want[i].Name || !bytes.Equal(got[i].Data, want[i].Data) {
			t.Fatalf("event %d: %+v, want %+v", i, got[i], want[i])
		}
	}
	stop := errors.New("stop")
	if err := ReadEvents(strings.NewReader(body), func(Event) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("callback error: %v", err)
	}
}

func TestReadEventsLineEndingsAndBOM(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want []Event
	}{
		{"LF", "data: ok\n\n", []Event{{Name: "message", Data: []byte("ok")}}},
		{"CRLF", "data: ok\r\n\r\n", []Event{{Name: "message", Data: []byte("ok")}}},
		{"CR", "data: ok\r\r", []Event{{Name: "message", Data: []byte("ok")}}},
		{"empty data", "data\n\n", []Event{{Name: "message", Data: []byte{}}}},
		{"empty data lines", "data:\ndata: ok\ndata:\n\n", []Event{{Name: "message", Data: []byte("\nok\n")}}},
		{
			"mixed with split CRLF",
			"event: created\r\nid: c1\rdata: first\n: comment\rdata: second\r\n\r\ndata: after\n\n",
			[]Event{
				{ID: "c1", Name: "created", Data: []byte("first\nsecond")},
				{ID: "c1", Name: "message", Data: []byte("after")},
			},
		},
		{"BOM before data", "\uFEFFdata: ok\n\n", []Event{{Name: "message", Data: []byte("ok")}}},
		{
			"BOM before event and in data",
			"\uFEFFevent: created\rdata: \uFEFFok\n\n",
			[]Event{{Name: "created", Data: []byte("\uFEFFok")}},
		},
		{"second leading BOM", "\uFEFF\uFEFFdata: ignored\n\n", nil},
		{"BOM at start of later line", ": comment\n\uFEFFdata: ignored\n\n", nil},
		{"incomplete at EOF", "data: incomplete\r", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []Event
			reader := iotest.OneByteReader(strings.NewReader(tc.body))
			if err := ReadEvents(reader, func(e Event) error {
				got = append(got, e)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("events = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestReadEventsDispatchesCRBeforeReadingAgain(t *testing.T) {
	stop := errors.New("stop after event")
	readErr := errors.New("unexpected read")
	reader := io.MultiReader(strings.NewReader("data: ok\r\r"), iotest.ErrReader(readErr))
	err := ReadEvents(reader, func(e Event) error {
		if e.Name != "message" || string(e.Data) != "ok" {
			t.Fatalf("unexpected event: %+v", e)
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatalf("ReadEvents returned %v, want %v", err, stop)
	}
}

func TestReadEventsReaderErrorAndLineLimit(t *testing.T) {
	readErr := errors.New("failed to read stream")
	reader := io.MultiReader(strings.NewReader("data: incomplete\r"), iotest.ErrReader(readErr))
	unexpectedEvent := func(e Event) error {
		t.Fatalf("unexpected event: %+v", e)
		return nil
	}
	if err := ReadEvents(reader, unexpectedEvent); !errors.Is(err, readErr) {
		t.Fatalf("ReadEvents returned %v, want %v", err, readErr)
	}
	for _, ending := range []string{"\n", "\r\n", "\r"} {
		line := "data:" + strings.Repeat("a", maxEventLine-len("data:"))
		if err := ReadEvents(strings.NewReader(line+ending+ending), unexpectedEvent); err == nil {
			t.Errorf("ReadEvents accepted an oversized line ending in %q", ending)
		}
	}
}

func TestReadEventsPayloadLimit(t *testing.T) {
	const limit = 1 << 20
	first := strings.Repeat("é", limit/4)
	second := strings.Repeat("b", limit-len(first)-1)
	for _, tc := range []struct {
		name   string
		suffix string
	}{
		{name: "at limit"},
		{name: "over limit from data", suffix: "b"},
		{name: "over limit from separator", suffix: "\rdata:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "id: cursor\ndata: before\n\nevent: large\r\ndata: " + first +
				"\r\ndata: " + second + tc.suffix + "\r\n\r\ndata: after\n\n"
			var got []Event
			err := ReadEvents(strings.NewReader(body), func(e Event) error {
				got = append(got, e)
				return nil
			})
			if tc.suffix != "" {
				if err == nil || err.Error() != fmt.Sprintf("event stream payload exceeds %d bytes", limit) {
					t.Errorf("ReadEvents returned %v, want a payload limit error", err)
				}
				if len(got) != 1 || got[0].ID != "cursor" || string(got[0].Data) != "before" {
					t.Errorf("want only the preceding event, got %d events", len(got))
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := []Event{
				{ID: "cursor", Name: "message", Data: []byte("before")},
				{ID: "cursor", Name: "large", Data: []byte(first + "\n" + second)},
				{ID: "cursor", Name: "message", Data: []byte("after")},
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("want three ordered events with ID carryover and complete payloads, got %d events", len(got))
			}
		})
	}
}

func TestReadEventsSingleLinePayloadLimit(t *testing.T) {
	const limit = 1 << 20
	const prefix = `{"pad":"`
	const suffix = `"}`
	data := prefix + strings.Repeat("x", limit-len(prefix)-len(suffix)) + suffix
	if len(data) != limit {
		t.Fatalf("fixture length = %d, want %d", len(data), limit)
	}

	for _, tc := range []struct {
		name   string
		ending string
		prefix string
		wantID string
	}{
		{name: "LF with initial BOM", ending: "\n", prefix: "\uFEFF"},
		{name: "CRLF with preceding ID", ending: "\r\n", prefix: "id: cursor\r\n", wantID: "cursor"},
		{name: "CR", ending: "\r"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := tc.prefix + "data: " + data + tc.ending + tc.ending
			var got []Event
			if err := ReadEvents(strings.NewReader(body), func(e Event) error {
				got = append(got, e)
				return nil
			}); err != nil {
				t.Fatalf("ReadEvents returned %v", err)
			}
			if len(got) != 1 || got[0].ID != tc.wantID || got[0].Name != "message" || string(got[0].Data) != data {
				t.Fatalf("events = %#v, want one exact %d-byte event with ID %q", got, limit, tc.wantID)
			}
		})
	}

	tooLarge := prefix + strings.Repeat("x", limit-len(prefix)-len(suffix)+1) + suffix
	body := "data: " + tooLarge + "\r\n\r\ndata: {\"small\":true}\n\n"
	var got []Event
	err := ReadEvents(strings.NewReader(body), func(e Event) error {
		got = append(got, e)
		return nil
	})
	if err == nil || err.Error() != fmt.Sprintf("event stream payload exceeds %d bytes", limit) {
		t.Fatalf("ReadEvents returned %v, want payload size error", err)
	}
	if len(got) != 0 {
		t.Fatalf("dispatched %d events before rejecting the oversized payload", len(got))
	}
}

func TestClientRequiresJSONForDestination(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"empty 200", http.StatusOK, ""},
		{"whitespace 200", http.StatusOK, " \t\r\n"},
		{"bodyless 204", http.StatusNoContent, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				if tc.body != "" {
					fmt.Fprint(w, tc.body)
				}
			}))
			defer srv.Close()
			c := &Client{Vendor: "TEST", BaseURL: srv.URL}
			var out struct{ Value string }
			err := c.Do(t.Context(), "get", http.MethodGet, "/", nil, nil, &out)
			if err == nil || err.Error() != "TEST get: decode response: empty body" {
				t.Fatalf("required JSON: got %v, want an empty-body decode error", err)
			}
			if err := c.Do(t.Context(), "release", http.MethodPost, "/", nil, nil, nil); err != nil {
				t.Fatalf("no destination: %v", err)
			}
		})
	}
}

func TestClientMalformedJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"value":`)
	}))
	defer srv.Close()
	c := &Client{Vendor: "TEST", BaseURL: srv.URL}
	var out struct{ Value string }
	err := c.Do(t.Context(), "get", http.MethodGet, "/", nil, nil, &out)
	var syntaxErr *json.SyntaxError
	if !errors.As(err, &syntaxErr) || !strings.HasPrefix(err.Error(), "TEST get: decode response: ") {
		t.Fatalf("malformed JSON: got %v, want a wrapped JSON syntax error", err)
	}
}

type streamTransport func(*http.Request) (*http.Response, error)

func (f streamTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type streamBody struct {
	io.Reader
	reads  int
	closed bool
}

func (b *streamBody) Read(p []byte) (int, error) {
	b.reads++
	return b.Reader.Read(p)
}

func (b *streamBody) Close() error {
	b.closed = true
	return nil
}

func TestStreamMediaType(t *testing.T) {
	for _, tc := range []struct {
		name        string
		contentType string
		wantEvent   bool
	}{
		{name: "HTML", contentType: "text/html; vendor=private-header"},
		{name: "missing"},
		{name: "malformed", contentType: "text/event-stream; private-header"},
		{name: "SSE", contentType: "text/event-stream", wantEvent: true},
		{name: "SSE with parameters", contentType: "Text/Event-Stream; charset=utf-8", wantEvent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := "<html>Maintenance</html>"
			if tc.wantEvent {
				payload = "data: {}\n\n"
			}
			body := &streamBody{Reader: strings.NewReader(payload)}
			header := make(http.Header)
			if tc.contentType != "" {
				header.Set("Content-Type", tc.contentType)
			}
			c := &Client{
				Vendor: "TEST", BaseURL: "https://vendor.example", Auth: Bearer("test-credential"),
				HTTP: &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
					if got := r.Header.Get("Accept"); got != "text/event-stream" {
						t.Errorf("Accept = %q, want text/event-stream", got)
					}
					return &http.Response{StatusCode: http.StatusOK, Header: header, Body: body}, nil
				})},
			}
			var events []Event
			err := c.Stream(t.Context(), "watch", "/stream", nil, nil, func(e Event) error {
				events = append(events, e)
				return nil
			})
			if !body.closed {
				t.Error("response body was left open")
			}
			if tc.wantEvent {
				if err != nil || len(events) != 1 || string(events[0].Data) != "{}" {
					t.Fatalf("stream returned error %v and events %+v, want one event and clean EOF", err, events)
				}
				return
			}
			if err == nil || err.Error() != "TEST watch: expected Content-Type text/event-stream" {
				t.Errorf("stream returned %v, want a sanitized media type error", err)
			}
			if body.reads != 0 || len(events) != 0 {
				t.Errorf("stream read the body %d times and dispatched %d events", body.reads, len(events))
			}
		})
	}
}

func TestStreamCanceledBeforeReadingResponse(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	body := &streamBody{Reader: strings.NewReader("data: {}\n\n")}
	c := &Client{
		Vendor: "TEST", BaseURL: "https://vendor.example",
		HTTP: &http.Client{Transport: streamTransport(func(*http.Request) (*http.Response, error) {
			cancel()
			return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
		})},
	}
	err := c.Stream(ctx, "watch", "/stream", nil, nil, func(Event) error {
		t.Error("canceled stream dispatched an event")
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("stream returned %v, want context.Canceled", err)
	}
	if body.reads != 0 || !body.closed {
		t.Errorf("canceled stream read the body %d times, closed = %t", body.reads, body.closed)
	}
}

func TestStreamBufferedEvents(t *testing.T) {
	callbackErr := errors.New("callback failed")
	for _, tc := range []struct {
		name             string
		cancelOnRead     bool
		cancelInCallback bool
		callbackErr      error
		wantErr          error
		wantEvents       []string
		wantReads        int
	}{
		{name: "cancel before dispatch", cancelOnRead: true, wantErr: context.Canceled, wantReads: 1},
		{name: "cancel during callback", cancelInCallback: true, wantErr: context.Canceled, wantEvents: []string{"first"}, wantReads: 1},
		{name: "active through EOF", wantEvents: []string{"first", "second"}, wantReads: 2},
		{name: "callback error", callbackErr: callbackErr, wantErr: callbackErr, wantEvents: []string{"first"}, wantReads: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			body := &streamBody{Reader: strings.NewReader("data: first\n\ndata: second\n\n")}
			var responseBody io.ReadCloser = body
			if tc.cancelOnRead {
				responseBody = cancelingBody{ReadCloser: body, cancel: cancel}
			}
			c := &Client{
				Vendor: "TEST", BaseURL: "https://vendor.example",
				HTTP: &http.Client{Transport: streamTransport(func(*http.Request) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"text/event-stream"}},
						Body:       responseBody,
					}, nil
				})},
			}
			var events []string
			err := c.Stream(ctx, "watch", "/stream", nil, nil, func(e Event) error {
				events = append(events, string(e.Data))
				if tc.cancelInCallback {
					cancel()
				}
				return tc.callbackErr
			})
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("stream returned %v, want %v", err, tc.wantErr)
			}
			if !reflect.DeepEqual(events, tc.wantEvents) {
				t.Errorf("dispatched %q, want %q", events, tc.wantEvents)
			}
			if body.reads != tc.wantReads || !body.closed {
				t.Errorf("body reads = %d, want %d, closed = %t, want true", body.reads, tc.wantReads, body.closed)
			}
		})
	}
}

// failingBody returns err from every Read call.
type failingBody struct{ err error }

func (b failingBody) Read([]byte) (int, error) { return 0, b.err }

func (failingBody) Close() error { return nil }

func sseClient(body io.ReadCloser) *Client {
	return &Client{
		Vendor: "TEST", BaseURL: "https://vendor.example",
		HTTP: &http.Client{Transport: streamTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       body,
			}, nil
		})},
	}
}

func TestStreamPreservesCallbackURLErrors(t *testing.T) {
	urlErr := &url.Error{Op: "parse", URL: "fixture", Err: errors.New("invalid fixture value")}
	for _, tc := range []struct {
		name        string
		callbackErr error
	}{
		{name: "direct url error", callbackErr: urlErr},
		{name: "wrapped url error", callbackErr: fmt.Errorf("handle event: %w", urlErr)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := sseClient(io.NopCloser(strings.NewReader("data: sample\n\n")))
			err := c.Stream(t.Context(), "watch", "/stream", nil, nil, func(Event) error { return tc.callbackErr })
			if !errors.Is(err, tc.callbackErr) {
				t.Fatalf("stream returned %v, want an error matching the callback error", err)
			}
			var got *url.Error
			if !errors.As(err, &got) || got != urlErr {
				t.Errorf("errors.As recovered %v, want the callback's *url.Error", got)
			}
			if !strings.HasPrefix(err.Error(), "TEST watch: ") {
				t.Errorf("stream error %q lost the vendor and operation prefix", err)
			}
		})
	}
}

func TestStreamRedactsTransportAndBodyURLErrors(t *testing.T) {
	const marker = "marker=fixture-only"
	sentinel := errors.New("fixture failure")
	for _, tc := range []struct {
		name   string
		client func() *Client
	}{
		{name: "transport error", client: func() *Client {
			return &Client{
				Vendor: "TEST", BaseURL: "https://vendor.example",
				HTTP: &http.Client{Transport: streamTransport(func(*http.Request) (*http.Response, error) {
					return nil, sentinel
				})},
			}
		}},
		{name: "response body error", client: func() *Client {
			return sseClient(failingBody{err: &url.Error{
				Op: "Get", URL: "https://vendor.example/stream?" + marker, Err: sentinel,
			}})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.client().Stream(t.Context(), "watch", "/stream", url.Values{"marker": {"fixture-only"}}, nil, func(Event) error {
				t.Error("failed stream dispatched an event")
				return nil
			})
			if !errors.Is(err, sentinel) {
				t.Fatalf("stream returned %v, want an error matching the underlying cause", err)
			}
			var ue *url.Error
			if errors.As(err, &ue) {
				t.Errorf("stream error still exposes %v", ue)
			}
			for _, leaked := range []string{"vendor.example", "marker", marker} {
				if strings.Contains(err.Error(), leaked) {
					t.Errorf("diagnostic %q contains %q", err, leaked)
				}
			}
		})
	}
}

func TestStreamCallbackCancelingContextWithURLError(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := sseClient(io.NopCloser(strings.NewReader("data: sample\n\n")))
	err := c.Stream(ctx, "watch", "/stream", nil, nil, func(Event) error {
		cancel()
		return &url.Error{Op: "parse", URL: "fixture", Err: errors.New("invalid fixture value")}
	})
	if err != context.Canceled {
		t.Errorf("stream returned %v, want context.Canceled", err)
	}
}

func TestClientSuccessfulJSONAndSSE(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/ok":
			fmt.Fprint(w, `{"value":"v"}`)
		case "/stream":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "event: a\nid: 1\ndata: {}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := &Client{Vendor: "TEST", BaseURL: srv.URL, Auth: Bearer("secret-token")}
	ctx := context.Background()
	var out struct{ Value string }
	if err := c.Do(ctx, "get", http.MethodGet, "/ok", nil, nil, &out); err != nil || out.Value != "v" {
		t.Fatalf("ok: %v %+v", err, out)
	}
	var events []Event
	if err := c.Stream(ctx, "watch", "/stream", nil, nil, func(e Event) error { events = append(events, e); return nil }); err != nil || len(events) != 1 || events[0].ID != "1" {
		t.Fatalf("stream: %v %+v", err, events)
	}
}

func TestStreamErrorBodyDeadline(t *testing.T) {
	const budget = 150 * time.Millisecond
	t.Run("diagnostic-timeout", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			// The diagnostic read stalls, so only the diagnostic budget can end it.
			// synctest advances its fake clock, so the test never sleeps on wall time.
			assertStalledDiagnosticRead(t, budget, false)
		})
	})
	t.Run("parent-cancellation", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			// The budget is far away, so only the parent cancellation can end the read.
			assertStalledDiagnosticRead(t, time.Minute, true)
		})
	})
	t.Run("healthy", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.(http.Flusher).Flush()
			time.Sleep(2 * budget)
			fmt.Fprint(w, "data: delayed event\n\n")
		}))
		t.Cleanup(srv.Close)
		ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
		defer stop()
		c := Client{Vendor: "DEVIN", BaseURL: srv.URL, StreamErrorBodyTimeout: budget}
		var data string
		err := c.Stream(ctx, "watch_queue", "/healthy", nil, nil, func(e Event) error {
			data = string(e.Data)
			return nil
		})
		if err != nil || data != "delayed event" {
			t.Fatalf("healthy stream: data %q, error %v", data, err)
		}
	})
}

// diagnosticBody is an error response body whose Read stalls until the HTTP
// request context ends. It records that Read was entered and why it ended.
type diagnosticBody struct {
	reqCtx  context.Context
	entered chan struct{} // closed when Read is first entered
	ended   chan struct{} // closed when Read returns
	closed  bool
}

func (b *diagnosticBody) Read([]byte) (int, error) {
	select {
	case <-b.entered:
	default:
		close(b.entered)
	}
	<-b.reqCtx.Done()
	close(b.ended)
	return 0, b.reqCtx.Err()
}

func (b *diagnosticBody) Close() error {
	b.closed = true
	return nil
}

// assertStalledDiagnosticRead runs Stream against a 503 response whose body
// stalls, and checks that Stream really read the body and why the read ended.
// It must run inside a synctest bubble. With cancelParent set, the caller
// context is canceled after the read starts; otherwise the budget elapses.
func assertStalledDiagnosticRead(t *testing.T, budget time.Duration, cancelParent bool) {
	t.Helper()
	parent, cancelCaller := context.WithCancel(t.Context())
	defer cancelCaller()
	body := &diagnosticBody{entered: make(chan struct{}), ended: make(chan struct{})}
	c := Client{
		Vendor: "DEVIN", BaseURL: "https://vendor.example", StreamErrorBodyTimeout: budget,
		HTTP: &http.Client{Transport: streamTransport(func(req *http.Request) (*http.Response, error) {
			body.reqCtx = req.Context()
			return &http.Response{
				StatusCode: http.StatusServiceUnavailable,
				Header:     http.Header{"Retry-After": {"7"}},
				Body:       body,
				Request:    req,
			}, nil
		})},
	}

	start := time.Now()
	result := make(chan error, 1)
	go func() {
		result <- c.Stream(parent, "watch_queue", "/stream", nil, nil, func(e Event) error {
			t.Errorf("unexpected event: %+v", e)
			return nil
		})
	}()

	select {
	case <-body.entered:
	case err := <-result:
		t.Fatalf("Stream returned %v without reading the diagnostic body", err)
	}
	if cancelParent {
		cancelCaller()
	}
	err := <-result

	select {
	case <-body.ended:
	default:
		t.Fatal("Stream returned before the diagnostic body read ended")
	}
	elapsed := time.Since(start)
	if cancelParent {
		if parent.Err() == nil || elapsed != 0 {
			t.Errorf("read ended after %v with caller error %v, want an immediate end caused by the caller", elapsed, parent.Err())
		}
	} else if parent.Err() != nil || elapsed != budget {
		t.Errorf("read ended after %v with caller error %v, want the budget %v to end it", elapsed, parent.Err(), budget)
	}
	if body.reqCtx.Err() == nil {
		t.Error("HTTP request context was not canceled")
	}
	if !body.closed {
		t.Error("response body was not closed")
	}
	want := StatusError{Vendor: "DEVIN", Op: "watch_queue", Status: http.StatusServiceUnavailable, RetryAfter: 7 * time.Second}
	if got, ok := AsStatus(err); !ok || *got != want {
		t.Fatalf("status error = %#v, want %+v", err, want)
	}
}

type cancelingBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b cancelingBody) Read(p []byte) (int, error) {
	b.cancel()
	return b.ReadCloser.Read(p)
}

func TestClientRetryAfterRange(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, header string
		want         time.Duration
	}{
		{"ordinary", "7", 7 * time.Second},
		{"maximum", "9223372036", 9223372036 * time.Second},
		{"first out of range", "9223372037", 0},
		{"wraps to a positive delay", "18446744074", 0},
		{"integer overflow", "9223372036854775808", 0},
		{"negative", "-1", 0},
		{"signed positive", "+7", 0},
		{"signed zero", "+0", 0},
		{"leading zeros", "007", 7 * time.Second},
		{"zero", "0", 0},
		{"decimal fraction", "7.5", 0},
		{"exponent", "1e3", 0},
		{"hexadecimal", "0x7", 0},
		{"embedded space", "7 7", 0},
		{"trailing unit", "7s", 0},
		{"underscore separator", "1_000", 0},
		{"malformed", "soon", 0},
		{"absent", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.header != "" {
					w.Header().Set("Retry-After", tc.header)
				}
				w.WriteHeader(http.StatusServiceUnavailable)
				fmt.Fprint(w, `{"error":{"code":"invalid_api_key"}}`)
			}))
			t.Cleanup(srv.Close)
			c := Client{Vendor: "OPENAI_CODEX", BaseURL: srv.URL, Logger: slog.New(slog.DiscardHandler)}

			for _, op := range []string{"claim", "watch"} {
				t.Run(op, func(t *testing.T) {
					var err error
					if op == "claim" {
						err = c.Do(t.Context(), op, http.MethodGet, "/", nil, nil, nil)
					} else {
						err = c.Stream(t.Context(), op, "/", nil, nil, func(e Event) error {
							t.Fatalf("unexpected event: %+v", e)
							return nil
						})
					}

					want := StatusError{
						Vendor: c.Vendor, Op: op, Status: http.StatusServiceUnavailable,
						Code: "invalid_api_key", RetryAfter: tc.want,
					}
					if status, ok := AsStatus(err); !ok || *status != want {
						t.Fatalf("error = %v, status = %#v, want %+v", err, status, want)
					}
				})
			}
		})
	}
}

func TestClientErrorsAndLogs(t *testing.T) {
	for _, tc := range []struct {
		name, vendor, body, wantCode string
	}{
		{"known nested code", "OPENAI_CODEX", `{"error":{"code":"invalid_api_key","message":"fixture-message"}}`, "invalid_api_key"},
		{"known top-level code", "OPENAI_CODEX", `{"code":"invalid_api_key","error":"fixture-error","message":"fixture-message"}`, "invalid_api_key"},
		{"unknown codes", "OPENAI_CODEX", `{"code":"fixture-code","message":"fixture-message","error":{"code":"fixture-nested-code","message":"fixture-nested-message"},"token":"fixture-response-token"}`, ""},
		{"object code", "OPENAI_CODEX", `{"code":{"code":"invalid_api_key","message":"fixture-message"}}`, ""},
		{"numeric code", "OPENAI_CODEX", `{"error":{"code":123,"message":"fixture-message"}}`, ""},
		{"message with known text", "OPENAI_CODEX", `{"message":"invalid_api_key","error":{"message":"invalid_api_key"}}`, ""},
		{"plain error with known text", "OPENAI_CODEX", `{"error":"invalid_api_key"}`, ""},
		{"different case", "OPENAI_CODEX", `{"code":"INVALID_API_KEY","error":{"Code":"invalid_api_key"}}`, ""},
		{"extra whitespace in code", "OPENAI_CODEX", `{"code":"invalid_api_key "}`, ""},
		{"malformed JSON", "OPENAI_CODEX", `{"code":"invalid_api_key","error":"fixture-truncated"`, ""},
		{"plain body", "OPENAI_CODEX", "fixture-plain-body", ""},
		{"empty body", "OPENAI_CODEX", "", ""},
		{"oversized body", "OPENAI_CODEX", `{"code":"invalid_api_key"}` + strings.Repeat(" ", maxErrorBody) + "fixture-trailing-body", ""},
		{"cursor", "CURSOR", `{"code":"invalid_api_key","message":"fixture-message"}`, ""},
		{"devin", "DEVIN", `{"error":{"code":"invalid_api_key","message":"fixture-message"}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer fixture-credential" {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				w.Header().Set("Retry-After", "7")
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()

			for _, op := range []string{"claim", "watch"} {
				t.Run(op, func(t *testing.T) {
					var logs bytes.Buffer
					c := &Client{Vendor: tc.vendor, BaseURL: srv.URL, Auth: Bearer("fixture-credential"), Logger: slog.New(slog.NewJSONHandler(&logs, nil))}
					query := map[string][]string{"q": {"fixture-query"}}
					var err error
					switch op {
					case "claim":
						var out struct{ Value string }
						err = c.Do(t.Context(), op, http.MethodPost, "/", query, map[string]string{"data": "fixture-request"}, &out)
					case "watch":
						err = c.Stream(t.Context(), op, "/", query, nil, func(e Event) error {
							t.Fatalf("unexpected event: %+v", e)
							return nil
						})
					}

					se, ok := AsStatus(err)
					wantStatus := StatusError{Vendor: tc.vendor, Op: op, Status: http.StatusConflict, Code: tc.wantCode, RetryAfter: 7 * time.Second}
					if !ok || *se != wantStatus || Status(err) != http.StatusConflict {
						t.Fatalf("status error = %#v, want %+v", err, wantStatus)
					}
					wantError := fmt.Sprintf("%s %s: HTTP %d", tc.vendor, op, http.StatusConflict)
					if tc.wantCode != "" {
						wantError += " " + tc.wantCode
					}
					if err.Error() != wantError {
						t.Errorf("formatted error = %q, want %q", err, wantError)
					}

					var gotLog map[string]any
					if err := json.Unmarshal(logs.Bytes(), &gotLog); err != nil {
						t.Fatalf("decode warning: %v", err)
					}
					delete(gotLog, slog.TimeKey)
					wantLog := map[string]any{
						"level": "WARN", "msg": "vendor_api_error", "vendor": tc.vendor,
						"op": op, "status": float64(http.StatusConflict),
					}
					if tc.wantCode != "" {
						wantLog["code"] = tc.wantCode
					}
					if !reflect.DeepEqual(gotLog, wantLog) {
						t.Errorf("warning = %v, want %v", gotLog, wantLog)
					}
				})
			}
		})
	}
}

func TestReadEventsDecodesInvalidUTF8(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{name: "valid multibyte", body: "data: é€😀\n\n", want: "é€😀"},
		{name: "lone continuation", body: "data: a\x80b\n\n", want: "a�b"},
		{name: "invalid lead byte", body: "data: \xC0\xC1\xF5\xFF\n\n", want: "����"},
		{name: "truncated three-byte prefix", body: "data: \xE2\x82x\n\n", want: "�x"},
		{name: "truncated four-byte prefix", body: "data: \xF0\x9F\x98x\n\n", want: "�x"},
		{name: "truncated at end of line", body: "data: \xF0\x9F\n\n", want: "�"},
		{name: "surrogate", body: "data: \xED\xA0\x80\n\n", want: "���"},
		{name: "overlong three-byte", body: "data: \xE0\x80\x80\n\n", want: "���"},
		{name: "above max code point", body: "data: \xF4\x90\x80\x80\n\n", want: "����"},
		{name: "invalid in later data line", body: "data: ok\ndata: \xE2\x82\n\n", want: "ok\n�"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []Event
			if err := ReadEvents(strings.NewReader(tc.body), func(e Event) error { got = append(got, e); return nil }); err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || string(got[0].Data) != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}

	var got []Event
	body := "\xEF\xBB\xBFevent: a\xE2\x82\nid: i\xFF1\ndata: x\n\n"
	if err := ReadEvents(strings.NewReader(body), func(e Event) error { got = append(got, e); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "a�" || got[0].ID != "i�1" {
		t.Fatalf("event and id fields: %+v", got)
	}
}

func TestReadEventsPayloadLimitUsesDecodedSize(t *testing.T) {
	// Each invalid byte is one raw byte but three decoded bytes.
	const limit = 1 << 20
	body := "data: " + strings.Repeat("\xFF", limit/3+1) + "\n\n"
	called := false
	err := ReadEvents(strings.NewReader(body), func(Event) error { called = true; return nil })
	if err == nil || err.Error() != fmt.Sprintf("event stream payload exceeds %d bytes", limit) {
		t.Fatalf("ReadEvents returned %v, want a payload limit error", err)
	}
	if called {
		t.Fatal("event dispatched despite exceeding the decoded limit")
	}
}

func TestClientKeepRedirectMethod(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		keep   bool
		// want lists the requests that reach the redirect destination.
		want    []string
		wantErr int
	}{
		{"301 stops", http.StatusMovedPermanently, true, nil, http.StatusMovedPermanently},
		{"302 stops", http.StatusFound, true, nil, http.StatusFound},
		{"303 stops", http.StatusSeeOther, true, nil, http.StatusSeeOther},
		{"307 resends the POST", http.StatusTemporaryRedirect, true, []string{`POST {"id":"a"}`}, 0},
		{"308 resends the POST", http.StatusPermanentRedirect, true, []string{`POST {"id":"a"}`}, 0},
		{"302 is followed without the option", http.StatusFound, false, []string{"GET "}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var got []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/start" {
					http.Redirect(w, r, "/moved", tc.status)
					return
				}
				body, _ := io.ReadAll(r.Body)
				mu.Lock()
				defer mu.Unlock()
				got = append(got, r.Method+" "+string(body))
				w.WriteHeader(http.StatusNoContent)
			}))
			defer srv.Close()
			c := &Client{Vendor: "DEVIN", BaseURL: srv.URL, HTTP: srv.Client(), KeepRedirectMethod: tc.keep,
				Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
			err := c.Do(context.Background(), "release", http.MethodPost, "/start", nil, map[string]string{"id": "a"}, nil)
			if Status(err) != tc.wantErr || (tc.wantErr == 0) != (err == nil) {
				t.Fatalf("Do = %v, want status %d", err, tc.wantErr)
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(got, tc.want) {
				t.Fatalf("destination requests = %q, want %q", got, tc.want)
			}
			if srv.Client().CheckRedirect != nil {
				t.Fatal("the configured client was changed")
			}
		})
	}
}

func TestClientKeepRedirectMethodLimitsRedirects(t *testing.T) {
	stop := errors.New("configured policy")
	for _, tc := range []struct {
		name  string
		check func(*http.Request, []*http.Request) error
		calls int
	}{
		{"default limit", nil, maxRedirects},
		{"configured policy", func(*http.Request, []*http.Request) error { return stop }, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				http.Redirect(w, r, "/again", http.StatusTemporaryRedirect)
			}))
			defer srv.Close()
			hc := srv.Client()
			hc.CheckRedirect = tc.check
			c := &Client{Vendor: "DEVIN", BaseURL: srv.URL, HTTP: hc, KeepRedirectMethod: true}
			err := c.Do(context.Background(), "release", http.MethodPost, "/start", nil, map[string]string{}, nil)
			if err == nil || Status(err) != 0 {
				t.Fatalf("Do = %v, want a transport error", err)
			}
			if tc.check != nil && !errors.Is(err, stop) {
				t.Fatalf("Do = %v, want the configured policy error", err)
			}
			if got := int(calls.Load()); got != tc.calls {
				t.Fatalf("requests = %d, want %d", got, tc.calls)
			}
		})
	}
}
