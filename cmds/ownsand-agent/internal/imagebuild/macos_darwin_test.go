// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo && arm64

package imagebuild

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/Code-Hex/vz/v3"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/vzrt"
	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

func TestMacOSRestoreImageBuildCancellation(t *testing.T) {
	t.Parallel()
	const guestOS = ownsandv1.GuestOs_GUEST_OS_MACOS

	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests.Add(1)
	}))
	defer server.Close()

	for _, tt := range []struct {
		name     string
		previous bool
		wantErr  error
	}{
		{name: "cancel first build", wantErr: context.Canceled},
		{name: "cancel replacement", previous: true, wantErr: context.Canceled},
		{name: "deadline first build", wantErr: context.DeadlineExceeded},
		{name: "deadline replacement", previous: true, wantErr: context.DeadlineExceeded},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, images.MacOSDir)
			if tt.previous {
				writeMacOSFixture(t, dir, "previous")
				if err := images.WriteMetadata(dir, images.Metadata{GuestOS: guestOS, GuestVersion: "previous"}); err != nil {
					t.Fatal(err)
				}
			}
			prepared, err := Prepare(Options{GuestOS: guestOS, GuestBinary: fakeGuestBinary(t, guestOS)})
			if err != nil {
				t.Fatal(err)
			}

			entered := make(chan struct{})
			release := make(chan struct{})
			releaseLookup := sync.OnceFunc(func() { close(release) })
			defer releaseLookup()
			lookupReturned := make(chan struct{})
			lookup := func() (string, error) {
				close(entered)
				<-release
				defer close(lookupReturned)
				return server.URL, nil
			}
			var installs atomic.Int32
			prepared.build = func(ctx context.Context, dir string, opts Options) error {
				return buildMacOSWithRestoreImage(ctx, dir, opts.IPSW, opts.Logger, lookup, func(string, string) error {
					installs.Add(1)
					return errors.New("unexpected installation")
				})
			}

			testCtx, stop := context.WithTimeout(t.Context(), 45*time.Second)
			defer stop()
			ctx, cancel := context.WithCancel(testCtx)
			if tt.wantErr == context.DeadlineExceeded {
				cancel()
				ctx, cancel = context.WithTimeout(testCtx, 3*time.Second)
			}
			defer cancel()
			logger := discardLogger()
			done := make(chan error, 1)
			go func() { done <- prepared.Build(ctx, root, logger) }()
			select {
			case <-entered:
			case err := <-done:
				t.Fatalf("build returned before lookup started: %v", err)
			case <-testCtx.Done():
				t.Fatal("lookup did not start")
			}

			if _, err := os.Stat(images.BuildDir(dir)); err != nil {
				t.Fatalf("staging during lookup: %v", err)
			}
			if err := withBuildLock(dir, logger, func() error { return nil }); !errors.Is(err, ErrBuildInProgress) {
				t.Fatalf("build lock during lookup = %v, want build in progress", err)
			}
			if tt.wantErr == context.Canceled {
				cancel()
			}
			select {
			case err := <-done:
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("build error = %v, want %v", err, tt.wantErr)
				}
			case <-testCtx.Done():
				t.Fatal("build did not return with lookup still pending")
			}
			if _, err := os.Stat(images.BuildDir(dir)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("staging after cancellation = %v, want os.ErrNotExist", err)
			}
			if err := withBuildLock(dir, logger, func() error { return nil }); err != nil {
				t.Errorf("reacquire build lock: %v", err)
			}
			if tt.previous {
				assertMacOSFixture(t, dir, "previous", "previous")
			} else if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("first build destination = %v, want os.ErrNotExist", err)
			}

			releaseLookup()
			select {
			case <-lookupReturned:
			case <-testCtx.Done():
				t.Fatal("lookup fixture did not return after release")
			}
			if got := installs.Load(); got != 0 {
				t.Errorf("install calls = %d, want 0", got)
			}
		})
	}
	if got := requests.Load(); got != 0 {
		t.Errorf("HTTP requests from canceled builds = %d, want 0", got)
	}
}

func TestMacOSRestoreImageBuildInputs(t *testing.T) {
	t.Parallel()
	const contents = "restore image fixture"
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet {
			t.Errorf("download method = %q, want GET", r.Method)
		}
		io.WriteString(w, contents)
	}))
	defer server.Close()

	lookupErr := errors.New("restore image lookup failed")
	for _, tt := range []struct {
		name         string
		explicitIPSW bool
		lookupErr    error
		wantRequests int32
	}{
		{name: "download", wantRequests: 1},
		{name: "lookup error", lookupErr: lookupErr},
		{name: "local IPSW", explicitIPSW: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, images.MacOSDir)
			var ipsw string
			if tt.explicitIPSW {
				ipsw = filepath.Join(root, "operator.ipsw")
				if err := os.WriteFile(ipsw, []byte(contents), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var lookups atomic.Int32
			lookup := func() (string, error) {
				lookups.Add(1)
				return server.URL, tt.lookupErr
			}
			installCalled := false
			stopInstall := errors.New("stop after restore image selection")
			before := requests.Load()
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			err := buildMacOSWithRestoreImage(ctx, dir, ipsw, discardLogger(), lookup, func(build, restoreImage string) error {
				installCalled = true
				wantPath := ipsw
				if wantPath == "" {
					wantPath = filepath.Join(build, "restore.ipsw")
				}
				if restoreImage != wantPath {
					t.Errorf("installer restore image = %q, want %q", restoreImage, wantPath)
				}
				if got, err := os.ReadFile(restoreImage); err != nil || string(got) != contents {
					t.Errorf("restore image contents = %q, %v", got, err)
				}
				return stopInstall
			})
			wantErr := tt.lookupErr
			if wantErr == nil {
				wantErr = stopInstall
			}
			if !errors.Is(err, wantErr) || installCalled != (tt.lookupErr == nil) {
				t.Errorf("build error = %v, want %v; install called = %t", err, wantErr, installCalled)
			}
			wantLookups := int32(1)
			if tt.explicitIPSW {
				wantLookups = 0
			}
			if got := lookups.Load(); got != wantLookups {
				t.Errorf("lookup calls = %d, want %d", got, wantLookups)
			}
			if got := requests.Load() - before; got != tt.wantRequests {
				t.Errorf("HTTP requests = %d, want %d", got, tt.wantRequests)
			}
		})
	}
}

const fixtureHelperVersion = "first-boot-fixture"

type firstBootGuest struct {
	ownsandv1connect.UnimplementedGuestServiceHandler
	mu       sync.Mutex
	commands [][]string
	shutdown func()
}

func (*firstBootGuest) CheckReady(context.Context, *connect.Request[ownsandv1.CheckReadyRequest]) (*connect.Response[ownsandv1.CheckReadyResponse], error) {
	return connect.NewResponse(&ownsandv1.CheckReadyResponse{HelperVersion: fixtureHelperVersion}), nil
}

func (g *firstBootGuest) Serve(_ context.Context, stream *connect.BidiStream[ownsandv1.ServeRequest, ownsandv1.ServeResponse]) error {
	req, err := stream.Receive()
	if err != nil {
		return err
	}
	frame := req.GetFrame()
	command := frame.GetExecRequest().GetCommand()
	g.mu.Lock()
	g.commands = append(g.commands, command)
	g.mu.Unlock()
	if slices.Equal(command, []string{"/sbin/shutdown", "-h", "now"}) {
		g.shutdown()
		panic(http.ErrAbortHandler) // The guest disconnects without a shutdown reply.
	}
	exited := &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}}
	event := &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: exited}}
	return stream.Send(&ownsandv1.ServeResponse{Frame: datapath.MustNewFrame(frame.GetStreamId(), frame.GetExecRequest().GetSandboxId(), event)})
}

func TestMacOSImageFirstBootShutdown(t *testing.T) {
	const guestOS = ownsandv1.GuestOs_GUEST_OS_MACOS
	// Keep the expected sequence independent of the builder's command list.
	wantCommands := [][]string{
		{"/usr/sbin/networksetup", "-detectnewhardware"},
		{"/bin/sh", "-c", "/usr/sbin/networksetup -listnetworkserviceorder | /usr/bin/grep -q 'Device: en'"},
		{"/usr/bin/pmset", "-a", "sleep", "0", "displaysleep", "0", "disksleep", "0"},
		{"/usr/bin/mdutil", "-a", "-i", "off"},
		{"/usr/bin/defaults", "write", "/Library/Preferences/com.apple.SoftwareUpdate", "AutomaticCheckEnabled", "-bool", "false"},
		{"/usr/bin/defaults", "write", "/Library/Preferences/com.apple.SoftwareUpdate", "AutomaticDownload", "-bool", "false"},
		{"/bin/sync"},
		{"/sbin/shutdown", "-h", "now"},
	}
	tests := []struct {
		name       string
		states     []vz.VirtualMachineState
		cancel     bool
		missingAux bool
		err        string
	}{
		{name: "stopped", states: []vz.VirtualMachineState{vz.VirtualMachineStateStopped}},
		{
			name:       "stopped with incomplete stage",
			states:     []vz.VirtualMachineState{vz.VirtualMachineStateStopped},
			missingAux: true,
			err:        images.MacOSAuxStorage,
		},
		{name: "VM error", states: []vz.VirtualMachineState{vz.VirtualMachineStateError}, err: "the first-boot VM failed during shutdown (VirtualMachineStateError)"},
		{name: "timeout", states: []vz.VirtualMachineState{vz.VirtualMachineStateStopping}, err: "the guest did not shut down"},
		{name: "canceled", cancel: true, err: context.Canceled.Error()},
		{name: "canceled with stopped state", states: []vz.VirtualMachineState{vz.VirtualMachineStateStopped}, cancel: true, err: context.Canceled.Error()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), images.MacOSDir)
			build := images.BuildDir(dir)
			writeMacOSFixture(t, dir, "previous")
			writeMacOSFixture(t, build, "staged")
			if tt.missingAux {
				if err := os.Remove(filepath.Join(build, images.MacOSAuxStorage)); err != nil {
					t.Fatal(err)
				}
			}
			if err := images.WriteMetadata(dir, images.Metadata{GuestOS: guestOS, GuestVersion: "previous"}); err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			states := make(chan vz.VirtualMachineState, 1)
			exit := vzrt.WatchVMExit(states)
			t.Cleanup(func() { close(states) })
			guest := &firstBootGuest{
				shutdown: func() {
					if tt.cancel {
						cancel()
					}
					for _, state := range tt.states {
						states <- state
					}
				},
			}
			mux := http.NewServeMux()
			mux.Handle(ownsandv1connect.NewGuestServiceHandler(guest))
			srv := httptest.NewUnstartedServer(mux)
			srv.Config.Protocols = new(http.Protocols)
			srv.Config.Protocols.SetUnencryptedHTTP2(true)
			srv.Start()
			t.Cleanup(srv.Close)
			dial := func(ctx context.Context) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "tcp", srv.Listener.Addr().String())
			}
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			err := finishMacOSImage(ctx, dir, images.Metadata{GuestOS: guestOS}, "", func() (string, error) {
				return provisionAndShutdownMacOS(ctx, dial, exit, logger, time.Now(), 100*time.Millisecond)
			})
			guest.mu.Lock()
			gotCommands := slices.Clone(guest.commands)
			guest.mu.Unlock()
			if !slices.EqualFunc(gotCommands, wantCommands, slices.Equal[[]string]) {
				t.Fatalf("guest command sequence = %q, want %q (build error: %v)", gotCommands, wantCommands, err)
			}
			if tt.err == "" {
				if err != nil {
					t.Fatal(err)
				}
				assertMacOSFixture(t, dir, fixtureHelperVersion, "staged")
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.err) {
				t.Fatalf("build error = %v, want %q", err, tt.err)
			}
			if tt.cancel && !errors.Is(err, context.Canceled) {
				t.Fatalf("build error = %v, want context.Canceled", err)
			}
			if tt.missingAux {
				metadata, err := images.ReadMetadata(build)
				if err != nil || metadata.GuestVersion != fixtureHelperVersion {
					t.Fatalf("staged metadata = %+v, %v, want first boot helper version", metadata, err)
				}
			} else if _, err := os.Stat(filepath.Join(build, images.MetadataFile)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("staged metadata stat error = %v, want os.ErrNotExist", err)
			}
			assertMacOSFixture(t, dir, "previous", "previous")
		})
	}
}
