// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"net"
	"path/filepath"
	"time"

	"github.com/Microsoft/go-winio"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// consolePipe is the named pipe of the COM1 port of a sandbox VM.
func consolePipe(sandboxID string) string { return `\\.\pipe\ownsand-` + sandboxID + `-com1` }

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
