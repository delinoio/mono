// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt

import (
	"context"
	"fmt"
)

// pauseAfterFlush checks the caller context after the best-effort guest flush.
func pauseAfterFlush(ctx context.Context, flush func(), pause func() error) error {
	flush()
	if err := ctx.Err(); err != nil {
		return err
	}
	return pause()
}

// submitPause checks the caller immediately before the synchronous native call.
func submitPause(ctx context.Context, pause func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := pause(); err != nil {
		return fmt.Errorf("vzrt: pause: %w", err)
	}
	return nil
}
