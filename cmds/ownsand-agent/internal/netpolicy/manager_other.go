// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !linux

package netpolicy

import "log/slog"

// Manager is not available on this host OS. The nftables policy exists on
// Linux hosts only. macOS and Windows hosts enforce the policy in the
// userspace network stack of package netstack with a Filter.
type Manager struct{}

// NewManager returns the manager of this host OS, which has no operations.
func NewManager(*slog.Logger) *Manager { return &Manager{} }

// CleanupHost does nothing on this host OS and reports no error.
func CleanupHost(*slog.Logger) error { return nil }
