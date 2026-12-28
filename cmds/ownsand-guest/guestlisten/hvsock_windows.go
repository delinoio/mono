// SPDX-License-Identifier: FSL-1.1-ALv2

package guestlisten

import (
	"errors"
	"fmt"
	"net"

	"github.com/Microsoft/go-winio"
	"github.com/Microsoft/go-winio/pkg/guid"
)

func init() { listenHvsock = listenHvsockWindows }

// listenHvsockAddr opens the listener. It is a variable so that a test can
// read the bound address.
var listenHvsockAddr = func(addr *winio.HvsockAddr) (net.Listener, error) {
	return winio.ListenHvsock(addr)
}

// listenHvsockWindows listens on the Hyper-V socket service ID of address
// for connections from the parent partition only, which inside a guest is
// the VM host. The wildcard VM ID would also admit the guest itself through
// the loopback VM ID, so a local process could reach the helper, which
// serves without authentication as LocalSystem. The Hyper-V runtime connects
// to the service ID that winio.VsockServiceID(1024) gives, so a Windows
// guest listens on hvsock://00000400-facb-11e6-bd58-64006a7986d3.
func listenHvsockWindows(address string) (net.Listener, error) {
	service, err := guid.FromString(address)
	if err != nil {
		// Omit the address and the parser's error, which repeats it.
		return nil, errors.New("guestlisten: invalid Hyper-V socket service ID")
	}
	l, err := listenHvsockAddr(&winio.HvsockAddr{VMID: winio.HvsockGUIDParent(), ServiceID: service})
	if err != nil {
		return nil, fmt.Errorf("guestlisten: Hyper-V socket listen on %s: %w", service, err)
	}
	return l, nil
}
