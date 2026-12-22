// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import "os/exec"

// launcherGroup is empty on Windows, which has no process-group signals:
// cancellation keeps the exec default and kills only the launcher.
type launcherGroup struct{}

func ownLauncherGroup(*exec.Cmd) (*launcherGroup, error) { return &launcherGroup{}, nil }

func (*launcherGroup) release() error { return nil }
