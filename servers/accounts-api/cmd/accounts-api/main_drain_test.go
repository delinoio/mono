// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/billing"
)

// With no manual top-up in flight, the drain returns at once and logs its
// completion; the timeout of a held top-up is covered in the billing package.
func TestDrainManualTopUpsLogsCompletion(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&out, nil))
	service := billing.New(billing.Config{})

	drainManualTopUps(service, time.Minute, logger)

	if got := out.String(); !strings.Contains(got, `"msg":"manual_top_up_drain_completed"`) {
		t.Fatalf("log = %q, want manual_top_up_drain_completed", got)
	}
}
