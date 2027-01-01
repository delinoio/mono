// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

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

// verifyOrphanOwner confirms that an untracked compute system with ID
// computeID belongs to the runtime owner before the runtime opens it. HCS
// opens a compute system by ID regardless of owner, so a scoped runtime (one
// with an explicit Options.Owner that differs from Owner) must check the
// owner first. A system of another owner and a failed or ambiguous owner
// lookup leave the system and its files untouched and return an error. The
// default owner keeps the production path without this extra query. exists
// is false when the system is absent or stopped.
func (r *Runtime) verifyOrphanOwner(sandboxID, computeID string) (exists bool, err error) {
	if r.opts.Owner == "" || r.opts.Owner == Owner {
		return true, nil
	}
	list, err := querySystemsFunc(map[string][]string{"Ids": {computeID}}, time.Time{})
	if err != nil {
		if isNotFoundOrStopped(err) {
			return false, nil
		}
		r.logger.Warn("query compute system owner failed", "sandbox_id", sandboxID, "compute_system_id", computeID, "error", err)
		return false, fmt.Errorf("hcsrt: check the owner of the compute system of sandbox %s: %w", sandboxID, err)
	}
	switch len(list) {
	case 0:
		return false, nil
	case 1:
		if !strings.EqualFold(list[0].ID, computeID) {
			return false, fmt.Errorf("hcsrt: check the owner of the compute system of sandbox %s: query returned %q, not %q", sandboxID, list[0].ID, computeID)
		}
		if list[0].Owner != r.owner() {
			r.logger.Warn("compute system belongs to another owner", "sandbox_id", sandboxID, "compute_system_id", computeID, "owner", list[0].Owner, "runtime_owner", r.owner())
			return false, fmt.Errorf("hcsrt: the compute system of sandbox %s belongs to owner %q, not %q", sandboxID, list[0].Owner, r.owner())
		}
		return true, nil
	default:
		return false, fmt.Errorf("hcsrt: check the owner of the compute system of sandbox %s: query returned %d compute systems", sandboxID, len(list))
	}
}

// stopOrphanByID is stopOrphan for a compute system with the given HCS ID.
// sandboxID only labels the logs and errors.
func (r *Runtime) stopOrphanByID(sandboxID, computeID string) error {
	exists, err := r.verifyOrphanOwner(sandboxID, computeID)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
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
	r.creates.Cancel(sandboxID)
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
	} else if hcsLoadFunc() == nil {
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
