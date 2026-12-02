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

const fixtureHelperVersion = "first-boot-fixture"

type firstBootGuest struct {
	ownsandv1connect.UnimplementedGuestServiceHandler
	mu       sync.Mutex
	commands [][]string
	shutdown func()
	// blockOn, when set, makes the guest hold the command with this first
	// element open until the RPC context ends, after signaling blocked.
	blockOn string
	blocked chan struct{}
	// failOn, when set, makes the guest exit that command with failCode.
	failOn   string
	failCode int32
	// rpcErrOn, when set, makes the guest end the RPC of that command with an
	// error and no terminal event.
	rpcErrOn string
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
	if slices.Equal(command, []string{"/sbin/shutdown", "-h", "now"}) {
		g.shutdown()
		panic(http.ErrAbortHandler) // The guest disconnects without a shutdown reply.
	}
	if g.blockOn != "" && command[0] == g.blockOn {
		g.blocked <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	}
	if g.rpcErrOn != "" && command[0] == g.rpcErrOn {
		return connect.NewError(connect.CodeInternal, errors.New("guest rpc failure"))
	}
	var code int32
	if g.failOn != "" && command[0] == g.failOn {
		code = g.failCode
	}
	exited := &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: int64(code)}}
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

func TestMacOSImageProvisioningCommandFailures(t *testing.T) {
	const guestOS = ownsandv1.GuestOs_GUEST_OS_MACOS
	const (
		detectHardware = "/usr/sbin/networksetup"
		pmset          = "/usr/bin/pmset"
	)
	tests := []struct {
		name string
		// guest configures the fixture; blocked is its blocked channel.
		guest *firstBootGuest
		// cancel cancels the parent after the guest holds a command open.
		cancel bool
		// deadline gives the parent a bounded deadline that expires while the
		// guest holds a command open.
		deadline time.Duration
		// noPrevious runs the build without an installed image.
		noPrevious bool
		// wantCommands is how many provisioning commands the guest receives.
		wantCommands int
		wantErr      []string
	}{
		{
			name:         "canceled while a provisioning command runs",
			guest:        &firstBootGuest{blockOn: pmset, blocked: make(chan struct{}, 1)},
			cancel:       true,
			wantCommands: 3,
			wantErr:      []string{pmset, "interrupted"},
		},
		{
			name:         "canceled during the first provisioning command",
			guest:        &firstBootGuest{blockOn: detectHardware, blocked: make(chan struct{}, 1)},
			cancel:       true,
			wantCommands: 1,
			wantErr:      []string{detectHardware, "interrupted"},
		},
		{
			name:         "canceled during the first provisioning command without a previous image",
			guest:        &firstBootGuest{blockOn: detectHardware, blocked: make(chan struct{}, 1)},
			cancel:       true,
			noPrevious:   true,
			wantCommands: 1,
			wantErr:      []string{detectHardware, "interrupted"},
		},
		{
			name:         "deadline expires during the first provisioning command",
			guest:        &firstBootGuest{blockOn: detectHardware, blocked: make(chan struct{}, 1)},
			deadline:     3 * time.Second,
			wantCommands: 1,
			wantErr:      []string{detectHardware, "interrupted"},
		},
		{
			name:         "deadline expires during the first provisioning command without a previous image",
			guest:        &firstBootGuest{blockOn: detectHardware, blocked: make(chan struct{}, 1)},
			deadline:     3 * time.Second,
			noPrevious:   true,
			wantCommands: 1,
			wantErr:      []string{detectHardware, "interrupted"},
		},
		{
			name:         "nonzero exit names the command and code",
			guest:        &firstBootGuest{failOn: "/usr/bin/mdutil", failCode: 7},
			wantCommands: 4,
			wantErr:      []string{"/usr/bin/mdutil", "exit code 7"},
		},
		{
			name:         "guest RPC error keeps the command diagnostic",
			guest:        &firstBootGuest{rpcErrOn: "/usr/bin/mdutil"},
			wantCommands: 4,
			wantErr:      []string{"/usr/bin/mdutil", "provisioning command", "guest rpc failure"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), images.MacOSDir)
			build := images.BuildDir(dir)
			writeMacOSFixture(t, build, "staged")
			if !tt.noPrevious {
				writeMacOSFixture(t, dir, "previous")
				if err := images.WriteMetadata(dir, images.Metadata{GuestOS: guestOS, GuestVersion: "previous"}); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tt.deadline > 0 {
				var stop context.CancelFunc
				ctx, stop = context.WithTimeout(ctx, tt.deadline)
				defer stop()
			}
			states := make(chan vz.VirtualMachineState, 1)
			exit := vzrt.WatchVMExit(states)
			t.Cleanup(func() { close(states) })
			mux := http.NewServeMux()
			mux.Handle(ownsandv1connect.NewGuestServiceHandler(tt.guest))
			srv := httptest.NewUnstartedServer(mux)
			srv.Config.Protocols = new(http.Protocols)
			srv.Config.Protocols.SetUnencryptedHTTP2(true)
			srv.Start()
			t.Cleanup(srv.Close)
			dial := func(ctx context.Context) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "tcp", srv.Listener.Addr().String())
			}
			if tt.cancel {
				go func() {
					select {
					case <-tt.guest.blocked:
						cancel()
					case <-ctx.Done():
					}
				}()
			}
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			done := make(chan error, 1)
			go func() {
				done <- finishMacOSImage(ctx, dir, images.Metadata{GuestOS: guestOS}, "", os.Remove, func() (string, error) {
					return provisionAndShutdownMacOS(ctx, dial, exit, logger, time.Now(), 100*time.Millisecond)
				})
			}()
			var err error
			select {
			case err = <-done:
			case <-time.After(30 * time.Second):
				t.Fatal("the build did not return")
			}
			if err == nil {
				t.Fatal("build error = nil, want a provisioning failure")
			}
			for _, want := range tt.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("build error = %v, want it to contain %q", err, want)
				}
			}
			if got := errors.Is(err, context.Canceled); got != tt.cancel {
				t.Fatalf("errors.Is(%v, context.Canceled) = %t, want %t", err, got, tt.cancel)
			}
			if got, want := errors.Is(err, context.DeadlineExceeded), tt.deadline > 0; got != want {
				t.Fatalf("errors.Is(%v, context.DeadlineExceeded) = %t, want %t", err, got, want)
			}
			// The guest receives no provisioning command after the failed one
			// and no shutdown command.
			tt.guest.mu.Lock()
			gotCommands := slices.Clone(tt.guest.commands)
			tt.guest.mu.Unlock()
			if len(gotCommands) != tt.wantCommands {
				t.Fatalf("guest received %d commands %q, want %d", len(gotCommands), gotCommands, tt.wantCommands)
			}
			for _, command := range gotCommands {
				if slices.Equal(command, []string{"/sbin/shutdown", "-h", "now"}) {
					t.Fatalf("guest received the shutdown command after a failed provisioning command: %q", gotCommands)
				}
			}
			// The build neither wrote staged metadata nor published the image.
			if _, err := os.Stat(filepath.Join(build, images.MetadataFile)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("staged metadata stat error = %v, want os.ErrNotExist", err)
			}
			if tt.noPrevious {
				if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("installed image stat error = %v, want os.ErrNotExist", err)
				}
				return
			}
			assertMacOSFixture(t, dir, "previous", "previous")
		})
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

// gatedLookup replaces the restore image lookup with a fixture that signals
// its entry, waits on a gate and then returns url or lookupErr. It counts the
// calls and closes returned when the fixture has delivered its result.
type gatedLookup struct {
	started  chan struct{}
	gate     chan struct{}
	returned chan struct{}
	calls    atomic.Int32
	once     sync.Once
}

func holdLookup(t *testing.T, url string, lookupErr error) *gatedLookup {
	t.Helper()
	g := &gatedLookup{started: make(chan struct{}, 1), gate: make(chan struct{}), returned: make(chan struct{})}
	orig := lookupLatestRestoreImageURL
	t.Cleanup(func() {
		g.open() // never leave the fixture goroutine blocked
		lookupLatestRestoreImageURL = orig
	})
	lookupLatestRestoreImageURL = func() (string, error) {
		g.calls.Add(1)
		g.started <- struct{}{}
		<-g.gate
		defer close(g.returned)
		return url, lookupErr
	}
	return g
}

func (g *gatedLookup) open() { g.once.Do(func() { close(g.gate) }) }

// countingRestoreServer serves a small restore image and counts the requests.
func countingRestoreServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("restore image bytes"))
	}))
	t.Cleanup(server.Close)
	return server, &hits
}

func TestMacOSBuildHonorsContextEndDuringRestoreImageLookup(t *testing.T) {
	for _, tt := range []struct {
		name     string
		previous bool
		newCtx   func(t *testing.T) (context.Context, func())
		want     error
		// end cancels the context after the lookup started; without it, the
		// deadline ends the context.
		end bool
	}{
		{name: "cancel/replacement", previous: true, want: context.Canceled, end: true, newCtx: func(t *testing.T) (context.Context, func()) {
			ctx, cancel := context.WithCancel(t.Context())
			return ctx, cancel
		}},
		{name: "cancel/first install", want: context.Canceled, end: true, newCtx: func(t *testing.T) (context.Context, func()) {
			ctx, cancel := context.WithCancel(t.Context())
			return ctx, cancel
		}},
		{name: "deadline/replacement", previous: true, want: context.DeadlineExceeded, newCtx: func(t *testing.T) (context.Context, func()) {
			ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
			return ctx, cancel
		}},
		{name: "deadline/first install", want: context.DeadlineExceeded, newCtx: func(t *testing.T) (context.Context, func()) {
			ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
			return ctx, cancel
		}},
	} {
		t.Run(tt.name, func(t *testing.T) { //nolint:paralleltest // Not parallel: the test replaces the package-level lookup seam.
			server, hits := countingRestoreServer(t)
			lookup := holdLookup(t, server.URL, nil)
			root := t.TempDir()
			dir := filepath.Join(root, images.MacOSDir)
			if tt.previous {
				writeMacOSFixture(t, dir, "previous")
				if err := images.WriteMetadata(dir, images.Metadata{GuestOS: ownsandv1.GuestOs_GUEST_OS_MACOS, GuestVersion: "previous"}); err != nil {
					t.Fatal(err)
				}
			}
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			lock, err := acquireBuildLock(dir, logger)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := tt.newCtx(t)
			defer cancel()
			run := func(ctx context.Context, _ string, _ ...string) ([]byte, error) {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				return []byte(emptyDiskInventory), nil
			}
			mountPoints := func() ([]string, error) { return nil, nil }
			errc := make(chan error, 1)
			go func() {
				errc <- withMacOSBuildDir(ctx, dir, Options{}, logger, run, mountPoints, func(build string) error {
					return buildAndInstallMacOS(ctx, dir, build, Options{}, logger)
				})
			}()
			<-lookup.started
			if tt.end {
				cancel()
			}
			// The build returns while the lookup is still pending.
			select {
			case err = <-errc:
			case <-time.After(10 * time.Second):
				t.Fatal("the build did not return while the lookup was pending")
			}
			select {
			case <-lookup.returned:
				t.Fatal("the lookup finished before the build returned; the fixture gate failed")
			default:
			}
			if !errors.Is(err, tt.want) {
				t.Fatalf("build error = %v, want %v", err, tt.want)
			}
			if _, err := os.Stat(images.BuildDir(dir)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("staging after the canceled build = %v, want os.ErrNotExist", err)
			}
			if err := lock.release(); err != nil {
				t.Fatal(err)
			}
			again, err := acquireBuildLock(dir, logger)
			if err != nil {
				t.Fatalf("the build lock was not released: %v", err)
			}
			if err := again.release(); err != nil {
				t.Fatal(err)
			}
			if tt.previous {
				assertMacOSFixture(t, dir, "previous", "previous")
			} else if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("installed image after a canceled first build = %v, want os.ErrNotExist", err)
			}
			// A late lookup result goes to the buffered channel: the worker
			// ends without HTTP or file work and without a receiver.
			lookup.open()
			select {
			case <-lookup.returned:
			case <-time.After(10 * time.Second):
				t.Fatal("the late lookup did not finish")
			}
			if got := hits.Load(); got != 0 {
				t.Fatalf("HTTP requests after a canceled lookup = %d, want 0", got)
			}
			if _, err := os.Stat(images.BuildDir(dir)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("staging after the late lookup result = %v, want os.ErrNotExist", err)
			}
		})
	}
}

func TestDownloadRestoreImageStartsDownloadAfterLookup(t *testing.T) { //nolint:paralleltest // Not parallel: the test replaces the package-level lookup seam.
	server, hits := countingRestoreServer(t)
	lookup := holdLookup(t, server.URL, nil)
	lookup.open()
	path := filepath.Join(t.TempDir(), "restore.ipsw")
	if err := downloadRestoreImage(t.Context(), path, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("HTTP requests = %d, want 1", got)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "restore image bytes" {
		t.Fatalf("downloaded restore image = %q, %v", got, err)
	}
}

func TestDownloadRestoreImageReportsLookupError(t *testing.T) { //nolint:paralleltest // Not parallel: the test replaces the package-level lookup seam.
	server, hits := countingRestoreServer(t)
	want := errors.New("lookup refused")
	lookup := holdLookup(t, server.URL, want)
	lookup.open()
	err := downloadRestoreImage(t.Context(), filepath.Join(t.TempDir(), "restore.ipsw"), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if !errors.Is(err, want) || errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v; want the lookup error", err)
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("HTTP requests after a failed lookup = %d, want 0", got)
	}
}

func TestBuildAndInstallMacOSSkipsLookupWithIPSW(t *testing.T) { //nolint:paralleltest // Not parallel: the test replaces package-level native call seams.
	lookup := holdLookup(t, "", errors.New("the lookup must not run"))
	lookup.open()
	origLoad := loadRestoreImageFromPath
	t.Cleanup(func() { loadRestoreImageFromPath = origLoad })
	want := errors.New("bad restore image")
	loadRestoreImageFromPath = func(string) (*vz.MacOSRestoreImage, error) { return nil, want }
	build := t.TempDir()
	err := buildAndInstallMacOS(t.Context(), t.TempDir(), build, Options{IPSW: filepath.Join(build, "operator.ipsw")}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if !errors.Is(err, want) {
		t.Fatalf("err = %v; want the load error", err)
	}
	if got := lookup.calls.Load(); got != 0 {
		t.Fatalf("lookup calls with --ipsw = %d, want 0", got)
	}
}
