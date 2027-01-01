// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"path/filepath"
	"sync"
	"time"

	"github.com/Microsoft/go-winio"
	"github.com/Microsoft/go-winio/pkg/guid"
	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// BuildOwner is the HCS owner of the image build VM. It differs from Owner,
// so a running agent never takes the build VM for a sandbox VM of an
// earlier agent process and stops it.
const BuildOwner = "ownsand-agent-image-build"

// BuildVMOptions configure the VM that boots a new Windows image once.
type BuildVMOptions struct {
	// ID is a fresh compute system ID for this build attempt.
	ID string
	// Disk is the VHDX of the new image.
	Disk string
	// Dir receives console.log (the COM1 output: the UEFI console).
	Dir       string
	VCPUs     int32
	MemoryMiB int64
	Logger    *slog.Logger
}

// BuildVM is a running image build VM. It boots the disk with UEFI and
// keeps running across guest reboots (Windows Setup reboots between its
// passes). The VM ends when its handle closes, also when the build process
// ends.
type BuildVM struct {
	sys       *system
	runtimeID guid.GUID
	logger    *slog.Logger
	stop      chan struct{}
	console   chan struct{}
	// hvDial replaces dialHvsock for the guest helper dial in tests. It is nil
	// in production.
	hvDial hvsockDialer
	// stopWatch ends the exit watcher; watchDone closes when it has returned.
	stopWatch context.CancelFunc
	watchDone <-chan struct{}
	closeOnce sync.Once
	closeErr  error
}

// CheckHost reports whether this process can create Hyper-V VMs.
func CheckHost() error {
	if err := hcsLoad(); err != nil {
		return fmt.Errorf("the Host Compute Service API (computecore.dll) is not available; enable Hyper-V: %w", err)
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("the process is not elevated; the Host Compute Service and the disk tools need an Administrator")
	}
	return nil
}

// buildVMOps are the host calls of StartBuildVM. Tests replace them to run
// create failures without Hyper-V or elevation.
type buildVMOps struct {
	checkHost    func() error
	grantVM      func(id, disk string) error
	createSystem func(id string, doc any) (*system, error)
}

// StartBuildVM creates and starts the image build VM.
func StartBuildVM(opts BuildVMOptions) (*BuildVM, error) {
	return startBuildVM(opts, buildVMOps{checkHost: CheckHost, grantVM: grantVM, createSystem: createSystem})
}

func startBuildVM(opts BuildVMOptions, ops buildVMOps) (*BuildVM, error) {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if err := ops.checkHost(); err != nil {
		return nil, err
	}
	disk, err := saveDiskACL(opts.Disk)
	if err != nil {
		return nil, err
	}
	restoreDisk := func(err error) error {
		if restoreErr := disk.restore(); restoreErr != nil {
			opts.Logger.Error("restore the build disk ACL failed", "hcs_id", opts.ID, "disk", opts.Disk, "error", restoreErr)
			return errors.Join(err, restoreErr)
		}
		opts.Logger.Info("restored the build disk ACL after the failed build VM start", "hcs_id", opts.ID, "disk", opts.Disk)
		return err
	}
	if err := ops.grantVM(opts.ID, opts.Disk); err != nil {
		return nil, restoreDisk(err)
	}
	pipe := `\\.\pipe\` + opts.ID + `-com1`
	doc := newComputeSystemDoc(vmSpec{Owner: BuildOwner, Windows: true, AllowReset: true, Disk: opts.Disk,
		ConsolePipe: pipe, VCPUs: opts.VCPUs, MemoryMiB: opts.MemoryMiB})
	sys, err := ops.createSystem(opts.ID, doc)
	if err != nil {
		err = fmt.Errorf("hcsrt: create image build VM %q: %w", opts.ID, err)
		if sys != nil {
			// The compute system may exist although its create did not
			// finish. Stop it and confirm the stop, and report an unconfirmed
			// stop together with the create error: the VM may still run, so
			// keep the disk grant until its stop is confirmed.
			stopper := &Runtime{logger: opts.Logger}
			if stopErr := stopper.stopSystem(opts.ID, sys); stopErr != nil {
				return nil, errors.Join(err, fmt.Errorf("hcsrt: stop image build VM %q after the failed create: %w", opts.ID, stopErr))
			}
		}
		// No compute system remains at the build ID. Restore the disk ACL so
		// the rejected attempt leaves no worker SID entry on the staging disk.
		return nil, restoreDisk(err)
	}
	b := &BuildVM{sys: sys, logger: opts.Logger, stop: make(chan struct{}), console: make(chan struct{})}
	props, err := sys.properties(time.Time{})
	if err == nil {
		b.runtimeID, err = guid.FromString(props.RuntimeID)
	}
	if err != nil {
		sys.close()
		return nil, fmt.Errorf("hcsrt: read the VM runtime ID: %w", err)
	}
	if err := sys.start(hcsOperationTimeout); err != nil {
		sys.close()
		return nil, err
	}
	// Observe the VM exit during setup: without a waiter, a disconnected
	// handle would never confirm the exit and WaitReady would run to its deadline.
	watchCtx, stopWatch := context.WithCancel(context.Background())
	b.stopWatch = stopWatch
	b.watchDone = sys.watchExit(watchCtx)
	go b.copyConsole(pipe, filepath.Join(opts.Dir, consoleFile))
	opts.Logger.Info("started the Windows image build VM", "hcs_id", opts.ID, "com1_pipe", pipe)
	return b, nil
}

// Exited is closed when the VM ends.
func (b *BuildVM) Exited() <-chan struct{} { return b.sys.exited }

// Dial connects to the guest helper. The dial also ends when the VM exits or
// Close stops it (see dialGuestPort).
func (b *BuildVM) Dial(ctx context.Context) (net.Conn, error) {
	return dialGuestPort(ctx, b.runtimeID, GuestPort, b.hvDial, guestEnds{
		exited: b.sys.exited, exitedErr: errBuildVMStoppedBeforeReady,
		stopped: b.stop, stoppedErr: errSystemHandleClosed,
	})
}

// WaitReady waits until the guest helper answers CheckReady, at most
// timeout, and logs progress every progress interval.
func (b *BuildVM) WaitReady(ctx context.Context, timeout, progress time.Duration) (string, error) {
	start := time.Now()
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := guestclient.New(b.Dial)
	defer client.Close()
	type result struct {
		version string
		err     error
	}
	done := make(chan result, 1)
	go func() {
		resp, err := client.WaitReady(rctx, time.Second)
		done <- result{resp.GetHelperVersion(), err}
	}()
	tick := time.NewTicker(progress)
	defer tick.Stop()
	for {
		select {
		case r := <-done:
			return buildReadyResult(r.version, r.err, b.sys.exited, timeout)
		case <-b.sys.exited:
			return "", errBuildVMStoppedBeforeReady
		case <-b.stop:
			return "", errSystemHandleClosed
		case <-tick.C:
			b.logger.Info("waiting for Windows setup to finish", "elapsed", time.Since(start).Round(time.Second).String())
		}
	}
}

// WaitExit waits at most timeout for confirmation that the guest shut down.
func (b *BuildVM) WaitExit(ctx context.Context, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := b.sys.waitExit(ctx); err != nil {
		return fmt.Errorf("hcsrt: could not confirm build VM shutdown: %w", err)
	}
	return nil
}

// Close terminates the VM, if it still runs, confirms its exit within the stop
// timeout, and releases its handle. An unconfirmed stop returns an error that
// wraps errStopUnconfirmed, so the VM may still run. It is idempotent and
// returns the result of its first call.
func (b *BuildVM) Close() error {
	b.closeOnce.Do(func() { b.closeErr = b.close() })
	return b.closeErr
}

func (b *BuildVM) close() error {
	close(b.stop)
	// StartBuildVM always sets the watcher; test fixtures may build a BuildVM
	// without one.
	if b.stopWatch != nil {
		b.stopWatch()
	}
	if b.watchDone != nil {
		<-b.watchDone
	}
	var termErr, waitErr error
	if !b.sys.exitConfirmed() {
		termErr = b.sys.terminate()
		if termErr != nil {
			b.logger.Warn("terminate image build VM failed", "hcs_id", b.sys.id, "error", termErr)
		}
		ctx, cancel := context.WithTimeout(context.Background(), stopSystemTimeout)
		waitErr = b.sys.waitExit(ctx)
		cancel()
	}
	b.sys.close()
	select {
	case <-b.console:
	case <-time.After(stopTimeout):
	}
	if b.sys.exitConfirmed() {
		return nil
	}
	b.logger.Error("image build VM exit is unconfirmed", "hcs_id", b.sys.id, "error", waitErr)
	if termErr != nil {
		return fmt.Errorf("%w: image build VM %s: terminate: %w; wait for exit: %w", errStopUnconfirmed, b.sys.id, termErr, waitErr)
	}
	return fmt.Errorf("%w: image build VM %s: %w", errStopUnconfirmed, b.sys.id, waitErr)
}

// copyConsole keeps the first 1 MiB of COM1 output across pipe redials.
// It continues draining the pipe after the log reaches the cap.
func (b *BuildVM) copyConsole(pipe, path string) {
	b.copyConsoleWith(func() (net.Conn, error) {
		timeout := time.Second
		return winio.DialPipe(pipe, &timeout)
	}, path)
}

// copyConsoleWith is copyConsole with an injected COM1 dialer, so tests count
// the dial attempts without a Hyper-V VM. It dials only after the console log
// opens.
func (b *BuildVM) copyConsoleWith(dial consoleDialer, path string) {
	defer close(b.console)
	out, err := vmruntime.OpenCappedLog(path, vmruntime.ConsoleLogLimit, b.logger, b.sys.id, vmruntime.ConsoleLogKindConsole)
	if err != nil {
		b.logger.Warn("open console log failed", "error", err)
		return
	}
	defer out.Close()
	// The shared loop ends each closer goroutine with its copy, so a console
	// pipe that ends while the VM runs leaves no goroutine behind.
	copyConsoleLoop(dial, out, b.stop, b.sys.exited)
}
