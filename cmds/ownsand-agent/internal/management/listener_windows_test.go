// SPDX-License-Identifier: FSL-1.1-ALv2

package management

import (
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"testing"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func TestPipeSecurityAllowsOnlySystemAndDesktopOwner(t *testing.T) {
	const principal = "S-1-5-21-123-456-789-1001"
	raw, err := pipeSecurity(principal)
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := windows.SecurityDescriptorFromString(raw)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := descriptor.Owner()
	if err != nil || !owner.IsWellKnown(windows.WinLocalSystemSid) {
		t.Fatalf("unexpected pipe owner: %v %v", owner, err)
	}
	acl, _, err := descriptor.DACL()
	if err != nil || acl == nil || acl.AceCount != 2 {
		t.Fatalf("unexpected pipe ACL: %v %v", acl, err)
	}
	var desktop, system bool
	for i := range acl.AceCount {
		var entry *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, uint32(i), &entry); err != nil {
			t.Fatal(err)
		}
		sid := (*windows.SID)(unsafe.Pointer(&entry.SidStart))
		if entry.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			t.Fatal("expected an allow entry")
		}
		if sid.IsWellKnown(windows.WinLocalSystemSid) {
			system = true
		}
		if sid.String() == principal {
			desktop = true
			if entry.Mask != 0x0012019b || entry.Mask&windows.FILE_APPEND_DATA != 0 {
				t.Fatalf("unsafe client rights %x", entry.Mask)
			}
		}
	}
	if !desktop || !system {
		t.Fatal("unexpected pipe principals")
	}
	if _, err := pipeSecurity(principal + ")(A;;GA;;;WD"); err == nil {
		t.Fatal("noncanonical principal accepted")
	}
}

// The test owns the name through its own pipe, as another user's process
// would. The descriptor leaves out the SYSTEM owner that only the service can
// assign.
func TestDesktopPipeHeldByAnotherProcessRecovers(t *testing.T) {
	const sd = "D:P(A;;GA;;;WD)"
	path := fmt.Sprintf(`\\.\pipe\ownsand-agent-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	squatter, err := winio.ListenPipe(path, &winio.PipeConfig{SecurityDescriptor: sd})
	if err != nil {
		t.Fatal(err)
	}
	released := false
	defer func() {
		if !released {
			squatter.Close()
		}
	}()
	listener := listenDesktop(path, sd, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	defer listener.Close()
	accepted := make(chan error, 1)
	var server net.Conn
	go func() {
		var err error
		server, err = listener.Accept()
		accepted <- err
	}()
	if err := squatter.Close(); err != nil {
		t.Fatal(err)
	}
	released = true
	deadline := time.Now().Add(time.Minute)
	for {
		timeout := time.Second
		client, err := winio.DialPipe(path, &timeout)
		if err == nil {
			defer client.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("desktop pipe did not recover: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	select {
	case err := <-accepted:
		if err != nil {
			t.Fatal(err)
		}
		server.Close()
	case <-time.After(time.Minute):
		t.Fatal("no accepted connection")
	}
}

func TestClaimExcludesASecondInstance(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("the protected pipe prefix requires an elevated process")
	}
	first, err := Claim()
	if err != nil {
		t.Skipf("an agent already holds the claim: %v", err)
	}
	defer first.Close()
	if second, err := Claim(); err == nil {
		second.Close()
		t.Fatal("a second instance claimed the machine")
	}
}
