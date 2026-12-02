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

const fixtureHelperVersion = "first-boot-fixture"

type firstBootGuest struct {
	ownsandv1connect.UnimplementedGuestServiceHandler
	mu       sync.Mutex
	commands [][]string
	shutdown func()
	// ready runs before CheckReady replies; a test uses it to stop the VM at
	// the moment the guest answers.
	ready func()
}

func (g *firstBootGuest) CheckReady(context.Context, *connect.Request[ownsandv1.CheckReadyRequest]) (*connect.Response[ownsandv1.CheckReadyResponse], error) {
	if g.ready != nil {
		g.ready()
	}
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
			err := finishMacOSImage(ctx, dir, images.Metadata{GuestOS: guestOS}, "", os.Remove, func() (string, error) {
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

// TestMacOSImageFirstBootRejectsReadinessAfterVMExit checks that a successful
// readiness reply does not start provisioning when the VM has already exited.
// The loop covers the random choice of a select with two ready cases.
func TestMacOSImageFirstBootRejectsReadinessAfterVMExit(t *testing.T) {
	t.Parallel()
	for range 50 {
		states := make(chan vz.VirtualMachineState, 1)
		exit := vzrt.WatchVMExit(states)
		guest := &firstBootGuest{ready: func() { states <- vz.VirtualMachineStateStopped }}
		mux := http.NewServeMux()
		mux.Handle(ownsandv1connect.NewGuestServiceHandler(guest))
		srv := httptest.NewUnstartedServer(mux)
		srv.Config.Protocols = new(http.Protocols)
		srv.Config.Protocols.SetUnencryptedHTTP2(true)
		srv.Start()
		dial := func(ctx context.Context) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", srv.Listener.Addr().String())
		}
		logger := slog.New(slog.NewTextHandler(io.Discard, nil))
		_, err := provisionAndShutdownMacOS(t.Context(), dial, exit, logger, time.Now(), 100*time.Millisecond)
		srv.Close()
		close(states)
		if err == nil || !strings.Contains(err.Error(), "the guest stopped during its first boot") {
			t.Fatalf("build error = %v, want the first-boot-stopped error", err)
		}
		guest.mu.Lock()
		commands := slices.Clone(guest.commands)
		guest.mu.Unlock()
		if len(commands) != 0 {
			t.Fatalf("guest commands = %q, want none", commands)
		}
	}
}

// holdRestoreImageSeams replaces the native restore image calls with fixtures
// that block until release is closed, and restores them after the test.
func holdRestoreImageSeams(t *testing.T) (started <-chan struct{}, release chan struct{}) {
	t.Helper()
	startedCh := make(chan struct{}, 2)
	release = make(chan struct{})
	origLookup, origLoad := lookupLatestRestoreImageURL, loadRestoreImageFromPath
	t.Cleanup(func() {
		close(release)
		lookupLatestRestoreImageURL, loadRestoreImageFromPath = origLookup, origLoad
	})
	lookupLatestRestoreImageURL = func() (string, error) {
		startedCh <- struct{}{}
		<-release
		return "", errors.New("native lookup failed after release")
	}
	loadRestoreImageFromPath = func(string) (*vz.MacOSRestoreImage, error) {
		startedCh <- struct{}{}
		<-release
		return nil, errors.New("native load failed after release")
	}
	return startedCh, release
}

func TestDownloadRestoreImageHonorsCancelDuringLookup(t *testing.T) {
	//nolint:paralleltest // Not parallel: the test replaces package-level native call seams.
	started, _ := holdRestoreImageSeams(t)
	ctx, cancel := context.WithCancel(t.Context())
	errc := make(chan error, 1)
	go func() {
		errc <- downloadRestoreImage(ctx, filepath.Join(t.TempDir(), "restore.ipsw"), slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	<-started
	cancel()
	select {
	case err := <-errc:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v; want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("downloadRestoreImage did not return after cancel during the lookup")
	}
}

func TestBuildAndInstallMacOSHonorsCancelDuringRestoreImageLoad(t *testing.T) {
	//nolint:paralleltest // Not parallel: the test replaces package-level native call seams.
	started, _ := holdRestoreImageSeams(t)
	ctx, cancel := context.WithCancel(t.Context())
	build := t.TempDir()
	errc := make(chan error, 1)
	go func() {
		errc <- buildAndInstallMacOS(ctx, t.TempDir(), build, Options{IPSW: filepath.Join(build, "restore.ipsw")}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	<-started
	cancel()
	select {
	case err := <-errc:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v; want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("buildAndInstallMacOS did not return after cancel during the restore image load")
	}
	// The installer never started, so it created no disk files.
	if _, err := os.Stat(filepath.Join(build, images.MacOSDisk)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the macOS disk exists after cancel: %v", err)
	}
}

func TestBuildAndInstallMacOSPropagatesOrdinaryRestoreImageLoadError(t *testing.T) {
	//nolint:paralleltest // Not parallel: the test replaces package-level native call seams.
	orig := loadRestoreImageFromPath
	t.Cleanup(func() { loadRestoreImageFromPath = orig })
	want := errors.New("bad restore image")
	loadRestoreImageFromPath = func(string) (*vz.MacOSRestoreImage, error) { return nil, want }
	build := t.TempDir()
	err := buildAndInstallMacOS(t.Context(), t.TempDir(), build, Options{IPSW: filepath.Join(build, "restore.ipsw")}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if !errors.Is(err, want) || errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v; want the load error", err)
	}
}
