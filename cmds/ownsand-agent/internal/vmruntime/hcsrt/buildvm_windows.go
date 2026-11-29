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
// passes). The caller owns the VM and must close it when the build ends.
type BuildVM struct {
	sys       *system
	runtimeID guid.GUID
	logger    *slog.Logger
	stop      chan struct{}
	console   chan struct{}
	closeOnce sync.Once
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

// StartBuildVM creates and starts the image build VM.
func StartBuildVM(opts BuildVMOptions) (*BuildVM, error) {
	if err := CheckHost(); err != nil {
		return nil, err
	}
	if err := grantVM(opts.ID, opts.Disk); err != nil {
		return nil, err
	}
	return startBuildVM(opts, createSystem, (*system).properties, (*system).start)
}

func startBuildVM(
	opts BuildVMOptions,
	create func(string, any) (*system, error),
	properties func(*system) (systemProperties, error),
	start func(*system) error,
) (*BuildVM, error) {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	pipe := `\\.\pipe\` + opts.ID + `-com1`
	doc := newComputeSystemDoc(vmSpec{Owner: BuildOwner, Windows: true, AllowReset: true, Disk: opts.Disk,
		ConsolePipe: pipe, VCPUs: opts.VCPUs, MemoryMiB: opts.MemoryMiB})
	sys, err := create(opts.ID, doc)
	if err != nil {
		return nil, fmt.Errorf("hcsrt: create image build VM %q: %w", opts.ID, err)
	}
	var runtimeID guid.GUID
	props, err := properties(sys)
	if err == nil {
		runtimeID, err = guid.FromString(props.RuntimeID)
	}
	if err != nil {
		cause := fmt.Errorf("hcsrt: read the runtime ID of image build VM %q: %w", opts.ID, err)
		return nil, cleanUpBuildVMStart(sys, cause)
	}
	if err := start(sys); err != nil {
		cause := fmt.Errorf("hcsrt: start image build VM %q: %w", opts.ID, err)
		return nil, cleanUpBuildVMStart(sys, cause)
	}
	b := &BuildVM{sys: sys, runtimeID: runtimeID, logger: opts.Logger, stop: make(chan struct{}), console: make(chan struct{})}
	go b.copyConsole(pipe, filepath.Join(opts.Dir, consoleFile))
	opts.Logger.Info("started the Windows image build VM", "hcs_id", opts.ID, "com1_pipe", pipe)
	return b, nil
}

// cleanUpBuildVMStart stops the system while startup still owns its handle.
// Another open handle can keep the VM and its staging disk in use.
func cleanUpBuildVMStart(sys *system, cause error) error {
	termErr := sys.terminate()
	ctx, cancel := context.WithTimeout(context.Background(), stopSystemTimeout)
	defer cancel()
	waitErr := sys.waitExit(ctx)
	sys.close()
	if sys.exitConfirmed() {
		return cause
	}
	if termErr != nil {
		termErr = fmt.Errorf("hcsrt: terminate image build VM: %w", termErr)
	}
	return errors.Join(cause, fmt.Errorf("%w: %w", errStopUnconfirmed, waitErr), termErr)
}

// Exited is closed when the VM ends.
func (b *BuildVM) Exited() <-chan struct{} { return b.sys.exited }

// Dial connects to the guest helper.
func (b *BuildVM) Dial(ctx context.Context) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	go func() {
		select {
		case <-b.sys.exited:
			cancel()
		case <-b.stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	return winio.Dial(ctx, &winio.HvsockAddr{VMID: b.runtimeID, ServiceID: winio.VsockServiceID(GuestPort)})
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
			if r.err != nil {
				return "", fmt.Errorf("hcsrt: the guest helper did not answer within %v: %w", timeout, r.err)
			}
			return r.version, nil
		case <-b.sys.exited:
			return "", errors.New("hcsrt: the build VM stopped before its guest helper answered")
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

// Close terminates the VM, if it still runs, and releases it. It is
// idempotent.
func (b *BuildVM) Close() { b.closeOnce.Do(b.close) }

func (b *BuildVM) close() {
	close(b.stop)
	if !b.sys.exitConfirmed() {
		_ = b.sys.terminate()
		ctx, cancel := context.WithTimeout(context.Background(), stopSystemTimeout)
		_ = b.sys.waitExit(ctx)
		cancel()
	}
	b.sys.close()
	select {
	case <-b.console:
	case <-time.After(stopTimeout):
	}
}

// copyConsole keeps the first 1 MiB of COM1 output across pipe redials.
// It continues draining the pipe after the log reaches the cap.
func (b *BuildVM) copyConsole(pipe, path string) {
	defer close(b.console)
	out, err := vmruntime.OpenCappedLog(path, vmruntime.ConsoleLogLimit, b.logger, b.sys.id, vmruntime.ConsoleLogKindConsole)
	if err != nil {
		b.logger.Warn("open console log failed", "error", err)
		return
	}
	defer out.Close()
	dial := func() (net.Conn, error) {
		timeout := time.Second
		return winio.DialPipe(pipe, &timeout)
	}
	// The shared loop ends each closer goroutine with its copy, so a console
	// pipe that ends while the VM runs leaves no goroutine behind.
	copyConsoleLoop(dial, out, b.stop, b.sys.exited)
}
