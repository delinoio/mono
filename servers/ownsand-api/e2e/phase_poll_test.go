// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"context"
	"errors"
	"fmt"
	"time"
)

func pollPhaseContextErr(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// The deadline can pass before the context timer runs.
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return nil
}

func pollPhase(ctx context.Context, interval time.Duration, poll func(context.Context) (bool, error)) error {
	for {
		if err := pollPhaseContextErr(ctx); err != nil {
			return err
		}
		done, pollErr := poll(ctx)
		if err := pollPhaseContextErr(ctx); err != nil {
			if pollErr != nil && !errors.Is(err, pollErr) {
				return fmt.Errorf("%w (last poll error: %w)", err, pollErr)
			}
			return err
		}
		if done || pollErr != nil {
			return pollErr
		}

		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
}
