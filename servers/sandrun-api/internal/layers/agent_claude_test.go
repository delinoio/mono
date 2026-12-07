// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/claude"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/claude/claudefake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

const (
	claudeEnvKey    = "sk-ant-environment-key-0123456789"
	claudeWorkOrder = "eyJhbGciOiJFUzI1NiJ9.eyJqdGkiOiJvcmRlci0xIn0.c2lnbmF0dXJlLW9mLXRoZS13b3JrLW9yZGVy"
	claudeHookPath  = "/usr/local/bin/sandrun-api"
)

type claudeWorld struct {
	*agentWorld
	orch          *claudefake.Fake
	integrationID string
	profileID     string
}

func newClaudeWorld(t *testing.T, guest sandrunv1.GuestOs, expectedSpawn time.Duration, opts ...testenv.Option) *claudeWorld {
	t.Helper()
	return newClaudeWorldWithProfile(t, agentProfileProto("claude-agents", "", guest, time.Hour), expectedSpawn, opts...)
}

func newClaudeWorldWithProfile(t *testing.T, profile *sandrunv1.RunnerProfile, expectedSpawn time.Duration, opts ...testenv.Option) *claudeWorld {
	t.Helper()
	return startClaudeWorld(t, profile, expectedSpawn, layers.Options{}, opts...)
}

func startClaudeWorld(t *testing.T, profile *sandrunv1.RunnerProfile, expectedSpawn time.Duration, layerOpts layers.Options, opts ...testenv.Option) *claudeWorld {
	t.Helper()
	orch := claudefake.New(t)
	layerOpts.Claude = claude.Options{Start: orch.Start, HookPath: claudeHookPath, ExpectedSpawn: expectedSpawn, StopTimeout: time.Second}
	w := newAgentWorld(t, layerOpts, opts...)
	cw := &claudeWorld{agentWorld: w, orch: orch}
	cw.integrationID = w.createIntegration(t, &sandrunv1.CreateAgentIntegrationRequest{
		Vendor: sandrunv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE, Name: "claude",
		Settings:    &sandrunv1.CreateAgentIntegrationRequest_ClaudeCode{ClaudeCode: &sandrunv1.ClaudeCodeSettings{}},
		Credentials: &sandrunv1.CreateAgentIntegrationRequest_ClaudeCodeCredentials{ClaudeCodeCredentials: &sandrunv1.ClaudeCodeCredentials{EnvironmentKey: claudeEnvKey}},
	})
	profile.AgentIntegrationId = cw.integrationID
	cw.profileID = w.createProfile(t, profile)
	cw.proc(t)
	return cw
}

// proc waits for the one running orchestrator.
func (w *claudeWorld) proc(t *testing.T) *claudefake.Proc {
	t.Helper()
	var p *claudefake.Proc
	eventually(t, "one running orchestrator", func() bool {
		r := w.orch.Running()
		if len(r) != 1 {
			return false
		}
		p = r[0]
		return true
	})
	return p
}

func (w *claudeWorld) full() {
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("full"))
	})
}

func (w *claudeWorld) storedWorkOrder(t *testing.T, requestID string) []byte {
	t.Helper()
	var c []byte
	if err := w.env.DB.Pool.QueryRow(context.Background(), "SELECT work_order_ciphertext FROM requests WHERE request_id = $1", requestID).Scan(&c); err != nil {
		t.Fatal(err)
	}
	return c
}

// TestClaudeSessionLifecycle: the orchestrator runs with the environment
// key in its environment only and the SandRun hook in its hooks directory; a
// spawn request stores the request with the encrypted work order; a
// repeated order ID creates nothing; the runner gets only the work order,
// starts `claude self-hosted-runner --capacity 1`, becomes BUSY, and its
// exit ends the request. The environment key never reaches the guest, and
// no secret reaches the log.
func TestClaudeSessionLifecycle(t *testing.T) {
	t.Parallel()
	w := newClaudeWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, 0)
	p := w.proc(t)
	if p.Spec.Path != "claude" || !slices.Equal(p.Spec.Args[:2], []string{"self-hosted-runner", "orchestrator"}) ||
		p.Arg("--health-port") != "0" || p.Arg("--expected-spawn-seconds") != "900" || p.Arg("--hook-timeout") != "30" ||
		p.Arg("--shutdown-drain-sec") != "40" {
		t.Fatalf("orchestrator %q %q", p.Spec.Path, p.Spec.Args)
	}
	if p.Env("SELF_HOSTED_RUNNER_ENVIRONMENT_SECRET") != claudeEnvKey || p.Env("DISABLE_AUTOUPDATER") != "1" {
		t.Fatalf("orchestrator environment %q", p.Spec.Env)
	}
	for _, kv := range p.Spec.Env {
		if strings.HasPrefix(kv, "SANDRUN_SECRET_KEYS=") || strings.HasPrefix(kv, "DATABASE_URL=") || strings.HasPrefix(kv, "SANDRUN_TEST_DATABASE_URL=") {
			t.Fatalf("the orchestrator inherits %q", kv)
		}
	}
	hooks := p.Arg("--hooks-dir")
	if target, err := os.Readlink(filepath.Join(hooks, claude.HookName)); err != nil || target != claudeHookPath {
		t.Fatalf("hook link %q %v", target, err)
	}
	if st, err := os.Stat(filepath.Dir(hooks)); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("run directory %v %v", st, err)
	}

	w.full()
	code, stderr := p.Spawn(claudefake.Spawn{OrderID: "order-1", SessionID: "session_01", Reason: "session_created", WorkOrder: claudeWorkOrder})
	if code != 0 || !strings.Contains(stderr, "queued") {
		t.Fatalf("hook exit %d: %s", code, stderr)
	}
	req := w.requestBySource(t, "order-1")
	stored := w.storedWorkOrder(t, req.GetRequestId())
	if len(stored) == 0 || bytes.Contains(stored, []byte(claudeWorkOrder)) {
		t.Fatalf("stored work order %q", stored)
	}
	// A redelivery of the same order ID creates nothing and still exits 0.
	if code, stderr := p.Spawn(claudefake.Spawn{OrderID: "order-1", SessionID: "session_01", WorkOrder: claudeWorkOrder}); code != 0 || !strings.Contains(stderr, "already") {
		t.Fatalf("repeated order: %d %s", code, stderr)
	}
	stays(t, "one request", func() bool { return len(w.requests(t)) == 1 })

	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateError = nil })
	var runner *sandrunv1.Runner
	eventually(t, "runner starts", func() bool {
		r := w.request(t, req.GetRequestId())
		if r.GetRunnerId() == "" {
			return false
		}
		runner = w.runner(t, r.GetRunnerId())
		return runner.GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK || runner.GetState() == sandrunv1.RunnerState_RUNNER_STATE_BUSY
	})
	sandboxID := runner.GetOwnsandSandboxId()
	dir := agent.RunnerDir(sandrunv1.GuestOs_GUEST_OS_LINUX, runner.GetRunnerId())
	files := w.fake.Files(w.osOrg, sandboxID)
	if len(files) != 1 || string(files[dir+"/"+agent.CredentialFile]) != claudeWorkOrder {
		t.Fatalf("guest files %q", files)
	}
	script := w.guest.startScript(sandboxID)
	for _, want := range []string{
		"SELF_HOSTED_RUNNER_ENVIRONMENT_SECRET=$(cat '" + dir + "/credential')",
		"exec 'claude' 'self-hosted-runner' '--capacity' '1' '--base-dir' \"$HOME\"'/claude-runner' '--health-port' '0' '--release-idle-session-min' '30' '--retire-at' ",
		">>'" + dir + "/runner.log' 2>&1",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("start script lacks %q:\n%s", want, script)
		}
	}
	if !strings.Contains(w.guest.all(), "curl -fsSL https://claude.ai/install.sh -o") {
		t.Fatal("no install script")
	}
	// The work order went to one runner: SandRun no longer stores it.
	if c := w.storedWorkOrder(t, req.GetRequestId()); c != nil {
		t.Fatal("the work order is still stored after the runner start")
	}
	w.waitRunner(t, runner.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_BUSY)
	w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	w.guest.exitProgram(sandboxID, 0)
	r := w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_ENDED)
	if r.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED {
		t.Fatalf("end reason %v", r.GetEndReason())
	}
	w.waitRunner(t, runner.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_DELETED)

	// A new order of the same session (a resumed session) is a new request:
	// SandRun deduplicates on the order ID, not the session ID.
	if code, _ := p.Spawn(claudefake.Spawn{OrderID: "order-2", SessionID: "session_01", Reason: "resumed", WorkOrder: claudeWorkOrder}); code != 0 {
		t.Fatalf("second order exit %d", code)
	}
	w.requestBySource(t, "order-2")

	all := w.guest.all()
	if strings.Contains(all, claudeEnvKey) || strings.Contains(all, claudeWorkOrder) {
		t.Fatal("an exec command or environment carries a Claude Code secret")
	}
	for _, f := range w.fake.Files(w.osOrg, sandboxID) {
		if bytes.Contains(f, []byte(claudeEnvKey)) {
			t.Fatal("the environment key reached a guest file")
		}
	}
	logs := w.env.Logs.String()
	if strings.Contains(logs, claudeEnvKey) || strings.Contains(logs, claudeWorkOrder) || strings.Contains(logs, "dev@example.com") {
		t.Fatal("a secret or the account e-mail reached the log")
	}
	if !hasClaudeDuplicateRecord(t, logs, "order-1", "session_01", req.GetRequestId()) {
		t.Fatalf("no single claude_spawn_request record reports the redelivery of order-1 as a duplicate of request %s", req.GetRequestId())
	}
}

// hasClaudeDuplicateRecord reports whether one decoded claude_spawn_request
// record carries result=duplicate together with the redelivered order ID,
// session ID and the ID of the original request. The attributes must match on
// the same record: separate substring checks could be satisfied by different
// records.
func hasClaudeDuplicateRecord(t *testing.T, logs, orderID, sessionID, requestID string) bool {
	t.Helper()
	for line := range strings.SplitSeq(logs, "\n") {
		if !strings.Contains(line, "claude_spawn_request") {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line %q is not JSON: %v", line, err)
		}
		if rec["msg"] == "claude_spawn_request" && rec["result"] == "duplicate" &&
			rec["order_id"] == orderID && rec["session_id"] == sessionID && rec["request_id"] == requestID {
			return true
		}
	}
	return false
}

func TestClaudeDuplicateRecordMatch(t *testing.T) {
	t.Parallel()
	record := func(result, order, session, request string) string {
		return fmt.Sprintf(`{"level":"INFO","msg":"claude_spawn_request","order_id":%q,"session_id":%q,"result":%q,"request_id":%q}`, order, session, result, request)
	}
	for _, tc := range []struct {
		name string
		logs []string
		want bool
	}{
		{name: "matching duplicate", logs: []string{record("stored", "order-1", "session_01", "req-1"), record("duplicate", "order-1", "session_01", "req-1")}, want: true},
		{name: "no records"},
		{name: "stored only", logs: []string{record("stored", "order-1", "session_01", "req-1")}},
		{name: "duplicate split from the order across records", logs: []string{record("stored", "order-1", "session_01", "req-1"), record("duplicate", "order-2", "session_01", "req-2")}},
		{name: "wrong order", logs: []string{record("duplicate", "order-2", "session_01", "req-1")}},
		{name: "wrong session", logs: []string{record("duplicate", "order-1", "session_02", "req-1")}},
		{name: "wrong request", logs: []string{record("duplicate", "order-1", "session_01", "req-2")}},
		{name: "other message", logs: []string{`{"msg":"other","note":"claude_spawn_request","order_id":"order-1","session_id":"session_01","result":"duplicate","request_id":"req-1"}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := hasClaudeDuplicateRecord(t, strings.Join(tc.logs, "\n"), "order-1", "session_01", "req-1"); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestClaudeRunnerStoredTTL(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		profileTTL time.Duration
		elapsed    time.Duration
		corrupt    bool
	}{
		{name: "raised profile TTL", profileTTL: 8 * time.Hour},
		{name: "lowered profile TTL", profileTTL: 30 * time.Minute},
		{name: "under a minute away", profileTTL: 8 * time.Hour, elapsed: 54*time.Minute + time.Second},
		{name: "corrupt create request", profileTTL: 8 * time.Hour, corrupt: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			profile := agentProfileProto("claude-agents", "", sandrunv1.GuestOs_GUEST_OS_LINUX, time.Hour)
			profile.WarmCount = 1
			profile.IdleTtl = durationpb.New(15 * time.Minute)
			profile.MaxTtl = durationpb.New(time.Hour)
			w := newClaudeWorldWithProfile(t, profile, 0)
			user := w.env.User(w.org.Admin)
			var warm *sandrunv1.Runner
			eventually(t, "one warm runner", func() bool {
				resp, err := user.Work.ListRunners(ctx, connect.NewRequest(&sandrunv1.ListRunnersRequest{
					OrganizationId: w.org.ID, RunnerProfileId: w.profileID,
					States: []sandrunv1.RunnerState{sandrunv1.RunnerState_RUNNER_STATE_WARM},
				}))
				if err != nil {
					t.Fatal(err)
				}
				if runners := resp.Msg.GetRunners(); len(runners) == 1 {
					warm = runners[0]
					return true
				}
				return false
			})
			if _, err := user.Profile.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
				OrganizationId: w.org.ID, RunnerProfileId: w.profileID,
				Profile: &sandrunv1.RunnerProfile{MaxTtl: durationpb.New(tc.profileTTL)}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"max_ttl"}},
			})); err != nil {
				t.Fatal(err)
			}
			if tc.corrupt {
				if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE runners SET create_request = $2 WHERE runner_id = $1", warm.GetRunnerId(), []byte{0xff}); err != nil {
					t.Fatal(err)
				}
			}
			w.env.Clock.Advance(tc.elapsed)
			if code, stderr := w.proc(t).Spawn(claudefake.Spawn{OrderID: "order-ttl", SessionID: "session_ttl", WorkOrder: claudeWorkOrder}); code != 0 {
				t.Fatalf("spawn exited %d: %s", code, stderr)
			}
			req := w.requestBySource(t, "order-ttl")
			req = w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
			if req.GetRunnerId() != warm.GetRunnerId() {
				t.Fatalf("request got runner %s, want warm runner %s", req.GetRunnerId(), warm.GetRunnerId())
			}
			script := w.guest.startScript(warm.GetOwnsandSandboxId())
			if script == "" {
				t.Fatal("no runner start script")
			}
			if tc.corrupt || tc.elapsed > 0 {
				if strings.Contains(script, "'--retire-at'") {
					t.Errorf("unexpected retirement argument in %s", script)
				}
			} else {
				retireAt := strconv.FormatInt(warm.GetCreatedAt().AsTime().Add(55*time.Minute).Unix(), 10)
				if !strings.Contains(script, "'--retire-at' '"+retireAt+"'") {
					t.Errorf("want --retire-at %s in %s", retireAt, script)
				}
			}
			if tc.corrupt && !strings.Contains(w.env.Logs.String(), "runner_create_request_load_failed") {
				t.Error("no warning for corrupt create request")
			}
		})
	}
}

// TestClaudeHookExitCodes: the hook exits 2 (blocks the session) only for
// a spawn request that SandRun can never serve, and 1 (retry) for failures
// that a retry can fix.
func TestClaudeHookExitCodes(t *testing.T) {
	t.Parallel()
	w := newClaudeWorld(t, sandrunv1.GuestOs_GUEST_OS_MACOS, 0)
	p := w.proc(t)
	for name, tc := range map[string]struct {
		spawn  claudefake.Spawn
		code   int
		stderr string
	}{
		"pre-warming without a work order file": {claudefake.Spawn{OrderID: "order-warm-nofile", Reason: "prewarm", NoWorkOrderFile: true}, 2, "SandRun serves only session spawn requests"},
		"pre-warming request":                   {claudefake.Spawn{OrderID: "order-warm", Reason: "prewarm", WorkOrder: claudeWorkOrder}, 2, ""},
		"no order ID":                           {claudefake.Spawn{SessionID: "session_02", WorkOrder: claudeWorkOrder}, 2, ""},
		"no work order file":                    {claudefake.Spawn{OrderID: "order-nofile", SessionID: "session_02", NoWorkOrderFile: true}, 1, "CLAUDE_RUNNER_WORK_ORDER_FILE is not set"},
		"an empty work order":                   {claudefake.Spawn{OrderID: "order-empty", SessionID: "session_02"}, 1, "the work order file is empty"},
		"an invalid order ID":                   {claudefake.Spawn{OrderID: "order with spaces", SessionID: "session_02", WorkOrder: claudeWorkOrder}, 2, ""},
		"a valid spawn result":                  {claudefake.Spawn{OrderID: "order-ok", SessionID: "session_02", WorkOrder: claudeWorkOrder}, 0, ""},
	} {
		if code, stderr := p.Spawn(tc.spawn); strings.Contains(stderr, claudeWorkOrder) {
			t.Errorf("%s: the work order reached stderr", name)
		} else if code != tc.code || !strings.Contains(stderr, tc.stderr) {
			t.Errorf("%s: exit %d (%s), want %d with %q in stderr", name, code, stderr, tc.code, tc.stderr)
		}
	}
	if n := len(w.requests(t)); n != 1 {
		t.Fatalf("%d requests", n)
	}
	// sandrun-api is not reachable (a stopped process): retryable.
	var stderr bytes.Buffer
	env := map[string]string{"CLAUDE_RUNNER_ORDER_ID": "o", "CLAUDE_RUNNER_SESSION_ID": "s", claude.SocketEnv: filepath.Join(t.TempDir(), "none")}
	file := filepath.Join(t.TempDir(), "wo")
	_ = os.WriteFile(file, []byte(claudeWorkOrder), 0o600)
	env["CLAUDE_RUNNER_WORK_ORDER_FILE"] = file
	if code := claude.RunHook(func(k string) string { return env[k] }, "/x/hooks/spawn-runner", &stderr); code != 1 {
		t.Fatalf("unreachable socket: exit %d", code)
	}
	// The socket variable, when the orchestrator passes it on, wins over
	// the hooks directory.
	env[claude.SocketEnv] = p.Env(claude.SocketEnv)
	env["CLAUDE_RUNNER_ORDER_ID"] = "order-env"
	if code := claude.RunHook(func(k string) string { return env[k] }, "/elsewhere/spawn-runner", &stderr); code != 0 {
		t.Fatalf("socket from the environment: exit %d %s", code, stderr.String())
	}
	if _, err := os.Stat(p.Env(claude.SocketEnv)); err != nil || filepath.Dir(p.Env(claude.SocketEnv)) != filepath.Dir(p.Arg("--hooks-dir")) {
		t.Fatalf("socket %q next to %q: %v", p.Env(claude.SocketEnv), p.Arg("--hooks-dir"), err)
	}
}

// TestClaudeWorkOrderExpiry: a request waits in the queue at most until
// its work order expires (the expected spawn time), even when the
// profile's maximum queue wait is longer.
func TestClaudeWorkOrderExpiry(t *testing.T) {
	t.Parallel()
	w := newClaudeWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, 2*time.Minute)
	w.full()
	p := w.proc(t)
	if code, _ := p.Spawn(claudefake.Spawn{OrderID: "order-exp", SessionID: "session_03", WorkOrder: claudeWorkOrder}); code != 0 {
		t.Fatal(code)
	}
	req := w.requestBySource(t, "order-exp")
	w.env.Clock.Advance(3 * time.Minute)
	r := w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_EXPIRED)
	if r.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT {
		t.Fatalf("end reason %v", r.GetEndReason())
	}
	if c := w.storedWorkOrder(t, req.GetRequestId()); c != nil {
		t.Fatal("the work order is still stored after the request ended")
	}
}

func TestClaudeWorkOrderExpiryBeforePreparation(t *testing.T) {
	t.Parallel()
	// Keep the work order deadline within the fixture's sandbox start timeout.
	const expectedSpawn = 30 * time.Second
	for _, scenario := range []string{"at deadline", "after lease handover"} {
		t.Run(scenario, func(t *testing.T) {
			w := newClaudeWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, expectedSpawn)
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.StartRunning = false })
			w.guest.mu.Lock()
			w.guest.installCode = 12
			w.guest.mu.Unlock()
			const order = "order-prepare-expiry"
			if code, _ := w.proc(t).Spawn(claudefake.Spawn{OrderID: order, SessionID: "session_03", WorkOrder: claudeWorkOrder}); code != 0 {
				t.Fatal(code)
			}
			id := w.requestBySource(t, order).GetRequestId()
			var runnerID, sandboxID string
			for attempt := int32(1); attempt <= 3; attempt++ {
				eventually(t, "the attempt binds a sandbox", func() bool {
					r := w.request(t, id)
					if r.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING || r.GetStartAttempts() != attempt {
						return false
					}
					runnerID = r.GetRunnerId()
					sandboxID = w.runner(t, runnerID).GetOwnsandSandboxId()
					return sandboxID != ""
				})
				if attempt < 3 {
					w.fake.SetRunning(w.osOrg, sandboxID)
				}
			}
			if len(w.storedWorkOrder(t, id)) == 0 {
				t.Fatal("the first two attempts dropped the stored order")
			}

			ctx := t.Context()
			if scenario == "after lease handover" {
				// Reject the terminal commit so the next lease resumes PREPARING.
				if _, err := w.env.DB.Pool.Exec(ctx, `
					CREATE FUNCTION reject_terminal_request() RETURNS trigger LANGUAGE plpgsql AS $$
					BEGIN
						RAISE EXCEPTION 'injected expiry commit failure' USING ERRCODE = '40001';
					END;
					$$;
					CREATE CONSTRAINT TRIGGER reject_terminal_request
						AFTER UPDATE ON requests DEFERRABLE INITIALLY DEFERRED
						FOR EACH ROW WHEN (NEW.end_time IS NOT NULL)
						EXECUTE FUNCTION reject_terminal_request();`); err != nil {
					t.Fatal(err)
				}
			}
			w.env.Clock.Advance(expectedSpawn)
			w.fake.SetRunning(w.osOrg, sandboxID)
			if scenario == "after lease handover" {
				eventually(t, "the expiry commit is rejected", func() bool {
					return strings.Contains(w.env.Logs.String(), "injected expiry commit failure")
				})
				w.env.StopBackground()
				if r := w.runner(t, runnerID); r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_PREPARING {
					t.Fatalf("runner state after aborted expiry = %v, want PREPARING", r.GetState())
				}
				if r := w.request(t, id); r.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING {
					t.Fatalf("request state after aborted expiry = %v, want STARTING", r.GetState())
				}
				if got := w.fake.Calls("Exec"); got != 2 {
					t.Fatalf("guest execs after aborted expiry = %d, want the two earlier installations", got)
				}
				if _, err := w.env.DB.Pool.Exec(ctx, "DROP TRIGGER reject_terminal_request ON requests"); err != nil {
					t.Fatal(err)
				}
				var successor layers.Layers
				w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{OwnSand: w.fake, AgentTiming: fastAgentTiming(),
					Claude: claude.Options{Start: w.orch.Start, HookPath: claudeHookPath, ExpectedSpawn: expectedSpawn, StopTimeout: time.Second}}, &successor))
			}

			var r *sandrunv1.Request
			eventually(t, "the request leaves STARTING", func() bool {
				r = w.request(t, id)
				return r.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING
			})
			if r.GetState() != sandrunv1.RequestState_REQUEST_STATE_EXPIRED ||
				r.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT || r.GetStartAttempts() != 3 {
				t.Fatalf("state = %v, end reason = %v, attempts = %d, want EXPIRED, MAX_QUEUE_WAIT and 3",
					r.GetState(), r.GetEndReason(), r.GetStartAttempts())
			}
			var cleared bool
			if err := w.env.DB.Pool.QueryRow(ctx, `SELECT work_order_key_id IS NULL AND work_order_ciphertext IS NULL
				FROM requests WHERE request_id = $1`, id).Scan(&cleared); err != nil || !cleared {
				t.Fatalf("terminal work order cleared = %v, error = %v", cleared, err)
			}
			eventually(t, "the expired sandbox is deleted", func() bool {
				for _, sb := range w.fake.Sandboxes(w.osOrg) {
					if sb.GetSandboxId() == sandboxID {
						return sb.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_DELETED
					}
				}
				return false
			})
			if execs, writes := w.fake.Calls("Exec"), w.fake.Calls("WriteFile"); execs != 2 || writes != 0 {
				t.Fatalf("guest execs = %d, file writes = %d, want only the two earlier installations", execs, writes)
			}
		})
	}
}

func TestClaudeWorkOrderExpiryBeforeLaunch(t *testing.T) {
	t.Parallel()
	const expectedSpawn = 2 * time.Minute
	const runnerCommand = "'claude' 'self-hosted-runner'"
	for _, scenario := range []string{"during credential write", "during order consumption", "already consumed", "on time"} {
		t.Run(scenario, func(t *testing.T) {
			w := newClaudeWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, expectedSpawn)
			writing, allowWrite := make(chan struct{}), make(chan struct{})
			beginWrite := sync.OnceFunc(func() { close(writing) })
			releaseWrite := sync.OnceFunc(func() { close(allowWrite) })
			t.Cleanup(releaseWrite)
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
				o.OnFileWriteFinish = func(ctx context.Context, _ ownsand.FileWriteParams) error {
					beginWrite()
					select {
					case <-allowWrite:
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				}
			})

			const order = "order-launch-exp"
			if code, _ := w.proc(t).Spawn(claudefake.Spawn{OrderID: order, SessionID: "session_03", WorkOrder: claudeWorkOrder}); code != 0 {
				t.Fatal(code)
			}
			req := w.requestBySource(t, order)
			id := req.GetRequestId()
			select {
			case <-writing:
			case <-time.After(5 * time.Second):
				t.Fatal("the runner did not reach the credential write")
			}
			w.waitRequest(t, id, sandrunv1.RequestState_REQUEST_STATE_STARTING)

			var launches atomic.Int32
			exec, attach := w.fake.Exec, w.fake.Attach
			w.fake.SetExec(func(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
				if strings.Contains(p.Command[len(p.Command)-1], runnerCommand) {
					launches.Add(1)
					var cleared bool
					if err := w.env.DB.Pool.QueryRow(ctx, `SELECT work_order_key_id IS NULL AND work_order_ciphertext IS NULL
						FROM requests WHERE request_id = $1`, id).Scan(&cleared); err != nil {
						return nil, err
					}
					if !cleared {
						t.Error("the work order is still stored at runner exec")
					}
				}
				return exec(ctx, sandboxID, p)
			}, attach)

			// Advance only after sandbox startup so the jump cannot trigger its timeout.
			w.env.Clock.Advance(expectedSpawn - time.Second)

			wantState := sandrunv1.RequestState_REQUEST_STATE_EXPIRED
			wantReason := sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT
			switch scenario {
			case "during credential write":
				w.env.Clock.Advance(time.Second)
				releaseWrite()
			case "during order consumption":
				ctx := t.Context()
				// The holder keeps its own connection so a one-connection
				// application pool stays free for the runner statement.
				conn, closeHolder := openLockFixtureConn(t, ctx, w.env, "holder")
				t.Cleanup(closeHolder)
				tx, err := conn.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback(context.Background())
				var blocker int32
				if err := tx.QueryRow(ctx, `SELECT pg_backend_pid() FROM requests WHERE request_id = $1 FOR NO KEY UPDATE`, id).Scan(&blocker); err != nil {
					t.Fatal(err)
				}
				releaseWrite()
				waitForLockWaiter(t, w.env, lockWait{
					blockerPID: blocker,
					query:      "UPDATE requests SET work_order_key_id = NULL",
				})
				w.env.Clock.Advance(2 * time.Second)
				if err := tx.Rollback(ctx); err != nil {
					t.Fatal(err)
				}
			case "already consumed":
				tag, err := w.env.DB.Pool.Exec(t.Context(), `UPDATE requests SET work_order_key_id = NULL, work_order_ciphertext = NULL
					WHERE request_id = $1 AND work_order_ciphertext IS NOT NULL`, id)
				if err != nil || tag.RowsAffected() != 1 {
					t.Fatalf("consume order before the runner: rows = %d, error = %v", tag.RowsAffected(), err)
				}
				w.env.Clock.Advance(time.Second)
				releaseWrite()
				wantState = sandrunv1.RequestState_REQUEST_STATE_FAILED
				wantReason = sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED
			case "on time":
				releaseWrite()
				w.waitRequest(t, id, sandrunv1.RequestState_REQUEST_STATE_RUNNING)
				if got := launches.Load(); got != 1 {
					t.Fatalf("runner execs = %d, want 1", got)
				}
				return
			}

			var r *sandrunv1.Request
			eventually(t, "the request leaves STARTING", func() bool {
				r = w.request(t, id)
				return r.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING
			})
			if r.GetState() != wantState || r.GetEndReason() != wantReason || r.GetStartAttempts() != 1 {
				t.Fatalf("request state = %v, end reason = %v, attempts = %d, runner execs = %d", r.GetState(), r.GetEndReason(), r.GetStartAttempts(), launches.Load())
			}
			eventually(t, "the prepared sandbox is deleted", func() bool {
				sandboxes := w.fake.Sandboxes(w.osOrg)
				return len(sandboxes) == 1 && sandboxes[0].GetState() == ownsandv1.SandboxState_SANDBOX_STATE_DELETED
			})
			if got := launches.Load(); got != 0 {
				t.Fatalf("runner execs = %d, want 0", got)
			}
			if c := w.storedWorkOrder(t, id); c != nil {
				t.Fatal("the terminal work order is still stored")
			}
		})
	}
}

// shutdownWatchdog is the test-owned limit for a stop that never returns. It
// is longer than the shutdown budget so a late completion is reported as late,
// not as missing.
const shutdownWatchdog = 30 * time.Second

// checkShutdownCompletion compares the recorded stop completion time with
// start+budget. A completion after the budget is an error even when the
// observer resumes late or both outcomes are ready. The watchdog bounds the
// wait for a stop that never returns. When the watchdog fires, a completion that
// was already recorded is still classified by its timestamp, so a ready
// completion and a ready watchdog give the same result whichever case select
// picks.
func checkShutdownCompletion(completed <-chan time.Time, start time.Time, budget, watchdog time.Duration) (time.Duration, error) {
	classify := func(at time.Time) (time.Duration, error) {
		elapsed := at.Sub(start)
		if elapsed > budget {
			return elapsed, fmt.Errorf("the lease supervisor stopped in %v, after its shutdown budget %v", elapsed, budget)
		}
		return elapsed, nil
	}
	timer := time.NewTimer(watchdog)
	defer timer.Stop()
	select {
	case at := <-completed:
		return classify(at)
	case <-timer.C:
		select {
		case at := <-completed:
			return classify(at)
		default:
			return 0, fmt.Errorf("the lease supervisor did not stop within the %v watchdog", watchdog)
		}
	}
}

func TestShutdownDeadlineCheck(t *testing.T) {
	t.Parallel()
	const budget = 3 * time.Second
	start := time.Now()
	completion := func(at time.Time) <-chan time.Time {
		c := make(chan time.Time, 1)
		c <- at
		return c
	}
	t.Run("on time", func(t *testing.T) {
		t.Parallel()
		// The completion is already ready long after it happened.
		elapsed, err := checkShutdownCompletion(completion(start.Add(budget)), start, budget, time.Second)
		if err != nil || elapsed != budget {
			t.Fatalf("elapsed = %v, error = %v, want %v and no error", elapsed, err, budget)
		}
	})
	t.Run("late", func(t *testing.T) {
		t.Parallel()
		elapsed, err := checkShutdownCompletion(completion(start.Add(budget+time.Millisecond)), start, budget, time.Second)
		if err == nil || elapsed != budget+time.Millisecond {
			t.Fatalf("elapsed = %v, error = %v, want a late-completion error", elapsed, err)
		}
	})
	t.Run("missing", func(t *testing.T) {
		t.Parallel()
		if _, err := checkShutdownCompletion(make(chan time.Time), start, budget, 20*time.Millisecond); err == nil {
			t.Fatal("a stop that never returns passed")
		}
	})
	// A zero watchdog is ready as soon as the check starts, so both select cases
	// are ready for a buffered completion. Repeat to cover either pick.
	const attempts = 200
	t.Run("on time with a ready watchdog", func(t *testing.T) {
		t.Parallel()
		for range attempts {
			elapsed, err := checkShutdownCompletion(completion(start.Add(budget)), start, budget, 0)
			if err != nil || elapsed != budget {
				t.Fatalf("elapsed = %v, error = %v, want %v and no error", elapsed, err, budget)
			}
		}
	})
	t.Run("late with a ready watchdog", func(t *testing.T) {
		t.Parallel()
		for range attempts {
			elapsed, err := checkShutdownCompletion(completion(start.Add(budget+time.Millisecond)), start, budget, 0)
			if err == nil || elapsed != budget+time.Millisecond || !strings.Contains(err.Error(), "after its shutdown budget") {
				t.Fatalf("elapsed = %v, error = %v, want a late-completion error", elapsed, err)
			}
		}
	})
	t.Run("missing with a fired watchdog", func(t *testing.T) {
		t.Parallel()
		// The channel is never filled and never closed; the check must not wait
		// for it after the watchdog fires.
		elapsed, err := checkShutdownCompletion(make(chan time.Time), start, budget, 0)
		if err == nil || elapsed != 0 || !strings.Contains(err.Error(), "watchdog") {
			t.Fatalf("elapsed = %v, error = %v, want 0 and the watchdog error", elapsed, err)
		}
	})
}

func TestClaudeStartupExpiryDuringLeaseShutdown(t *testing.T) {
	t.Parallel()
	const expectedSpawn = 2 * time.Minute
	const shutdownBudget = 3 * time.Second
	for _, holdLock := range []bool{true, false} {
		name := "release request lock"
		if holdLock {
			name = "hold request lock"
		}
		t.Run(name, func(t *testing.T) {
			w := newClaudeWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, expectedSpawn)
			ctx := t.Context()
			installing, finishInstall := make(chan struct{}), make(chan struct{})
			exec, attach := w.fake.Exec, w.fake.Attach
			w.fake.SetExec(func(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
				if strings.Contains(p.Command[len(p.Command)-1], "claude.ai/install.sh") {
					close(installing)
					select {
					case <-finishInstall:
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				}
				return exec(ctx, sandboxID, p)
			}, attach)

			proc := w.proc(t)
			const order = "order-shutdown-expiry"
			if code, _ := proc.Spawn(claudefake.Spawn{OrderID: order, SessionID: "session_03", WorkOrder: claudeWorkOrder}); code != 0 {
				t.Fatal(code)
			}
			select {
			case <-installing:
			case <-time.After(5 * time.Second):
				t.Fatal("the runner did not reach installation")
			}
			id := w.requestBySource(t, order).GetRequestId()
			// The holder keeps its own connection so a one-connection
			// application pool stays free for the runner statement and for
			// the committed-state read in the held-lock case.
			conn, closeHolder := openLockFixtureConn(t, ctx, w.env, "holder")
			t.Cleanup(closeHolder)
			tx, err := conn.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(context.Background())
			var blocker int32
			if err := tx.QueryRow(ctx, `SELECT pg_backend_pid() FROM requests WHERE request_id = $1 FOR UPDATE`, id).Scan(&blocker); err != nil {
				t.Fatal(err)
			}
			w.env.Clock.Advance(expectedSpawn)
			close(finishInstall)
			waitForLockWaiter(t, w.env, lockWait{blockerPID: blocker, query: "FROM requests WHERE request_id = $1 FOR UPDATE"})
			start := time.Now()
			// The goroutine records when the stop returned, so the budget check
			// does not depend on when this test goroutine observes it.
			stopped := make(chan time.Time, 1)
			go func() {
				w.env.StopBackground()
				stopped <- time.Now()
			}()
			if !holdLock {
				eventually(t, "the orchestrator to stop after lease cancellation", proc.Exited)
				if err := tx.Rollback(ctx); err != nil {
					t.Fatal(err)
				}
			}
			elapsed, err := checkShutdownCompletion(stopped, start, shutdownBudget, shutdownWatchdog)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("lease supervisor stopped in %v", elapsed)

			r := w.request(t, id)
			if holdLock {
				if r.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING {
					t.Fatalf("request with its row still locked = %v, want STARTING", r.GetState())
				}
				t.Log("the request is still STARTING and its row is still locked")
				return
			}
			if r.GetState() != sandrunv1.RequestState_REQUEST_STATE_EXPIRED || r.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT {
				t.Fatalf("request = %v, end reason = %v, want EXPIRED/MAX_QUEUE_WAIT", r.GetState(), r.GetEndReason())
			}
			if c := w.storedWorkOrder(t, id); c != nil {
				t.Fatal("the terminal work order is still stored")
			}
			var successor layers.Layers
			w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{OwnSand: w.fake, AgentTiming: fastAgentTiming(),
				Claude: claude.Options{Start: w.orch.Start, HookPath: claudeHookPath, ExpectedSpawn: expectedSpawn, StopTimeout: time.Second}}, &successor))
			eventually(t, "the next lease holder to release the claim", func() bool {
				c, err := successor.Agents.Claim(ctx, id)
				return err == nil && c.State == agent.ClaimReleased
			})
			t.Log("the request is EXPIRED/MAX_QUEUE_WAIT, the work order is cleared, and the successor released the claim")
		})
	}
}

// TestClaudeStartFailureKeepsWorkOrder: a start failure before the runner
// received the work order (here the installation) returns the request to
// the queue with its stored work order, and the next runner uses it.
func TestClaudeStartFailureKeepsWorkOrder(t *testing.T) {
	t.Parallel()
	w := newClaudeWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, 0)
	retry := make(chan struct{})
	allowRetry := sync.OnceFunc(func() { close(retry) })
	t.Cleanup(allowRetry)
	var creates atomic.Int32
	w.fake.SetCreateHook(func(ctx context.Context) error {
		if creates.Add(1) == 1 {
			return nil
		}
		// Keep retries from consuming the start budget while the fixture
		// checks the work order left by the failed first attempt.
		select {
		case <-retry:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	w.guest.mu.Lock()
	w.guest.installCode = 12
	w.guest.mu.Unlock()
	p := w.proc(t)
	if code, _ := p.Spawn(claudefake.Spawn{OrderID: "order-retry", SessionID: "session_04", WorkOrder: claudeWorkOrder}); code != 0 {
		t.Fatal(code)
	}
	req := w.requestBySource(t, "order-retry")
	eventually(t, "a failed start", func() bool { return strings.Contains(w.env.Logs.String(), "the Claude Code installer failed") })
	if c := w.storedWorkOrder(t, req.GetRequestId()); c == nil {
		t.Fatal("the work order was dropped after a failure before the runner start")
	}
	w.guest.mu.Lock()
	w.guest.installCode = 0
	w.guest.mu.Unlock()
	allowRetry()
	eventually(t, "the next runner starts", func() bool {
		r := w.request(t, req.GetRequestId())
		return r.GetState() == sandrunv1.RequestState_REQUEST_STATE_RUNNING
	})
	if r := w.request(t, req.GetRequestId()); r.GetStartAttempts() < 2 {
		t.Fatalf("start attempts %d", r.GetStartAttempts())
	}
}

// TestClaudeOrchestratorRestart: a crashed orchestrator (or a failed
// start) is restarted with backoff and counted; a credential change
// restarts it with the new key; deleting the last profile stops it with
// SIGTERM.
func TestClaudeOrchestratorRestart(t *testing.T) {
	t.Parallel()
	w := newClaudeWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, 0)
	first := w.proc(t)
	w.orch.FailStarts(1)
	first.Crash()
	eventually(t, "a restarted orchestrator", func() bool { return len(w.orch.Procs()) == 2 && len(w.orch.Running()) == 1 })
	logs := w.env.Logs.String()
	if strings.Count(logs, `"msg":"claude_orchestrator_restart"`) < 2 || strings.Contains(logs, `"msg":"vendor_watch_reconnect"`) {
		t.Fatalf("restarts are not logged as orchestrator restarts")
	}

	second := w.proc(t)
	w.env.Clock.Advance(time.Second)
	if _, err := w.env.User(w.org.Admin).Integration.UpdateAgentIntegration(context.Background(), connect.NewRequest(&sandrunv1.UpdateAgentIntegrationRequest{
		OrganizationId: w.org.ID, AgentIntegrationId: w.integrationID,
		Credentials: &sandrunv1.UpdateAgentIntegrationRequest_ClaudeCodeCredentials{ClaudeCodeCredentials: &sandrunv1.ClaudeCodeCredentials{EnvironmentKey: "sk-ant-new-key"}},
		UpdateMask:  &fieldmaskpb.FieldMask{Paths: []string{"credentials"}}})); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the orchestrator restarts with the new key", func() bool {
		r := w.orch.Running()
		return second.Exited() && len(r) == 1 && r[0].Env("SELF_HOSTED_RUNNER_ENVIRONMENT_SECRET") == "sk-ant-new-key"
	})
	if s := second.Signals(); len(s) != 1 || s[0] != syscall.SIGTERM {
		t.Fatalf("signals %v", s)
	}
	third := w.proc(t)
	if _, err := w.env.User(w.org.Admin).Profile.DeleteRunnerProfile(context.Background(), connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: w.profileID})); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the orchestrator stops without a profile", func() bool { return third.Exited() && len(w.orch.Running()) == 0 })
	// The watch removes the run directory after the process has exited and
	// the hook socket has closed, so wait for the removal as well.
	runDir := filepath.Dir(third.Arg("--hooks-dir"))
	eventually(t, "the run directory is removed", func() bool {
		_, err := os.Stat(runDir)
		return os.IsNotExist(err)
	})
}

// TestClaudeOrganizationDeletion: deleting the organization stops the
// orchestrator and ends the queued request.
func TestClaudeOrganizationDeletion(t *testing.T) {
	t.Parallel()
	w := newClaudeWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, 0)
	w.full()
	p := w.proc(t)
	if code, _ := p.Spawn(claudefake.Spawn{OrderID: "order-org", SessionID: "session_05", WorkOrder: claudeWorkOrder}); code != 0 {
		t.Fatal(code)
	}
	w.requestBySource(t, "order-org")
	if _, err := w.env.User(w.org.Owner).Organization.DeleteOrganization(context.Background(), connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: w.org.ID})); err != nil {
		t.Fatal(err)
	}
	if !p.Exited() {
		t.Fatal("the orchestrator runs after the organization deletion")
	}
	stays(t, "no orchestrator", func() bool { return len(w.orch.Running()) == 0 })
}

func TestClaudeOrganizationDeletionWaitsForDrainingWatcher(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix processes and signals")
	}
	script := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(script, []byte(`#!/bin/sh
trap '
  : > "$SANDRUN_SPAWN_SOCKET.term"
  while [ ! -f "$SANDRUN_SPAWN_SOCKET.release" ]; do sleep 0.02; done
  exit 0
' TERM
: > "$SANDRUN_SPAWN_SOCKET.ready"
while :; do sleep 0.02; done
`), 0o755); err != nil {
		t.Fatal(err)
	}
	started := make(chan string, 4)
	w := newAgentWorld(t, layers.Options{Claude: claude.Options{
		ClaudePath: script, HookPath: claudeHookPath, StopTimeout: 30 * time.Second,
		Start: func(spec claude.ProcessSpec) (claude.Process, error) {
			p, err := claude.ExecStart(spec)
			if err == nil {
				for _, entry := range spec.Env {
					if socket, ok := strings.CutPrefix(entry, "SANDRUN_SPAWN_SOCKET="); ok {
						started <- socket
						break
					}
				}
			}
			return p, err
		},
	}})
	otherWorld := &world{env: w.env, fake: w.fake, l: w.l, org: w.env.NewOrg("bob")}
	other := &agentWorld{workWorld: &workWorld{world: otherWorld, osOrg: api.NewID()}}
	w.fake.AddOrg(other.osOrg, ownsandKey('b'))
	if _, err := other.setLink(other.org.Admin, other.osOrg, ownsandKey('b')); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	waitFile := func(path string) {
		t.Helper()
		eventually(t, filepath.Base(path), func() bool {
			_, err := os.Stat(path)
			return err == nil
		})
	}
	start := func(w *agentWorld) (string, string, string) {
		t.Helper()
		integrationID := w.createIntegration(t, &sandrunv1.CreateAgentIntegrationRequest{
			Vendor: sandrunv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE, Name: "claude",
			Settings:    &sandrunv1.CreateAgentIntegrationRequest_ClaudeCode{ClaudeCode: &sandrunv1.ClaudeCodeSettings{}},
			Credentials: &sandrunv1.CreateAgentIntegrationRequest_ClaudeCodeCredentials{ClaudeCodeCredentials: &sandrunv1.ClaudeCodeCredentials{EnvironmentKey: claudeEnvKey}},
		})
		profileID := w.createProfile(t, agentProfileProto("claude-agents", integrationID, sandrunv1.GuestOs_GUEST_OS_LINUX, time.Hour))
		var socket string
		select {
		case socket = <-started:
		case <-ctx.Done():
			t.Fatal("orchestrator did not start")
		}
		t.Cleanup(func() { _ = os.WriteFile(socket+".release", nil, 0o600) })
		waitFile(socket + ".ready")
		return integrationID, profileID, socket
	}
	socketOpen := func(socket string) bool {
		conn, err := net.DialTimeout("unix", socket, time.Second)
		if err != nil {
			return false
		}
		_ = conn.Close()
		return true
	}
	deleteOrg := func(w *agentWorld) <-chan error {
		result := make(chan error, 1)
		go func() {
			_, err := w.env.User(w.org.Owner).Organization.DeleteOrganization(ctx,
				connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: w.org.ID}))
			result <- err
		}()
		return result
	}
	assertPending := func(result <-chan error) {
		t.Helper()
		select {
		case err := <-result:
			t.Fatalf("DeleteOrganization returned during the orchestrator drain: %v", err)
		default:
		}
	}
	rowsExist := func(w *agentWorld, integrationID string) (bool, bool) {
		t.Helper()
		var org, credential bool
		err := w.env.DB.Pool.QueryRow(ctx, `SELECT
			EXISTS (SELECT 1 FROM organizations WHERE organization_id = $1),
			EXISTS (SELECT 1 FROM agent_integration_credentials WHERE agent_integration_id = $2)`,
			w.org.ID, integrationID).Scan(&org, &credential)
		if err != nil {
			t.Fatal(err)
		}
		return org, credential
	}
	releaseAndVerify := func(w *agentWorld, integrationID, socket string, result <-chan error) {
		t.Helper()
		if err := os.WriteFile(socket+".release", nil, 0o600); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-result:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("DeleteOrganization did not finish after release")
		}
		if socketOpen(socket) {
			t.Fatal("the hook socket is open after DeleteOrganization returned")
		}
		if org, credential := rowsExist(w, integrationID); org || credential {
			t.Fatalf("after deletion: organization=%t, credentials=%t", org, credential)
		}
	}

	id, profile, socket := start(w)
	otherID, _, otherSocket := start(other)
	if _, err := w.env.User(w.org.Admin).Profile.DeleteRunnerProfile(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: profile,
	})); err != nil {
		t.Fatal(err)
	}
	waitFile(socket + ".term")
	result := deleteOrg(w)
	eventually(t, "the link is marked removing", func() bool {
		var removing bool
		err := w.env.DB.Pool.QueryRow(ctx, "SELECT removing FROM ownsand_links WHERE organization_id = $1", w.org.ID).Scan(&removing)
		assertPending(result)
		return err == nil && removing
	})
	stays(t, "the organization and credentials during the drain", func() bool {
		assertPending(result)
		org, credential := rowsExist(w, id)
		return org && credential && socketOpen(socket)
	})
	t.Log("the owner RPC stayed pending while the link was marked removing, the organization and credential rows existed, and the hook socket accepted connections")

	otherResult := deleteOrg(other)
	waitFile(otherSocket + ".term")
	assertPending(otherResult)
	releaseAndVerify(other, otherID, otherSocket, otherResult)
	assertPending(result)
	if !socketOpen(socket) {
		t.Fatal("the first organization's hook socket closed before its orchestrator was released")
	}
	t.Log("deletion stopped the second organization's active watcher and completed while the first watcher was still draining")

	releaseAndVerify(w, id, socket, result)
	t.Log("after process release both owner RPCs succeeded, their hook sockets were closed, and their organization and credential rows were gone")
}

// TestClaudeRealProcesses runs the production path with real processes: a
// shell script in place of claude starts the sandrun-api binary through the
// spawn-runner link in its hooks directory with only the documented hook
// variables. The hooks store requests over the socket and exit 0 during
// the normal run and after the orchestrator receives SIGTERM. The watcher
// closes an accepted incomplete request at its shared shutdown deadline.
func TestClaudeRealProcesses(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix processes and signals")
	}
	if testing.Short() {
		t.Skip("builds the sandrun-api binary")
	}
	bin := filepath.Join(t.TempDir(), "sandrun-api")
	if out, err := exec.Command("go", "build", "-o", bin, "github.com/delinoio/mono/servers/sandrun-api/cmd/sandrun-api").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	for _, name := range []string{"ordinary", "with'apostrophe"} {
		t.Run(name, func(t *testing.T) {
			scratch := filepath.Join(t.TempDir(), name)
			if err := os.Mkdir(scratch, 0o700); err != nil {
				t.Fatal(err)
			}
			testClaudeRealProcesses(t, bin, scratch)
		})
	}
}

func testClaudeRealProcesses(t *testing.T, bin, scratch string) {
	t.Helper()
	const (
		stopTimeout       = 250 * time.Millisecond
		fixtureTimeout    = 15 * time.Second
		stalledSocketName = "hold"
	)
	script := filepath.Join(scratch, "claude")
	if err := os.WriteFile(script, []byte(`#!/bin/sh
scratch=${0%/*}
hooks=
while [ $# -gt 0 ]; do
  if [ "$1" = --hooks-dir ]; then hooks=$2; fi
  shift
done
printf '%s' '`+claudeWorkOrder+`' > "$scratch/wo"
printf '%s' "$SANDRUN_SPAWN_SOCKET" > "$scratch/socket"
spawn() {
  env -i PATH=/usr/bin:/bin CLAUDE_RUNNER_ORDER_ID="$1" CLAUDE_RUNNER_SESSION_ID=session_real \
    CLAUDE_RUNNER_WORK_ORDER_FILE="$scratch/wo" "$hooks/spawn-runner" 2>"$scratch/$2.stderr"
  echo $? > "$scratch/$2.code"
}
trap '
  spawn order-drain drain
  while [ ! -f "$scratch/release" ]; do sleep 0.02; done
  exit 0
' TERM
spawn order-real normal
while :; do sleep 0.05; done
`), 0o755); err != nil {
		t.Fatal(err)
	}
	release := filepath.Join(scratch, "release")
	defer func() { _ = os.WriteFile(release, nil, 0o600) }()
	deadline, expire := context.WithCancel(context.Background())
	defer expire()
	stopping := make(chan time.Duration, 1)
	accepted := make(chan struct{})
	w := newAgentWorld(t, layers.Options{Claude: claude.Options{
		ClaudePath:  script,
		HookPath:    bin,
		Start:       claude.ExecStart,
		StopTimeout: stopTimeout,
		AfterStopTimeout: func(timeout time.Duration, closeHooks func()) func() bool {
			stop := context.AfterFunc(deadline, closeHooks)
			select {
			case stopping <- timeout:
			case <-deadline.Done():
			}
			return stop
		},
		OnHookAccepted: func(peer net.Addr) {
			if filepath.Base(peer.String()) == stalledSocketName {
				close(accepted)
			}
		},
	}})
	id := w.createIntegration(t, &sandrunv1.CreateAgentIntegrationRequest{
		Vendor: sandrunv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE, Name: "claude",
		Settings:    &sandrunv1.CreateAgentIntegrationRequest_ClaudeCode{ClaudeCode: &sandrunv1.ClaudeCodeSettings{}},
		Credentials: &sandrunv1.CreateAgentIntegrationRequest_ClaudeCodeCredentials{ClaudeCodeCredentials: &sandrunv1.ClaudeCodeCredentials{EnvironmentKey: claudeEnvKey}},
	})
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("full"))
	})
	w.createProfile(t, agentProfileProto("claude-agents", id, sandrunv1.GuestOs_GUEST_OS_LINUX, time.Hour))
	checkHook := func(phase, order string) {
		t.Helper()
		var code string
		eventually(t, "the "+phase+" hook exit code", func() bool {
			b, err := os.ReadFile(filepath.Join(scratch, phase+".code"))
			code = strings.TrimSpace(string(b))
			return err == nil && code != ""
		})
		if code != "0" {
			stderr, _ := os.ReadFile(filepath.Join(scratch, phase+".stderr"))
			t.Fatalf("%s hook exit %s: %s", phase, code, stderr)
		}
		w.requestBySource(t, order)
		t.Logf("%s hook exited 0 and stored %s", phase, order)
	}
	checkHook("normal", "order-real")
	socket, err := os.ReadFile(filepath.Join(scratch, "socket"))
	if err != nil {
		t.Fatal(err)
	}

	stopped := make(chan struct{})
	go func() {
		w.env.StopBackground()
		close(stopped)
	}()
	select {
	case budget := <-stopping:
		if budget != stopTimeout {
			t.Fatalf("watcher scheduled a shutdown budget of %s, want %s", budget, stopTimeout)
		}
	case <-time.After(fixtureTimeout):
		t.Fatal("watcher did not start its shutdown deadline")
	}
	checkHook("drain", "order-drain")

	// The named peer lets the watcher identify the incomplete request's
	// connection independently of the two hook subprocesses.
	dialer := net.Dialer{
		LocalAddr: &net.UnixAddr{Name: filepath.Join(filepath.Dir(string(socket)), stalledSocketName), Net: "unix"},
		Timeout:   fixtureTimeout,
	}
	conn, err := dialer.DialContext(t.Context(), "unix", string(socket))
	if err != nil {
		t.Fatalf("connect a stalled hook during drain: %v", err)
	}
	defer conn.Close()
	if err := conn.SetWriteDeadline(time.Now().Add(fixtureTimeout)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte("{")); err != nil {
		t.Fatalf("send an incomplete hook request: %v", err)
	}
	select {
	case <-accepted:
		t.Log("the watcher accepted the incomplete hook connection during shutdown")
	case <-time.After(fixtureTimeout):
		t.Fatal("the watcher did not accept the incomplete hook connection")
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the watcher to close the hook listener after the orchestrator exits", func() bool {
		_, err := os.Stat(string(socket))
		return errors.Is(err, os.ErrNotExist)
	})

	// Delay longer than the configured shutdown budget in wall time. The
	// accepted hook must stay open until the controlled deadline fires.
	delay := 2 * stopTimeout
	if err := conn.SetReadDeadline(time.Now().Add(delay)); err != nil {
		t.Fatal(err)
	}
	var b [1]byte
	if n, err := conn.Read(b[:]); n != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("stalled hook read before the shutdown deadline = %d, %v, want a read timeout", n, err)
	}
	select {
	case <-stopped:
		t.Fatal("SandRun stopped while the accepted hook was still draining")
	default:
	}
	t.Logf("the stalled hook stayed open through a %s wall-clock delay", delay)

	if err := conn.SetReadDeadline(time.Now().Add(fixtureTimeout)); err != nil {
		t.Fatal(err)
	}
	expire()
	// Closing the peer can reset the connection if the partial request is
	// still queued in the kernel.
	if n, err := conn.Read(b[:]); n != 0 || !(errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET)) {
		t.Fatalf("stalled hook read after the shutdown deadline = %d, %v, want a closed connection", n, err)
	}
	select {
	case <-stopped:
	case <-time.After(fixtureTimeout):
		t.Fatal("SandRun did not stop after the hook closed")
	}
	t.Log("the controlled shutdown deadline closed the stalled hook and let SandRun stop")
}

func TestClaudeInheritedOutput(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix processes and signals")
	}
	for _, mode := range []string{"graceful", "forced", "unexpected"} {
		t.Run(mode, func(t *testing.T) {
			scratch := t.TempDir()
			script := filepath.Join(scratch, "claude")
			if err := os.WriteFile(script, []byte(`#!/bin/sh
cd "${0%/*}" || exit 1
mode=`+mode+`
trap 'touch terminated; exit 0' TERM
if [ -f ready ]; then
  printf '%s\n' "$SANDRUN_SPAWN_SOCKET" > restarted
else
  # This helper inherits stdout and stderr and outlives the watcher.
  sleep 120 &
  if [ "$mode" = forced ]; then trap '' TERM; fi
  printf '%s\n' "$SANDRUN_SPAWN_SOCKET" "$$" "$!" > starting
  mv starting ready
  if [ "$mode" = unexpected ]; then
    while [ ! -f crash ]; do sleep 0.05; done
    exit 17
  fi
fi
while :; do sleep 0.05; done
`), 0o755); err != nil {
				t.Fatal(err)
			}
			stopTimeout := 5 * time.Second
			if mode == "forced" {
				stopTimeout = 500 * time.Millisecond
			}
			w := newAgentWorld(t, layers.Options{Claude: claude.Options{ClaudePath: script, Start: claude.ExecStart, StopTimeout: stopTimeout}})
			id := w.createIntegration(t, &sandrunv1.CreateAgentIntegrationRequest{
				Vendor: sandrunv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE, Name: "claude",
				Settings:    &sandrunv1.CreateAgentIntegrationRequest_ClaudeCode{ClaudeCode: &sandrunv1.ClaudeCodeSettings{}},
				Credentials: &sandrunv1.CreateAgentIntegrationRequest_ClaudeCodeCredentials{ClaudeCodeCredentials: &sandrunv1.ClaudeCodeCredentials{EnvironmentKey: claudeEnvKey}},
			})
			profileID := w.createProfile(t, agentProfileProto("claude-agents", id, sandrunv1.GuestOs_GUEST_OS_LINUX, time.Hour))
			var first []string
			eventually(t, "the orchestrator and its output helper", func() bool {
				b, err := os.ReadFile(filepath.Join(scratch, "ready"))
				first = strings.Split(strings.TrimSpace(string(b)), "\n")
				return err == nil && len(first) == 3
			})
			helperPID, err := strconv.Atoi(first[2])
			if err != nil {
				t.Fatal(err)
			}
			helper, err := os.FindProcess(helperPID)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = helper.Kill()
				_ = helper.Release()
			})
			leaderPID, err := strconv.Atoi(first[1])
			if err != nil {
				t.Fatal(err)
			}
			leader, err := os.FindProcess(leaderPID)
			if err != nil {
				t.Fatal(err)
			}
			defer leader.Release()

			began := time.Now()
			if mode == "unexpected" {
				if err := os.WriteFile(filepath.Join(scratch, "crash"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
				eventually(t, "a replacement orchestrator with a new socket", func() bool {
					b, err := os.ReadFile(filepath.Join(scratch, "restarted"))
					socket := strings.TrimSpace(string(b))
					if err != nil || socket == first[0] {
						return false
					}
					info, err := os.Stat(socket)
					return err == nil && info.Mode()&os.ModeSocket != 0
				})
				if !strings.Contains(w.env.Logs.String(), "exit status 17") {
					t.Fatal("the restart did not report the orchestrator exit status")
				}
			} else {
				if _, err := w.env.User(w.org.Admin).Profile.DeleteRunnerProfile(t.Context(), connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{
					OrganizationId: w.org.ID, RunnerProfileId: profileID,
				})); err != nil {
					t.Fatal(err)
				}
				eventually(t, "the stopped watcher", func() bool {
					return strings.Contains(w.env.Logs.String(), `"msg":"vendor_watch_stopped"`)
				})
				_, err := os.Stat(filepath.Join(scratch, "terminated"))
				if mode == "graceful" && err != nil {
					t.Fatalf("the leader should finish its SIGTERM handler: %v", err)
				}
			}
			if _, err := os.Stat(filepath.Dir(first[0])); !os.IsNotExist(err) {
				t.Fatalf("the old run directory should be removed: %v", err)
			}
			eventually(t, "the orchestrator leader is reaped", func() bool {
				return errors.Is(leader.Signal(syscall.Signal(0)), os.ErrProcessDone)
			})
			if err := helper.Signal(syscall.Signal(0)); err != nil {
				t.Fatalf("the output helper should still be alive: %v", err)
			}
			t.Logf("watcher finished after %s with its output helper still alive", time.Since(began).Round(time.Millisecond))
		})
	}
}

// stallingLogHandler blocks Handle for an orchestrator output line that
// contains stallMarker until release closes, like a synchronous stdout sink
// whose consumer stopped reading.
type stallingLogHandler struct {
	slog.Handler
	entered chan struct{}
	release chan struct{}
	once    *sync.Once
}

const stallMarker = "STALL-THE-SINK"

func (h stallingLogHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == "claude_orchestrator_output" {
		stall := false
		r.Attrs(func(a slog.Attr) bool {
			stall = stall || strings.Contains(a.Value.String(), stallMarker)
			return true
		})
		if stall {
			h.once.Do(func() { close(h.entered) })
			<-h.release
		}
	}
	return h.Handler.Handle(ctx, r)
}

func (h stallingLogHandler) WithAttrs(a []slog.Attr) slog.Handler {
	h.Handler = h.Handler.WithAttrs(a)
	return h
}

func (h stallingLogHandler) WithGroup(name string) slog.Handler {
	h.Handler = h.Handler.WithGroup(name)
	return h
}

// TestClaudeStalledOutputSink checks that an orchestrator that exits while the
// log sink is blocked is still restarted: for a complete line that the copy
// goroutine of the process output is writing, and for an incomplete last line
// that the exit path flushes.
func TestClaudeStalledOutputSink(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix processes and signals")
	}
	for _, tc := range []struct{ name, output string }{
		{"complete line", stallMarker + `\n`},
		{"final flush", stallMarker},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scratch := t.TempDir()
			script := filepath.Join(scratch, "claude")
			if err := os.WriteFile(script, []byte(`#!/bin/sh
cd "${0%/*}" || exit 1
trap 'exit 0' TERM
if [ -f ready ]; then
  printf '%s\n' "$SANDRUN_SPAWN_SOCKET" > restarted
  while :; do sleep 0.05; done
fi
printf '%s\n' "$SANDRUN_SPAWN_SOCKET" > starting
mv starting ready
printf '`+tc.output+`'
while [ ! -f crash ]; do sleep 0.05; done
exit 17
`), 0o755); err != nil {
				t.Fatal(err)
			}
			entered, release := make(chan struct{}), make(chan struct{})
			var once, releaseOnce sync.Once
			releaseSink := func() { releaseOnce.Do(func() { close(release) }) }
			// Release before the environment shuts down, whatever happens.
			defer releaseSink()
			w := newAgentWorld(t, layers.Options{Claude: claude.Options{ClaudePath: script, Start: claude.ExecStart, StopTimeout: 5 * time.Second}},
				testenv.Option(func(o *app.Options) {
					o.Logger = slog.New(stallingLogHandler{Handler: o.Logger.Handler(), entered: entered, release: release, once: &once})
				}))
			id := w.createIntegration(t, &sandrunv1.CreateAgentIntegrationRequest{
				Vendor: sandrunv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE, Name: "claude",
				Settings:    &sandrunv1.CreateAgentIntegrationRequest_ClaudeCode{ClaudeCode: &sandrunv1.ClaudeCodeSettings{}},
				Credentials: &sandrunv1.CreateAgentIntegrationRequest_ClaudeCodeCredentials{ClaudeCodeCredentials: &sandrunv1.ClaudeCodeCredentials{EnvironmentKey: claudeEnvKey}},
			})
			w.createProfile(t, agentProfileProto("claude-agents", id, sandrunv1.GuestOs_GUEST_OS_LINUX, time.Hour))
			var first string
			eventually(t, "the first orchestrator", func() bool {
				b, err := os.ReadFile(filepath.Join(scratch, "ready"))
				first = strings.TrimSpace(string(b))
				return err == nil && first != ""
			})
			if err := os.WriteFile(filepath.Join(scratch, "crash"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			// The sink is still blocked when the restart happens.
			eventually(t, "a replacement orchestrator with a new socket", func() bool {
				b, err := os.ReadFile(filepath.Join(scratch, "restarted"))
				socket := strings.TrimSpace(string(b))
				if err != nil || socket == first {
					return false
				}
				info, err := os.Stat(socket)
				return err == nil && info.Mode()&os.ModeSocket != 0
			})
			select {
			case <-entered:
			default:
				t.Fatal("the orchestrator output never reached the stalled sink")
			}
			select {
			case <-release:
				t.Fatal("the sink was released before the restart")
			default:
			}
			releaseSink()
			eventually(t, "the stalled line in the log", func() bool {
				return strings.Contains(w.env.Logs.String(), stallMarker)
			})
		})
	}
}
