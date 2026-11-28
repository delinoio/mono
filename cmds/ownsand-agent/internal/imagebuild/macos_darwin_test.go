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
	mu        sync.Mutex
	commands  [][]string
	provision func(context.Context) (int64, error)
	shutdown  func()
}

func (*firstBootGuest) CheckReady(context.Context, *connect.Request[ownsandv1.CheckReadyRequest]) (*connect.Response[ownsandv1.CheckReadyResponse], error) {
	return connect.NewResponse(&ownsandv1.CheckReadyResponse{HelperVersion: fixtureHelperVersion}), nil
}

func (g *firstBootGuest) Serve(ctx context.Context, stream *connect.BidiStream[ownsandv1.ServeRequest, ownsandv1.ServeResponse]) error {
	req, err := stream.Receive()
	if err != nil {
		return err
	}
	frame := req.GetFrame()
	command := frame.GetExecRequest().GetCommand()
	g.mu.Lock()
	g.commands = append(g.commands, command)
	g.mu.Unlock()
	if g.shutdown != nil && slices.Equal(command, []string{"/sbin/shutdown", "-h", "now"}) {
		g.shutdown()
		panic(http.ErrAbortHandler) // The guest disconnects without a shutdown reply.
	}
	var code int64
	if g.provision != nil {
		code, err = g.provision(ctx)
		if err != nil {
			return err
		}
	}
	exited := &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: code}}
	event := &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: exited}}
	return stream.Send(&ownsandv1.ServeResponse{Frame: datapath.MustNewFrame(frame.GetStreamId(), frame.GetExecRequest().GetSandboxId(), event)})
}

func dialFirstBootGuest(t *testing.T, guest *firstBootGuest) func(context.Context) (net.Conn, error) {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(ownsandv1connect.NewGuestServiceHandler(guest))
	srv := httptest.NewUnstartedServer(mux)
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	t.Cleanup(srv.Close)
	return func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}
}

func (g *firstBootGuest) receivedCommands() [][]string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.commands)
}

func TestMacOSImageFirstBootProvisioningFailure(t *testing.T) {
	t.Parallel()

	const guestOS = ownsandv1.GuestOs_GUEST_OS_MACOS
	const diagnostic = `imagebuild: provisioning command "/usr/sbin/networksetup" failed`
	firstCommand := []string{"/usr/sbin/networksetup", "-detectnewhardware"}
	tests := []struct {
		name        string
		contextErr  error
		code        int64
		rpcErr      error
		wantMessage string
	}{
		{name: "canceled", contextErr: context.Canceled},
		{name: "build deadline", contextErr: context.DeadlineExceeded},
		{name: "nonzero exit", code: 7, wantMessage: diagnostic + " (exit code 7)"},
		{
			name:        "RPC error",
			rpcErr:      connect.NewError(connect.CodeUnavailable, errors.New("guest helper unavailable")),
			wantMessage: diagnostic + " (exit code 0): unavailable: guest helper unavailable",
		},
		{
			name:        "RPC deadline with active build",
			rpcErr:      connect.NewError(connect.CodeDeadlineExceeded, errors.New("guest RPC deadline")),
			wantMessage: diagnostic + " (exit code 0): deadline_exceeded: guest RPC deadline",
		},
	}
	for _, tt := range tests {
		for _, existing := range []bool{true, false} {
			name := tt.name + "/first install"
			if existing {
				name = tt.name + "/replacement"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dir := filepath.Join(t.TempDir(), images.MacOSDir)
				build := images.BuildDir(dir)
				writeMacOSFixture(t, build, "staged")
				if existing {
					writeMacOSFixture(t, dir, "previous")
					if err := images.WriteMetadata(dir, images.Metadata{GuestOS: guestOS, GuestVersion: "previous"}); err != nil {
						t.Fatal(err)
					}
				}

				timeout := 10 * time.Second
				if tt.contextErr == context.DeadlineExceeded {
					timeout = 3 * time.Second
				}
				ctx, cancel := context.WithTimeout(t.Context(), timeout)
				defer cancel()
				states := make(chan vz.VirtualMachineState)
				defer close(states)
				exit := vzrt.WatchVMExit(states)
				guest := &firstBootGuest{
					provision: func(rpcCtx context.Context) (int64, error) {
						if tt.contextErr == nil {
							return tt.code, tt.rpcErr
						}
						// Hold the reply once the helper has recorded the request.
						if tt.contextErr == context.Canceled {
							cancel()
						}
						<-rpcCtx.Done()
						return 0, rpcCtx.Err()
					},
				}
				dial := dialFirstBootGuest(t, guest)
				logger := slog.New(slog.NewTextHandler(io.Discard, nil))
				err := finishMacOSImage(ctx, dir, images.Metadata{GuestOS: guestOS}, "", func() (string, error) {
					return provisionAndShutdownMacOS(ctx, dial, exit, logger, time.Now(), 100*time.Millisecond)
				})
				if tt.contextErr != nil {
					if !errors.Is(err, tt.contextErr) {
						t.Errorf("build error = %v, want %v", err, tt.contextErr)
					}
				} else if ctx.Err() != nil || err == nil || !strings.Contains(err.Error(), tt.wantMessage) {
					t.Errorf("build context error = %v, build error = %v, want active context and %q", ctx.Err(), err, tt.wantMessage)
				}
				if commands := guest.receivedCommands(); !slices.EqualFunc(commands, [][]string{firstCommand}, slices.Equal[[]string]) {
					t.Errorf("guest command sequence = %q, want only %q", commands, firstCommand)
				}
				if _, err := os.Stat(filepath.Join(build, images.MetadataFile)); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("staged metadata stat error = %v, want os.ErrNotExist", err)
				}
				if existing {
					assertMacOSFixture(t, dir, "previous", "previous")
				} else if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("destination stat error = %v, want os.ErrNotExist", err)
				}
			})
		}
	}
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
			dial := dialFirstBootGuest(t, guest)
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			err := finishMacOSImage(ctx, dir, images.Metadata{GuestOS: guestOS}, "", func() (string, error) {
				return provisionAndShutdownMacOS(ctx, dial, exit, logger, time.Now(), 100*time.Millisecond)
			})
			gotCommands := guest.receivedCommands()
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
