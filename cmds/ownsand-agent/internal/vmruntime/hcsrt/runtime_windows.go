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
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"github.com/Microsoft/go-winio/pkg/guid"
	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netpolicy"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netstack"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmacl"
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
	// closed is set by Close, after which no create is admitted. creates
	// holds the admitted creates that have not returned. Both are guarded by
	// mu.
	closed  bool
	creates map[*inflightCreate]struct{}
	// dialConsole replaces the dial of the COM1 pipe in tests, so they need no
	// Hyper-V VM. It is nil in production, which dials the named pipe.
	dialConsole consoleDialer
	// openConsoleLogFn replaces the open of console.log in tests, so they can
	// supply a destination whose write stalls. It is nil in production.
	openConsoleLogFn func(v *vm) (*vmruntime.CappedLog, error)
	// flushGuestFn replaces flushGuest in tests, so they need no guest. It is
	// nil in production.
	flushGuestFn func(ctx context.Context, v *vm) error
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

// inflightCreate is an admitted create that has not returned.
type inflightCreate struct {
	sandboxID string
	cancel    context.CancelFunc
	// done is closed when createVM returned, after its cleanup.
	done chan struct{}
}

// admitCreate registers a create of sandboxID. It returns errRuntimeClosed
// after Close started. The returned context ends when the create is canceled
// by Close or Delete, and release must run when the create returned.
func (r *Runtime) admitCreate(ctx context.Context, sandboxID string) (context.Context, func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, nil, errRuntimeClosed
	}
	cctx, cancel := context.WithCancel(ctx)
	c := &inflightCreate{sandboxID: sandboxID, cancel: cancel, done: make(chan struct{})}
	if r.creates == nil {
		r.creates = map[*inflightCreate]struct{}{}
	}
	r.creates[c] = struct{}{}
	return cctx, func() {
		cancel()
		r.mu.Lock()
		delete(r.creates, c)
		r.mu.Unlock()
		close(c.done)
	}, nil
}

// joinCreates cancels the in-flight creates of sandboxID (every create when
// all is true) and waits until they returned through their cleanup. It does
// not hold r.mu while it waits, because a create takes r.mu to publish and to
// clean up.
func (r *Runtime) joinCreates(sandboxID string, all bool) {
	r.mu.Lock()
	var waiting []*inflightCreate
	for c := range r.creates {
		if all || c.sandboxID == sandboxID {
			c.cancel()
			waiting = append(waiting, c)
		}
	}
	r.mu.Unlock()
	for _, c := range waiting {
		<-c.done
	}
}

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

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

// hyperVCheck reports whether the HCS is reachable from this process. A
// context that ended before the enumeration starts no native call, and one
// that ends during the enumeration ends the wait within opWaitInterval; the
// result then names the cancellation and the caller discards the sample.
func hyperVCheck(ctx context.Context, isElevated func() bool) (bool, string) {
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
	systems, err := enumerateSystemsFunc(ctx, Owner)
	if err != nil {
		return false, fmt.Sprintf("the Host Compute Service is not reachable: %v", err)
	}
	return true, fmt.Sprintf("the Host Compute Service is reachable (%d compute systems of %s)", len(systems), Owner)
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
	hv, detail := hyperVCheck(ctx, processElevated)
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

var procCopyFileExW = windows.NewLazySystemDLL("kernel32.dll").NewProc("CopyFileExW")

// copyFileFailIfExists is COPY_FILE_FAIL_IF_EXISTS of CopyFileExW.
const copyFileFailIfExists = 0x1

// copyFile copies src to dst with CopyFileExW, which clones blocks on ReFS
// volumes, and makes dst writable. The copy ends early with the error of ctx
// once ctx ends: CopyFileExW polls a cancel flag that a goroutine sets when
// ctx ends, and the system deletes the partial destination file when the
// copy is canceled. A caller whose copy must not be interrupted passes
// context.Background().
func copyFile(ctx context.Context, src, dst string) error {
	return copyFileWithProgress(ctx, src, dst, nil)
}

// copyFileWithProgress lets tests attach a native progress routine to this call
// and observe the cancellation flag and watcher's completion.
func copyFileWithProgress(ctx context.Context, src, dst string, progress func(*int32, <-chan struct{}) (uintptr, unsafe.Pointer)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_ = os.Remove(dst)
	// CopyFileExW calls made directly do not get the extended-length paths
	// that os uses, so a long state path needs the prefix without Win32
	// long-path opt-in. Errors still name the original src.
	s, err := windows.UTF16PtrFromString(store.Win32StatePath(src))
	if err != nil {
		return err
	}
	d, err := windows.UTF16PtrFromString(store.Win32StatePath(dst))
	if err != nil {
		return err
	}
	// cancel is the BOOL that CopyFileExW polls. It lives on the heap, because
	// the goroutine below writes it while the call runs.
	cancel := new(int32)
	copying := make(chan struct{})
	watcherDone := make(chan struct{})
	var progressRoutine uintptr
	var progressData unsafe.Pointer
	if progress != nil {
		progressRoutine, progressData = progress(cancel, watcherDone)
	}
	go func() {
		defer close(watcherDone)
		select {
		case <-ctx.Done():
			atomic.StoreInt32(cancel, 1)
		case <-copying:
		}
	}()
	ok, _, e := procCopyFileExW.Call(uintptr(unsafe.Pointer(s)), uintptr(unsafe.Pointer(d)), progressRoutine, uintptr(progressData), uintptr(unsafe.Pointer(cancel)), copyFileFailIfExists)
	close(copying)
	<-watcherDone
	runtime.KeepAlive(cancel)
	if ok == 0 {
		if errors.Is(e, windows.ERROR_REQUEST_ABORTED) && ctx.Err() != nil {
			// The system removes the partial file; remove it again in case
			// the abort left it behind.
			_ = os.Remove(dst)
			return ctx.Err()
		}
		return fmt.Errorf("hcsrt: copy %s: %w", src, e)
	}
	// A copy that completed after ctx ended is kept: the caller checks ctx
	// at its own publication boundary.
	return os.Chmod(dst, 0o600)
}

// removeAll removes a VM directory. The Hyper-V worker process can hold the
// disk open for a moment after the compute system ended, so the removal
// retries sharing violations for up to removeTimeout.
func removeAll(dir string) error {
	deadline := time.Now().Add(removeTimeout)
	for {
		err := os.RemoveAll(dir)
		if err == nil || time.Now().After(deadline) {
			return err
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// removeVMFiles removes a VM directory after its VM stopped and its console
// copy ended. Only after the removal succeeded does it release the cap-event
// entry of console.log: a directory that stays keeps its log and its entry.
func removeVMFiles(dir string) error {
	if err := removeAll(dir); err != nil {
		return err
	}
	vmruntime.ForgetCappedLog(filepath.Join(dir, consoleFile))
	return nil
}

// resetRemoveAllFunc removes the VM directory in resetVMDir. It is a variable
// only so that a test can observe the first removal attempt and check that the
// stop of a leftover compute system finished before it, without a Hyper-V
// host; it does not change behavior. Remove it when the HCS calls sit behind
// an interface and a fake system can hold the disk open.
var resetRemoveAllFunc = removeAll

// resetVMDir prepares an empty VM directory for a new create. A compute system
// with the sandbox ID can be left from a failed earlier attempt and hold its
// disk open, so the system is stopped before the directory is removed.
// Removing the directory first would fail with a sharing violation until
// removeTimeout. An unknown stop outcome is only logged: the create goes on,
// and the compute system creation reports the conflict if the system is still
// there.
func (r *Runtime) resetVMDir(sandboxID, dir string) error {
	if err := r.stopOrphan(sandboxID); err != nil {
		r.logger.Warn("create goes on although the stop of a leftover compute system is not confirmed", "sandbox_id", sandboxID, "error", err)
	}
	if err := resetRemoveAllFunc(dir); err != nil {
		return err
	}
	return os.MkdirAll(dir, 0o700)
}

// consolePipe is the named pipe of the COM1 port of a sandbox VM.
func consolePipe(sandboxID string) string { return `\\.\pipe\ownsand-` + sandboxID + `-com1` }

// Create boots a VM for the sandbox.
func (r *Runtime) Create(ctx context.Context, spec vmruntime.Spec) (vmruntime.VM, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch spec.GuestOS {
	case ownsandv1.GuestOs_GUEST_OS_LINUX:
		if !fileExists(r.opts.Kernel) {
			return nil, fmt.Errorf("%w: the Linux kernel is missing", vmruntime.ErrUnsupported)
		}
		if err := checkFixedVHDDiskGiB(spec.Resources.GetDiskGib()); err != nil {
			return nil, fmt.Errorf("%w: %v", vmruntime.ErrUnsupported, err)
		}
		if spec.Snapshot == nil {
			check := vmruntime.CheckLinuxBaseDiskSize
			if r.checkLinuxBaseDiskFn != nil {
				check = r.checkLinuxBaseDiskFn
			}
			if err := check(r.opts.Rootfs, spec.Resources.GetDiskGib()); err != nil {
				return nil, err
			}
		}
	case ownsandv1.GuestOs_GUEST_OS_WINDOWS:
		if err := checkWindowsGuestHost(); err != nil {
			return nil, err
		}
		if err := checkVHDXDiskGiB(spec.Resources.GetDiskGib()); err != nil {
			return nil, fmt.Errorf("%w: %v", vmruntime.ErrUnsupported, err)
		}
		if spec.NetworkMode == ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND {
			return nil, fmt.Errorf("%w: Windows sandboxes run only with network mode NONE in this version", vmruntime.ErrUnsupported)
		}
	default:
		return nil, fmt.Errorf("%w: Hyper-V runs Linux and Windows guests, not %v", vmruntime.ErrUnsupported, spec.GuestOS)
	}
	if err := hcsLoad(); err != nil {
		return nil, fmt.Errorf("%w: the Host Compute Service is not available: %v", vmruntime.ErrUnsupported, err)
	}
	return r.createVM(ctx, spec, vmCreateOps{
		copyFile:     copyFile,
		makeFixedVHD: makeFixedVHD,
		growVHDX:     growVHDX,
		vhdxSubtype:  vhdxProviderSubtype,
		grantVM:      grantVM,
		createSystem: createSystem,
	})
}

// vmCreateOps lets tests control disk preparation and detect attempts to
// create a compute system without booting a VM.
type vmCreateOps struct {
	copyFile     func(context.Context, string, string) error
	makeFixedVHD func(string, int64, bool) (int64, error)
	growVHDX     func(string, int64) (int64, error)
	// vhdxSubtype returns the provider subtype of a virtual disk without
	// opening its parents. Only the Windows path uses it.
	vhdxSubtype  func(string) (uint32, error)
	grantVM      func(string, string) error
	createSystem func(string, any) (*system, error)
	// startFn and propertiesFn replace the native start and the property
	// query of the system in tests, so they need no Hyper-V VM. They are nil
	// in production.
	startFn      func(sys *system, timeout time.Duration) error
	propertiesFn func(*system) (systemProperties, error)
}

func (o vmCreateOps) start(sys *system, timeout time.Duration) error {
	if o.startFn != nil {
		return o.startFn(sys, timeout)
	}
	return sys.start(timeout)
}

func (o vmCreateOps) properties(sys *system) (systemProperties, error) {
	if o.propertiesFn != nil {
		return o.propertiesFn(sys)
	}
	return sys.properties(time.Time{})
}

// newVM returns the VM of spec without a compute system.
func newVM(spec vmruntime.Spec) *vm {
	return &vm{id: spec.SandboxID, dir: spec.Dir, guestOS: spec.GuestOS, network: spec.NetworkMode,
		vcpus:     spec.Resources.GetVcpuCount(),
		memoryMiB: vmruntime.EffectiveMemoryMiB(config.RuntimeKindHyperV, spec.Resources.GetMemoryMib()),
		exited:    make(chan struct{}), stopping: make(chan struct{})}
}

func (r *Runtime) createVM(ctx context.Context, spec vmruntime.Spec, ops vmCreateOps) (vmruntime.VM, error) {
	// Close and Delete cancel ctx and wait for this create to return, so the
	// native handle and the registration of an admitted create never outlive
	// the sweep of Close.
	ctx, release, err := r.admitCreate(ctx, spec.SandboxID)
	if err != nil {
		return nil, err
	}
	defer release()
	windowsGuest := spec.GuestOS == ownsandv1.GuestOs_GUEST_OS_WINDOWS
	start := time.Now()
	v := newVM(spec)
	// cleanup releases everything of a failed create. When the stop of the VM
	// is not confirmed, the VM may still run and hold its disk, so cleanup
	// keeps the registration and the VM directory and only logs: Running,
	// Close and the sandbox manager's retry of the failed create stop the VM
	// again through Delete.
	cleanupErr := func() error {
		if err := r.stopVM(v); err != nil {
			r.logger.Error("failed create keeps the VM registration and directory because the stop is not confirmed", "sandbox_id", v.id, "error", err)
			return err
		}
		r.mu.Lock()
		if r.vms[spec.SandboxID] == v {
			delete(r.vms, spec.SandboxID)
		}
		r.mu.Unlock()
		if err := removeVMFiles(spec.Dir); err != nil {
			r.logger.Warn("remove VM directory failed", "sandbox_id", v.id, "error", err)
		}
		return nil
	}
	cleanup := func() { _ = cleanupErr() }
	dirReady := false
	prepareDir := func() error {
		if err := r.resetVMDir(spec.SandboxID, spec.Dir); err != nil {
			return err
		}
		dirReady = true
		return vmacl.RemoveWorkers(spec.Dir)
	}
	var (
		vs   vmSpec
		size int64
	)
	if windowsGuest {
		vs, size, err = r.prepareWindowsDisk(ctx, spec, ops, prepareDir)
	} else if err = r.checkLinuxSnapshotDisk(spec); err == nil {
		// Nothing exists yet for the sandbox when the check rejects the
		// request, so the failed create leaves no directory, VM or disk copy.
		if err = prepareDir(); err == nil {
			vs, size, err = r.prepareLinuxDisk(ctx, spec, ops)
		}
	}
	if err != nil {
		if dirReady {
			cleanup()
		}
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		cleanup()
		return nil, err
	}
	if err := ops.grantVM(systemID(v.id), vs.Disk); err != nil {
		cleanup()
		return nil, err
	}
	vs.VCPUs, vs.MemoryMiB = spec.Resources.GetVcpuCount(), spec.Resources.GetMemoryMib()
	diskReady := time.Now()
	launch := vmLaunch{startTimeout: hcsOperationTimeout, readyTimeout: readyTimeout}
	if windowsGuest {
		// The guest has no time synchronization with the host and its RTC
		// need not hold UTC, so the clock is set at every boot.
		launch.readyTimeout, launch.setClock = windowsReadyTimeout, true
	}
	booted, ready, err := r.launchVM(ctx, v, vs, ops, launch, cleanupErr)
	if err != nil {
		return nil, err
	}
	if spec.Snapshot != nil {
		v.restore = ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT
	} else {
		v.restore = ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_BASE_IMAGE
	}
	r.logger.Info("VM started", "sandbox_id", v.id, "guest_os", v.guestOS.String(), "restore_path", v.restore.String(),
		"runtime_id", v.runtimeID.String(), "disk_bytes", size,
		"disk_ms", diskReady.Sub(start).Milliseconds(), "create_ms", booted.Sub(diskReady).Milliseconds(),
		"guest_ready_ms", ready.Sub(booted).Milliseconds(), "total_ms", time.Since(start).Milliseconds())
	return v, nil
}

// vmLaunch is what differs between the launch of a create and of a restore.
type vmLaunch struct {
	// startTimeout bounds the native start and readyTimeout the wait for the
	// guest helper after it.
	startTimeout, readyTimeout time.Duration
	// setClock sets the guest clock once the guest is ready.
	setClock bool
	// beforeStart runs before the native start and started after it. An error
	// of either fails the launch. Both can be nil.
	beforeStart func() error
	started     func(sys *system) error
}

// launchVM registers v, creates and starts its compute system and returns when
// the guest helper answers and, for an OUTBOUND sandbox, the network tunnel is
// connected. booted and ready are the times of the native start and of the
// first answer. After a failure it runs cleanupErr before it returns.
func (r *Runtime) launchVM(ctx context.Context, v *vm, vs vmSpec, ops vmCreateOps, launch vmLaunch, cleanupErr func() error) (booted, ready time.Time, err error) {
	fail := func(err error) (time.Time, time.Time, error) {
		_ = cleanupErr()
		return time.Time{}, time.Time{}, err
	}
	vs.ConsolePipe = consolePipe(v.id)
	r.mu.Lock()
	if err := ctx.Err(); err != nil {
		r.mu.Unlock()
		return fail(err)
	}
	r.vms[v.id] = v
	r.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	sys, err := ops.createSystem(systemID(v.id), newComputeSystemDoc(vs))
	if err != nil {
		if sys != nil {
			// The compute system may exist although its create did not
			// finish: the exit callback failed or the result of a submitted
			// create is unconfirmed. Track it, so that the cleanup stops it
			// and confirms the stop before it unregisters the VM and removes
			// the disk.
			v.attachSystem(sys)
			if cleanupError := cleanupErr(); cleanupError != nil {
				err = errors.Join(err, fmt.Errorf("hcsrt: cleanup of the failed create: %w", cleanupError))
			}
			return time.Time{}, time.Time{}, err
		}
		return fail(err)
	}
	v.attachSystem(sys)
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	props, err := ops.properties(sys)
	if err == nil {
		v.runtimeID, err = guid.FromString(props.RuntimeID)
	}
	if err != nil {
		return fail(fmt.Errorf("hcsrt: read the VM runtime ID: %w", err))
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	if launch.beforeStart != nil {
		if err := launch.beforeStart(); err != nil {
			return fail(err)
		}
	}
	if err := ops.start(sys, launch.startTimeout); err != nil {
		return fail(err)
	}
	// A create canceled while the native start ran must not launch a console
	// worker for a VM that the cleanup stops next.
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	if !r.startConsole(v) {
		return fail(errors.New("hcsrt: the VM was stopped before its console started"))
	}
	if launch.started != nil {
		if err := launch.started(sys); err != nil {
			return fail(err)
		}
	}
	booted = time.Now()
	if err := r.waitGuestReady(ctx, v, launch.readyTimeout); err != nil {
		return fail(err)
	}
	ready = time.Now()
	if launch.setClock {
		setClock := r.setGuestClock
		if r.setGuestClockFn != nil {
			setClock = r.setGuestClockFn
		}
		if err := syncGuestClock(ctx, v, setClock); err != nil {
			return fail(err)
		}
	}
	if v.network == ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND {
		if err := r.attachNetwork(ctx, v); err != nil {
			return fail(err)
		}
	}
	return booted, ready, nil
}

// checkLinuxSnapshotDisk rejects a restore of a Linux snapshot whose fixed VHD
// has a larger virtual capacity than the requested disk. An older agent saved
// the request of a sandbox that started from a larger base disk as the
// snapshot's disk size, so the recorded size cannot vouch for the image. The
// check runs before the runtime creates the VM directory, copies the disk or
// registers the VM. A base-image create has no snapshot and needs no check
// here.
func (r *Runtime) checkLinuxSnapshotDisk(spec vmruntime.Spec) error {
	if spec.Snapshot == nil {
		return nil
	}
	err := checkSnapshotVHDCapacity(filepath.Join(spec.Snapshot.Dir, snapDisk), spec.Resources.GetDiskGib())
	if sizeErr, ok := errors.AsType[*vmruntime.DiskSizeError](err); ok {
		r.logger.Warn("restore rejected: the requested disk is below the snapshot disk capacity",
			"sandbox_id", spec.SandboxID, "snapshot_id", spec.Snapshot.SnapshotID,
			"required_disk_gib", sizeErr.RequiredGiB, "requested_disk_gib", sizeErr.RequestedGiB)
	}
	return err
}

// prepareLinuxDisk makes the fixed VHD of a Linux guest from the root file
// system or a snapshot disk.
func (r *Runtime) prepareLinuxDisk(ctx context.Context, spec vmruntime.Spec, ops vmCreateOps) (vmSpec, int64, error) {
	if err := grantKernelRead(r.opts.Kernel); err != nil {
		return vmSpec{}, 0, err
	}
	// Defense in depth: Create already checks, but nothing may be copied for an
	// oversized disk.
	if err := checkFixedVHDDiskGiB(spec.Resources.GetDiskGib()); err != nil {
		return vmSpec{}, 0, err
	}
	src, hasFooter := r.opts.Rootfs, false
	if spec.Snapshot != nil {
		src, hasFooter = filepath.Join(spec.Snapshot.Dir, snapDisk), true
	}
	disk := filepath.Join(spec.Dir, diskFile)
	if err := ops.copyFile(ctx, src, disk); err != nil {
		return vmSpec{}, 0, fmt.Errorf("hcsrt: prepare disk: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return vmSpec{}, 0, err
	}
	diskGiB := spec.Resources.GetDiskGib()
	// The local image builder can replace the source between the check and the copy.
	if !hasFooter {
		if err := vmruntime.CheckLinuxBaseDiskSize(disk, diskGiB); err != nil {
			return vmSpec{}, 0, fmt.Errorf("hcsrt: check copied disk: %w", err)
		}
	}
	size, err := ops.makeFixedVHD(disk, diskGiB<<30, hasFooter)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return vmSpec{}, 0, ctxErr
	}
	if err != nil {
		return vmSpec{}, 0, fmt.Errorf("hcsrt: prepare disk: %w", err)
	}
	vs := vmSpec{Kernel: r.opts.Kernel, Disk: disk}
	if spec.NetworkMode == ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND {
		vs.Tunnel = &guestLink
	}
	return vs, size, nil
}

// startConsole starts the console worker of v unless the VM is stopping, and
// reports whether it started. consoleDone is published under v.mu, which
// stopVM holds when it reads the channel, and stopVM closes v.stopping before
// it takes v.mu: a worker is either seen by the stop, which waits for it, or
// not started at all.
func (r *Runtime) startConsole(v *vm) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	select {
	case <-v.stopping:
		return false
	default:
	}
	v.consoleDone = make(chan struct{})
	go r.copyConsole(v)
	return true
}

// copyConsole copies the COM1 output of v to console.log for boot
// debugging. The Hyper-V worker process serves the named pipe of the port,
// so the runtime connects as a client once the VM runs.
func (r *Runtime) copyConsole(v *vm) {
	defer close(v.consoleDone)
	// The guest controls this output, so it goes through the capped writer:
	// the file keeps the first 1 MiB over all pipe re-dials, and io.Copy
	// keeps draining the pipe after the cap so the guest never blocks.
	openLog := r.openConsoleLogFn
	if openLog == nil {
		openLog = func(v *vm) (*vmruntime.CappedLog, error) {
			return vmruntime.OpenCappedLog(filepath.Join(v.dir, consoleFile), vmruntime.ConsoleLogLimit, r.logger, v.id, vmruntime.ConsoleLogKindConsole)
		}
	}
	out, err := openLog(v)
	if err != nil {
		r.logger.Warn("open console log failed", "sandbox_id", v.id, "error", err)
		return
	}
	defer out.Close()
	v.mu.Lock()
	v.consoleLog = out
	v.mu.Unlock()
	dial := r.dialConsole
	if dial == nil {
		dial = func() (net.Conn, error) {
			timeout := time.Second
			return winio.DialPipe(consolePipe(v.id), &timeout)
		}
	}
	copyConsoleLoop(dial, out, v.stopping, v.exited)
}

// consoleDrainTimeout is how long a stop waits, after the compute system
// ended, for the console worker to write the buffered output and end before it
// closes the log under the worker. It is longer than the dial timeout of the
// console pipe, which the stop signal does not interrupt.
const consoleDrainTimeout = 2 * time.Second

// endConsole waits for the console worker of a VM whose compute system ended.
// The stop signal closes the console pipe but cannot end a write to
// console.log that is stalled, so a worker that does not end in time gets its
// log closed, which cancels the write and releases the file handle.
func (r *Runtime) endConsole(v *vm, done <-chan struct{}) {
	select {
	case <-done:
		return
	case <-time.After(consoleDrainTimeout):
	}
	v.mu.Lock()
	out := v.consoleLog
	v.mu.Unlock()
	if out == nil {
		return
	}
	r.logger.Warn("console worker did not end after the VM stopped; closing the console log",
		"sandbox_id", v.id, "waited_ms", consoleDrainTimeout.Milliseconds())
	if err := out.Close(); err != nil {
		r.logger.Warn("close console log failed", "sandbox_id", v.id, "error", err)
	}
}

// waitGuest waits until the guest helper answers CheckReady, at most
// timeout, and fails when the VM exits before readiness is accepted.
func waitGuest(ctx context.Context, dial guestclient.Dialer, exited <-chan struct{}, timeout time.Duration) error {
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := guestclient.New(dial)
	defer client.Close()
	done := make(chan error, 1)
	go func() {
		_, err := client.WaitReady(rctx, 100*time.Millisecond)
		done <- err
	}()
	return waitGuestResult(done, exited)
}

// waitGuestReady waits until the guest helper of v answers.
func (r *Runtime) waitGuestReady(ctx context.Context, v *vm, timeout time.Duration) error {
	if r.waitGuestFn != nil {
		return r.waitGuestFn(ctx, v, timeout)
	}
	return waitGuest(ctx, v.Dial, v.exited, timeout)
}

// attachNetwork starts the userspace network stack of v and connects it to
// the guest's network tunnel. The first connection must succeed; later
// connection losses redial while the VM runs.
func (r *Runtime) attachNetwork(ctx context.Context, v *vm) error {
	mac, err := netstack.RandomMAC()
	if err != nil {
		return err
	}
	if v.gatewayMAC == nil {
		if v.gatewayMAC, err = netstack.RandomMAC(); err != nil {
			return err
		}
	}
	stack, err := netstack.New(netstack.Options{SandboxID: v.id, Link: guestLink, GuestMAC: mac, GatewayMAC: v.gatewayMAC, Filter: r.filter, Logger: r.logger})
	if err != nil {
		return err
	}
	v.mu.Lock()
	// done is owned by this call and the tunnel worker. stopVM clears
	// v.netDone, so the worker must never read it.
	done := make(chan struct{})
	v.net = stack
	v.netDone = done
	v.mu.Unlock()
	tctx, cancel := context.WithTimeout(ctx, tunnelTimeout)
	defer cancel()
	var conn net.Conn
	for {
		conn, err = v.dialTunnel(tctx)
		if err == nil {
			break
		}
		select {
		case <-tctx.Done():
			close(done)
			return fmt.Errorf("hcsrt: connect the network tunnel: %w", err)
		case <-v.exited:
			close(done)
			return errors.New("hcsrt: the VM stopped before the network tunnel connected")
		case <-time.After(100 * time.Millisecond):
		}
	}
	go r.runTunnel(v, stack, conn, done)
	return nil
}

// runTunnel serves the tunnel connections of v until the VM stops and then
// closes done. done is a parameter, not read from v, because stopVM clears
// v.netDone and may run before this goroutine starts.
func (r *Runtime) runTunnel(v *vm, stack *netstack.Network, conn net.Conn, done chan struct{}) {
	defer close(done)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-v.stopping:
		case <-v.exited:
		}
		cancel()
	}()
	for {
		if conn != nil {
			r.logger.Info("network tunnel connected", "sandbox_id", v.id)
			err := stack.Serve(ctx, conn, netstack.FramingLengthPrefixed)
			conn.Close()
			if ctx.Err() != nil {
				return
			}
			r.logger.Warn("network tunnel ended; reconnecting", "sandbox_id", v.id, "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
		c, err := v.dialTunnel(ctx)
		if err != nil {
			r.logger.Warn("network tunnel reconnect failed", "sandbox_id", v.id, "error", err)
			conn = nil
			continue
		}
		conn = c
	}
}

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

// ctxDeadline returns the deadline of ctx, or the zero time when it has none.
func ctxDeadline(ctx context.Context) time.Time {
	deadline, _ := ctx.Deadline()
	return deadline
}

// Pause flushes the guest page cache and then stops the vCPUs and keeps the
// memory. The flush makes a later disk copy of the paused VM hold every
// write completed before the pause.
//
// Pause starts no native call once ctx has ended: the check runs before the
// flush and again after it, because the flush can return late (or fail) when
// the command was canceled while it ran. The native wait ends at the deadline
// of ctx. A flush failure with a live ctx only
// logs, so the pause still happens.
func (r *Runtime) Pause(ctx context.Context, m vmruntime.VM) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return err
	}
	sys, err := v.system()
	if err != nil {
		return err
	}
	live, err := v.reconcileState(ctx, sys)
	if err != nil {
		return err
	}
	if live == hcsStatePaused {
		// An earlier pause took effect although it reported no result. A new
		// pause would fail on the paused compute system, and the guest cannot
		// flush while its vCPUs are stopped.
		r.logger.Info("VM already paused", "sandbox_id", v.id)
		return nil
	}
	flush := r.flushGuest
	if r.flushGuestFn != nil {
		flush = r.flushGuestFn
	}
	if err := flush(ctx, v); err != nil {
		r.logger.Warn("guest sync before pause failed", "sandbox_id", v.id, "error", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// The native wait ends with ctx, so a pause started with little budget
	// left (a rollback after a failed record update) does not hold the caller
	// for the default HCS operation timeout.
	if err := sys.pause(ctxDeadline(ctx)); err != nil {
		v.recordTransitionError(err)
		return err
	}
	v.recordTransition(true)
	r.logger.Info("VM paused", "sandbox_id", v.id)
	return nil
}

// Resume continues the vCPUs. It starts no native call once ctx has ended,
// and the native wait ends at the deadline of ctx.
func (r *Runtime) Resume(ctx context.Context, m vmruntime.VM) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return err
	}
	sys, err := v.system()
	if err != nil {
		return err
	}
	live, err := v.reconcileState(ctx, sys)
	if err != nil {
		return err
	}
	if live == hcsStateRunning {
		// An earlier resume took effect although it reported no result. A new
		// resume would fail on the running compute system.
		r.logger.Info("VM already running", "sandbox_id", v.id)
		return nil
	}
	// The lookups above can wait on the VM lock or on a native state readback,
	// so ctx can end after the check on entry. Like Pause, start no native
	// call once ctx has ended.
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := sys.resume(ctxDeadline(ctx)); err != nil {
		v.recordTransitionError(err)
		return err
	}
	v.recordTransition(false)
	r.logger.Info("VM resumed", "sandbox_id", v.id)
	return nil
}

// Compute system states that HcsGetComputeSystemProperties reports
// (SystemState of the HCS schema).
const (
	hcsStateRunning = "Running"
	hcsStatePaused  = "Paused"
)

// recordTransition records the confirmed outcome of a pause or resume.
func (v *vm) recordTransition(paused bool) {
	v.mu.Lock()
	v.paused, v.stateUncertain = paused, false
	v.mu.Unlock()
}

// recordTransitionError remembers that a failed pause or resume may have
// changed the compute system. A definite rejection leaves the record as it is.
func (v *vm) recordTransitionError(err error) {
	if !errors.Is(err, vmruntime.ErrStateUncertain) {
		return
	}
	v.mu.Lock()
	v.stateUncertain = true
	v.mu.Unlock()
}

// reconcileState replaces the paused record with the live state of the
// compute system while an earlier pause or resume is unconfirmed. It returns
// the live state it read, or "" when the record is trusted: nothing was
// unconfirmed, or the HCS reported a state other than Running and Paused,
// which leaves the VM marked uncertain.
//
// The readback waits at most until the deadline of ctx. A readback that
// fails, or that returns after ctx ended, returns an error that wraps
// vmruntime.ErrStateUncertain and the context cause, so the manager sends the
// command again. Such a late result is not accepted: the record stays
// uncertain, so a later command reads the live state again. An absent or
// stopped compute system returns its own error: the VM is gone and the exit
// watcher ends the sandbox.
func (v *vm) reconcileState(ctx context.Context, sys *system) (string, error) {
	v.mu.Lock()
	uncertain := v.stateUncertain
	v.mu.Unlock()
	if !uncertain {
		return "", nil
	}
	props, err := sys.properties(ctxDeadline(ctx))
	if err != nil {
		if isNotFoundOrStopped(err) {
			return "", err
		}
		return "", readbackUncertainError(ctx, err)
	}
	if ctx.Err() != nil {
		// The result came back after the command ended. The command must not
		// succeed on it, and the record keeps its uncertainty for the next
		// command to confirm.
		return "", readbackUncertainError(ctx, nil)
	}
	switch props.State {
	case hcsStatePaused:
		v.recordTransition(true)
	case hcsStateRunning:
		v.recordTransition(false)
	default:
		return "", nil
	}
	return props.State, nil
}

// readbackUncertainError reports a state readback that did not confirm the
// live state. It wraps vmruntime.ErrStateUncertain, the readback error (if
// any) and the cause of an ended ctx, so that callers can match each of them.
func readbackUncertainError(ctx context.Context, err error) error {
	cause := ctx.Err()
	switch {
	case err != nil && cause != nil && !errors.Is(err, cause):
		return fmt.Errorf("%w: read the live state of an unconfirmed transition: %w: %w", vmruntime.ErrStateUncertain, err, cause)
	case err != nil:
		return fmt.Errorf("%w: read the live state of an unconfirmed transition: %w", vmruntime.ErrStateUncertain, err)
	default:
		return fmt.Errorf("%w: read the live state of an unconfirmed transition after the command ended: %w", vmruntime.ErrStateUncertain, cause)
	}
}

// Snapshot writes the disk. Snapshots are disk-only in this version: the
// HCS save state (HcsSaveComputeSystem) is not used, so a create from a
// snapshot always boots the disk cold.
func (r *Runtime) Snapshot(ctx context.Context, m vmruntime.VM, dir string) (vmruntime.SnapshotInfo, error) {
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	// An unconfirmed pause or resume can leave the paused record stale, and a
	// stale record would capture a running disk unpaused or resume a source
	// that was paused before the snapshot.
	if sys, serr := v.system(); serr == nil {
		if _, rerr := v.reconcileState(ctx, sys); rerr != nil {
			return vmruntime.SnapshotInfo{SourceStateUncertain: errors.Is(rerr, vmruntime.ErrStateUncertain)}, rerr
		}
	}
	v.mu.Lock()
	wasPaused := v.paused
	v.mu.Unlock()
	// A paused VM was flushed by its Pause; Pause flushes a running one. A
	// failed resume after a completed capture fails the snapshot, so no READY
	// record is saved for a VM that stays paused.
	info, err := vmruntime.SnapshotWithPause(r.logger, v.id, wasPaused,
		func() error { return r.Pause(ctx, m) },
		func() error { return r.Resume(context.Background(), m) },
		func() (vmruntime.SnapshotInfo, error) { return r.captureDisk(ctx, v, dir) })
	// The helper reports PAUSED for any failed resume. A VM whose exit is
	// already confirmed is not paused, and the manager must not record it as
	// paused: the exit watcher finalizes the sandbox with its real end reason.
	if err != nil && (info.SourceState == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED || info.SourceStateUncertain) && v.exitConfirmed() {
		r.logger.Info("snapshot source exited during the snapshot; not reporting it as paused", "sandbox_id", v.id)
		info.SourceState = ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED
		info.SourceStateUncertain = false
	}
	return info, err
}

// exitConfirmed reports without blocking whether the exit of the compute
// system is confirmed. It checks the native exit signal of the system as well
// as the VM's own exit channel, because the runtime watcher forwards the
// native signal to the channel asynchronously.
func (v *vm) exitConfirmed() bool {
	select {
	case <-v.exited:
		return true
	default:
	}
	v.mu.Lock()
	sys := v.sys
	v.mu.Unlock()
	return sys != nil && sys.exitConfirmed()
}

// captureDisk copies the disk of the paused VM v into dir. The copy ends
// early when ctx ends; the resume of the VM does not depend on ctx.
func (r *Runtime) captureDisk(ctx context.Context, v *vm, dir string) (vmruntime.SnapshotInfo, error) {
	start := time.Now()
	src, dst := filepath.Join(v.dir, diskFile), filepath.Join(dir, snapDisk)
	if v.guestOS == ownsandv1.GuestOs_GUEST_OS_WINDOWS {
		src, dst = filepath.Join(v.dir, windowsDiskFile), filepath.Join(dir, snapWindowsDisk)
		if err := copyFile(ctx, filepath.Join(v.dir, images.MetadataFile), filepath.Join(dir, images.MetadataFile)); err != nil {
			return vmruntime.SnapshotInfo{}, err
		}
	}
	if err := copyFile(ctx, src, dst); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	st, err := os.Stat(dst)
	if err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	r.logger.Info("disk snapshot written", "sandbox_id", v.id, "bytes", st.Size(), "copy_ms", time.Since(start).Milliseconds())
	return vmruntime.SnapshotInfo{SizeBytes: st.Size()}, nil
}

// errStopUnconfirmed marks a stop that could not confirm the exit of a compute
// system. The system may still run and hold its disk, so the outcome is
// unknown and a caller keeps the state and the files and retries the stop.
var errStopUnconfirmed = errors.New("hcsrt: the exit of the compute system is not confirmed")

// stopSystemTimeout is how long stopSystem waits for confirmation after it
// asked the HCS to terminate the system. It is a variable only so that tests
// can shorten the wait; it equals stopTimeout otherwise.
var stopSystemTimeout = stopTimeout

// stopSystem requests termination and closes the handle after waiting for
// exit confirmation. Another owner can hold a handle and keep the VM alive
// after closure. An unconfirmed stop returns errStopUnconfirmed so a retry
// can reopen the system by ID.
func (r *Runtime) stopSystem(sandboxID string, sys *system) error {
	if sys.pending != nil {
		done, err := r.settleCreate(sandboxID, sys)
		if err != nil || done {
			return err
		}
	}
	termErr := sys.terminate()
	if termErr != nil {
		r.logger.Warn("terminate VM failed", "sandbox_id", sandboxID, "error", termErr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), stopSystemTimeout)
	defer cancel()
	waitErr := sys.waitExit(ctx)
	sys.close()
	if sys.exitConfirmed() {
		return nil
	}
	r.logger.Error("VM exit is unconfirmed", "sandbox_id", sandboxID, "error", waitErr)
	if termErr != nil {
		return fmt.Errorf("%w: sandbox %s: terminate: %w; wait for exit: %w", errStopUnconfirmed, sandboxID, termErr, waitErr)
	}
	return fmt.Errorf("%w: sandbox %s: %w", errStopUnconfirmed, sandboxID, waitErr)
}

// settleCreate resolves the pending create of sys before a stop. The HCS can
// still finish a create whose wait timed out, so the system is neither absent
// nor stoppable until the create has a result:
//   - a failed create means that no compute system exists: the system is
//     released and the stop is confirmed (done is true);
//   - a create that finished without a handle (the HCS returned none when the
//     wait ended) is stopped through a new handle opened by ID (done is true);
//   - a create that finished with a handle goes on with the normal stop (done
//     is false);
//   - a create without a result keeps the pending state and the handle of sys
//     and returns an error that wraps errStopUnconfirmed, so a retry waits for
//     the result again.
func (r *Runtime) settleCreate(sandboxID string, sys *system) (done bool, err error) {
	created, waitErr := sys.pending.settle(stopSystemTimeout)
	if waitErr != nil {
		r.logger.Error("the result of the submitted create is unconfirmed", "sandbox_id", sandboxID, "error", waitErr)
		return true, fmt.Errorf("%w: sandbox %s: wait for the create result: %w", errStopUnconfirmed, sandboxID, waitErr)
	}
	sys.pending = nil
	if !created {
		r.logger.Warn("the submitted create failed, so no compute system exists", "sandbox_id", sandboxID)
		sys.close()
		sys.markExited()
		return true, nil
	}
	if sys.handle == 0 {
		sys.close()
		return true, r.stopOrphanByID(sandboxID, sys.id)
	}
	return false, nil
}

// stopVM stops the VM of v, if it runs, and its network stack. It returns an
// error that wraps errStopUnconfirmed (or the open error of a retry) when the
// exit of the compute system is not confirmed. v then stays not exited and a
// later call stops the system again by its ID.
func (r *Runtime) stopVM(v *vm) error {
	// A concurrent stop must see the first stop's result before it decides
	// whether to reopen the system.
	v.stopMu.Lock()
	defer v.stopMu.Unlock()
	v.stopOnce.Do(func() { close(v.stopping) })
	v.mu.Lock()
	sys, watchDone := v.sys, v.watchDone
	v.sys = nil
	unconfirmed := v.stopUnconfirmed
	stack, netDone := v.net, v.netDone
	v.net, v.netDone = nil, nil
	consoleDone := v.consoleDone
	v.mu.Unlock()
	var stopErr error
	switch {
	case sys != nil:
		stopErr = r.stopSystem(v.id, sys)
		if watchDone != nil {
			<-watchDone
			// The watcher may confirm exit while the handle is closing.
			if sys.exitConfirmed() {
				stopErr = nil
			}
		}
	case unconfirmed:
		// An earlier stop closed the handle without a confirmed exit.
		stopErr = r.stopOrphan(v.id)
	}
	v.mu.Lock()
	v.stopUnconfirmed = stopErr != nil
	if stopErr != nil && sys != nil && sys.pending != nil {
		// The create of sys has no result yet, so its handle is not closed and
		// the next stop settles the same create. There is no handle to reopen
		// by ID.
		v.sys = sys
	}
	v.mu.Unlock()
	if stopErr == nil {
		// A VM without a compute system has nothing else that closes exited.
		v.markExited()
	}
	if stack != nil {
		stack.Close()
	}
	// An unconfirmed stop leaves the log to the worker: the VM may still run.
	if stopErr == nil && consoleDone != nil {
		r.endConsole(v, consoleDone)
	}
	for _, ch := range []chan struct{}{netDone, consoleDone} {
		if ch == nil {
			continue
		}
		select {
		case <-ch:
		case <-time.After(stopTimeout):
			r.logger.Warn("VM helper goroutine did not end", "sandbox_id", v.id)
		}
	}
	return stopErr
}

// openSystemFunc opens a compute system by ID. It is a variable only so that
// tests can inject an open failure without a Hyper-V host; remove it when the
// HCS calls sit behind an interface.
var openSystemFunc = openSystem

// stopOrphan stops a compute system of the sandbox that no tracked VM owns,
// for example one that an earlier agent process left. It returns nil when the
// system is confirmed stopped or absent (not found or stopped already) and an
// error when its state is unknown, so a caller never takes an unknown state
// for an absent system. The state is unknown when the open fails for another
// reason and when the system opened but its exit is not confirmed (the error
// wraps errStopUnconfirmed).
func (r *Runtime) stopOrphan(sandboxID string) error {
	return r.stopOrphanByID(sandboxID, systemID(sandboxID))
}

// stopOrphanByID is stopOrphan for a compute system with the given HCS ID.
// sandboxID only labels the logs and errors.
func (r *Runtime) stopOrphanByID(sandboxID, computeID string) error {
	sys, err := openSystemFunc(computeID)
	if err != nil {
		if isNotFoundOrStopped(err) {
			return nil
		}
		r.logger.Warn("open compute system failed", "sandbox_id", sandboxID, "error", err)
		return fmt.Errorf("hcsrt: open the compute system of sandbox %s: %w", sandboxID, err)
	}
	r.logger.Warn("stopping a compute system without a tracked VM", "sandbox_id", sandboxID)
	return r.stopSystem(sandboxID, sys)
}

// Delete stops the VM of the sandbox and removes its files. When the stop
// outcome of a compute system is unknown, whether the system is tracked or
// not, Delete returns the error and keeps the registration and the VM
// directory: a VM that still runs may hold its disk, and the sandbox manager
// retries the delete.
func (r *Runtime) Delete(_ context.Context, sandboxID string) error {
	// An admitted create of the sandbox may still hold or attach a native
	// handle. Cancel it and wait for its cleanup first, so that this delete
	// stops what the create owns instead of racing it.
	r.joinCreates(sandboxID, false)
	r.mu.Lock()
	v, ok := r.vms[sandboxID]
	r.mu.Unlock()
	if ok {
		if err := r.stopVM(v); err != nil {
			r.logger.Warn("delete keeps the VM registration and directory because the exit of the compute system is not confirmed", "sandbox_id", sandboxID, "error", err)
			return err
		}
		r.mu.Lock()
		if r.vms[sandboxID] == v {
			delete(r.vms, sandboxID)
		}
		r.mu.Unlock()
	} else if hcsLoad() == nil {
		if err := r.stopOrphan(sandboxID); err != nil {
			r.logger.Warn("delete keeps the VM directory because the compute system state is unknown", "sandbox_id", sandboxID, "error", err)
			return err
		}
	}
	if r.opts.VMsDir != "" {
		return removeVMFiles(r.vmDir(sandboxID))
	}
	return nil
}

// Inventory tests replace these HCS calls to exercise Running and the
// Hyper-V check without a Hyper-V host.
var (
	hcsLoadFunc            = hcsLoad
	hcsLoadMemoryStateFunc = hcsLoadMemoryState
	enumerateSystemsFunc   = enumerateSystems
)

// Running lists the sandboxes with a running or paused VM, including
// compute systems of an earlier agent process (owner ownsand-agent), so
// that the agent stops them after a restart. When the HCS loads but the
// enumeration of its compute systems fails, the inventory is incomplete:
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
	systems, err := enumerateSystemsFunc(context.Background(), Owner)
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
// Close. A create whose stop is unconfirmed stays registered, so the sweep
// stops it again and reports the error.
func (r *Runtime) Close() error {
	r.stop()
	<-r.done
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	r.joinCreates("", true)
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
