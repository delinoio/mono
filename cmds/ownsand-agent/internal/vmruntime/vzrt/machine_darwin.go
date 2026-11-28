// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt

import (
	"context"
	"net"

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
	done  <-chan struct{}
	state vz.VirtualMachineState
}

// Done returns a channel that closes when the VM stops or fails.
func (e *VMExit) Done() <-chan struct{} { return e.done }

// State waits for Done and returns the terminal state.
func (e *VMExit) State() vz.VirtualMachineState {
	<-e.done
	return e.state
}

// WatchVMExit consumes a VM's state notifications until it sees Stopped or Error.
func WatchVMExit(notify <-chan vz.VirtualMachineState) *VMExit {
	exit := &VMExit{}
	watcher := watchMachine(notify, func(state vz.VirtualMachineState) bool {
		if !terminalState(state) {
			return false
		}
		exit.state = state
		return true
	})
	exit.done = watcher.exited
	return exit
}

// WatchStopped returns a channel that is closed when machine stops or fails.
func WatchStopped(machine *vz.VirtualMachine) <-chan struct{} {
	return watchMachine(machine.StateChangedNotify(), terminalState).exited
}

// DialGuest connects to a vsock port of the guest through the virtio socket
// device of machine. It gives up when ctx ends, after dialTimeout or when
// exited is closed.
func DialGuest(ctx context.Context, machine *vz.VirtualMachine, port uint32, exited <-chan struct{}) (net.Conn, error) {
	return dialGuest(ctx, func() guestConnector {
		devices := machine.SocketDevices()
		if len(devices) == 0 {
			return nil
		}
		device := devices[0]
		return func() (net.Conn, error) {
			conn, err := device.Connect(port)
			// Keep a nil native connection nil when converting it to net.Conn.
			if conn == nil {
				return nil, err
			}
			return conn, err
		}
	}, exited)
}
