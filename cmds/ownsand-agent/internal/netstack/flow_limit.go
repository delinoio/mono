// SPDX-License-Identifier: FSL-1.1-ALv2

package netstack

import (
	"log/slog"
	"sync"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netpolicy"
)

// Default admission limits of one sandbox network. Each admitted flow holds
// one host socket and goroutines of the shared agent process, and a UDP flow
// also holds two 65535-byte relay buffers, so the limits bound what one
// untrusted guest can make the agent open. The two transports have separate
// limits, so a flood of one never starves the other.
const (
	// defaultMaxTCPConns is the value of maxInFlightTCP, the repository's
	// bound on simultaneous TCP work for one sandbox.
	defaultMaxTCPConns = maxInFlightTCP
	defaultMaxUDPFlows = 256
)

// Default limits of the gateway DNS forwarding of one sandbox network (see
// dnsforward.go), with the values of the Linux forwarder. Each forwarded UDP
// query holds one upstream socket and each gateway DNS TCP connection holds a
// server goroutine and, while it forwards a query, one upstream socket.
const (
	defaultMaxDNSQueries = netpolicy.DefaultDNSMaxUDPQueries
	defaultMaxDNSConns   = netpolicy.DefaultDNSMaxTCPConns
	// defaultDNSWriteTimeout bounds one reply write on a gateway DNS TCP
	// connection, so a guest that does not read cannot keep its connection
	// slot.
	defaultDNSWriteTimeout = 5 * time.Second
	// defaultDNSQueryTimeout is how long a UDP query of the DNS service holds
	// its slot when no response is written.
	defaultDNSQueryTimeout = 10 * time.Second
	// defaultDNSConnDeadline ends a gateway DNS TCP connection this long
	// after its admission, however active it is.
	defaultDNSConnDeadline = 30 * time.Second
	// defaultDNSLookupTimeout ends one lookup of the host resolver.
	defaultDNSLookupTimeout = 5 * time.Second
)

// flowLimits holds the admission limits and idle times of one sandbox
// network. A zero field selects its default.
type flowLimits struct {
	maxUDPFlows int
	maxTCPConns int
	// udpIdle ends a UDP flow without traffic in either direction.
	udpIdle time.Duration
	// tcpHalfCloseIdle ends a TCP connection whose one direction has ended
	// once the other direction carried no data for this long.
	tcpHalfCloseIdle time.Duration
	// linkWrite bounds the send of one frame to the guest link.
	linkWrite time.Duration
	// maxDNSQueries and maxDNSConns limit the UDP queries in flight and the
	// TCP connections of the gateway DNS service, apart from the flows.
	maxDNSQueries int
	maxDNSConns   int
	// dnsWrite bounds one reply write on a gateway DNS TCP connection.
	dnsWrite time.Duration
	// dnsQueryTimeout releases the slot of a UDP query that gets no response.
	dnsQueryTimeout time.Duration
	// dnsConnDeadline ends a gateway DNS TCP connection after its admission.
	dnsConnDeadline time.Duration
	// dnsLookupTimeout ends one lookup of the host resolver.
	dnsLookupTimeout time.Duration
}

func (l flowLimits) withDefaults() flowLimits {
	if l.maxUDPFlows <= 0 {
		l.maxUDPFlows = defaultMaxUDPFlows
	}
	if l.maxTCPConns <= 0 {
		l.maxTCPConns = defaultMaxTCPConns
	}
	if l.udpIdle <= 0 {
		l.udpIdle = udpIdleTimeout
	}
	if l.tcpHalfCloseIdle <= 0 {
		l.tcpHalfCloseIdle = tcpHalfCloseIdleTimeout
	}
	if l.linkWrite <= 0 {
		l.linkWrite = guestLinkWriteTimeout
	}
	if l.maxDNSQueries <= 0 {
		l.maxDNSQueries = defaultMaxDNSQueries
	}
	if l.maxDNSConns <= 0 {
		l.maxDNSConns = defaultMaxDNSConns
	}
	if l.dnsWrite <= 0 {
		l.dnsWrite = defaultDNSWriteTimeout
	}
	if l.dnsQueryTimeout <= 0 {
		l.dnsQueryTimeout = defaultDNSQueryTimeout
	}
	if l.dnsConnDeadline <= 0 {
		l.dnsConnDeadline = defaultDNSConnDeadline
	}
	if l.dnsLookupTimeout <= 0 {
		l.dnsLookupTimeout = defaultDNSLookupTimeout
	}
	return l
}

// Transport names a transport protocol of the guest flows that the stack
// forwards.
type Transport string

const (
	TransportTCP Transport = "tcp"
	TransportUDP Transport = "udp"
)

// flowSlots is the admission state of one transport.
type flowSlots struct {
	limit  int
	inUse  int
	logged bool
	last   time.Time
	// rejected counts the rejections since the previous log record.
	rejected int
}

// flowLimiter bounds the concurrent guest flows of one sandbox network, with
// separate slots per transport, and logs rejections at most once per
// flowRejectLogInterval per transport. It never logs a destination or any
// payload. The clock is injected so tests can drive the log interval.
type flowLimiter struct {
	logger *slog.Logger
	// rejectMessage is the message of the rejection log record.
	rejectMessage string
	now           func() time.Time
	mu            sync.Mutex
	slots         map[Transport]*flowSlots
}

func newFlowLimiter(logger *slog.Logger, limits flowLimits, now func() time.Time) *flowLimiter {
	return &flowLimiter{logger: logger, rejectMessage: "sandbox network stack at capacity; rejected flows", now: now, slots: map[Transport]*flowSlots{
		TransportTCP: {limit: limits.maxTCPConns},
		TransportUDP: {limit: limits.maxUDPFlows},
	}}
}

// acquire takes a slot of the transport. When the transport is full, it
// counts and maybe logs a rejection and reports false. The returned release
// function returns the slot, and a second call does nothing, so every path
// of a flow can release without coordinating.
func (l *flowLimiter) acquire(t Transport) (release func(), ok bool) {
	l.mu.Lock()
	s := l.slots[t]
	if s.inUse < s.limit {
		s.inUse++
		l.mu.Unlock()
		var once sync.Once
		return func() {
			once.Do(func() {
				l.mu.Lock()
				s.inUse--
				l.mu.Unlock()
			})
		}, true
	}
	l.mu.Unlock()
	l.reject(t, s.limit)
	return nil, false
}

// reject records an overload at either the flow limit or the pending TCP limit.
func (l *flowLimiter) reject(t Transport, limit int) {
	l.mu.Lock()
	s := l.slots[t]
	s.rejected++
	now := l.now()
	if s.logged && now.Sub(s.last) < flowRejectLogInterval {
		l.mu.Unlock()
		return
	}
	count := s.rejected
	s.rejected = 0
	s.logged = true
	s.last = now
	l.mu.Unlock()
	l.logger.Warn(l.rejectMessage,
		slog.String("transport", string(t)),
		slog.Int("rejected", count),
		slog.Int("limit", limit))
}

// inUse returns the number of slots of the transport that are taken.
func (l *flowLimiter) inUse(t Transport) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.slots[t].inUse
}
