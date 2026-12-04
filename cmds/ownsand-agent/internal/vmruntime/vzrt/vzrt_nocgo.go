// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && !cgo

package vzrt

import (
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/unavailable"
)

// New returns a runtime that rejects creates: the Virtualization.framework
// binding needs cgo, and this agent binary was built without it (for
// example, cross-compiled in CI). Its Delete succeeds only for a sandbox
// whose directory under opts.VMsDir is absent, so files that a cgo build
// left behind stay for that build to remove.
func New(opts Options) (vmruntime.Runtime, error) {
	return unavailable.New(config.RuntimeKindVirtualization, checkFramework,
		"this agent binary was built without cgo, which the Virtualization.framework runtime needs", opts.VMsDir), nil
}
