// SPDX-License-Identifier: FSL-1.1-ALv2

package management

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"slices"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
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

func TestDesktopPipeRecoveryServesStatus(t *testing.T) { //nolint:paralleltest // Replaces the desktop pipe binder.
	path := testPipeName(t, `\\.\pipe\ownsand-management-test`)
	var log bytes.Buffer
	f := fixture(t, &log)
	const principal = "S-1-5-21-123-456-789-1001"
	if err := os.WriteFile(f.st.Path(grantFile), []byte(principal+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	f.cfg.Runtime = config.RuntimeKindHyperV

	original := openDesktopPipe
	t.Cleanup(func() { openDesktopPipe = original })
	bound := make(chan struct{})
	attempts := 0
	openDesktopPipe = func(name string, _ *winio.PipeConfig) (net.Listener, error) {
		if name != desktopPipe {
			t.Errorf("unexpected desktop pipe: %q", name)
		}
		attempts++
		if attempts == 1 {
			return nil, windows.ERROR_ACCESS_DENIED
		}
		listener, err := winio.ListenPipe(path, nil)
		if err == nil {
			close(bound)
		}
		return listener, err
	}
	s, err := Start(t.Context(), f.cfg, f.st, f.logger)
	if err != nil {
		t.Fatalf("start with a desktop bind error: %v", err)
	}
	t.Cleanup(s.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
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
	if reply.Error != "" || reply.Version == "" || reply.DeviceID != "" {
		t.Fatalf("unexpected status: %+v", reply)
	}
	s.Close()
	var events []string
	decoder := json.NewDecoder(&log)
	for {
		var event struct {
			Message string `json:"msg"`
			Pipe    string `json:"pipe"`
		}
		if err := decoder.Decode(&event); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		switch event.Message {
		case "desktop_listener_unavailable", "desktop_listener_recovered":
			if event.Pipe != desktopPipe {
				t.Errorf("%s reported pipe %q, want %q", event.Message, event.Pipe, desktopPipe)
			}
			events = append(events, event.Message)
		}
	}
	if !slices.Equal(events, []string{"desktop_listener_unavailable", "desktop_listener_recovered"}) {
		t.Fatalf("unexpected desktop listener events: %v", events)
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

func TestDesktopPipeCancellationDoesNotFailService(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		logger := slog.New(slog.DiscardHandler)
		listener := newDesktopPipeListener(ctx, desktopPipe, logger, func() (net.Listener, error) {
			return nil, windows.ERROR_ACCESS_DENIED
		})
		s := &Service{listener: listener, logger: logger, failed: make(chan error, 1)}
		t.Cleanup(func() { listener.Close() })
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.serve(ctx)
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("desktop service did not stop during a bind retry")
		}
		select {
		case err := <-s.failed:
			t.Fatalf("desktop service reported a failure during shutdown: %v", err)
		default:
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
