// SPDX-License-Identifier: Apache-2.0

package channelinventory

import (
	"errors"
	"strings"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestInventoryTransferBudget(t *testing.T) {
	for _, tc := range []struct {
		name    string
		budget  Budget
		bytes   int
		entries int
	}{
		{name: "bytes", budget: Budget{bytes: MaxTransferBytes}, bytes: 1},
		{name: "entries", budget: Budget{entries: MaxTransferEntries}, entries: 1},
		{name: "parts", budget: Budget{Parts: MaxTransferParts}, bytes: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.budget.Add(tc.budget.Parts, tc.bytes, tc.entries); !errors.Is(err, ErrTransferLimit) {
				t.Fatalf("budget result = %v, want ErrTransferLimit", err)
			}
		})
	}
}

func TestInventoryRejectsIndividuallyOversizeEntry(t *testing.T) {
	report := &ownsandv1.StateReport{ReportSequence: 1, StateEpoch: "epoch", Snapshots: []*ownsandv1.SnapshotStateEntry{
		{MacosHardwareModel: make([]byte, MaxRequestBytes)},
	}}
	if _, err := ReportParts(report); !errors.Is(err, ErrEntryTooLarge) {
		t.Fatalf("report plan = %v, want ErrEntryTooLarge", err)
	}
	ack := &ownsandv1.StateReportAck{ReportSequence: 1, Sandboxes: []*ownsandv1.SandboxUpdateAck{
		{SandboxId: strings.Repeat("x", MaxResponseBytes)},
	}}
	if _, err := AckParts(ack); !errors.Is(err, ErrEntryTooLarge) {
		t.Fatalf("acknowledgement plan = %v, want ErrEntryTooLarge", err)
	}
}

func TestLegacyInventoryChecksResponseLimitIndependently(t *testing.T) {
	report := &ownsandv1.StateReport{ReportSequence: 1, StateEpoch: "epoch", Sandboxes: []*ownsandv1.SandboxStateEntry{
		{SandboxId: strings.Repeat("x", MaxResponseBytes)},
	}}
	if size := requestSize(ReportEnvelope(report)); size > MaxRequestBytes {
		t.Fatalf("request size = %d, want at most %d", size, MaxRequestBytes)
	}
	if LegacyFits(report, ReportAck(report)) {
		t.Fatal("legacy exchange accepted an oversized wrapped acknowledgement")
	}
}
