// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"io"
	"log/slog"
	"math"
	"testing"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestRecorderPendingQuantitySince(t *testing.T) {
	t.Parallel()
	rec := NewRecorder(slog.New(slog.NewTextHandler(io.Discard, nil)))
	orgA, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	orgB, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}

	dayStart := time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	yesterday := dayStart.Add(-5 * time.Minute)
	today1 := dayStart.Add(2 * time.Minute)
	today2 := dayStart.Add(17 * time.Minute)

	// Yesterday's usage and other meters/orgs must be ignored.
	rec.Add(orgA, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, yesterday, 500)
	rec.Add(orgA, ownsandv1.BillingMeter_BILLING_METER_CLASS_A_RPC, today1, 999)
	rec.Add(orgB, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, today1, 777)

	// Today's usage for orgA, split across a sealed pending batch and live counts.
	rec.Add(orgA, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, today1, 100)
	if err := rec.sealBatch(false, today1); err != nil {
		t.Fatal(err)
	}
	rec.Add(orgA, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, today2, 250)

	if got := rec.PendingQuantitySince(orgA, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, dayStart); got != 350 {
		t.Fatalf("PendingQuantitySince = %d, want 350", got)
	}
	if got := rec.PendingQuantitySince("not-a-uuid", ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, dayStart); got != 0 {
		t.Fatalf("invalid org PendingQuantitySince = %d, want 0", got)
	}

	// Saturation across batches and live counters.
	rec.Add(orgA, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, today2, math.MaxInt64-10)
	if got := rec.PendingQuantitySince(orgA, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, dayStart); got != math.MaxInt64 {
		t.Fatalf("saturated PendingQuantitySince = %d, want %d", got, int64(math.MaxInt64))
	}
}
