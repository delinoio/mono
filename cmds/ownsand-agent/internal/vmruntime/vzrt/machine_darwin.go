// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt

import (
	"context"
	"errors"
	"net"
	"runtime"
	"time"

	"github.com/Code-Hex/vz/v3"
)

// MacOSMachine describes a macOS guest VM.
type MacOSMachine struct {
	// Disk is the raw disk image and AuxStorage the auxiliary storage
	// (NVRAM) of the guest.
	Disk       string
	AuxStorage string
	// HardwareModel is the opaque hardware model of the guest.
	HardwareModel []byte
	// MachineID is the machine identifier to use; nil creates a new one.
	MachineID []byte
	CPUs      int32
	MemoryMiB int64
	// Network is the network device of an OUTBOUND guest, or nil.
	Network *vz.VirtioNetworkDeviceConfiguration
}

func terminalState(state vz.VirtualMachineState) bool {
	return state == vz.VirtualMachineStateStopped || state == vz.VirtualMachineStateError
}

// VMExit records the first terminal state reported by a VM.
type VMExit struct {
	done    <-chan struct{}
	watcher *machineWatcher[vz.VirtualMachineState]
}

// Release ends the state notification goroutine and waits for it to return.
// Call it when the VM attempt is over, on every return path, including a
// failed Start that sends no terminal state. It is safe to call after the
// VM exit and more than once. Done does not close because of Release.
func (e *VMExit) Release() { e.watcher.release() }

// StopForCleanup confirms that machine, the VM that e watches, reached a
// terminal state within StopTimeout, and then releases e. It returns primary
// when termination is confirmed, including when the VM never started or is
// already stopped. Otherwise it joins primary with the stop failure and
// ErrVMMayRun and keeps e, so the caller must keep the files of the VM. Call it
// on the failure path instead of Release.
func (e *VMExit) StopForCleanup(primary error, machine *vz.VirtualMachine) error {
	return stopWatchedForCleanup(primary, e.watcher, vzMachine{machine}, StopTimeout)
}

// Done returns a channel that closes when the VM stops or fails.
func (e *VMExit) Done() <-chan struct{} { return e.done }

// State waits for Done and returns the terminal state that was published
// first: the one from a state notification, or the one that StopForCleanup read
// from the VM when it confirmed termination before a notification arrived.
func (e *VMExit) State() vz.VirtualMachineState {
	return e.watcher.exitState()
}

// WatchVMExit consumes a VM's state notifications until it sees Stopped or Error.
func WatchVMExit(notify <-chan vz.VirtualMachineState) *VMExit {
	watcher := watchMachine(notify, terminalState)
	return &VMExit{done: watcher.exited, watcher: watcher}
}

// WatchStopped returns a channel that is closed when machine stops or fails.
func WatchStopped(machine *vz.VirtualMachine) <-chan struct{} {
	return watchMachine(machine.StateChangedNotify(), terminalState).exited
}

// DialGuest connects to a vsock port of the guest through the virtio socket
// device of machine. It gives up when ctx ends, after dialTimeout or when
// exited is closed.
func DialGuest(ctx context.Context, machine *vz.VirtualMachine, port uint32, exited <-chan struct{}) (net.Conn, error) {
	devices := machine.SocketDevices()
	if len(devices) == 0 {
		return nil, errors.New("vzrt: the VM has no socket device")
	}
	return dialGuestWith(ctx, connectRetaining(machine, func(port uint32) (net.Conn, error) {
		return devices[0].Connect(port)
	}), port, exited, dialTimeout)
}

// connectRetaining wraps connect so that owner stays reachable until connect
// returns. dialGuestWith abandons a pending connect when the caller gives up,
// and the runtime then drops the tracked reference to the VM; the socket device
// wrapper holds only native pointers, so without this the garbage collector
// could finalize (release) the VM while the native connect is still pending.
func connectRetaining(owner any, connect func(port uint32) (net.Conn, error)) func(port uint32) (net.Conn, error) {
	return func(port uint32) (net.Conn, error) {
		conn, err := connect(port)
		runtime.KeepAlive(owner)
		return conn, err
	}
}

// dialGuestWith runs connect for port and waits for it. Tests replace connect
// and timeout; DialGuest passes the virtio socket device and dialTimeout.
// It never starts connect for a context that has already ended, and it closes
// a connection that completes after ctx ended, after the VM exited or after
// the dial gave up.
func dialGuestWith(ctx context.Context, connect func(port uint32) (net.Conn, error), port uint32, exited <-chan struct{}, timeout time.Duration) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	type result struct {
		conn net.Conn
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		c, err := connect(port)
		if err != nil {
			ch <- result{nil, err}
			return
		}
		ch <- result{c, nil}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case res := <-ch:
		// select picks randomly among ready cases, so a result can win
		// over an ended ctx or over a VM exit that is already known.
		// Honor the cancellation and release the connection instead of
		// returning it to a caller that gave up, and discard a
		// connection to a VM that has exited. Close it exactly once.
		if res.conn != nil {
			if err := ctx.Err(); err != nil {
				res.conn.Close()
				return nil, err
			}
			select {
			case <-exited:
				res.conn.Close()
				return nil, errors.New("vzrt: the VM exited while connecting to the guest helper")
			default:
			}
		}
		return res.conn, res.err
	case <-ctx.Done():
	case <-timer.C:
	case <-exited:
	}
	// Close a connection that completes after the caller gave up.
	go func() {
		if res := <-ch; res.conn != nil {
			res.conn.Close()
		}
	}()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, errors.New("vzrt: connect to the guest helper timed out")
}
