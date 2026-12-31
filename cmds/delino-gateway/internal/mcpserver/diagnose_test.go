// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"reflect"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/ledger"
)

func TestDiagnoseBudgetAlerts(t *testing.T) {
	t.Parallel()
	f := start(t, Configure, nil, "", nil)
	f.g.set("credential.list", []object{})
	f.g.set("status.get", []object{})
	f.g.set("request.list", []object{})
	recent := f.now.Add(-time.Hour)
	old := f.now.Add(-3 * time.Hour)
	at := recent.Format(time.RFC3339)

	f.g.set("budget.alerts", []ledger.Alert{{Kind: ledger.Overage, ScopeID: "key-1", Period: ledger.Lifetime, At: recent}})
	var d diagnosis
	f.decode("diagnose_gateway", nil, &d)
	want := []finding{{Severity: severe, Code: findOverage, Subject: "key-1", Text: "A budget is exceeded (lifetime) as of " + at + "."}}
	if d.Healthy || !reflect.DeepEqual(d.Findings, want) {
		t.Fatalf("lifetime overage: %+v", d)
	}

	alerts := []ledger.Alert{
		{Kind: ledger.Unpriced, At: old},
		{Kind: ledger.Unchecked, At: old},
		{Kind: ledger.Overage, ScopeID: "old", Period: ledger.Daily, At: old},
		{Kind: "future_kind", At: recent},
		{ScopeID: "missing-kind", Period: ledger.Weekly, At: recent, Percent: 95},
		{Kind: ledger.Threshold, ScopeID: "key-2", Period: ledger.Daily, At: recent, Percent: 80},
	}
	for range 100 {
		alerts = append(alerts, ledger.Alert{Kind: ledger.Unpriced, At: recent}, ledger.Alert{Kind: ledger.Unchecked, At: recent})
	}
	f.g.set("budget.alerts", alerts)
	f.g.set("request.list", []object{{"ID": "failed-1", "Status": "failed", "At": recent}})
	f.decode("diagnose_gateway", object{"hours": 2}, &d)
	if !d.Healthy || d.Truncated || len(d.Findings) != 4 {
		t.Fatalf("mixed alerts: %+v", d)
	}
	want = []finding{
		{Severity: warning, Code: findBudget, Subject: "key-2", Text: "Usage reached 80% of a daily budget at " + at + "."},
		{Severity: notice, Code: findUnpriced, Count: 100, Text: "The gateway dispatched requests without a known price."},
		{Severity: notice, Code: findUnverified, Count: 100, Text: "The gateway dispatched requests without verification."},
	}
	got := []finding{d.Findings[0], d.Findings[2], d.Findings[3]}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("findings: %+v, want %+v", got, want)
	}
	if f := d.Findings[1]; f.Severity != warning || f.Code != findRequests || f.RequestID != "failed-1" || f.Count != 1 {
		t.Fatalf("failed request: %+v", f)
	}

	f.g.set("budget.alerts", []ledger.Alert{{Kind: ledger.Threshold, ScopeID: "key-3", Period: ledger.Weekly, At: recent, Percent: 100}})
	f.g.set("request.list", []object{})
	f.decode("diagnose_gateway", nil, &d)
	want = []finding{{Severity: severe, Code: findBudget, Subject: "key-3", Text: "Usage reached 100% of a weekly budget at " + at + "."}}
	if d.Healthy || !reflect.DeepEqual(d.Findings, want) {
		t.Fatalf("100%% threshold: %+v", d)
	}
}
