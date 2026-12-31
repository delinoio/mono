// SPDX-License-Identifier: FSL-1.1-ALv2

package email_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/email"
)

func TestInvitationMessage(t *testing.T) {
	t.Parallel()
	link := email.InvitationLink("https://accounts.delino.io/", "bai_abc-_123")
	if link != "https://accounts.delino.io/billing/invitations/accept#token=bai_abc-_123" {
		t.Fatalf("link = %q", link)
	}
	msg, err := email.InvitationMessage(email.Invitation{
		InvitationID:       "inv-1",
		BillingAccountID:   "ba-1",
		BillingAccountName: `<script>alert(1)</script> & Co`,
		Role:               "viewer",
		To:                 "b@example.com",
		Link:               link,
		ExpireTime:         time.Date(2026, 1, 8, 12, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if msg.Kind != email.KindInvitation || msg.To != "b@example.com" || msg.IdempotencyKey != "invitation/inv-1" || msg.BillingAccountID != "ba-1" {
		t.Fatalf("message = %+v", msg)
	}
	if strings.Contains(msg.HTML, "<script>") {
		t.Fatal("the HTML body does not escape the account name")
	}
	for _, body := range []string{msg.Text, msg.HTML} {
		if !strings.Contains(body, "January 8, 2026 12:00 UTC") || !strings.Contains(body, "with the viewer role") {
			t.Fatalf("body misses the expiry or the role: %s", body)
		}
	}
	if !strings.Contains(msg.Text, link) || !strings.Contains(msg.HTML, `href="https://accounts.delino.io/billing/invitations/accept#token=bai_abc-_123"`) {
		t.Fatalf("bodies miss the link:\n%s\n%s", msg.Text, msg.HTML)
	}
}

func TestResendSend(t *testing.T) {
	t.Parallel()
	type requestCapture struct {
		method         string
		idempotencyKey string
		authorization  string
		body           map[string]any
		decodeErr      error
	}
	var captureMu sync.Mutex
	var captured *requestCapture
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/emails" {
			http.NotFound(w, r)
			return
		}
		request := requestCapture{
			method:         r.Method,
			idempotencyKey: r.Header.Get("Idempotency-Key"),
			authorization:  r.Header.Get("Authorization"),
		}
		request.decodeErr = json.NewDecoder(r.Body).Decode(&request.body)
		captureMu.Lock()
		captured = &request
		captureMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"email-1"}`))
	}))
	defer srv.Close()
	var logs bytes.Buffer
	sender, err := email.NewResend(email.ResendConfig{
		APIKey: "re_secret", From: "Delino <billing@delino.io>", BaseURL: srv.URL,
		Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	msg := email.Message{Kind: email.KindInvitation, To: "b@example.com", Subject: "S", Text: "secret-body", HTML: "<p>secret-body</p>", IdempotencyKey: "invitation/1", BillingAccountID: "ba-1"}
	if err := sender.Send(context.Background(), msg); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	captureMu.Lock()
	request := captured
	captureMu.Unlock()
	if request == nil {
		t.Fatal("Resend request was not captured")
	}
	if request.method != http.MethodPost {
		t.Fatalf("request method = %q, want %q", request.method, http.MethodPost)
	}
	if request.decodeErr != nil {
		t.Fatalf("decode Resend request: %v", request.decodeErr)
	}
	if request.idempotencyKey != "invitation/1" || request.authorization != "Bearer re_secret" {
		t.Fatalf("headers: idempotency %q, authorization %q", request.idempotencyKey, request.authorization)
	}
	if request.body["from"] != "Delino <billing@delino.io>" || request.body["subject"] != "S" || request.body["text"] != "secret-body" {
		t.Fatalf("request = %v", request.body)
	}
	to, ok := request.body["to"].([]any)
	if !ok || len(to) != 1 || to[0] != msg.To {
		t.Fatalf("request to = %v, want [%q]", request.body["to"], msg.To)
	}
	if html := request.body["html"]; html != msg.HTML {
		t.Fatalf("request html = %q, want %q", html, msg.HTML)
	}
	tags, ok := request.body["tags"].([]any)
	if !ok || len(tags) != 1 {
		t.Fatalf("request tags = %v, want exactly one kind tag", request.body["tags"])
	}
	tag, ok := tags[0].(map[string]any)
	if !ok || tag["name"] != "kind" || tag["value"] != "invitation" {
		t.Fatalf("request tag = %v, want kind=invitation", tags[0])
	}
	for _, secret := range []string{"b@example.com", "secret-body", "re_secret"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("log contains %q: %s", secret, logs.String())
		}
	}
	if !strings.Contains(logs.String(), `"billing_email_sent"`) || !strings.Contains(logs.String(), `"kind":"invitation"`) || !strings.Contains(logs.String(), `"resend_email_id":"email-1"`) {
		t.Fatalf("log = %s", logs.String())
	}
}

func TestResendUnusableAcknowledgement(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"no content", http.StatusNoContent, ""},
		{"null", http.StatusOK, "null"},
		{"missing ID", http.StatusOK, `{"private":"provider-only-text"}`},
		{"malformed JSON", http.StatusOK, `{"id": "provider-only-text"`},
		{"empty ID", http.StatusOK, `{"id":""}`},
		{"blank ID", http.StatusOK, `{"id":" \t "}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				if tc.body != "" {
					_, _ = w.Write([]byte(tc.body))
				}
			}))
			defer srv.Close()
			var logs bytes.Buffer
			sender, err := email.NewResend(email.ResendConfig{
				APIKey: "k", From: "billing@example.com", BaseURL: srv.URL,
				Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
			})
			if err != nil {
				t.Fatal(err)
			}
			err = sender.Send(context.Background(), email.Message{
				Kind: email.KindInvitation, To: "recipient@example.com", Text: "private-body",
			})
			if !errors.Is(err, email.ErrAcceptanceUnknown) || strings.Contains(err.Error(), "provider-only-text") {
				t.Fatalf("Send() error = %v", err)
			}
			log := logs.String()
			if !strings.Contains(log, `"msg":"billing_email_failed"`) || !strings.Contains(log, `"error_kind":"provider"`) {
				t.Fatalf("missing provider failure: %s", log)
			}
			for _, excluded := range []string{"billing_email_sent", "provider-only-text", "recipient@example.com", "private-body"} {
				if strings.Contains(log, excluded) {
					t.Errorf("unexpected %q in log", excluded)
				}
			}
		})
	}
}

// TestResendAcknowledgementValidation checks that a 2xx body counts as an
// acknowledgement only when the transport reads it to a clean EOF within the
// bound and finds exactly one JSON object with a nonblank ID. The SDK decodes
// only the first JSON value, so each unconfirmed case below would otherwise
// look like success.
func TestResendAcknowledgementValidation(t *testing.T) {
	t.Parallel()
	const providerText = "provider-only-text"
	for _, tc := range []struct {
		name string
		// handler writes the response.
		handler   http.HandlerFunc
		confirmed bool
		// wantKind is the logged error_kind of an unconfirmed send.
		wantKind string
	}{
		{
			name: "clean acknowledgement",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"id":"email-1"}`))
			},
			confirmed: true,
		},
		{
			name: "clean acknowledgement with trailing whitespace and extra fields",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(" {\"id\":\"email-1\",\"extra\":true}\n\n"))
			},
			confirmed: true,
		},
		{
			name: "valid non-ASCII UTF-8",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"id":"email-\u00e9-é-\ufffd"}`))
			},
			confirmed: true,
		},
		{
			name: "invalid UTF-8 in the ID",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("{\"id\":\"email-1\xff\"}"))
			},
			wantKind: "provider",
		},
		{
			name: "only invalid UTF-8 as the ID",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("{\"id\":\"\xc3\"}"))
			},
			wantKind: "provider",
		},
		{
			name: "complete JSON then read error",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", "200")
				_, _ = w.Write([]byte(`{"id":"email-1"}`))
				w.(http.Flusher).Flush()
				panic(http.ErrAbortHandler)
			},
			wantKind: "network",
		},
		{
			name: "partial JSON",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"id":"email-1","` + providerText + `":"x`))
			},
			wantKind: "provider",
		},
		{
			name: "trailing non-JSON data",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"id":"email-1"} ` + providerText))
			},
			wantKind: "provider",
		},
		{
			name: "second JSON document",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"id":"email-1"}{"id":"email-2"}`))
			},
			wantKind: "provider",
		},
		{
			name: "oversized body",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"id":"email-1","pad":"` + strings.Repeat("x", 128<<10) + `"}`))
			},
			wantKind: "provider",
		},
		{
			name: "not an object",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`["email-1"]`))
			},
			wantKind: "provider",
		},
		{
			name: "non-string ID",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"id":1}`))
			},
			wantKind: "provider",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			var logs bytes.Buffer
			sender, err := email.NewResend(email.ResendConfig{
				APIKey: "k", From: "billing@example.com", BaseURL: srv.URL,
				Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
			})
			if err != nil {
				t.Fatal(err)
			}
			err = sender.Send(context.Background(), email.Message{
				Kind: email.KindInvitation, To: "recipient@example.com", Text: "private-body",
			})
			log := logs.String()
			if tc.confirmed {
				if err != nil || !strings.Contains(log, `"msg":"billing_email_sent"`) {
					t.Fatalf("Send() = %v, log = %s", err, log)
				}
				return
			}
			if !errors.Is(err, email.ErrAcceptanceUnknown) || strings.Contains(err.Error(), providerText) {
				t.Fatalf("Send() error = %v", err)
			}
			if !strings.Contains(log, `"msg":"billing_email_failed"`) || !strings.Contains(log, `"error_kind":"`+tc.wantKind+`"`) {
				t.Fatalf("want billing_email_failed with error_kind %q: %s", tc.wantKind, log)
			}
			for _, excluded := range []string{"billing_email_sent", "resend_email_id", providerText, "recipient@example.com", "private-body", "email-1"} {
				if strings.Contains(log, excluded) {
					t.Errorf("unexpected %q in log: %s", excluded, log)
				}
			}
		})
	}
}

func TestResendIdempotencyConflict(t *testing.T) {
	t.Parallel()
	const code = "invalid_idempotent_request"
	for _, tc := range []struct {
		name     string
		status   int
		body     string
		conflict bool
		unknown  bool
	}{
		{"matching status and name", http.StatusConflict, `{"name":"` + code + `","message":"recipient@example.com"}`, true, false},
		{"concurrent", http.StatusConflict, `{"name":"concurrent_idempotent_requests","message":"recipient@example.com"}`, false, true},
		{"message only", http.StatusConflict, `{"name":"unknown","message":"` + code + ` recipient@example.com"}`, false, true},
		{"wrong status", http.StatusBadRequest, `{"name":"` + code + `","message":"recipient@example.com"}`, false, false},
		{"oversized response", http.StatusConflict, `{"name":"` + code + `","message":"` + strings.Repeat("x", 4096) + `"}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			var logs bytes.Buffer
			sender, err := email.NewResend(email.ResendConfig{
				APIKey: "k", From: "billing@example.com", BaseURL: srv.URL,
				Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
			})
			if err != nil {
				t.Fatal(err)
			}
			err = sender.Send(context.Background(), email.Message{Kind: "notice", To: "recipient@example.com"})
			if tc.conflict {
				if !errors.Is(err, email.ErrIdempotencyPayloadConflict) || !strings.Contains(logs.String(), `"outcome":"`+code+`"`) {
					t.Fatalf("Send() = %v, logs = %s", err, logs.String())
				}
			} else if err == nil || errors.Is(err, email.ErrAcceptanceUnknown) != tc.unknown ||
				!strings.Contains(logs.String(), `"error_kind":"provider"`) {
				t.Fatalf("Send() = %v, logs = %s", err, logs.String())
			}
			if strings.Contains(logs.String(), "recipient@example.com") || strings.Contains(logs.String(), "billing_email_sent") {
				t.Fatalf("unexpected send or recipient details: %s", logs.String())
			}
		})
	}
}

func TestResendFailure(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"statusCode":422,"name":"validation_error","message":"Invalid to field: b@example.com"}`))
	}))
	defer srv.Close()
	var logs bytes.Buffer
	sender, err := email.NewResend(email.ResendConfig{APIKey: "k", From: "billing@delino.io", BaseURL: srv.URL, Logger: slog.New(slog.NewJSONHandler(&logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	err = sender.Send(context.Background(), email.Message{Kind: email.KindInvitation, To: "b@example.com"})
	if err == nil || errors.Is(err, email.ErrAcceptanceUnknown) || strings.Contains(err.Error(), "b@example.com") {
		t.Fatalf("Send() error = %v", err)
	}
	if strings.Contains(logs.String(), "b@example.com") || !strings.Contains(logs.String(), `"error_kind":"provider"`) {
		t.Fatalf("log = %s", logs.String())
	}
}

func TestResendDoesNotRetryInvitationOnReusedConnection(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Errorf("read request body: %v", err)
			return
		}
		if requests.Add(1) == 2 {
			conn, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Errorf("drop response: %v", err)
				return
			}
			_ = conn.Close()
			return
		}
		_, _ = io.WriteString(w, `{"id":"email"}`)
	}))
	t.Cleanup(srv.Close)
	sender, err := email.NewResend(email.ResendConfig{APIKey: "k", From: "billing@example.com", BaseURL: srv.URL, Client: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	msg := email.Message{Kind: email.KindInvitation, To: "recipient@example.com", IdempotencyKey: "invitation/warmup"}
	if err := sender.Send(context.Background(), msg); err != nil {
		t.Fatal(err)
	}

	var reused atomic.Bool
	ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			if info.Reused {
				reused.Store(true)
			}
		},
	})
	msg.IdempotencyKey = "invitation/original"
	err = sender.Send(ctx, msg)
	if !reused.Load() || requests.Load() != 2 || !errors.Is(err, email.ErrAcceptanceUnknown) {
		t.Fatalf("reused = %t, provider requests = %d, send outcome = %v", reused.Load(), requests.Load(), err)
	}
}

// bodyReadRecorder wraps a transport and records that a response was received
// and that the caller started reading its body. It lets a test prove that a
// client timeout fired while the body was being read, not before the headers
// arrived: both cases surface the same error kind.
type bodyReadRecorder struct {
	base http.RoundTripper

	mu          sync.Mutex
	status      int
	readEntered bool
	// readErr is the error that the first body Read returned; the Read blocks
	// until the client timeout aborts it.
	readErr error
}

func (r *bodyReadRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := r.base.RoundTrip(req)
	if err != nil {
		return resp, err
	}
	r.mu.Lock()
	r.status = resp.StatusCode
	r.mu.Unlock()
	resp.Body = &recordingBody{ReadCloser: resp.Body, recorder: r}
	return resp, nil
}

func (r *bodyReadRecorder) snapshot() (status int, readEntered bool, readErr error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status, r.readEntered, r.readErr
}

// reachedBodyRead reports whether a wantStatus response arrived and the caller
// entered a body Read. A client timeout that fires earlier, before the response
// headers, leaves both unset and so cannot count as body-timeout coverage.
func (r *bodyReadRecorder) reachedBodyRead(wantStatus int) bool {
	status, readEntered, _ := r.snapshot()
	return status == wantStatus && readEntered
}

type recordingBody struct {
	io.ReadCloser
	recorder *bodyReadRecorder
	first    sync.Once
}

func (b *recordingBody) Read(p []byte) (int, error) {
	b.first.Do(func() {
		b.recorder.mu.Lock()
		b.recorder.readEntered = true
		b.recorder.mu.Unlock()
	})
	n, err := b.ReadCloser.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		b.recorder.mu.Lock()
		if b.recorder.readErr == nil {
			b.recorder.readErr = err
		}
		b.recorder.mu.Unlock()
	}
	return n, err
}

// maxBodyReadAttempts bounds the retries of a body-timeout case. The client
// timeout doubles on each retry, from 100 ms to 3.2 s on the last attempt.
const maxBodyReadAttempts = 6

func TestResendErrorKind(t *testing.T) {
	t.Parallel()
	const recipient = "b@example.com"
	respond := func(status int, body string, header map[string]string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			for k, v := range header {
				w.Header().Set(k, v)
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}
	}
	// stalled answers with status and a partial JSON body that never
	// completes, so the client timeout fires while the body is read.
	stalled := func(status int, partial string) func(chan struct{}) http.HandlerFunc {
		return func(block chan struct{}) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Content-Length", "256")
				w.WriteHeader(status)
				_, _ = w.Write([]byte(partial))
				w.(http.Flusher).Flush()
				select {
				case <-r.Context().Done():
				case <-block:
				}
			}
		}
	}
	liveCtx := func() (context.Context, func()) {
		return context.WithTimeout(context.Background(), 30*time.Second)
	}
	tests := []struct {
		name     string
		want     string
		rejected bool
		// handler gets the channel that the test closes after the send, so a
		// blocking handler returns and srv.Close() does not hang.
		handler func(block chan struct{}) http.HandlerFunc
		// timeout is the http.Client.Timeout; zero keeps the default.
		timeout time.Duration
		// send builds the send context and returns a cleanup.
		ctx func() (context.Context, func())
		// refuseDial fails the connect in the client transport, so the case
		// never depends on a local port staying unused.
		refuseDial bool
		// cancelInFlight cancels the send after the HTTP handler starts.
		cancelInFlight bool
		// observeBodyRead requires that the client received the bodyStatus response and
		// entered a body Read before the client timeout aborted the send. The case
		// reruns with a doubled timeout until it does, so only a body-phase timeout
		// is accepted.
		observeBodyRead bool
		// bodyStatus is the response status that the recorder must see when
		// observeBodyRead is set; zero means 200.
		bodyStatus int
	}{
		{
			name: "canceled before the send",
			want: "canceled",
			handler: func(chan struct{}) http.HandlerFunc {
				return respond(http.StatusOK, `{"id":"e1"}`, nil)
			},
			ctx: func() (context.Context, func()) {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx, func() {}
			},
		},
		{
			name:           "canceled in flight",
			want:           "canceled",
			cancelInFlight: true,
		},
		{
			name: "context deadline exceeded",
			want: "canceled",
			handler: func(block chan struct{}) http.HandlerFunc {
				return func(w http.ResponseWriter, r *http.Request) {
					select {
					case <-r.Context().Done():
					case <-block:
					}
				}
			},
			ctx: func() (context.Context, func()) {
				return context.WithTimeout(context.Background(), 50*time.Millisecond)
			},
		},
		{
			name: "client timeout with a live context",
			want: "network",
			handler: func(block chan struct{}) http.HandlerFunc {
				return func(w http.ResponseWriter, r *http.Request) {
					select {
					case <-r.Context().Done():
					case <-block:
					}
				}
			},
			timeout: 50 * time.Millisecond,
		},
		{
			name: "client timeout while reading the response body",
			want: "network",
			handler: func(block chan struct{}) http.HandlerFunc {
				return func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("Content-Length", "64")
					w.WriteHeader(http.StatusOK)
					w.(http.Flusher).Flush()
					select {
					case <-r.Context().Done():
					case <-block:
					}
				}
			},
			timeout:         100 * time.Millisecond,
			observeBodyRead: true,
			// The caller deadline is far past the client timeout; it only
			// bounds cleanup if the client timeout never fires.
			ctx: func() (context.Context, func()) {
				return context.WithTimeout(context.Background(), 30*time.Second)
			},
		},
		{
			name:            "client timeout while reading a 503 body",
			want:            "network",
			handler:         stalled(http.StatusServiceUnavailable, `{"statusCode":503,"name":"service_unav`),
			timeout:         100 * time.Millisecond,
			observeBodyRead: true,
			bodyStatus:      http.StatusServiceUnavailable,
			ctx:             liveCtx,
		},
		{
			name:            "client timeout while reading a 422 body",
			want:            "network",
			rejected:        true,
			handler:         stalled(http.StatusUnprocessableEntity, `{"statusCode":422,"name":"validation_er`),
			timeout:         100 * time.Millisecond,
			observeBodyRead: true,
			bodyStatus:      http.StatusUnprocessableEntity,
			ctx:             liveCtx,
		},
		{
			name:            "client timeout while reading a 409 body",
			want:            "network",
			handler:         stalled(http.StatusConflict, `{"statusCode":409,"name":"concurrent_idemp`),
			timeout:         100 * time.Millisecond,
			observeBodyRead: true,
			bodyStatus:      http.StatusConflict,
			ctx:             liveCtx,
		},
		{
			name:            "client timeout while reading a 429 body",
			want:            "network",
			rejected:        true,
			handler:         stalled(http.StatusTooManyRequests, `{"statusCode":429,"name":"rate_limit_ex`),
			timeout:         100 * time.Millisecond,
			observeBodyRead: true,
			bodyStatus:      http.StatusTooManyRequests,
			ctx:             liveCtx,
		},
		{
			name:     "caller deadline while reading a 429 body",
			want:     "canceled",
			rejected: true,
			handler:  stalled(http.StatusTooManyRequests, `{"statusCode":429,"name":"rate_limit_ex`),
			ctx: func() (context.Context, func()) {
				return context.WithTimeout(context.Background(), 100*time.Millisecond)
			},
		},
		{
			name:    "caller deadline while reading a 503 body",
			want:    "canceled",
			handler: stalled(http.StatusServiceUnavailable, `{"statusCode":503,"name":"service_unav`),
			ctx: func() (context.Context, func()) {
				return context.WithTimeout(context.Background(), 100*time.Millisecond)
			},
		},
		{
			name: "complete 503 body",
			want: "provider",
			handler: func(chan struct{}) http.HandlerFunc {
				return respond(http.StatusServiceUnavailable, `{"statusCode":503,"name":"service_unavailable","message":"Try later"}`, nil)
			},
		},
		{
			name:       "connection refused",
			want:       "network",
			refuseDial: true,
		},
		{
			name:     "rate limited",
			want:     "rate_limited",
			rejected: true,
			handler: func(chan struct{}) http.HandlerFunc {
				return respond(http.StatusTooManyRequests, `{"statusCode":429,"name":"rate_limit_exceeded","message":"Too many requests for b@example.com"}`,
					map[string]string{"ratelimit-limit": "2", "ratelimit-remaining": "0", "ratelimit-reset": "1", "retry-after": "1"})
			},
		},
		{
			name: "provider timeout",
			want: "provider",
			handler: func(chan struct{}) http.HandlerFunc {
				return respond(http.StatusRequestTimeout, "", nil)
			},
		},
		{
			name: "provider unavailable",
			want: "provider",
			handler: func(chan struct{}) http.HandlerFunc {
				return respond(http.StatusServiceUnavailable, "", nil)
			},
		},
		{
			name:     "validation error",
			want:     "provider",
			rejected: true,
			handler: func(chan struct{}) http.HandlerFunc {
				return respond(http.StatusUnprocessableEntity, `{"statusCode":422,"name":"validation_error","message":"Invalid to field: b@example.com"}`, nil)
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			block := make(chan struct{})
			var handler http.HandlerFunc
			var handlerEntered chan struct{}
			if tc.cancelInFlight {
				handlerEntered = make(chan struct{})
				signalEntry := sync.OnceFunc(func() { close(handlerEntered) })
				handler = func(http.ResponseWriter, *http.Request) {
					signalEntry()
					<-block
				}
			} else if tc.handler != nil {
				handler = tc.handler(block)
			}
			// close(block) is deferred after srv.Close, so it runs first.
			srv := httptest.NewServer(handler)
			defer srv.Close()
			defer close(block)
			var dialed atomic.Bool
			// newSender builds a sender whose http.Client.Timeout is timeout; zero
			// keeps the default. Each call gets its own log buffer and recorder, so
			// an earlier attempt cannot leak into the assertions of a later one.
			newSender := func(timeout time.Duration) (*email.Resend, *bytes.Buffer, *bodyReadRecorder) {
				logs := &bytes.Buffer{}
				cfg := email.ResendConfig{APIKey: "k", From: "billing@delino.io", BaseURL: srv.URL, Logger: slog.New(slog.NewJSONHandler(logs, nil))}
				var recorder *bodyReadRecorder
				if timeout > 0 {
					cfg.Client = &http.Client{Timeout: timeout}
					if tc.observeBodyRead {
						recorder = &bodyReadRecorder{base: http.DefaultTransport}
						cfg.Client.Transport = recorder
					}
				}
				if tc.refuseDial {
					cfg.BaseURL = "http://resend.invalid"
					cfg.Client = &http.Client{Transport: &http.Transport{
						DialContext: func(_ context.Context, network, _ string) (net.Conn, error) {
							dialed.Store(true)
							return nil, &net.OpError{Op: "dial", Net: network, Err: syscall.ECONNREFUSED}
						},
					}}
				}
				sender, err := email.NewResend(cfg)
				if err != nil {
					t.Fatal(err)
				}
				return sender, logs, recorder
			}
			msg := email.Message{Kind: email.KindInvitation, To: recipient}
			wantStatus := tc.bodyStatus
			if wantStatus == 0 {
				wantStatus = http.StatusOK
			}
			var (
				sender   *email.Resend
				logs     *bytes.Buffer
				recorder *bodyReadRecorder
				err      error
			)
			switch {
			case tc.cancelInFlight:
				sender, logs, recorder = newSender(tc.timeout)
				const waitTimeout = 5 * time.Second
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				// The sender can report its result even if the test has failed.
				result := make(chan error, 1)
				go func() { result <- sender.Send(ctx, msg) }()
				select {
				case <-handlerEntered:
					cancel()
				case err := <-result:
					t.Fatalf("Send() returned before the Resend handler started: %v", err)
				case <-time.After(waitTimeout):
					t.Fatal("timed out waiting for the Resend handler to start")
				}
				select {
				case err = <-result:
				case <-time.After(waitTimeout):
					t.Fatal("Send() did not return after cancellation")
				}
			case tc.observeBodyRead:
				// The client timeout covers the connect, the response headers
				// and the body. A slow machine can spend the whole budget before
				// the headers arrive, which is a different phase from the one
				// under test. Run the case again with a doubled timeout until an
				// attempt reaches the body read, so a pre-header timeout never
				// counts as coverage and the budget only grows until the
				// response phase is reached.
				timeout := tc.timeout
				for attempt := 1; ; attempt++ {
					sender, logs, recorder = newSender(timeout)
					ctx, done := tc.ctx()
					err = sender.Send(ctx, msg)
					// The timeout must come from the client, not the caller.
					ctxErr := ctx.Err()
					done()
					if ctxErr != nil {
						t.Fatalf("caller context ended before the client timeout: %v", ctxErr)
					}
					if recorder.reachedBodyRead(wantStatus) {
						break
					}
					status, readEntered, _ := recorder.snapshot()
					if attempt == maxBodyReadAttempts {
						t.Fatalf("no attempt reached the body read; last client timeout %s, response status = %d, body read entered = %t, want a %d response", timeout, status, readEntered, wantStatus)
					}
					t.Logf("attempt %d: client timeout %s ended before the body read (response status = %d, body read entered = %t); retrying with a longer timeout", attempt, timeout, status, readEntered)
					timeout *= 2
				}
			default:
				sender, logs, recorder = newSender(tc.timeout)
				ctx, done := context.Background(), func() {}
				if tc.ctx != nil {
					ctx, done = tc.ctx()
				}
				defer done()
				err = sender.Send(ctx, msg)
			}
			if recorder != nil {
				status, readEntered, readErr := recorder.snapshot()
				if status != wantStatus || !readEntered || readErr == nil {
					t.Fatalf("response status = %d, body read entered = %t, body read error = %v; want a %d response and a body read aborted by the client timeout", status, readEntered, readErr, wantStatus)
				}
			}
			if tc.refuseDial && !dialed.Load() {
				t.Fatal("the send did not reach the injected dial failure")
			}
			if err == nil || errors.Is(err, email.ErrAcceptanceUnknown) == tc.rejected || strings.Contains(err.Error(), recipient) {
				t.Fatalf("Send() error = %v", err)
			}
			if !strings.Contains(logs.String(), `"billing_email_failed"`) || !strings.Contains(logs.String(), `"error_kind":"`+tc.want+`"`) {
				t.Fatalf("want error_kind %q, log = %s", tc.want, logs.String())
			}
			if strings.Contains(logs.String(), recipient) {
				t.Fatalf("log contains the recipient: %s", logs.String())
			}
		})
	}
}

// TestBodyReadRecorderRejectsHeaderTimeout is the control for the body-timeout
// cases of TestResendErrorKind: a client timeout that fires before the response
// headers reports the same network error kind, but it must not count as
// coverage of a body-read timeout.
func TestBodyReadRecorderRejectsHeaderTimeout(t *testing.T) {
	t.Parallel()
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-block:
		}
	}))
	defer srv.Close()
	defer close(block)

	var logs bytes.Buffer
	recorder := &bodyReadRecorder{base: http.DefaultTransport}
	sender, err := email.NewResend(email.ResendConfig{
		APIKey:  "k",
		From:    "billing@delino.io",
		BaseURL: srv.URL,
		Client:  &http.Client{Timeout: 50 * time.Millisecond, Transport: recorder},
		Logger:  slog.New(slog.NewJSONHandler(&logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err = sender.Send(ctx, email.Message{Kind: email.KindInvitation, To: "b@example.com"})
	if ctx.Err() != nil {
		t.Fatalf("caller context ended before the client timeout: %v", ctx.Err())
	}
	if !errors.Is(err, email.ErrAcceptanceUnknown) || !strings.Contains(logs.String(), `"error_kind":"network"`) {
		t.Fatalf("Send() error = %v, log = %s", err, logs.String())
	}
	status, readEntered, readErr := recorder.snapshot()
	if status != 0 || readEntered || readErr != nil {
		t.Fatalf("response status = %d, body read entered = %t, body read error = %v; want no response", status, readEntered, readErr)
	}
	if recorder.reachedBodyRead(http.StatusOK) {
		t.Fatal("a timeout before the response headers was accepted as a body read timeout")
	}
}
