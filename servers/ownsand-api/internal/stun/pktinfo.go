// SPDX-License-Identifier: FSL-1.1-ALv2

package stun

import (
	"net"

	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

// replyPath is the local side of one received datagram. RFC 8489 section
// 6.3.1.2 requires a response to leave from the address and port that the
// request was sent to. A listener bound to a specific address does that
// already. A wildcard listener on a host with several addresses does not,
// because the operating system picks the source address of each reply.
// The zero value means that the local address is unknown.
type replyPath struct {
	// dst is the destination address of the request datagram.
	dst net.IP
	// ifIndex is the interface that received the request. A reply to a
	// link-local address needs it; other replies leave the choice to routing.
	ifIndex int
}

// packetIO reads datagrams and writes their responses.
type packetIO interface {
	// read returns the next datagram and the local side it arrived on.
	read(buf []byte) (n int, src net.Addr, path replyPath, err error)
	// write sends resp to dst from the local side that path describes.
	write(resp []byte, dst *net.UDPAddr, path replyPath) error
}

// plainIO uses the operating system's choice of reply source address. It is
// the behavior for every listener that is not a wildcard UDP listener with
// working packet information, and for platforms without it.
type plainIO struct {
	pc net.PacketConn
}

func (p plainIO) read(buf []byte) (int, net.Addr, replyPath, error) {
	n, addr, err := p.pc.ReadFrom(buf)
	return n, addr, replyPath{}, err
}

func (p plainIO) write(resp []byte, dst *net.UDPAddr, _ replyPath) error {
	_, err := p.pc.WriteTo(resp, dst)
	return err
}

// pktinfoIO is the I/O of a wildcard UDP listener. It receives the local
// destination address of each request in IP_PKTINFO (IPv4) or IPV6_PKTINFO
// (IPv6) control messages and sends the response with that address as its
// source, from the listening port of the socket.
type pktinfoIO struct {
	conn *net.UDPConn
	// v4 and v6 report which control message families the socket delivers.
	// A dual-stack socket delivers IPv4 requests as IP_PKTINFO and IPv6
	// requests as IPV6_PKTINFO.
	v4, v6 bool
	oob    []byte
}

// newPacketIO returns the packet I/O for pc. It returns pktinfoIO when pc is
// a UDP socket bound to a wildcard address and enable gets packet information
// for it, and plainIO otherwise. A wildcard socket without packet information
// keeps the reply source that the operating system picks, and unavailable
// reports it so that the caller can log it. newPacketIO does not log: a
// stalled log sink would keep the caller from serving.
func newPacketIO(pc net.PacketConn, enable pktinfoEnabler) (pio packetIO, unavailable bool) {
	conn, ok := pc.(*net.UDPConn)
	if !ok {
		return plainIO{pc: pc}, false
	}
	local, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || !local.IP.IsUnspecified() {
		return plainIO{pc: pc}, false
	}
	pi := &pktinfoIO{conn: conn}
	pi.v4, pi.v6 = enable(conn, local.IP)
	if !pi.v4 && !pi.v6 {
		return plainIO{pc: pc}, true
	}
	pi.oob = make([]byte, len(ipv4.NewControlMessage(ipv4.FlagDst))+len(ipv6.NewControlMessage(ipv6.FlagDst|ipv6.FlagInterface))+64)
	return pi, false
}

// pktinfoEnabler asks the kernel to deliver packet information for conn, which
// is bound to the wildcard address local, and reports the control message
// families that it accepted.
type pktinfoEnabler func(conn *net.UDPConn, local net.IP) (v4, v6 bool)

// enablePktinfo is the pktinfoEnabler of the server.
func enablePktinfo(conn *net.UDPConn, local net.IP) (v4, v6 bool) {
	// An IPv4 socket (0.0.0.0) delivers only IP_PKTINFO. An IPv6 socket ([::])
	// may also receive IPv4 datagrams as IPv4-mapped traffic, which Linux
	// reports as IP_PKTINFO, so enable both families and keep what works.
	if local.To4() == nil {
		v6 = ipv6.NewPacketConn(conn).SetControlMessage(ipv6.FlagDst|ipv6.FlagInterface, true) == nil
	}
	v4 = ipv4.NewPacketConn(conn).SetControlMessage(ipv4.FlagDst, true) == nil
	return v4, v6
}

func (p *pktinfoIO) read(buf []byte) (int, net.Addr, replyPath, error) {
	n, oobn, _, src, err := p.conn.ReadMsgUDP(buf, p.oob)
	if err != nil {
		return 0, nil, replyPath{}, err
	}
	var path replyPath
	if oobn > 0 {
		path = p.parse(p.oob[:oobn])
	}
	return n, src, path, nil
}

// parse extracts the request's destination address. IPv4 wins when both are
// present, because a dual-stack socket reports an IPv4 request as IP_PKTINFO.
func (p *pktinfoIO) parse(oob []byte) replyPath {
	if p.v4 {
		var cm ipv4.ControlMessage
		if err := cm.Parse(oob); err == nil && cm.Dst != nil {
			return replyPath{dst: cm.Dst, ifIndex: cm.IfIndex}
		}
	}
	if p.v6 {
		var cm ipv6.ControlMessage
		if err := cm.Parse(oob); err == nil && cm.Dst != nil {
			return replyPath{dst: cm.Dst, ifIndex: cm.IfIndex}
		}
	}
	return replyPath{}
}

func (p *pktinfoIO) write(resp []byte, dst *net.UDPAddr, path replyPath) error {
	oob := p.marshal(path)
	if len(oob) > 0 {
		if _, _, err := p.conn.WriteMsgUDP(resp, oob, dst); err == nil {
			return nil
		}
		// The kernel refuses a source address that it cannot send from, for
		// example a broadcast destination. Degrade to the operating system's
		// choice of source, which is the behavior without packet information.
	}
	_, err := p.conn.WriteTo(resp, dst)
	return err
}

// marshal returns the control message that makes the reply leave from the
// request's destination address, or nil when the reply should use the
// operating system's choice.
func (p *pktinfoIO) marshal(path replyPath) []byte {
	if path.dst == nil || path.dst.IsUnspecified() || path.dst.IsMulticast() {
		return nil
	}
	if v4 := path.dst.To4(); v4 != nil {
		if !p.v4 {
			return nil
		}
		return (&ipv4.ControlMessage{Src: v4}).Marshal()
	}
	if !p.v6 {
		return nil
	}
	cm := &ipv6.ControlMessage{Src: path.dst}
	// Only a link-local source needs its interface to be selected. Pinning the
	// interface for other addresses would defeat asymmetric routing.
	if path.dst.IsLinkLocalUnicast() {
		cm.IfIndex = path.ifIndex
	}
	return cm.Marshal()
}
