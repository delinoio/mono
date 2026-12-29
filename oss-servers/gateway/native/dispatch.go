// SPDX-License-Identifier: Apache-2.0

package native

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/metering"
)

// A Step is one ordered Mock attempt. Chunks contain raw SSE events.
type Step struct {
	Status      int
	Delay       time.Duration
	Body        string
	Chunks      []string
	Ambiguous   bool
	ContentType string
}

// Framing is how a successful upstream response delivers its payload to the
// response filter.
type Framing uint8

const (
	// FramingBody passes one complete response body to Filter once.
	FramingBody Framing = iota + 1
	// FramingEvents passes each server-sent event to Filter separately.
	FramingEvents
)

func (f Framing) String() string {
	switch f {
	case FramingBody:
		return "body"
	case FramingEvents:
		return "events"
	}
	return "unknown"
}

type Target struct {
	BaseURL, Model, Key string
	Total, First, Idle  time.Duration
	Mock                *Step
	Client              *http.Client
	// Auth, SessionHeader and ForwardUserAgent are documented requirements of
	// one provider. Session is an opaque conversation ID, never client data.
	Auth             AuthScheme
	SessionHeader    SessionHeader
	Session          string
	ForwardUserAgent bool
	// Framed reports the actual framing of a successful response before the
	// first call to Filter. The request stream flag does not decide it.
	Framed func(Framing)
	// A nil payload and nil error holds a frame for a later call to Finish.
	Filter, Input func([]byte) ([]byte, error)
	Finish        func() ([]byte, error)
}

type Result struct {
	Status                          int
	Code                            string
	Retryable, Committed, Uncertain bool
	// ClientRejected means the client upgrade failed before any frames
	// were relayed. Committed still indicates that a response was written.
	ClientRejected bool
	// OtherCredential permits a fallback, but never to the credential of this
	// attempt. The provider refused the credential or its access.
	OtherCredential bool
	// Cause is the verified evidence in the error body of the provider.
	Cause  Cause
	First  time.Duration
	Body   []byte
	Header http.Header
	// VerifiedGeminiUsage is validated accounting for a complete, policy-
	// approved Gemini JSON stream or an SSE stream whose delivery failed.
	VerifiedGeminiUsage *metering.Usage
	// FlushFailedAfterCompletion records a delivery failure after the
	// upstream response finished and passed response filtering.
	FlushFailedAfterCompletion bool
}

// UpstreamCompleted reports success for accounting and provider health. An
// attempt can still carry a client delivery error.
func (r Result) UpstreamCompleted() bool {
	return r.VerifiedGeminiUsage != nil || r.FlushFailedAfterCompletion || r.Code == "" && !r.Uncertain && r.Status < 300
}

func Error(w http.ResponseWriter, r *http.Request, status int, code, requestID string, retryable bool) {
	if status < 400 || status > 599 {
		status = 502
	}
	h := w.Header()
	h.Set("X-Request-ID", requestID)
	h.Set("X-Delino-Gateway-Code", code)
	h.Set("X-Delino-Gateway-Retryable", strconv.FormatBool(retryable))
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	message := http.StatusText(status)
	var body any
	switch {
	case strings.HasPrefix(r.URL.Path, "/v1/messages"):
		kind := map[int]string{400: "invalid_request_error", 401: "authentication_error", 403: "permission_error", 404: "not_found_error", 413: "request_too_large", 429: "rate_limit_error", 529: "overloaded_error"}[status]
		if kind == "" {
			kind = "api_error"
		}
		body = map[string]any{"type": "error", "error": map[string]any{"type": kind, "message": message}, "request_id": requestID}
	case gemini.MatchString(r.URL.Path):
		kind := map[int]string{400: "INVALID_ARGUMENT", 401: "UNAUTHENTICATED", 403: "PERMISSION_DENIED", 404: "NOT_FOUND", 429: "RESOURCE_EXHAUSTED", 503: "UNAVAILABLE", 504: "DEADLINE_EXCEEDED"}[status]
		if kind == "" {
			kind = "INTERNAL"
		}
		body = map[string]any{"error": map[string]any{"code": status, "message": message, "status": kind}}
	case r.URL.Path == "/v1/rerank":
		body = map[string]string{"message": message}
	case strings.HasPrefix(r.URL.Path, "/api/v1/videos"):
		body = map[string]any{"error": map[string]any{"code": status, "message": message}}
	default:
		body = map[string]any{"error": map[string]any{"code": code, "message": message, "type": code, "param": nil}}
	}
	_ = json.NewEncoder(w).Encode(body)
}

// Construct a fresh header set. Never forward cookies, client credentials,
// management headers, forwarding headers or logical idempotency keys.
func upstream(ctx context.Context, q Request, r *http.Request, t Target) (*http.Request, error) {
	base, err := url.Parse(t.BaseURL)
	if err != nil || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || (base.Scheme != "https" && base.Scheme != "http") {
		return nil, ErrInvalid
	}
	base.Path = strings.TrimRight(base.Path, "/")
	for _, prefix := range []string{"/api/v1", "/v1beta", "/v1"} {
		if strings.HasSuffix(base.Path, prefix) && strings.HasPrefix(q.Path, prefix+"/") {
			base.Path = strings.TrimSuffix(base.Path, prefix)
			break
		}
	}
	base.Path += q.Path
	base.RawPath = ""
	base.RawQuery = q.Query
	req, err := http.NewRequestWithContext(ctx, q.Method, base.String(), bytes.NewReader(q.Body))
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"Accept", "Range", "Anthropic-Version", "Anthropic-Beta", "OpenAI-Beta"} {
		if value := r.Header.Get(name); value != "" {
			req.Header.Set(name, value)
		}
	}
	if q.ContentType != "" {
		req.Header.Set("Content-Type", q.ContentType)
	}
	if t.Key != "" {
		switch {
		case t.Auth == BearerAuth:
			req.Header.Set("Authorization", "Bearer "+t.Key)
		case strings.HasPrefix(q.Path, "/v1/messages"):
			req.Header.Set("X-Api-Key", t.Key)
		case gemini.MatchString(q.Path):
			req.Header.Set("X-Goog-Api-Key", t.Key)
		default:
			req.Header.Set("Authorization", "Bearer "+t.Key)
		}
	}
	t.identify(req, r)
	return req, nil
}

func (t Target) client() *http.Client {
	var c http.Client
	if t.Client != nil {
		c = *t.Client
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c.Jar = nil
	return &c
}

func (step Step) response(ctx context.Context, q Request) (*http.Response, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(step.Delay):
	}
	if step.Ambiguous {
		return nil, io.ErrUnexpectedEOF
	}
	if step.Status == 0 {
		step.Status = 200
	}
	if step.ContentType == "" {
		step.ContentType = "application/json"
	}
	if len(step.Chunks) > 0 {
		step.ContentType = "text/event-stream"
		step.Body = strings.Join(step.Chunks, "")
	} else if step.Body == "" && q.Stream {
		step.ContentType = "text/event-stream"
		step.Body = "data: {\"choices\":[{\"delta\":{\"content\":\"Mock\"}}]}\n\ndata: [DONE]\n\n"
	} else if step.Body == "" {
		b, _ := json.Marshal(map[string]any{"id": "chatcmpl-mock", "object": "chat.completion", "model": q.Model, "choices": []any{map[string]any{"index": 0, "message": map[string]string{"role": "assistant", "content": "Mock"}, "finish_reason": "stop"}}})
		step.Body = string(b)
	}
	return &http.Response{StatusCode: step.Status, Header: http.Header{"Content-Type": {step.ContentType}}, Body: io.NopCloser(strings.NewReader(step.Body))}, nil
}

func failure(status int, code string, retryable bool) Result {
	return Result{Status: status, Code: code, Retryable: retryable}
}

// Dispatch makes exactly one attempt. An HTTP error is returned uncommitted so
// that callers can select an eligible fallback or write a sanitized envelope.
func Dispatch(parent context.Context, w http.ResponseWriter, r *http.Request, q Request, t Target) Result {
	start := time.Now()
	// Workaround: the Windows clock can report no elapsed time for a response
	// that arrives at once, and Result.First == 0 means "no output yet". Report
	// at least one nanosecond. Remove it if Result gains an explicit flag.
	elapsed := func() time.Duration { return max(time.Since(start), time.Nanosecond) }
	q, err := q.Resolve(t.Model)
	if err != nil {
		return failure(400, "invalid_request", false)
	}
	if t.Total <= 0 {
		t.Total = 2 * time.Minute
	}
	ctx, stop := context.WithTimeout(parent, t.Total)
	defer stop()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	if q.Path == "/v1/realtime" {
		return realtime(ctx, w, r, q, t)
	}
	var deadline *time.Timer
	reset := func(d time.Duration) {
		if deadline != nil {
			deadline.Stop()
		}
		if d > 0 {
			deadline = time.AfterFunc(d, func() { cancel(context.DeadlineExceeded) })
		}
	}
	reset(t.First)
	defer func() {
		if deadline != nil {
			deadline.Stop()
		}
	}()
	var resp *http.Response
	var trace connectionTrace
	var client *http.Client
	if t.Mock != nil {
		resp, err = t.Mock.response(ctx, q)
	} else {
		req, e := upstream(ctx, q, r, t)
		if e != nil {
			return failure(400, "invalid_target", false)
		}
		client = t.client()
		resp, err = client.Do(req.WithContext(trace.withContext(req.Context())))
	}
	var res Result
	interrupted := func() Result {
		res.Uncertain = true
		res.Status, res.Code = 502, "uncertain"
		if parent.Err() != nil {
			res.Status, res.Code = 499, "cancelled"
		} else if errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
			res.Status, res.Code = 504, "timeout"
			// A first-output deadline may fail over only before commitment. Once
			// provider data has arrived the outcome cannot be safely replayed.
			if !res.Committed && res.First == 0 && !trace.wroteHeaders.Load() {
				res.Retryable = true
				res.Uncertain = false
			}
		}
		return res
	}
	if err != nil {
		if ctx.Err() == nil && client != nil && trace.neverConnected(client, err) {
			return failure(http.StatusBadGateway, "upstream_failure", true)
		}
		return interrupted()
	}
	defer resp.Body.Close()
	res.Status = resp.StatusCode
	if res.Status < 200 || res.Status >= 300 {
		return refuse(resp)
	}
	res.Header = relayedHeaders(resp.Header)
	controller := http.NewResponseController(w)
	send := func(data []byte) (written bool, err error) {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if !res.Committed {
			for _, name := range []string{"Content-Type", "Content-Range"} {
				if s := res.Header.Get(name); s != "" {
					w.Header().Set(name, s)
				}
			}
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(res.Status)
			res.Committed = true
		}
		if _, err := w.Write(data); err != nil {
			return false, err
		}
		err = controller.Flush()
		if errors.Is(err, http.ErrNotSupported) {
			err = nil
		}
		return true, err
	}
	blocked := func() Result { res.Status, res.Code = 403, "policy_denied"; return res }
	framing := FramingEvents
	if !strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		framing = FramingBody
	}
	if t.Framed != nil {
		t.Framed(framing)
	}
	flushFailure := func() Result {
		res.FlushFailedAfterCompletion = true
		return interrupted()
	}
	const maxResponse = 64 << 20
	geminiStream := strings.HasSuffix(q.Operation, ":streamGenerateContent")
	if framing == FramingBody {
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
		if err != nil || len(body) > maxResponse {
			return interrupted()
		}
		reset(0)
		var geminiUsage *metering.Usage
		if t.Mock == nil && geminiStream {
			geminiUsage = geminiJSONStreamUsage(body, q.geminiCandidates)
		}
		// A clean upstream EOF can race downstream cancellation. Verified
		// Gemini usage can still settle after the response passes policy checks.
		if ctx.Err() != nil && geminiUsage == nil {
			return interrupted()
		}
		res.First = elapsed()
		if t.Filter != nil {
			body, err = t.Filter(body)
			if err != nil {
				return blocked()
			}
		}
		if t.Finish != nil {
			tail, err := t.Finish()
			if err != nil {
				return blocked()
			}
			body = append(body, tail...)
		} else if t.Filter != nil && body == nil {
			return blocked()
		}
		res.Body = body
		res.VerifiedGeminiUsage = geminiUsage
		if written, err := send(body); err != nil {
			if written && (!geminiStream || geminiUsage != nil) {
				return flushFailure()
			}
			return interrupted()
		}
		return res
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Split(splitEvent)
	scanner.Buffer(nil, 8<<20)
	// A flush can fail after an early usage report. Observe Gemini frames
	// from the start so recovery can apply the same evidence as JSON arrays.
	verifyRecovery := geminiStream && t.Mock == nil
	var evidence *geminiStreamEvidence
	if verifyRecovery && q.geminiCandidates >= 0 {
		evidence = &geminiStreamEvidence{requestedCandidates: q.geminiCandidates}
	}
	remainingEvidence := maxResponse
	finishSSEFlushFailure := func() Result {
		if verifyRecovery {
			res.VerifiedGeminiUsage = evidence.finalUsage()
			if res.VerifiedGeminiUsage == nil {
				return interrupted()
			}
		}
		return flushFailure()
	}
	var complete, flushFailed bool
	for scanner.Scan() {
		frame := scanner.Bytes()
		if ctx.Err() != nil {
			return interrupted()
		}
		payload := eventData(frame)
		complete = complete || streamComplete(q.Operation, payload)
		if streamFailure(payload) {
			// Native stream errors can contain echoed prompts, keys or links.
			// Return a safe envelope before commitment, or terminate afterwards.
			res.Status, res.Code, res.Uncertain = 502, "upstream_failure", true
			return res
		}
		if evidence != nil && len(payload) > 0 && !bytes.Equal(payload, []byte("[DONE]")) {
			// Bound verification work and retained evidence by the same
			// payload budget as the buffered JSON response.
			remainingEvidence -= len(payload)
			var event *geminiStreamFrame
			if remainingEvidence < 0 || json.Unmarshal(payload, &event) != nil || !evidence.observe(event) {
				evidence = nil
			}
		}
		if len(payload) > 0 && !bytes.Equal(payload, []byte("[DONE]")) && !keepalive(payload) {
			if res.First == 0 {
				res.First = elapsed()
			}
			reset(t.Idle)
		}
		if bytes.Contains(payload, []byte(`"usage"`)) || bytes.Contains(payload, []byte(`"usageMetadata"`)) {
			if q.Path == "/v1/messages" {
				res.Body = mergeUsage(res.Body, payload)
			} else {
				res.Body = bytes.Clone(payload)
			}
		}
		if t.Filter != nil {
			frame, err = t.Filter(bytes.Clone(frame))
			if err != nil {
				return blocked()
			}
		}
		if len(frame) > 0 && !flushFailed {
			if written, err := send(frame); err != nil {
				if !written {
					return interrupted()
				}
				// Final usage may arrive after delivery fails. Stop
				// writing and continue reading under the existing
				// context until completion and clean upstream EOF.
				flushFailed = true
			}
		}
	}
	if scanner.Err() != nil || !complete && !(flushFailed && verifyRecovery) || ctx.Err() != nil && !flushFailed {
		return interrupted()
	}
	reset(0)
	if t.Finish != nil {
		tail, err := t.Finish()
		if err != nil {
			return blocked()
		}
		if len(tail) > 0 && !flushFailed {
			if written, err := send(tail); err != nil {
				if !written {
					return interrupted()
				}
				return finishSSEFlushFailure()
			}
		}
	}
	if !res.Committed || res.First == 0 {
		return interrupted()
	}
	if flushFailed {
		return finishSSEFlushFailure()
	}
	return res
}

type connectionTrace struct {
	gotConn      atomic.Bool
	wroteHeaders atomic.Bool
}

func (t *connectionTrace) withContext(ctx context.Context) context.Context {
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn:      func(httptrace.GotConnInfo) { t.gotConn.Store(true) },
		WroteHeaders: func() { t.wroteHeaders.Store(true) },
	})
}

func (t *connectionTrace) neverConnected(client *http.Client, err error) bool {
	// Keep evidence from every connection attempt. A reused connection may
	// fail mid-write before a retry encounters a dial error.
	if t.gotConn.Load() || t.wroteHeaders.Load() {
		return false
	}
	transport := client.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	// The standard transport reports GotConn after dialing, proxy setup and
	// TLS verification. A custom RoundTripper may omit trace events.
	if _, ok := transport.(*http.Transport); ok {
		return true
	}
	var op *net.OpError
	var dns *net.DNSError
	return errors.As(err, &op) && op.Op == "dial" || errors.As(err, &dns)
}

// Preserve event bytes, including comments and CRLF delimiters. A partial
// event at EOF must not bypass the response filter.
func splitEvent(data []byte, atEOF bool) (int, []byte, error) {
	for i, b := range data {
		if b == '\n' && (i == 0 || data[i-1] == '\n' || i >= 2 && data[i-1] == '\r' && data[i-2] == '\n') {
			return i + 1, data[:i+1], nil
		}
	}
	if atEOF && len(data) > 0 {
		return 0, nil, io.ErrUnexpectedEOF
	}
	return 0, nil, nil
}

func eventData(frame []byte) []byte {
	var lines [][]byte
	for line := range bytes.SplitSeq(frame, []byte("\n")) {
		if after, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			lines = append(lines, bytes.TrimSpace(after))
		}
	}
	return bytes.Join(lines, []byte("\n"))
}

// Anthropic reports input counts at message_start and cumulative output
// counts in message_delta. Merge only counters, never message content.
func mergeUsage(previous, payload []byte) []byte {
	var snapshot struct {
		Usage map[string]json.RawMessage `json:"usage"`
	}
	if len(previous) > 0 {
		_ = json.Unmarshal(previous, &snapshot)
	}
	var event struct {
		Usage   map[string]json.RawMessage `json:"usage"`
		Message struct {
			Usage map[string]json.RawMessage `json:"usage"`
		} `json:"message"`
	}
	if json.Unmarshal(payload, &event) != nil {
		return previous
	}
	if snapshot.Usage == nil {
		snapshot.Usage = make(map[string]json.RawMessage)
	}
	for _, m := range []map[string]json.RawMessage{event.Message.Usage, event.Usage} {
		for k, v := range m {
			// Anthropic's message_delta can repeat cache_creation with 1-hour
			// writes counted as 5-minute writes, which would lower their price.
			// Keep the lifetimes of the first report, as Anthropic advises in
			// anthropics/anthropic-sdk-typescript#1266, and take only running
			// totals from later events. Remove this when message_delta reports
			// the same lifetimes as message_start.
			if k == "cache_creation" && reportsWrites(snapshot.Usage[k]) {
				continue
			}
			snapshot.Usage[k] = v
		}
	}
	body, _ := json.Marshal(snapshot)
	return body
}

// reportsWrites reports whether a cache_creation object counts a written token.
func reportsWrites(raw json.RawMessage) bool {
	var lifetimes map[string]int64
	// A value of another type leaves the other counts readable.
	_ = json.Unmarshal(raw, &lifetimes)
	for _, n := range lifetimes {
		if n > 0 {
			return true
		}
	}
	return false
}

func keepalive(payload []byte) bool {
	var event struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(payload, &event) != nil {
		return false
	}
	switch event.Type {
	case "ping", "keepalive", "response.created", "response.in_progress", "message_start":
		return true
	default:
		return false
	}
}

type streamError struct {
	Type  string          `json:"type"`
	Error json.RawMessage `json:"error"`
}

func (frame streamError) failed() bool {
	return frame.Type == "error" || frame.Type == "response.failed" || frame.Error != nil && string(frame.Error) != "null"
}

func streamFailure(data []byte) bool {
	var frame streamError
	return json.Unmarshal(data, &frame) == nil && frame.failed()
}

// An event boundary alone cannot distinguish normal completion from a
// disconnected upstream. Check the native signal before releasing held data.
// The operation names a resource path without its ID.
func streamComplete(operation string, payload []byte) bool {
	switch operation {
	case "/v1/chat/completions":
		return bytes.Equal(payload, []byte("[DONE]"))
	case "/v1/images/generations", "/v1/images/edits", "/v1/audio/speech", "/v1/audio/transcriptions":
		return mediaStreamComplete(operation, payload)
	case "/v1/messages", "/v1/responses", "/v1/responses/{id}":
		var event struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(payload, &event) != nil {
			return false
		}
		if operation == "/v1/messages" {
			return event.Type == "message_stop"
		}
		return event.Type == "response.completed" || event.Type == "response.incomplete"
	}
	if strings.HasSuffix(operation, ":streamGenerateContent") {
		var event struct {
			Candidates []struct {
				FinishReason string `json:"finishReason"`
			} `json:"candidates"`
			Feedback struct {
				BlockReason string `json:"blockReason"`
			} `json:"promptFeedback"`
		}
		if json.Unmarshal(payload, &event) != nil {
			return false
		}
		if event.Feedback.BlockReason != "" {
			return true
		}
		for _, c := range event.Candidates {
			if c.FinishReason == "" {
				return false
			}
		}
		return len(event.Candidates) > 0
	}
	return true
}

// Image and audio streams end with a typed event. Some OpenAI-compatible
// providers end them with the [DONE] sentinel instead, as the Mock does.
func mediaStreamComplete(path string, payload []byte) bool {
	if bytes.Equal(payload, []byte("[DONE]")) {
		return true
	}
	var event struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(payload, &event) != nil {
		return false
	}
	switch path {
	case "/v1/images/generations":
		return event.Type == "image_generation.completed"
	case "/v1/images/edits":
		return event.Type == "image_edit.completed"
	case "/v1/audio/speech":
		return event.Type == "speech.audio.done"
	case "/v1/audio/transcriptions":
		// OpenAI and Mistral name the final event differently.
		return event.Type == "transcript.text.done" || event.Type == "transcription.done"
	}
	return false
}
