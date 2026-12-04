// SPDX-License-Identifier: FSL-1.1-ALv2

// Package unavailable is a runtime that runs no sandbox. The macOS and
// Windows runtimes use it until their hypervisor bindings are implemented,
// so the agent still enrolls, connects and reports the hypervisor as
// unavailable instead of failing to start.
package unavailable

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Runtime reports one failing hypervisor check and rejects every create.
type Runtime struct {
	kind    config.RuntimeKind
	checkID string
	detail  string
	// vmsDir holds the per-sandbox runtime directories that a capable
	// runtime of an earlier or later agent process created. Empty means
	// the agent has no runtime directory, so no files can exist.
	vmsDir string
}

var _ vmruntime.Runtime = (*Runtime)(nil)

// New returns a runtime that reports checkID as failed with detail. vmsDir
// is the directory of the per-sandbox runtime files; Delete uses it to
// confirm that a sandbox has no files left (see Delete).
func New(kind config.RuntimeKind, checkID, detail, vmsDir string) *Runtime {
	return &Runtime{kind: kind, checkID: checkID, detail: detail, vmsDir: vmsDir}
}

func (r *Runtime) err() error {
	return fmt.Errorf("%w: %s", vmruntime.ErrUnsupported, r.detail)
}

func (r *Runtime) Kind() config.RuntimeKind { return r.kind }
func (r *Runtime) Capabilities(context.Context) vmruntime.Capabilities {
	return vmruntime.Capabilities{Checks: []*ownsandv1.HypervisorCheck{{CheckId: r.checkID, Passed: false, Detail: r.detail}}}
}
func (r *Runtime) Create(context.Context, vmruntime.Spec) (vmruntime.VM, error) { return nil, r.err() }
func (r *Runtime) Pause(context.Context, vmruntime.VM) error                    { return r.err() }
func (r *Runtime) Resume(context.Context, vmruntime.VM) error                   { return r.err() }
func (r *Runtime) Snapshot(context.Context, vmruntime.VM, string) (vmruntime.SnapshotInfo, error) {
	return vmruntime.SnapshotInfo{}, r.err()
}

// Delete never removes files: this runtime cannot stop a VM or know what
// owns the directory. It returns nil only when the runtime directory of the
// sandbox is confirmed absent, so the caller may end the record and clear
// its cleanup marker. When the directory exists, or its absence cannot be
// confirmed, it returns an error that wraps vmruntime.ErrUnsupported, so the
// caller keeps the record live or the cleanup marker pending for a later
// agent process whose runtime is capable.
func (r *Runtime) Delete(_ context.Context, sandboxID string) error {
	if r.vmsDir == "" {
		return nil
	}
	if sandboxID == "" || sandboxID != filepath.Base(sandboxID) || sandboxID == "." || sandboxID == ".." {
		return fmt.Errorf("%w: cannot confirm that the runtime files of sandbox %q are absent: invalid sandbox ID", vmruntime.ErrUnsupported, sandboxID)
	}
	dir := filepath.Join(r.vmsDir, sandboxID)
	_, err := os.Lstat(dir)
	switch {
	case err == nil:
		return fmt.Errorf("%w: runtime files of sandbox %q remain in %s and need a runtime that can remove them: %s", vmruntime.ErrUnsupported, sandboxID, dir, r.detail)
	case errors.Is(err, fs.ErrNotExist):
		return nil
	default:
		return fmt.Errorf("%w: cannot confirm that the runtime files of sandbox %q are absent: %v", vmruntime.ErrUnsupported, sandboxID, err)
	}
}

func (r *Runtime) Running(context.Context) ([]string, error) { return nil, nil }
func (r *Runtime) Close() error                              { return nil }
