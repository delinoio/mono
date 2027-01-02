// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Microsoft/go-winio/pkg/guid"
	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netpolicy"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netstack"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Timeouts of the runtime.
const (
	readyTimeout = 60 * time.Second
	// windowsReadyTimeout bounds the cold boot of a Windows guest until its
	// guest helper service answers.
	windowsReadyTimeout = 5 * time.Minute
	dialTimeout         = 10 * time.Second
	tunnelTimeout       = 20 * time.Second
	removeTimeout       = 10 * time.Second
)

// guestLink is the link of every OUTBOUND sandbox: each sandbox has its own
// network stack, so every sandbox uses the same addresses.
var guestLink = mustLink(netpolicy.LinkFor(1))

func mustLink(l netpolicy.Link, err error) netpolicy.Link {
	if err != nil {
		panic(err)
	}
	return l
}

// Runtime runs Hyper-V VMs through the Host Compute Service.
type Runtime struct {
	opts   Options
	logger *slog.Logger
	filter *netpolicy.Filter
	stop   context.CancelFunc
	done   chan struct{}
	mu     sync.Mutex
	vms    map[string]*vm
	// creates holds the admitted creates that have not returned.
	creates vmruntime.Creates
	// dialConsole replaces the dial of the COM1 pipe in tests, so they need no
	// Hyper-V VM. It is nil in production, which dials the named pipe.
	dialConsole consoleDialer
	// openConsoleLogFn replaces the open of console.log in tests, so they can
	// supply a destination whose write stalls. It is nil in production.
	openConsoleLogFn func(v *vm) (*vmruntime.CappedLog, error)
	// flushGuestFn replaces flushGuest in tests, so they need no guest. It is
	// nil in production.
	flushGuestFn func(ctx context.Context, v *vm) error
	// diskControlFn replaces guest disk RPCs in tests.
	diskControlFn func(context.Context, *vm, diskCommand) error
	// waitGuestFn replaces the wait for the guest helper in tests, so they
	// need no guest. It is nil in production.
	waitGuestFn func(ctx context.Context, v *vm, timeout time.Duration) error
	// setGuestClockFn replaces setGuestClock in tests, so they need no guest.
	// It is nil in production.
	setGuestClockFn func(ctx context.Context, v *vm)
	// checkLinuxBaseDiskFn replaces vmruntime.CheckLinuxBaseDiskSize for the
	// check in Create, so tests can cover the rejection of a Linux base disk
	// without a multi-GiB base image file. It is nil in production.
	checkLinuxBaseDiskFn func(path string, requestedGiB int64) error
}

var _ vmruntime.Runtime = (*Runtime)(nil)

// errRuntimeClosed is returned by a create after Close.
var errRuntimeClosed = errors.New("hcsrt: the runtime is closed")

// New returns the runtime and starts the network policy filter refresh.
func New(opts Options) (vmruntime.Runtime, error) {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &Runtime{opts: opts, logger: opts.Logger, filter: netpolicy.NewFilter(opts.Logger),
		stop: cancel, done: make(chan struct{}), vms: map[string]*vm{}}
	go func() {
		defer close(r.done)
		r.filter.Run(ctx)
	}()
	return r, nil
}

// Kind returns RuntimeKindHyperV.
func (r *Runtime) Kind() config.RuntimeKind { return config.RuntimeKindHyperV }

// owner returns the HCS owner of the compute systems of r.
func (r *Runtime) owner() string {
	if r.opts.Owner != "" {
		return r.opts.Owner
	}
	return Owner
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

// hyperVCheck reports whether the HCS is reachable from this process. A
// context that ended before the enumeration starts no native call, and one
// that ends during the enumeration ends the wait within opWaitInterval; the
// result then names the cancellation and the caller discards the sample.
func hyperVCheck(ctx context.Context, isElevated func() bool, owner string) (bool, string) {
	if err := hcsLoadFunc(); err != nil {
		return false, fmt.Sprintf("the Host Compute Service API (computecore.dll) is not available; enable Hyper-V: %v", err)
	}
	if !isElevated() {
		return false, "the agent process is not elevated; the Host Compute Service needs an Administrator or SYSTEM"
	}
	if err := ctx.Err(); err != nil {
		// Start no native enumeration for a probe that nobody waits for.
		return false, fmt.Sprintf("the Host Compute Service check was canceled: %v", err)
	}
	systems, err := enumerateSystemsFunc(ctx, owner)
	if err != nil {
		return false, fmt.Sprintf("the Host Compute Service is not reachable: %v", err)
	}
	return true, fmt.Sprintf("the Host Compute Service is reachable (%d compute systems of %s)", len(systems), owner)
}

// processElevated reports whether the agent process is elevated. Tests replace
// it so Capabilities runs without an Administrator token.
var processElevated = windows.GetCurrentProcessToken().IsElevated

// Capabilities runs the hypervisor checks.
func (r *Runtime) Capabilities(ctx context.Context) vmruntime.Capabilities {
	var caps vmruntime.Capabilities
	check := func(id string, passed bool, detail string) {
		caps.Checks = append(caps.Checks, &ownsandv1.HypervisorCheck{CheckId: id, Passed: passed, Detail: detail})
	}
	hv, detail := hyperVCheck(ctx, processElevated, r.owner())
	check(checkHyperV, hv, detail)
	image := fileExists(r.opts.Kernel) && fileExists(r.opts.Rootfs)
	if image {
		check(checkImage, true, "kernel and root file system are present")
	} else {
		check(checkImage, false, "kernel or root file system is missing")
	}
	// An unsupported or unknown host architecture never advertises a Windows
	// guest or image, so the image directory is not probed.
	hostErr := checkWindowsGuestHost()
	winArch := hostErr == nil
	win := windowsImageState{state: images.ProbeAbsent}
	if winArch {
		win = r.windowsImageCheck(ctx)
	} else {
		if !errors.Is(hostErr, vmruntime.ErrUnsupported) {
			slog.Warn("check the Windows guest host failed", "error", hostErr)
		}
		win.detail = fmt.Sprintf("no Windows guest or Windows base image is offered: %v", hostErr)
	}
	winImage := win.state == images.ProbePresent
	check(checkWindowsImage, winImage, win.detail)
	if r.opts.MemoryStatePause {
		if err := hcsLoadMemoryStateFunc(); err != nil {
			check(checkMemoryStatePause, false, fmt.Sprintf("the Host Compute Service cannot save a VM to a file: %v", err))
		} else if !hv {
			check(checkMemoryStatePause, false, "the Host Compute Service is not usable; see the "+checkHyperV+" check")
		} else {
			check(checkMemoryStatePause, true, "a pause saves the VM memory to disk and stops the VM")
		}
	}
	check(checkNetwork, true, "OUTBOUND Linux sandboxes use the agent's userspace network stack through a Hyper-V socket tunnel; Windows sandboxes run with network mode NONE only")
	if hv {
		caps.GuestOSes = []ownsandv1.GuestOs{ownsandv1.GuestOs_GUEST_OS_LINUX}
		if winArch {
			caps.GuestOSes = append(caps.GuestOSes, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
		}
		if image {
			caps.BaseImages = append(caps.BaseImages, ownsandv1.BaseImage_BASE_IMAGE_LINUX)
		}
		if winImage {
			caps.BaseImages = append(caps.BaseImages, ownsandv1.BaseImage_BASE_IMAGE_WINDOWS)
		}
	}
	if win.state == images.ProbeDeferred {
		// Not a missing image: the caller keeps its last sample. This does not
		// depend on the HCS check: without the marker, a failed check would
		// turn the unsampled image into a missing one.
		caps.Deferred = append(caps.Deferred, vmruntime.DeferredBaseImage{
			BaseImage: ownsandv1.BaseImage_BASE_IMAGE_WINDOWS, CheckID: checkWindowsImage, Cause: win.cause,
		})
	}
	return caps
}

type vm struct {
	id        string
	dir       string
	guestOS   ownsandv1.GuestOs
	restore   ownsandv1.SandboxRestorePath
	network   ownsandv1.NetworkMode
	runtimeID guid.GUID
	// vcpus and memoryMiB are the size of the VM. A saved state restores only
	// into a VM of the same size.
	vcpus     int32
	memoryMiB uint64
	// gatewayMAC is the MAC address of the gateway of an OUTBOUND sandbox. A
	// restore sets it to the address that the guest knows; otherwise
	// attachNetwork chooses it.
	gatewayMAC net.HardwareAddr
	// saved is the written memory state of a memory-state pause that has not
	// finished: the stop of the VM or the commit of the state is outstanding.
	// It is guarded by mu.
	saved *pendingSavedState
	// exited is closed when the compute system ends.
	exited   chan struct{}
	exitOnce sync.Once
	// stopping is closed when the runtime stops the VM, which ends the
	// console copy and the tunnel.
	stopping    chan struct{}
	stopOnce    sync.Once
	stopMu      sync.Mutex
	consoleDone chan struct{}
	mu          sync.Mutex
	consoleLog  *vmruntime.CappedLog // of the console worker; guarded by mu
	sys         *system
	watchDone   <-chan struct{}
	net         *netstack.Network
	netDone     chan struct{}
	paused      bool
	freeze      diskFreeze
	// stateUncertain is set when a pause or resume returned
	// vmruntime.ErrStateUncertain, so paused may not match the compute system.
	// reconcileState clears it after it reads the live state. It is guarded by
	// mu.
	stateUncertain bool
	// stopUnconfirmed is set when a stop of the VM could not confirm that the
	// compute system exited. The handle of that system is closed already, so
	// the next stop reopens the system by its ID. It is guarded by mu.
	stopUnconfirmed bool
	// hvDial replaces dialHvsock for the guest dials in tests, so they can
	// control a pending dial. It is nil in production.
	hvDial hvsockDialer
}

func (v *vm) markExited() { v.exitOnce.Do(func() { close(v.exited) }) }

func (v *vm) attachSystem(sys *system) {
	done := make(chan struct{})
	v.mu.Lock()
	v.sys, v.watchDone = sys, done
	if sys.pending != nil {
		// A system with a pending create has no exit to wait for yet: the
		// stop settles the create first. No watcher runs, so stopVM has none
		// to join.
		v.watchDone = nil
		v.mu.Unlock()
		return
	}
	v.mu.Unlock()
	go func() {
		defer close(done)
		if sys.waitExit(context.Background()) == nil {
			v.markExited()
		}
	}()
}

func (v *vm) SandboxID() string                         { return v.id }
func (v *vm) RestorePath() ownsandv1.SandboxRestorePath { return v.restore }
func (v *vm) Exited() <-chan struct{}                   { return v.exited }

// dialPort connects to a vsock port of the guest. The dial also ends when the
// VM exits (see dialGuestPort).
func (v *vm) dialPort(ctx context.Context, port uint32) (net.Conn, error) {
	return dialGuestPort(ctx, v.runtimeID, port, v.hvDial,
		guestEnds{exited: v.exited, exitedErr: errors.New("hcsrt: the VM stopped")})
}

// dialTunnel connects to the tunnel port of the guest.
func (v *vm) dialTunnel(ctx context.Context) (net.Conn, error) {
	return v.dialPort(ctx, TunnelPort)
}

// Dial connects to the guest helper.
func (v *vm) Dial(ctx context.Context) (net.Conn, error) {
	return v.dialPort(ctx, GuestPort)
}

func (r *Runtime) vmDir(id string) string { return filepath.Join(r.opts.VMsDir, id) }

func systemID(sandboxID string) string { return systemIDPrefix + sandboxID }

func (r *Runtime) lookup(id string) (*vm, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.vms[id]
	if !ok {
		return nil, fmt.Errorf("hcsrt: sandbox %s has no VM", id)
	}
	return v, nil
}

func (v *vm) system() (*system, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.sys == nil {
		return nil, fmt.Errorf("hcsrt: sandbox %s has no running VM", v.id)
	}
	return v.sys, nil
}

// Inventory tests replace these HCS calls to exercise Running and the
// Hyper-V check without a Hyper-V host.
var (
	hcsLoadFunc            = hcsLoad
	hcsLoadMemoryStateFunc = hcsLoadMemoryState
	enumerateSystemsFunc   = enumerateSystems
	querySystemsFunc       = querySystems
)

// Running lists the sandboxes with a running or paused VM, including
// compute systems of an earlier process with the runtime's HCS owner (by
// default ownsand-agent), so that the agent stops its survivors after a
// restart and an isolated runtime stops only its own. When the HCS loads but
// the enumeration of its compute systems fails, the inventory is incomplete:
// Running then returns the IDs of the tracked VMs together with an error
// that wraps the cause, so that a caller never takes a partial list for the
// complete one. A host without the HCS DLL runs no VM, so a load failure is
// not an error (the hyper-v check reports why).
func (r *Runtime) Running(context.Context) ([]string, error) {
	r.mu.Lock()
	seen := map[string]bool{}
	ids := make([]string, 0, len(r.vms))
	for id, v := range r.vms {
		select {
		case <-v.exited:
		default:
			ids = append(ids, id)
			seen[id] = true
		}
	}
	r.mu.Unlock()
	if hcsLoadFunc() != nil {
		return ids, nil
	}
	// The inventory stays complete or fails; it does not observe the caller
	// context, which is outside the scope of the cancellable capability probe.
	systems, err := enumerateSystemsFunc(context.Background(), r.owner())
	if err != nil {
		r.logger.Warn("list compute systems failed", "error", err)
		return ids, fmt.Errorf("hcsrt: list compute systems: %w", err)
	}
	for _, s := range systems {
		id, ok := strings.CutPrefix(s.ID, systemIDPrefix)
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	return ids, nil
}

// Close stops every VM and the filter refresh. It admits no new create,
// cancels the admitted creates and waits for them to return through their
// cleanup, and only then sweeps the registrations: a create that registered
// its VM or attached a native handle after the sweep would otherwise outlive
// Close. The create admission fence closes before the wait for the filter
// worker, so a create during shutdown fails before VM setup even while the
// filter exit is held. A create whose stop is unconfirmed stays registered, so
// the sweep stops it again and reports the error.
func (r *Runtime) Close() error {
	r.stop()
	// Fence new creates before the wait below can block: a create admitted
	// while the filter stops would otherwise start VM setup for Close to
	// cancel and join.
	r.creates.Close()
	<-r.done
	r.mu.Lock()
	ids := make([]string, 0, len(r.vms))
	for id := range r.vms {
		ids = append(ids, id)
	}
	r.mu.Unlock()
	var errs []error
	for _, id := range ids {
		errs = append(errs, r.Delete(context.Background(), id))
	}
	return errors.Join(errs...)
}
