// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/relay"
)

// UsageRecorder records billable usage of an organization. billing.Metering
// implements it.
type UsageRecorder interface {
	Add(orgID string, meter ownsandv1.BillingMeter, at time.Time, quantity int64)
}

// ErrUsageDrainIncomplete is returned by DrainUsage when producers that can
// still record usage did not end before the context ended.
var ErrUsageDrainIncomplete = errors.New("api: requests that record usage did not finish")

// usageGate counts requests and relay frames that can still record usage.
// Each producer enters before it can record and leaves when its work ends.
// Waiting for zero orders the final flush after all usage is recorded.
// The zero value is ready to use.
type usageGate struct {
	mu      sync.Mutex
	n       int
	waiters []chan struct{}
}

// enter registers one producer and returns the function that ends it.
func (g *usageGate) enter() (leave func()) {
	g.mu.Lock()
	g.n++
	g.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			defer g.mu.Unlock()
			g.n--
			if g.n == 0 {
				for _, w := range g.waiters {
					close(w)
				}
				g.waiters = nil
			}
		})
	}
}

// wait blocks until no producer is registered or ctx ends. It returns the
// number of producers that are still registered.
func (g *usageGate) wait(ctx context.Context) int {
	g.mu.Lock()
	if g.n == 0 {
		g.mu.Unlock()
		return 0
	}
	w := make(chan struct{})
	g.waiters = append(g.waiters, w)
	g.mu.Unlock()
	select {
	case <-w:
		return 0
	case <-ctx.Done():
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.n
	}
}

// enterUsage registers a producer that can record usage. The returned
// function ends it and is safe to call more than once. Without metering it
// registers nothing.
func (s *Service) enterUsage() (leave func()) {
	if s.Usage == nil {
		return func() {}
	}
	return s.usageWriters.enter()
}

// enterBilledRPC registers an RPC of a billed class. An RPC that is never
// billed (such as the long-lived agent channel) records no usage, so it
// does not hold the shutdown drain.
func (s *Service) enterBilledRPC(procedure string) (leave func()) {
	if _, billed := billing.ClassifyRPC(procedure).Meter(); !billed {
		return func() {}
	}
	return s.enterUsage()
}

// DrainUsage waits until every usage producer ends or ctx ends. It returns
// ErrUsageDrainIncomplete with the number of producers still running when
// ctx ends first.
// Call it after the HTTP server stopped accepting requests and before the
// final usage flush.
func (s *Service) DrainUsage(ctx context.Context) error {
	if left := s.usageWriters.wait(ctx); left > 0 {
		return fmt.Errorf("%w: %d still running", ErrUsageDrainIncomplete, left)
	}
	return nil
}

// recordUsage records usage when metering is wired.
func (s *Service) recordUsage(orgID string, meter ownsandv1.BillingMeter, quantity int64) {
	if s.Usage != nil {
		s.Usage.Add(orgID, meter, s.now(), quantity)
	}
}

// recordRelayEgress records relay egress bytes in the shared new-organization
// egress tracker before forwarding them to s.Usage, preserving the tracker's
// invariant that local writes are reflected in recorded before Usage.Add.
func (s *Service) recordRelayEgress(orgID string, quantity int64) {
	s.recordRelayEgressAt(orgID, s.now(), quantity)
}

func (s *Service) recordRelayEgressAt(orgID string, at time.Time, quantity int64) {
	s.relayEgress.recordIfTracked(orgID, at, quantity)
	if s.Usage != nil {
		s.Usage.Add(orgID, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, at, quantity)
	}
}

// meterInterceptor counts each billed RPC that ends with an OK status once
// for its organization, in the class of the billing classification. It runs
// inside the logging interceptor, whose RPC fields carry the principal that
// authentication stored and the organization that the handler authorized,
// and outside the authentication interceptor, so a call that fails
// authentication, authorization, validation or any later step returns an
// error and is never counted.
//
// A relay server stream that rotated without a terminal event gets its final
// result here, after the handler cleanup (see relayRotation).
//
// A server-streaming relay RPC over the Connect protocol is counted later,
// when the response writer wrote the OK end-of-stream envelope: Connect
// writes that final status after the interceptors return, and a failed write
// must not leave a count (see relayEgress.deferCall).
type meterInterceptor struct{ s *Service }

// relayRotation carries a relay server stream that rotated without a terminal
// event from serveStream to the meter interceptor. The handler decides on an
// OK result before it closes the stream, and the caller can leave during that
// cleanup. The interceptor therefore takes the final result after the handler
// returned, and counts the call and writes the relay_rpc record with that one
// result. The interceptors and the handler of a call run on one goroutine, so
// it needs no lock.
type relayRotation struct {
	// logCall writes the relay_rpc record. serveStream sets it, only for such
	// a rotation, instead of writing the record itself.
	logCall func(err error)
}

type relayRotationKey struct{}

func relayRotationFrom(ctx context.Context) *relayRotation {
	rotation, _ := ctx.Value(relayRotationKey{}).(*relayRotation)
	return rotation
}

// usageCall is a billed call that is eligible to count once it ends with an
// OK status.
type usageCall struct {
	orgID string
	meter ownsandv1.BillingMeter
}

// eligible reports whether a finished RPC counts, and for which organization
// and meter. It logs the configuration problems that make a billed RPC
// uncountable.
func (m *meterInterceptor) eligible(ctx context.Context, procedure string, err error) (usageCall, bool) {
	if err != nil || m.s.Usage == nil {
		return usageCall{}, false
	}
	class := billing.ClassifyRPC(procedure)
	meter, billed := class.Meter()
	if !billed {
		if class == billing.RPCClassUnclassified {
			m.s.Logger.ErrorContext(ctx, "billing_rpc_unclassified", slog.String("procedure", procedure))
		}
		return usageCall{}, false
	}
	info := rpcInfoFrom(ctx)
	if info == nil {
		return usageCall{}, false
	}
	info.mu.Lock()
	p, orgID := info.principal, info.organizationID
	info.mu.Unlock()
	// Only calls that a Logto access token or an API key authenticated are
	// billed; Enroll is authenticated by its enrollment token instead.
	if !p.IsUser() && !p.IsAPIKey() && procedure != ownsandv1connect.AgentServiceEnrollProcedure {
		return usageCall{}, false
	}
	if orgID == "" {
		m.s.Logger.ErrorContext(ctx, "billing_rpc_without_organization", slog.String("procedure", procedure))
		return usageCall{}, false
	}
	return usageCall{orgID: orgID, meter: meter}, true
}

// meter counts a finished RPC.
func (m *meterInterceptor) meter(ctx context.Context, procedure string, err error) {
	if call, ok := m.eligible(ctx, procedure, err); ok {
		m.s.recordUsage(call.orgID, call.meter, 1)
	}
}

func (m *meterInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		leave := m.s.enterBilledRPC(req.Spec().Procedure)
		defer leave()
		resp, err := next(ctx, req)
		m.meter(ctx, req.Spec().Procedure, err)
		return resp, err
	}
}

func (m *meterInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (m *meterInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		leave := m.s.enterBilledRPC(conn.Spec().Procedure)
		defer leave()
		rotation := &relayRotation{}
		err := next(context.WithValue(ctx, relayRotationKey{}, rotation), conn)
		if rotation.logCall != nil {
			// The caller never received a final event, so a caller that left
			// by now did not get an OK call.
			if err == nil {
				err = ctx.Err()
			}
			// The record is written after the count, so that the log write
			// does not delay the count.
			defer rotation.logCall(err)
		}
		if err == nil && deferStatusWriteCount(ctx, conn) {
			// The call counts when the end-of-stream envelope is written.
			if call, ok := m.eligible(ctx, conn.Spec().Procedure, nil); ok {
				relayEgressFrom(ctx).deferCall(call)
			}
			return nil
		}
		m.meter(ctx, conn.Spec().Procedure, err)
		return err
	}
}

// errEgressQuotaExceeded is returned by egressWriter.Write when writing the
// next streaming envelope would exceed a new organization's shared UTC-day
// relay egress quota. Writing stops before any byte of that envelope reaches
// the underlying ResponseWriter so Connect can still write a clean
// resource_exhausted end-of-stream envelope after the handler returns.
var errEgressQuotaExceeded = errors.New("relay egress quota exceeded")

type relayEgressQuotaExceededInfo struct {
	streamBytes int64
	frameBytes  int64
	usedBytes   int64
	limitBytes  int64
}

// relayEgress counts the response bytes of one relay RPC toward the caller
// once the handler has matched the request to its grant (startRelayEgress).
// It also holds the call count of a server stream until the response writer
// wrote the OK end-of-stream envelope, and enforces new-organization daily
// relay egress quotas against actual encoded wire bytes while streaming.
type relayEgress struct {
	s   *Service
	org atomic.Pointer[string]

	mu sync.Mutex
	// call is the eligible call that waits for the end-of-stream envelope.
	call *usageCall
	// stream follows the envelope boundaries of the bytes that the Connect
	// handler wrote.
	stream connectEnvelopeScanner

	// quotaBudget and quotaActive enable wire-byte quota enforcement during
	// serveStream sends (accepted events, keepalives, and payload frames) and
	// are disarmed before Connect writes the end-of-stream status envelope.
	quotaBudget     *relayEgressBudget
	quotaActive     bool
	quotaReserveDay time.Time
	quotaReserved   int64
	quotaWritten    int64
	quotaExceeded   *relayEgressQuotaExceededInfo
}

type relayEgressKey struct{}

func relayEgressFrom(ctx context.Context) *relayEgress {
	meter, _ := ctx.Value(relayEgressKey{}).(*relayEgress)
	return meter
}

// armQuota enables wire-byte egress quota enforcement on this stream for the
// duration of serveStream.
func (r *relayEgress) armQuota(budget *relayEgressBudget) {
	if r == nil || budget == nil {
		return
	}
	r.mu.Lock()
	r.quotaBudget = budget
	r.quotaActive = true
	r.mu.Unlock()
}

// disarmQuota disables wire-byte quota enforcement so Connect's final
// end-of-stream status envelope is always written cleanly, and releases any
// unreleased in-flight reservation.
func (r *relayEgress) disarmQuota() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.quotaActive = false
	budget := r.quotaBudget
	day := r.quotaReserveDay
	rem := r.quotaReserved
	r.quotaReserved = 0
	r.quotaReserveDay = time.Time{}
	r.mu.Unlock()
	if budget != nil && rem > 0 {
		budget.release(day, rem)
	}
}

func (r *relayEgress) releaseQuotaReservation() {
	r.mu.Lock()
	budget := r.quotaBudget
	day := r.quotaReserveDay
	rem := r.quotaReserved
	r.quotaReserved = 0
	r.quotaReserveDay = time.Time{}
	r.mu.Unlock()
	if budget != nil && rem > 0 {
		budget.release(day, rem)
	}
}

func (r *relayEgress) takeQuotaExceeded() (relayEgressQuotaExceededInfo, bool) {
	if r == nil {
		return relayEgressQuotaExceededInfo{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.quotaExceeded == nil {
		return relayEgressQuotaExceededInfo{}, false
	}
	info := *r.quotaExceeded
	r.quotaExceeded = nil
	return info, true
}

// connectEnvelopePrefixLen is the five-byte prefix (one flag byte and a
// four-byte big-endian length) of each Connect, gRPC, and gRPC-Web envelope.
const connectEnvelopePrefixLen = 5

// connectEndStreamFlag is the envelope flag of the Connect end-of-stream
// message. Connect writes each envelope as a five-byte prefix (one flag byte
// and a four-byte big-endian length) followed by the message bytes.
const connectEndStreamFlag = 0b00000010

// connectEnvelopeScanner finds the end of each Connect envelope in the bytes
// that the response writer accepted. The zero value is ready to use.
type connectEnvelopeScanner struct {
	prefix    [5]byte
	prefixLen int
	remaining uint32
	endStream bool
}

// scan consumes bytes that the writer accepted and reports whether they
// completed an end-of-stream envelope.
func (c *connectEnvelopeScanner) scan(p []byte) (endStreamDone bool) {
	for len(p) > 0 {
		if c.prefixLen < len(c.prefix) {
			k := copy(c.prefix[c.prefixLen:], p)
			c.prefixLen += k
			p = p[k:]
			if c.prefixLen < len(c.prefix) {
				break
			}
			c.endStream = c.prefix[0]&connectEndStreamFlag != 0
			c.remaining = binary.BigEndian.Uint32(c.prefix[1:])
		} else {
			k := uint32(len(p))
			if k > c.remaining {
				k = c.remaining
			}
			c.remaining -= k
			p = p[k:]
		}
		if c.prefixLen == len(c.prefix) && c.remaining == 0 {
			c.prefixLen = 0
			if c.endStream {
				endStreamDone = true
			}
			c.endStream = false
		}
	}
	return endStreamDone
}

// deferCall holds an eligible call whose handler ended with an OK status. The
// response writer counts it when it wrote the complete end-of-stream envelope
// without an error, in the window of that time.
func (r *relayEgress) deferCall(call usageCall) {
	r.mu.Lock()
	r.call = &call
	r.mu.Unlock()
}

// wrote follows one response write. A write that returned an error never
// completes the end-of-stream envelope, even when it wrote some bytes; those
// bytes still count as egress.
func (r *relayEgress) wrote(p []byte, n int, err error) {
	r.mu.Lock()
	done := r.stream.scan(p[:n])
	var call *usageCall
	if done && err == nil {
		call, r.call = r.call, nil
	}
	r.mu.Unlock()
	if call != nil {
		r.s.recordUsage(call.orgID, call.meter, 1)
	}
}

// unresolved returns the call that never saw a complete end-of-stream
// envelope and clears it.
func (r *relayEgress) unresolved() *usageCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	call := r.call
	r.call = nil
	return call
}

// deferStatusWriteCount reports whether the call counts at the end-of-stream
// write: a server stream of the relay handler that uses the Connect protocol.
// The gRPC protocols and unary RPCs keep counting at the handler result.
func deferStatusWriteCount(ctx context.Context, conn connect.StreamingHandlerConn) bool {
	if relayEgressFrom(ctx) == nil || conn.Spec().StreamType != connect.StreamTypeServer {
		return false
	}
	return strings.HasPrefix(conn.RequestHeader().Get("Content-Type"), "application/connect+")
}

// egressWriter counts the bytes that the Connect handler writes to the
// response body: every message with its envelope, including the end of
// stream message. The TLS and HTTP/2 framing that the HTTP server and the
// reverse proxy add is not visible here and is not counted.
type egressWriter struct {
	http.ResponseWriter
	meter *relayEgress
}

func (w *egressWriter) Write(p []byte) (int, error) {
	var orgID string
	if org := w.meter.org.Load(); org != nil {
		orgID = *org
	}
	if len(p) > 0 && orgID != "" {
		w.meter.mu.Lock()
		active := w.meter.quotaActive && w.meter.quotaBudget != nil
		budget := w.meter.quotaBudget
		alreadyReserved := w.meter.quotaReserved
		atEnvelopeBoundary := w.meter.stream.prefixLen == 0 && w.meter.stream.remaining == 0
		streamWritten := w.meter.quotaWritten
		w.meter.mu.Unlock()
		if active {
			var reserveNeed int64
			if alreadyReserved == 0 {
				if atEnvelopeBoundary && len(p) >= connectEnvelopePrefixLen {
					payloadLen := int64(binary.BigEndian.Uint32(p[1:connectEnvelopePrefixLen]))
					reserveNeed = max(int64(len(p)), connectEnvelopePrefixLen+payloadLen)
				} else {
					reserveNeed = int64(len(p))
				}
			} else if int64(len(p)) > alreadyReserved {
				reserveNeed = int64(len(p)) - alreadyReserved
			}
			if reserveNeed > 0 {
				dayStart, used, limit, ok := budget.reserve(reserveNeed)
				if !ok {
					w.meter.mu.Lock()
					w.meter.quotaExceeded = &relayEgressQuotaExceededInfo{
						streamBytes: streamWritten,
						frameBytes:  reserveNeed,
						usedBytes:   used,
						limitBytes:  limit,
					}
					w.meter.mu.Unlock()
					return 0, errEgressQuotaExceeded
				}
				w.meter.mu.Lock()
				if w.meter.quotaReserved == 0 {
					w.meter.quotaReserveDay = dayStart
				}
				w.meter.quotaReserved += reserveNeed
				w.meter.mu.Unlock()
			}
		}
	}
	n, err := w.ResponseWriter.Write(p)
	if n > 0 && orgID != "" {
		now := w.meter.s.now()
		w.meter.mu.Lock()
		w.meter.quotaWritten += int64(n)
		var budget *relayEgressBudget
		var rDay time.Time
		var consumed int64
		if w.meter.quotaReserved > 0 && w.meter.quotaBudget != nil {
			budget = w.meter.quotaBudget
			rDay = w.meter.quotaReserveDay
			consumed = min(int64(n), w.meter.quotaReserved)
			w.meter.quotaReserved -= consumed
			if w.meter.quotaReserved == 0 {
				w.meter.quotaReserveDay = time.Time{}
			}
		}
		w.meter.mu.Unlock()
		if budget != nil {
			budget.commit(rDay, consumed, now, int64(n))
			if w.meter.s.Usage != nil {
				w.meter.s.Usage.Add(orgID, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, now, int64(n))
			}
		} else {
			w.meter.s.recordRelayEgressAt(orgID, now, int64(n))
		}
	}
	if err != nil {
		w.meter.releaseQuotaReservation()
	}
	// Keep the call count after the byte count, so the bytes of the final
	// write are in the usage recorder first.
	w.meter.wrote(p, n, err)
	return n, err
}

// Flush keeps the server streams flushable; Connect requires it.
func (w *egressWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap gives http.ResponseController the underlying writer.
func (w *egressWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// MeterRelayEgress counts the relay egress toward the caller of each
// RelayService request. Wrap the RelayService handler with it.
func (p *DataPlane) MeterRelayEgress(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The egress writer records until the handler returns.
		leave := p.S.enterUsage()
		defer leave()
		meter := &relayEgress{s: p.S}
		ctx := context.WithValue(r.Context(), relayEgressKey{}, meter)
		next.ServeHTTP(&egressWriter{ResponseWriter: w, meter: meter}, r.WithContext(ctx))
		// Connect writes the end-of-stream envelope before ServeHTTP
		// returns, so a call that is still held here saw no complete OK
		// status write and does not count.
		if call := meter.unresolved(); call != nil {
			p.S.Logger.WarnContext(ctx, "billing_rpc_not_counted_status_write_incomplete",
				slog.String("procedure", r.URL.Path), slog.String("organization_id", call.orgID))
		}
	})
}

// startRelayEgress bills the response bytes that the relay writes toward the
// caller from now on to the organization of the relay grant. Exec,
// AttachExec and ReadFile call it after the request matched its grant.
func startRelayEgress(ctx context.Context, orgID string) {
	if meter := relayEgressFrom(ctx); meter != nil {
		meter.org.Store(&orgID)
	}
}

type agentWireWriterKey struct{}

// agentWireWriter measures writes while the relay writer sends a metered frame.
type agentWireWriter struct {
	http.ResponseWriter
	now    func() time.Time
	mu     sync.Mutex
	writes []relay.WireWrite
}

func (w *agentWireWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if n > 0 {
		w.mu.Lock()
		if w.writes != nil {
			w.writes = append(w.writes, relay.WireWrite{Bytes: int64(n), At: w.now()})
		}
		w.mu.Unlock()
	}
	return n, err
}

// meterWrites captures each write's time before any later flush. It reports
// the writes when the send settles, while the frame still holds its usage
// drain registration.
func (w *agentWireWriter) meterWrites(send func() error, onWritten func([]relay.WireWrite)) error {
	w.mu.Lock()
	w.writes = make([]relay.WireWrite, 0, 2) // Connect envelope and body.
	w.mu.Unlock()

	err := send()

	w.mu.Lock()
	writes := w.writes
	w.writes = nil
	w.mu.Unlock()
	if len(writes) > 0 {
		onWritten(writes)
	}
	return err
}

func (w *agentWireWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *agentWireWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
