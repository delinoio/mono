// SPDX-License-Identifier: FSL-1.1-ALv2

package netstack

import (
	"context"
	"encoding/binary"
	"net"
	"sync"
	"time"
)

const (
	dnsHeaderSize      = 12
	dnsUDPQueryTimeout = 10 * time.Second
	dnsLookupTimeout   = 5 * time.Second
)

// The DNS server passes the address from ReadFrom back to WriteTo unchanged.
// Give every admission its own address wrapper so a reply releases only the
// query that produced it, even if the guest reuses an ID on the same socket.
type dnsQueryAddr struct {
	net.Addr
	id uint16
}

type dnsQueryLease struct {
	expires time.Time
	release func()
}

type dnsPacketConn struct {
	net.PacketConn
	limiter *flowLimiter
	timeout time.Duration
	now     func() time.Time

	mu      sync.Mutex
	closed  bool
	queries map[*dnsQueryAddr]dnsQueryLease
}

func (c *dnsPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		n, addr, err := c.PacketConn.ReadFrom(p)
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return 0, nil, net.ErrClosed
		}
		now := c.now()
		c.expireQueries(now)
		if err != nil || n < dnsHeaderSize {
			c.mu.Unlock()
			return n, addr, err
		}

		release, ok := c.limiter.acquire(TransportUDP)
		if ok {
			query := &dnsQueryAddr{Addr: addr, id: binary.BigEndian.Uint16(p)}
			c.queries[query] = dnsQueryLease{expires: now.Add(c.timeout), release: release}
			c.mu.Unlock()
			return n, query, nil
		}
		c.mu.Unlock()
		// Keep the read deadline the DNS server set for this ReadFrom call.
	}
}

func (c *dnsPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	query, ok := addr.(*dnsQueryAddr)
	if ok {
		addr = query.Addr
	}
	n, err := c.PacketConn.WriteTo(p, addr)

	c.mu.Lock()
	defer c.mu.Unlock()
	c.expireQueries(c.now())
	if ok && err == nil && n == len(p) && n >= dnsHeaderSize && binary.BigEndian.Uint16(p) == query.id {
		c.releaseQuery(query)
	}
	return n, err
}

func (c *dnsPacketConn) Close() error {
	c.mu.Lock()
	c.closed = true
	for query := range c.queries {
		c.releaseQuery(query)
	}
	c.mu.Unlock()
	return c.PacketConn.Close()
}

// expireQueries runs with mu held. The map contains at most one entry per
// UDP slot, including when a request never produces a response.
func (c *dnsPacketConn) expireQueries(now time.Time) {
	for query, lease := range c.queries {
		if !now.Before(lease.expires) {
			c.releaseQuery(query)
		}
	}
}

func (c *dnsPacketConn) releaseQuery(query *dnsQueryAddr) {
	if lease, ok := c.queries[query]; ok {
		delete(c.queries, query)
		lease.release()
	}
}

type dnsListener struct {
	net.Listener
	limiter *flowLimiter
	timeout time.Duration
}

func (l *dnsListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		deadline := time.Now().Add(l.timeout)
		release, ok := l.limiter.acquire(TransportTCP)
		if !ok {
			conn.Close()
			continue
		}
		if err := conn.SetDeadline(deadline); err != nil {
			conn.Close()
			release()
			continue
		}
		// An I/O deadline alone cannot close the socket while the handler
		// waits for an upstream lookup. Keep the slot until the handler exits.
		timer := time.AfterFunc(time.Until(deadline), func() { conn.Close() })
		return &dnsConn{Conn: conn, deadline: deadline, timer: timer, release: release}, nil
	}
}

type dnsConn struct {
	net.Conn
	deadline time.Time
	timer    *time.Timer
	release  func()
}

func (c *dnsConn) Close() error {
	defer c.release()
	c.timer.Stop()
	return c.Conn.Close()
}

func (c *dnsConn) clamp(deadline time.Time) time.Time {
	if deadline.IsZero() || deadline.After(c.deadline) {
		return c.deadline
	}
	return deadline
}

func (c *dnsConn) SetDeadline(deadline time.Time) error {
	return c.Conn.SetDeadline(c.clamp(deadline))
}

func (c *dnsConn) SetReadDeadline(deadline time.Time) error {
	return c.Conn.SetReadDeadline(c.clamp(deadline))
}

func (c *dnsConn) SetWriteDeadline(deadline time.Time) error {
	return c.Conn.SetWriteDeadline(c.clamp(deadline))
}

// dnsResolver matches the typed lookups that gvisor-tap-vsock delegates to
// the host resolver. The service sets its own timeouts for raw DNS exchanges.
type dnsResolver interface {
	LookupIPAddr(context.Context, string) ([]net.IPAddr, error)
	LookupCNAME(context.Context, string) (string, error)
	LookupMX(context.Context, string) ([]*net.MX, error)
	LookupNS(context.Context, string) ([]*net.NS, error)
	LookupSRV(context.Context, string, string, string) (string, []*net.SRV, error)
	LookupTXT(context.Context, string) ([]string, error)
}

// The DNS service passes context.TODO to each lookup. Use the network
// lifetime as the parent so network shutdown also cancels typed lookups.
type timeoutResolver struct {
	ctx      context.Context
	upstream dnsResolver
	timeout  time.Duration
}

func (r timeoutResolver) LookupIPAddr(_ context.Context, name string) ([]net.IPAddr, error) {
	ctx, cancel := context.WithTimeout(r.ctx, r.timeout)
	defer cancel()
	return r.upstream.LookupIPAddr(ctx, name)
}

func (r timeoutResolver) LookupCNAME(_ context.Context, name string) (string, error) {
	ctx, cancel := context.WithTimeout(r.ctx, r.timeout)
	defer cancel()
	return r.upstream.LookupCNAME(ctx, name)
}

func (r timeoutResolver) LookupMX(_ context.Context, name string) ([]*net.MX, error) {
	ctx, cancel := context.WithTimeout(r.ctx, r.timeout)
	defer cancel()
	return r.upstream.LookupMX(ctx, name)
}

func (r timeoutResolver) LookupNS(_ context.Context, name string) ([]*net.NS, error) {
	ctx, cancel := context.WithTimeout(r.ctx, r.timeout)
	defer cancel()
	return r.upstream.LookupNS(ctx, name)
}

func (r timeoutResolver) LookupSRV(_ context.Context, service, proto, name string) (string, []*net.SRV, error) {
	ctx, cancel := context.WithTimeout(r.ctx, r.timeout)
	defer cancel()
	return r.upstream.LookupSRV(ctx, service, proto, name)
}

func (r timeoutResolver) LookupTXT(_ context.Context, name string) ([]string, error) {
	ctx, cancel := context.WithTimeout(r.ctx, r.timeout)
	defer cancel()
	return r.upstream.LookupTXT(ctx, name)
}
