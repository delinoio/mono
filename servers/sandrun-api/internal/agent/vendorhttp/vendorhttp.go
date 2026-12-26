// SPDX-License-Identifier: FSL-1.1-ALv2

// Package vendorhttp is the HTTP client that the agent vendor adapters
// (Cursor, Devin, and later Claude Code and OpenAI Codex) share: JSON
// requests and responses, Server-Sent Event streams, a base URL per vendor
// (the production origin, or an httptest server in tests) and typed status
// errors.
//
// Logging (docs/servers-sandrun-api-foundation.md, Logging): every vendor API
// answer that is not 2xx is logged as vendor_api_error with the vendor, the
// operation name and the HTTP status. The client never logs the
// credential, a request or response body, or query values: request and
// response bodies can carry credentials, session tokens or connect tokens.
// For Codex, the client can report an allowlisted error code.
package vendorhttp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
)

// Limits of the client.
const (
	// maxBody bounds a JSON response body.
	maxBody = 4 << 20
	// maxEventData bounds the joined data lines of one event.
	maxEventData = 1 << 20
	// maxEventLine bounds one wire line while leaving room for the largest
	// data field prefix, a leading BOM, CRLF, and one scanner lookahead byte.
	// The decoded event data is still independently limited by maxEventData.
	maxEventLine = maxEventData + len("data: ") + len("\uFEFF") + 2 + 1
	// maxErrorBody bounds the body used to check for a known error code.
	maxErrorBody = 64 << 10
	// DefaultCallTimeout bounds one unary call when the caller's context has
	// no earlier deadline.
	DefaultCallTimeout = 30 * time.Second
	// maxRedirects is the redirect limit of net/http, which a client with its
	// own CheckRedirect must apply itself.
	maxRedirects = 10
)

const codexInvalidAPIKey = "invalid_api_key"

// Auth sets the credential header of a request.
type Auth func(h http.Header)

// Bearer returns an Auth that sends `Authorization: Bearer <token>`.
func Bearer(token string) Auth {
	return func(h http.Header) { h.Set("Authorization", "Bearer "+token) }
}

// Client is one vendor API with one credential.
type Client struct {
	// Vendor is the vendor label in logs (CURSOR, DEVIN, OPENAI_CODEX).
	Vendor string
	// BaseURL is the API origin, without a trailing slash.
	BaseURL string
	// HTTP sends the requests; nil selects http.DefaultClient. It must not
	// have a timeout, because event streams stay open.
	HTTP *http.Client
	// Auth sets the credential.
	Auth Auth
	// Logger receives vendor_api_error records.
	Logger *slog.Logger
	// CallTimeout caps each unary call, even when the caller has a deadline.
	// Zero uses DefaultCallTimeout only for callers without a deadline.
	CallTimeout time.Duration
	// StreamErrorBodyTimeout limits reads after non-2xx stream headers.
	// Zero selects DefaultCallTimeout.
	StreamErrorBodyTimeout time.Duration
	// KeepRedirectMethod stops a redirect that would change the request
	// method (net/http turns a 301, 302 or 303 of a POST into a GET). The call
	// returns the redirect answer as a *StatusError, because an answer to
	// another method says nothing about the request. A 307 or 308 keeps the
	// method and body and is followed.
	KeepRedirectMethod bool
	// SameOrigin keeps every request of a call on the origin (scheme, host and
	// port) of its first URL, which is the origin of BaseURL. A redirect to
	// another origin sends no further request, and the call fails with
	// ErrCrossOriginRedirect like a transport error: it has no status, so it
	// gives no answer about the request.
	SameOrigin bool
}

// ErrCrossOriginRedirect reports a redirect that SameOrigin refused.
var ErrCrossOriginRedirect = errors.New("redirect to another origin refused")

// StatusError is a vendor API answer that is not 2xx.
type StatusError struct {
	Vendor string
	Op     string
	Status int
	// Code is an allowlisted vendor error code, when present.
	Code string
	// RetryAfter is the duration from a nonnegative Retry-After value in whole
	// seconds that fits in a time.Duration. It is zero otherwise.
	RetryAfter time.Duration
}

func (e *StatusError) Error() string {
	msg := fmt.Sprintf("%s %s: HTTP %d", e.Vendor, e.Op, e.Status)
	if e.Code != "" {
		msg += " " + e.Code
	}
	return msg
}

// Status returns the HTTP status of a StatusError in err, or 0.
func Status(err error) int {
	var se *StatusError
	if errors.As(err, &se) {
		return se.Status
	}
	return 0
}

// AsStatus returns the StatusError in err.
func AsStatus(err error) (*StatusError, bool) {
	var se *StatusError
	ok := errors.As(err, &se)
	return se, ok
}

func (c *Client) httpClient() *http.Client {
	base := c.HTTP
	if base == nil {
		base = http.DefaultClient
	}
	if !c.KeepRedirectMethod && !c.SameOrigin {
		return base
	}
	// A copy, so that the policy applies to this client only.
	hc := *base
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if c.SameOrigin && !sameOrigin(req.URL, via[0].URL) {
			return ErrCrossOriginRedirect
		}
		if c.KeepRedirectMethod && req.Method != via[0].Method {
			return http.ErrUseLastResponse
		}
		if base.CheckRedirect != nil {
			return base.CheckRedirect(req, via)
		}
		if len(via) >= maxRedirects {
			return fmt.Errorf("stopped after %d redirects", maxRedirects)
		}
		return nil
	}
	return &hc
}

// sameOrigin reports whether a and b have the same scheme, host and port. An
// absent port is the default port of the scheme.
func sameOrigin(a, b *url.URL) bool {
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		switch strings.ToLower(u.Scheme) {
		case "http":
			return "80"
		case "https":
			return "443"
		}
		return ""
	}
	return strings.ToLower(a.Scheme) == strings.ToLower(b.Scheme) &&
		strings.ToLower(a.Hostname()) == strings.ToLower(b.Hostname()) && port(a) == port(b)
}

func (c *Client) logger() *slog.Logger {
	if c.Logger != nil {
		return c.Logger
	}
	return slog.Default()
}

func (c *Client) newRequest(ctx context.Context, method, path string, query url.Values, body any) (*http.Request, error) {
	u := strings.TrimSuffix(c.BaseURL, "/") + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("%s: encode request: %w", c.Vendor, err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, fmt.Errorf("%s: build request: %w", c.Vendor, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("User-Agent", "sandrun-api")
	if c.Auth != nil {
		c.Auth(req.Header)
	}
	return req, nil
}

// isASCIIDigits reports whether s is one or more ASCII decimal digits.
func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// statusError builds and logs diagnostics for a non-2xx response.
func (c *Client) statusError(ctx context.Context, op string, resp *http.Response) *StatusError {
	se := &StatusError{Vendor: c.Vendor, Op: op, Status: resp.StatusCode}
	const maxRetryAfterSeconds = math.MaxInt64 / int64(time.Second)
	// strconv.ParseInt accepts a leading sign, which RFC 9110 delay-seconds
	// (1*DIGIT) does not allow, so require digits only before parsing.
	retryAfter := resp.Header.Get("Retry-After")
	seconds, err := strconv.ParseInt(retryAfter, 10, 64)
	if err == nil && isASCIIDigits(retryAfter) && seconds >= 0 && seconds <= maxRetryAfterSeconds {
		se.RetryAfter = time.Duration(seconds) * time.Second
	}
	body := io.LimitReader(resp.Body, maxErrorBody+1)
	if c.Vendor == "OPENAI_CODEX" {
		if b, err := io.ReadAll(body); err == nil && len(b) <= maxErrorBody {
			se.Code = codexStatusCode(b)
		}
	} else {
		_, _ = io.Copy(io.Discard, body)
	}
	attrs := []slog.Attr{slog.String("vendor", c.Vendor), slog.String("op", op), slog.Int("status", se.Status)}
	if se.Code != "" {
		attrs = append(attrs, slog.String("code", se.Code))
	}
	c.logger().LogAttrs(ctx, slog.LevelWarn, "vendor_api_error", attrs...)
	return se
}

func codexStatusCode(body []byte) string {
	var fields, nested map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil {
		return ""
	}
	// Codex can place the code at the top level or under the error object.
	_ = json.Unmarshal(fields["error"], &nested)
	for _, rawCode := range []json.RawMessage{fields["code"], nested["code"]} {
		var code string
		if json.Unmarshal(rawCode, &code) == nil && code == codexInvalidAPIKey {
			return codexInvalidAPIKey
		}
	}
	return ""
}

// Do sends one JSON request. A non-nil out requires a JSON document in a
// 2xx response. A nil out ignores the body. op names the operation in errors
// and logs (for example "claim") and never contains IDs or credentials.
// A non-2xx answer returns a *StatusError.
func (c *Client) Do(ctx context.Context, op, method, path string, query url.Values, body, out any) error {
	timeout := c.CallTimeout
	if _, ok := ctx.Deadline(); !ok && timeout == 0 {
		timeout = DefaultCallTimeout
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	req, err := c.newRequest(ctx, method, path, query, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if err := api.CheckTeardown(ctx); err != nil {
		return err
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", c.Vendor, op, redact(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return c.statusError(ctx, op, resp)
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBody))
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return fmt.Errorf("%s %s: read response: %w", c.Vendor, op, err)
	}
	if len(b) > maxBody {
		return fmt.Errorf("%s %s: response larger than %d bytes", c.Vendor, op, maxBody)
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return fmt.Errorf("%s %s: decode response: empty body", c.Vendor, op)
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("%s %s: decode response: %w", c.Vendor, op, err)
	}
	return nil
}

// redact drops the URL of a transport error, because a URL can carry query
// values.
func redact(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// Event is one Server-Sent Event.
type Event struct {
	// ID is the `id:` field of the event (the resume cursor), or empty.
	ID string
	// Name is the `event:` field, or "message".
	Name string
	// Data is the `data:` lines joined with newlines.
	Data []byte
}

// Stream opens an event stream with GET and calls fn for each event until
// the stream ends (nil), ctx ends (ctx.Err()), fn returns an error (that
// error) or the connection fails. A non-2xx answer returns a *StatusError.
// A 2xx answer must have a text/event-stream media type.
// header adds request headers, for example Last-Event-ID.
func (c *Client) Stream(ctx context.Context, op, path string, query url.Values, header http.Header, fn func(Event) error) error {
	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := c.newRequest(reqCtx, http.MethodGet, path, query, nil)
	if err != nil {
		return err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%s %s: %w", c.Vendor, op, redact(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		timeout := c.StreamErrorBodyTimeout
		if timeout == 0 {
			timeout = DefaultCallTimeout
		}
		// Cancel the HTTP request to interrupt a blocked response-body read.
		timer := time.AfterFunc(timeout, cancel)
		defer timer.Stop()
		return c.statusError(ctx, op, resp)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || mediaType != "text/event-stream" {
		return fmt.Errorf("%s %s: expected Content-Type text/event-stream", c.Vendor, op)
	}
	err = ReadEvents(resp.Body, func(event Event) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := fn(event); err != nil {
			return callbackError{err: err}
		}
		return ctx.Err()
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		// A callback error is the caller's own error: keep its whole chain,
		// because redact would unwrap a *url.Error the callback returned.
		var cbErr callbackError
		if errors.As(err, &cbErr) {
			return fmt.Errorf("%s %s: %w", c.Vendor, op, cbErr.err)
		}
		return fmt.Errorf("%s %s: %w", c.Vendor, op, redact(err))
	}
	return nil
}

// callbackError marks an error that the Stream callback returned, so that
// Stream can tell it from a connection or response-body error and skip URL
// redaction for it.
type callbackError struct {
	err error
}

func (e callbackError) Error() string { return e.err.Error() }

func (e callbackError) Unwrap() error { return e.err }

// decodeUTF8 decodes b as the WHATWG UTF-8 decoder does: each maximal
// ill-formed subsequence becomes one U+FFFD. Valid input is returned as is.
func decodeUTF8(b []byte) []byte {
	if utf8.Valid(b) {
		return b
	}
	out := make([]byte, 0, len(b)+8)
	for i := 0; i < len(b); {
		c := b[i]
		if c < utf8.RuneSelf {
			out = append(out, c)
			i++
			continue
		}
		// Valid range of the second byte and the total sequence length.
		lo, hi, need := byte(0x80), byte(0xBF), 0
		switch {
		case c >= 0xC2 && c <= 0xDF:
			need = 1
		case c >= 0xE0 && c <= 0xEF:
			need = 2
			if c == 0xE0 {
				lo = 0xA0
			} else if c == 0xED {
				hi = 0x9F
			}
		case c >= 0xF0 && c <= 0xF4:
			need = 3
			if c == 0xF0 {
				lo = 0x90
			} else if c == 0xF4 {
				hi = 0x8F
			}
		}
		if need == 0 {
			out = append(out, "\uFFFD"...)
			i++
			continue
		}
		j := i + 1
		for k := 0; k < need && j < len(b); k++ {
			if b[j] < lo || b[j] > hi {
				break
			}
			lo, hi = 0x80, 0xBF
			j++
		}
		if j-i == need+1 {
			out = append(out, b[i:j]...)
		} else {
			out = append(out, "\uFFFD"...)
		}
		i = j
	}
	return out
}

// ReadEvents parses a text/event-stream body and calls fn for each event,
// following the WHATWG event stream rules. It skips one leading UTF-8 BOM
// and accepts LF, CRLF, and CR line endings. Comment lines start with `:`.
// A blank line dispatches an event with data, joining its `data:` lines with `\n`.
// A payload above maxEventData ends the stream with an error before dispatch.
func ReadEvents(r io.Reader, fn func(Event) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), maxEventLine)
	sc.Split(splitEventLines())
	var ev Event
	data := []byte{}
	hasData := false
	firstLine := true
	for sc.Scan() {
		line := sc.Bytes()
		if firstLine {
			line = bytes.TrimPrefix(line, []byte("\uFEFF"))
			firstLine = false
		}
		// Decode before field parsing so every field is valid UTF-8. CR, LF
		// and ':' are ASCII and never part of a multibyte sequence, so the
		// framing is unaffected.
		line = decodeUTF8(line)
		if len(line) == 0 {
			if hasData {
				ev.Data = data
				if ev.Name == "" {
					ev.Name = "message"
				}
				if err := fn(ev); err != nil {
					return err
				}
			}
			ev, data, hasData = Event{ID: ev.ID}, []byte{}, false
			continue
		}
		if line[0] == ':' {
			continue
		}
		field, value, _ := bytes.Cut(line, []byte(":"))
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(field) {
		case "event":
			ev.Name = string(value)
		case "data":
			size := len(data) + len(value)
			if hasData {
				size++ // Include the newline between data lines.
			}
			if size > maxEventData {
				return fmt.Errorf("event stream payload exceeds %d bytes", maxEventData)
			}
			if hasData {
				data = append(data, '\n')
			}
			data = append(data, value...)
			hasData = true
		case "id":
			if !bytes.ContainsRune(value, 0) {
				ev.ID = string(value)
			}
		}
	}
	return sc.Err()
}

func splitEventLines() bufio.SplitFunc {
	skipLF := false
	return func(data []byte, atEOF bool) (int, []byte, error) {
		start := 0
		if skipLF && len(data) > 0 {
			skipLF = false
			if data[0] == '\n' {
				start = 1
			}
		}
		line := data[start:]
		if end := bytes.IndexAny(line, "\r\n"); end >= 0 {
			// Emit the line at CR so a blank line can dispatch before the next read.
			// Consume a following LF on the next split, even across reads.
			skipLF = line[end] == '\r'
			return start + end + 1, line[:end], nil
		}
		if atEOF && len(line) > 0 {
			return len(data), line, nil
		}
		return start, nil, nil
	}
}
