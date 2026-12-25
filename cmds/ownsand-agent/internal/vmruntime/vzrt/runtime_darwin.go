// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/Code-Hex/vz/v3"
	"golang.org/x/sys/unix"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/gpt"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestsync"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netpolicy"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netstack"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/internal/fsutil"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Timeouts of the runtime.
const (
	readyTimeout = 60 * time.Second
	// macOSReadyTimeout covers a macOS cold boot, which takes far longer
	// than a Linux boot.
	macOSReadyTimeout     = 5 * time.Minute
	dialTimeout           = 10 * time.Second
	snapshotResumeTimeout = 10 * time.Second
)

var errVMTerminalState = errors.New("VM reached a terminal state")

// guestLink is the link of every OUTBOUND sandbox: each sandbox has its own
// network stack, so every sandbox uses the same addresses.
var guestLink = mustLink(netpolicy.LinkFor(1))

func mustLink(l netpolicy.Link, err error) netpolicy.Link {
	if err != nil {
		panic(err)
	}
	return l
}

// Runtime runs Virtualization.framework VMs.
type Runtime struct {
	opts   Options
	logger *slog.Logger
	filter *netpolicy.Filter
	stop   context.CancelFunc
	done   chan struct{}
	mu     sync.Mutex
	vms    map[string]*vm
	// flushGuestFn replaces the guest sync before a pause in tests, so they
	// need no guest. It is nil in production.
	flushGuestFn func(ctx context.Context, v *vm) error
	// statArtifact replaces os.Stat when a capture reads the sizes of its
	// artifacts in tests. It is nil in production.
	statArtifact func(path string) (os.FileInfo, error)
	// stateOps replaces the native calls of the memory-state pause in tests, so
	// they need no VM. It is nil in production.
	stateOps *memoryStateOps
}

var _ vmruntime.Runtime = (*Runtime)(nil)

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

// Kind returns RuntimeKindVirtualization.
func (r *Runtime) Kind() config.RuntimeKind { return config.RuntimeKindVirtualization }

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

// hasEntitlement reports whether the signed agent enables the
// com.apple.security.virtualization entitlement.
func hasEntitlement(ctx context.Context) (bool, string) {
	exe, err := os.Executable()
	if err != nil {
		return false, "cannot find the agent executable"
	}
	return inspectVirtualizationEntitlement(ctx, exe)
}

func inspectVirtualizationEntitlement(ctx context.Context, exe string) (bool, string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/codesign", "-d", "--entitlements", "-", "--xml", exe).Output()
	if err != nil {
		return false, "cannot inspect the signed entitlements of the agent executable"
	}
	enabled, err := virtualizationEntitlementEnabled(ctx, out)
	if err != nil {
		return false, "cannot read the signed entitlement plist of the agent executable"
	}
	if !enabled {
		return false, "the agent executable lacks an enabled com.apple.security.virtualization entitlement"
	}
	return true, "the agent executable has an enabled com.apple.security.virtualization entitlement"
}

func virtualizationEntitlementEnabled(ctx context.Context, plist []byte) (bool, error) {
	// Read the converted dictionary so dots in the key stay literal.
	cmd := exec.CommandContext(ctx, "/usr/bin/plutil", "-convert", "json", "-o", "-", "--", "-")
	cmd.Stdin = bytes.NewReader(plist)
	out, err := cmd.Output()
	if err != nil {
		return false, err
	}
	var entitlements map[string]any
	if err := json.Unmarshal(out, &entitlements); err != nil {
		return false, err
	}
	enabled, _ := entitlements["com.apple.security.virtualization"].(bool)
	return enabled, nil
}

// Capabilities runs the hypervisor checks.
func (r *Runtime) Capabilities(ctx context.Context) vmruntime.Capabilities {
	var caps vmruntime.Capabilities
	check := func(id string, passed bool, detail string) {
		caps.Checks = append(caps.Checks, &ownsandv1.HypervisorCheck{CheckId: id, Passed: passed, Detail: detail})
	}
	framework := vz.VirtualMachineConfigurationMaximumAllowedCPUCount() > 0
	if framework {
		check(checkFramework, true, fmt.Sprintf("Virtualization.framework allows up to %d vCPUs", vz.VirtualMachineConfigurationMaximumAllowedCPUCount()))
	} else {
		check(checkFramework, false, "Virtualization.framework is not available")
	}
	entitled, detail := hasEntitlement(ctx)
	check(checkEntitlement, entitled, detail)
	image := fileExists(r.opts.Kernel) && fileExists(r.opts.Rootfs)
	if image {
		check(checkImage, true, "kernel and root file system are present")
	} else {
		check(checkImage, false, "kernel or root file system is missing")
	}
	check(checkNetwork, true, "OUTBOUND sandboxes use the agent's userspace network stack")
	if r.opts.MemoryStatePause {
		problem := memoryStatePauseProblem()
		if problem == "" && (!framework || !entitled) {
			problem = "Virtualization.framework is not usable; see the other checks"
		}
		if problem == "" {
			check(vmruntime.CheckMemoryStatePause, true, "a pause saves the VM memory to disk and stops the VM")
		} else {
			check(vmruntime.CheckMemoryStatePause, false, problem)
		}
	}
	mac := r.macOSImage(ctx)
	check(checkMacOSImage, mac.state == images.ProbePresent, mac.detail)
	if framework && entitled {
		caps.GuestOSes = []ownsandv1.GuestOs{ownsandv1.GuestOs_GUEST_OS_LINUX}
		if image {
			caps.BaseImages = []ownsandv1.BaseImage{ownsandv1.BaseImage_BASE_IMAGE_LINUX}
		}
		if macOSGuestsSupported {
			caps.MacOSGuestsSupported = true
			caps.GuestOSes = append(caps.GuestOSes, ownsandv1.GuestOs_GUEST_OS_MACOS)
			if mac.state == images.ProbePresent {
				caps.BaseImages = append(caps.BaseImages, ownsandv1.BaseImage_BASE_IMAGE_MACOS)
				caps.MacOSHardwareModels = [][]byte{mac.model}
			}
		}
	}
	if mac.state == images.ProbeDeferred {
		// Not a missing image: the caller keeps its last sample. This does not
		// depend on the framework or entitlement check: without the marker, a
		// failed check would turn the unsampled image into a missing one. Only
		// a host that runs macOS guests defers (see macOSImage).
		caps.Deferred = append(caps.Deferred, vmruntime.DeferredBaseImage{
			BaseImage: ownsandv1.BaseImage_BASE_IMAGE_MACOS, CheckID: checkMacOSImage, Cause: mac.cause,
		})
	}
	return caps
}

type vm struct {
	id        string
	dir       string
	guestOS   ownsandv1.GuestOs
	machine   *vz.VirtualMachine
	machineID []byte
	// hardwareModel is the hardware model of a macOS guest.
	hardwareModel []byte
	watcher       *machineWatcher[vz.VirtualMachineState]
	restore       ownsandv1.SandboxRestorePath
	network       ownsandv1.NetworkMode
	net           *netstack.Network
	netConn       net.Conn
	// guestMAC and gatewayMAC are the link addresses of an OUTBOUND sandbox. A
	// restore of a saved memory state sets them to the addresses that the guest
	// knows; otherwise the first configuration chooses them.
	guestMAC   net.HardwareAddr
	gatewayMAC net.HardwareAddr
	vcpu       int32
	memMiB     int64
	mu         sync.Mutex
	paused     bool
	// stateUncertain is set when a native pause or resume succeeded but the
	// state poll did not confirm the target (vmruntime.ErrStateUncertain), so
	// paused may not match the VM. reconcileState clears it after it reads a
	// settled native state. It is guarded by mu.
	stateUncertain bool
	// savedDir is the directory of a memory state that is staged for a VM whose
	// stop is not confirmed. It is guarded by mu.
	savedDir string
	// console is the bounded writer of console.log. Create opens it once, so
	// the memory-restore attempt and the cold-boot fallback share one file and
	// one byte counter. Delete and the failed-create cleanup close it after the
	// VM stopped; stopVM must not, because the fallback boots again.
	console *vmruntime.CappedLog
	// consoleIn is the write end of the guest console input pipe of the
	// current VM configuration. It stays open and unused, so that the guest
	// never reads an EOF from its console; stopVM closes it.
	consoleIn  *os.File
	consoleOut *consoleDrain
	// consoleStalled is the last drain that was abandoned in a log write, or
	// nil. Its done channel stays open while that write is pending.
	consoleStalled *consoleDrain
	// stopMu serializes cleanup with installation of the machine, its watcher,
	// and the console pipes. It also protects consoleIn, consoleOut and
	// consoleStalled.
	stopMu sync.Mutex
	// ops replaces the Virtualization.framework pause, resume and state calls
	// in tests, so they need no native VM. It is nil in production.
	ops *machineOps
}

// machineOps are the native calls that move a VM between running and paused.
type machineOps struct {
	pause  func() error
	resume func() error
	state  func() vz.VirtualMachineState
}

// nativeOps returns the native calls for machine.
func (v *vm) nativeOps(machine *vz.VirtualMachine) machineOps {
	if v.ops != nil {
		return *v.ops
	}
	return machineOps{pause: machine.Pause, resume: machine.Resume, state: machine.State}
}

func (v *vm) SandboxID() string                         { return v.id }
func (v *vm) RestorePath() ownsandv1.SandboxRestorePath { return v.restore }
func (v *vm) Exited() <-chan struct{} {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.watcher == nil {
		return nil
	}
	return v.watcher.exited
}

// current returns the VM object, or an error after the VM was stopped.
func (v *vm) current() (*vz.VirtualMachine, <-chan struct{}, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.machine == nil {
		return nil, nil, fmt.Errorf("vzrt: sandbox %s has no running VM", v.id)
	}
	return v.machine, v.watcher.exited, nil
}

// Dial connects to the guest helper through the virtio socket device.
func (v *vm) Dial(ctx context.Context) (net.Conn, error) {
	machine, exited, err := v.current()
	if err != nil {
		return nil, err
	}
	return DialGuest(ctx, machine, GuestPort, exited)
}

func (r *Runtime) vmDir(id string) string { return filepath.Join(r.opts.VMsDir, id) }

// copyFile copies src to dst with an APFS clone where possible. Clonefile
// cannot be interrupted. A streamed copy checks ctx between chunks.
func copyFile(ctx context.Context, src, dst string) error {
	return copyFileWithClone(ctx, src, dst, unix.Clonefile)
}

func copyFileWithClone(ctx context.Context, src, dst string, cloneFile func(string, string, int) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_ = os.Remove(dst)
	if err := ctx.Err(); err != nil {
		return err
	}
	cloneErr := cloneFile(src, dst, unix.CLONE_NOFOLLOW)
	if err := ctx.Err(); err != nil || cloneErr == nil {
		return err
	}
	return copyFileStream(ctx, src, dst)
}

func copyFileStream(ctx context.Context, src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	var copyErr error
	if ctx.Done() == nil {
		_, copyErr = io.Copy(out, in)
	} else {
		_, copyErr = fsutil.CopyContext(ctx, out, in)
	}
	if copyErr != nil {
		out.Close()
		return copyErr
	}
	if err := out.Close(); err != nil {
		return err
	}
	return ctx.Err()
}

// growFile enlarges a disk image to size bytes; the guest grows its file
// system at boot. A smaller size keeps the image.
func growFile(path string, size int64) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if size <= st.Size() {
		return nil
	}
	return os.Truncate(path, size)
}

// Create boots a VM for the sandbox.
func (r *Runtime) Create(ctx context.Context, spec vmruntime.Spec) (vmruntime.VM, error) {
	return r.createVM(ctx, spec, r.createOps())
}

func (r *Runtime) createOps() vmCreateOps {
	return vmCreateOps{
		cloneFile: unix.Clonefile,
		growFile:  growFile,
		fitGPT:    gpt.Fit,
		setClock: func(ctx context.Context, v *vm, now time.Time) error {
			return guestclient.SetClockOnce(ctx, v.Dial, now)
		},
		stopRestore: r.stopVM,
	}
}

// vmCreateOps lets tests inject failures during disk preparation or restore.
type vmCreateOps struct {
	cloneFile   func(string, string, int) error
	growFile    func(string, int64) error
	fitGPT      func(string) error
	setClock    func(context.Context, *vm, time.Time) error
	stopRestore func(*vm) error
}

func (ops vmCreateOps) copyFile(ctx context.Context, src, dst string) error {
	return copyFileWithClone(ctx, src, dst, ops.cloneFile)
}

// runCreateStep checks cancellation around a synchronous create operation.
func runCreateStep(ctx context.Context, run func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	stepErr := run()
	if err := ctx.Err(); err != nil {
		return err
	}
	return stepErr
}

func (r *Runtime) createVM(ctx context.Context, spec vmruntime.Spec, ops vmCreateOps) (vmruntime.VM, error) {
	switch spec.GuestOS {
	case ownsandv1.GuestOs_GUEST_OS_LINUX:
	case ownsandv1.GuestOs_GUEST_OS_MACOS:
		return r.createMacOS(ctx, spec, ops)
	default:
		return nil, fmt.Errorf("%w: macOS hosts run Linux and macOS guests", vmruntime.ErrUnsupported)
	}
	if !fileExists(r.opts.Kernel) {
		return nil, fmt.Errorf("%w: the Linux kernel is missing", vmruntime.ErrUnsupported)
	}
	diskBytes := spec.Resources.GetDiskGib() << 30
	if spec.Snapshot == nil {
		baseDisk, err := os.Stat(r.opts.Rootfs)
		if err != nil || !baseDisk.Mode().IsRegular() {
			return nil, fmt.Errorf("%w: the Linux base image is missing", vmruntime.ErrUnsupported)
		}
		if err := checkBaseDiskCapacity(baseDisk.Size(), diskBytes); err != nil {
			return nil, err
		}
	} else if err := checkSnapshotDiskImage(filepath.Join(spec.Snapshot.Dir, snapDisk), spec.Resources.GetDiskGib()); err != nil {
		// A legacy snapshot can hold a disk that is larger than its recorded
		// size. Reject a smaller request before any VM, disk copy or memory
		// restore exists.
		logSnapshotDiskRejected(r.logger, spec, err)
		return nil, err
	}
	if err := os.RemoveAll(spec.Dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(spec.Dir, 0o700); err != nil {
		return nil, err
	}
	v := &vm{id: spec.SandboxID, dir: spec.Dir, network: spec.NetworkMode, guestOS: spec.GuestOS,
		vcpu: spec.Resources.GetVcpuCount(), memMiB: spec.Resources.GetMemoryMib()}
	// cleanup releases everything of a failed create: the sandbox manager
	// records the sandbox as FAILED and calls Delete again from its tick only
	// while a failed-create cleanup marker is pending; discard leaves nothing
	// for such a retry to release.
	cleanup := func() { r.discard(v) }
	console, err := vmruntime.OpenCappedLog(filepath.Join(spec.Dir, consoleFile), vmruntime.ConsoleLogLimit,
		r.logger, spec.SandboxID, vmruntime.ConsoleLogKindConsole)
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("vzrt: open the console log: %w", err)
	}
	v.console = console

	memoryRestore := vmruntime.MemoryRestoreEligible(spec, memoryStateSupported)
	src := r.opts.Rootfs
	if spec.Snapshot != nil {
		src = filepath.Join(spec.Snapshot.Dir, snapDisk)
	}
	disk := filepath.Join(spec.Dir, diskFile)
	if err := ops.copyFile(ctx, src, disk); err != nil {
		cleanup()
		return nil, fmt.Errorf("vzrt: prepare disk: %w", err)
	}
	// The image builder can replace the rootfs between the source check and the copy.
	if spec.Snapshot == nil {
		copiedDisk, err := os.Stat(disk)
		if err != nil {
			cleanup()
			return nil, fmt.Errorf("vzrt: stat copied base disk: %w", err)
		}
		if err := checkBaseDiskCapacity(copiedDisk.Size(), diskBytes); err != nil {
			cleanup()
			return nil, err
		}
	}
	r.mu.Lock()
	r.vms[spec.SandboxID] = v
	r.mu.Unlock()

	if memoryRestore {
		err := r.restoreMemory(ctx, v, spec)
		if err == nil && ctx.Err() == nil {
			err = syncRestoreClock(ctx, r.logger, v.id, func(ctx context.Context, now time.Time) error {
				return ops.setClock(ctx, v, now)
			})
		}
		if err == nil && ctx.Err() == nil {
			v.restore = ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE
			r.logger.Info("VM restored from memory state", "sandbox_id", v.id)
			return v, nil
		}
		if cleanupErr := finishFailedRestore(ctx, err, func() error { return ops.stopRestore(v) }, cleanup); cleanupErr != nil {
			return nil, cleanupErr
		}
		r.logger.Warn("memory-state restore failed; booting the snapshot disk cold", "sandbox_id", v.id, "error", err)
		if err := ops.copyFile(ctx, src, disk); err != nil {
			cleanup()
			return nil, fmt.Errorf("vzrt: prepare disk: %w", err)
		}
	}
	if err := runCreateStep(ctx, func() error { return ops.growFile(disk, diskBytes) }); err != nil {
		cleanup()
		return nil, fmt.Errorf("vzrt: resize disk: %w", err)
	}
	if err := r.coldBoot(ctx, v, spec); err != nil {
		cleanup()
		return nil, err
	}
	if spec.Snapshot != nil {
		v.restore = ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT
	} else {
		v.restore = ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_BASE_IMAGE
	}
	r.logger.Info("VM started", "sandbox_id", v.id, "restore_path", v.restore.String())
	return v, nil
}

// configure builds the VM configuration of v. machineID is the generic
// machine identifier to reuse (for a memory-state restore), or nil for a
// new one.
func (r *Runtime) configure(v *vm, spec vmruntime.Spec, machineID []byte) (*vz.VirtualMachineConfiguration, error) {
	memoryBytes, err := memoryMiBToBytes(spec.Resources.GetMemoryMib())
	if err != nil {
		return nil, err
	}
	cmdline := "console=hvc0 root=/dev/vda rw init=/sbin/init panic=1 random.trust_cpu=on"
	if spec.NetworkMode == ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND {
		cmdline += " " + guestLink.KernelIPArg()
	}
	boot, err := vz.NewLinuxBootLoader(r.opts.Kernel, vz.WithCommandLine(cmdline))
	if err != nil {
		return nil, err
	}
	cfg, err := vz.NewVirtualMachineConfiguration(boot, uint(spec.Resources.GetVcpuCount()), memoryBytes)
	if err != nil {
		return nil, err
	}
	var id *vz.GenericMachineIdentifier
	if machineID != nil {
		id, err = vz.NewGenericMachineIdentifierWithData(machineID)
	} else {
		id, err = vz.NewGenericMachineIdentifier()
	}
	if err != nil {
		return nil, err
	}
	platform, err := vz.NewGenericPlatformConfiguration(vz.WithGenericMachineIdentifier(id))
	if err != nil {
		return nil, err
	}
	cfg.SetPlatformVirtualMachineConfiguration(platform)
	v.machineID = id.DataRepresentation()

	attachment, err := vz.NewDiskImageStorageDeviceAttachmentWithCacheAndSync(filepath.Join(v.dir, diskFile), false,
		vz.DiskImageCachingModeAutomatic, vz.DiskImageSynchronizationModeFull)
	if err != nil {
		return nil, err
	}
	block, err := vz.NewVirtioBlockDeviceConfiguration(attachment)
	if err != nil {
		return nil, err
	}
	cfg.SetStorageDevicesVirtualMachineConfiguration([]vz.StorageDeviceConfiguration{block})

	sock, err := vz.NewVirtioSocketDeviceConfiguration()
	if err != nil {
		return nil, err
	}
	cfg.SetSocketDevicesVirtualMachineConfiguration([]vz.SocketDeviceConfiguration{sock})

	entropy, err := vz.NewVirtioEntropyDeviceConfiguration()
	if err != nil {
		return nil, err
	}
	cfg.SetEntropyDevicesVirtualMachineConfiguration([]*vz.VirtioEntropyDeviceConfiguration{entropy})

	serial, abortConsole, err := r.attachConsole(v)
	if err != nil {
		return nil, err
	}
	// Release the console pipes on every later error return.
	configured := false
	defer func() {
		if !configured {
			abortConsole()
		}
	}()
	cfg.SetSerialPortsVirtualMachineConfiguration([]*vz.VirtioConsoleDeviceSerialPortConfiguration{serial})

	if spec.NetworkMode == ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND {
		if v.guestMAC == nil {
			if v.guestMAC, err = netstack.RandomMAC(); err != nil {
				return nil, err
			}
		}
		dev, err := r.attachNetwork(v, v.guestMAC)
		if err != nil {
			return nil, err
		}
		cfg.SetNetworkDevicesVirtualMachineConfiguration([]*vz.VirtioNetworkDeviceConfiguration{dev})
	}
	if ok, err := cfg.Validate(); !ok || err != nil {
		return nil, fmt.Errorf("vzrt: invalid VM configuration: %w", err)
	}
	configured = true
	return cfg, nil
}

// attachConsole connects the virtio console of v to the bounded console log
// through a pair of pipes and a file-handle serial attachment, so the agent
// counts and caps every guest console byte; a file attachment would let the
// guest grow console.log without a limit.
//
// The framework duplicates both descriptors it receives, so the agent closes
// its copies of the guest-side ends right after the attachment exists. The
// output pipe then reports EOF when the framework releases its copy. A
// goroutine drains the output pipe into v.console, which discards everything
// past the cap (see startConsole for a stalled earlier write). The write end
// of the input pipe stays open on v: nothing is sent to the guest, and a closed
// input would read as EOF there.
//
// The returned abort releases the pipes when the caller does not use the
// returned port after all; it must not be called otherwise.
func (r *Runtime) attachConsole(v *vm) (*vz.VirtioConsoleDeviceSerialPortConfiguration, func(), error) {
	v.stopMu.Lock()
	defer v.stopMu.Unlock()
	if v.consoleOut != nil {
		return nil, nil, errors.New("vzrt: the previous console is still attached")
	}
	if v.console == nil {
		return nil, nil, errors.New("vzrt: the console log is not open")
	}
	outRead, outWrite, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	inRead, inWrite, err := os.Pipe()
	if err != nil {
		outRead.Close()
		outWrite.Close()
		return nil, nil, err
	}
	// The framework reads guest input from inRead and writes guest output to
	// outWrite.
	attachment, err := vz.NewFileHandleSerialPortAttachment(inRead, outWrite)
	inRead.Close()
	outWrite.Close()
	if err != nil {
		outRead.Close()
		inWrite.Close()
		return nil, nil, err
	}
	serial, err := vz.NewVirtioConsoleDeviceSerialPortConfiguration(attachment)
	if err != nil {
		outRead.Close()
		inWrite.Close()
		return nil, nil, err
	}
	drain := r.startConsole(v, outRead)
	v.consoleIn, v.consoleOut = inWrite, drain
	abort := func() {
		v.stopMu.Lock()
		defer v.stopMu.Unlock()
		if v.consoleOut != drain {
			return
		}
		inWrite.Close()
		drain.abort()
		v.keepStalledConsole(drain)
		v.consoleIn, v.consoleOut = nil, nil
	}
	return serial, abort, nil
}

// startConsole drains the console output pipe of the next VM attempt of v into
// v.console. While the log write of an abandoned drain is pending, the new drain
// discards its output instead of waiting behind that write, so the guest of
// this attempt can continue to write. The caller holds v.stopMu.
func (r *Runtime) startConsole(v *vm, reader *os.File) *consoleDrain {
	var log io.Writer = v.console
	if stalled := v.consoleStalled; stalled != nil {
		select {
		case <-stalled.done:
			v.consoleStalled = nil
		default:
			r.logger.Warn("an earlier console log write is pending; discarding console output until it returns", "sandbox_id", v.id)
			log = &discardWhilePending{log: log, pending: stalled.done}
		}
	}
	return startConsoleDrain(reader, log)
}

// keepStalledConsole remembers a released drain that is still blocked in its
// log write, for startConsole. The caller holds v.stopMu.
func (v *vm) keepStalledConsole(drain *consoleDrain) {
	if drain.wasAbandoned() {
		v.consoleStalled = drain
	}
}

// closeConsole closes the bounded console log of v after its VM stopped. It
// is safe for a VM without a console log.
func (r *Runtime) closeConsole(v *vm) {
	if v.console == nil {
		return
	}
	if err := v.console.Close(); err != nil {
		r.logger.Warn("close console log failed", "sandbox_id", v.id, "error", err)
	}
}

// attachNetwork starts the userspace network stack of v and returns the
// network device with the MAC address mac that is attached to it through a
// datagram socket pair.
func (r *Runtime) attachNetwork(v *vm, mac net.HardwareAddr) (*vz.VirtioNetworkDeviceConfiguration, error) {
	if v.gatewayMAC == nil {
		var err error
		if v.gatewayMAC, err = netstack.RandomMAC(); err != nil {
			return nil, err
		}
	}
	vmFile, conn, err := datagramPair()
	if err != nil {
		return nil, err
	}
	stack, err := netstack.New(netstack.Options{SandboxID: v.id, Link: guestLink, GuestMAC: mac, GatewayMAC: v.gatewayMAC, Filter: r.filter, Logger: r.logger})
	if err != nil {
		vmFile.Close()
		conn.Close()
		return nil, err
	}
	dev, err := networkDevice(vmFile, mac)
	if err != nil {
		stack.Close()
		conn.Close()
		return nil, err
	}
	v.net, v.netConn = stack, conn
	go func() {
		if err := stack.Serve(context.Background(), conn, netstack.FramingDatagram); err != nil {
			r.logger.Warn("sandbox network link ended", "sandbox_id", v.id, "error", err)
		}
	}()
	return dev, nil
}

// datagramPair returns the VM end of a datagram socket pair for a
// file-handle network attachment and the agent end as a connection.
func datagramPair() (*os.File, net.Conn, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		return nil, nil, err
	}
	// Virtualization.framework recommends a send buffer of at least twice
	// the receive buffer for datagram attachments.
	for _, fd := range fds {
		_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_SNDBUF, 1<<20)
		_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RCVBUF, 4<<20)
		unix.CloseOnExec(fd)
	}
	vmFile := os.NewFile(uintptr(fds[0]), "vz-network")
	agentFile := os.NewFile(uintptr(fds[1]), "agent-network")
	conn, err := net.FileConn(agentFile)
	agentFile.Close()
	if err != nil {
		vmFile.Close()
		return nil, nil, err
	}
	return vmFile, conn, nil
}

// networkDevice returns a virtio network device with the MAC address mac on
// a file-handle attachment. It takes ownership of vmFile and closes it when
// configuration ends. The attachment owns its duplicate descriptor.
func networkDevice(vmFile *os.File, mac net.HardwareAddr) (*vz.VirtioNetworkDeviceConfiguration, error) {
	defer vmFile.Close()
	attachment, err := vz.NewFileHandleNetworkDeviceAttachment(vmFile)
	if err != nil {
		return nil, err
	}
	dev, err := vz.NewVirtioNetworkDeviceConfiguration(attachment)
	if err != nil {
		return nil, err
	}
	vzMAC, err := vz.NewMACAddress(mac)
	if err != nil {
		return nil, err
	}
	dev.SetMACAddress(vzMAC)
	return dev, nil
}

// NewIdleNetworkDevice returns a network device with the MAC address mac
// whose link carries no traffic, for the image build: it lets the guest
// create its network service without network access. Close the returned
// closer after the VM stopped.
func NewIdleNetworkDevice(mac net.HardwareAddr) (*vz.VirtioNetworkDeviceConfiguration, io.Closer, error) {
	vmFile, conn, err := datagramPair()
	if err != nil {
		return nil, nil, err
	}
	dev, err := networkDevice(vmFile, mac)
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	// Drain the guest's frames so the socket never fills.
	go func() {
		buf := make([]byte, 65536)
		for {
			if _, err := conn.Read(buf); err != nil {
				return
			}
		}
	}()
	return dev, conn, nil
}

// newMachine creates the VM object of v and watches its state.
func (r *Runtime) newMachine(v *vm, cfg *vz.VirtualMachineConfiguration) error {
	machine, err := vz.NewVirtualMachine(cfg)
	if err != nil {
		return err
	}
	v.stopMu.Lock()
	defer v.stopMu.Unlock()
	v.mu.Lock()
	v.machine = machine
	v.watcher = watchMachine(machine.StateChangedNotify(), terminalState)
	v.mu.Unlock()
	return nil
}

func (r *Runtime) coldBoot(ctx context.Context, v *vm, spec vmruntime.Spec) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cfg, err := r.configure(v, spec, nil)
	if err != nil {
		return err
	}
	if err := r.newMachine(v, cfg); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := v.machine.Start(); err != nil {
		return fmt.Errorf("vzrt: start VM: %w", err)
	}
	return r.waitGuest(ctx, v)
}

// waitGuest waits until the guest helper answers CheckReady.
func (r *Runtime) waitGuest(ctx context.Context, v *vm) error {
	timeout := readyTimeout
	if v.guestOS == ownsandv1.GuestOs_GUEST_OS_MACOS {
		timeout = macOSReadyTimeout
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := guestclient.New(v.Dial)
	defer client.Close()
	done := make(chan error, 1)
	go func() {
		_, err := client.WaitReady(rctx, 100*time.Millisecond)
		done <- err
	}()
	return waitGuestResult(done, v.Exited())
}

func (r *Runtime) lookup(id string) (*vm, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.vms[id]
	if !ok {
		return nil, fmt.Errorf("vzrt: sandbox %s has no VM", id)
	}
	return v, nil
}

// waitState waits until the VM reaches want, exits, or the context ends.
func waitState(ctx context.Context, state func() vz.VirtualMachineState, want vz.VirtualMachineState) error {
	t := time.NewTicker(10 * time.Millisecond)
	defer t.Stop()
	for {
		current := state()
		if current == want {
			return nil
		}
		if terminalState(current) {
			return fmt.Errorf("vzrt: VM state %v, want %v: %w", current, want, errVMTerminalState)
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("vzrt: VM state %v, want %v: %w", current, want, err)
		}
		select {
		case <-ctx.Done():
		case <-t.C:
		}
	}
}

// confirmTransition waits for the VM to reach want after a native pause or
// resume call that returned success. The VM can still reach want after the
// context ends, so an unconfirmed transition wraps vmruntime.ErrStateUncertain
// next to the context cause: the sandbox manager then reconciles the live VM
// on the next request and does not answer from its cached state. A terminal
// VM state is a confirmed outcome and keeps its own error.
func confirmTransition(ctx context.Context, state func() vz.VirtualMachineState, want vz.VirtualMachineState) error {
	err := waitState(ctx, state, want)
	if err == nil || errors.Is(err, errVMTerminalState) {
		return err
	}
	return fmt.Errorf("%w: %w", vmruntime.ErrStateUncertain, err)
}

// Pause flushes the guest page cache and then stops the vCPUs and keeps the
// memory. The flush makes a later disk copy of the paused VM hold every
// write completed before the pause.
//
// Pause starts no native call once ctx has ended: the check runs before the
// flush and again after it, because the flush can return late (or fail) when
// the command was canceled while it ran. A flush failure with a live ctx only
// logs, so the pause still happens.
func (r *Runtime) Pause(ctx context.Context, m vmruntime.VM) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return err
	}
	machine, _, err := v.current()
	if err != nil {
		return err
	}
	live, read, err := v.reconcileState(v.nativeOps(machine).state)
	if err != nil {
		return err
	}
	if read && live == vz.VirtualMachineStatePaused {
		// An earlier pause took effect although its poll saw no Paused state.
		// The guest is stopped, so neither a flush nor a native call can run.
		r.logger.Info("VM already paused", "sandbox_id", v.id)
		return nil
	}
	r.flushForPause(ctx, v)
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.pauseVM(ctx, v)
}

func (r *Runtime) flushForPause(ctx context.Context, v *vm) {
	flush := func(ctx context.Context, v *vm) error { return guestsync.Sync(ctx, v.id, v.Dial) }
	if r.flushGuestFn != nil {
		flush = r.flushGuestFn
	}
	if err := flush(ctx, v); err != nil {
		r.logger.Warn("guest sync before pause failed", "sandbox_id", v.id, "error", err)
	}
}

func (r *Runtime) pauseVM(ctx context.Context, v *vm) error {
	machine, _, err := v.current()
	if err != nil {
		return err
	}
	ops := v.nativeOps(machine)
	if err := ops.pause(); err != nil {
		return fmt.Errorf("vzrt: pause: %w", err)
	}
	if err := confirmTransition(ctx, ops.state, vz.VirtualMachineStatePaused); err != nil {
		v.recordTransitionError(err)
		return err
	}
	v.recordTransition(true)
	return nil
}

// recordTransition records the confirmed outcome of a pause or resume.
func (v *vm) recordTransition(paused bool) {
	v.mu.Lock()
	v.paused, v.stateUncertain = paused, false
	v.mu.Unlock()
}

// recordTransitionError remembers that a pause or resume whose native call
// succeeded may still reach its target state. A definite outcome leaves the
// record as it is. The cached paused flag stays as it was, but stateUncertain
// stops every later command from trusting it.
func (v *vm) recordTransitionError(err error) {
	if !errors.Is(err, vmruntime.ErrStateUncertain) {
		return
	}
	v.mu.Lock()
	v.stateUncertain = true
	v.mu.Unlock()
}

// reconcileState replaces the paused flag with the native state while an
// earlier pause or resume is unconfirmed. It returns the native state it read
// and true, or false when the flag is trusted because nothing was unconfirmed.
//
// A native Paused or Running state is a confirmed outcome and clears the
// uncertainty. A terminal state returns errVMTerminalState, the same error as
// a terminal observation during a transition, so the exit watcher reconciles
// the VM. A transitional state (Pausing, Resuming and so on) leaves the VM
// uncertain and returns an error that wraps vmruntime.ErrStateUncertain: the
// transition that the timed-out command started has not settled, and the
// manager sends the command again.
func (v *vm) reconcileState(state func() vz.VirtualMachineState) (vz.VirtualMachineState, bool, error) {
	v.mu.Lock()
	uncertain := v.stateUncertain
	v.mu.Unlock()
	if !uncertain {
		return 0, false, nil
	}
	live := state()
	switch {
	case live == vz.VirtualMachineStatePaused:
		v.recordTransition(true)
	case live == vz.VirtualMachineStateRunning:
		v.recordTransition(false)
	case terminalState(live):
		return live, true, fmt.Errorf("vzrt: VM state %v after an unconfirmed pause or resume: %w", live, errVMTerminalState)
	default:
		return live, true, fmt.Errorf("%w: VM state %v after an unconfirmed pause or resume", vmruntime.ErrStateUncertain, live)
	}
	return live, true, nil
}

// Resume continues the vCPUs. It starts no native call once ctx has ended.
// When an earlier pause or resume is unconfirmed, it first reads the native
// state: a VM that is already running needs no native call, which would fail.
func (r *Runtime) Resume(ctx context.Context, m vmruntime.VM) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return err
	}
	machine, _, err := v.current()
	if err != nil {
		return err
	}
	ops := v.nativeOps(machine)
	live, read, err := v.reconcileState(ops.state)
	if err != nil {
		return err
	}
	if read && live == vz.VirtualMachineStateRunning {
		// An earlier resume took effect although its poll saw no Running state.
		r.logger.Info("VM already running", "sandbox_id", v.id)
		return nil
	}
	if err := ops.resume(); err != nil {
		return fmt.Errorf("vzrt: resume: %w", err)
	}
	if err := confirmTransition(ctx, ops.state, vz.VirtualMachineStateRunning); err != nil {
		v.recordTransitionError(err)
		return err
	}
	v.recordTransition(false)
	return nil
}

// Snapshot writes the disk and, for NONE sandboxes on Apple silicon, the
// memory state. OUTBOUND sandboxes get disk-only snapshots: their guest
// network configuration is in memory and would not match a restored
// sandbox's network stack.
func (r *Runtime) Snapshot(ctx context.Context, m vmruntime.VM, dir string) (vmruntime.SnapshotInfo, error) {
	if err := ctx.Err(); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	// An unconfirmed pause or resume can leave the paused flag stale, and a
	// stale flag would copy the disk of a running VM without a pause or flush,
	// or skip the resume of a source that was paused before the snapshot.
	if machine, _, cerr := v.current(); cerr == nil {
		if _, _, rerr := v.reconcileState(v.nativeOps(machine).state); rerr != nil {
			// No capture runs. A terminal VM claims no state (the exit watcher
			// reconciles it); an unsettled one stays uncertain for the manager.
			return vmruntime.SnapshotInfo{SourceStateUncertain: errors.Is(rerr, vmruntime.ErrStateUncertain)}, rerr
		}
	}
	v.mu.Lock()
	wasPaused := v.paused
	v.mu.Unlock()
	// A paused VM was flushed by its Pause; flush a running one before capture.
	info, err := vmruntime.SnapshotWithPause(r.logger, v.id, wasPaused,
		func() error {
			r.flushForPause(ctx, v)
			if err := ctx.Err(); err != nil {
				return err
			}
			// Wait for a pause that started so SnapshotWithPause can resume
			// the VM even if the channel closes during the native transition.
			pauseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), StopTimeout)
			defer cancel()
			return r.pauseVM(pauseCtx, v)
		},
		func() error {
			// Recover the source even when the snapshot context has ended.
			// The deadline bounds the state poll after the native Resume call.
			resumeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), snapshotResumeTimeout)
			defer cancel()
			return r.Resume(resumeCtx, m)
		},
		func() (vmruntime.SnapshotInfo, error) { return r.capture(ctx, v, dir) })
	if errors.Is(err, errVMTerminalState) {
		// The VM exit watcher reconciles a terminal source after Snapshot
		// returns and the command lock is released.
		info.SourceState = ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED
	}
	return info, err
}

// capture writes the snapshot content of the paused VM v into dir.
func (r *Runtime) capture(ctx context.Context, v *vm, dir string) (vmruntime.SnapshotInfo, error) {
	if err := ctx.Err(); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	if v.guestOS == ownsandv1.GuestOs_GUEST_OS_MACOS {
		return r.snapshotMacOS(ctx, v, dir)
	}
	info := vmruntime.SnapshotInfo{}
	if memoryStateSupported && v.network == ownsandv1.NetworkMode_NETWORK_MODE_NONE {
		saved, err := r.saveSnapshotMemory(ctx, v, filepath.Join(dir, snapState))
		if err != nil {
			return vmruntime.SnapshotInfo{}, err
		}
		if saved {
			if err := os.WriteFile(filepath.Join(dir, snapMachineID), v.machineID, 0o600); err != nil {
				return vmruntime.SnapshotInfo{}, err
			}
			info.HasMemoryState = true
		}
	}
	if err := copyFile(ctx, filepath.Join(v.dir, diskFile), filepath.Join(dir, snapDisk)); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	size, err := captureSize(dir, v.guestOS, info.HasMemoryState, r.statArtifact)
	if err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	info.SizeBytes = size
	return info, ctx.Err()
}

// saveSnapshotMemory waits for the native save, which cannot be interrupted.
// A native save error permits a disk-only snapshot if the channel is still open.
func (r *Runtime) saveSnapshotMemory(ctx context.Context, v *vm, path string) (bool, error) {
	machine, _, err := v.current()
	if err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	saveErr := saveMemory(machine, path)
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if saveErr != nil {
		r.logger.Warn("saving the memory state failed; taking a disk-only snapshot", "sandbox_id", v.id, "error", saveErr)
		os.Remove(path)
		return false, nil
	}
	return true, nil
}

// restoreMemory creates the VM of v with the snapshot's machine identifier
// and restores its saved state, then resumes it and waits for the guest
// helper.
func (r *Runtime) restoreMemory(ctx context.Context, v *vm, spec vmruntime.Spec) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	machineID, err := os.ReadFile(filepath.Join(spec.Snapshot.Dir, snapMachineID))
	if err != nil {
		return err
	}
	if err := checkRestoreMachineID(machineID, snapMachineID); err != nil {
		return err
	}
	cfg, err := r.configure(v, spec, machineID)
	if err != nil {
		return err
	}
	if err := r.newMachine(v, cfg); err != nil {
		return err
	}
	statePath := filepath.Join(spec.Snapshot.Dir, snapState)
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := restoreMemory(v.machine, statePath); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := v.machine.Resume(); err != nil {
		return fmt.Errorf("vzrt: resume restored VM: %w", err)
	}
	return r.waitGuest(ctx, v)
}

// vzMachine adapts a Virtualization.framework VM to stoppableMachine.
type vzMachine struct{ m *vz.VirtualMachine }

func (z vzMachine) Terminal() (vz.VirtualMachineState, bool) {
	state := z.m.State()
	return state, terminalState(state)
}

// A terminal notification can let cleanup discard the last tracked handle
// while either native call is in progress. Keep the VM and its queue alive
// until the call returns.
func (z vzMachine) CanStop() bool {
	ok := z.m.CanStop()
	runtime.KeepAlive(z.m)
	return ok
}

func (z vzMachine) Stop() error {
	err := z.m.Stop()
	runtime.KeepAlive(z.m)
	return err
}

// StopVMForCleanup confirms that machine reached a terminal state. It uses
// the runtime stop timeout for both the request and the wait. It returns
// primary, if any, on success. If termination is unconfirmed, it joins the
// stop failure and ErrVMMayRun with primary.
func StopVMForCleanup(primary error, machine *vz.VirtualMachine, exited <-chan struct{}) error {
	return stopForCleanup(primary, vzMachine{machine}, exited, StopTimeout)
}

// consoleDrainTimeout bounds the wait for the framework to close its pipe.
const consoleDrainTimeout = time.Second

// stopVM stops the VM of v, if it runs, then releases its network and console
// pipes. It returns an error and keeps the VM handle and its resources when the
// framework rejects the stop or the VM does not reach a terminal state in
// time: the VM may still run then, so the caller must keep the sandbox state
// and may call stopVM again. Cleanup drains the console before a cold-boot
// fallback can use the same log.
func (r *Runtime) stopVM(v *vm) error {
	v.stopMu.Lock()
	defer v.stopMu.Unlock()
	v.mu.Lock()
	machine, watcher := v.machine, v.watcher
	v.mu.Unlock()
	if machine != nil {
		if err := watcher.stop(vzMachine{machine}, StopTimeout); err != nil {
			r.logger.Error("VM did not stop", "sandbox_id", v.id, "error", err)
			return err
		}
	}
	// The VM is gone: nothing uses the network stack any more.
	v.mu.Lock()
	v.machine = nil
	stack, conn := v.net, v.netConn
	v.net, v.netConn = nil, nil
	v.mu.Unlock()
	if stack != nil {
		stack.Close()
	}
	if conn != nil {
		conn.Close()
	}
	if v.consoleIn != nil {
		v.consoleIn.Close()
	}
	if v.consoleOut != nil && v.consoleOut.finish(consoleDrainTimeout) {
		r.logger.Warn("console drain timed out", "sandbox_id", v.id, "timeout", consoleDrainTimeout, "abandoned", v.consoleOut.wasAbandoned())
		v.keepStalledConsole(v.consoleOut)
	}
	v.consoleIn, v.consoleOut = nil, nil
	return nil
}

// removeVMDir removes the VM directory of the sandbox.
func (r *Runtime) removeVMDir(sandboxID string) error {
	if r.opts.VMsDir == "" {
		return nil
	}
	return removeVMFiles(r.vmDir(sandboxID))
}

// discard releases the VM of a failed create: it stops the VM and then
// removes the sandbox directory. When the VM does not stop, it keeps the
// tracked handle and the directory, because the files are still in use; the
// runtime lists the VM in Running, and Delete and Close retry the stop.
func (r *Runtime) discard(v *vm) {
	err := releaseAfterStop(&r.mu, r.vms, v.id, v,
		func() error { return r.stopVM(v) },
		func() error {
			r.closeConsole(v)
			return removeVMFiles(v.dir)
		})
	if err != nil {
		r.logger.Error("discard of a failed create incomplete; the VM stays tracked for a retry", "sandbox_id", v.id, "error", err)
	}
}

// Delete stops the VM of the sandbox and removes its files. When the VM does
// not stop, it returns an error and keeps the VM handle and the files, so
// the sandbox manager can retry the delete; the files are removed only after
// the VM reached a terminal state.
func (r *Runtime) Delete(_ context.Context, sandboxID string) error {
	r.mu.Lock()
	v, ok := r.vms[sandboxID]
	r.mu.Unlock()
	remove := func() error { return r.removeVMDir(sandboxID) }
	if !ok {
		return remove()
	}
	return releaseAfterStop(&r.mu, r.vms, sandboxID, v,
		func() error { return r.stopVM(v) },
		func() error {
			r.closeConsole(v)
			return remove()
		})
}

// Running lists the sandboxes with a running or paused VM. VMs run inside
// the agent process, so no VM outlives an earlier agent process.
func (r *Runtime) Running(context.Context) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ids := make([]string, 0, len(r.vms))
	for id, v := range r.vms {
		exited := v.Exited()
		if exited == nil {
			continue
		}
		select {
		case <-exited:
		default:
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// Close stops every VM and the filter refresh. The files of a sandbox with a
// saved memory state stay for the next agent process.
func (r *Runtime) Close() error {
	r.stop()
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
