// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// ctxDeadline returns the deadline of ctx, or the zero time when it has none.
func ctxDeadline(ctx context.Context) time.Time {
	deadline, _ := ctx.Deadline()
	return deadline
}

// Pause flushes the guest page cache and then stops the vCPUs and keeps the
// memory. Only a confirmed freeze through the pause permits a disk copy.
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
	live, err := r.reconcileState(ctx, v, sys)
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
	if v.freeze.Pending {
		// A transitional HCS readback cannot confirm whether the guest can thaw.
		return fmt.Errorf("%w: guest disk recovery is pending", vmruntime.ErrStateUncertain)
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
	expires, err := r.freezeBeforePause(ctx, v)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return errors.Join(err, r.thaw(context.WithoutCancel(ctx), v))
	}
	// The native wait ends with ctx, so a pause started with little budget
	// left (a rollback after a failed record update) does not hold the caller
	// for the default HCS operation timeout.
	if err := sys.pause(ctxDeadline(ctx)); err != nil {
		v.recordTransitionError(err)
		if errors.Is(err, vmruntime.ErrStateUncertain) {
			// Keep the generation for recovery. A late pause is not proof
			// that the guest was still frozen when the vCPUs stopped.
			return err
		}
		if thawErr := r.thaw(context.WithoutCancel(ctx), v); thawErr != nil {
			return errors.Join(err, thawErr)
		}
		return err
	}
	v.freeze.confirmPause(expires, time.Now())
	if v.freeze.Pending && !v.freeze.Held {
		r.logger.Warn("guest disk freeze expired before confirmed pause", "sandbox_id", v.id)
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
	live, err := r.reconcileState(ctx, v, sys)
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
		// A timed-out resume can still apply after a Paused readback.
		// Retain the generation for thaw, but never reuse its disk boundary.
		if errors.Is(err, vmruntime.ErrStateUncertain) {
			v.freeze.Held = false
		}
		v.recordTransitionError(err)
		return err
	}
	v.recordTransition(false)
	if err := r.thaw(context.WithoutCancel(ctx), v); err != nil {
		return err
	}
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
func (r *Runtime) reconcileState(ctx context.Context, v *vm, sys *system) (string, error) {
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
		if err := r.thaw(ctx, v); err != nil {
			return "", err
		}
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
		if _, rerr := r.reconcileState(ctx, v, sys); rerr != nil {
			return vmruntime.SnapshotInfo{SourceStateUncertain: errors.Is(rerr, vmruntime.ErrStateUncertain)}, rerr
		}
	}
	v.mu.Lock()
	wasPaused, uncertain := v.paused, v.stateUncertain
	v.mu.Unlock()
	if uncertain {
		return vmruntime.SnapshotInfo{SourceStateUncertain: true}, fmt.Errorf("%w: snapshot source is in transition", vmruntime.ErrStateUncertain)
	}
	// Only a pause with a confirmed freeze can supply the disk. A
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
	if !v.freeze.Held {
		return vmruntime.SnapshotInfo{}, vmruntime.ErrSnapshotBoundary
	}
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
