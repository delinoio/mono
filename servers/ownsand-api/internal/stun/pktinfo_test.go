// SPDX-License-Identifier: FSL-1.1-ALv2

package stun

import (
	"io"
	"log/slog"
	"net"
	"runtime"
	"testing"
	"time"

	pionstun "github.com/pion/stun/v3"
)

// exchange sends one binding request from client to target and returns the
// address that the response came from and the mapped address inside it.
func exchange(t *testing.T, client *net.UDPConn, target *net.UDPAddr) (from *net.UDPAddr, mapped pionstun.XORMappedAddress) {
	t.Helper()
	req := pionstun.MustBuild(pionstun.TransactionID, pionstun.BindingRequest, pionstun.Fingerprint)
	if _, err := client.WriteToUDP(req.Raw, target); err != nil {
		t.Fatal(err)
	}
	_ = client.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 1500)
	n, from, err := client.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("no response to a request sent to %s: %v", target, err)
	}
	resp := &pionstun.Message{Raw: append([]byte(nil), buf[:n]...)}
	if err := resp.Decode(); err != nil {
		t.Fatal(err)
	}
	if resp.Type != pionstun.BindingSuccess {
		t.Fatalf("response type = %s, want binding success", resp.Type)
	}
	if err := mapped.GetFrom(resp); err != nil {
		t.Fatal(err)
	}
	return from, mapped
}

func startWildcard(t *testing.T, network, addr string) *net.UDPConn {
	t.Helper()
	pc, err := net.ListenPacket(network, addr)
	if err != nil {
		t.Skipf("cannot listen on %s %s: %v", network, addr, err)
	}
	s := New(slog.New(slog.NewJSONHandler(io.Discard, nil)), 2048, 8192)
	startTestServer(t, s, pc)
	return pc.(*net.UDPConn)
}

// requireLinuxLoopbackRange skips the test where 127.0.0.2 is not a local
// address. Linux routes all of 127.0.0.0/8 to the loopback interface.
func requireLinuxLoopbackRange(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("127.0.0.2 is a local address only on Linux")
	}
}

// A wildcard listener must answer from the address the request was sent to.
// Without the destination address, the kernel picks 127.0.0.1 for a client
// on 127.0.0.1, so the response to a request for 127.0.0.2 would come from
// the wrong address.
func TestWildcardIPv4ReplyUsesRequestDestination(t *testing.T) {
	t.Parallel()
	requireLinuxLoopbackRange(t)
	pc := startWildcard(t, "udp4", "0.0.0.0:0")
	port := pc.LocalAddr().(*net.UDPAddr).Port

	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	for _, dst := range []net.IP{net.IPv4(127, 0, 0, 2), net.IPv4(127, 0, 0, 1), net.IPv4(127, 0, 0, 3)} {
		from, mapped := exchange(t, client, &net.UDPAddr{IP: dst, Port: port})
		if !from.IP.Equal(dst) || from.Port != port {
			t.Errorf("response to a request for %s:%d came from %s", dst, port, from)
		}
		if want := client.LocalAddr().(*net.UDPAddr); !mapped.IP.Equal(want.IP) || mapped.Port != want.Port {
			t.Errorf("XOR-MAPPED-ADDRESS = %s:%d, want %s", mapped.IP, mapped.Port, want)
		}
	}
}

// A dual-stack wildcard listener receives IPv4 requests as IPv4-mapped
// traffic. It must answer them from the IPv4 address that they were sent to.
func TestWildcardDualStackReplyUsesRequestDestination(t *testing.T) {
	t.Parallel()
	requireLinuxLoopbackRange(t)
	pc := startWildcard(t, "udp", "[::]:0")
	pio, _ := newPacketIO(pc, enablePktinfo)
	if _, ok := pio.(*pktinfoIO); !ok {
		t.Fatal("a wildcard UDP socket did not get packet information")
	}
	port := pc.LocalAddr().(*net.UDPAddr).Port

	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	for _, dst := range []net.IP{net.IPv4(127, 0, 0, 2), net.IPv4(127, 0, 0, 1)} {
		from, _ := exchange(t, client, &net.UDPAddr{IP: dst, Port: port})
		if !from.IP.Equal(dst) || from.Port != port {
			t.Errorf("response to a request for %s:%d came from %s", dst, port, from)
		}
	}
}

// IPv6 requests to a wildcard listener are answered from the address they
// were sent to, and the mapped address stays the client's.
func TestWildcardIPv6ReplyUsesRequestDestination(t *testing.T) {
	t.Parallel()
	pc := startWildcard(t, "udp6", "[::]:0")
	port := pc.LocalAddr().(*net.UDPAddr).Port
	client, err := net.ListenUDP("udp6", &net.UDPAddr{IP: net.IPv6loopback})
	if err != nil {
		t.Skipf("no IPv6 loopback: %v", err)
	}
	defer client.Close()
	from, mapped := exchange(t, client, &net.UDPAddr{IP: net.IPv6loopback, Port: port})
	if !from.IP.Equal(net.IPv6loopback) || from.Port != port {
		t.Errorf("response came from %s, want [::1]:%d", from, port)
	}
	if want := client.LocalAddr().(*net.UDPAddr); !mapped.IP.Equal(want.IP) || mapped.Port != want.Port {
		t.Errorf("XOR-MAPPED-ADDRESS = %s:%d, want %s", mapped.IP, mapped.Port, want)
	}
}

// A listener bound to a specific address keeps the plain path.
func TestSpecificBindUsesPlainIO(t *testing.T) {
	t.Parallel()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	pio, unavailable := newPacketIO(pc, enablePktinfo)
	if _, ok := pio.(plainIO); !ok || unavailable {
		t.Error("a specifically bound listener must not use packet information")
	}
}

// Anything that is not a *net.UDPConn keeps the plain path.
func TestNonUDPConnUsesPlainIO(t *testing.T) {
	t.Parallel()
	pc := newCleanupPacketConn(nil)
	pio, unavailable := newPacketIO(pc, enablePktinfo)
	if _, ok := pio.(plainIO); !ok || unavailable {
		t.Error("a PacketConn that is not a UDP socket must not use packet information")
	}
}

// marshal must not pin the source for addresses that cannot be one.
func TestPktinfoMarshalSkipsUnusableDestinations(t *testing.T) {
	t.Parallel()
	p := &pktinfoIO{v4: true, v6: true}
	for _, ip := range []net.IP{nil, net.IPv4zero, net.IPv6unspecified, net.IPv4(224, 0, 0, 1), net.ParseIP("ff02::1")} {
		if got := p.marshal(replyPath{dst: ip}); len(got) != 0 {
			t.Errorf("marshal(%v) = %d bytes, want none", ip, len(got))
		}
	}
	if got := (&pktinfoIO{v6: true}).marshal(replyPath{dst: net.IPv4(127, 0, 0, 2)}); len(got) != 0 {
		t.Error("an IPv4 destination on a socket without IP_PKTINFO must use the default source")
	}
}
