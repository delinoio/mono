// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt

import (
	"context"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

func (r *Runtime) CreateWithRestoreClockForTest(ctx context.Context, spec vmruntime.Spec, setClock func(context.Context, time.Time) error, beforeReady func(), ready func(), unconfirmedStop error) (vmruntime.VM, error) {
	ops := r.createOps()
	ops.setClock = func(ctx context.Context, _ *vm, now time.Time) error { return setClock(ctx, now) }
	ops.waitReady = func(ctx context.Context, v *vm) error {
		if beforeReady != nil {
			beforeReady()
		}
		err := r.waitGuest(ctx, v)
		if err == nil && ready != nil {
			ready()
		}
		return err
	}
	if unconfirmedStop != nil {
		ops.stopRestore = func(*vm) error { return unconfirmedStop }
	}
	return r.createVM(ctx, spec, ops)
}

// StopRestoredVMForTest stops the tracked VM of sandboxID and returns after
// the runtime confirmed its exit, so a restore-clock fixture can confirm a VM
// exit while the clock RPC is held.
func (r *Runtime) StopRestoredVMForTest(sandboxID string) error {
	v, err := r.lookup(sandboxID)
	if err != nil {
		return err
	}
	return r.stopVM(v)
}

// CopyFileWithCloneForTest exposes the clone-then-stream disk copy so that
// fixtures can prepare private disks on any volume.
var CopyFileWithCloneForTest = copyFileWithClone
