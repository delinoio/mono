// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/cmds/internal/credstore"
	ownsand "github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// fakeBilling serves BillingService with the access rules of the control
// plane: the Authorization header selects the caller (the API key, or a
// stored user token named after the caller's role).
type fakeBilling struct {
	ownsandv1connect.UnimplementedBillingServiceHandler
	f *fakeServer
}

// fixtureAPIKey is the synthetic API key that newRunner configures.
const fixtureAPIKey = "osk_testkey"

// callerRole maps a recognized fixture credential to its role. ok is false
// for a missing or unknown Authorization value, which the control plane
// rejects before it reads any state.
func callerRole(h interface{ Get(string) string }) (role string, ok bool) {
	switch h.Get("Authorization") {
	case "Bearer owner-token":
		return "owner", true
	case "Bearer admin-token":
		return "admin", true
	case "Bearer member-token":
		return "member", true
	case "Bearer " + fixtureAPIKey:
		return "api-key", true
	}
	return "", false
}

func (h *fakeBilling) GetBillingStatus(_ context.Context, r *connect.Request[ownsandv1.GetBillingStatusRequest]) (*connect.Response[ownsandv1.GetBillingStatusResponse], error) {
	role, ok := callerRole(r.Header())
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("missing or unrecognized credentials"))
	}
	if r.Msg.GetOrganizationId() != h.f.org {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("organization not found"))
	}
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	status := &ownsandv1.GetBillingStatusResponse{Billing: h.f.billing}
	if role == "owner" && h.f.billing.GetLinked() && h.f.billingAccountID != "" {
		status.BillingAccountId = &h.f.billingAccountID
	}
	return connect.NewResponse(status), nil
}

func (h *fakeBilling) GetBillingUsage(_ context.Context, r *connect.Request[ownsandv1.GetBillingUsageRequest]) (*connect.Response[ownsandv1.GetBillingUsageResponse], error) {
	if r.Msg.GetOrganizationId() != h.f.org {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("organization not found"))
	}
	role, ok := callerRole(r.Header())
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("missing or unrecognized credentials"))
	}
	if role != "owner" && role != "admin" {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("owner or admin only"))
	}
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	if !h.f.billing.GetLinked() {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("no linked billing account"))
	}
	return connect.NewResponse(h.f.usage), nil
}

const (
	relinkNote = "The billing account changed during the read. Rerun this command to refresh the result."
)

// billingMsgFor returns a synthetic server message for a billing reason. The
// three messages differ, so a CLI that replaces the server message with a
// shared text fails the tests that compare against this one.
func billingMsgFor(reason ownsandv1.BillingReason) string {
	switch reason {
	case ownsandv1.BillingReason_BILLING_REASON_ACCOUNT_REQUIRED:
		return "billing account required: the organization owner links one in the organization settings; manage billing at https://accounts.delino.io"
	case ownsandv1.BillingReason_BILLING_REASON_BLOCKED:
		return "billing blocked: the linked billing account has no active subscription; manage billing at https://accounts.delino.io"
	case ownsandv1.BillingReason_BILLING_REASON_SUSPENDED:
		return "billing suspended: non-payment continued, so the data path is blocked; manage billing at https://accounts.delino.io"
	}
	panic("billingMsgFor: unexpected billing reason " + reason.String())
}

func cliBillingErr(reason ownsandv1.BillingReason) error {
	msg := billingMsgFor(reason)
	err := connect.NewError(connect.CodeResourceExhausted, errors.New(msg))
	d, derr := connect.NewErrorDetail(&ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, Message: msg, BillingReason: reason})
	if derr != nil {
		panic(derr)
	}
	err.AddDetail(d)
	return err
}

var (
	billingStart  = time.Date(2026, 11, 2, 3, 4, 5, 0, time.UTC)
	billingMonth  = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	billingAcctID = "0192f4b6-0000-7000-8000-0000000000bb"
)

func billingUsage() *ownsandv1.GetBillingUsageResponse {
	return &ownsandv1.GetBillingUsageResponse{
		BillingAccountId:   billingAcctID,
		BillingAccountName: "Acme billing",
		BalanceUsdMicros:   12_345_678,
		MonthStart:         timestamppb.New(billingMonth),
		MeterUsages: []*ownsandv1.BillingMeterUsage{
			{Meter: ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, Quantity: 3 << 29, AmountUsdMicros: 135_000},
			{Meter: ownsandv1.BillingMeter_BILLING_METER_R2_STORAGE, Quantity: (1 << 28) * 730 * 3600, AmountUsdMicros: 7_500},
			{Meter: ownsandv1.BillingMeter_BILLING_METER_CLASS_A_RPC, Quantity: 1234, AmountUsdMicros: 5_553},
			{Meter: ownsandv1.BillingMeter_BILLING_METER_CLASS_B_RPC, Quantity: 10, AmountUsdMicros: 4},
		},
	}
}

func linkedAllowed() *ownsandv1.OrganizationBilling {
	return &ownsandv1.OrganizationBilling{Phase: ownsandv1.BillingPhase_BILLING_PHASE_ALLOWED, Linked: true}
}

func unlinkedBlocked() *ownsandv1.OrganizationBilling {
	return &ownsandv1.OrganizationBilling{
		Phase:        ownsandv1.BillingPhase_BILLING_PHASE_BLOCKED,
		Reason:       ownsandv1.BillingReason_BILLING_REASON_ACCOUNT_REQUIRED,
		BlockedSince: timestamppb.New(billingStart),
		SuspendTime:  timestamppb.New(billingStart.Add(72 * time.Hour)),
	}
}

// signInAs replaces the API key with a stored user token for role.
func (r *runner) signInAs(role string) {
	r.t.Helper()
	if role == "api-key" {
		return
	}
	delete(r.env, ownsand.EnvAPIKey)
	st := credstore.Store{Dir: r.env[EnvConfigDir]}
	if err := st.Save(&credstore.Credentials{RefreshToken: "r", AccessToken: role + "-token", AccessTokenExpiry: time.Now().Add(time.Hour)}); err != nil {
		r.t.Fatal(err)
	}
}

// meterCellGap splits a usage table line into cells. The table pads cells with
// a gap of at least two spaces, and a cell holds single spaces only.
var meterCellGap = regexp.MustCompile(`\s{2,}`)

// meterRowMismatch returns why no single stdout line holds the meter label,
// its quantity and its cost as complete cells, or "" when one does. The usage
// table starts every row with its meter label, so the line whose first cell
// equals the label is the whole row, and its cells must equal the expected
// values exactly.
func meterRowMismatch(stdout, label, quantity, cost string) string {
	want := []string{label, quantity, cost}
	for _, line := range strings.Split(stdout, "\n") {
		cells := meterCellGap.Split(strings.TrimSpace(line), -1)
		if cells[0] != label {
			continue
		}
		if !slices.Equal(cells, want) {
			return "row for meter " + label + " has cells " + strings.Join(cells, " | ") + ", want " + strings.Join(want, " | ") + ": " + line
		}
		return ""
	}
	return "stdout has no row for meter " + label
}

// assertMeterRow fails the test unless one stdout line holds the meter label,
// its quantity and its cost together.
func assertMeterRow(t *testing.T, stdout, label, quantity, cost string) {
	t.Helper()
	if msg := meterRowMismatch(stdout, label, quantity, cost); msg != "" {
		t.Fatalf("%s\nstdout:\n%s", msg, stdout)
	}
}

// TestMeterRowMismatchRejectsSwappedCosts proves the row check fails when two
// meters show each other's cost. A substring check over the whole output
// accepts that output.
func TestMeterRowMismatchRejectsSwappedCosts(t *testing.T) {
	t.Parallel()
	const good = "meter         usage            cost\n" +
		"relay egress  1.50 GiB         $0.14\n" +
		"R2 storage    0.25 GiB-months  $0.0075\n"
	const swapped = "meter         usage            cost\n" +
		"relay egress  1.50 GiB         $0.0075\n" +
		"R2 storage    0.25 GiB-months  $0.14\n"
	if msg := meterRowMismatch(good, "relay egress", "1.50 GiB", "$0.14"); msg != "" {
		t.Fatalf("a correct row failed: %s", msg)
	}
	if msg := meterRowMismatch(good, "R2 storage", "0.25 GiB-months", "$0.0075"); msg != "" {
		t.Fatalf("a correct row failed: %s", msg)
	}
	if meterRowMismatch(swapped, "relay egress", "1.50 GiB", "$0.14") == "" {
		t.Fatal("swapped costs passed the relay egress row check")
	}
	if meterRowMismatch(swapped, "R2 storage", "0.25 GiB-months", "$0.0075") == "" {
		t.Fatal("swapped costs passed the R2 storage row check")
	}
	for _, row := range []struct{ name, line string }{
		{"a longer quantity", "relay egress  11.50 GiB        $0.14"},
		{"a longer unit", "relay egress  1.50 GiB-months  $0.14"},
		{"a different number", "relay egress  1.51 GiB        $0.14"},
		{"a longer cost", "relay egress  1.50 GiB        $0.145"},
		{"an extra cell", "relay egress  1.50 GiB        $0.14  extra"},
		{"a longer label", "relay egress total  1.50 GiB  $0.14"},
	} {
		if meterRowMismatch(row.line+"\n", "relay egress", "1.50 GiB", "$0.14") == "" {
			t.Fatalf("%s passed the relay egress row check", row.name)
		}
	}
	if meterRowMismatch("meter  usage  cost\n", "relay egress", "1.50 GiB", "$0.14") == "" {
		t.Fatal("a missing row passed the row check")
	}
}

// lineMismatch returns why no stdout line equals want, or "" when one does. A
// substring check accepts "balance: $12.350" for "balance: $12.35", so a field
// that must print a complete value is compared as one whole line.
func lineMismatch(stdout, want string) string {
	for _, line := range strings.Split(stdout, "\n") {
		if line == want {
			return ""
		}
	}
	return "stdout has no line equal to " + want
}

// assertLine fails the test unless one stdout line equals want.
func assertLine(t *testing.T, stdout, want string) {
	t.Helper()
	if msg := lineMismatch(stdout, want); msg != "" {
		t.Fatalf("%s\nstdout:\n%s", msg, stdout)
	}
}

// TestLineMismatchRejectsLongerBalance proves the line check fails when the
// balance prints more digits than expected. A substring check over the whole
// output accepts both outputs.
func TestLineMismatchRejectsLongerBalance(t *testing.T) {
	t.Parallel()
	if msg := lineMismatch("billing account: linked\nbalance: $12.35\nmonth start: x\n", "balance: $12.35"); msg != "" {
		t.Fatalf("a correct balance line failed: %s", msg)
	}
	if msg := lineMismatch("balance: -$1.23\n", "balance: -$1.23"); msg != "" {
		t.Fatalf("a correct negative balance line failed: %s", msg)
	}
	if lineMismatch("balance: $12.350\n", "balance: $12.35") == "" {
		t.Fatal("balance: $12.350 passed the balance: $12.35 line check")
	}
	if lineMismatch("balance: -$1.234567\n", "balance: -$1.23") == "" {
		t.Fatal("balance: -$1.234567 passed the balance: -$1.23 line check")
	}
	if lineMismatch("old balance: $12.35\n", "balance: $12.35") == "" {
		t.Fatal("a line with a prefix passed the line check")
	}
	if lineMismatch("status: allowed\n", "balance: $12.35") == "" {
		t.Fatal("a missing balance line passed the line check")
	}
}

func TestBillingStatus(t *testing.T) {
	assertUsageCalls := func(t *testing.T, calls []string, want int) {
		t.Helper()
		count := 0
		for _, call := range calls {
			if call == "GetBillingUsage" {
				count++
			}
		}
		if count != want {
			t.Fatalf("GetBillingUsage calls = %d, want %d (all calls: %v)", count, want, calls)
		}
	}
	for _, role := range []string{"owner", "admin", "member", "api-key"} {
		full := role == "owner" || role == "admin"
		t.Run(role+" linked text", func(t *testing.T) {
			r := newRunner(t)
			r.signInAs(role)
			r.f.billing, r.f.usage = linkedAllowed(), billingUsage()
			r.f.billingAccountID = billingAcctID
			res := r.run("billing", "status", "--no-color")
			if res.code != ExitOK {
				t.Fatalf("%+v", res)
			}
			if strings.Contains(res.stdout, relinkNote) || strings.Contains(res.stderr, relinkNote) {
				t.Fatalf("unexpected relink note: %+v", res)
			}
			for _, want := range []string{"organization: " + r.f.org, "status: allowed"} {
				if !strings.Contains(res.stdout, want) {
					t.Fatalf("stdout misses %q:\n%s", want, res.stdout)
				}
			}
			usageLines := []string{
				"billing account: Acme billing (" + billingAcctID + ")",
				"balance: $12.35",
				"month start: 2026-11-01T00:00:00Z",
			}
			// Each meter row is checked as one line, so a quantity or a cost
			// that sits on the wrong meter's row fails the test.
			meterRows := []struct{ label, quantity, cost string }{
				{"relay egress", "1.50 GiB", "$0.14"},
				{"R2 storage", "0.25 GiB-months", "$0.0075"},
				{"Class A RPCs", "1234 calls", "$0.005553"},
				{"Class B RPCs", "10 calls", "$0.000004"},
			}
			for _, want := range usageLines {
				if full {
					// The balance must be the whole line, so extra digits fail.
					assertLine(t, res.stdout, want)
				} else if strings.Contains(res.stdout, want) {
					t.Fatalf("%s: stdout contains %q, want it absent:\n%s", role, want, res.stdout)
				}
			}
			for _, row := range meterRows {
				if full {
					assertMeterRow(t, res.stdout, row.label, row.quantity, row.cost)
					continue
				}
				for _, absent := range []string{row.label, row.quantity, row.cost} {
					if strings.Contains(res.stdout, absent) {
						t.Fatalf("%s: stdout contains %q, want it absent:\n%s", role, absent, res.stdout)
					}
				}
			}
			if !full && !strings.Contains(res.stdout, "billing account: linked") {
				t.Fatalf("stdout:\n%s", res.stdout)
			}
			calls := strings.Join(r.f.callNames(), ",")
			if role == "api-key" && strings.Contains(calls, "GetBillingUsage") {
				t.Fatalf("an API key must not call GetBillingUsage: %s", calls)
			}
		})
		t.Run(role+" linked json", func(t *testing.T) {
			r := newRunner(t)
			r.signInAs(role)
			r.f.billing, r.f.usage = linkedAllowed(), billingUsage()
			r.f.billingAccountID = billingAcctID
			res := r.run("billing", "status", "--format", "json")
			if res.code != ExitOK {
				t.Fatalf("%+v", res)
			}
			if strings.Contains(res.stderr, relinkNote) {
				t.Fatalf("unexpected relink note: %+v", res)
			}
			wantUsageCalls := 1
			if role == "api-key" {
				wantUsageCalls = 0
			}
			assertUsageCalls(t, r.f.callNames(), wantUsageCalls)
			var out struct {
				Status struct {
					Billing struct {
						Phase  string `json:"phase"`
						Linked bool   `json:"linked"`
					} `json:"billing"`
				} `json:"status"`
				Usage json.RawMessage `json:"usage"`
			}
			if err := json.Unmarshal([]byte(res.stdout), &out); err != nil {
				t.Fatalf("%v: %q", err, res.stdout)
			}
			// Decode the status again as raw fields to tell an absent
			// billing_account_id key from an empty value. Only the linked
			// organization owner receives it.
			var statusFields struct {
				Status map[string]json.RawMessage `json:"status"`
			}
			if err := json.Unmarshal([]byte(res.stdout), &statusFields); err != nil {
				t.Fatalf("%v: %q", err, res.stdout)
			}
			rawID, hasID := statusFields.Status["billing_account_id"]
			if role == "owner" {
				var gotID string
				if !hasID {
					t.Fatalf("owner status misses billing_account_id: %s", res.stdout)
				}
				if err := json.Unmarshal(rawID, &gotID); err != nil || gotID != billingAcctID {
					t.Fatalf("owner status billing_account_id = %s (%v), want %q", rawID, err, billingAcctID)
				}
			} else if hasID {
				t.Fatalf("%s status must not carry billing_account_id, got %s", role, rawID)
			}
			if out.Status.Billing.Phase != "BILLING_PHASE_ALLOWED" || !out.Status.Billing.Linked {
				t.Fatalf("status %+v", out.Status)
			}
			if full {
				var usage struct {
					BillingAccountID string `json:"billing_account_id"`
					Balance          string `json:"balance_usd_micros"`
					MeterUsages      []struct {
						Meter  string `json:"meter"`
						Amount string `json:"amount_usd_micros"`
					} `json:"meter_usages"`
				}
				if err := json.Unmarshal(out.Usage, &usage); err != nil {
					t.Fatalf("invalid usage: %v: %q", err, out.Usage)
				}
				if usage.Balance != "12345678" || usage.BillingAccountID != billingAcctID || len(usage.MeterUsages) != 4 || usage.MeterUsages[3].Amount != "4" {
					t.Fatalf("usage %+v", usage)
				}
			} else if out.Usage != nil {
				t.Fatalf("%s must see the status only, got usage %s", role, out.Usage)
			}
		})
		t.Run(role+" not linked text", func(t *testing.T) {
			r := newRunner(t)
			r.signInAs(role)
			r.f.billing = unlinkedBlocked()
			res := r.run("billing", "status", "--no-color")
			if res.code != ExitOK {
				t.Fatalf("%+v", res)
			}
			for _, want := range []string{
				"status: blocked", "reason: account-required", "billing account: not linked",
				"blocked since: 2026-11-02T03:04:05Z", "suspension time: 2026-11-05T03:04:05Z",
				"organization settings page", "https://accounts.delino.io",
				"https://ownsand.delino.io/orgs/" + r.f.org + "/settings",
			} {
				if !strings.Contains(res.stdout, want) {
					t.Fatalf("stdout misses %q:\n%s", want, res.stdout)
				}
			}
			if strings.Contains(strings.Join(r.f.callNames(), ","), "GetBillingUsage") {
				t.Fatal("an organization without a link must not call GetBillingUsage")
			}
		})
		t.Run(role+" not linked json", func(t *testing.T) {
			r := newRunner(t)
			r.signInAs(role)
			fixture := unlinkedBlocked()
			r.f.billing = fixture
			res := r.run("billing", "status", "--format", "json")
			if res.code != ExitOK {
				t.Fatalf("%+v", res)
			}
			assertUsageCalls(t, r.f.callNames(), 0)
			type billingFields struct {
				Phase        string `json:"phase"`
				Reason       string `json:"reason"`
				Linked       bool   `json:"linked"`
				BlockedSince string `json:"blocked_since"`
				SuspendTime  string `json:"suspend_time"`
			}
			var out struct {
				Status struct {
					Billing billingFields `json:"billing"`
				} `json:"status"`
				Usage json.RawMessage `json:"usage"`
			}
			if err := json.Unmarshal([]byte(res.stdout), &out); err != nil {
				t.Fatalf("%v: %q", err, res.stdout)
			}
			want := billingFields{
				Phase:        fixture.GetPhase().String(),
				Reason:       fixture.GetReason().String(),
				Linked:       fixture.GetLinked(),
				BlockedSince: fixture.GetBlockedSince().AsTime().Format(time.RFC3339Nano),
				SuspendTime:  fixture.GetSuspendTime().AsTime().Format(time.RFC3339Nano),
			}
			if got := out.Status.Billing; got != want {
				t.Fatalf("status.billing = %+v, want %+v", got, want)
			}
			if out.Usage != nil {
				t.Fatalf("an unlinked organization must see the status only, got usage %s", out.Usage)
			}
			for _, want := range []string{
				"organization settings page", "https://accounts.delino.io",
				"https://ownsand.delino.io/orgs/" + r.f.org + "/settings",
			} {
				if !strings.Contains(res.stderr, want) {
					t.Fatalf("the JSON mode note on standard error misses %q: %+v", want, res)
				}
			}
		})
	}
}

func TestBillingStatusSuspended(t *testing.T) {
	r := newRunner(t)
	r.signInAs("owner")
	r.f.billing = &ownsandv1.OrganizationBilling{
		Phase:        ownsandv1.BillingPhase_BILLING_PHASE_SUSPENDED,
		Reason:       ownsandv1.BillingReason_BILLING_REASON_SUSPENDED,
		Linked:       true,
		BlockedSince: timestamppb.New(billingStart),
		SuspendTime:  timestamppb.New(billingStart.Add(72 * time.Hour)),
	}
	u := billingUsage()
	u.BalanceUsdMicros = -1_234_567
	r.f.usage = u
	res := r.run("billing", "status", "--no-color")
	if res.code != ExitOK {
		t.Fatalf("%+v", res)
	}
	for _, want := range []string{"status: suspended", "reason: suspended", "suspended since: 2026-11-05T03:04:05Z", "pauses its running sandboxes automatically, which can still be pending", "exec and file operations are rejected", "https://accounts.delino.io"} {
		if !strings.Contains(res.stdout, want) {
			t.Fatalf("stdout misses %q:\n%s", want, res.stdout)
		}
	}
	// The balance is a whole line, so extra digits fail.
	assertLine(t, res.stdout, "balance: -$1.23")

	// JSON mode keeps stdout machine-readable and carries the note on stderr.
	r.f.billing.Linked = true
	jsonRes := r.run("billing", "status", "--no-color", "--format", "json")
	if jsonRes.code != ExitOK {
		t.Fatalf("%+v", jsonRes)
	}
	for _, want := range []string{"which can still be pending", "exec and file operations are rejected", "https://accounts.delino.io"} {
		if !strings.Contains(jsonRes.stderr, want) {
			t.Fatalf("the JSON mode note on standard error misses %q: %+v", want, jsonRes)
		}
	}
	if strings.Contains(jsonRes.stderr, "are paused") {
		t.Fatalf("the note must not claim completed pauses: %q", jsonRes.stderr)
	}
}

func TestBillingStatusRelink(t *testing.T) {
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			r := newRunner(t)
			r.signInAs("owner")
			r.f.billing = unlinkedBlocked()
			r.f.billing.Linked = true
			r.f.billing.Reason = ownsandv1.BillingReason_BILLING_REASON_BLOCKED
			r.f.billingAccountID = "0192f4b6-0000-7000-8000-0000000000aa"
			r.f.usage = billingUsage()
			r.f.usage.BillingAccountName = "Replacement billing"

			res := r.run("billing", "status", "--no-color", "--format", format)
			if res.code != ExitOK {
				t.Fatalf("%+v", res)
			}
			wantCalls := []string{"GetBillingStatus", "GetBillingUsage"}
			if calls := r.f.callNames(); !slices.Equal(calls, wantCalls) {
				t.Fatalf("calls = %v, want %v", calls, wantCalls)
			}

			if format == "json" {
				var out map[string]json.RawMessage
				if err := json.Unmarshal([]byte(res.stdout), &out); err != nil {
					t.Fatalf("invalid billing result: %v: %q", err, res.stdout)
				}
				if _, ok := out["usage"]; ok {
					t.Fatalf("unexpected usage: %s", res.stdout)
				}
				var status ownsandv1.GetBillingStatusResponse
				if err := protojson.Unmarshal(out["status"], &status); err != nil {
					t.Fatalf("invalid billing status: %v: %s", err, res.stdout)
				}
				want := &ownsandv1.GetBillingStatusResponse{Billing: r.f.billing, BillingAccountId: &r.f.billingAccountID}
				if !proto.Equal(&status, want) || !strings.Contains(res.stderr, relinkNote) {
					t.Fatalf("expected the first status and a relink note on stderr: %+v", res)
				}
				return
			}

			for _, want := range []string{
				"status: blocked", "reason: blocked", "billing account: linked",
				"blocked since: 2026-11-02T03:04:05Z", "suspension time: 2026-11-05T03:04:05Z",
				relinkNote,
			} {
				if !strings.Contains(res.stdout, want) {
					t.Fatalf("stdout misses %q:\n%s", want, res.stdout)
				}
			}
			for _, unexpected := range []string{"Replacement billing", billingAcctID, "balance:", "month start:", "relay egress"} {
				if strings.Contains(res.stdout, unexpected) {
					t.Fatalf("stdout contains %q:\n%s", unexpected, res.stdout)
				}
			}
			if strings.Contains(res.stderr, relinkNote) {
				t.Fatalf("unexpected relink note on stderr: %s", res.stderr)
			}
		})
	}
}

// A command that billing enforcement rejects prints the server message with
// the billing link, exits with the contract status and is not retried.
func TestBillingRejectedCommands(t *testing.T) {
	reasons := []ownsandv1.BillingReason{
		ownsandv1.BillingReason_BILLING_REASON_ACCOUNT_REQUIRED,
		ownsandv1.BillingReason_BILLING_REASON_BLOCKED,
		ownsandv1.BillingReason_BILLING_REASON_SUSPENDED,
	}
	count := func(r *runner, name string) int {
		n := 0
		for _, c := range r.f.callNames() {
			if c == name {
				n++
			}
		}
		return n
	}
	for _, reason := range reasons {
		t.Run(reason.String(), func(t *testing.T) {
			r := newRunner(t)
			r.f.reject = cliBillingErr(reason)
			billingMsg := billingMsgFor(reason)

			res := r.run("sandbox", "create", "--image", "linux", "--idle-ttl", "10m", "--max-ttl", "1h", "--vcpu", "1", "--memory", "512", "--disk", "5")
			if res.code != ExitError || !strings.Contains(res.stderr, "billing: "+billingMsg) || res.stdout != "" {
				t.Fatalf("sandbox create: %+v", res)
			}
			if n := count(r, "CreateSandbox"); n != 1 {
				t.Fatalf("%d CreateSandbox calls, want 1", n)
			}

			res = r.run("sandbox", "exec", r.f.sb, "--", "echo", "hi")
			if res.code != ExitDataPath || !strings.Contains(res.stderr, "data path: billing: "+billingMsg) {
				t.Fatalf("sandbox exec: %+v", res)
			}
			res = r.run("--format", "json", "sandbox", "exec", r.f.sb, "--", "echo", "hi")
			if res.code != ExitDataPath {
				t.Fatalf("sandbox exec json: %+v", res)
			}
			events := decodeExecJSONEvents(t, res.stdout)
			last := events[len(events)-1]
			if last["event"] != "data_path_error" || last["message"] != "billing: "+billingMsg {
				t.Fatalf("sandbox exec json: the final event is %v, want data_path_error with message %q", last, "billing: "+billingMsg)
			}

			res = r.run("file", "read", r.f.sb, "/etc/hosts")
			if res.code != ExitError || !strings.Contains(res.stderr, "billing: "+billingMsg) {
				t.Fatalf("file read: %+v", res)
			}
			// One AuthorizeRelay for each of the three data path commands.
			if n := count(r, "AuthorizeRelay"); n != 3 {
				t.Fatalf("%d AuthorizeRelay calls, want 3 (no retry)", n)
			}
		})
	}
}

func TestBillingErrorTextAddsMissingLink(t *testing.T) {
	err := connect.NewError(connect.CodeResourceExhausted, errors.New("blocked"))
	d, _ := connect.NewErrorDetail(&ownsandv1.ErrorDetail{BillingReason: ownsandv1.BillingReason_BILLING_REASON_BLOCKED})
	err.AddDetail(d)
	if got := describeError(err); got != "billing: blocked; manage billing at https://accounts.delino.io" {
		t.Fatalf("describeError = %q", got)
	}
	capacity := connect.NewError(connect.CodeResourceExhausted, errors.New("agent at capacity"))
	if got := describeError(capacity); got != "resource_exhausted: agent at capacity" {
		t.Fatalf("describeError = %q", got)
	}
}

func TestBillingAmountFormat(t *testing.T) {
	for _, c := range []struct {
		micros int64
		usd    string
		cost   string
	}{
		{0, "$0.00", "$0.00"},
		{1, "$0.00", "$0.000001"},
		{4_999, "$0.00", "$0.004999"},
		{5_000, "$0.01", "$0.005"},
		{7_500, "$0.01", "$0.0075"},
		{9_999, "$0.01", "$0.009999"},
		{10_000, "$0.01", "$0.01"},
		{14_999, "$0.01", "$0.01"},
		{15_000, "$0.02", "$0.02"},
		{12_345_678, "$12.35", "$12.35"},
		{-4_999, "$0.00", "-$0.004999"},
		{-5_000, "-$0.01", "-$0.005"},
		{-1_234_567, "-$1.23", "-$1.23"},
		{9_223_372_036_854_775_807, "$9223372036854.78", "$9223372036854.78"},
	} {
		if got := formatUSD(c.micros); got != c.usd {
			t.Errorf("formatUSD(%d) = %q, want %q", c.micros, got, c.usd)
		}
		if got := formatUsageCost(c.micros); got != c.cost {
			t.Errorf("formatUsageCost(%d) = %q, want %q", c.micros, got, c.cost)
		}
	}
	if got := formatDecimal(big.NewRat(1, 1<<40), true); got != "0.00" {
		t.Errorf("a tiny quantity = %q", got)
	}
}

// TestBillingFixtureRejectsUnrecognizedCredentials proves that the fake
// accepts only recognized credentials, so an API-key case cannot pass when
// the CLI omits the Authorization header.
func TestBillingFixtureRejectsUnrecognizedCredentials(t *testing.T) {
	r := newRunner(t)
	r.f.billing, r.f.usage = linkedAllowed(), billingUsage()
	client := ownsandv1connect.NewBillingServiceClient(r.f.srv.Client(), r.f.srv.URL)
	for _, auth := range []string{"", "Bearer unknown-token", fixtureAPIKey /* no Bearer scheme */} {
		name := auth
		if name == "" {
			name = "missing header"
		}
		t.Run(name, func(t *testing.T) {
			statusReq := connect.NewRequest(&ownsandv1.GetBillingStatusRequest{OrganizationId: r.f.org})
			usageReq := connect.NewRequest(&ownsandv1.GetBillingUsageRequest{OrganizationId: r.f.org})
			if auth != "" {
				statusReq.Header().Set("Authorization", auth)
				usageReq.Header().Set("Authorization", auth)
			}
			_, statusErr := client.GetBillingStatus(context.Background(), statusReq)
			_, usageErr := client.GetBillingUsage(context.Background(), usageReq)
			for rpc, err := range map[string]error{"status": statusErr, "usage": usageErr} {
				if got := connect.CodeOf(err); got != connect.CodeUnauthenticated {
					t.Fatalf("%s code = %v (%v), want unauthenticated", rpc, got, err)
				}
			}
		})
	}
}
