// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt_test

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const integrationExecTimeout = 60 * time.Second

// waitForOutput polls until a probe returns the marker strictly before both the
// polling deadline and the probe's own exec deadline. A marker that arrives at
// or after the exec deadline is kept only as diagnostic output and the probe is
// retried while polling time remains.
func waitForOutput(want string, timeout time.Duration, probe func(context.Context) (string, error)) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	var lastOutput string
	for {
		probeCtx, cancelProbe := context.WithTimeout(ctx, integrationExecTimeout)
		if !time.Now().Before(deadline) {
			cancelProbe()
			break
		}
		// The probe context carries the earlier of the polling deadline and the
		// child exec deadline.
		probeDeadline, _ := probeCtx.Deadline()
		out, err := probe(probeCtx)
		returnedAt := time.Now()
		cancelProbe()
		if out != "" {
			lastOutput = out
		}
		if !returnedAt.Before(deadline) {
			break
		}
		// Output returned at or after the child exec deadline is not trusted as
		// readiness evidence: keep it as a diagnostic and retry. Errors keep their
		// existing behavior.
		if err == nil && !returnedAt.Before(probeDeadline) {
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
			}
			continue
		}
		if err != nil {
			return err
		}
		if strings.Contains(out, want) {
			return nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
	return fmt.Errorf("wait for %q: %w (last output %q)", want, context.DeadlineExceeded, lastOutput)
}
