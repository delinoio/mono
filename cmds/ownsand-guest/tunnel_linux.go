// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/delinoio/mono/cmds/ownsand-guest/guestlisten"
)

// tunnelParam is the kernel command-line parameter of the network tunnel:
// `ownsand.tunnel=<vsock port>,<guest address>/<prefix bits>,<gateway>`.
// The Hyper-V runtime attaches no network device to the guest: it sets this
// parameter for OUTBOUND sandboxes, and the guest helper then creates the
// TAP device eth0 and carries its Ethernet frames over a hypervisor socket
// to the agent's userspace network stack, which applies the network policy.
const tunnelParam = "ownsand.tunnel="

// cmdlinePath is the kernel command line, which holds tunnelParam.
const cmdlinePath = "/proc/cmdline"

// tunnelInterface is the name of the TAP device of the tunnel.
const tunnelInterface = "eth0"

// maxFrame bounds one tunnel frame (an Ethernet frame of the 1500-byte MTU
// with headroom).
const maxFrame = 65535

type tunnelSpec struct {
	port    uint32
	guest   netip.Prefix
	gateway netip.Addr
}

func parseTunnelSpec(cmdline string) (tunnelSpec, bool, error) {
	for _, field := range strings.Fields(cmdline) {
		value, ok := strings.CutPrefix(field, tunnelParam)
		if !ok {
			continue
		}
		parts := strings.Split(value, ",")
		if len(parts) != 3 {
			return tunnelSpec{}, true, fmt.Errorf("tunnel: %q must be <port>,<address>/<bits>,<gateway>", value)
		}
		spec, err := guestlisten.Parse("vsock://:" + parts[0])
		if err != nil {
			return tunnelSpec{}, true, err
		}
		guest, err := netip.ParsePrefix(parts[1])
		if err != nil || !guest.Addr().Is4() {
			return tunnelSpec{}, true, fmt.Errorf("tunnel: invalid guest address %q", parts[1])
		}
		gw, err := netip.ParseAddr(parts[2])
		if err != nil || !gw.Is4() {
			return tunnelSpec{}, true, fmt.Errorf("tunnel: invalid gateway %q", parts[2])
		}
		return tunnelSpec{port: spec.Port, guest: guest, gateway: gw}, true, nil
	}
	return tunnelSpec{}, false, nil
}

// resolverPath is the resolver configuration the tunnel points at the
// gateway.
const resolverPath = "/etc/resolv.conf"

// tunnelDeps holds the operations needed to prepare a tunnel in init.
type tunnelDeps struct {
	openTap            func(name string) (*os.File, error)
	configureInterface func(name string, addr netip.Prefix, gateway netip.Addr) error
	writeResolver      func(path string, data []byte) error
	listen             func(port uint32, prepare func() error) (*os.File, error)
	checkTap           func(*os.File) error
}

func systemTunnelDeps() tunnelDeps {
	return tunnelDeps{
		openTap:            openTap,
		configureInterface: configureInterface,
		writeResolver: func(path string, data []byte) error {
			return os.WriteFile(path, data, 0o644)
		},
		listen:   guestlisten.ListenVsockFile,
		checkTap: checkTapAttached,
	}
}

func readTunnelSpec(readFile func(string) ([]byte, error)) (tunnelSpec, error) {
	cmdline, err := readFile(cmdlinePath)
	if err != nil {
		return tunnelSpec{}, fmt.Errorf("tunnel: read %s: %w", cmdlinePath, err)
	}
	spec, _, err := parseTunnelSpec(string(cmdline))
	return spec, err
}

type initTunnel struct {
	listener, tap *os.File
	port          uint32
}

func (t initTunnel) close() {
	if t.listener != nil {
		t.listener.Close()
		t.tap.Close()
	}
}

// openInitTunnel binds the port before setup but only starts listening after
// the TAP, route and resolver are ready. Hyper-V can complete a dial while a
// connection is still queued, so listening already advertises readiness to
// the host. Init keeps the configured TAP alongside the listener so neither
// needs to be reconfigured while the host is reconnecting after a restart.
func openInitTunnel(spec tunnelSpec, deps tunnelDeps) (initTunnel, error) {
	var tap *os.File
	listener, err := deps.listen(spec.port, func() error {
		var err error
		tap, err = deps.openTap(tunnelInterface)
		if err != nil {
			return fmt.Errorf("tunnel: create %s: %w", tunnelInterface, err)
		}
		if err := deps.configureInterface(tunnelInterface, spec.guest, spec.gateway); err != nil {
			return fmt.Errorf("tunnel: configure %s: %w", tunnelInterface, err)
		}
		if err := deps.writeResolver(resolverPath, []byte("nameserver "+spec.gateway.String()+"\n")); err != nil {
			return fmt.Errorf("tunnel: write resolver %s: %w", resolverPath, err)
		}
		return nil
	})
	if err != nil {
		if tap != nil {
			tap.Close()
		}
		return initTunnel{}, err
	}
	return initTunnel{listener: listener, tap: tap, port: spec.port}, nil
}

// startTunnel starts the relay over the resources inherited from init. A zero
// port means init handed off no tunnel. The fatal channel reports an error
// after the relay closes its own descriptors and connections.
func startTunnel(port uint32, logger *slog.Logger) (<-chan error, error) {
	if port == 0 {
		return nil, nil
	}
	tap, err := inheritTap(initTapFD)
	if err != nil {
		unix.Close(initTunnelFD)
		return nil, fmt.Errorf("tunnel: inherit TAP: %w", err)
	}
	l, err := guestlisten.InheritVsock(initTunnelFD, port)
	if err != nil {
		tap.Close()
		return nil, fmt.Errorf("tunnel: inherit listener: %w", err)
	}
	reportRejectedPeers(l, logger)
	t := newTunnel(tap, l, logger)
	t.start()
	logger.Info("network tunnel started", "port", port)
	return t.fatal, nil
}

func inheritTap(fd int) (*os.File, error) {
	// ExtraFiles clears close-on-exec in the child. Restore it before any
	// sandbox command can inherit the TAP descriptor.
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
		unix.Close(fd)
		return nil, err
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), "/dev/net/tun"), nil
}

func checkTapAttached(tap *os.File) error {
	ifr, err := unix.NewIfreq(tunnelInterface)
	if err != nil {
		return err
	}
	if err := unix.IoctlIfreq(int(tap.Fd()), unix.TUNGETIFF, ifr); err != nil {
		return err
	}
	if ifr.Name() != tunnelInterface || ifr.Uint16()&unix.IFF_DETACH_QUEUE != 0 {
		return errors.New("tunnel: TAP is no longer attached to " + tunnelInterface)
	}
	return nil
}

// tunnel relays frames between the TAP device and the current agent
// connection; a new connection replaces the previous one.
type tunnel struct {
	tap      io.ReadWriteCloser
	listener net.Listener
	logger   *slog.Logger
	// fatal receives the first terminal error of a worker (capacity 1, so
	// reporting never blocks). Losing only the current agent connection
	// is not terminal: a new connection replaces it.
	fatal   chan error
	mu      sync.Mutex // guards conn and stopped
	conn    net.Conn
	stopped bool
	wmu     sync.Mutex
	workers sync.WaitGroup
}

func newTunnel(tap io.ReadWriteCloser, l net.Listener, logger *slog.Logger) *tunnel {
	return &tunnel{
		tap:      tap,
		listener: l,
		logger:   logger,
		fatal:    make(chan error, 1),
	}
}

// start runs the TAP reader and the accept loop.
func (t *tunnel) start() {
	// Register both workers before either can start shutdown.
	t.workers.Add(2)
	go func() {
		defer t.workers.Done()
		t.readTap()
	}()
	go func() {
		defer t.workers.Done()
		if err := t.accept(); err != nil {
			t.fail(err)
		}
	}()
}

// fail records the first terminal error of a worker and releases every
// resource of the tunnel, which also makes the other worker fail and
// disconnects the agent so that its reconnect loop sees the loss at once.
// Later calls change nothing.
func (t *tunnel) fail(err error) {
	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return
	}
	t.stopped = true
	c := t.conn
	t.conn = nil
	t.mu.Unlock()

	t.listener.Close()
	t.tap.Close()
	if c != nil {
		c.Close()
	}
	// Either worker can call fail, so join from a separate goroutine.
	// The accept loop may still need to close a connection it just accepted.
	go func() {
		t.workers.Wait()
		t.fatal <- err
	}()
}

func (t *tunnel) accept() error {
	for {
		c, err := t.listener.Accept()
		if err != nil {
			t.logger.Error("network tunnel accept failed", "error", err)
			return fmt.Errorf("tunnel: accept: %w", err)
		}
		t.mu.Lock()
		if t.stopped {
			t.mu.Unlock()
			c.Close()
			return nil
		}
		if t.conn != nil {
			t.conn.Close()
		}
		t.conn = c
		t.workers.Go(func() { t.readConn(c) })
		t.mu.Unlock()
	}
}

// closeCurrent closes c if the tunnel still owns it.
func (t *tunnel) closeCurrent(c net.Conn) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.conn == c {
		c.Close()
		t.conn = nil
	}
}

// readConn writes the frames of one agent connection to the TAP device.
func (t *tunnel) readConn(c net.Conn) {
	defer t.closeCurrent(c)
	var hdr [4]byte
	buf := make([]byte, maxFrame)
	for {
		if _, err := io.ReadFull(c, hdr[:]); err != nil {
			return
		}
		n := binary.BigEndian.Uint32(hdr[:])
		if n == 0 || n > maxFrame {
			t.logger.Warn("network tunnel frame size out of range", "size", n)
			return
		}
		if _, err := io.ReadFull(c, buf[:n]); err != nil {
			return
		}
		if _, err := t.tap.Write(buf[:n]); err != nil && !errors.Is(err, unix.EIO) {
			t.logger.Warn("network tunnel TAP write failed", "error", err)
		}
	}
}

// readTap sends the frames of the TAP device to the current connection,
// and drops them while no agent is connected.
func (t *tunnel) readTap() {
	buf := make([]byte, 4+maxFrame)
	for {
		n, err := t.tap.Read(buf[4:])
		if err != nil {
			t.logger.Error("network tunnel TAP read failed", "error", err)
			t.fail(fmt.Errorf("tunnel: TAP read: %w", err))
			return
		}
		binary.BigEndian.PutUint32(buf[:4], uint32(n))
		t.mu.Lock()
		c := t.conn
		t.mu.Unlock()
		if c == nil {
			continue
		}
		t.wmu.Lock()
		_, err = c.Write(buf[:4+n])
		t.wmu.Unlock()
		if err != nil {
			t.closeCurrent(c)
		}
	}
}

// openTap creates the TAP device name (without packet information).
func openTap(name string) (*os.File, error) {
	// os.NewFile registers this non-blocking descriptor with Go's poller.
	// Close can then interrupt an idle read or a blocked write.
	fd, err := unix.Open("/dev/net/tun", unix.O_RDWR|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	ifr, err := unix.NewIfreq(name)
	if err != nil {
		unix.Close(fd)
		return nil, err
	}
	ifr.SetUint16(unix.IFF_TAP | unix.IFF_NO_PI)
	if err := unix.IoctlIfreq(fd, unix.TUNSETIFF, ifr); err != nil {
		unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), "/dev/net/tun"), nil
}

// configureInterface sets the address and netmask of name, brings it up and
// adds the default route through gateway.
func configureInterface(name string, addr netip.Prefix, gateway netip.Addr) error {
	sock, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(sock)
	ifr, err := unix.NewIfreq(name)
	if err != nil {
		return err
	}
	a := addr.Addr().As4()
	if err := ifr.SetInet4Addr(a[:]); err != nil {
		return err
	}
	if err := unix.IoctlIfreq(sock, unix.SIOCSIFADDR, ifr); err != nil {
		return fmt.Errorf("set address: %w", err)
	}
	mask := net.CIDRMask(addr.Bits(), 32)
	if err := ifr.SetInet4Addr(mask); err != nil {
		return err
	}
	if err := unix.IoctlIfreq(sock, unix.SIOCSIFNETMASK, ifr); err != nil {
		return fmt.Errorf("set netmask: %w", err)
	}
	if err := setFlagsUp(sock, name); err != nil {
		return fmt.Errorf("set up: %w", err)
	}
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return err
	}
	return addDefaultRoute(iface.Index, gateway)
}

// addDefaultRoute adds the IPv4 default route through gateway on the
// interface with index oif, with one rtnetlink RTM_NEWROUTE request.
func addDefaultRoute(oif int, gateway netip.Addr) error {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return err
	}
	attr := func(typ uint16, data []byte) []byte {
		l := unix.SizeofRtAttr + len(data)
		b := make([]byte, (l+unix.RTA_ALIGNTO-1) & ^(unix.RTA_ALIGNTO-1))
		*(*unix.RtAttr)(unsafe.Pointer(&b[0])) = unix.RtAttr{Len: uint16(l), Type: typ}
		copy(b[unix.SizeofRtAttr:], data)
		return b
	}
	gw := gateway.As4()
	var idx [4]byte
	binary.NativeEndian.PutUint32(idx[:], uint32(oif))
	rtm := unix.RtMsg{Family: unix.AF_INET, Table: unix.RT_TABLE_MAIN, Protocol: unix.RTPROT_BOOT,
		Scope: unix.RT_SCOPE_UNIVERSE, Type: unix.RTN_UNICAST}
	body := (*[unix.SizeofRtMsg]byte)(unsafe.Pointer(&rtm))[:]
	payload := append(append(append([]byte{}, body...), attr(unix.RTA_GATEWAY, gw[:])...), attr(unix.RTA_OIF, idx[:])...)
	msg := make([]byte, unix.SizeofNlMsghdr+len(payload))
	*(*unix.NlMsghdr)(unsafe.Pointer(&msg[0])) = unix.NlMsghdr{
		Len:   uint32(len(msg)),
		Type:  unix.RTM_NEWROUTE,
		Flags: unix.NLM_F_REQUEST | unix.NLM_F_ACK | unix.NLM_F_CREATE | unix.NLM_F_EXCL,
		Seq:   1,
	}
	copy(msg[unix.SizeofNlMsghdr:], payload)
	if err := unix.Sendto(fd, msg, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return err
	}
	resp := make([]byte, 4096)
	n, _, err := unix.Recvfrom(fd, resp, 0)
	if err != nil {
		return err
	}
	if n < unix.SizeofNlMsghdr+4 {
		return errors.New("short netlink reply")
	}
	hdr := (*unix.NlMsghdr)(unsafe.Pointer(&resp[0]))
	if hdr.Type == unix.NLMSG_ERROR {
		if code := int32(binary.NativeEndian.Uint32(resp[unix.SizeofNlMsghdr:])); code != 0 {
			return fmt.Errorf("add default route: %w", unix.Errno(-code))
		}
	}
	return nil
}
