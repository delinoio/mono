// SPDX-License-Identifier: FSL-1.1-ALv2

// Package netstack is the userspace network stack of the OUTBOUND network
// mode on macOS and Windows hosts. Each sandbox gets its own stack (the
// gVisor network stack, through the building blocks of gvisor-tap-vsock)
// that terminates the guest's Ethernet link inside the agent: it answers ARP
// and DHCPv4 for the guest link, serves DNS at the gateway address through
// the host resolver, and opens every TCP connection and UDP flow of the
// guest from the agent with a host socket, after the netpolicy Filter
// allowed the destination. Packets to blocked destinations never leave the
// agent, inbound connections to the guest do not exist, and the guest has
// no IPv6 address, as on Linux hosts. ICMP is not forwarded.
//
// The macOS runtime connects the stack to a Virtualization.framework
// file-handle network attachment (one Ethernet frame per datagram); the
// Windows runtime connects it to the guest helper's network tunnel over a
// Hyper-V socket (frames with a 32-bit big-endian length). See
// docs/cmds-ownsand-agent-foundation.md#network-policy.
package netstack

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/containers/gvisor-tap-vsock/pkg/services/dhcp"
	"github.com/containers/gvisor-tap-vsock/pkg/services/dns"
	"github.com/containers/gvisor-tap-vsock/pkg/tap"
	"github.com/containers/gvisor-tap-vsock/pkg/types"
	"github.com/sirupsen/logrus"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/network/arp"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netpolicy"
)

// Framing names how Ethernet frames travel on the connection to the guest.
type Framing int

const (
	// FramingDatagram carries one frame per datagram (a unix datagram
	// socket pair of a Virtualization.framework file-handle attachment).
	FramingDatagram Framing = iota + 1
	// FramingLengthPrefixed carries frames on a stream, each after its
	// length as a 32-bit big-endian integer (the guest helper's network
	// tunnel).
	FramingLengthPrefixed
)

func (f Framing) protocol() (types.Protocol, error) {
	switch f {
	case FramingDatagram:
		return types.VfkitProtocol, nil
	case FramingLengthPrefixed:
		return types.QemuProtocol, nil
	}
	return "", fmt.Errorf("netstack: unknown framing %d", f)
}

// MTU of the guest link.
const MTU = 1500

// nicID is the only NIC of each stack.
const nicID tcpip.NICID = 1

// Timeouts of the forwarders.
const (
	tcpConnectTimeout = 30 * time.Second
	// udpIdleTimeout ends a UDP flow without traffic in either direction.
	udpIdleTimeout = 90 * time.Second
	// tcpHalfCloseIdleTimeout ends a TCP connection whose one direction has
	// ended, once the other direction carried no data for this long. A
	// connection with both directions open has no idle timeout.
	tcpHalfCloseIdleTimeout = 30 * time.Second
	maxInFlightTCP          = 256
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

// flowRejectLogInterval is the minimum time between two rejection log
// records of one transport. Rejections in between only increase the count
// that the next record reports.
const flowRejectLogInterval = 5 * time.Second

func init() {
	// gvisor-tap-vsock logs through logrus; the agent logs through slog
	// and the stack reports its own errors. Keep only logrus errors, on
	// standard error like the agent's JSON logs.
	logrus.SetLevel(logrus.ErrorLevel)
	logrus.SetFormatter(&logrus.JSONFormatter{})
}

// Options configure one sandbox network.
type Options struct {
	SandboxID string
	// Link is the guest link: the gateway address of the stack and the
	// guest address.
	Link netpolicy.Link
	// GuestMAC is the MAC address of the guest interface, for the static
	// DHCP lease.
	GuestMAC net.HardwareAddr
	// GatewayMAC is the MAC address of the gateway. Nil selects a random one.
	// A stack that serves a guest restored from a memory state needs the
	// address of the earlier stack, because the guest still holds it in its
	// ARP cache.
	GatewayMAC net.HardwareAddr
	// Filter decides which destinations the guest may reach. A
	// *netpolicy.Filter is the production policy.
	Filter Policy
	Logger *slog.Logger
	// dial opens host connections; tests replace it.
	dial func(ctx context.Context, network, address string) (net.Conn, error)
	// limits override the admission limits and idle times; tests set it and
	// production leaves it zero, which selects the defaults.
	limits flowLimits
	// resolver answers the gateway DNS server's lookups; tests replace it
	// and production leaves it nil, which selects the host resolver.
	resolver upstreamResolver
	// nameservers returns the host DNS servers ("ip:port") that the gateway
	// forwards the record types of dnsforward.go to. Tests replace it;
	// production leaves it nil, which selects hostNameservers, itself nil
	// where the DNS service finds the host servers on its own.
	nameservers func() []string
}

// upstreamResolver is the lookup surface of the gateway DNS server. It
// mirrors the unexported interface of gvisor-tap-vsock's DNS package, which
// *net.Resolver satisfies.
type upstreamResolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
	LookupCNAME(ctx context.Context, host string) (string, error)
	LookupMX(ctx context.Context, name string) ([]*net.MX, error)
	LookupNS(ctx context.Context, name string) ([]*net.NS, error)
	LookupSRV(ctx context.Context, service, proto, name string) (string, []*net.SRV, error)
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

// cancelOnClose wraps the resolver of the gateway DNS server so that every
// lookup ends when the network closes. The DNS package calls its resolver
// with a context that never ends, so a lookup that waits for a slow or
// unreachable host resolver would otherwise hold a handler goroutine and
// make Close wait for the resolver's own timeout.
type cancelOnClose struct {
	// closing ends when the network closes.
	closing  context.Context
	upstream upstreamResolver
	// timeout ends each lookup after this long; zero sets no limit.
	timeout time.Duration
}

// lookupContext derives the context of one lookup: it ends with the
// caller's context, after the timeout or when the network closes. The DNS
// package gives its lookups no deadline, so the timeout bounds the time that
// a query holds a handler goroutine. The returned function releases the
// derived context and must be called when the lookup ends.
func (c cancelOnClose) lookupContext(ctx context.Context) (context.Context, func()) {
	var cancel context.CancelFunc
	if c.timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
	} else {
		ctx, cancel = context.WithCancel(ctx)
	}
	stop := context.AfterFunc(c.closing, cancel)
	return ctx, func() { stop(); cancel() }
}

func (c cancelOnClose) LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	ctx, done := c.lookupContext(ctx)
	defer done()
	return c.upstream.LookupIPAddr(ctx, host)
}

func (c cancelOnClose) LookupCNAME(ctx context.Context, host string) (string, error) {
	ctx, done := c.lookupContext(ctx)
	defer done()
	return c.upstream.LookupCNAME(ctx, host)
}

func (c cancelOnClose) LookupMX(ctx context.Context, name string) ([]*net.MX, error) {
	ctx, done := c.lookupContext(ctx)
	defer done()
	return c.upstream.LookupMX(ctx, name)
}

func (c cancelOnClose) LookupNS(ctx context.Context, name string) ([]*net.NS, error) {
	ctx, done := c.lookupContext(ctx)
	defer done()
	return c.upstream.LookupNS(ctx, name)
}

func (c cancelOnClose) LookupSRV(ctx context.Context, service, proto, name string) (string, []*net.SRV, error) {
	ctx, done := c.lookupContext(ctx)
	defer done()
	return c.upstream.LookupSRV(ctx, service, proto, name)
}

func (c cancelOnClose) LookupTXT(ctx context.Context, name string) ([]string, error) {
	ctx, done := c.lookupContext(ctx)
	defer done()
	return c.upstream.LookupTXT(ctx, name)
}

// Policy decides which destinations the guest may reach and reports when
// that decision can have changed for open connections.
type Policy interface {
	// Allows reports whether the guest may reach addr.
	Allows(addr netip.Addr) bool
	// Changed returns a channel that closes when the answer of Allows can
	// have changed. The network calls Changed again for the next change and
	// then re-evaluates its open flows.
	Changed() <-chan struct{}
}

var _ Policy = (*netpolicy.Filter)(nil)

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

// pendingTCP holds a host connection while the guest handshake runs.
type pendingTCP struct {
	conn      net.Conn
	release   func()
	flow      *flow
	closeOnce sync.Once
}

// flow is a guest connection or UDP flow that the network tracks from its
// admission to the end of its relay, so that a policy change can close it
// when its destination becomes blocked. dst, port and transport never
// change; the other fields belong to Network.mu.
type flow struct {
	transport Transport
	dst       netip.Addr
	port      uint16
	// cancel ends a host dial that is still running.
	cancel func()
	// closers are the connections of the flow that exist so far.
	closers []io.Closer
	// revoked is set once the network closed the flow because of the policy.
	revoked bool
}

func (p *pendingTCP) close() {
	p.closeOnce.Do(func() {
		p.conn.Close()
		p.release()
	})
}

// Network is the stack of one sandbox.
type Network struct {
	opts   Options
	logger *slog.Logger
	stack  *stack.Stack
	sw     *tap.Switch
	dns    *dns.Server
	// dnsFwd bounds the DNS work in front of dns and, where a nameserver
	// source exists, answers the forwarded record types.
	dnsFwd *dnsForwarder
	dhcp   *dhcp.Server
	udpLn  *gonet.UDPConn
	tcpLn  *gonet.TCPListener
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	mu     sync.Mutex
	closed bool
	conns  map[io.Closer]bool
	// mu guards TCP dial admission and ownership of sockets pending a handshake.
	tcpDials   sync.WaitGroup
	pendingTCP map[*pendingTCP]struct{}
	// flows holds every admitted flow until its relay ends. mu guards it.
	flows map[*flow]struct{}
	// limiter bounds the guest TCP connections and UDP flows.
	limiter *flowLimiter
}

// RandomMAC returns a random locally administered unicast MAC address.
func RandomMAC() (net.HardwareAddr, error) {
	mac := make(net.HardwareAddr, 6)
	if _, err := rand.Read(mac); err != nil {
		return nil, err
	}
	mac[0] = mac[0]&^0x01 | 0x02
	return mac, nil
}

// New starts the stack of one sandbox.
func New(opts Options) (*Network, error) {
	if opts.Filter == nil {
		return nil, errors.New("netstack: a filter is required")
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.dial == nil {
		var d net.Dialer
		opts.dial = d.DialContext
	}
	opts.limits = opts.limits.withDefaults()
	gatewayMAC := opts.GatewayMAC
	if gatewayMAC == nil {
		mac, err := RandomMAC()
		if err != nil {
			return nil, err
		}
		gatewayMAC = mac
	}
	subnet := netip.PrefixFrom(opts.Link.Gateway, opts.Link.Bits).Masked()
	pool, err := tap.NewIPPool(subnet.String())
	if err != nil {
		return nil, err
	}
	if err := pool.Reserve(opts.Link.Gateway.String(), gatewayMAC.String()); err != nil {
		return nil, err
	}
	if err := pool.Reserve(opts.Link.Guest.String(), opts.GuestMAC.String()); err != nil {
		return nil, err
	}
	link, err := tap.NewLinkEndpoint(false, MTU, gatewayMAC.String(), opts.Link.Gateway.String(), nil)
	if err != nil {
		return nil, err
	}
	sw := tap.NewSwitch(false)
	link.Connect(sw)
	sw.Connect(link)

	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, arp.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})
	if terr := s.CreateNIC(nicID, link); terr != nil {
		return nil, fmt.Errorf("netstack: create NIC: %s", terr)
	}
	gw := tcpip.AddrFrom4(opts.Link.Gateway.As4())
	if terr := s.AddProtocolAddress(nicID, tcpip.ProtocolAddress{
		Protocol:          ipv4.ProtocolNumber,
		AddressWithPrefix: gw.WithPrefix(),
	}, stack.AddressProperties{}); terr != nil {
		s.Destroy()
		return nil, fmt.Errorf("netstack: add gateway address: %s", terr)
	}
	// Spoofing and promiscuous mode let the stack accept the guest's
	// packets to any destination and answer from that destination, which
	// is how the forwarders terminate guest connections.
	s.SetSpoofing(nicID, true)
	s.SetPromiscuousMode(nicID, true)
	tsub, _ := tcpip.NewSubnet(tcpip.AddrFrom4(subnet.Addr().As4()), tcpip.MaskFromBytes(net.CIDRMask(subnet.Bits(), 32)))
	s.SetRouteTable([]tcpip.Route{{Destination: tsub, NIC: nicID}})

	ctx, cancel := context.WithCancel(context.Background())
	n := &Network{opts: opts, logger: opts.Logger.With("sandbox_id", opts.SandboxID), stack: s, sw: sw,
		ctx: ctx, cancel: cancel, conns: map[io.Closer]bool{}, pendingTCP: make(map[*pendingTCP]struct{}),
		flows: make(map[*flow]struct{})}
	n.limiter = newFlowLimiter(n.logger, opts.limits, time.Now)
	n.wg.Add(1)
	go n.watchPolicy()

	tcpFwd := tcp.NewForwarder(s, 0, maxInFlightTCP, func(r *tcp.ForwarderRequest) { n.forwardTCP(r) })
	pendingDrops := s.Stats().TCP.ForwardMaxInFlightDrop
	var tcpForwarderMu sync.Mutex
	s.SetTransportProtocolHandler(tcp.ProtocolNumber, func(id stack.TransportEndpointID, pkt *stack.PacketBuffer) bool {
		// The gateway's own TCP port 53 is the DNS listener.
		if id.LocalAddress == gw && id.LocalPort == 53 {
			return false
		}
		// gVisor returns true for both accepted and dropped SYNs. The sole
		// forwarder on this stack increments pendingDrops inside HandlePacket
		// when it drops a SYN at capacity. Serialize the calls to attribute
		// each increment to its packet until gVisor exposes the result directly.
		tcpForwarderMu.Lock()
		before := pendingDrops.Value()
		handled := tcpFwd.HandlePacket(id, pkt)
		dropped := pendingDrops.Value() != before
		tcpForwarderMu.Unlock()
		if dropped {
			if n.opts.Filter.Allows(destination(id.LocalAddress)) {
				n.limiter.reject(TransportTCP, maxInFlightTCP)
			}
			// Let gVisor's unknown-destination handler send the TCP reset.
			return false
		}
		return handled
	})
	s.SetTransportProtocolHandler(udp.ProtocolNumber, func(id stack.TransportEndpointID, pkt *stack.PacketBuffer) bool {
		// DHCP and DNS of the gateway have their own endpoints.
		if id.LocalAddress == gw || id.LocalAddress == header.IPv4Broadcast {
			return false
		}
		return withUDPForwarderRequest(s, id, pkt, n.forwardUDP)
	})

	if err := n.startServices(gw, pool); err != nil {
		n.Close()
		return nil, err
	}
	n.logger.Info("sandbox network stack started", "gateway", opts.Link.Gateway.String(), "guest", opts.Link.Guest.String())
	return n, nil
}

func (n *Network) startServices(gw tcpip.Address, pool *tap.IPPool) error {
	udpLn, err := gonet.DialUDP(n.stack, &tcpip.FullAddress{NIC: nicID, Addr: gw, Port: 53}, nil, ipv4.ProtocolNumber)
	if err != nil {
		return fmt.Errorf("netstack: DNS UDP listener: %w", err)
	}
	tcpLn, err := gonet.ListenTCP(n.stack, tcpip.FullAddress{NIC: nicID, Addr: gw, Port: 53}, ipv4.ProtocolNumber)
	if err != nil {
		udpLn.Close()
		return fmt.Errorf("netstack: DNS TCP listener: %w", err)
	}
	n.udpLn, n.tcpLn = udpLn, tcpLn
	// dns.New would use a resolver whose lookups cannot be canceled.
	upstream := n.opts.resolver
	if upstream == nil {
		upstream = &net.Resolver{}
	}
	// The forwarder bounds the DNS work of the sandbox on every host. It
	// answers the generic record types itself only where a nameserver source
	// exists (Windows); elsewhere it passes every message to the DNS service
	// and only admits it.
	nameservers := n.opts.nameservers
	if nameservers == nil {
		nameservers = hostNameservers
	}
	n.dnsFwd = newDNSForwarder(n.ctx, nameservers, n.logger, n.opts.limits)
	var udpConn net.PacketConn = &forwardPacketConn{PacketConn: udpLn, forwarder: n.dnsFwd}
	var tcpListener net.Listener = &forwardListener{Listener: tcpLn, forwarder: n.dnsFwd}
	server, err := dns.NewWithUpstreamResolver(udpConn, tcpListener, nil, cancelOnClose{closing: n.ctx, upstream: upstream, timeout: n.opts.limits.withDefaults().dnsLookupTimeout})
	if err != nil {
		return fmt.Errorf("netstack: DNS server: %w", err)
	}
	n.dns = server
	n.wg.Add(2)
	go func() { defer n.wg.Done(); _ = server.Serve() }()
	go func() { defer n.wg.Done(); _ = server.ServeTCP() }()

	cfg := &types.Configuration{
		MTU:              MTU,
		Subnet:           netip.PrefixFrom(n.opts.Link.Gateway, n.opts.Link.Bits).Masked().String(),
		GatewayIP:        n.opts.Link.Gateway.String(),
		DHCPStaticLeases: map[string]string{n.opts.Link.Guest.String(): n.opts.GuestMAC.String()},
	}
	d, err := dhcp.New(cfg, n.stack, pool)
	if err != nil {
		return fmt.Errorf("netstack: DHCP server: %w", err)
	}
	n.dhcp = d
	n.wg.Add(1)
	go func() { defer n.wg.Done(); _ = d.Serve() }()
	return nil
}

// Serve carries the guest's Ethernet frames between conn and the stack
// until conn fails, ctx ends or the network closes. A later Serve may
// attach a new connection (for example after the tunnel reconnected).
func (n *Network) Serve(ctx context.Context, conn net.Conn, framing Framing) error {
	proto, err := framing.protocol()
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		conn.Close()
		return nil
	}
	if err != nil {
		n.mu.Unlock()
		return err
	}
	// Register under the shutdown lock so Close joins the frame reader
	// before destroying the stack and detaching the link endpoint.
	n.conns[conn] = true
	n.wg.Add(1)
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		delete(n.conns, conn)
		n.mu.Unlock()
		n.wg.Done()
	}()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	// The switch writes frames to the link synchronously; bound each write
	// so a stalled link cannot hold the flows that write to the guest.
	link := newLinkWriter(conn, framing, n.opts.limits.linkWrite, n.logger)
	err = n.sw.Accept(ctx, link, proto)
	if n.ctx.Err() != nil || ctx.Err() != nil {
		return nil
	}
	return err
}

// startProxy registers the connections of one forwarded flow, so that
// Close closes them, and runs relay in a goroutine that Close waits for.
// The registration and the WaitGroup increment happen under the lock that
// Close takes to mark the network closed, so Close either sees every
// connection and the goroutine or none of them. If pending is set, the
// relay takes its host connection and slot under the same lock.
// If shutdown has started, Close owns pending and startProxy closes the
// other connections and reports false. If f is set and a policy change
// already revoked it, startProxy closes every connection of the flow,
// including pending, and reports false. The caller of a refused flow
// releases the slots that it still holds.
func (n *Network) startProxy(f *flow, pending *pendingTCP, relay func(), conns ...io.Closer) bool {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		for _, c := range conns {
			c.Close()
		}
		return false
	}
	if f != nil && f.revoked {
		if pending != nil {
			delete(n.pendingTCP, pending)
		}
		delete(n.flows, f)
		n.mu.Unlock()
		// The guest side of a revoked TCP flow gets a reset, as in
		// enforcePolicy, and not an orderly close.
		abortAll(conns)
		for _, c := range conns {
			c.Close()
		}
		if pending != nil {
			pending.close()
		}
		return false
	}
	if f != nil {
		f.closers = append(f.closers, conns...)
	}
	if pending != nil {
		delete(n.pendingTCP, pending)
		conns = append(conns, pending.conn)
	}
	for _, c := range conns {
		n.conns[c] = true
	}
	n.wg.Add(1)
	n.mu.Unlock()
	go func() {
		defer n.wg.Done()
		defer func() {
			n.mu.Lock()
			for _, c := range conns {
				delete(n.conns, c)
			}
			if f != nil {
				delete(n.flows, f)
			}
			n.mu.Unlock()
		}()
		if pending != nil {
			defer pending.release()
		}
		relay()
	}()
	return true
}

// trackFlowLocked admits a flow to the policy re-check, or returns nil if
// the policy now blocks dst. Admission under Network.mu orders the flow
// against enforcePolicy: a flow that enforcePolicy did not see is checked
// against the policy state that signalled the change. The caller holds mu
// and has checked that the network is open.
func (n *Network) trackFlowLocked(t Transport, dst netip.Addr, port uint16, cancel func()) *flow {
	if !n.opts.Filter.Allows(dst) {
		return nil
	}
	f := &flow{transport: t, dst: dst, port: port, cancel: cancel}
	n.flows[f] = struct{}{}
	return f
}

// untrackFlow forgets a flow that ended before its relay started.
func (n *Network) untrackFlow(f *flow) {
	n.mu.Lock()
	delete(n.flows, f)
	n.mu.Unlock()
}

// flowRevoked reports whether a policy change closed f.
func (n *Network) flowRevoked(f *flow) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return f.revoked
}

// watchPolicy re-evaluates the open flows every time the policy reports a
// change, until the network closes.
func (n *Network) watchPolicy() {
	defer n.wg.Done()
	for {
		// Take the channel before the check, so a change that lands during
		// the check closes the channel that the loop waits on next.
		changed := n.opts.Filter.Changed()
		n.enforcePolicy()
		select {
		case <-n.ctx.Done():
			return
		case <-changed:
		}
	}
}

// enforcePolicy closes every tracked flow whose destination the policy now
// blocks, including flows whose host dial or guest handshake is pending,
// and leaves the allowed flows open. It holds Network.mu only to read and
// mark the flows, never across a policy call or a close. The log record
// names the transport, the destination address and the port only.
func (n *Network) enforcePolicy() {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return
	}
	candidates := make([]*flow, 0, len(n.flows))
	for f := range n.flows {
		if !f.revoked {
			candidates = append(candidates, f)
		}
	}
	n.mu.Unlock()
	for _, f := range candidates {
		if n.opts.Filter.Allows(f.dst) {
			continue
		}
		n.mu.Lock()
		if f.revoked {
			n.mu.Unlock()
			continue
		}
		f.revoked = true
		cancel, closers := f.cancel, slices.Clone(f.closers)
		n.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		// Reset the guest side before the host side closes, or the relay
		// would end the guest connection with an orderly close first.
		abortAll(closers)
		for _, c := range closers {
			c.Close()
		}
		n.logger.Info("closed a relay flow after the network policy changed",
			"transport", string(f.transport), "destination", f.dst.String(), "port", f.port)
	}
}

// abortAll resets every connection that can abort, the guest side of a TCP
// flow, so that the guest sees an error and not an orderly close.
func abortAll(conns []io.Closer) {
	for _, c := range conns {
		if a, ok := c.(interface{ Abort() }); ok {
			a.Abort()
		}
	}
}

func destination(addr tcpip.Address) netip.Addr {
	a, _ := netip.AddrFromSlice(addr.AsSlice())
	return a
}

type tcpForwarderRequest interface {
	ID() stack.TransportEndpointID
	CreateEndpoint(*waiter.Queue) (tcpip.Endpoint, tcpip.Error)
	Complete(sendReset bool)
}

// forwardTCP opens the host connection of one guest TCP connection after
// the filter allowed its destination and a connection slot is free, and then
// completes the guest's handshake. A blocked or unreachable destination, and
// a connection beyond the limit, get a reset. The slot is held through the
// host dial and the relay and returns on every path.
func (n *Network) forwardTCP(r tcpForwarderRequest) {
	id := r.ID()
	dst := destination(id.LocalAddress)
	if !n.opts.Filter.Allows(dst) {
		n.logger.Debug("guest TCP connection blocked by the network policy", "destination", dst.String(), "port", id.LocalPort)
		r.Complete(true)
		return
	}
	pending := n.dialTCP(dst, id.LocalPort)
	if pending == nil {
		r.Complete(true)
		return
	}
	if n.flowRevoked(pending.flow) {
		// The policy changed during the dial or before the handshake.
		n.dropPending(pending)
		r.Complete(true)
		return
	}
	var wq waiter.Queue
	ep, terr := r.CreateEndpoint(&wq)
	r.Complete(false)
	if terr != nil {
		n.dropPending(pending)
		return
	}
	in := guestTCPConn{TCPConn: gonet.NewTCPConn(&wq, ep), ep: ep}
	halfCloseIdle := n.opts.limits.tcpHalfCloseIdle
	n.startProxy(pending.flow, pending, func() {
		proxy(in, pending.conn, halfCloseIdle)
	}, in)
}

// guestTCPConn is the guest side of a forwarded TCP connection. Abort ends
// it with a reset, which enforcePolicy uses so that the guest sees an error
// and not an orderly close of a connection that the policy no longer allows.
type guestTCPConn struct {
	*gonet.TCPConn
	ep tcpip.Endpoint
}

// Abort resets the guest connection.
func (c guestTCPConn) Abort() { c.ep.Abort() }

// dropPending closes a host connection that waits for its guest handshake
// and forgets its flow. It leaves the socket visible to Close until cleanup
// finishes.
func (n *Network) dropPending(pending *pendingTCP) {
	pending.close()
	n.mu.Lock()
	delete(n.pendingTCP, pending)
	delete(n.flows, pending.flow)
	n.mu.Unlock()
}

// dialTCP admits a dial to dst and records its result before the guest
// handshake. The flow is tracked from admission, so a policy change cancels
// the dial or closes the connection that waits for the handshake. Close
// waits for this work so a socket that arrives during shutdown closes before
// Close returns. dialTCP returns nil if the policy blocks dst, the limit is
// reached, the dial fails or the network closes.
func (n *Network) dialTCP(dst netip.Addr, port uint16) *pendingTCP {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithTimeout(n.ctx, tcpConnectTimeout)
	// Allows runs again under the lock: the check of forwardTCP can predate
	// a policy change that enforcePolicy handled before this flow existed.
	f := n.trackFlowLocked(TransportTCP, dst, port, cancel)
	if f == nil {
		n.mu.Unlock()
		cancel()
		return nil
	}
	release, ok := n.limiter.acquire(TransportTCP)
	if !ok {
		delete(n.flows, f)
		n.mu.Unlock()
		cancel()
		return nil
	}
	n.tcpDials.Add(1)
	n.mu.Unlock()
	defer n.tcpDials.Done()

	out, err := n.opts.dial(ctx, "tcp", net.JoinHostPort(dst.String(), strconv.Itoa(int(port))))
	cancel()
	if err != nil {
		n.untrackFlow(f)
		release()
		return nil
	}
	pending := &pendingTCP{conn: out, release: release, flow: f}
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		pending.close()
		return nil
	}
	f.closers = append(f.closers, out)
	n.pendingTCP[pending] = struct{}{}
	if f.revoked {
		// enforcePolicy closed the dial before the connection existed. Its
		// caller resets the guest and drops the pending connection.
		out.Close()
	}
	n.mu.Unlock()
	return pending
}

// halfCloseGuard is shared by both directions of a proxy. Once one direction
// has ended, every read and write of the other direction renews a deadline of
// idle, so that direction ends after idle without data.
type halfCloseGuard struct {
	ended atomic.Bool
	idle  time.Duration
}

type guardedReader struct {
	net.Conn
	g *halfCloseGuard
}

func (r guardedReader) Read(p []byte) (int, error) {
	if r.g.ended.Load() {
		_ = r.Conn.SetReadDeadline(time.Now().Add(r.g.idle))
	}
	return r.Conn.Read(p)
}

type guardedWriter struct {
	net.Conn
	g *halfCloseGuard
}

func (w guardedWriter) Write(p []byte) (int, error) {
	if w.g.ended.Load() {
		_ = w.Conn.SetWriteDeadline(time.Now().Add(w.g.idle))
	}
	return w.Conn.Write(p)
}

// proxy copies both directions until both ended; a side's end closes the
// other side's write direction. Once one direction has ended, the other one
// ends after halfCloseIdle without data (any data renews the time), and then
// proxy closes both sides, so a remote side that stays silent cannot hold the
// flow forever. A connection with both directions open has no idle time. A
// halfCloseIdle of zero or less disables the deadline.
func proxy(a, b net.Conn, halfCloseIdle time.Duration) {
	g := &halfCloseGuard{idle: halfCloseIdle}
	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn) {
		in, out := io.Reader(src), io.Writer(dst)
		if halfCloseIdle > 0 {
			in, out = guardedReader{src, g}, guardedWriter{dst, g}
		}
		_, _ = io.Copy(out, in)
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		} else {
			_ = dst.Close()
		}
		if halfCloseIdle > 0 {
			// The other direction reads from dst and writes to src. Set the
			// flag first: a read or write that starts later renews its own
			// deadline, and the deadlines set here wake the ones that are
			// blocked already.
			g.ended.Store(true)
			deadline := time.Now().Add(halfCloseIdle)
			_ = dst.SetReadDeadline(deadline)
			_ = src.SetWriteDeadline(deadline)
		}
		done <- struct{}{}
	}
	go cp(a, b)
	go cp(b, a)
	<-done
	<-done
	a.Close()
	b.Close()
}

// withUDPForwarderRequest holds a packet reference for the synchronous callback.
func withUDPForwarderRequest(s *stack.Stack, id stack.TransportEndpointID, pkt *stack.PacketBuffer, handle udp.ForwarderHandler) bool {
	// The pinned gVisor forwarder leaks its request clone. Remove this wrapper
	// when the pinned forwarder releases that clone after the callback.
	// CreateEndpoint queues its own clone before the callback returns.
	pkt.IncRef()
	defer pkt.DecRef()
	return handle(udp.NewForwarderRequest(s, id, pkt))
}

// forwardUDP opens the host flow of one guest UDP flow (by its source and
// destination) after the filter allowed its destination and a flow slot is
// free. The datagram of a new flow beyond the limit is dropped and the guest
// application retries; datagrams of existing flows reach their endpoints
// directly and are not affected. The slot is held until the relay ends.
func (n *Network) forwardUDP(r *udp.ForwarderRequest) bool {
	id := r.ID()
	dst := destination(id.LocalAddress)
	if !n.opts.Filter.Allows(dst) {
		n.logger.Debug("guest UDP flow blocked by the network policy", "destination", dst.String(), "port", id.LocalPort)
		return true
	}
	release, ok := n.limiter.acquire(TransportUDP)
	if !ok {
		return true
	}
	ctx, cancel := context.WithCancel(n.ctx)
	defer cancel()
	n.mu.Lock()
	var f *flow
	if !n.closed {
		f = n.trackFlowLocked(TransportUDP, dst, id.LocalPort, cancel)
	}
	n.mu.Unlock()
	if f == nil {
		release()
		return true
	}
	var wq waiter.Queue
	ep, terr := r.CreateEndpoint(&wq)
	if terr != nil {
		n.untrackFlow(f)
		release()
		return true
	}
	in := gonet.NewUDPConn(&wq, ep)
	out, err := n.opts.dial(ctx, "udp", net.JoinHostPort(dst.String(), strconv.Itoa(int(id.LocalPort))))
	if err != nil {
		in.Close()
		n.untrackFlow(f)
		release()
		return true
	}
	idle := n.opts.limits.udpIdle
	if !n.startProxy(f, nil, func() {
		defer release()
		proxyUDP(in, out, idle)
	}, in, out) {
		n.untrackFlow(f)
		release()
	}
	return true
}

// idleTimer tracks the shared idle time of one UDP flow. It stores the
// elapsed time since the flow started, never a wall-clock timestamp, so a
// forward or backward step of the system clock cannot shorten or lengthen the
// idle lifetime. The elapsed source is injected so tests can drive it.
type idleTimer struct {
	elapsed func() time.Duration
	idle    time.Duration
	// last is the elapsed time of the latest datagram, in nanoseconds.
	last atomic.Int64
}

// newMonotonicElapsed returns an elapsed source based on the monotonic clock
// reading that time.Now carries; time.Since ignores wall-clock steps.
func newMonotonicElapsed() func() time.Duration {
	start := time.Now()
	return func() time.Duration { return time.Since(start) }
}

func newIdleTimer(idle time.Duration, elapsed func() time.Duration) *idleTimer {
	t := &idleTimer{elapsed: elapsed, idle: idle}
	t.last.Store(int64(elapsed()))
	return t
}

// touch records a datagram in either direction. The recorded time never moves
// backward, so a slower goroutine cannot undo a newer datagram.
func (t *idleTimer) touch() {
	now := int64(t.elapsed())
	for {
		old := t.last.Load()
		if now <= old || t.last.CompareAndSwap(old, now) {
			return
		}
	}
}

// remaining returns how long the flow may stay idle; zero or less means the
// flow is idle for at least the idle time.
func (t *idleTimer) remaining() time.Duration {
	return t.idle - (t.elapsed() - time.Duration(t.last.Load()))
}

// proxyUDP relays the datagrams of one flow until neither direction
// carried a datagram for idle, or a side fails. Both directions share one
// activity time, so a flow whose traffic goes mostly one way stays open
// while that direction is active. The idle time follows the monotonic clock,
// not the wall clock.
func proxyUDP(in, out net.Conn, idle time.Duration) {
	proxyUDPWithClock(in, out, idle, newMonotonicElapsed())
}

func proxyUDPWithClock(in, out net.Conn, idle time.Duration, elapsed func() time.Duration) {
	timer := newIdleTimer(idle, elapsed)
	done := make(chan struct{}, 2)
	relay := func(dst, src net.Conn) {
		buf := make([]byte, 65535)
		for {
			// The read waits until the flow has been idle for idle since its
			// last datagram in either direction.
			remaining := timer.remaining()
			if remaining <= 0 {
				break
			}
			// time.Now carries a monotonic reading, so the deadline does not
			// follow wall-clock steps either.
			_ = src.SetReadDeadline(time.Now().Add(remaining))
			k, err := src.Read(buf)
			if err != nil {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() {
					// The other direction may have moved the deadline.
					continue
				}
				break
			}
			timer.touch()
			if _, err := dst.Write(buf[:k]); err != nil {
				break
			}
		}
		done <- struct{}{}
	}
	go relay(out, in)
	go relay(in, out)
	<-done
	in.Close()
	out.Close()
	<-done
}

// Close stops the stack and closes its tunnels and outbound connections.
func (n *Network) Close() {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return
	}
	n.closed = true
	conns := n.conns
	n.conns = map[io.Closer]bool{}
	pending := n.pendingTCP
	n.pendingTCP = nil
	n.mu.Unlock()
	n.cancel()
	if n.dnsFwd != nil {
		// The canceled context ends the running exchanges.
		n.dnsFwd.close()
	}
	for p := range pending {
		p.close()
	}
	for c := range conns {
		c.Close()
	}
	if n.udpLn != nil {
		n.udpLn.Close()
	}
	if n.tcpLn != nil {
		n.tcpLn.Close()
	}
	if n.dhcp != nil {
		_ = n.dhcp.Underlying.Close()
	}
	n.stack.Close()
	n.tcpDials.Wait()
	n.wg.Wait()
	n.stack.Destroy()
	n.logger.Info("sandbox network stack stopped")
}
