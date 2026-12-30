// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt

import (
	"context"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// restoreMemory and restoreMacOS run a restore with the guest wait of the
// runtime. createVM passes its own wait to the WithWaitReady methods.
func (r *Runtime) restoreMemory(ctx context.Context, v *vm, spec vmruntime.Spec) error {
	return r.restoreMemoryWithWaitReady(ctx, v, spec, r.waitGuest)
}

func (r *Runtime) restoreMacOS(ctx context.Context, v *vm, spec vmruntime.Spec) error {
	return r.restoreMacOSWithWaitReady(ctx, v, spec, r.waitGuest)
}
