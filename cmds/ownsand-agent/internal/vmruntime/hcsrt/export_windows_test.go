// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

func (r *Runtime) CreateWithGuestClockForTest(ctx context.Context, spec vmruntime.Spec, setClock func(*guestclient.Client, context.Context, time.Time) error) (vmruntime.VM, error) {
	ops := r.createOps()
	ops.setClock = setClock
	return r.createVM(ctx, spec, ops)
}
