// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"os/exec"
)

// runWindowsCommand preserves the context error when CommandContext kills a
// tool. Wait can report only the resulting ExitError. Track the kill so a
// context that ends after an ordinary tool failure does not relabel it.
func runWindowsCommand(ctx context.Context, cmd *exec.Cmd) error {
	cancel := cmd.Cancel
	killed := false
	cmd.Cancel = func() error {
		err := cancel()
		killed = err == nil
		return err
	}

	err := cmd.Run()
	if err == nil {
		return nil
	}
	ctxErr := ctx.Err()
	if ctxErr == nil || (!killed && !errors.Is(err, ctxErr)) {
		return err
	}
	if !errors.Is(err, ctxErr) {
		err = errors.Join(err, ctxErr)
	}
	if cause := context.Cause(ctx); !errors.Is(err, cause) {
		err = errors.Join(err, cause)
	}
	return err
}
