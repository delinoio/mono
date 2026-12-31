// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// An interrupt that ends the credential lookup of the initial exec returns a
// bare error from the SDK, because no request was sent. The command must still
// exit as interrupted and offer no attach command.
func TestFinishExecInterruptedBeforeStart(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	a := &app{}
	err := a.finishExec(ctx, "session", newExecWriter(ctx, a), nil, fmt.Errorf("refresh: %w", context.Canceled))
	var ee *exitError
	if !errors.As(err, &ee) || ee.code != ExitInterrupted {
		t.Fatalf("error = %#v, want exit code %d", err, ExitInterrupted)
	}
	if !strings.Contains(ee.msg, "did not start") || strings.Contains(ee.msg, "attach") {
		t.Errorf("message = %q, want a not-started report without an attach command", ee.msg)
	}
}
