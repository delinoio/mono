// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt

import (
	"context"
	"io"
	"net"
	"os"

	"github.com/Code-Hex/vz/v3"
	"golang.org/x/sys/unix"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netstack"
)

// attachNetwork starts the userspace network stack of v and returns the
// network device with the MAC address mac that is attached to it through a
// datagram socket pair.
func (r *Runtime) attachNetwork(v *vm, mac net.HardwareAddr) (*vz.VirtioNetworkDeviceConfiguration, error) {
	if v.gatewayMAC == nil {
		var err error
		if v.gatewayMAC, err = netstack.RandomMAC(); err != nil {
			return nil, err
		}
	}
	vmFile, conn, err := datagramPair()
	if err != nil {
		return nil, err
	}
	stack, err := netstack.New(netstack.Options{SandboxID: v.id, Link: guestLink, GuestMAC: mac, GatewayMAC: v.gatewayMAC, Filter: r.filter, Logger: r.logger})
	if err != nil {
		vmFile.Close()
		conn.Close()
		return nil, err
	}
	dev, err := networkDevice(vmFile, mac)
	if err != nil {
		stack.Close()
		conn.Close()
		return nil, err
	}
	v.net, v.netConn = stack, conn
	go func() {
		if err := stack.Serve(context.Background(), conn, netstack.FramingDatagram); err != nil {
			r.logger.Warn("sandbox network link ended", "sandbox_id", v.id, "error", err)
		}
	}()
	return dev, nil
}

// datagramPair returns the VM end of a datagram socket pair for a
// file-handle network attachment and the agent end as a connection.
func datagramPair() (*os.File, net.Conn, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		return nil, nil, err
	}
	// Virtualization.framework recommends a send buffer of at least twice
	// the receive buffer for datagram attachments.
	for _, fd := range fds {
		_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_SNDBUF, 1<<20)
		_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RCVBUF, 4<<20)
		unix.CloseOnExec(fd)
	}
	vmFile := os.NewFile(uintptr(fds[0]), "vz-network")
	agentFile := os.NewFile(uintptr(fds[1]), "agent-network")
	conn, err := net.FileConn(agentFile)
	agentFile.Close()
	if err != nil {
		vmFile.Close()
		return nil, nil, err
	}
	return vmFile, conn, nil
}

// networkDevice returns a virtio network device with the MAC address mac on
// a file-handle attachment. It takes ownership of vmFile and closes it when
// configuration ends. The attachment owns its duplicate descriptor.
func networkDevice(vmFile *os.File, mac net.HardwareAddr) (*vz.VirtioNetworkDeviceConfiguration, error) {
	defer vmFile.Close()
	attachment, err := vz.NewFileHandleNetworkDeviceAttachment(vmFile)
	if err != nil {
		return nil, err
	}
	dev, err := vz.NewVirtioNetworkDeviceConfiguration(attachment)
	if err != nil {
		return nil, err
	}
	vzMAC, err := vz.NewMACAddress(mac)
	if err != nil {
		return nil, err
	}
	dev.SetMACAddress(vzMAC)
	return dev, nil
}

// NewIdleNetworkDevice returns a network device with the MAC address mac
// whose link carries no traffic, for the image build: it lets the guest
// create its network service without network access. Close the returned
// closer after the VM stopped.
func NewIdleNetworkDevice(mac net.HardwareAddr) (*vz.VirtioNetworkDeviceConfiguration, io.Closer, error) {
	vmFile, conn, err := datagramPair()
	if err != nil {
		return nil, nil, err
	}
	dev, err := networkDevice(vmFile, mac)
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	// Drain the guest's frames so the socket never fills.
	go func() {
		buf := make([]byte, 65536)
		for {
			if _, err := conn.Read(buf); err != nil {
				return
			}
		}
	}()
	return dev, conn, nil
}
