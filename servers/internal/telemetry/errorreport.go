// SPDX-License-Identifier: FSL-1.1-ALv2

package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/getsentry/sentry-go"
)

// reportAttributesContext is the event context that holds the attributes of
// the log record.
const reportAttributesContext = "log_attributes"

// errReportRejected stands for an error report that GlitchTip did not accept.
// The response body stays out of the failure record.
var errReportRejected = errors.New("error report rejected")

// maxReportRequests is the number of requests that the default redirect policy
// of net/http makes for one delivery: it refuses to follow the answer to the
// tenth one (defaultCheckRedirect).
const maxReportRequests = 10

// errDeliveryAborted is the cancel cause of the delivery context when a
// shutdown gives up before the queued reports are sent.
var errDeliveryAborted = errors.New("error report delivery aborted")

// errorReporter is the state that the report handler, all its clones and the
// report transport share.
type errorReporter struct {
	client *sentry.Client
	// mu orders the captures against the start of the shutdown. A capture
	// holds it for reading, so that each report is either in the queue before
	// the flush starts or dropped.
	mu      sync.RWMutex
	stopped bool
	// delivery is the lifetime of the report requests. When it is done, the
	// transport cancels the request in flight and sends no other one.
	delivery    context.Context
	endDelivery context.CancelCauseFunc
	closeOnce   sync.Once
	closed      chan struct{}
	// sent records that a shutdown call flushed the queued reports. The client
	// cannot flush after it closed, so a later or overlapping call relies on it.
	sent atomic.Bool
}

// newErrorReporter creates the Sentry SDK client that sends error reports to
// the GlitchTip project of dsn. The SDK reads SENTRY_ENVIRONMENT and
// SENTRY_RELEASE itself. Delivery failures go to failureLogger, which writes
// to standard output only, so a failed report cannot cause another report.
func newErrorReporter(dsn string, failureLogger *slog.Logger) (*errorReporter, error) {
	delivery, endDelivery := context.WithCancelCause(context.Background())
	client, err := sentry.NewClient(sentry.ClientOptions{
		Dsn:           dsn,
		HTTPTransport: &reportTransport{base: http.DefaultTransport, delivery: delivery, failureLogger: failureLogger},
	})
	if err != nil {
		endDelivery(nil)
		// The SDK error can contain the DSN. Keep it out of the startup error.
		return nil, errors.New(EnvSentryDSN + " is not a valid DSN")
	}
	return &errorReporter{client: client, delivery: delivery, endDelivery: endDelivery, closed: make(chan struct{})}, nil
}

// capture queues event for delivery, unless the shutdown has started.
func (r *errorReporter) capture(event *sentry.Event) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if !r.stopped {
		r.client.CaptureEvent(event, nil, nil)
	}
}

// shutdown stops the captures, sends the queued error reports and stops the
// client. It returns when ctx is done at the latest, and no report request
// starts after it returns. When ctx is done before the reports are sent, it
// cancels the request in flight and drops the queued reports, also for another
// shutdown call that still waits.
//
// It stops the client even when the flush fails, so that the SDK releases its
// scheduler and transport workers. Client.Close can take longer than ctx: it
// flushes the queue again and waits for the scheduler, each for up to five
// seconds (sentry-go v0.50.0). It therefore runs once, in a goroutine that
// keeps going after ctx is done, for at most the SDK's own bound.
//
// A call after an earlier or overlapping one that sent the reports returns nil,
// unless its own ctx is done or the delivery was aborted.
func (r *errorReporter) shutdown(ctx context.Context) error {
	r.mu.Lock()
	r.stopped = true
	r.mu.Unlock()
	defer r.endDelivery(nil)
	flushed := r.client.FlushWithContext(ctx)
	// A flush also fails when an earlier call already closed the client. That
	// does not abort the delivery, so check ctx. End the delivery before
	// Close, so that Close does not wait for a request that gets no answer.
	if !flushed && ctx.Err() != nil {
		r.endDelivery(errDeliveryAborted)
	}
	// Record the success before Close starts, so that a call whose flush fails
	// because of Close sees it.
	if flushed {
		r.sent.Store(true)
	}
	r.closeOnce.Do(func() {
		go func() {
			defer close(r.closed)
			r.client.Close()
		}()
	})
	aborted := func() bool { return errors.Is(context.Cause(r.delivery), errDeliveryAborted) }
	select {
	case <-r.closed:
		if (flushed || r.sent.Load() && ctx.Err() == nil) && !aborted() {
			return nil
		}
	case <-ctx.Done():
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Another call aborted the delivery of the reports that this call waited
	// for.
	if aborted() {
		return context.Canceled
	}
	return context.DeadlineExceeded
}

// reportTransport ends the report requests with the delivery context and
// records failed deliveries of error reports at error level on standard output.
// A delivery fails when a request gets no response, or when its final response
// does not have a 2xx status, which is the status that the SDK accepts.
type reportTransport struct {
	base          http.RoundTripper
	delivery      context.Context
	failureLogger *slog.Logger
}

func (rt *reportTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := rt.delivery.Err(); err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		logFailure(rt.failureLogger, "telemetry_export_failed", err)
		return nil, err
	}
	// The request keeps the deadline that the SDK gave it and also ends with
	// the delivery context. This lasts until the response body is closed,
	// because the SDK reads the body after RoundTrip returns.
	ctx, cancel := context.WithCancel(req.Context())
	stop := context.AfterFunc(rt.delivery, cancel)
	release := func() {
		stop()
		cancel()
	}
	resp, err := rt.base.RoundTrip(req.WithContext(ctx))
	if err != nil {
		release()
		// Every error of the base transport means that no response arrived.
		// The HTTP client wraps it in a url.Error only after this return, so
		// classifyFailure cannot see that it is a transport failure.
		class := classifyFailure(err)
		if class == failureUnclassified {
			class = failureTransport
		}
		logFailureClass(rt.failureLogger, "telemetry_export_failed", class)
		return nil, err
	}
	if (resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices) && !followsRedirect(req, resp) {
		logFailure(rt.failureLogger, "telemetry_export_failed", errReportRejected)
	}
	resp.Body = &reportBody{ReadCloser: resp.Body, release: release}
	return resp, nil
}

// followsRedirect reports whether the HTTP client of the SDK sends another
// request after it gets resp for req, so that resp is not the final response of
// the delivery.
//
// Workaround: a RoundTripper does not learn what the client does with a
// response, and the SDK (sentry-go v0.50.0) reports a rejected delivery only to
// its debug log. This repeats the rules of net/http (redirectBehavior and
// Client.do) for the client that the SDK creates, which has no CheckRedirect.
// Remove it when the SDK tells the application about the outcome of a delivery.
func followsRedirect(req *http.Request, resp *http.Response) bool {
	// The client sets Response on each request that follows a redirect.
	first, requests := req, 1
	for first.Response != nil && first.Response.Request != nil {
		first, requests = first.Response.Request, requests+1
	}
	switch resp.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther:
	case http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		// These statuses send the body again, which needs GetBody.
		if first.GetBody == nil && first.Body != nil && first.Body != http.NoBody {
			return false
		}
	default:
		return false
	}
	location := resp.Header.Get("Location")
	if location == "" {
		return false
	}
	if _, err := req.URL.Parse(location); err != nil {
		return false
	}
	return requests < maxReportRequests
}

// reportBody releases the context of a report request when the response body
// is closed.
type reportBody struct {
	io.ReadCloser
	release func()
}

func (b *reportBody) Close() error {
	defer b.release()
	return b.ReadCloser.Close()
}

// errorReportHandler sends each log record at error level or above as one
// event to GlitchTip. The event message is the record message, which is the
// event name in the servers' structured logs, and events with the same
// message are grouped into one issue (see reportFingerprint). The record attributes go to the
// log_attributes event context. The first attribute that holds an error also
// becomes the event exception; attributes bound with WithAttrs come before the
// attributes of the record, as in the JSON output. The context is one flat map:
// the key of an attribute is its path (see pathEscaper), and the value has the
// JSON form of the standard output record (see reportValue).
type errorReportHandler struct {
	reporter *errorReporter
	logger   string
	level    slog.Leveler
	attrs    map[string]any
	// err is the first error of the attributes bound with WithAttrs.
	err    error
	prefix string
}

func newErrorReportHandler(reporter *errorReporter, logger string, level slog.Leveler) *errorReportHandler {
	return &errorReportHandler{reporter: reporter, logger: logger, level: level, attrs: map[string]any{}}
}

func (h *errorReportHandler) Enabled(_ context.Context, l slog.Level) bool {
	return l >= slog.LevelError && l >= h.level.Level()
}

func (h *errorReportHandler) Handle(_ context.Context, r slog.Record) error {
	attrs := make(map[string]any, len(h.attrs)+r.NumAttrs())
	for k, v := range h.attrs {
		attrs[k] = v
	}
	exception := h.err
	r.Attrs(func(a slog.Attr) bool {
		if err := collectAttr(attrs, h.prefix, a); err != nil && exception == nil {
			exception = err
		}
		return true
	})

	event := sentry.NewEvent()
	event.Level = sentry.LevelError
	if r.Level > slog.LevelError {
		event.Level = sentry.LevelFatal
	}
	event.Message = r.Message
	event.Logger = h.logger
	event.Fingerprint = []string{reportFingerprint(r.Message)}
	if !r.Time.IsZero() {
		event.Timestamp = r.Time
	}
	if len(attrs) > 0 {
		event.Contexts[reportAttributesContext] = attrs
	}
	if exception != nil {
		setReportException(event, exception, h.reporter.client.Options().MaxErrorDepth)
	}
	h.reporter.capture(event)
	return nil
}

// setReportException sets err as the exception of event. The Sentry SDK calls
// the Error method of err and of every error that err wraps, without a
// recover. An Error method that panics, such as one that dereferences a nil
// receiver, must not reach the caller of the logger, so the exception falls
// back to the text that standard output writes for the same value: "<nil>" for
// a nil pointer, or "!PANIC: " and the panic value. The fallback loses the
// error type of the exception, which the SDK cannot read without calling the
// method. SetException sets the exception only after it has converted the whole
// chain, so a panic leaves the event without a partial exception.
func setReportException(event *sentry.Event, err error, maxDepth int) {
	defer func() {
		if recover() != nil {
			text, _ := reportValue(slog.AnyValue(err)).(string)
			event.SetException(errors.New(text), maxDepth)
		}
	}()
	event.SetException(err, maxDepth)
}

func (h *errorReportHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	next := h.clone()
	for _, a := range attrs {
		if err := collectAttr(next.attrs, next.prefix, a); err != nil && next.err == nil {
			next.err = err
		}
	}
	return next
}

func (h *errorReportHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	next := h.clone()
	next.prefix = h.prefix + pathEscaper.Replace(name) + "."
	return next
}

func (h *errorReportHandler) clone() *errorReportHandler {
	attrs := make(map[string]any, len(h.attrs))
	for k, v := range h.attrs {
		attrs[k] = v
	}
	return &errorReportHandler{reporter: h.reporter, logger: h.logger, level: h.level, attrs: attrs, err: h.err, prefix: h.prefix}
}

// networkAddress matches an IPv4 or bracketed IPv6 address with a port, such
// as the remote address in the net/http server error log. The IPv6 form
// accepts an optional zone after a percent sign (for example "eth0" in
// "[fe80::1%eth0]:51234"), which net.TCPAddr.String writes for a scoped
// address. The zone runs up to the closing bracket.
var networkAddress = regexp.MustCompile(`(\[[0-9A-Fa-f:.]+(%[^\]]+)?\]|\b\d{1,3}(\.\d{1,3}){3}):\d+`)

// reportFingerprint returns the grouping key of a record message. The
// structured records of the servers use a fixed event name as the message.
// The server error log of net/http writes free text instead: a recovered
// handler panic is "http: panic serving <remote address>: <panic value>"
// followed by a stack dump with goroutine IDs. Only the first line counts,
// with each address and port replaced by "<addr>", so the same failure from
// different connections stays one issue. The event message keeps the full
// text.
func reportFingerprint(message string) string {
	first, _, _ := strings.Cut(message, "\n")
	return networkAddress.ReplaceAllString(first, "<addr>")
}

// pathEscaper writes one attribute or group name as a part of a path. A dot
// separates the parts, so a dot inside a name gets a backslash before it, and so
// does a backslash. Different lists of names therefore give different paths, and
// a name without these two characters stays as it is.
var pathEscaper = strings.NewReplacer(`\`, `\\`, `.`, `\.`)

// collectAttr adds a to attrs under its dotted group path and returns the
// first error that a or its group members hold.
func collectAttr(attrs map[string]any, prefix string, a slog.Attr) error {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return nil
	}
	if a.Value.Kind() == slog.KindGroup {
		groupPrefix := prefix
		if a.Key != "" {
			groupPrefix = prefix + pathEscaper.Replace(a.Key) + "."
		}
		var first error
		for _, member := range a.Value.Group() {
			if err := collectAttr(attrs, groupPrefix, member); err != nil && first == nil {
				first = err
			}
		}
		return first
	}
	attrs[prefix+pathEscaper.Replace(a.Key)] = reportValue(a.Value)
	if a.Value.Kind() == slog.KindAny {
		if err, ok := a.Value.Any().(error); ok {
			return err
		}
	}
	return nil
}

// reportValue returns v in the form that the JSON handler of standard output
// writes (appendJSONValue in log/slog), so that one record reads the same in
// both places. An error value is always its text, also when it can encode
// itself as JSON. v must be resolved and must not be a group.
func reportValue(v slog.Value) (value any) {
	// The JSON handler turns a panic of an encoding method into a string, so
	// the report must not let it reach the caller of the logger.
	defer func() {
		if r := recover(); r != nil {
			if p := reflect.ValueOf(v.Any()); p.Kind() == reflect.Pointer && p.IsNil() {
				value = "<nil>"
				return
			}
			value = fmt.Sprintf("!PANIC: %v", r)
		}
	}()
	switch v.Kind() {
	case slog.KindString:
		return v.String()
	case slog.KindInt64:
		return v.Int64()
	case slog.KindUint64:
		return v.Uint64()
	case slog.KindFloat64:
		return reportJSON(v.Float64())
	case slog.KindBool:
		return v.Bool()
	case slog.KindDuration:
		return int64(v.Duration())
	case slog.KindTime:
		t := v.Time()
		if y := t.Year(); y < 0 || y >= 10000 {
			return reportEncodingError(errors.New("time.Time year outside of range [0,9999]"))
		}
		return t.Format(time.RFC3339Nano)
	case slog.KindAny:
		// Call Error directly: fmt would turn a panic of the method into
		// "%!v(PANIC=...)", while the deferred recover above gives the text of
		// standard output.
		if err, ok := v.Any().(error); ok {
			return err.Error()
		}
		return reportJSON(v.Any())
	default:
		return v.String()
	}
}

// reportJSON encodes x as the JSON handler of standard output does, without
// HTML escaping. A value without a JSON form, such as NaN, becomes the same
// string that standard output gets. The Sentry SDK drops the complete context
// when it cannot encode one value in it, so each value is encoded here alone.
func reportJSON(x any) any {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(x); err != nil {
		return reportEncodingError(err)
	}
	return json.RawMessage(bytes.TrimSuffix(buf.Bytes(), []byte("\n")))
}

// reportEncodingError is the value that the JSON handler writes in place of an
// attribute that it cannot encode.
func reportEncodingError(err error) string {
	return fmt.Sprintf("!ERROR:%v", err)
}
