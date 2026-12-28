// SPDX-License-Identifier: FSL-1.1-ALv2

package guestlisten

import (
	"net"
	"strings"
	"testing"

	"github.com/Microsoft/go-winio"
)

func TestHvsockInvalidServiceID(t *testing.T) {
	if _, err := Listen("hvsock://not-a-guid"); err == nil || !strings.Contains(err.Error(), "invalid Hyper-V socket service ID") {
		t.Fatalf("hvsock with an invalid service ID: %v", err)
	} else if strings.Contains(err.Error(), "not-a-guid") {
		t.Fatalf("error contains the rejected service ID: %v", err)
	}
}

// The helper accepts the VM host only: it binds the parent VM ID, not the
// wildcard, which also admits the guest's own loopback connections.
func TestHvsockListensForParentPartitionOnly(t *testing.T) { //nolint:paralleltest // Replaces listenHvsockAddr.
	open := listenHvsockAddr
	t.Cleanup(func() { listenHvsockAddr = open })
	var bound *winio.HvsockAddr
	listenHvsockAddr = func(addr *winio.HvsockAddr) (net.Listener, error) {
		bound = addr
		return nil, nil
	}
	if _, err := Listen("hvsock://00000400-facb-11e6-bd58-64006a7986d3"); err != nil {
		t.Fatal(err)
	}
	if bound == nil {
		t.Fatal("no Hyper-V socket listener was opened")
	}
	if bound.VMID != winio.HvsockGUIDParent() {
		t.Errorf("bound VM ID = %s, want the parent partition %s", bound.VMID, winio.HvsockGUIDParent())
	}
	if want := winio.VsockServiceID(1024); bound.ServiceID != want {
		t.Errorf("bound service ID = %s, want %s", bound.ServiceID, want)
	}
}
