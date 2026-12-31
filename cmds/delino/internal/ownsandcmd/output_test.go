// SPDX-License-Identifier: Apache-2.0

package ownsandcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/delino/internal/term"
	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// hasRecordLine reports whether out holds want as one complete line, so a
// line with an extra prefix or suffix does not match.
func hasRecordLine(out, want string) bool {
	return slices.Contains(strings.Split(out, "\n"), want)
}

// TestPrintFieldsIntegersUseDecimalForm checks that text mode prints every
// integer in full decimal form. A float64 would print 1e+06 from one million
// upward.
func TestPrintFieldsIntegersUseDecimalForm(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		msg  proto.Message
		want []string
	}{
		{"below one million", &ownsandv1.Resources{VcpuCount: 999999}, []string{"vcpu_count: 999999"}},
		{"one million", &ownsandv1.Resources{VcpuCount: 1000000}, []string{"vcpu_count: 1000000"}},
		{"negative million", &ownsandv1.Resources{VcpuCount: -1000000}, []string{"vcpu_count: -1000000"}},
		{"int32 minimum", &ownsandv1.Resources{VcpuCount: -2147483648}, []string{"vcpu_count: -2147483648"}},
		{"int32 maximum", &ownsandv1.Resources{VcpuCount: 2147483647}, []string{"vcpu_count: 2147483647"}},
		{
			"int64 stays exact",
			&ownsandv1.Resources{VcpuCount: 3, MemoryMib: 9007199254740993, DiskGib: 12},
			[]string{"vcpu_count: 3", "memory_mib: 9007199254740993", "disk_gib: 12"},
		},
		{
			"nested fields",
			&ownsandv1.Device{Limits: &ownsandv1.DeviceLimits{VcpuCount: 2147483647, VcpuOvercommitPercent: 100}, EffectiveVcpuLimitCount: 2147483648},
			[]string{"effective_vcpu_limit_count: 2147483648", "limits.vcpu_count: 2147483647", "limits.vcpu_overcommit_percent: 100"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			a := &app{}
			if err := a.printFields(&out, tc.msg); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(out.String(), "e+") {
				t.Fatalf("exponent form in:\n%s", out.String())
			}
			for _, want := range tc.want {
				if !hasRecordLine(out.String(), want) {
					t.Errorf("output misses the line %q:\n%s", want, out.String())
				}
			}
		})
	}
}

func TestPrintFieldsSortsKeys(t *testing.T) {
	t.Parallel()
	msg := &ownsandv1.Device{
		DeviceId: "d",
		Limits:   &ownsandv1.DeviceLimits{VcpuCount: 1000000, VcpuOvercommitPercent: 100},
	}
	const want = "device_id: d\n" +
		"limits.vcpu_count: 1000000\n" +
		"limits.vcpu_overcommit_percent: 100\n"
	var out bytes.Buffer
	a := &app{color: false}
	if err := a.printFields(&out, msg); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != want {
		t.Fatalf("printFields() = %q, want %q", got, want)
	}
}

// failingWriter accepts failAfter writes and then fails every write with err.
// A negative failAfter never fails.
type failingWriter struct {
	failAfter int
	err       error
	writes    int
	buf       bytes.Buffer
}

func (w *failingWriter) Write(p []byte) (int, error) {
	if w.failAfter >= 0 && w.writes >= w.failAfter {
		return 0, w.err
	}
	w.writes++
	return w.buf.Write(p)
}

// firstWriteFails fails its first write and records every later one.
type firstWriteFails struct {
	err    error
	failed bool
	buf    bytes.Buffer
}

func (w *firstWriteFails) Write(p []byte) (int, error) {
	if !w.failed {
		w.failed = true
		return 0, w.err
	}
	return w.buf.Write(p)
}

var errDiskFull = errors.New("write failed: no space left on device")

// TestTextResultWriteErrorExitsWithError checks that a text-mode command exits
// with 1 and the writer error on standard error when standard output rejects
// the result, as it does in JSON mode.
func TestTextResultWriteErrorExitsWithError(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		setup func(r *runner)
		args  []string
	}{
		{"get", nil, []string{"device", "get", "DEVICE"}},
		{"sandbox get", nil, []string{"sandbox", "get", "SANDBOX"}},
		{"list", nil, []string{"api-key", "list"}},
		{"sandbox list", nil, []string{"sandbox", "list"}},
		{"billing status with API key", func(r *runner) { r.f.billing = linkedAllowed() }, []string{"billing", "status"}},
		{"billing status without usage", func(r *runner) { r.f.billing = unlinkedBlocked() }, []string{"billing", "status"}},
	} {
		for _, mode := range []string{"text", "json"} {
			t.Run(tc.name+" "+mode, func(t *testing.T) {
				r := newRunner(t)
				if tc.setup != nil {
					tc.setup(r)
				}
				args := []string{"--output", mode}
				for _, a := range tc.args {
					a = strings.ReplaceAll(a, "DEVICE", r.f.dev)
					args = append(args, strings.ReplaceAll(a, "SANDBOX", r.f.sb))
				}
				var stderr bytes.Buffer
				stdout := &failingWriter{failAfter: 0, err: errDiskFull}
				if code := r.runWriters(stdout, &stderr, args...); code != ExitError {
					t.Fatalf("exit %d, want %d (stderr %q)", code, ExitError, stderr.String())
				}
				if !strings.Contains(stderr.String(), errDiskFull.Error()) {
					t.Fatalf("stderr misses the writer error: %q", stderr.String())
				}
				if strings.Contains(stderr.String(), "More results") {
					t.Fatalf("the next page hint follows a failed result: %q", stderr.String())
				}
			})
		}
	}
}

type confirmationTransport func(*http.Request) (*http.Response, error)

func (f confirmationTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestMutationConfirmation(t *testing.T) {
	t.Parallel()
	const org = "018f8f11-2222-7333-8444-555555555555"
	const resource = "018f8f11-2222-7333-8444-666666666666"

	for _, command := range []struct {
		args         []string
		procedure    string
		confirmation string
		// wantBody is a value that the request body must carry unchanged.
		wantBody string
	}{
		{[]string{"snapshot", "delete", resource}, ownsandv1connect.SnapshotServiceDeleteSnapshotProcedure, "Deleted snapshot " + resource + ".\n", resource},
		{[]string{"pool", "delete", resource}, ownsandv1connect.WarmPoolServiceDeleteWarmPoolProcedure, "Deleted warm pool " + resource + ".\n", resource},
		{[]string{"template", "delete", resource}, ownsandv1connect.SnapshotServiceDeleteTemplateProcedure, "Deleted template " + resource + ".\n", resource},
	} {
		writeDiagnostic := "error: " + errDiskFull.Error() + "\n"
		shortDiagnostic := "error: " + io.ErrShortWrite.Error() + "\n"
		const rpcDiagnostic = "error: permission_denied: fixture rejection\n"
		for _, scenario := range []struct {
			name, format          string
			stderrFailures        int
			failStdout, rejectRPC bool
			// shortConfirmation makes the first stderr write accept all but its last
			// byte with a nil error, as an io.Writer must not.
			shortConfirmation bool
			wantCode          int
			wantStdout        string
			wantStderrWrites  []string
		}{
			{"text success", "text", 0, false, false, false, ExitOK, "", []string{command.confirmation}},
			{"text confirmation write error", "text", 1, false, false, false, ExitError, "", []string{command.confirmation, writeDiagnostic}},
			{"text stderr unavailable", "text", 2, false, false, false, ExitError, "", []string{command.confirmation, writeDiagnostic}},
			{"text confirmation short write", "text", 0, false, false, true, ExitError, "", []string{command.confirmation, shortDiagnostic}},
			{"JSON success", "json", 0, false, false, false, ExitOK, "{}\n", nil},
			{"JSON stdout write error", "json", 0, true, false, false, ExitError, "", []string{writeDiagnostic}},
			{"RPC rejected", "text", 0, false, true, false, ExitError, "", []string{rpcDiagnostic}},
		} {
			name := strings.Join(command.args[:2], " ")
			if strings.Contains(command.wantBody, "\n") {
				name += " with a line feed in the ID"
			}
			t.Run(name+"/"+scenario.name, func(t *testing.T) {
				var requests, stderrWrites []string
				var bodies [][]byte
				transport := confirmationTransport(func(req *http.Request) (*http.Response, error) {
					body, err := io.ReadAll(req.Body)
					req.Body.Close()
					if err != nil {
						return nil, err
					}
					bodies = append(bodies, body)
					requests = append(requests, req.Method+" "+req.URL.Path)
					if scenario.rejectRPC {
						return &http.Response{
							StatusCode: http.StatusForbidden,
							Header:     http.Header{"Content-Type": {"application/json"}},
							Body:       io.NopCloser(strings.NewReader(`{"code":"permission_denied","message":"fixture rejection"}`)),
						}, nil
					}
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"application/proto"}},
						Body:       http.NoBody,
					}, nil
				})
				stderr := outputWriterFunc(func(p []byte) (int, error) {
					stderrWrites = append(stderrWrites, string(p))
					if len(requests) != 1 {
						t.Errorf("stderr write followed %d RPCs, want 1", len(requests))
					}
					if len(stderrWrites) <= scenario.stderrFailures {
						return 0, errDiskFull
					}
					if scenario.shortConfirmation && len(stderrWrites) == 1 {
						return len(p) - 1, nil
					}
					return len(p), nil
				})
				var stdout bytes.Buffer
				var stdoutWriter io.Writer = &stdout
				if scenario.failStdout {
					stdoutWriter = &failingWriter{failAfter: 0, err: errDiskFull}
				}
				args := append([]string{"--api-url", "https://fixture.invalid", "--org", org, "--no-color", "--output", scenario.format}, command.args...)
				code := Run(context.Background(), Env{
					Args:       args,
					Stdout:     stdoutWriter,
					Stderr:     stderr,
					HTTPClient: &http.Client{Transport: transport},
					LookupEnv: func(key string) (string, bool) {
						if key == ownsand.EnvAPIKey {
							return "osk_fixture", true
						}
						return "", false
					},
				})
				if code != scenario.wantCode || stdout.String() != scenario.wantStdout || !slices.Equal(stderrWrites, scenario.wantStderrWrites) {
					t.Errorf("exit %d, stdout %q, stderr writes %q, want exit %d, stdout %q, stderr writes %q",
						code, stdout.String(), stderrWrites, scenario.wantCode, scenario.wantStdout, scenario.wantStderrWrites)
				}
				if want := []string{"POST " + command.procedure}; !slices.Equal(requests, want) {
					t.Errorf("requests = %v, want %v", requests, want)
				}
				if len(bodies) != 1 || !bytes.Contains(bodies[0], []byte(command.wantBody)) {
					t.Errorf("request bodies = %q, want one that carries %q unchanged", bodies, command.wantBody)
				}
			})
		}
	}
}

type billingWriteFailure struct {
	marker   string
	short    bool // accept all but the last byte of the marked write, with a nil error
	accepted bytes.Buffer
	rejected string
}

func (w *billingWriteFailure) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(w.marker)) {
		w.rejected = string(p)
		if w.short {
			return len(p) - 1, nil
		}
		return 0, errDiskFull
	}
	return w.accepted.Write(p)
}

func runOwnerBillingStatus(t *testing.T, stdout io.Writer, suspended bool, format string) (int, string) {
	t.Helper()
	r := newRunner(t)
	r.signInAs("owner")
	r.f.billing, r.f.usage = linkedAllowed(), billingUsage()
	if suspended {
		// Keep the block and suspension times from the unlinked fixture.
		r.f.billing = unlinkedBlocked()
		r.f.billing.Linked = true
		r.f.billing.Phase = ownsandv1.BillingPhase_BILLING_PHASE_SUSPENDED
		r.f.billing.Reason = ownsandv1.BillingReason_BILLING_REASON_SUSPENDED
		r.f.usage.BalanceUsdMicros = -1_234_567
	}
	var stderr bytes.Buffer
	code := r.runWriters(stdout, &stderr, "billing", "status", "--no-color", "--output", format)
	// Both fake handlers reject requests for any other organization.
	if calls, want := r.f.callNames(), []string{"GetBillingStatus", "GetBillingUsage"}; !slices.Equal(calls, want) {
		t.Fatalf("RPCs = %v, want %v (stderr %q)", calls, want, stderr.String())
	}
	return code, stderr.String()
}

func TestBillingStatusUsageTextWriteErrors(t *testing.T) {
	t.Parallel()
	const freshness = "Usage from the last 5 to 10 minutes may not be included yet."
	for _, tc := range []struct {
		name, marker, preceding string
		suspended               bool
	}{
		{name: "text field", marker: "billing account:", preceding: "status:"},
		{name: "usage table", marker: "relay egress", preceding: "month start:"},
		{name: "freshness note", marker: freshness, preceding: "Class B RPCs"},
		{name: "suspension note", marker: "A pause can still be pending", preceding: freshness, suspended: true},
	} {
		// A short write with a nil error is a failed write too: the command
		// reports io.ErrShortWrite and writes nothing after it.
		for _, short := range []bool{false, true} {
			wantErr := errDiskFull
			name := tc.name
			if short {
				wantErr = io.ErrShortWrite
				name += " short write"
			}
			t.Run(name, func(t *testing.T) {
				var control bytes.Buffer
				if code, stderr := runOwnerBillingStatus(t, &control, tc.suspended, "text"); code != ExitOK || stderr != "" {
					t.Fatalf("control exit = %d, stderr = %q", code, stderr)
				}
				stdout := &billingWriteFailure{marker: tc.marker, short: short}
				code, stderr := runOwnerBillingStatus(t, stdout, tc.suspended, "text")
				// Each run gets a new organization ID. Compare the rest of the output.
				_, controlBody, _ := strings.Cut(control.String(), "\n")
				_, acceptedBody, _ := strings.Cut(stdout.accepted.String(), "\n")
				if !strings.Contains(acceptedBody, tc.preceding) || !strings.Contains(stdout.rejected, tc.marker) ||
					!strings.HasPrefix(controlBody, acceptedBody+stdout.rejected) {
					t.Fatalf("want accepted %q before rejected %q, matching the control\naccepted: %q\nrejected: %q\ncontrol: %q",
						tc.preceding, tc.marker, stdout.accepted.String(), stdout.rejected, control.String())
				}
				if code != ExitError || !strings.Contains(stderr, wantErr.Error()) {
					t.Fatalf("exit = %d, want %d with %q on stderr; got %q", code, ExitError, wantErr, stderr)
				}
			})
		}
	}
}

func TestBillingStatusUsageJSONWriteError(t *testing.T) {
	t.Parallel()
	var control bytes.Buffer
	if code, stderr := runOwnerBillingStatus(t, &control, false, "json"); code != ExitOK || stderr != "" {
		t.Fatalf("control exit = %d, stderr = %q", code, stderr)
	}
	var out struct {
		Usage json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal(control.Bytes(), &out); err != nil {
		t.Fatalf("decode billing result: %v", err)
	}
	var usage ownsandv1.GetBillingUsageResponse
	if err := protojson.Unmarshal(out.Usage, &usage); err != nil || !proto.Equal(&usage, billingUsage()) {
		t.Fatalf("want the fixture usage and its meters, got %s (decode error: %v)", out.Usage, err)
	}
	for _, short := range []bool{false, true} {
		wantErr := errDiskFull
		if short {
			wantErr = io.ErrShortWrite
		}
		stdout := &billingWriteFailure{marker: `"meter_usages"`, short: short}
		code, stderr := runOwnerBillingStatus(t, stdout, false, "json")
		if stdout.accepted.Len() != 0 || stdout.rejected != control.String() {
			t.Fatalf("short %v: want the first write of the usage-bearing JSON rejected, got accepted %q, rejected %q", short, stdout.accepted.String(), stdout.rejected)
		}
		if code != ExitError || !strings.Contains(stderr, wantErr.Error()) {
			t.Fatalf("short %v: exit = %d, want %d with %q on stderr; got %q", short, code, ExitError, wantErr, stderr)
		}
	}
}

// TestTextListKeepsNextPageHint checks that a successful list prints the table
// on standard output and the next page hint on standard error.
func TestTextListKeepsNextPageHint(t *testing.T) {
	t.Parallel()
	r := newRunner(t)
	res := r.run("api-key", "list", "--no-color")
	if res.code != ExitOK {
		t.Fatalf("%+v", res)
	}
	if !strings.HasPrefix(res.stdout, "ID") || !strings.Contains(res.stdout, "ci") || strings.Contains(res.stdout, "More results") {
		t.Fatalf("stdout:\n%s", res.stdout)
	}
	if res.stderr != "More results: pass --page-token next\n" {
		t.Fatalf("stderr %q", res.stderr)
	}
}

func TestTextListEscapesNextPageToken(t *testing.T) {
	t.Parallel()
	const token = "next\x1b\x07\n\r\t\x7f\u0085\u202e\U000e0001"
	const escaped = `next\x1b\x07\n\r\t\x7f\x85\u202e\U000e0001`
	r := newRunner(t)
	r.f.nextPageToken = token

	text := r.run("sandbox", "list", "--no-color")
	if text.code != ExitOK {
		t.Fatalf("%+v", text)
	}
	assertNoControlBytes(t, text.stderr)
	if want := "More results: pass --page-token " + escaped + "\n"; text.stderr != want {
		t.Errorf("stderr = %q, want %q", text.stderr, want)
	}

	jsonResult := r.run("sandbox", "list", "--output", "json")
	if jsonResult.code != ExitOK || jsonResult.stderr != "" {
		t.Fatalf("%+v", jsonResult)
	}
	var decoded ownsandv1.ListSandboxesResponse
	if err := protojson.Unmarshal([]byte(jsonResult.stdout), &decoded); err != nil {
		t.Fatal(err)
	}
	if got := decoded.GetNextPageToken(); got != token {
		t.Errorf("next_page_token = %q, want %q", got, token)
	}
}

func TestTextListNextPageHintWriteErrorExitsWithError(t *testing.T) {
	t.Parallel()
	r := newRunner(t)
	var stdout bytes.Buffer
	stderr := &failingWriter{err: errDiskFull}
	if code := r.runWriters(&stdout, stderr, "api-key", "list", "--no-color"); code != ExitError {
		t.Errorf("exit %d, want %d", code, ExitError)
	}
	if table := stdout.String(); !strings.HasPrefix(table, "ID") || !strings.Contains(table, "ci") {
		t.Errorf("stdout misses the API key table: %q", table)
	}
}

func TestTextListShortWriteSuppressesNextPageHint(t *testing.T) {
	t.Parallel()
	r := newRunner(t)
	stdout := outputWriterFunc(func(p []byte) (int, error) { return len(p) - 1, nil })
	var stderr bytes.Buffer
	if code := r.runWriters(stdout, &stderr, "api-key", "list", "--no-color"); code != ExitError {
		t.Errorf("exit %d, want %d", code, ExitError)
	}
	if got := stderr.String(); !strings.Contains(got, io.ErrShortWrite.Error()) || strings.Contains(got, "More results") {
		t.Errorf("stderr %q, want the short write error only", got)
	}
}

func TestPrintTableReturnsEveryWriteError(t *testing.T) {
	t.Parallel()
	headers := []string{"ID", "NAME"}
	rows := [][]string{{"1", "one"}, {"only one cell"}, {"2", "two"}, {"3", "three"}}
	a := &app{}
	ok := &failingWriter{failAfter: -1}
	if err := a.printTable(ok, headers, rows); err != nil {
		t.Fatal(err)
	}
	for n := 0; n < ok.writes; n++ {
		w := &failingWriter{failAfter: n, err: errDiskFull}
		if err := a.printTable(w, headers, rows); !errors.Is(err, errDiskFull) {
			t.Errorf("fail at write %d: err %v, want %v", n+1, err, errDiskFull)
		}
	}
	for _, tc := range []struct {
		name string
		err  error
		want error
	}{
		{"short write", nil, io.ErrShortWrite},
		{"short write with error", errDiskFull, errDiskFull},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writes := 0
			w := outputWriterFunc(func(p []byte) (int, error) {
				writes++
				if writes == 1 {
					return len(p) - 1, tc.err
				}
				return 0, errors.New("unexpected later write")
			})
			if err := a.printTable(w, headers, rows); !errors.Is(err, tc.want) || writes != 1 {
				t.Errorf("printTable made %d writes and returned %v, want 1 write and %v", writes, err, tc.want)
			}
		})
	}
}

func TestPrintTableAlignment(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		headers []string
		rows    [][]string
		want    string
	}{
		{
			name:    "wide and combining characters",
			headers: []string{"NAME", "ROLE"},
			rows:    [][]string{{"abcd", "owner"}, {"漢字", "owner"}, {"a\u0301bcd", "owner"}, {"ＡＢ", "owner"}},
			want:    "NAME  ROLE\nabcd  owner\n漢字  owner\na\u0301bcd  owner\nＡＢ  owner\n",
		},
		{
			name:    "emoji sequences",
			headers: []string{"NAME", "ROLE"},
			rows:    [][]string{{"👍🏽", "owner"}, {"漢字", "owner"}, {"✈️", "owner"}, {"abcd", "owner"}},
			want:    "NAME  ROLE\n👍🏽    owner\n漢字  owner\n✈️    owner\nabcd  owner\n",
		},
		{
			// The table measures the escaped text, so a joiner in a supplied cell
			// shows as the six visible characters \u200d, not as a zero-width joiner.
			name:    "zero width joiner in supplied text",
			headers: []string{"NAME", "ROLE"},
			rows:    [][]string{{"👨\u200d👩\u200d👧", "owner"}, {"abcd", "owner"}},
			want:    "NAME" + strings.Repeat(" ", 16) + "ROLE\n👨\\u200d👩\\u200d👧  owner\nabcd" + strings.Repeat(" ", 16) + "owner\n",
		},
		{
			// The qualified trade mark sign takes two cells, the plain sign one.
			name:    "qualified and plain trade mark sign",
			headers: []string{"NAME", "ROLE"},
			rows:    [][]string{{"\u2122\ufe0f", "owner"}, {"\u2122", "owner"}, {"漢字", "owner"}, {"abcd", "owner"}},
			want:    "NAME  ROLE\n\u2122\ufe0f    owner\n\u2122     owner\n漢字  owner\nabcd  owner\n",
		},
		{
			// The qualified circled M takes two cells, the plain one one cell.
			name:    "qualified and plain circled m",
			headers: []string{"NAME", "ROLE"},
			rows:    [][]string{{"\u24c2\ufe0f", "owner"}, {"\u24c2", "owner"}, {"ab", "owner"}},
			want:    "NAME  ROLE\n\u24c2\ufe0f    owner\n\u24c2     owner\nab    owner\n",
		},
		{
			// Geometric shapes and similar bases take two cells with U+FE0F.
			name:    "qualified play button",
			headers: []string{"NAME", "ROLE"},
			rows:    [][]string{{"\u25b6\ufe0f", "owner"}, {"\u2708\ufe0f", "owner"}, {"\u25b6", "owner"}, {"abcd", "owner"}},
			want:    "NAME  ROLE\n\u25b6\ufe0f    owner\n\u2708\ufe0f    owner\n\u25b6     owner\nabcd  owner\n",
		},
		{
			name:    "keycaps",
			headers: []string{"NAME", "ROLE"},
			rows:    [][]string{{"1\ufe0f\u20e3", "owner"}, {"ab", "owner"}, {"#\ufe0f\u20e3", "owner"}, {"1", "owner"}},
			want:    "NAME  ROLE\n1\ufe0f\u20e3    owner\nab    owner\n#\ufe0f\u20e3    owner\n1     owner\n",
		},
		{
			// A decomposed Hangul syllable (leading, vowel and trailing jamo)
			// takes the two cells of its precomposed form.
			name:    "precomposed and decomposed Hangul",
			headers: []string{"NAME", "ROLE"},
			rows:    [][]string{{"\ud55c\uae00", "owner"}, {"\u1112\u1161\u11ab\u1100\u1173\u11af", "owner"}, {"abcd", "owner"}},
			want:    "NAME  ROLE\n\ud55c\uae00  owner\n\u1112\u1161\u11ab\u1100\u1173\u11af  owner\nabcd  owner\n",
		},
		{
			// Lone vowel and trailing jamo with no leading jamo or syllable
			// before them take one cell each, so the next column lines up.
			name:    "lone Hangul vowel and trailing jamo",
			headers: []string{"NAME", "ROLE"},
			rows:    [][]string{{"\u1161\u11a8", "owner"}, {"ab", "owner"}},
			want:    "NAME  ROLE\n\u1161\u11a8    owner\nab    owner\n",
		},
		{
			name:    "ragged ASCII rows",
			headers: []string{"ID", "NAME", "ROLE"},
			rows:    [][]string{{"1", "one", "owner"}, {"22", "two"}, {"333", "three", "admin"}, {"solo"}, {"4444", "four", ""}},
			want:    "ID   NAME  ROLE\n1    one   owner\n22   two\n333  three  admin\nsolo\n4444  four  \n",
		},
		{
			name:    "escaped headers and rows",
			headers: []string{"A\tB", "STATUS"},
			rows:    [][]string{{"漢\n字", "first"}, {"e\u0301", "second"}},
			want:    "A\\tB    STATUS\n漢\\n字  first\ne\u0301       second\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			a := &app{}
			if err := a.printTable(&out, tc.headers, tc.rows); err != nil {
				t.Fatal(err)
			}
			if got := out.String(); got != tc.want {
				t.Errorf("table = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestDisplayWidth checks the two-cell emoji model of displayWidth.
func TestDisplayWidth(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		in   string
		want int
	}{
		{"ASCII", "abcd", 4},
		{"CJK", "漢字", 4},
		{"fullwidth", "ＡＢ", 4},
		{"combining mark", "a\u0301bcd", 4},
		{"emoji with skin tone modifier", "👍🏽", 2},
		{"narrow emoji with modifier", "☝🏽", 2},
		{"emoji with presentation selector", "✈️", 2},
		{"narrow symbol without selector", "✈", 1},
		{"ASCII with selector stays narrow", "a\ufe0f", 1},
		{"ZWJ family", "👨\u200d👩\u200d👧", 2},
		{"ZWJ with narrow joined symbol", "🏳️\u200d🌈", 2},
		{"flag", "🇰🇷", 2},
		{"two flags", "🇰🇷🇯🇵", 4},
		{"lone regional indicator", "🇰", 2},
		{"lone ZWJ", "a\u200db", 2},
		{"emoji then text", "👍🏽ab", 4},
		{"keycap digit", "1\ufe0f\u20e3", 2},
		{"keycap zero", "0\ufe0f\u20e3", 2},
		{"keycap number sign", "#\ufe0f\u20e3", 2},
		{"keycap asterisk", "*\ufe0f\u20e3", 2},
		{"keycap then text", "1\ufe0f\u20e3ab", 4},
		{"two keycaps", "1\ufe0f\u20e32\ufe0f\u20e3", 4},
		{"qualified trade mark sign", "\u2122\ufe0f", 2},
		{"plain trade mark sign", "\u2122", 1},
		{"qualified copyright sign", "\u00a9\ufe0f", 2},
		{"qualified registered sign", "\u00ae\ufe0f", 2},
		{"qualified trade mark sign then text", "\u2122\ufe0fab", 4},
		{"qualified circled m", "\u24c2\ufe0f", 2},
		{"plain circled m", "\u24c2", 1},
		{"qualified play button", "\u25b6\ufe0f", 2},
		{"qualified reverse button", "\u25c0\ufe0f", 2},
		{"qualified small square", "\u25aa\ufe0f", 2},
		{"qualified medium square", "\u25fb\ufe0f", 2},
		{"qualified curving arrow", "\u2934\ufe0f", 2},
		{"qualified A button blood type", "\U0001f170\ufe0f", 2},
		{"plain play button", "\u25b6", 1},
		{"qualified play button then text", "\u25b6\ufe0fab", 4},
		{"selector after text does not widen play button", "\u25b6a\ufe0f", 2},
		{"play button with modifier keeps both widths", "\u25b6\U0001f3fd", 3},
		{"qualified circled m then text", "\u24c2\ufe0fab", 4},
		{"plain digit", "1", 1},
		{"plain digits", "123", 3},
		{"unqualified keycap", "1\u20e3", 1},
		{"digit with selector stays narrow", "1\ufe0f", 1},
		{"letter keycap lookalike stays narrow", "a\ufe0f\u20e3", 1},
		{"keycap needs adjacent selector", "1a\ufe0f\u20e3", 2},
		{"precomposed Hangul", "\ud55c", 2},
		{"precomposed Hangul with trailing", "\uac01", 2},
		{"decomposed Hangul without trailing", "\u1112\u1161", 2},
		{"decomposed Hangul with trailing", "\u1100\u1161\u11a8", 2},
		{"precomposed Hangul with trailing jamo", "\uac01\u11a8", 2},
		{"decomposed Hangul two syllables", "\u1112\u1161\u11ab\u1100\u1173\u11af", 4},
		{"extended jamo continuation", "\u1100\ud7cb", 2},
		{"extended leading jamo", "\ua960\u1161", 2},
		{"lone vowel jamo", "\u1161", 1},
		{"lone trailing jamo", "\u11a8", 1},
		{"vowel jamo after ASCII", "a\u1161", 2},
		{"lone vowel then trailing jamo", "\u1161\u11a8", 2},
		{"two lone trailing jamo", "\u11a8\u11a8", 2},
		{"two lone vowel jamo", "\u1161\u1161", 2},
		{"two lone extended jamo", "\ud7b0\ud7b1", 2},
		{"trailing jamo after ASCII", "a\u1161\u11a8", 3},
		{"combining mark keeps Hangul open", "\u1100\u0301\u1161", 2},
		{"jamo after emoji is not continuation", "\U0001f44d\u1161", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := displayWidth(tc.in); got != tc.want {
				t.Errorf("displayWidth(%q) = %d, want %d", tc.in, got, tc.want)
			}
		})
	}
}

// TestDisplayWidthWidensEveryVariationBase checks that every character with a
// registered emoji variation sequence takes two cells with U+FE0F.
func TestDisplayWidthWidensEveryVariationBase(t *testing.T) {
	t.Parallel()
	count := 0
	for r := rune(0); r <= utf8.MaxRune; r++ {
		if !term.IsEmojiVariationBase(r) {
			continue
		}
		count++
		if got := displayWidth(string(r) + "\ufe0f"); got != 2 {
			t.Errorf("displayWidth(%U U+FE0F) = %d, want 2", r, got)
		}
	}
	if count == 0 {
		t.Fatal("no emoji variation base")
	}
}

// TestPrintFieldsReturnsWriteError checks the error of a record write.
func TestPrintFieldsReturnsWriteError(t *testing.T) {
	t.Parallel()
	a := &app{}
	w := &failingWriter{failAfter: 1, err: errDiskFull}
	if err := a.printFields(w, &ownsandv1.Resources{VcpuCount: 1, MemoryMib: 2, DiskGib: 3}); !errors.Is(err, errDiskFull) {
		t.Fatalf("err %v", err)
	}
	if got := w.buf.String(); got != "disk_gib: 3\n" {
		t.Fatalf("output %q", got)
	}
}

// TestRecordShortWriteFailsCommand checks that a command that prints one
// record exits with status 1 and reports a short write in both formats, and
// that an explicit write error stays visible.
func TestRecordShortWriteFailsCommand(t *testing.T) {
	t.Parallel()
	for _, format := range []string{"text", "json"} {
		for _, short := range []bool{true, false} {
			wantErr := errDiskFull
			if short {
				wantErr = io.ErrShortWrite
			}
			t.Run(format+fmt.Sprintf(" short %v", short), func(t *testing.T) {
				r := newRunner(t)
				writes := 0
				stdout := outputWriterFunc(func(p []byte) (int, error) {
					writes++
					if writes > 1 {
						return 0, errors.New("unexpected later write")
					}
					if short {
						return len(p) - 1, nil
					}
					return 0, errDiskFull
				})
				var stderr bytes.Buffer
				if code := r.runWriters(stdout, &stderr, "org", "get", "--no-color", "--output", format); code != ExitError || !strings.Contains(stderr.String(), wantErr.Error()) {
					t.Fatalf("exit %d, stderr %q, want %d with %q", code, stderr.String(), ExitError, wantErr)
				}
			})
		}
	}
}

// TestPrintSecretWritesSecretWhenStderrFails checks that the one-time secret
// still reaches standard output when the fields on standard error fail, and
// that the failure is still reported.
func TestPrintSecretWritesSecretWhenStderrFails(t *testing.T) {
	t.Parallel()
	meta := &ownsandv1.ApiKey{ApiKeyId: "id", Name: "ci"}
	for _, failAfter := range []int{0, 1} { // the first field write fails, or a later write fails
		var out bytes.Buffer
		a := &app{env: Env{Stdout: &out, Stderr: &failingWriter{failAfter: failAfter, err: errDiskFull}}}
		err := a.printSecret(meta, "api_key_secret", "osk_secret")
		if !errors.Is(err, errDiskFull) {
			t.Errorf("failAfter %d: err %v", failAfter, err)
		}
		if out.String() != "osk_secret\n" {
			t.Errorf("failAfter %d: stdout %q", failAfter, out.String())
		}
	}
	// A failing standard output is reported, and the fields stay on standard error.
	var errb bytes.Buffer
	a := &app{env: Env{Stdout: &failingWriter{failAfter: 0, err: errDiskFull}, Stderr: &errb}}
	if err := a.printSecret(meta, "api_key_secret", "osk_secret"); !errors.Is(err, errDiskFull) {
		t.Errorf("stdout failure: err %v", err)
	}
	if !strings.Contains(errb.String(), "name: ci") || strings.Contains(errb.String(), "osk_secret") {
		t.Errorf("stderr %q", errb.String())
	}
}

// gatedStderr is a standard error writer that blocks every write until the
// test releases the gate, like a pipe whose reader has stopped reading.
type gatedStderr struct {
	gate    chan struct{}
	entered chan struct{} // closed when the first write starts
	once    sync.Once
	mu      sync.Mutex
	buf     bytes.Buffer
}

func newGatedStderr() *gatedStderr {
	return &gatedStderr{gate: make(chan struct{}), entered: make(chan struct{})}
}

func (g *gatedStderr) Write(p []byte) (int, error) {
	g.once.Do(func() { close(g.entered) })
	<-g.gate
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.buf.Write(p)
}

func (g *gatedStderr) String() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.buf.String()
}

// lineSignalWriter records standard output and signals once a complete line
// has arrived.
type lineSignalWriter struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	line chan struct{}
	once sync.Once
}

func newLineSignalWriter() *lineSignalWriter {
	return &lineSignalWriter{line: make(chan struct{})}
}

func (w *lineSignalWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.buf.Write(p)
	if bytes.HasSuffix(w.buf.Bytes(), []byte("\n")) {
		w.once.Do(func() { close(w.line) })
	}
	return n, err
}

func (w *lineSignalWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// TestPrintSecretWritesStdoutBeforeBlockedStderr checks that the one-time
// secret reaches standard output while the writer of standard error is still
// blocked, and that standard error then receives only the fields and the
// warning.
func TestPrintSecretWritesStdoutBeforeBlockedStderr(t *testing.T) {
	t.Parallel()
	meta := &ownsandv1.ApiKey{ApiKeyId: "id", Name: "ci"}
	stdout := newLineSignalWriter()
	stderr := newGatedStderr()
	// The cleanup releases the gate if the test fails early, so the goroutine
	// never stays blocked.
	var release sync.Once
	releaseGate := func() { release.Do(func() { close(stderr.gate) }) }
	t.Cleanup(releaseGate)

	a := &app{env: Env{Stdout: stdout, Stderr: stderr}}
	done := make(chan error, 1)
	go func() { done <- a.printSecret(meta, "api_key_secret", "osk_secret") }()

	select {
	case <-stdout.line:
	case <-time.After(10 * time.Second):
		t.Fatal("the secret did not reach standard output while standard error was blocked")
	}
	if got := stdout.String(); got != "osk_secret\n" {
		t.Fatalf("stdout %q", got)
	}
	select {
	case err := <-done:
		t.Fatalf("printSecret returned %v before the standard error gate was released", err)
	case <-stderr.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("printSecret did not start writing to standard error")
	}
	if got := stderr.String(); got != "" {
		t.Fatalf("stderr %q before the gate was released", got)
	}

	releaseGate()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("err %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("printSecret did not return after the gate was released")
	}
	if got := stdout.String(); got != "osk_secret\n" {
		t.Errorf("stdout after release %q", got)
	}
	got := stderr.String()
	if !strings.Contains(got, "name: ci") || !strings.Contains(got, "The secret is shown once; store it now.") || strings.Contains(got, "osk_secret") {
		t.Errorf("stderr %q", got)
	}
}

// TestSecretCommandWritesStdoutBeforeBlockedStderr runs a secret command with
// a blocked standard error and checks the exit status after the release.
func TestSecretCommandWritesStdoutBeforeBlockedStderr(t *testing.T) {
	t.Parallel()
	r := newRunner(t)
	stdout := newLineSignalWriter()
	stderr := newGatedStderr()
	var release sync.Once
	releaseGate := func() { release.Do(func() { close(stderr.gate) }) }
	t.Cleanup(releaseGate)

	done := make(chan int, 1)
	go func() { done <- r.runWriters(stdout, stderr, "--no-color", "api-key", "create", "--name", "ci") }()

	select {
	case <-stdout.line:
	case <-time.After(10 * time.Second):
		t.Fatal("the secret did not reach standard output while standard error was blocked")
	}
	if got := stdout.String(); got != "osk_newsecretvalue\n" {
		t.Fatalf("stdout %q", got)
	}
	releaseGate()
	select {
	case code := <-done:
		if code != ExitOK {
			t.Fatalf("exit %d, stderr %q", code, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the command did not finish after the gate was released")
	}
	got := stderr.String()
	if !strings.Contains(got, "name: ci") || !strings.Contains(got, "The secret is shown once; store it now.") || strings.Contains(got, "osk_newsecretvalue") {
		t.Errorf("stderr %q", got)
	}
}

// TestSecretCommandWriteErrors runs a secret command with a failing stream.
func TestSecretCommandWriteErrors(t *testing.T) {
	t.Parallel()
	r := newRunner(t)
	var out bytes.Buffer
	code := r.runWriters(&out, &failingWriter{failAfter: 0, err: errDiskFull}, "api-key", "create", "--name", "ci")
	if code != ExitError || out.String() != "osk_newsecretvalue\n" {
		t.Fatalf("stderr failure: exit %d, stdout %q", code, out.String())
	}
	var errb bytes.Buffer
	code = r.runWriters(&failingWriter{failAfter: 0, err: errDiskFull}, &errb, "api-key", "create", "--name", "ci")
	if code != ExitError || !strings.Contains(errb.String(), errDiskFull.Error()) || strings.Contains(errb.String(), "osk_newsecretvalue") {
		t.Fatalf("stdout failure: exit %d, stderr %q", code, errb.String())
	}
	res := r.run("api-key", "create", "--name", "ci", "--no-color")
	if res.code != ExitOK || res.stdout != "osk_newsecretvalue\n" || !strings.Contains(res.stderr, "The secret is shown once; store it now.") {
		t.Fatalf("unchanged output: %+v", res)
	}
}

// shortWriter accepts all but the last byte of every write and reports no
// error, which io.Writer forbids but a misbehaving writer can do.
type shortWriter struct{ buf bytes.Buffer }

func (w *shortWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return w.buf.Write(p[:len(p)-1])
}

// TestSecretShortWriteFailsCommand checks that a short write of the secret to
// standard output fails the command in text mode, still prints the fields and
// the warning on standard error, and leaves JSON mode and a good writer alone.
func TestSecretShortWriteFailsCommand(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		args   []string
		secret string
	}{
		{"api-key create", []string{"api-key", "create", "--name", "ci"}, "osk_newsecretvalue"},
		{"enrollment-token create", []string{"enrollment-token", "create"}, "ose_newsecretvalue"},
	} {
		t.Run(tc.name+" text", func(t *testing.T) {
			r := newRunner(t)
			var out shortWriter
			var errb bytes.Buffer
			code := r.runWriters(&out, &errb, append([]string{"--no-color"}, tc.args...)...)
			if code != ExitError || !strings.Contains(errb.String(), io.ErrShortWrite.Error()) {
				t.Fatalf("exit %d, stderr %q; want exit %d with %q", code, errb.String(), ExitError, io.ErrShortWrite)
			}
			if !strings.Contains(errb.String(), "The secret is shown once; store it now.") || strings.Contains(errb.String(), tc.secret) {
				t.Fatalf("stderr %q must keep the warning and not the secret", errb.String())
			}
			if out.buf.String() != tc.secret {
				t.Fatalf("stdout %q, want the secret without its newline", out.buf.String())
			}
		})
		t.Run(tc.name+" json", func(t *testing.T) {
			r := newRunner(t)
			var out shortWriter
			var errb bytes.Buffer
			code := r.runWriters(&out, &errb, append([]string{"--output", "json"}, tc.args...)...)
			if code != ExitError || !strings.Contains(errb.String(), io.ErrShortWrite.Error()) {
				t.Fatalf("exit %d, stderr %q; want exit %d with %q", code, errb.String(), ExitError, io.ErrShortWrite)
			}
		})
		t.Run(tc.name+" success", func(t *testing.T) {
			r := newRunner(t)
			res := r.run(append([]string{"--no-color"}, tc.args...)...)
			if res.code != ExitOK || res.stdout != tc.secret+"\n" {
				t.Fatalf("%+v", res)
			}
		})
	}
}

type outputWriterFunc func([]byte) (int, error)

func (f outputWriterFunc) Write(p []byte) (int, error) {
	return f(p)
}

func TestStickyWriterKeepsFirstError(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	wrappedCalls := 0
	unexpectedErr := errors.New("unexpected wrapped write")
	w := &term.StickyWriter{W: outputWriterFunc(func(p []byte) (int, error) {
		wrappedCalls++
		switch wrappedCalls {
		case 1:
			return out.Write(p)
		case 2:
			return 0, errDiskFull
		default:
			return 0, unexpectedErr
		}
	})}

	if n, err := w.Write([]byte("a")); n != 1 || err != nil {
		t.Errorf("Write(a) = (%d, %v), want (1, nil)", n, err)
	}
	if n, err := w.Write([]byte("b")); n != 0 || err != errDiskFull {
		t.Errorf("Write(b) = (%d, %v), want (0, %v)", n, err, errDiskFull)
	}
	if n, err := w.Write([]byte("c")); n != 0 || err != errDiskFull {
		t.Errorf("Write(c) = (%d, %v), want (0, %v)", n, err, errDiskFull)
	}
	if wrappedCalls != 2 {
		t.Errorf("wrapped writer called %d times, want 2", wrappedCalls)
	}
	if w.Err != errDiskFull {
		t.Errorf("stored error = %v, want %v", w.Err, errDiskFull)
	}
	if got := out.String(); got != "a" {
		t.Errorf("wrapped writer output = %q, want %q", got, "a")
	}
}

// TestStickyWriterTreatsShortWriteAsError checks that a short count with a nil
// error becomes io.ErrShortWrite and that the writer drops every later write.
func TestStickyWriterTreatsShortWriteAsError(t *testing.T) {
	t.Parallel()
	calls := 0
	w := &term.StickyWriter{W: outputWriterFunc(func(p []byte) (int, error) {
		calls++
		return len(p) - 1, nil
	})}
	if n, err := w.Write([]byte("abc")); n != 2 || !errors.Is(err, io.ErrShortWrite) {
		t.Errorf("Write(abc) = (%d, %v), want (2, %v)", n, err, io.ErrShortWrite)
	}
	if n, err := w.Write([]byte("d")); n != 0 || !errors.Is(err, io.ErrShortWrite) {
		t.Errorf("Write(d) = (%d, %v), want (0, %v)", n, err, io.ErrShortWrite)
	}
	if calls != 1 || !errors.Is(w.Err, io.ErrShortWrite) {
		t.Errorf("wrapped writer called %d times, stored error %v; want 1 call and %v", calls, w.Err, io.ErrShortWrite)
	}
}

// TestWriteJSONShortWrite checks that writeJSON reports a short write and
// writes the value and its newline in one call.
func TestWriteJSONShortWrite(t *testing.T) {
	t.Parallel()
	calls := 0
	err := writeJSON(outputWriterFunc(func(p []byte) (int, error) {
		calls++
		return len(p) - 1, nil
	}), map[string]int{"a": 1})
	if !errors.Is(err, io.ErrShortWrite) || calls != 1 {
		t.Fatalf("err %v after %d writes, want %v after 1", err, calls, io.ErrShortWrite)
	}
	var out bytes.Buffer
	if err := writeJSON(&out, map[string]int{"a": 1}); err != nil || out.String() != "{\"a\":1}\n" {
		t.Fatalf("output %q, err %v", out.String(), err)
	}
}

func TestErrorAndWarningLinesEscapeControlCharacters(t *testing.T) {
	t.Parallel()
	const value = "café\x1b\x07\n\r\t\x7f\u0085\u202e\U000e0001\xff"
	const escaped = "café\\x1b\\x07\\n\\r\\t\\x7f\\x85\\u202e\\U000e0001\\xff"
	for _, color := range []bool{false, true} {
		var stderr bytes.Buffer
		a := &app{env: Env{Stderr: &stderr}, color: color}
		a.errorf("read %s", value)
		a.warnf("retry %s", value)
		errorLabel, warningLabel := "error:", "warning:"
		if color {
			errorLabel = term.Red + errorLabel + term.Reset
			warningLabel = term.Yellow + warningLabel + term.Reset
		}
		want := errorLabel + " read " + escaped + "\n" + warningLabel + " retry " + escaped + "\n"
		if got := stderr.String(); got != want {
			t.Errorf("color %t: stderr = %q, want %q", color, got, want)
		}
	}
}

func TestSafeText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, in, want string }{
		{"empty", "", ""},
		{"ascii and space", "a b~", "a b~"},
		{"printable non-ASCII", "한국어 café 日本語　x 😀", "한국어 café 日本語　x 😀"},
		{"escape", "a\x1b[31mred\x1b[0m", `a\x1b[31mred\x1b[0m`},
		{"bell", "a\x07b", `a\x07b`},
		{"carriage return", "a\rb", `a\rb`},
		{"newline", "a\nb", `a\nb`},
		{"tab", "a\tb", `a\tb`},
		{"nul and delete", "\x00\x7f", `\x00\x7f`},
		{"C1 control", "a\u009bb", `a\x9bb`},
		{"line separator", "a\u2028b", "a\\u2028b"},
		{"bidi override", "a\u202eb", "a\\u202eb"},
		{"non-BMP unassigned", "a\U000e0001b", `a\U000e0001b`},
		{"invalid UTF-8", "a\xffb\xc3", `a\xffb\xc3`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := term.SafeText(tc.in); got != tc.want {
				t.Fatalf("term.SafeText(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// hostileLabels are labels whose keys and values carry a terminal escape, a
// bell, a carriage return, a forged record line and a tab.
var hostileLabels = map[string]string{
	"evil\x1b[2Jkey": "v\x07al\rue\nforged: line\tx",
	"plain":          "한국어",
}

func TestPrintFieldsEscapesControlCharacters(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	a := &app{}
	if err := a.printFields(&buf, &ownsandv1.Sandbox{SandboxId: "id", Labels: hostileLabels}); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	assertNoControlBytes(t, out)
	if !strings.Contains(out, `labels.evil\x1b[2Jkey: v\x07al\rue\nforged: line\tx`) || !strings.Contains(out, "labels.plain: 한국어\n") {
		t.Fatalf("output %q", out)
	}
	for _, l := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if !strings.HasPrefix(l, "labels.") && !strings.HasPrefix(l, "sandbox_id: ") {
			t.Fatalf("line %q does not start with a real field key", l)
		}
	}
}

func TestPrintTableEscapesCells(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	a := &app{}
	rows := [][]string{{"1", "a\nb\tc\x1b[0m", "x"}, {"2", "plain 한국어", "y"}}
	if err := a.printTable(&buf, []string{"ID", "NAME", "Z"}, rows); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	assertNoControlBytes(t, out)
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("want header and two rows, got %q", out)
	}
	if !strings.Contains(lines[1], `a\nb\tc\x1b[0m`) || !strings.Contains(lines[2], "plain 한국어") {
		t.Fatalf("output %q", out)
	}
}

// assertNoControlBytes fails when s has a control byte other than the
// newline that ends a line.
func assertNoControlBytes(t *testing.T, s string) {
	t.Helper()
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < 0x20 && c != '\n') || c == 0x7f {
			t.Fatalf("output has control byte %#x at %d: %q", c, i, s)
		}
	}
}

// TestTextOutputEscapesServerStrings runs real commands against the fake
// control plane with hostile strings: text mode shows only escapes, and
// --output json keeps the exact values.
func TestTextOutputEscapesServerStrings(t *testing.T) {
	t.Parallel()
	r := newRunner(t)
	r.f.labels = hostileLabels
	res := r.run("sandbox", "get", r.f.sb, "--no-color")
	if res.code != ExitOK {
		t.Fatalf("%+v", res)
	}
	assertNoControlBytes(t, res.stdout)
	if !strings.Contains(res.stdout, `labels.evil\x1b[2Jkey: v\x07al\rue\nforged: line\tx`) {
		t.Fatalf("stdout %q", res.stdout)
	}

	// The list table does not render labels, so the hostile string goes in
	// the DEVICE column.
	r.f.listDeviceID = "dev\x1b[2J\x07\rice\nforged\trow"
	res = r.run("sandbox", "list", "--no-color")
	if res.code != ExitOK {
		t.Fatalf("%+v", res)
	}
	assertNoControlBytes(t, res.stdout)
	lines := strings.Split(strings.TrimSuffix(res.stdout, "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "ID") || !strings.Contains(lines[0], "DEVICE") {
		t.Fatalf("want header and one data row, got %q", res.stdout)
	}
	if !strings.Contains(lines[1], `dev\x1b[2J\x07\rice\nforged\trow`) {
		t.Fatalf("escaped device cell missing in %q", lines[1])
	}
	res = r.run("sandbox", "get", r.f.sb, "--output", "json")
	if res.code != ExitOK {
		t.Fatalf("%+v", res)
	}
	var got struct {
		Labels map[string]string `json:"labels"`
	}
	if err := json.Unmarshal([]byte(res.stdout), &got); err != nil {
		t.Fatal(err)
	}
	for k, v := range hostileLabels {
		if got.Labels[k] != v {
			t.Fatalf("json label %q = %q, want %q", k, got.Labels[k], v)
		}
	}

	r.signInAs("owner")
	r.f.billing, r.f.usage = linkedAllowed(), billingUsage()
	r.f.usage.BillingAccountName = "Ac\x1b[2Jme\nstatus: forged"
	res = r.run("billing", "status", "--no-color")
	if res.code != ExitOK {
		t.Fatalf("%+v", res)
	}
	assertNoControlBytes(t, res.stdout)
	if !strings.Contains(res.stdout, `billing account: Ac\x1b[2Jme\nstatus: forged (`) {
		t.Fatalf("stdout %q", res.stdout)
	}
}

// TestLogHandlerEscapesRecordText checks that a --verbose record keeps one
// line and prints no control byte from its message, keys or values, and that
// the color codes surround only the level. Each field has its own hostile
// text, so a missing field or moved color code fails the exact line match.
func TestLogHandlerEscapesRecordText(t *testing.T) {
	t.Parallel()
	const (
		message  = "msg\x1b]0;PWNED-MSG\x07\x1b[2K\rforged\nerror: fake"
		boundKey = "bkey\x1b[31mBOUNDKEY\r\x07"
		boundVal = "bval\x1b]0;BOUNDVAL\x07\nlevel=FAKE"
		recKey   = "rkey\x1b[2JRECKEY\x07\r"
		recVal   = "rval\x1b]0;RECVAL\x07\n\x1b[0m"
		id       = "0190a2f4-1111-7222-8333-944455556666"
	)
	timePrefix := regexp.MustCompile(`^\d{2}:\d{2}:\d{2}\.\d{3} `)
	for _, color := range []bool{false, true} {
		var buf bytes.Buffer
		l := slog.New(term.NewLogHandler(&buf, color, slog.LevelDebug).WithAttrs([]slog.Attr{slog.String(boundKey, boundVal)}))
		l.Error(message, recKey, recVal, "id", id, "n", 3)
		out := buf.String()
		want := 0
		level := "ERROR"
		if color {
			want = 2 // one color sequence and one reset around the level
			level = term.Red + level + term.Reset
		}
		if got := strings.Count(out, "\x1b"); got != want {
			t.Errorf("color=%t: %d ESC bytes in %q, want %d", color, got, out, want)
		}
		if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") || strings.ContainsAny(out, "\r\x07") {
			t.Errorf("color=%t: record is not one clean line: %q", color, out)
		}
		loc := timePrefix.FindStringIndex(out)
		if loc == nil {
			t.Errorf("color=%t: %q has no time prefix", color, out)
			continue
		}
		wantRest := level + " " + term.SafeText(message) +
			" " + term.SafeText(boundKey) + "=" + term.SafeText(boundVal) +
			" " + term.SafeText(recKey) + "=" + term.SafeText(recVal) +
			" id=" + id + " n=3\n"
		if rest := out[loc[1]:]; rest != wantRest {
			t.Errorf("color=%t: after the time prefix got %q, want %q", color, rest, wantRest)
		}
	}
}

func TestConfirmationEscapesLineBreaks(t *testing.T) {
	t.Parallel()
	var stderr bytes.Buffer
	a := app{env: Env{Stderr: &stderr}, fmt: FormatText}
	if err := a.printDone(&ownsandv1.DeleteSnapshotResponse{}, "Deleted snapshot ABC\nforged."); err != nil {
		t.Fatal(err)
	}
	if got := stderr.String(); got != "Deleted snapshot ABC\\nforged.\n" {
		t.Fatalf("unexpected confirmation: %q", got)
	}
}
