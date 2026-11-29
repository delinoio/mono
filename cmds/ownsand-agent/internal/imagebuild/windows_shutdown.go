// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

const shutdownTimeout = 10 * time.Minute

func waitForWindowsShutdown(ctx context.Context, logger *slog.Logger, code int64, execErr error, waitExit func(context.Context, time.Duration) error) error {
	if execErr != nil {
		// The guest can end before the exec reports its exit.
		logger.Debug("shutdown exec ended without a result", "error", execErr)
	} else if code != 0 {
		return fmt.Errorf("imagebuild: guest command shutdown.exe exited with %d", code)
	}
	return waitExit(ctx, shutdownTimeout)
}
