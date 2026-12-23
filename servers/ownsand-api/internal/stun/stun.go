// SPDX-License-Identifier: FSL-1.1-ALv2

// Package stun answers STUN binding requests (RFC 8489) on UDP with the
// pion STUN library: the response carries the datagram's source address in
// XOR-MAPPED-ADDRESS. There is no TURN and no authentication. Responses are
// rate-limited per source address with a byte budget, because a response
// can be larger than its request and the source address can be spoofed.
// The owning contract is the STUN section of
// docs/servers-ownsand-api-foundation.md.
package stun

import (
	"context"
	"encoding/binary"
	"errors"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"

	pionstun "github.com/pion/stun/v3"

	"github.com/delinoio/mono/servers/internal/ratelimit"
)

// headerSize is the size of a STUN message header in bytes (RFC 8489 section 5).
const headerSize = 20

// maxDatagram is the largest UDP datagram the server accepts.
const maxDatagram = 1500

// statsInterval is how often the server logs aggregate counts.
const statsInterval = time.Minute

// Server is a STUN binding server.
type Server struct {
	Logger *slog.Logger
	// Limiter budgets response bytes per source IP.
	Limiter *ratelimit.Limiter

	// sendFailed counts responses whose write to the socket failed. Such a
	// request is counted in requests but not in responses.
	requests, responses, limited, invalid, sendFailed atomic.Int64

	// statsStopped, when set, is called when the stats logger exits (tests).
	statsStopped func()
	// statsJoinTimeout overrides statsJoinTimeout when positive (tests).
	statsJoinTimeout time.Duration
	// sendFailQueueSize overrides sendFailQueueSize when positive (tests).
	sendFailQueueSize int
	// enablePktinfo overrides enablePktinfo when set (tests).
	enablePktinfo pktinfoEnabler
}

// New returns a server whose responses to one source address stay within
// bytesPerSecond with a burst of burst bytes.
func New(logger *slog.Logger, bytesPerSecond, burst int) *Server {
	return &Server{Logger: logger, Limiter: ratelimit.New(float64(bytesPerSecond), burst, nil)}
}

// Respond returns a reply for a valid binding request from src and an error
// for an invalid datagram. A request with unknown comprehension-required
// attributes gets a 420 error response with UNKNOWN-ATTRIBUTES.
func Respond(datagram []byte, src *net.UDPAddr) ([]byte, error) {
	if !pionstun.IsMessage(datagram) {
		return nil, errors.New("not a STUN message")
	}
	// The length field excludes the header. Require the whole datagram to
	// match it because Pion accepts extra bytes after the declared message.
	if len(datagram) != headerSize+int(binary.BigEndian.Uint16(datagram[2:4])) {
		return nil, errors.New("STUN message length does not match datagram")
	}
	// RFC 8489 sections 5 and 6.3: the two most significant bits of a STUN
	// message are zero. pion normalizes them away while decoding, so check the
	// raw header byte here and discard the datagram.
	if datagram[0]&0xC0 != 0 {
		return nil, errors.New("reserved header bits set")
	}
	req := &pionstun.Message{Raw: append([]byte(nil), datagram...)}
	if err := req.Decode(); err != nil {
		return nil, err
	}
	if req.Type != pionstun.BindingRequest {
		return nil, errors.New("not a binding request")
	}
	for i, attr := range req.Attributes {
		if attr.Type != pionstun.AttrFingerprint {
			continue
		}
		// Requiring the fingerprint to be last also rejects duplicates.
		if i != len(req.Attributes)-1 {
			return nil, errors.New("fingerprint must be the final attribute")
		}
		// Pion decodes the declared message but leaves Raw sized to the
		// datagram. Its checker locates the fingerprint from the end of Raw.
		req.Raw = req.Raw[:headerSize+int(req.Length)]
		if err := pionstun.Fingerprint.Check(req); err != nil {
			return nil, err
		}
	}
	// RFC 8489 section 6.3.1: a request with comprehension-required
	// attributes that this server does not understand gets a 420 error
	// response that lists them. Unknown optional attributes are ignored.
	if unknown := unknownRequired(req); len(unknown) > 0 {
		resp, err := pionstun.Build(
			pionstun.NewTransactionIDSetter(req.TransactionID),
			pionstun.BindingError,
			pionstun.CodeUnknownAttribute,
			unknown,
			pionstun.Fingerprint,
		)
		if err != nil {
			return nil, err
		}
		return resp.Raw, nil
	}
	resp, err := pionstun.Build(
		pionstun.NewTransactionIDSetter(req.TransactionID),
		pionstun.BindingSuccess,
		&pionstun.XORMappedAddress{IP: src.IP, Port: src.Port},
		pionstun.Fingerprint,
	)
	if err != nil {
		return nil, err
	}
	return resp.Raw, nil
}

// knownRequired is the set of comprehension-required attribute types
// (below 0x8000) that RFC 8489 defines; the server treats these as
// understood. Every other required type makes the request unacceptable.
var knownRequired = map[pionstun.AttrType]struct{}{
	pionstun.AttrMappedAddress:          {},
	pionstun.AttrUsername:               {},
	pionstun.AttrMessageIntegrity:       {},
	pionstun.AttrErrorCode:              {},
	pionstun.AttrUnknownAttributes:      {},
	pionstun.AttrRealm:                  {},
	pionstun.AttrNonce:                  {},
	pionstun.AttrMessageIntegritySHA256: {},
	pionstun.AttrPasswordAlgorithm:      {},
	pionstun.AttrUserhash:               {},
	pionstun.AttrXORMappedAddress:       {},
}

// unknownRequired returns the distinct comprehension-required attribute
// types of req that the server does not understand, in request order.
// RFC 8489 section 9: attributes after MESSAGE-INTEGRITY are ignored, as are
// those after MESSAGE-INTEGRITY-SHA256 when MESSAGE-INTEGRITY is absent. The
// only exempt attributes (MESSAGE-INTEGRITY-SHA256 and FINGERPRINT) are
// understood types, so scanning stops at the boundary.
func unknownRequired(req *pionstun.Message) pionstun.UnknownAttributes {
	var unknown pionstun.UnknownAttributes
	seen := map[pionstun.AttrType]struct{}{}
	hasIntegrity := req.Contains(pionstun.AttrMessageIntegrity)
	for _, a := range req.Attributes {
		if a.Type == pionstun.AttrMessageIntegrity ||
			(a.Type == pionstun.AttrMessageIntegritySHA256 && !hasIntegrity) {
			break
		}
		if !a.Type.Required() {
			continue
		}
		if _, ok := knownRequired[a.Type]; ok {
			continue
		}
		if _, dup := seen[a.Type]; dup {
			continue
		}
		seen[a.Type] = struct{}{}
		unknown = append(unknown, a.Type)
	}
	return unknown
}

// statsJoinTimeout bounds how long Serve waits for its logging helpers (the
// stats logger, the send-failure logger and the packet-information warning)
// to exit after it cancels them. They call Server.Logger synchronously, so a
// stalled log sink would otherwise keep Serve from returning its result.
const statsJoinTimeout = 2 * time.Second

// sendFailQueueSize is the capacity of the queue that carries send-failure
// debug records from the receive loop to the send-failure logger. When the
// queue is full the record is dropped; the stun_stats send_failed count still
// includes the failure.
const sendFailQueueSize = 16

// Serve answers binding requests on pc until ctx ends. It always closes pc
// and joins the connection closer before it returns, also when a read fails
// while ctx is still active, so a failed STUN worker does not keep the UDP
// socket bound. Neither the receive loop nor the steps before it call
// Server.Logger: the stats logger, the send-failure logger and a goroutine for
// the packet-information warning do, so a stalled log sink cannot stop the loop
// from answering requests. Serve waits for these helpers for at most
// statsJoinTimeout in total: a helper stuck in a blocked log sink is
// abandoned, exits on its own once the sink resumes (the loggers check the
// cancelled context before they log again, and the warning is one record) and
// must not delay the result. A read error with an active ctx is returned; a
// read error after ctx ended returns nil.
func (s *Server) Serve(ctx context.Context, pc net.PacketConn) error {
	// The helpers run on a context that Serve owns and cancels on every
	// return path; ctx alone would end them only on process shutdown.
	runCtx, cancel := context.WithCancel(ctx)
	var closer sync.WaitGroup
	statsDone := make(chan struct{})
	sendFailDone := make(chan struct{})
	warnDone := make(chan struct{})
	// sendFailures carries the error text of failed writes to the
	// send-failure logger. The receive loop only does a non-blocking send.
	queueSize := s.sendFailQueueSize
	if queueSize <= 0 {
		queueSize = sendFailQueueSize
	}
	sendFailures := make(chan string, queueSize)
	defer func() {
		cancel()
		closer.Wait()
		timeout := s.statsJoinTimeout
		if timeout <= 0 {
			timeout = statsJoinTimeout
		}
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		// One timer bounds the wait for all logging helpers.
		for _, done := range []chan struct{}{statsDone, sendFailDone, warnDone} {
			select {
			case <-done:
			case <-timer.C:
				// Not logged: the blocked sink may be s.Logger itself.
				return
			}
		}
	}()
	closer.Add(1)
	go func() {
		defer closer.Done()
		<-runCtx.Done()
		_ = pc.Close()
	}()
	go func() {
		defer close(statsDone)
		s.logStats(runCtx)
	}()
	go func() {
		defer close(sendFailDone)
		s.logSendFailures(runCtx, sendFailures)
	}()
	// Read the full UDP datagram before applying the STUN limit. Some
	// platforms return a read error when the datagram exceeds the buffer.
	buf := make([]byte, 1<<16)
	// A wildcard UDP listener replies from the address that the request was
	// sent to (RFC 8489 section 6.3.1.2); every other listener replies as
	// the operating system chooses.
	enable := s.enablePktinfo
	if enable == nil {
		enable = enablePktinfo
	}
	conn, pktinfoUnavailable := newPacketIO(pc, enable)
	// The warning does not check runCtx: it is one record about this start, and
	// a canceled Serve still reports it when the sink works.
	go func() {
		defer close(warnDone)
		if pktinfoUnavailable {
			s.Logger.Warn("stun_pktinfo_unavailable", slog.String("addr", pc.LocalAddr().String()))
		}
	}()
	for {
		n, addr, path, err := conn.read(buf)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		src, ok := addr.(*net.UDPAddr)
		if !ok {
			continue
		}
		s.requests.Add(1)
		if n > maxDatagram {
			s.invalid.Add(1)
			continue
		}
		resp, err := Respond(buf[:n], src)
		if err != nil {
			s.invalid.Add(1)
			continue
		}
		if ok, _ := s.Limiter.Allow(src.IP.String(), len(resp)); !ok {
			s.limited.Add(1)
			continue
		}
		if err := conn.write(resp, src, path); err != nil {
			// Keep serving: one failed write must not stop the listener. The
			// error is logged at debug level only, because a failing socket
			// can fail on every request; stun_stats reports the count. The
			// record goes through a bounded queue without blocking, because
			// a stalled log sink must not stop the loop from answering the
			// next request; a full queue drops the record.
			s.sendFailed.Add(1)
			select {
			case sendFailures <- err.Error():
			default:
			}
			continue
		}
		s.responses.Add(1)
	}
}

// logSendFailures logs the queued send-failure records at debug level until
// ctx ends. A record that is dequeued after ctx ended is discarded.
func (s *Server) logSendFailures(ctx context.Context, failures <-chan string) {
	for {
		select {
		case <-ctx.Done():
			return
		case msg := <-failures:
			if ctx.Err() != nil {
				return
			}
			s.Logger.Debug("stun_send_failed", slog.String("error", msg))
		}
	}
}

func (s *Server) logStats(ctx context.Context) {
	if s.statsStopped != nil {
		defer s.statsStopped()
	}
	t := time.NewTicker(statsInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if ctx.Err() != nil {
			return
		}
		req, resp, lim, inv, fail := s.requests.Swap(0), s.responses.Swap(0), s.limited.Swap(0), s.invalid.Swap(0), s.sendFailed.Swap(0)
		if req != 0 || resp != 0 || lim != 0 || inv != 0 || fail != 0 {
			s.Logger.Info("stun_stats", slog.Int64("requests", req), slog.Int64("responses", resp), slog.Int64("rate_limited", lim), slog.Int64("invalid", inv), slog.Int64("send_failed", fail))
		}
	}
}

// Stats returns the counts since the last stats record (tests).
func (s *Server) Stats() (requests, responses, limited int64) {
	return s.requests.Load(), s.responses.Load(), s.limited.Load()
}
