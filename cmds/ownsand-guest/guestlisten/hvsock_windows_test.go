// SPDX-License-Identifier: FSL-1.1-ALv2

package guestlisten

import (
	"errors"
	"strings"
	"testing"

	"github.com/Microsoft/go-winio"
)

func TestHvsockBindsParentPartition(t *testing.T) { //nolint:paralleltest // Replaces bindHvsock.
	original := bindHvsock
	t.Cleanup(func() { bindHvsock = original })
	bindErr := errors.New("test bind failure")
	var bound winio.HvsockAddr
	bindHvsock = func(addr *winio.HvsockAddr) (*winio.HvsockListener, error) {
		bound = *addr
		return nil, bindErr
	}

	if _, err := Listen("hvsock://00000400-facb-11e6-bd58-64006a7986d3"); !errors.Is(err, bindErr) {
		t.Fatalf("Listen error = %v, want %v", err, bindErr)
	}
	if want := winio.HvsockGUIDParent(); bound.VMID != want {
		t.Errorf("VM ID = %s, want %s", bound.VMID, want)
	}
	if want := winio.VsockServiceID(DefaultVsockPort); bound.ServiceID != want {
		t.Errorf("service ID = %s, want %s", bound.ServiceID, want)
	}
}

func TestHvsockInvalidServiceID(t *testing.T) {
	t.Parallel()
	if _, err := Listen("hvsock://not-a-guid"); err == nil || !strings.Contains(err.Error(), "invalid Hyper-V socket service ID") {
		t.Fatalf("hvsock with an invalid service ID: %v", err)
	} else if strings.Contains(err.Error(), "not-a-guid") {
		t.Fatalf("error contains the rejected service ID: %v", err)
	}
}
