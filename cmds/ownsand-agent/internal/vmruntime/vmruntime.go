// SPDX-License-Identifier: FSL-1.1-ALv2

// Package vmruntime defines the sandbox runtime interface of the agent. A
// runtime runs each sandbox in a VM (or, for the process test runtime, in a
// host process) and gives the agent a connection to the guest helper.
package vmruntime

import (
	"context"
	"errors"
	"net"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// ErrUnsupported reports a runtime or an operation that this host or
// runtime does not provide.
var ErrUnsupported = errors.New("vmruntime: not supported")

// ErrStateUncertain reports a pause or resume whose resulting VM state
// could not be confirmed. The caller must send a later command to the VM
// even when the requested state matches its record.
var ErrStateUncertain = errors.New("vmruntime: VM state could not be confirmed")

// ErrNoDurableBoundary reports a disk-only snapshot that the runtime refused
// because the paused guest has no confirmed durable boundary: its disk was not
// quiesced from a final flush through the vCPU pause, so a disk copy could
// miss writes that completed before the pause. The runtime captured nothing.
var ErrNoDurableBoundary = errors.New("vmruntime: the sandbox has no confirmed durable boundary for a disk-only snapshot")

// EffectiveMemoryMiB returns the configured memory for a VM. Hyper-V rounds
// up to whole 2 MiB pages. A rounded size can exceed math.MaxInt64.
func EffectiveMemoryMiB(kind config.RuntimeKind, requestedMiB int64) uint64 {
	if kind == config.RuntimeKindHyperV && requestedMiB%2 == 1 {
		return uint64(requestedMiB) + 1
	}
	return uint64(requestedMiB)
}

// SnapshotSource is the snapshot that a new sandbox starts from.
type SnapshotSource struct {
	SnapshotID string
	// Dir holds the snapshot content that the runtime wrote.
	Dir            string
	HasMemoryState bool
	Resources      *ownsandv1.Resources
}

// Spec describes a sandbox to create.
type Spec struct {
	SandboxID string
	// Dir is the runtime-owned directory of the sandbox (disks, sockets,
	// memory state). The runtime creates it and Delete removes it.
	Dir         string
	Resources   *ownsandv1.Resources
	NetworkMode ownsandv1.NetworkMode
	GuestOS     ownsandv1.GuestOs
	BaseImage   ownsandv1.BaseImage
	// Snapshot is set when the sandbox starts from a snapshot.
	Snapshot *SnapshotSource
	// MemoryRestoreAllowed allows a memory-state restore when the snapshot
	// has one and the resources (vCPU count, memory and disk size) match; see
	// MemoryRestoreEligible.
	MemoryRestoreAllowed bool
}

// SnapshotInfo describes a snapshot that a runtime wrote.
type SnapshotInfo struct {
	HasMemoryState bool
	SizeBytes      int64
	// MacOSHardwareModel is the opaque Virtualization.framework hardware
	// model of a macOS guest snapshot, and nil for other guests.
	MacOSHardwareModel []byte
	// SourceState is valid when the snapshot returns an error. UNSPECIFIED
	// leaves the source record as it is. PAUSED tells the manager to record
	// the source as paused after a failed resume. This is a conservative
	// state when SourceStateUncertain is true.
	SourceState ownsandv1.SandboxState
	// SourceStateUncertain means the runtime could not establish the live
	// source state. The manager must require a successful Pause or Resume
	// before admitting another capture.
	SourceStateUncertain bool
}

// MacOSHardwareModelChecker is implemented by runtimes that run macOS
// guests. The agent uses it to report the hardware models of its local
// macOS snapshots and to check an import before it downloads.
type MacOSHardwareModelChecker interface {
	// MacOSHardwareModelSupported reports whether this host can run a macOS
	// guest with the hardware model.
	MacOSHardwareModelSupported(model []byte) bool
}

// HostCleaner is implemented by runtimes that create host resources outside
// the state directory: the Linux Firecracker runtime creates a tap device
// per OUTBOUND sandbox and the nftables table of the network policy. The
// device removal calls CleanupHost after it deleted every sandbox, because a
// removed agent exits for good and never runs the clean-up of the next agent
// start. CleanupHost returns the failures of the resources that it could not
// delete; a resource that is already absent is not a failure.
type HostCleaner interface {
	CleanupHost() error
}

// Capabilities are the runtime facts of the capability report.
type Capabilities struct {
	GuestOSes            []ownsandv1.GuestOs
	BaseImages           []ownsandv1.BaseImage
	MacOSGuestsSupported bool
	MacOSHardwareModels  [][]byte
	Checks               []*ownsandv1.HypervisorCheck
	// Deferred lists the base images that the runtime could not sample in
	// this probe, because an image install or recovery held the image lock.
	// BaseImages omits a deferred image and Checks holds a placeholder for
	// it, but neither says anything about whether the image exists. A caller
	// that has an earlier sample keeps that sample's answer for the image and
	// probes again later; a caller without one waits for a later probe
	// instead of reporting the image as missing.
	Deferred []DeferredBaseImage
}

// DeferredBaseImage is a base image whose probe the runtime deferred.
type DeferredBaseImage struct {
	BaseImage ownsandv1.BaseImage
	// CheckID is the ID of the hypervisor check that holds the placeholder
	// for the image in Capabilities.Checks.
	CheckID string
	// Cause is the reason for the deferral, for diagnostics.
	Cause error
}

// VM is one running or paused sandbox VM.
type VM interface {
	SandboxID() string
	// Dial connects to the guest helper.
	Dial(ctx context.Context) (net.Conn, error)
	RestorePath() ownsandv1.SandboxRestorePath
	// Exited is closed when the VM process ends, also unexpectedly.
	Exited() <-chan struct{}
}

// Runtime runs sandbox VMs. Implementations must be safe for concurrent
// use; the agent serializes the commands of one sandbox.
type Runtime interface {
	Kind() config.RuntimeKind
	Capabilities(ctx context.Context) Capabilities
	// Create boots a VM. It returns when the guest helper answers
	// CheckReady, or with an error after which no VM is left running for
	// the sandbox. A runtime whose stop of a failed create failed keeps the
	// VM handle and files instead; the sandbox manager then calls Delete
	// again until it succeeds.
	Create(ctx context.Context, spec Spec) (VM, error)
	// Pause stops the vCPUs and keeps the memory. Pause and Resume can
	// return ErrStateUncertain when the result cannot be confirmed.
	Pause(ctx context.Context, vm VM) error
	Resume(ctx context.Context, vm VM) error
	// Snapshot writes the guest disk (and the memory state where the
	// runtime supports it) to dir. The VM keeps its state.
	Snapshot(ctx context.Context, vm VM, dir string) (SnapshotInfo, error)
	// Delete stops the VM of the sandbox, if any, and removes its
	// runtime files. It is idempotent.
	Delete(ctx context.Context, sandboxID string) error
	// Running lists the sandbox IDs whose VMs still run.
	Running(ctx context.Context) ([]string, error)
	// Close stops every VM.
	Close() error
}
