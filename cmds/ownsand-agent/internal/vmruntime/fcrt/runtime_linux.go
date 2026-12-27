// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestsync"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/launcher"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netpolicy"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Timeouts of a VM start.
const (
	apiTimeout   = 10 * time.Second
	readyTimeout = 60 * time.Second
	// logDrainTimeout bounds how long the launch waits, after the child was
	// reaped, for its buffered output to reach the console log. A descendant
	// that keeps the output pipe open, or a stalled log write, ends the wait.
	logDrainTimeout = 2 * time.Second
	// logAbandonTimeout bounds the wait for the copy to return after the pipe
	// was closed. A copy that is still blocked in a log write after it is
	// abandoned.
	logAbandonTimeout = time.Second
	// exitTimeout bounds the wait for a killed firecracker process to end.
	exitTimeout = 10 * time.Second
	// versionProbeTimeout bounds the "firecracker --version" capability probe.
	versionProbeTimeout = 5 * time.Second
	// versionProbeWaitDelay bounds how long the probe waits for the output
	// pipe to close after the process exits or the probe context ends. Without
	// it a helper that keeps stdout open would stall Capabilities.
	versionProbeWaitDelay = time.Second
)

const (
	snapshotPauseRecoveryTimeout = 6 * time.Second
	stateRecoveryRequestTimeout  = 2 * time.Second
)

// Runtime runs Firecracker microVMs.
type Runtime struct {
	opts       Options
	jail       bool
	jailErr    error
	nextJailID int
	logger     *slog.Logger
	mu         sync.Mutex
	vms        map[string]*vm
	// closed is set by Close, after which no create is admitted. creates
	// holds the admitted creates that have not returned. Both are guarded by
	// mu.
	closed  bool
	creates map[*inflightCreate]struct{}
	// host reads the process table; signalGroup kills the process group of
	// a tracked child; stopTimeout bounds the wait for a killed process to
	// end. Tests replace them with fixtures.
	host        procHost
	signalGroup func(pid int) error
	stopTimeout time.Duration
	// launchProcess submits a child to the dedicated Linux launcher thread.
	launchProcess func(context.Context, *exec.Cmd) error
	// waitExit observes the exit of a tracked child without reaping it, and
	// observeRetry paces its retries after a failure (see launch).
	waitExit     func(pid int) error
	observeRetry time.Duration
	// logDrainTimeout bounds the wait for the output of an exited child to
	// reach the console log; logAbandonTimeout bounds the further wait for a
	// log write that is still blocked after the pipe was closed (see
	// logCopy).
	logDrainTimeout, logAbandonTimeout time.Duration
	// stopRefresh ends the network policy refresh loop; refreshDone
	// closes when it returned. Both are nil without a network manager.
	stopRefresh context.CancelFunc
	refreshDone chan struct{}
	// hostCleanup deletes the tap devices and the nftables table of the
	// network policy (see CleanupHost); tests pass a fake.
	hostCleanup func() error
	// hasNetAdmin and lookPath are seams so that tests can stub the host
	// capability and the executable lookup; New sets the real ones.
	hasNetAdmin func() bool
	lookPath    func(string) (string, error)
	// statArtifact reads the size of a snapshot artifact after the capture;
	// tests replace it to inject a read failure. Nil means os.Stat.
	statArtifact func(string) (os.FileInfo, error)
	// setClock sends the post-restore clock RPC to v; tests replace it to
	// end the firecracker process while the RPC runs.
	setClock func(ctx context.Context, v *vm, now time.Time) error
}

var _ vmruntime.Runtime = (*Runtime)(nil)

// errRuntimeClosed is returned by a create after Close.
var errRuntimeClosed = errors.New("fcrt: the runtime is closed")

// inflightCreate is an admitted create that has not returned.
type inflightCreate struct {
	sandboxID string
	cancel    context.CancelFunc
	// done is closed when Create returned, after its cleanup.
	done chan struct{}
}

// admitCreate registers a create of sandboxID. It returns errRuntimeClosed
// after Close started. The returned context ends when the create is canceled
// by Close or Delete, and release must run when the create returned.
//
// A create publishes its firecracker child only after the launcher returned,
// so until the create returned, a teardown that looks at the registered VMs
// can miss a child that is about to go live. Delete and Close therefore
// cancel and join the admitted creates before they stop and confirm anything.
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

// New returns the runtime. It removes the tap devices and the nftables
// table of an earlier agent process, whose VMs ended with it, and runs the
// network policy refresh loop until Close.
func New(opts Options) (*Runtime, error) {
	network := opts.Network
	instance, err := newRuntime(opts, func() error {
		// Without CAP_NET_ADMIN this process cannot change the host
		// network, so the clean-up is skipped.
		if network == nil || !hasNetAdmin() {
			return nil
		}
		return network.CleanupHost()
	})
	if err != nil {
		return nil, err
	}
	instance.jail, instance.jailErr = jailPolicy()
	return instance, nil
}

// newRuntime builds the runtime with an injectable host network clean-up.
// With a network manager it calls hostCleanup once, before the refresh loop
// starts, and again from CleanupHost; without a manager it calls neither.
// New passes the privileged host clean-up, so that tests can pass a fake and
// never reach the live host network, whatever the capabilities of the test
// process are.
func newRuntime(opts Options, hostCleanup func() error) (*Runtime, error) {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Binary == "" {
		opts.Binary = "firecracker"
	}
	if !filepath.IsAbs(opts.Binary) && strings.ContainsRune(opts.Binary, filepath.Separator) {
		cwd, err := os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("fcrt: resolve firecracker executable: %w", err)
		}
		// Keep the relative path segments intact so links are followed
		// before any ".." components, as they are in the original path.
		opts.Binary = strings.TrimSuffix(cwd, string(filepath.Separator)) + string(filepath.Separator) + opts.Binary
	} else if p, err := exec.LookPath(opts.Binary); err == nil {
		opts.Binary = p
	}
	if opts.Network != nil {
		// Best effort: the clean-up logs each failed resource, and the
		// agent start does not depend on the result.
		_ = hostCleanup()
		holdSavedLinks(opts.Network, opts.VMsDir, opts.Logger)
	}
	r := &Runtime{
		opts: opts, logger: opts.Logger, vms: map[string]*vm{},
		hostCleanup: hostCleanup,
		hasNetAdmin: hasNetAdmin, lookPath: exec.LookPath,
		setClock: func(ctx context.Context, v *vm, now time.Time) error {
			return guestclient.SetClockOnce(ctx, v.Dial, now)
		},
		host:          newLinuxProcs(),
		signalGroup:   func(pid int) error { return syscall.Kill(-pid, syscall.SIGKILL) },
		stopTimeout:   exitTimeout,
		launchProcess: launcher.StartContext,
		waitExit:      waitExitNoReap, observeRetry: observeRetryDelay,
		logDrainTimeout: logDrainTimeout, logAbandonTimeout: logAbandonTimeout,
	}
	if opts.Network != nil {
		ctx, cancel := context.WithCancel(context.Background())
		r.stopRefresh, r.refreshDone = cancel, make(chan struct{})
		go func() {
			defer close(r.refreshDone)
			opts.Network.Run(ctx)
		}()
	}
	return r, nil
}

var _ vmruntime.HostCleaner = (*Runtime)(nil)

// CleanupHost deletes the sandbox tap devices and the nftables table of the
// network policy. The device removal calls it after it deleted every
// sandbox: a removed agent exits for good, so the clean-up of the next agent
// start never runs. Without a network manager it does nothing. It returns
// the failures of the resources that it could not delete.
func (r *Runtime) CleanupHost() error {
	if r.opts.Network == nil || r.hostCleanup == nil {
		return nil
	}
	return r.hostCleanup()
}

// Kind returns RuntimeKindFirecracker.
func (r *Runtime) Kind() config.RuntimeKind { return config.RuntimeKindFirecracker }

// outboundProblem returns why OUTBOUND sandboxes cannot run, or "" when the
// network manager, CAP_NET_ADMIN and the ip and nft executables that the
// network policy runs (found through PATH, like the policy does) are present.
func (r *Runtime) outboundProblem() string {
	if r.opts.Network == nil {
		return "no network manager"
	}
	if !r.hasNetAdmin() {
		return "CAP_NET_ADMIN is missing"
	}
	var missing []string
	for _, tool := range []string{"ip", "nft"} {
		if _, err := r.lookPath(tool); err != nil {
			missing = append(missing, tool)
		}
	}
	if len(missing) > 0 {
		return "missing executables: " + strings.Join(missing, ", ")
	}
	return ""
}

// hasNetAdmin reports whether the process has CAP_NET_ADMIN.
func hasNetAdmin() bool {
	f, err := os.Open("/proc/self/status")
	if err != nil {
		return false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if rest, ok := strings.CutPrefix(sc.Text(), "CapEff:"); ok {
			var caps uint64
			fmt.Sscanf(strings.TrimSpace(rest), "%x", &caps)
			return caps&(1<<unix.CAP_NET_ADMIN) != 0
		}
	}
	return false
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

// isPinnedVersionBanner reports whether the first line of `firecracker
// --version` names exactly the pinned release: the line must read
// "Firecracker <PinnedVersion>" with no other token, so that "v1.17.0-rc.1",
// "v1.17.01", a build suffix ("v1.17.0 custom-build") and text that merely
// quotes the pinned version ("unknown (expected v1.17.0)") do not count as a
// match.
func isPinnedVersionBanner(line string) bool {
	return line == "Firecracker "+PinnedVersion
}

// Capabilities runs the hypervisor checks.
func (r *Runtime) Capabilities(ctx context.Context) vmruntime.Capabilities {
	var caps vmruntime.Capabilities
	check := func(id string, passed bool, detail string) {
		caps.Checks = append(caps.Checks, &ownsandv1.HypervisorCheck{CheckId: id, Passed: passed, Detail: detail})
	}
	kvm := false
	if f, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0); err == nil {
		f.Close()
		kvm = true
		check("kvm-access", true, "/dev/kvm is readable and writable")
	} else {
		check("kvm-access", false, "/dev/kvm is not accessible")
	}
	fc := false
	vctx, cancel := context.WithTimeout(ctx, versionProbeTimeout)
	versionCmd := exec.CommandContext(vctx, r.opts.Binary, "--version")
	versionCmd.WaitDelay = versionProbeWaitDelay
	out, err := versionCmd.Output()
	cancel()
	if err == nil {
		v := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
		fc = true
		detail := v
		if !isPinnedVersionBanner(v) {
			detail += "; this agent is tested with Firecracker " + PinnedVersion
		}
		check("firecracker-binary", true, detail)
	} else {
		check("firecracker-binary", false, "firecracker is not installed or does not run")
	}
	if r.jailErr != nil {
		check("firecracker-jail", false, r.jailErr.Error())
		fc = false
	} else if r.jail {
		check("firecracker-jail", true, "Linux capabilities for per-VM chroot, namespaces and identity are present")
	} else {
		check("firecracker-jail", false, "unprivileged agent: Firecracker runs as the agent user without a jail")
	}
	image := fileExists(r.opts.Kernel) && fileExists(r.opts.Rootfs)
	if image {
		check("linux-base-image", true, "kernel and root file system are present")
	} else {
		check("linux-base-image", false, "kernel or root file system is missing")
	}
	if problem := r.outboundProblem(); problem == "" {
		check("outbound-network", true, "CAP_NET_ADMIN, ip and nft for tap devices and nftables")
	} else {
		check("outbound-network", false, "OUTBOUND sandboxes need CAP_NET_ADMIN, ip and nft: "+problem)
	}
	if r.opts.MemoryStatePause {
		if kvm && fc {
			check(vmruntime.CheckMemoryStatePause, true, "a pause saves the VM memory to disk and stops the VM")
		} else {
			check(vmruntime.CheckMemoryStatePause, false, "a memory-state pause needs KVM and Firecracker")
		}
	}
	if kvm && fc {
		caps.GuestOSes = []ownsandv1.GuestOs{ownsandv1.GuestOs_GUEST_OS_LINUX}
		if image {
			caps.BaseImages = []ownsandv1.BaseImage{ownsandv1.BaseImage_BASE_IMAGE_LINUX}
		}
	}
	return caps
}

type vm struct {
	id       string
	uid      int
	dir      string
	dirFile  *os.File
	cmd      *exec.Cmd
	launch   *launch
	exited   chan struct{}
	api      *apiClient
	restore  ownsandv1.SandboxRestorePath
	network  ownsandv1.NetworkMode
	vcpu     int32
	memMiB   int64
	mu       sync.Mutex
	paused   bool
	attached bool
	// link is the network link of an OUTBOUND sandbox.
	link netpolicy.Link
	// savedDir is the directory of a memory state that is staged for a VM whose
	// exit is not confirmed. It is guarded by mu.
	savedDir string
}

func (v *vm) SandboxID() string                         { return v.id }
func (v *vm) RestorePath() ownsandv1.SandboxRestorePath { return v.restore }

// Exited returns the channel that closes when the firecracker process has
// exited. It is nil until startProcess publishes the launch, so a reader
// that overlaps the launch sees a nil channel (which never fires) and not a
// torn write. Read the field only through this accessor.
func (v *vm) Exited() <-chan struct{} {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.exited
}

// live reports whether the VM has a launched process that has not exited.
// A VM that is registered but whose launch is not yet published has no
// confirmed process and is not live.
func (v *vm) live() bool {
	exited := v.Exited()
	if exited == nil {
		return false
	}
	select {
	case <-exited:
		return false
	default:
		return true
	}
}

func (v *vm) hasExited() bool {
	select {
	case <-v.Exited():
		return true
	default:
		return false
	}
}

// path returns a socket path inside the VM directory that fits the unix
// socket path limit: /proc/self/fd/<dir fd>/<name> when the full path is
// too long.
func (v *vm) path(name string) string {
	if v.uid != 0 {
		name = filepath.Join(jailDir, v.socketName(name))
	}
	full := filepath.Join(v.dir, name)
	if len(full) <= maxSocketPath {
		return full
	}
	return fmt.Sprintf("/proc/self/fd/%d/%s", v.dirFile.Fd(), name)
}

// vsockHandshakeTimeout bounds the vsock handshake of a Dial whose ctx has no
// deadline. It is a variable only so that a test can shorten it; production
// code never assigns it.
var vsockHandshakeTimeout = 10 * time.Second

// Dial connects to the guest helper through the Firecracker vsock device:
// it connects to the device's unix socket and asks for the guest port. A
// canceled ctx aborts the handshake promptly and closes the connection, and a
// ctx that is done never yields a connection.
func (v *vm) Dial(ctx context.Context) (net.Conn, error) {
	c, err := dialSocket(ctx, v.path(vsockSocket))
	if err != nil {
		return nil, err
	}
	// A ctx with a deadline bounds the handshake through the callback below
	// and not through a socket deadline of its own: a socket deadline at the
	// same instant could fire before ctx reports its error, and the handshake
	// would then fail with a socket timeout in place of the context error.
	if _, ok := ctx.Deadline(); !ok {
		c.SetDeadline(time.Now().Add(vsockHandshakeTimeout))
	}
	// DialContext watches ctx only while connecting. Expire the deadline when
	// ctx is done, so a blocked handshake read or write returns at once.
	stop := context.AfterFunc(ctx, func() { c.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	// fail closes the connection and reports the caller's cancellation in
	// place of the deadline error that the cancellation caused.
	fail := func(err error) (net.Conn, error) {
		c.Close()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, err
	}
	if _, err := fmt.Fprintf(c, "CONNECT %d\n", GuestPort); err != nil {
		return fail(err)
	}
	// Read the acknowledgement byte by byte, so no byte of the stream is
	// consumed.
	const maxAckLineBytes = 64
	var line []byte
	b := make([]byte, 1)
	for len(line) < maxAckLineBytes {
		if _, err := c.Read(b); err != nil {
			return fail(fmt.Errorf("fcrt: vsock handshake: %w", err))
		}
		if b[0] == '\n' {
			break
		}
		line = append(line, b[0])
	}
	if len(line) == maxAckLineBytes {
		return fail(fmt.Errorf("fcrt: vsock handshake: acknowledgement missing newline within %d bytes", maxAckLineBytes))
	}
	if !bytes.HasPrefix(line, []byte("OK ")) {
		return fail(errors.New("fcrt: vsock handshake refused"))
	}
	// A late acknowledgement must not turn a canceled dial into a success.
	// stop reports false when the cancellation callback already started, and
	// it may still be running, so it must not touch the returned connection.
	if !stop() || ctx.Err() != nil {
		return fail(ctx.Err())
	}
	c.SetDeadline(time.Time{})
	return c, nil
}

// checkSnapshotDisk rejects a request below the logical size of the snapshot
// disk at path and logs the required and requested capacities.
func (r *Runtime) checkSnapshotDisk(path string, spec vmruntime.Spec) error {
	err := vmruntime.CheckSnapshotRawDiskSize(path, spec.Resources.GetDiskGib())
	if sizeErr, ok := errors.AsType[*vmruntime.DiskSizeError](err); ok {
		r.logger.Warn("restore rejected: the requested disk is below the snapshot disk capacity",
			"sandbox_id", spec.SandboxID, "snapshot_id", spec.Snapshot.SnapshotID,
			"required_disk_gib", sizeErr.RequiredGiB, "requested_disk_gib", sizeErr.RequestedGiB)
	}
	return err
}

func (r *Runtime) vmDir(id string) string { return filepath.Join(r.opts.VMsDir, id) }

// Create boots a microVM for the sandbox. Close and Delete cancel ctx and
// wait for the create to return, so the child of an admitted create never
// outlives the teardown that removes the VM directory.
func (r *Runtime) Create(ctx context.Context, spec vmruntime.Spec) (vmruntime.VM, error) {
	ctx, release, err := r.admitCreate(ctx, spec.SandboxID)
	if err != nil {
		return nil, err
	}
	defer release()
	if spec.GuestOS != ownsandv1.GuestOs_GUEST_OS_LINUX {
		return nil, fmt.Errorf("%w: Firecracker runs only Linux guests", vmruntime.ErrUnsupported)
	}
	if spec.NetworkMode == ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND {
		if problem := r.outboundProblem(); problem != "" {
			return nil, fmt.Errorf("%w: OUTBOUND sandboxes need CAP_NET_ADMIN, ip and nft: %s", vmruntime.ErrUnsupported, problem)
		}
	}
	diskGiB := spec.Resources.GetDiskGib()
	if spec.Snapshot == nil {
		if !fileExists(r.opts.Kernel) {
			return nil, fmt.Errorf("%w: the Linux base image is missing", vmruntime.ErrUnsupported)
		}
		if err := vmruntime.CheckLinuxBaseDiskSize(r.opts.Rootfs, diskGiB); err != nil {
			return nil, err
		}
	} else if err := r.checkSnapshotDisk(filepath.Join(spec.Snapshot.Dir, snapDisk), spec); err != nil {
		// A legacy snapshot can hold a disk that is larger than its recorded
		// size. Reject a smaller request before any VM, disk copy or memory
		// restore exists.
		return nil, err
	}
	if err := os.RemoveAll(spec.Dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(spec.Dir, 0o700); err != nil {
		return nil, err
	}
	dirFile, err := os.Open(spec.Dir)
	if err != nil {
		return nil, err
	}
	v := &vm{id: spec.SandboxID, dir: spec.Dir, dirFile: dirFile, network: spec.NetworkMode,
		vcpu: spec.Resources.GetVcpuCount(), memMiB: spec.Resources.GetMemoryMib()}
	// cleanup releases everything of a failed create: the sandbox manager
	// records the sandbox as FAILED and calls Delete again from its tick only
	// while a failed-create cleanup marker is pending, so the registration and
	// the directory handle must not outlive this call unless the stop failed.
	// A firecracker process that survives the kill keeps its registration and
	// directory (with the launch record), so that Close and the next agent
	// start can still find and stop it.
	cleanup := func() {
		if err := r.stop(v); err != nil {
			r.logger.Error("failed create left a firecracker process running; keeping its directory", "sandbox_id", v.id, "error", err)
			return
		}
		r.mu.Lock()
		if r.vms[spec.SandboxID] == v {
			delete(r.vms, spec.SandboxID)
		}
		r.mu.Unlock()
		v.dirFile.Close()
		if err := r.removeVMDirectory(spec.Dir); err != nil {
			r.logger.Warn("remove VM directory of a failed create failed", "sandbox_id", v.id, "error", err)
		}
	}

	memoryRestore := vmruntime.MemoryRestoreEligible(spec, true)
	src := r.opts.Rootfs
	if spec.Snapshot != nil {
		src = filepath.Join(spec.Snapshot.Dir, snapDisk)
	}
	disk := filepath.Join(spec.Dir, diskFile)
	if err := copyDisk(ctx, src, disk); err != nil {
		cleanup()
		return nil, fmt.Errorf("fcrt: prepare disk: %w", err)
	}
	// The local image builder can replace the source between the check and the copy.
	if spec.Snapshot == nil {
		if err := vmruntime.CheckLinuxBaseDiskSize(disk, diskGiB); err != nil {
			cleanup()
			return nil, fmt.Errorf("fcrt: check copied disk: %w", err)
		}
	} else if err := r.checkSnapshotDisk(disk, spec); err != nil {
		cleanup()
		return nil, fmt.Errorf("fcrt: check copied disk: %w", err)
	}
	if !memoryRestore {
		if err := growDisk(ctx, disk, diskGiB<<30); err != nil {
			cleanup()
			return nil, fmt.Errorf("fcrt: resize disk: %w", err)
		}
	}
	if err := r.register(v); err != nil {
		cleanup()
		return nil, err
	}

	if memoryRestore {
		err := r.restoreMemory(ctx, v, spec.Snapshot)
		if err == nil {
			v.restore = ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE
			if err := r.waitGuest(ctx, v); err != nil {
				cleanup()
				return nil, err
			}
			clockCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			clockErr := r.setClock(clockCtx, v, time.Now())
			cancel()
			if err := ctx.Err(); err != nil {
				cleanup()
				return nil, fmt.Errorf("fcrt: restore memory state: %w", err)
			}
			// A process that exited during the clock RPC left no VM to
			// return, whatever the RPC reported; the restore itself
			// succeeded, so the cold boot below must not run.
			if err := checkGuestExit(v.Exited()); err != nil {
				cleanup()
				return nil, err
			}
			if clockErr != nil {
				r.logger.Warn("set guest clock after memory restore failed", "sandbox_id", v.id, "error", clockErr)
			}
			r.logger.Info("microVM restored from memory state", "sandbox_id", v.id)
			return v, nil
		}
		// A canceled or expired caller context shows up as an ordinary
		// restore error (the process start and the snapshot load both use
		// ctx). The caller no longer wants the sandbox, so the cold boot
		// below must not start a replacement process: fail the create with
		// the context error and let cleanup stop the first process.
		if cerr := ctx.Err(); cerr != nil {
			r.logger.Warn("memory-state restore ended with the create context; not booting cold", "sandbox_id", v.id, "error", cerr)
			cleanup()
			return nil, fmt.Errorf("fcrt: restore memory state: %w", cerr)
		}
		r.logger.Warn("memory-state restore failed; booting the snapshot disk cold", "sandbox_id", v.id, "error", err)
		if err := r.stop(v); err != nil {
			cleanup()
			return nil, fmt.Errorf("fcrt: stop the failed restore process: %w", err)
		}
		// The guest may have written to the working disk before the load
		// response failed. Restore the captured bytes after the process exits.
		if err := copyDisk(ctx, src, disk); err != nil {
			cleanup()
			return nil, fmt.Errorf("fcrt: prepare fallback disk: %w", err)
		}
		if err := growDisk(ctx, disk, diskGiB<<30); err != nil {
			cleanup()
			return nil, err
		}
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
	if err := r.waitGuest(ctx, v); err != nil {
		cleanup()
		return nil, err
	}
	r.logger.Info("microVM started", "sandbox_id", v.id, "restore_path", v.restore.String())
	return v, nil
}

// startProcess starts firecracker for v, bound to the agent process.
func (r *Runtime) startProcess(ctx context.Context, v *vm) error {
	var cmd *exec.Cmd
	if r.jail {
		if v.uid == 0 {
			return errors.New("fcrt: missing Firecracker jail identity")
		}
		if err := v.prepareJail(ctx, r.opts.Binary); err != nil {
			return fmt.Errorf("fcrt: prepare Firecracker jail: %w", err)
		}
		cmd = v.jailCommand()
		r.logger.Info("launching jailed Firecracker", "sandbox_id", v.id, "uid", v.uid)
	} else {
		os.Remove(filepath.Join(v.dir, apiSocket))
		os.Remove(filepath.Join(v.dir, vsockSocket))
		cmd = exec.Command(r.opts.Binary, "--api-sock", apiSocket, "--id", idPrefix+v.id)
		cmd.Dir = v.dir
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	logf, err := vmruntime.OpenCappedLog(filepath.Join(v.dir, logFile), vmruntime.ConsoleLogLimit, r.logger, v.id, vmruntime.ConsoleLogKindFirecracker)
	if err != nil {
		return err
	}
	// The child writes into a pipe whose read end the agent copies into the
	// log itself (see logCopy), one *os.File for both streams. exec then
	// starts no copying goroutine, so Wait returns once the child is reaped
	// and a stalled log write cannot keep v.exited open.
	lc, err := newLogCopy(logf)
	if err != nil {
		logf.Close()
		return fmt.Errorf("fcrt: create the firecracker output pipe: %w", err)
	}
	cmd.Stdout, cmd.Stderr = lc.w, lc.w
	if err := r.launchProcess(ctx, cmd); err != nil {
		lc.abort()
		return fmt.Errorf("fcrt: start firecracker: %w", err)
	}
	lc.started()
	exited := make(chan struct{})
	l := &launch{
		pid: cmd.Process.Pid, exited: exited, observe: r.waitExit,
		wait:   func() { cmd.Wait() },
		finish: func() { lc.finish(r.logger, v.id, r.logDrainTimeout, r.logAbandonTimeout) },
	}
	v.mu.Lock()
	v.cmd, v.launch, v.exited = cmd, l, exited
	v.mu.Unlock()
	go l.supervise(r.logger, v.id, r.observeRetry)
	// Without the record a later agent process cannot prove that it owns the
	// process, so a failed write fails the start; the caller stops the
	// process.
	if err := writeLaunchRecord(r.host, v.dir, v.id, cmd.Process.Pid); err != nil {
		return fmt.Errorf("fcrt: write launch record: %w", err)
	}
	v.api = newAPIClient(v.path(apiSocket))
	actx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	return v.api.waitReady(actx, exited)
}

// resolveKernelPath returns the absolute, symlink-free path of the configured
// kernel. filepath.Abs would clean the path lexically and collapse
// "link/../x" into "x", which can name a different file than os.Stat (used by
// fileExists) selects, because the kernel resolves ".." after following the
// symlink. The path is therefore made absolute without cleaning and then
// resolved physically, so validation and cold boot select the same file.
func resolveKernelPath(kernel string) (string, error) {
	abs := kernel
	if !filepath.IsAbs(kernel) {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		abs = wd + string(filepath.Separator) + kernel
	}
	return filepath.EvalSymlinks(abs)
}

func (r *Runtime) coldBoot(ctx context.Context, v *vm, spec vmruntime.Spec) error {
	if err := r.startProcess(ctx, v); err != nil {
		return err
	}
	kernel, err := resolveKernelPath(r.opts.Kernel)
	if err != nil {
		return err
	}
	if v.uid != 0 {
		if err := v.stageReadOnly(ctx, kernel, "vmlinux", 0o444); err != nil {
			return fmt.Errorf("fcrt: stage jail kernel: %w", err)
		}
		kernel = "vmlinux"
	}
	args := "console=ttyS0 reboot=k panic=1 pci=off random.trust_cpu=on init=/sbin/init"
	var tap string
	if spec.NetworkMode == ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND {
		link, t, err := r.opts.Network.AttachForUser(ctx, v.id, v.uid)
		if err != nil {
			return err
		}
		v.attached, v.link = true, link
		tap = t
		args += " " + link.KernelIPArg()
	}
	steps := []struct {
		method, path string
		body         any
	}{
		{http.MethodPut, "/machine-config", machineConfig{VCPUCount: spec.Resources.GetVcpuCount(), MemSizeMiB: spec.Resources.GetMemoryMib()}},
		{http.MethodPut, "/boot-source", bootSource{KernelImagePath: kernel, BootArgs: args}},
		{http.MethodPut, "/drives/rootfs", drive{DriveID: "rootfs", PathOnHost: diskFile, IsRootDevice: true}},
		{http.MethodPut, "/vsock", vsock{GuestCID: guestCID, UDSPath: v.socketName(vsockSocket)}},
		{http.MethodPut, "/entropy", struct{}{}},
	}
	if tap != "" {
		steps = append(steps, struct {
			method, path string
			body         any
		}{http.MethodPut, "/network-interfaces/eth0", networkInterface{IfaceID: "eth0", HostDevName: tap}})
	}
	steps = append(steps, struct {
		method, path string
		body         any
	}{http.MethodPut, "/actions", action{ActionType: "InstanceStart"}})
	for _, s := range steps {
		if err := v.api.call(ctx, s.method, s.path, s.body); err != nil {
			return err
		}
	}
	return nil
}

func (r *Runtime) restoreMemory(ctx context.Context, v *vm, snap *vmruntime.SnapshotSource) error {
	if err := r.startProcess(ctx, v); err != nil {
		return err
	}
	return v.loadSnapshot(ctx, v.api, snap.Dir, false)
}

// waitGuest waits until the guest helper answers CheckReady.
func (r *Runtime) waitGuest(ctx context.Context, v *vm) error {
	rctx, cancel := context.WithTimeout(ctx, readyTimeout)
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

var errFirecrackerExitedDuringBoot = errors.New("fcrt: firecracker exited during boot")

func waitGuestResult(ready <-chan error, exited <-chan struct{}) error {
	return waitGuestResultWith(ready, exited, nil)
}

// waitGuestResultWith is waitGuestResult with a test seam. afterReady, when
// non-nil, runs after a successful readiness result and before the exit
// recheck, so a test can close exited at exactly that point and make the
// recheck the only way to observe the exit. Production passes nil.
func waitGuestResultWith(ready <-chan error, exited <-chan struct{}, afterReady func()) error {
	select {
	case err := <-ready:
		if err != nil {
			return fmt.Errorf("fcrt: guest helper not ready: %w", err)
		}
		if afterReady != nil {
			afterReady()
		}
		return checkGuestExit(exited)
	case <-exited:
		return errFirecrackerExitedDuringBoot
	}
}

func checkGuestExit(exited <-chan struct{}) error {
	select {
	case <-exited:
		return errFirecrackerExitedDuringBoot
	default:
		return nil
	}
}

func (r *Runtime) lookup(id string) (*vm, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.vms[id]
	if !ok {
		return nil, fmt.Errorf("fcrt: sandbox %s has no microVM", id)
	}
	return v, nil
}

func (v *vm) setState(ctx context.Context, state vmAPIState) error {
	if err := v.api.call(ctx, http.MethodPatch, "/vm", vmState{State: state}); err != nil {
		return err
	}
	v.setPaused(state == vmStatePaused)
	return nil
}

func (v *vm) setPaused(paused bool) {
	v.mu.Lock()
	v.paused = paused
	v.mu.Unlock()
}

// transitionState confirms the live state when a PATCH may have applied
// before the HTTP connection failed. A canceled caller can still leave
// a changed VM, so the readback has a separate deadline.
func (v *vm) transitionState(ctx context.Context, requested, target vmAPIState) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := v.setState(ctx, requested)
	if _, ambiguous := errors.AsType[*url.Error](err); !ambiguous || v.hasExited() {
		return err
	}
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stateRecoveryRequestTimeout)
	defer cancel()
	actual, readErr := v.api.state(readCtx)
	if v.hasExited() {
		return err
	}
	if readErr != nil {
		return fmt.Errorf("%w after %w (readback: %w)", vmruntime.ErrStateUncertain, err, readErr)
	}
	v.setPaused(actual == vmStatePaused)
	if actual == target {
		return nil
	}
	return err
}

// Pause flushes the guest page cache and then stops the vCPUs and keeps the
// memory. The flush makes a later disk copy of the paused VM (Snapshot of
// an already paused sandbox) hold every write completed before the pause.
func (r *Runtime) Pause(ctx context.Context, m vmruntime.VM) error {
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return err
	}
	r.syncBeforePause(ctx, v)
	return v.transitionState(ctx, vmStatePaused, vmStatePaused)
}

func (r *Runtime) syncBeforePause(ctx context.Context, v *vm) {
	if err := guestsync.Sync(ctx, v.id, v.Dial); err != nil {
		r.logger.Warn("guest sync before pause failed", "sandbox_id", v.id, "error", err)
	}
}

// Resume continues the vCPUs.
func (r *Runtime) Resume(ctx context.Context, m vmruntime.VM) error {
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return err
	}
	return v.transitionState(ctx, vmStateResumed, vmStateRunning)
}

// recoverSnapshotPause reconciles a pause for which Firecracker did not
// return an acknowledgement. Each request gets only part of the recovery
// budget so a stalled read leaves time to resume and verify the result.
func (r *Runtime) recoverSnapshotPause(ctx context.Context, v *vm) vmruntime.SnapshotInfo {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), snapshotPauseRecoveryTimeout)
	defer cancel()
	readState := func() (vmAPIState, error) {
		reqCtx, cancel := context.WithTimeout(ctx, stateRecoveryRequestTimeout)
		defer cancel()
		return v.api.state(reqCtx)
	}

	if v.hasExited() {
		return vmruntime.SnapshotInfo{}
	}
	state, initialErr := readState()
	if state == vmStateRunning || v.hasExited() {
		return vmruntime.SnapshotInfo{}
	}

	reqCtx, cancelResume := context.WithTimeout(ctx, stateRecoveryRequestTimeout)
	resumeErr := v.setState(reqCtx, vmStateResumed)
	cancelResume()
	if resumeErr == nil || v.hasExited() {
		return vmruntime.SnapshotInfo{}
	}
	state, stateErr := readState()
	if state == vmStateRunning || v.hasExited() {
		return vmruntime.SnapshotInfo{}
	}
	r.logger.Error("recovery after lost snapshot pause reply failed", "sandbox_id", v.id,
		"initial_state_error", initialErr, "resume_error", resumeErr, "state", state, "state_error", stateErr)
	if state == vmStatePaused {
		v.setPaused(true)
		return vmruntime.SnapshotInfo{SourceState: ownsandv1.SandboxState_SANDBOX_STATE_PAUSED}
	}
	return vmruntime.SnapshotInfo{SourceStateUncertain: true}
}

// Snapshot writes the disk and, for NONE sandboxes, the memory state.
// OUTBOUND sandboxes get disk-only snapshots: their guest network
// configuration is in memory and would not match the link of a restored
// sandbox.
func (r *Runtime) Snapshot(ctx context.Context, m vmruntime.VM, dir string) (info vmruntime.SnapshotInfo, err error) {
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	v.mu.Lock()
	wasPaused := v.paused
	v.mu.Unlock()
	// An already paused VM was flushed before it paused.
	if !wasPaused {
		r.syncBeforePause(ctx, v)
		if err := ctx.Err(); err != nil {
			return vmruntime.SnapshotInfo{}, err
		}
		// Firecracker can pause the VM before it replies. Let the request
		// finish within the API client timeout so cancellation cannot hide
		// a successful pause that we need to undo.
		if err := v.setState(context.WithoutCancel(ctx), vmStatePaused); err != nil {
			// Client.Do returns a URL error when the request fails to get
			// an HTTP response. Firecracker may already have paused the VM.
			if _, uncertain := errors.AsType[*url.Error](err); uncertain {
				return r.recoverSnapshotPause(ctx, v), err
			}
			return vmruntime.SnapshotInfo{}, err
		}
		defer func() {
			rerr := v.transitionState(context.WithoutCancel(ctx), vmStateResumed, vmStateRunning)
			if rerr == nil {
				return
			}
			r.logger.Error("resume after snapshot failed", "sandbox_id", v.id, "error", rerr)
			// A VM left paused while the manager reports it running must not
			// yield a READY snapshot; an earlier capture error takes priority.
			// The exit watcher records terminal state for an exited source.
			info = vmruntime.SnapshotInfo{}
			if !v.hasExited() {
				info.SourceState = ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
				info.SourceStateUncertain = errors.Is(rerr, vmruntime.ErrStateUncertain)
			}
			if err == nil {
				err = fmt.Errorf("fcrt: resume after snapshot: %w", rerr)
			}
		}()
	}
	if err := ctx.Err(); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	if v.network == ownsandv1.NetworkMode_NETWORK_MODE_NONE {
		if err := v.captureSnapshot(ctx, v.api, dir); err != nil {
			return vmruntime.SnapshotInfo{}, err
		}
		info.HasMemoryState = true
	}
	if err := copyDisk(ctx, filepath.Join(v.dir, diskFile), filepath.Join(dir, snapDisk)); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	size, err := r.snapshotArtifactSize(dir, info.HasMemoryState)
	if err != nil {
		// No READY record may describe an incomplete artifact set.
		return vmruntime.SnapshotInfo{}, err
	}
	info.SizeBytes = size
	return info, nil
}

// snapshotArtifactSize verifies the artifact set that the capture mode
// requires (the disk image, plus the VM state and the memory file for a memory
// capture) and returns the sum of their sizes. A missing file, a file that is
// not a regular file or a size read failure is an error, so that a snapshot
// is never recorded with a missing artifact or an understated size.
func (r *Runtime) snapshotArtifactSize(dir string, memory bool) (int64, error) {
	names := []string{snapDisk}
	if memory {
		names = []string{snapState, snapMemory, snapDisk}
	}
	stat := r.statArtifact
	if stat == nil {
		stat = os.Stat
	}
	var total int64
	for _, name := range names {
		st, err := stat(filepath.Join(dir, name))
		if err != nil {
			return 0, fmt.Errorf("fcrt: verify snapshot artifact %s: %w", name, err)
		}
		if !st.Mode().IsRegular() {
			return 0, fmt.Errorf("fcrt: snapshot artifact %s is not a regular file", name)
		}
		total += st.Size()
	}
	return total, nil
}

// stop kills the firecracker process of v and releases its network. It
// returns an error when the process is still alive after the bounded wait;
// v then keeps its process reference, so that a later stop tries again.
func (r *Runtime) stop(v *vm) error {
	v.mu.Lock()
	cmd, l := v.cmd, v.launch
	v.mu.Unlock()
	var err error
	if cmd != nil && cmd.Process != nil {
		exited := l.exited
		select {
		case <-exited:
		default:
			// Signal only while this launch still owns the PID: the launch
			// gate refuses the signal once its reaper committed to reap the
			// child (the exited channel stays open until the output drained
			// and the log closed), and the reaper waits for a signal in
			// flight before it reaps. The signal is the group signal, so
			// same-group descendants end with the leader.
			state, kerr := l.signal(r.signalGroup)
			if state != signalAllowed {
				r.logger.Warn("firecracker group signal skipped", "sandbox_id", v.id, "pid", cmd.Process.Pid, "reason", string(state))
			} else if kerr != nil && !errors.Is(kerr, syscall.ESRCH) {
				r.logger.Error("signal firecracker failed", "sandbox_id", v.id, "pid", cmd.Process.Pid, "error", kerr)
			}
			timer := time.NewTimer(r.stopTimeout)
			select {
			case <-exited:
			case <-timer.C:
				err = fmt.Errorf("fcrt: firecracker process %d of sandbox %s did not stop within %s", cmd.Process.Pid, v.id, r.stopTimeout)
				r.logger.Error("firecracker did not stop", "sandbox_id", v.id, "pid", cmd.Process.Pid)
			}
			timer.Stop()
		}
		if err == nil {
			v.mu.Lock()
			if v.cmd == cmd {
				v.cmd = nil
			}
			v.mu.Unlock()
		}
	}
	// Detach is idempotent. A guest that survives a failed stop loses its
	// network anyway.
	if v.attached {
		r.opts.Network.Detach(v.id)
		v.attached = false
	}
	return err
}

// Delete stops the microVM of the sandbox, also one that outlived an
// earlier agent process, and removes its files. It succeeds only after the
// firecracker process ended: while a process survives the bounded wait,
// Delete returns an error and keeps the registration and the VM directory,
// and a repeated Delete tries again. Deleting an absent VM succeeds.
func (r *Runtime) Delete(_ context.Context, sandboxID string) error {
	// An admitted create of the sandbox may still publish a live child. Cancel
	// it and wait for its cleanup first, so that this delete stops and
	// confirms what the create started instead of racing it.
	r.joinCreates(sandboxID, false)
	r.mu.Lock()
	v, tracked := r.vms[sandboxID]
	r.mu.Unlock()
	if tracked {
		if err := r.stop(v); err != nil {
			return err
		}
	}
	procs, verr := r.ownedProcesses(sandboxID, true)
	if verr != nil {
		// A process that could not be inspected, or whose launch record
		// cannot be interpreted, may still run: keep the
		// registration, the directory and the launch record, which is the
		// proof a retry needs.
		for _, p := range procs {
			p.handle.close()
		}
		return verr
	}
	if err := r.killOwned(procs); err != nil {
		return err
	}
	if tracked {
		r.mu.Lock()
		if r.vms[sandboxID] == v {
			delete(r.vms, sandboxID)
		}
		r.mu.Unlock()
		v.dirFile.Close()
	}
	if r.opts.VMsDir != "" {
		if err := r.removeVMDirectory(r.vmDir(sandboxID)); err != nil {
			return err
		}
	}
	if r.opts.Network != nil {
		// A paused sandbox held its link for a restore.
		r.opts.Network.ReleaseLink(sandboxID)
	}
	return nil
}

// removeVMDirectory removes the directory of a VM whose firecracker process
// ended, and so whose log writer closed. Only after the removal succeeded does
// it release the cap-event entry of firecracker.log: a directory that stays
// keeps its log and its entry.
func (r *Runtime) removeVMDirectory(dir string) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	vmruntime.ForgetCappedLog(filepath.Join(dir, logFile))
	return nil
}

// killOwned kills verified processes and waits for each to end. It closes
// the handles and returns an error naming the processes that survived.
func (r *Runtime) killOwned(procs []*ownedProcess) error {
	var errs []error
	for _, p := range procs {
		if err := stopOwnedProcess(p, r.stopTimeout, r.logger); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func stopOwnedProcess(p *ownedProcess, timeout time.Duration, logger *slog.Logger) error {
	defer p.handle.close()
	signalErr := p.handle.kill()
	if signalErr != nil && !errors.Is(signalErr, errProcessGone) {
		logger.Error("signal firecracker of an earlier agent process failed", "sandbox_id", p.sandboxID, "pid", p.pid, "error", signalErr)
	}
	if p.handle.waitExit(timeout) {
		return nil
	}
	logger.Error("firecracker of an earlier agent process did not stop", "sandbox_id", p.sandboxID, "pid", p.pid)
	err := fmt.Errorf("fcrt: firecracker process %d of sandbox %s did not stop within %s", p.pid, p.sandboxID, timeout)
	if errors.Is(signalErr, errProcessGone) {
		return err
	}
	return errors.Join(err, signalErr)
}

// ownedProcesses returns the live firecracker processes that this agent
// started and that its VM directories prove, for the sandbox or, with an
// empty ID, for every VM directory. The launch record is the only proof of
// ownership: a command line is never enough. A process that carries the
// --id argument of a sandbox but fails the proof is not returned and is
// logged with the reason. A failure to inspect a process or its record is
// not such a reason: it is returned as an error, together with the processes
// that were verified, because the VM may still run. With strict set, an
// existing launch record that cannot be decoded or has an unsupported shape
// is such a failure too: it proves neither ownership nor that the process
// ended. The inventory (Running) is not strict, so that one damaged record
// does not stop the restart reconciliation of the other sandboxes; the Delete
// that reconciliation runs for each saved sandbox is strict. The caller
// closes the handles.
func (r *Runtime) ownedProcesses(sandboxID string, strict bool) ([]*ownedProcess, error) {
	ids := []string{sandboxID}
	var listErr error
	if sandboxID == "" {
		ids = nil
		if r.opts.VMsDir != "" {
			if entries, err := os.ReadDir(r.opts.VMsDir); err == nil {
				for _, e := range entries {
					ids = append(ids, e.Name())
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				r.logger.Error("list VM directories failed", "error", err)
				listErr = err
			}
		}
	} else if r.opts.VMsDir == "" {
		ids = nil
	}
	var owned []*ownedProcess
	reasons := map[string]launchSkipReason{}
	verified := map[int]bool{}
	var errs []error
	if listErr != nil {
		// An incomplete inventory must not look authoritative: the caller
		// would treat the VMs it missed as gone.
		errs = append(errs, fmt.Errorf("fcrt: list VM directories: %w", listErr))
	}
	for _, id := range ids {
		p, reason, err := verifyLaunch(r.host, r.vmDir(id), id)
		if errors.Is(err, errVerifyIO) || (strict && errors.Is(err, errRecordUninterpretable)) {
			r.logger.Error("cannot verify the launch record of a VM", "sandbox_id", id, "reason", string(reason), "error", err)
			errs = append(errs, fmt.Errorf("fcrt: verify sandbox %s: %w", id, err))
			// Name the real reason in the diagnostic of logUnverified.
			reasons[id] = reason
			continue
		}
		if p != nil {
			owned = append(owned, p)
			verified[p.pid] = true
			continue
		}
		reasons[id] = reason
		// A record of a process that ended is the normal leftover of a VM
		// that stopped with its agent.
		if reason != skipProcessGone && reason != skipRecordMissing {
			r.logger.Warn("launch record does not prove a firecracker process", "sandbox_id", id, "reason", string(reason), "error", err)
		}
	}
	r.logUnverified(sandboxID, reasons, verified)
	return owned, errors.Join(errs...)
}

// logUnverified logs the firecracker-looking processes that carry the --id
// argument of a sandbox and fail the launch proof, so that an operator sees
// why a process survives the clean-up.
func (r *Runtime) logUnverified(only string, reasons map[string]launchSkipReason, verified map[int]bool) {
	pids, err := r.host.listPIDs()
	if err != nil {
		return
	}
	self := os.Getpid()
	for _, pid := range pids {
		if pid == self || verified[pid] {
			continue
		}
		args, err := r.host.cmdline(pid)
		if err != nil {
			continue
		}
		for i := 0; i+1 < len(args); i++ {
			if args[i] != "--id" || !strings.HasPrefix(args[i+1], idPrefix) {
				continue
			}
			id := strings.TrimPrefix(args[i+1], idPrefix)
			if only != "" && id != only {
				continue
			}
			reason, ok := reasons[id]
			if !ok {
				reason = skipRecordMissing
			}
			r.logger.Warn("not signalling a process without a verified launch record", "sandbox_id", id, "pid", pid, "reason", string(reason))
		}
	}
}

// Running lists the sandboxes with a running microVM, including microVMs
// of an earlier agent process that a launch record proves.
func (r *Runtime) Running(context.Context) ([]string, error) {
	seen := map[string]bool{}
	r.mu.Lock()
	for id, v := range r.vms {
		if v.live() {
			seen[id] = true
		}
	}
	r.mu.Unlock()
	procs, err := r.ownedProcesses("", false)
	for _, p := range procs {
		seen[p.sandboxID] = true
		p.handle.close()
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	// An uninspectable VM directory may hold a surviving VM: report the
	// failure instead of a list that looks complete.
	return ids, err
}

// Close cancels and joins the network policy refresh loop before it stops
// the microVMs. The files of a sandbox with a saved memory state stay for the
// next agent process.
func (r *Runtime) Close() error {
	if r.stopRefresh != nil {
		r.stopRefresh()
		<-r.refreshDone
	}
	// Admit no further create, then cancel and join the admitted ones: a
	// create that registers its VM or publishes a child after the sweep
	// below would outlive Close.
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

// copyDisk copies a disk image, with a reflink where the file system
// supports it. A copy that is not a reflink copies the data extents of the
// source in chunks, keeps its holes sparse and ends at the next chunk
// boundary once ctx ends. A failed or canceled copy removes its partial
// destination file.
func copyDisk(ctx context.Context, src, dst string) error {
	return copyDiskWith(ctx, src, dst, cloneDisk, nil)
}

// cloneDisk reflinks in into out. It fails where the file system has no
// reflink support.
func cloneDisk(out, in *os.File) error {
	return unix.IoctlFileClone(int(out.Fd()), int(in.Fd()))
}

// copyDiskWith is copyDisk with the reflink step and a per-chunk hook
// injected, so that tests force the chunked path and observe its progress.
// afterChunk, when set, runs after each chunk is written to the destination.
func copyDiskWith(ctx context.Context, src, dst string, clone func(out, in *os.File) error, afterChunk func()) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(dst)
		}
	}()
	if clone(out, in) == nil {
		return out.Close()
	}
	if err := copyExtents(ctx, out, in, afterChunk); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// copyExtents copies the data extents of in to the same offsets of out and
// sets out to the logical size of in, so that holes of in stay holes in out
// where the file system supports sparse files. A source file system without
// SEEK_DATA support is copied densely. A source that shrinks below the size
// recorded at the start of the copy, while it is copied, fails the copy with
// errDiskShrank instead of returning a zero-filled image of the old size.
func copyExtents(ctx context.Context, out, in *os.File, afterChunk func()) error {
	info, err := in.Stat()
	if err != nil {
		return err
	}
	size := info.Size()
	buf := make([]byte, diskCopyChunk)
	var off int64
	for off < size {
		data, err := in.Seek(off, unix.SEEK_DATA)
		if errors.Is(err, unix.ENXIO) {
			break // only a hole remains
		}
		if err != nil {
			if off != 0 {
				return err
			}
			// No SEEK_DATA support: copy the whole file densely.
			data = 0
		}
		end := size
		if err == nil {
			if end, err = in.Seek(data, unix.SEEK_HOLE); err != nil {
				end = size
			}
		}
		for pos := data; pos < end; {
			if err := ctx.Err(); err != nil {
				return err
			}
			chunk := buf
			if rest := end - pos; rest < int64(len(chunk)) {
				chunk = chunk[:rest]
			}
			n, rerr := in.ReadAt(chunk, pos)
			if n > 0 {
				if _, werr := out.WriteAt(chunk[:n], pos); werr != nil {
					return werr
				}
				pos += int64(n)
				if afterChunk != nil {
					afterChunk()
				}
			}
			if rerr != nil {
				if errors.Is(rerr, io.EOF) {
					// The source ended inside an extent that was data when
					// the copy started: it shrank while copying.
					return fmt.Errorf("%w: end of file at byte %d of %d", errDiskShrank, pos, size)
				}
				return rerr
			}
		}
		off = end
	}
	// An extent scan that ends in a hole (ENXIO) cannot tell a source that
	// shrank from a trailing hole, so compare the size again before the
	// destination is extended to the recorded size.
	if info, err := in.Stat(); err != nil {
		return err
	} else if info.Size() < size {
		return fmt.Errorf("%w: size is %d, was %d", errDiskShrank, info.Size(), size)
	}
	// The loop above checks ctx only before a chunk, so a context that ends
	// after the last chunk or during a trailing hole would otherwise report
	// success for a canceled copy.
	if err := ctx.Err(); err != nil {
		return err
	}
	return out.Truncate(size)
}

// errDiskShrank reports a source disk that became smaller while it was copied.
var errDiskShrank = errors.New("fcrt: source disk shrank while copying")

// diskCopyChunk bounds the work between two cancellation checks of copyDisk.
const diskCopyChunk = 4 << 20

// growDisk grows the disk image file to size bytes and leaves a larger or
// equal image unchanged. It only extends the sparse file: it never parses or
// runs a file system tool on the image, because the image holds
// guest-controlled ext4 metadata that the host must not interpret as root.
// The guest helper grows the mounted root file system online to the block
// device size at every boot (cmds/ownsand-guest, EXT4_IOC_RESIZE_FS).
func growDisk(ctx context.Context, path string, size int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if size <= st.Size() {
		return nil
	}
	return os.Truncate(path, size)
}

// NewRuntime returns the runtime as a vmruntime.Runtime.
func NewRuntime(opts Options) (vmruntime.Runtime, error) {
	return New(opts)
}
