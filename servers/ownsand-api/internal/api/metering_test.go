// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	pionstun "github.com/pion/stun/v3"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/stun"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

const (
	meterRelay  = ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS
	meterR2     = ownsandv1.BillingMeter_BILLING_METER_R2_STORAGE
	meterClassA = ownsandv1.BillingMeter_BILLING_METER_CLASS_A_RPC
	meterClassB = ownsandv1.BillingMeter_BILLING_METER_CLASS_B_RPC
)

// usageOf flushes the in-memory counts and returns the counted usage of the
// organization by meter.
func usageOf(t *testing.T, env *testenv.Env, orgID string) map[ownsandv1.BillingMeter]int64 {
	t.Helper()
	ctx := context.Background()
	if err := env.App.FlushUsage(ctx); err != nil {
		t.Fatal(err)
	}
	return persistedUsage(t, env, orgID)
}

// persistedUsage returns the usage already written to usage_counters without
// flushing the in-memory counts first.
func persistedUsage(t *testing.T, env *testenv.Env, orgID string) map[ownsandv1.BillingMeter]int64 {
	t.Helper()
	ctx := context.Background()
	rows, err := env.DB.Pool.Query(ctx, "SELECT meter, sum(quantity)::bigint FROM usage_counters WHERE organization_id = $1 GROUP BY meter", orgID)
	if err != nil {
		t.Fatal(err)
	}
	out, err := readUsageRows(rows)
	if err != nil {
		t.Fatalf("read usage for %s: %v", orgID, err)
	}
	return out
}

func readUsageRows(rows pgx.Rows) (map[ownsandv1.BillingMeter]int64, error) {
	defer rows.Close()
	out := map[ownsandv1.BillingMeter]int64{}
	for rows.Next() {
		var meter int16
		var q int64
		if err := rows.Scan(&meter, &q); err != nil {
			return nil, err
		}
		out[ownsandv1.BillingMeter(meter)] = q
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func TestUsageOfResults(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	orgID, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	if got := usageOf(t, env, orgID); len(got) != 0 {
		t.Fatalf("empty usage query returned %v", got)
	}

	// PostgreSQL sends the first row before the second row raises an error.
	rows, err := env.DB.Pool.Query(t.Context(), "SELECT 1::smallint, 10::bigint / (2 - n) FROM generate_series(1, 2) AS s(n)")
	if err != nil {
		t.Fatalf("start interrupted usage query: %v", err)
	}
	got, err := readUsageRows(rows)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "22012" {
		t.Fatalf("interrupted usage query returned %v, %v, want division by zero", got, err)
	}
	if got != nil {
		t.Fatalf("interrupted usage query returned partial usage %v", got)
	}
}

func expectUsage(t *testing.T, env *testenv.Env, orgID string, want map[ownsandv1.BillingMeter]int64) {
	t.Helper()
	got := usageOf(t, env, orgID)
	for _, m := range []ownsandv1.BillingMeter{meterRelay, meterR2, meterClassA, meterClassB} {
		if got[m] != want[m] {
			t.Fatalf("usage of %s: %v = %d, want %d (all: %v)", orgID, m, got[m], want[m], got)
		}
	}
}

// expectPersistedUsage is expectUsage without the flush: it compares only the
// counts that are already persisted.
func expectPersistedUsage(t *testing.T, env *testenv.Env, orgID string, want map[ownsandv1.BillingMeter]int64) {
	t.Helper()
	got := persistedUsage(t, env, orgID)
	for _, m := range []ownsandv1.BillingMeter{meterRelay, meterR2, meterClassA, meterClassB} {
		if got[m] != want[m] {
			t.Fatalf("persisted usage of %s: %v = %d, want %d (all: %v)", orgID, m, got[m], want[m], got)
		}
	}
}

// TestRPCMetering checks that only authenticated RPCs with one organization
// that end with OK are counted, in their class, and that rejected calls,
// the agent channel and STUN produce no usage.
func TestRPCMetering(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	// CreateOrganization and AcceptInvitation are not billed; the two
	// invitations and the API key are Class A.
	org := env.NewOrg("alice")
	expectUsage(t, env, org.ID, map[ownsandv1.BillingMeter]int64{meterClassA: 3})

	owner, key := org.OwnerClient, env.Clients(org.APIKey)
	if _, err := owner.Organization.GetOrganization(ctx, connect.NewRequest(&ownsandv1.GetOrganizationRequest{OrganizationId: org.ID})); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Organization.ListOrganizations(ctx, connect.NewRequest(&ownsandv1.ListOrganizationsRequest{})); err != nil {
		t.Fatal(err)
	}
	if _, err := key.Sandbox.ListSandboxes(ctx, connect.NewRequest(&ownsandv1.ListSandboxesRequest{OrganizationId: org.ID})); err != nil {
		t.Fatal(err)
	}
	expectUsage(t, env, org.ID, map[ownsandv1.BillingMeter]int64{meterClassA: 3, meterClassB: 2})

	// Rejected calls are not counted: authentication, authorization,
	// validation and not found.
	missingID, _ := uuidv7.NewString()
	rejected := []struct {
		name string
		call func() error
		code connect.Code
	}{
		{"unauthenticated", func() error {
			_, err := env.Clients("bad-token").Organization.GetOrganization(ctx, connect.NewRequest(&ownsandv1.GetOrganizationRequest{OrganizationId: org.ID}))
			return err
		}, connect.CodeUnauthenticated},
		{"not a member", func() error {
			_, err := env.User("mallory").Organization.GetOrganization(ctx, connect.NewRequest(&ownsandv1.GetOrganizationRequest{OrganizationId: org.ID}))
			return err
		}, connect.CodeNotFound},
		{"role not allowed", func() error {
			_, err := env.User(org.Member).Organization.DeleteOrganization(ctx, connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: org.ID}))
			return err
		}, connect.CodePermissionDenied},
		{"API key not accepted", func() error {
			_, err := key.Member.ListMembers(ctx, connect.NewRequest(&ownsandv1.ListMembersRequest{OrganizationId: org.ID}))
			return err
		}, connect.CodePermissionDenied},
		{"invalid argument", func() error {
			_, err := owner.Sandbox.CreateSandbox(ctx, connect.NewRequest(&ownsandv1.CreateSandboxRequest{OrganizationId: org.ID}))
			return err
		}, connect.CodeInvalidArgument},
		{"not found", func() error {
			_, err := owner.Sandbox.GetSandbox(ctx, connect.NewRequest(&ownsandv1.GetSandboxRequest{OrganizationId: org.ID, SandboxId: missingID}))
			return err
		}, connect.CodeNotFound},
	}
	for _, r := range rejected {
		if err := r.call(); testenv.Code(err) != r.code {
			t.Fatalf("%s: %v", r.name, err)
		}
	}
	expectUsage(t, env, org.ID, map[ownsandv1.BillingMeter]int64{meterClassA: 3, meterClassB: 2})

	// CreateEnrollmentToken and Enroll are Class A; ReplaceDeviceLimits too.
	// The device authentication and the agent channel are not billed.
	_, agent := setupAgent(t, env, org, nil)
	expectUsage(t, env, org.ID, map[ownsandv1.BillingMeter]int64{meterClassA: 6, meterClassB: 2})
	for seq := uint64(1); seq <= 3; seq++ {
		agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Heartbeat{Heartbeat: &ownsandv1.Heartbeat{Sequence: seq}}})
		agent.WaitFor("heartbeat ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == seq })
	}
	// Wait for the acknowledgement of this follow-up report, which carries a
	// sequence that differs from the initial report that Connect already
	// acknowledged, so the server finished handling the report before the
	// channel closes and the usage assertion below covers it.
	sendReportApplied(t, agent)
	agent.Close()
	testenv.Eventually(t, "channel closed", func() bool { return env.App.Service.Hub.Live(agent.Device.ID) == nil })

	// STUN binding requests are not billed.
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stunCtx, stopSTUN := context.WithCancel(ctx)
	defer stopSTUN()
	go func() { _ = stun.New(env.Logger, 1024, 4096).Serve(stunCtx, udp) }()
	conn, err := net.Dial("udp", udp.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	req := pionstun.MustBuild(pionstun.TransactionID, pionstun.BindingRequest, pionstun.Fingerprint)
	if _, err := conn.Write(req.Raw); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 1500)
	if _, err := conn.Read(buf); err != nil {
		t.Fatalf("stun response: %v", err)
	}
	expectUsage(t, env, org.ID, map[ownsandv1.BillingMeter]int64{meterClassA: 6, meterClassB: 2})

	// Usage written before a restart stays counted, and the new instance
	// keeps adding to it.
	env.Restart()
	if _, err := env.User(org.Owner).Organization.GetOrganization(ctx, connect.NewRequest(&ownsandv1.GetOrganizationRequest{OrganizationId: org.ID})); err != nil {
		t.Fatal(err)
	}
	expectUsage(t, env, org.ID, map[ownsandv1.BillingMeter]int64{meterClassA: 6, meterClassB: 3})
}

// usageOutboxRow is one usage_outbox row as the fixture compares it.
type usageOutboxRow struct {
	Meter           int16
	WindowStart     time.Time
	Quantity        int64
	AmountUSDMicros int64
	Attempts        int32
	ReportTime      *time.Time
}

// outboxRows reads the usage_outbox rows of the organization directly, ordered
// by meter and window.
func outboxRows(t *testing.T, env *testenv.Env, orgID string) []usageOutboxRow {
	t.Helper()
	rows, err := env.DB.Pool.Query(context.Background(), `SELECT meter, window_start, quantity, amount_usd_micros, attempts, report_time
		FROM usage_outbox WHERE organization_id = $1 ORDER BY meter, window_start`, orgID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []usageOutboxRow
	for rows.Next() {
		var r usageOutboxRow
		if err := rows.Scan(&r.Meter, &r.WindowStart, &r.Quantity, &r.AmountUSDMicros, &r.Attempts, &r.ReportTime); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// parkBillingWorkers sets the billing timers of a test instance to one hour,
// longer than any test timeout, so that the periodic usage writer and the
// reporter never run during a test. Only an explicit flush then persists the
// pending usage counts.
func parkBillingWorkers(o *app.Options) {
	o.BillingTiming = &billing.Timing{Flush: time.Hour, Tick: time.Hour, Report: time.Hour, BackoffMin: time.Second, BackoffMax: time.Minute}
}

// TestDeleteOrganizationKeepsUsage checks that the usage of a deleted
// organization stays: its persisted counter rows and its unreported outbox
// rows survive the deletion, and the deletion call itself stays counted.
func TestDeleteOrganizationKeepsUsage(t *testing.T) {
	t.Parallel()
	// Park the periodic writer: a flush between the deletion and the direct
	// reads below would persist the deletion's own Class A unit early and
	// make the three-call check see four.
	env := testenv.New(t, parkBillingWorkers)
	ctx := context.Background()
	org := env.NewOrg("alice")

	// Persist the usage of the organization so far (usage_counters), and seed
	// an unreported usage_outbox row. The row is due far in the future, so the
	// reporter of the test instance never picks it up and the fixture keeps
	// it unreported.
	wantUsage := map[ownsandv1.BillingMeter]int64{meterClassA: 3}
	expectUsage(t, env, org.ID, wantUsage)
	window := time.Now().UTC().Add(-2 * time.Hour).Truncate(5 * time.Minute)
	if _, err := env.DB.Pool.Exec(ctx, `INSERT INTO usage_outbox (organization_id, meter, window_start, quantity, amount_usd_micros, seal_time, next_attempt_time)
		VALUES ($1, $2, $3, 7, 42, $4, now() + interval '24 hours')`, org.ID, int16(meterR2), window, window.Add(6*time.Minute)); err != nil {
		t.Fatal(err)
	}
	wantOutbox := outboxRows(t, env, org.ID)
	if len(wantOutbox) != 1 || wantOutbox[0].ReportTime != nil || wantOutbox[0].Quantity != 7 {
		t.Fatalf("seeded outbox rows = %+v, want one unreported row of quantity 7", wantOutbox)
	}

	if _, err := org.OwnerClient.Organization.DeleteOrganization(ctx, connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: org.ID})); err != nil {
		t.Fatal(err)
	}

	// Read both kinds of rows directly, without a flush: the deletion must
	// not remove or change either of them.
	expectPersistedUsage(t, env, org.ID, wantUsage)
	if got := outboxRows(t, env, org.ID); !reflect.DeepEqual(got, wantOutbox) {
		t.Fatalf("outbox rows after deletion = %+v, want %+v", got, wantOutbox)
	}

	// The deletion call itself is Class A and counts after the flush.
	expectUsage(t, env, org.ID, map[ownsandv1.BillingMeter]int64{meterClassA: 4})
	if got := outboxRows(t, env, org.ID); !reflect.DeepEqual(got, wantOutbox) {
		t.Fatalf("outbox rows after the flush = %+v, want %+v", got, wantOutbox)
	}
}

// countingTransport counts the response body bytes of every request.
type countingTransport struct {
	base http.RoundTripper
	n    atomic.Int64
}

type countingBody struct {
	io.ReadCloser
	n *atomic.Int64
}

func (b countingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.n.Add(int64(n))
	return n, err
}

func (c *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := c.base.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	resp.Body = countingBody{ReadCloser: resp.Body, n: &c.n}
	return resp, nil
}

// TestRelayEgressMetering checks that the relay egress toward the caller is
// the exact response body bytes of Exec and ReadFile, framing included, and
// that WriteFile counts only the framed request to the agent.
func TestRelayEgressMetering(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	// Random contents, so compression does not shrink them.
	content := make([]byte, 64<<10)
	_, _ = rand.Read(content)
	// Disable response compression on the agent connection so the size of
	// the received protobuf message gives its encoded size.
	r := agent.ConnectRelay(func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
		switch {
		case f.GetExecRequest() != nil:
			serveExec(s, f)
		case f.GetFileReadRequest() != nil:
			s.Send(&ownsandv1.RequestAccepted{})
			s.Send(&ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Chunk{Chunk: &ownsandv1.FileChunk{Offset: 0, Data: content}}})
			s.Send(&ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_End{End: &ownsandv1.FileReadEnd{SizeBytes: 64 << 10}}})
		case f.GetFileWriteChunk() != nil:
			w := f.GetFileWriteChunk()
			s.Send(&ownsandv1.WriteFileResponse{WriteId: w.GetWriteId(), Offset: w.GetOffset(), Length: int64(len(w.GetData()))})
		}
	}, connect.WithAcceptCompression("gzip", nil, nil))
	r.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })
	if got := usageOf(t, env, org.ID)[meterRelay]; got != 0 {
		t.Fatalf("relay egress before any relay call = %d", got)
	}
	key := env.Clients(org.APIKey)
	counter := &countingTransport{base: env.Server.Client().Transport}
	httpClient := &http.Client{Transport: counter}

	// Exec.
	req := newExec(org.ID, sandboxID)
	grant, err := authorizeExec(t, key, req)
	if err != nil {
		t.Fatal(err)
	}
	// The grant authorization is a Class A call of its own. The relay call
	// that follows adds exactly one more when its OK status is written.
	classABeforeExec := usageOf(t, env, org.ID)[meterClassA]
	stream, err := env.ClientsWithHTTP(httpClient, org.APIKey, grantHeader(grant.GetGrantId())).Relay.Exec(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := collectExec(t, stream); err != nil {
		t.Fatal(err)
	}
	testenv.Eventually(t, "Exec counted once as Class A", func() bool { return usageOf(t, env, org.ID)[meterClassA] == classABeforeExec+1 })
	// ReadFile.
	readID, _ := uuidv7.NewString()
	salt, _ := relaybinding.NewSalt()
	read := &ownsandv1.ReadFileRequest{OrganizationId: org.ID, SandboxId: sandboxID, ReadId: readID, Path: "/tmp/f", BindingSalt: salt}
	rg := authorize(t, key, org.ID, sandboxID, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_READ_FILE, readID, relaybinding.ReadFileDigest(read))
	classABeforeRead := usageOf(t, env, org.ID)[meterClassA]
	rs, err := env.ClientsWithHTTP(httpClient, org.APIKey, grantHeader(rg)).Relay.ReadFile(ctx, connect.NewRequest(read))
	if err != nil {
		t.Fatal(err)
	}
	for rs.Receive() {
	}
	if rs.Err() != nil {
		t.Fatal(rs.Err())
	}
	testenv.Eventually(t, "ReadFile counted once as Class A", func() bool { return usageOf(t, env, org.ID)[meterClassA] == classABeforeRead+1 })
	received := counter.n.Load()
	if received < 64<<10 {
		t.Fatalf("received %d bytes", received)
	}
	// The server counts a write when it returns, which can be just after
	// the client read the bytes.
	testenv.Eventually(t, "caller egress counted", func() bool { return usageOf(t, env, org.ID)[meterRelay] == received })

	// A relay call that does not match its grant writes an error but no
	// billable egress.
	other := newExec(org.ID, sandboxID)
	bad, err := env.ClientsWithHTTP(httpClient, org.APIKey, grantHeader(grant.GetGrantId())).Relay.Exec(ctx, connect.NewRequest(other))
	if err == nil {
		for bad.Receive() {
		}
		err = bad.Err()
	}
	if testenv.Code(err) != connect.CodePermissionDenied {
		t.Fatalf("mismatched grant: %v", err)
	}
	if got := usageOf(t, env, org.ID)[meterRelay]; got != received {
		t.Fatalf("a rejected relay call added egress: %d != %d", got, received)
	}

	// WriteFile: the request frame toward the agent is egress; its small
	// response toward the caller is not.
	data := content[:32<<10]
	writeID, _ := uuidv7.NewString()
	write := &ownsandv1.WriteFileRequest{OrganizationId: org.ID, SandboxId: sandboxID, WriteId: writeID, Path: "/tmp/x", BindingSalt: salt, Data: data}
	wg := authorize(t, key, org.ID, sandboxID, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, writeID, relaybinding.WriteFileDigest(write))
	if _, err := env.ClientsWith(org.APIKey, grantHeader(wg)).Relay.WriteFile(ctx, connect.NewRequest(write)); err != nil {
		t.Fatal(err)
	}
	frame := r.WaitFrame("write request", func(f *ownsandv1.DataFrame) bool { return f.GetFileWriteChunk().GetWriteId() == writeID })
	const connectEnvelopeBytes = 5 // One flag byte and a four-byte length.
	want := int64(proto.Size(&ownsandv1.ConnectResponse{Frame: frame}) + connectEnvelopeBytes)
	// The agent can reply before the relay writer records the request bytes.
	drainCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := env.App.DrainUsage(drainCtx); err != nil {
		t.Fatalf("drain relay usage: %v", err)
	}
	if got := usageOf(t, env, org.ID)[meterRelay] - received; got != want {
		t.Fatalf("WriteFile egress = %d bytes, want %d bytes for the agent-bound message", got, want)
	}
	t.Logf("WriteFile metered delta matched the %d-byte agent-bound message", want)
}

// TestFinalUsageFlushClosesRecorder checks the shutdown order: the usage of
// a finished RPC is written by the final flush, and an RPC that records usage
// after the final flush adds nothing to the counter rows.
func TestFinalUsageFlushClosesRecorder(t *testing.T) {
	t.Parallel()
	// Park the periodic writer so that only FlushUsageFinal can persist the
	// pending counts, and read them back without any further flush.
	env := testenv.New(t, parkBillingWorkers)
	ctx := context.Background()
	org := env.NewOrg("alice")
	if _, err := org.OwnerClient.Organization.GetOrganization(ctx, connect.NewRequest(&ownsandv1.GetOrganizationRequest{OrganizationId: org.ID})); err != nil {
		t.Fatal(err)
	}
	if err := env.App.DrainUsage(ctx); err != nil {
		t.Fatalf("DrainUsage with no request running = %v", err)
	}
	if err := env.App.FlushUsageFinal(ctx); err != nil {
		t.Fatal(err)
	}
	want := map[ownsandv1.BillingMeter]int64{meterClassA: 3, meterClassB: 1}
	expectPersistedUsage(t, env, org.ID, want)

	// A count that arrives after the final flush is dropped, not kept.
	if _, err := org.OwnerClient.Organization.GetOrganization(ctx, connect.NewRequest(&ownsandv1.GetOrganizationRequest{OrganizationId: org.ID})); err != nil {
		t.Fatal(err)
	}
	expectPersistedUsage(t, env, org.ID, want)
	// The recorder reports the dropped count: a final flush that left the
	// recorder open would keep the count in memory and log nothing.
	testenv.Eventually(t, "late usage dropped log", func() bool { return droppedUsageLogs(t, env, org.ID) > 0 })
	if got := droppedUsageLogs(t, env, org.ID); got != 1 {
		t.Fatalf("dropped usage logs = %d, want 1", got)
	}
}

// droppedUsageLogs counts the billing_usage_dropped_after_final_flush records
// of the organization that carry a quantity of 1 and a known meter.
func droppedUsageLogs(t *testing.T, env *testenv.Env, orgID string) int {
	t.Helper()
	n := 0
	for _, line := range strings.Split(env.Logs.String(), "\n") {
		if !strings.Contains(line, "billing_usage_dropped_after_final_flush") {
			continue
		}
		var rec struct {
			Message        string `json:"msg"`
			OrganizationID string `json:"organization_id"`
			Meter          string `json:"meter"`
			Quantity       int64  `json:"quantity"`
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("decode log line %q: %v", line, err)
		}
		if rec.Message != "billing_usage_dropped_after_final_flush" || rec.OrganizationID != orgID || rec.Quantity != 1 {
			continue
		}
		if rec.Meter != billing.MeterID(meterClassA) && rec.Meter != billing.MeterID(meterClassB) {
			t.Fatalf("dropped usage meter = %q, want an RPC meter", rec.Meter)
		}
		n++
	}
	return n
}
