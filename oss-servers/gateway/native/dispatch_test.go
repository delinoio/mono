// SPDX-License-Identifier: Apache-2.0

package native

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
)

func TestNativeForward(t *testing.T) {
	for _, tc := range []struct{ path, body, header, value string }{
		{"/v1/chat/completions", `{"model":"code"}`, "Authorization", "Bearer upstream"},
		{"/v1/messages", `{"model":"code"}`, "X-Api-Key", "upstream"},
		{"/v1beta/models/code:generateContent?key=client", `{"contents":[]}`, "X-Goog-Api-Key", "upstream"},
	} {
		r, q := parsed(t, tc.path, tc.body)
		r.Header.Set("Authorization", "Bearer client")
		r.Header.Set("Cookie", "leak=true")
		r.Header.Set("X-Delino-Gateway-Run", "private")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			if r.Header.Get(tc.header) != tc.value || r.URL.Query().Has("key") || r.Header.Get("Cookie") != "" || r.Header.Get("X-Delino-Gateway-Run") != "" || strings.Contains(r.URL.Path, "/v1/v1/") || !strings.Contains(r.URL.Path+string(b), "model-b") {
				t.Errorf("unexpected upstream request: %v %s", r.URL, b)
			}
			w.Header().Set("Set-Cookie", "leak=true")
			_, _ = io.WriteString(w, `{"ok":true}`)
		}))
		base := srv.URL
		if strings.HasPrefix(q.Path, "/v1/") {
			base += "/v1"
		}
		w := httptest.NewRecorder()
		res := Dispatch(t.Context(), w, r, q, Target{BaseURL: base, Model: "model-b", Key: "upstream"})
		srv.Close()
		if !res.Committed || w.Header().Get("Set-Cookie") != "" || w.Body.String() != `{"ok":true}` || res.Code != "" {
			t.Fatal(res)
		}
	}
}

func TestUpstreamErrors(t *testing.T) {
	r, q := parsed(t, "/v1/messages", `{"model":"code"}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "12")
		http.Error(w, "sensitive", 429)
	}))
	defer srv.Close()
	w := httptest.NewRecorder()
	res := Dispatch(t.Context(), w, r, q, Target{BaseURL: srv.URL})
	if res.Committed || !res.Retryable || res.Header.Get("Retry-After") != "12" || len(res.Body) != 0 {
		t.Fatal(res)
	}
	Error(w, r, res.Status, res.Code, "request", res.Retryable)
	if w.Code != 429 || strings.Contains(w.Body.String(), "sensitive") || !strings.Contains(w.Body.String(), "rate_limit_error") || w.Header().Get("X-Request-ID") != "request" {
		t.Fatal(w)
	}
	for _, step := range []Step{{Status: 500}, {Status: 401}, {Delay: time.Second}, {Ambiguous: true}} {
		w := httptest.NewRecorder()
		res := Dispatch(t.Context(), w, r, q, Target{Mock: &step, First: 50 * time.Millisecond})
		if res.Committed || res.Retryable != (step.Status == 500 || step.Delay > 0) || res.Uncertain != step.Ambiguous {
			t.Fatal(step, res)
		}
	}
}

func TestStreamTimeout(t *testing.T) {
	for _, initial := range []string{"", "data: {\"delta\":\"hi\"}\n\n"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, initial)
			for {
				fmt.Fprint(w, ": ping\r\n\r\n")
				w.(http.Flusher).Flush()
				select {
				case <-r.Context().Done():
					return
				case <-time.After(5 * time.Millisecond):
				}
			}
		}))
		r, q := parsed(t, "/v1/chat/completions", `{"model":"code","stream":true}`)
		w := httptest.NewRecorder()
		res := Dispatch(t.Context(), w, r, q, Target{BaseURL: srv.URL, First: 150 * time.Millisecond, Idle: 100 * time.Millisecond, Total: 2 * time.Second})
		srv.Close()
		if res.Code != "timeout" || !res.Committed || res.Retryable || !res.Uncertain || !strings.Contains(w.Body.String(), ": ping") || (res.First > 0) != (initial != "") {
			t.Fatal(res)
		}
	}
}

func TestStreamFiltering(t *testing.T) {
	r, q := parsed(t, "/v1/chat/completions", `{"model":"code","stream":true}`)
	step := Step{Chunks: []string{"data: {\"choices\":[]}\n\n", "data: {\"usage\":{}}\n\n", "data: [DONE]\n\n"}}
	frames := 0
	w := httptest.NewRecorder()
	res := Dispatch(t.Context(), w, r, q, Target{Mock: &step, Filter: func(b []byte) ([]byte, error) { frames++; return nil, nil }, Finish: func() ([]byte, error) { return []byte("approved"), nil }})
	if !res.Committed || res.Code != "" || frames != 3 || w.Body.String() != "approved" || string(res.Body) != `{"usage":{}}` {
		t.Fatal(res, frames)
	}
	w = httptest.NewRecorder()
	res = Dispatch(t.Context(), w, r, q, Target{Mock: &step, Filter: func(b []byte) ([]byte, error) { return nil, errors.New("denied") }})
	if res.Committed || res.Retryable || res.Status != 403 || w.Body.Len() != 0 {
		t.Fatal(res)
	}
}

// The Windows clock can report no elapsed time for a response that arrives at
// once. The fake clock of synctest does the same on every platform.
func TestStreamWithoutElapsedTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, q := parsed(t, "/v1/chat/completions", `{"model":"code","stream":true}`)
		w := httptest.NewRecorder()
		res := Dispatch(t.Context(), w, r, q, Target{Mock: &Step{}})
		if !res.Committed || res.Code != "" || res.Uncertain || res.First <= 0 {
			t.Fatal(res)
		}
	})
}

func TestWebSocketFrames(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("model") != "actual" || r.Header.Get("Authorization") != "Bearer upstream" {
			t.Error("wrong model or key")
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		typ, b, err := conn.Read(r.Context())
		if err != nil {
			t.Error(err)
			return
		}
		if err := conn.Write(r.Context(), typ, b); err != nil {
			t.Error(err)
		}
		_, _, _ = conn.Read(r.Context())
	}))
	defer upstream.Close()
	finished := make(chan Result, 1)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q, err := Parse(r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		finished <- Dispatch(r.Context(), w, r, q, Target{BaseURL: upstream.URL, Model: "actual", Key: "upstream", Total: 3 * time.Second})
	}))
	defer gateway.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, gateway.URL+"/v1/realtime?model=alias", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if err := c.Write(ctx, websocket.MessageBinary, []byte("frame")); err != nil {
		t.Fatal(err)
	}
	typ, b, err := c.Read(ctx)
	if err != nil || typ != websocket.MessageBinary || string(b) != "frame" {
		t.Fatal(typ, string(b), err)
	}
	_ = c.Close(websocket.StatusNormalClosure, "")
	select {
	case res := <-finished:
		if !res.Committed || res.Code != "" {
			t.Fatal(res)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestAnthropicUsage(t *testing.T) {
	r, q := parsed(t, "/v1/messages", `{"model":"code","stream":true}`)
	step := Step{Chunks: []string{
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":17,\"output_tokens\":1}}}\n\n",
		"event: ping\ndata: {\"type\": \"ping\"}\n\n",
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":20}}\n\n",
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
	}}
	result := Dispatch(t.Context(), httptest.NewRecorder(), r, q, Target{Mock: &step})
	if result.Uncertain || string(result.Body) != `{"usage":{"input_tokens":17,"output_tokens":20}}` {
		t.Fatal(string(result.Body))
	}
}

func TestSSEErrorAfterCommit(t *testing.T) {
	r, q := parsed(t, "/v1/chat/completions", `{"model":"code","stream":true}`)
	w := httptest.NewRecorder()
	step := Step{Chunks: []string{": started\n\n", "data: {\"error\":{\"message\":\"private\"}}\n\n"}}
	res := Dispatch(t.Context(), w, r, q, Target{Mock: &step})
	if !res.Committed || !res.Uncertain || res.Retryable || res.Code == "" || w.Body.String() != ": started\n\n" {
		t.Fatal(res)
	}
}

func TestStreamRequiresTerminalEvent(t *testing.T) {
	for _, tc := range []struct{ path, body, terminal string }{
		{"/v1/chat/completions", `{"model":"code","stream":true}`, "[DONE]"},
		{"/v1/messages", `{"model":"code","stream":true}`, `{"type":"message_stop"}`},
		{"/v1/responses", `{"model":"code","stream":true}`, `{"type":"response.completed"}`},
		{"/v1beta/models/code:streamGenerateContent?alt=sse", `{"contents":[]}`, `{"candidates":[{"finishReason":"STOP"}]}`},
	} {
		r, q := parsed(t, tc.path, tc.body)
		step := Step{Chunks: []string{"data: {\"delta\":\"hi\"}\n\n"}}
		dispatch := func() Result { return Dispatch(t.Context(), httptest.NewRecorder(), r, q, Target{Mock: &step}) }
		if res := dispatch(); !res.Uncertain || !res.Committed || res.Retryable || res.Status != 502 {
			t.Fatal(tc.path, res)
		}
		step.Chunks = append(step.Chunks, "data: "+tc.terminal+"\n\n")
		if res := dispatch(); res.Uncertain || !res.Committed || res.Status != 200 {
			t.Fatal(tc.path, res)
		}
	}
}

// A retrieval with stream=true replays Responses events, so it needs the same
// terminal signal as the creation that it resumes.
func TestRetrieveStreamRequiresTerminalEvent(t *testing.T) {
	r := httptest.NewRequest("GET", "/v1/responses/resp-1?stream=true", nil)
	q, err := Parse(r, nil)
	if err != nil {
		t.Fatal(err)
	}
	const delta = "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n"
	for _, tc := range []struct {
		terminal, code string
		status         int
		uncertain      bool
	}{
		{"", "uncertain", 502, true},
		{"response.completed", "", 200, false},
		{"response.incomplete", "", 200, false},
		{"response.failed", "upstream_failure", 502, true},
		{"error", "upstream_failure", 502, true},
	} {
		step := Step{Chunks: []string{delta}}
		if tc.terminal != "" {
			step.Chunks = append(step.Chunks, "data: {\"type\":\""+tc.terminal+"\"}\n\n")
		}
		w := httptest.NewRecorder()
		res := Dispatch(t.Context(), w, r, q, Target{Mock: &step})
		if res.Status != tc.status || res.Code != tc.code || res.Uncertain != tc.uncertain || !res.Committed || res.Retryable || !strings.HasPrefix(w.Body.String(), delta) {
			t.Fatal(tc.terminal, res, w.Body.String())
		}
	}
}

func TestMediaStreamRequiresTerminalEvent(t *testing.T) {
	const transcription = "--x\r\nContent-Disposition: form-data; name=\"model\"\r\n\r\ncode\r\n--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.wav\"\r\n\r\naudio\r\n--x\r\nContent-Disposition: form-data; name=\"stream\"\r\n\r\ntrue\r\n--x--\r\n"
	for _, tc := range []struct {
		path, contentType, body, partial string
		terminals                        []string
	}{
		{"/v1/images/generations", "application/json", `{"model":"code","prompt":"cat","stream":true}`, `{"type":"image_generation.partial_image"}`, []string{`{"type":"image_generation.completed"}`, "[DONE]"}},
		{"/v1/images/edits", "application/json", `{"model":"code","prompt":"cat","stream":true}`, `{"type":"image_edit.partial_image"}`, []string{`{"type":"image_edit.completed"}`}},
		{"/v1/audio/speech", "application/json", `{"model":"code","input":"hi","voice":"v","stream_format":"sse"}`, `{"type":"speech.audio.delta"}`, []string{`{"type":"speech.audio.done"}`}},
		{"/v1/audio/transcriptions", "multipart/form-data; boundary=x", transcription, `{"type":"transcript.text.delta"}`, []string{`{"type":"transcript.text.done"}`, `{"type":"transcription.done"}`, "[DONE]"}},
	} {
		r := httptest.NewRequest("POST", tc.path, strings.NewReader(tc.body))
		r.Header.Set("Content-Type", tc.contentType)
		q, err := Parse(r, []byte(tc.body))
		if err != nil {
			t.Fatal(tc.path, err)
		}
		for _, terminal := range tc.terminals {
			// The request flag does not decide the framing, so speech with
			// stream_format reaches the same check.
			step := Step{Chunks: []string{"data: " + tc.partial + "\n\n"}}
			dispatch := func() Result { return Dispatch(t.Context(), httptest.NewRecorder(), r, q, Target{Mock: &step}) }
			if res := dispatch(); !res.Uncertain || !res.Committed || res.Retryable || res.Status != 502 || res.Code != "uncertain" {
				t.Fatal(tc.path, res)
			}
			step.Chunks = append(step.Chunks, "data: "+terminal+"\n\n")
			if res := dispatch(); res.Uncertain || !res.Committed || res.Status != 200 {
				t.Fatal(tc.path, terminal, res)
			}
		}
	}
}

func TestRealtimeUpstreamNormalClose(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		_ = c.Close(websocket.StatusNormalClosure, "private")
	}))
	defer upstream.Close()
	finished := make(chan Result, 1)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q, err := Parse(r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		finished <- Dispatch(r.Context(), w, r, q, Target{BaseURL: upstream.URL, Model: "actual", Total: 3 * time.Second})
	}))
	defer proxy.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, proxy.URL+"/v1/realtime?model=alias", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	_, _, err = c.Read(ctx)
	if websocket.CloseStatus(err) != websocket.StatusNormalClosure || strings.Contains(err.Error(), "private") {
		t.Fatal(err)
	}
	select {
	case res := <-finished:
		if res.Code != "" || !res.Committed {
			t.Fatal(res)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestRealtimeRejectedClientUpgrade(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.CloseNow()
		if _, _, err := c.Read(r.Context()); err == nil {
			t.Error("client frame reached upstream after the upgrade failed")
		}
	}))
	defer upstream.Close()

	for _, tc := range []struct {
		name, connection, origin string
		status                   int
	}{
		{name: "missing connection", status: http.StatusUpgradeRequired},
		{name: "foreign origin", connection: "Upgrade", origin: "https://untrusted.example", status: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/v1/realtime?model=alias", nil)
			req.Header.Set("Upgrade", "websocket")
			req.Header.Set("Sec-WebSocket-Version", "13")
			req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
			req.Header.Set("Connection", tc.connection)
			req.Header.Set("Origin", tc.origin)
			q, err := Parse(req, nil)
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			res := Dispatch(t.Context(), w, req, q, Target{BaseURL: upstream.URL, Model: "actual", Total: 3 * time.Second})
			if w.Code != tc.status || res.Code != "invalid_upgrade" || !res.ClientRejected || !res.Committed || res.Uncertain || res.Retryable {
				t.Fatal(w.Code, res)
			}
		})
	}
}

// A deadline of an established session does not establish that the provider
// stopped generating or charging, so the outcome must stay unresolved.
func TestRealtimeTimeoutAfterFramesIsUncertain(t *testing.T) {
	for _, tc := range []struct {
		name               string
		first, idle, total time.Duration
		echo               bool
	}{
		{"first", 200 * time.Millisecond, 0, 3 * time.Second, false},
		{"idle", 0, 200 * time.Millisecond, 3 * time.Second, true},
		{"total", 0, 0, 500 * time.Millisecond, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				c, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer c.CloseNow()
				typ, b, err := c.Read(r.Context())
				if err != nil {
					t.Error(err)
					return
				}
				if tc.echo {
					if err := c.Write(r.Context(), typ, b); err != nil {
						t.Error(err)
						return
					}
				}
				// Stay silent so that the gateway deadline ends the session.
				_, _, _ = c.Read(r.Context())
			}))
			defer upstream.Close()
			finished := make(chan Result, 1)
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q, err := Parse(r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				finished <- Dispatch(r.Context(), w, r, q, Target{BaseURL: upstream.URL, Model: "actual", Total: tc.total, First: tc.first, Idle: tc.idle})
			}))
			defer proxy.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			c, _, err := websocket.Dial(ctx, proxy.URL+"/v1/realtime?model=alias", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer c.CloseNow()
			if err := c.Write(ctx, websocket.MessageBinary, []byte("frame")); err != nil {
				t.Fatal(err)
			}
			if tc.echo {
				if _, _, err := c.Read(ctx); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case res := <-finished:
				if res.Status != http.StatusGatewayTimeout || res.Code != "timeout" || !res.Committed || !res.Uncertain || res.Retryable {
					t.Fatal(res)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}

// The idle timeout measures the whole session. Either direction can stay
// silent while the other one sends frames.
func TestRealtimeIdleTimeoutWithOneActiveDirection(t *testing.T) {
	const idle = 400 * time.Millisecond
	const frames = 12
	for _, active := range []string{"provider", "client"} {
		t.Run(active, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				c, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer c.CloseNow()
				typ, b, err := c.Read(r.Context())
				if err != nil {
					t.Error(err)
					return
				}
				if active == "provider" {
					for range frames {
						time.Sleep(idle / 4)
						if err := c.Write(r.Context(), typ, b); err != nil {
							return
						}
					}
				} else {
					for range frames {
						if _, _, err := c.Read(r.Context()); err != nil {
							return
						}
					}
				}
				_ = c.Close(websocket.StatusNormalClosure, "")
			}))
			defer upstream.Close()
			finished := make(chan Result, 1)
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q, err := Parse(r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				finished <- Dispatch(r.Context(), w, r, q, Target{BaseURL: upstream.URL, Model: "actual", Total: 20 * time.Second, Idle: idle})
			}))
			defer proxy.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
			defer cancel()
			c, _, err := websocket.Dial(ctx, proxy.URL+"/v1/realtime?model=alias", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer c.CloseNow()
			if err := c.Write(ctx, websocket.MessageBinary, []byte("frame")); err != nil {
				t.Fatal(err)
			}
			received := 0
			if active == "client" {
				for range frames {
					time.Sleep(idle / 4)
					if err := c.Write(ctx, websocket.MessageBinary, []byte("frame")); err != nil {
						t.Fatal(err)
					}
				}
			}
			for {
				if _, _, err = c.Read(ctx); err != nil {
					break
				}
				received++
			}
			if websocket.CloseStatus(err) != websocket.StatusNormalClosure {
				t.Fatal(received, err)
			}
			if active == "provider" && received != frames {
				t.Fatal(received)
			}
			select {
			case res := <-finished:
				if res.Status != http.StatusSwitchingProtocols || res.Code != "" || res.Uncertain {
					t.Fatal(res)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}

func TestUnaryFilterFinalization(t *testing.T) {
	r, q := parsed(t, "/v1/chat/completions", `{"model":"code"}`)
	target := Target{Mock: &Step{Body: "private"}, Filter: func([]byte) ([]byte, error) { return nil, nil }}
	for _, mode := range []string{"missing", "deny", "allow"} {
		switch mode {
		case "deny":
			target.Finish = func() ([]byte, error) { return nil, ErrInvalid }
		case "allow":
			target.Finish = func() ([]byte, error) { return []byte("approved"), nil }
		}
		w := httptest.NewRecorder()
		res := Dispatch(t.Context(), w, r, q, target)
		if mode == "allow" {
			if w.Body.String() != "approved" || string(res.Body) != "approved" || !res.Committed {
				t.Fatal(res)
			}
		} else if res.Status != 403 || res.Committed || w.Body.Len() != 0 {
			t.Fatal(mode, res)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type failedFlushRecorder struct {
	*httptest.ResponseRecorder
}

func (failedFlushRecorder) FlushError() error { return io.ErrClosedPipe }

func TestSSEFlushFailure(t *testing.T) {
	r, q := parsed(t, "/v1/chat/completions", `{"model":"code","stream":true}`)
	const contentFrame = "data: {\"choices\":[{\"delta\":{\"content\":\"part\"}}]}\n\n"
	const usageFrame = "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":8}}\n\n"
	for _, tc := range []struct {
		name, first, tail string
		complete          bool
	}{
		{"confirmed terminal event", usageFrame, "data: [DONE]\n\n", true},
		{"first flush fails before usage", contentFrame, usageFrame + "data: [DONE]\n\n", true},
		{"no terminal event", contentFrame, usageFrame, false},
		{"upstream error", contentFrame, usageFrame + "data: {\"error\":{\"message\":\"upstream unavailable\"}}\n\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(tc.first + tc.tail)),
				}, nil
			})}
			w := failedFlushRecorder{httptest.NewRecorder()}
			res := Dispatch(t.Context(), w, r, q, Target{BaseURL: "https://provider.invalid", Client: client})
			if !res.Committed || res.Code == "" || res.UpstreamCompleted() != tc.complete || w.Body.String() != tc.first {
				t.Fatalf("result = %+v, response = %q, want failed delivery and upstream completion %v", res, w.Body.String(), tc.complete)
			}
			if tc.complete {
				usage, ok := metering.Parse(res.Body)
				if !ok || usage.Input != 3 || usage.Output != 8 {
					t.Fatalf("usage = %+v, want 3 input and 8 output tokens", usage)
				}
			}
		})
	}
}

type cancelOnReadEnd struct {
	io.Reader
	cancel context.CancelFunc
}

func (r cancelOnReadEnd) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err == io.EOF {
		r.cancel()
	}
	return n, err
}

func TestGeminiUsageWhenClientCancelsAtUpstreamEOF(t *testing.T) {
	r, q := parsed(t, "/v1beta/models/code:streamGenerateContent", `{"contents":[]}`)
	const body = `[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}]`
	for _, tc := range []struct {
		name, body string
		complete   bool
	}{
		{"complete array", body, true},
		{"truncated array", strings.TrimSuffix(body, "]"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(cancelOnReadEnd{strings.NewReader(tc.body), cancel}),
				}, nil
			})}
			res := Dispatch(ctx, httptest.NewRecorder(), r, q, Target{BaseURL: "https://provider.invalid", Client: client})
			if res.Committed || res.Code != "cancelled" || res.Retryable || (res.VerifiedGeminiUsage != nil) != tc.complete {
				t.Fatalf("result = %+v, want cancelled delivery and complete usage %v", res, tc.complete)
			}
			if tc.complete && (res.VerifiedGeminiUsage.Input != 3 || res.VerifiedGeminiUsage.Output != 8) {
				t.Fatalf("usage = %+v, want 3 input and 8 output tokens", res.VerifiedGeminiUsage)
			}
		})
	}
}

func TestConnectionFailureBeforeDispatch(t *testing.T) {
	r, q := parsed(t, "/v1/chat/completions", `{"model":"code"}`)
	live := httptest.NewRequest("GET", "/v1/realtime?model=code", nil)
	live.Header.Set("Upgrade", "websocket")
	session, err := Parse(live, nil)
	if err != nil {
		t.Fatal(err)
	}
	// An HTTP request and a Realtime handshake classify a connection that was
	// never made in the same way, so that both can fall back.
	dispatch := func(target Target) []Result {
		return []Result{
			Dispatch(t.Context(), httptest.NewRecorder(), r, q, target),
			Dispatch(t.Context(), httptest.NewRecorder(), live, session, target),
		}
	}
	for _, cause := range []error{&net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}, &net.DNSError{IsNotFound: true, Name: "provider.invalid"}} {
		client := &http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) { return nil, cause }}}
		for _, res := range dispatch(Target{BaseURL: "https://provider.invalid", Client: client}) {
			if !res.Retryable || res.Uncertain || res.Committed || res.Status != 502 || res.Code != "upstream_failure" {
				t.Fatal(cause, res)
			}
		}
	}
	untrusted := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the server received a request with an untrusted certificate")
	}))
	defer untrusted.Close()
	// The TCP connection succeeds, but the server never starts TLS.
	stalled := httptest.NewUnstartedServer(http.NotFoundHandler())
	defer stalled.Close()
	stalledClient := &http.Client{Transport: &http.Transport{TLSHandshakeTimeout: 50 * time.Millisecond}}
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	proxy, err := url.Parse(closed.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxied := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	for name, target := range map[string]Target{
		"TLS verification": {BaseURL: untrusted.URL},
		"TLS timeout":      {BaseURL: "https://" + stalled.Listener.Addr().String(), Client: stalledClient},
		"refused TCP":      {BaseURL: closed.URL},
		"refused proxy":    {BaseURL: untrusted.URL, Client: proxied},
	} {
		t.Run(name, func(t *testing.T) {
			for _, res := range dispatch(target) {
				if !res.Retryable || res.Uncertain || res.Committed || res.Status != 502 || res.Code != "upstream_failure" {
					t.Fatal(res)
				}
			}
		})
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		conn.Close()
	}))
	defer srv.Close()
	// A transport without trace support cannot establish that nothing was sent.
	untraced := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, io.ErrUnexpectedEOF
	})}
	// Also keep the attempt unresolved if the transport acquired a connection
	// before failing to write headers and encountering a later dial error.
	redial := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		httptrace.ContextClientTrace(r.Context()).GotConn(httptrace.GotConnInfo{Reused: true})
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	})}
	for name, target := range map[string]Target{
		"HTTP/1.1 after request": {BaseURL: srv.URL},
		"untraced transport":     {BaseURL: srv.URL, Client: untraced},
		"redial":                 {BaseURL: srv.URL, Client: redial},
	} {
		t.Run(name, func(t *testing.T) {
			for _, res := range dispatch(target) {
				if res.Retryable || !res.Uncertain || res.Committed || res.Status != 502 || res.Code != "uncertain" {
					t.Fatal(res)
				}
			}
		})
	}
	t.Run("HTTP/2 after request", func(t *testing.T) {
		h2 := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ProtoMajor != 2 {
				t.Errorf("expected HTTP/2, got %s", r.Proto)
			}
			if _, err := io.Copy(io.Discard, r.Body); err != nil {
				t.Error(err)
			}
			panic(http.ErrAbortHandler)
		}))
		h2.EnableHTTP2 = true
		h2.StartTLS()
		defer h2.Close()
		res := Dispatch(t.Context(), httptest.NewRecorder(), r, q, Target{BaseURL: h2.URL, Client: h2.Client()})
		if res.Retryable || !res.Uncertain || res.Committed || res.Status != 502 || res.Code != "uncertain" {
			t.Fatal(res)
		}
	})
	t.Run("WebSocket refusal", func(t *testing.T) {
		refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer refused.Close()
		res := Dispatch(t.Context(), httptest.NewRecorder(), live, session, Target{BaseURL: refused.URL})
		if res.Status != http.StatusServiceUnavailable || !res.Retryable || res.Uncertain {
			t.Fatal(res)
		}
	})
}

// message_delta can report 1-hour writes as 5-minute writes. The lifetimes of
// message_start set the price, and the later totals the quantity.
func TestAnthropicCacheLifetimes(t *testing.T) {
	const start = `"cache_creation_input_tokens":3000,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":3000}`
	const empty = `"cache_creation_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0}`
	for name, tc := range map[string]struct {
		start, delta string
		short, long  int64
	}{
		"repeated as 5-minute":     {start, `"cache_creation_input_tokens":3000,"cache_creation":{"ephemeral_5m_input_tokens":3000}`, 0, 3000},
		"without lifetimes":        {start, `"cache_creation_input_tokens":3500`, 500, 3000},
		"null lifetimes":           {start, `"cache_creation":null`, 0, 3000},
		"reported only at the end": {empty, `"cache_creation_input_tokens":3000,"cache_creation":{"ephemeral_1h_input_tokens":3000}`, 0, 3000},
	} {
		r, q := parsed(t, "/v1/messages", `{"model":"code","stream":true}`)
		step := Step{Chunks: []string{
			"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":1000,\"output_tokens\":1," + tc.start + "}}}\n\n",
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":20," + tc.delta + "}}\n\n",
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
		}}
		result := Dispatch(t.Context(), httptest.NewRecorder(), r, q, Target{Mock: &step})
		u, ok := metering.Parse(result.Body)
		if !ok || u.CacheWrite5m != tc.short || u.CacheWrite1h != tc.long {
			t.Errorf("%s: %+v %t %s", name, u, ok, result.Body)
		}
	}
}
