// SPDX-License-Identifier: FSL-1.1-ALv2

package management

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"github.com/delinoio/mono/go/uuidv7"
	"golang.org/x/sys/windows"
)

func TestPipeSecurityAllowsOnlySystemAndDesktopOwner(t *testing.T) {
	t.Parallel()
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

func TestDesktopPipeRecoveryServesStatus(t *testing.T) {
	t.Parallel()
	path := testPipeName(t, desktopPipe)
	s := fixture(t, io.Discard)
	firstAttempt := make(chan struct{})
	bound := make(chan struct{})
	s.listener = newDesktopPipeListener(t.Context(), path, s.logger, func() (net.Listener, error) {
		select {
		case <-firstAttempt:
			listener, err := winio.ListenPipe(path, nil)
			if err == nil {
				close(bound)
			}
			return listener, err
		default:
			close(firstAttempt)
			return nil, windows.ERROR_ACCESS_DENIED
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	s.cancel = cancel
	t.Cleanup(s.Close)
	s.workers.Go(func() { s.serve(ctx) })
	select {
	case <-bound:
	case <-ctx.Done():
		t.Fatal("desktop listener did not recover after a bind error")
	}
	conn, err := winio.DialPipeContext(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(conn).Encode(request{Action: status}); err != nil {
		t.Fatal(err)
	}
	var reply response
	if err := json.NewDecoder(conn).Decode(&reply); err != nil {
		t.Fatal(err)
	}
	if reply.Error != "" || !reply.Supported || reply.DeviceID != "" {
		t.Fatalf("unexpected status: %+v", reply)
	}
}

func TestDesktopPipeCloseStopsBindRetry(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		listener := newDesktopPipeListener(t.Context(), desktopPipe, slog.New(slog.DiscardHandler), func() (net.Listener, error) {
			attempts++
			return nil, windows.ERROR_ACCESS_DENIED
		})
		t.Cleanup(func() { listener.Close() })
		done := make(chan error, 1)
		go func() {
			_, err := listener.Accept()
			done <- err
		}()
		synctest.Wait()
		if attempts != 1 {
			t.Fatalf("bind attempts before Close: %d", attempts)
		}
		if err := listener.Close(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		select {
		case err := <-done:
			if !errors.Is(err, net.ErrClosed) {
				t.Fatalf("Accept after Close: %v", err)
			}
		default:
			t.Fatal("desktop listener did not stop retrying immediately")
		}
	})
}

func TestProtectedInstancePipeRequiresAdministrator(t *testing.T) {
	t.Parallel()
	if windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("requires an unelevated Windows process")
	}
	listener, err := claimPipe(testPipeName(t, instancePipe))
	if err == nil {
		listener.Close()
	}
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("creating a protected instance pipe as an ordinary user: %v", err)
	}
}

func TestProtectedInstancePipeExcludesSecondClaim(t *testing.T) {
	t.Parallel()
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("requires an elevated Windows process")
	}
	path := testPipeName(t, instancePipe)
	first, err := claimPipe(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := claimPipe(path)
	if err == nil {
		second.Close()
		t.Fatal("second instance claimed a live lock")
	}
}

func testPipeName(t *testing.T, prefix string) string {
	t.Helper()
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	return prefix + "-test-" + id
}
