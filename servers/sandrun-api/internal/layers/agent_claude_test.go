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
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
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
	runner := w.eventuallyBoundRunner(t, "runner starts", req.GetRequestId(), func(runner *sandrunv1.Runner) bool {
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
	if err := w.guest.exitProgram(sandboxID, 0); err != nil {
		t.Fatalf("exit the program: %v", err)
	}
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
				eventuallyCtx(t, "the attempt binds a sandbox", func(ctx context.Context) (bool, error) {
					r, err := w.requestCtx(ctx, id)
					if err != nil {
						return false, err
					}
					if r.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING || r.GetStartAttempts() != attempt {
						return false, nil
					}
					runnerID = r.GetRunnerId()
					runner, err := w.runnerCtx(ctx, runnerID)
					if err != nil {
						return false, err
					}
					sandboxID = runner.GetOwnsandSandboxId()
					return sandboxID != "", nil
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
	// The restart record is logged from its own goroutine.
	eventually(t, "two orchestrator restart records", func() bool {
		return strings.Count(w.env.Logs.String(), `"msg":"claude_orchestrator_restart"`) >= 2
	})
	if strings.Contains(w.env.Logs.String(), `"msg":"vendor_watch_reconnect"`) {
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

// TestClaudeWatchCanceledBeforeLaunch: a watch that ends after the local
// setup and before the launch starts no orchestrator and releases the run
// directory, which the watch removes only after the hook listener has closed.
func TestClaudeWatchCanceledBeforeLaunch(t *testing.T) {
	t.Parallel()
	orch := claudefake.New(t)
	entered := make(chan string, 1)
	w := newAgentWorld(t, layers.Options{Claude: claude.Options{Start: orch.Start, HookPath: claudeHookPath, StopTimeout: time.Second,
		BeforeStart: func(ctx context.Context, runDir string) {
			select {
			case entered <- runDir:
			default:
			}
			<-ctx.Done()
		},
	}})
	integrationID := w.createIntegration(t, &sandrunv1.CreateAgentIntegrationRequest{
		Vendor: sandrunv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE, Name: "claude",
		Settings:    &sandrunv1.CreateAgentIntegrationRequest_ClaudeCode{ClaudeCode: &sandrunv1.ClaudeCodeSettings{}},
		Credentials: &sandrunv1.CreateAgentIntegrationRequest_ClaudeCodeCredentials{ClaudeCodeCredentials: &sandrunv1.ClaudeCodeCredentials{EnvironmentKey: claudeEnvKey}},
	})
	profileID := w.createProfile(t, agentProfileProto("claude-agents", integrationID, sandrunv1.GuestOs_GUEST_OS_LINUX, time.Hour))
	var runDir string
	select {
	case runDir = <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the watch did not finish its local setup")
	}
	// Lstat: the hook is a link to a binary that the test host does not have.
	if _, err := os.Lstat(filepath.Join(runDir, "hooks", claude.HookName)); err != nil {
		t.Fatal(err)
	}
	// Deleting the last profile cancels the watch, which releases BeforeStart.
	if _, err := w.env.User(w.org.Admin).Profile.DeleteRunnerProfile(context.Background(), connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: profileID})); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the run directory is removed", func() bool {
		_, err := os.Stat(runDir)
		return os.IsNotExist(err)
	})
	if procs := orch.Procs(); len(procs) != 0 {
		t.Fatalf("%d orchestrators started after the watch ended", len(procs))
	}
	if logs := w.env.Logs.String(); !strings.Contains(logs, `"msg":"claude_orchestrator_start_canceled"`) || strings.Contains(logs, `"msg":"claude_orchestrator_started"`) {
		t.Fatal("the canceled launch is not logged as canceled")
	}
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

// realProcessBuildTimeout bounds the go build of the sandrun-api binary. It is
// generous enough for a cold build cache.
const realProcessBuildTimeout = 3 * time.Minute

// buildSandrunAPI builds the sandrun-api binary into bin with the given go
// executable. The build stops when the test ends or after timeout, and a
// failure names the build and keeps its combined output.
func buildSandrunAPI(t *testing.T, goBin, bin string, timeout time.Duration) {
	t.Helper()
	if err := runSandrunAPIBuild(t.Context(), goBin, bin, timeout); err != nil {
		t.Fatal(err)
	}
}

// runSandrunAPIBuild is buildSandrunAPI without the testing dependency.
func runSandrunAPIBuild(parent context.Context, goBin, bin string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, goBin, "build", "-o", bin, "github.com/delinoio/mono/servers/sandrun-api/cmd/sandrun-api")
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("build sandrun-api binary (timeout %v, context error %v): %w\n%s", timeout, ctx.Err(), err, out)
	}
	return nil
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
	// Skip before the build when the fixture database is not configured. The
	// subtests reach the same preflight through newAgentWorld only after the
	// build, so an unset URL would otherwise pay for (and could fail on) a
	// build that cannot be used. SANDRUN_TEST_PREPARED_DATABASE_URL is only
	// set in a supervised child that never runs this test, so URL is the
	// right check.
	dbtest.URL(t)
	bin := filepath.Join(t.TempDir(), "sandrun-api")
	buildSandrunAPI(t, "go", bin, realProcessBuildTimeout)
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
				eventually(t, "the restart record with the orchestrator exit status", func() bool {
					return strings.Contains(w.env.Logs.String(), "exit status 17")
				})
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
// that the exit path flushes. Another goroutine logs the queued lines, so the
// test holds the replacement launch until the sink has the line.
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
			var launches atomic.Int32
			holdReplacement := func(ctx context.Context, _ string) {
				if launches.Add(1) == 1 {
					return
				}
				// The test bounds its own wait for the sink. If that wait
				// fails, the deferred release ends this one.
				select {
				case <-entered:
				case <-release:
				case <-ctx.Done():
				}
			}
			w := newAgentWorld(t, layers.Options{Claude: claude.Options{ClaudePath: script, Start: claude.ExecStart, StopTimeout: 5 * time.Second, BeforeStart: holdReplacement}},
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
			const sinkTimeout = 15 * time.Second
			select {
			case <-entered:
			case <-time.After(sinkTimeout):
				t.Fatalf("the orchestrator output did not reach the stalled sink within %s; logs:\n%s", sinkTimeout, w.env.Logs.String())
			}
			eventually(t, "a replacement orchestrator with a new socket", func() bool {
				b, err := os.ReadFile(filepath.Join(scratch, "restarted"))
				socket := strings.TrimSpace(string(b))
				if err != nil || socket == first {
					return false
				}
				info, err := os.Stat(socket)
				return err == nil && info.Mode()&os.ModeSocket != 0
			})
			if strings.Contains(w.env.Logs.String(), stallMarker) {
				t.Fatal("the stalled line passed the sink before the restart")
			}
			releaseSink()
			eventually(t, "the stalled line in the log", func() bool {
				return strings.Contains(w.env.Logs.String(), stallMarker)
			})
		})
	}
}

// stallingWriter blocks the write of a record that contains stallMarker until
// release closes. slog.JSONHandler holds its mutex during Write, so every other
// record of the handler waits too, as with a stdout pipe that nothing reads.
type stallingWriter struct {
	testenv.SafeBuffer
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (w *stallingWriter) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(stallMarker)) {
		w.once.Do(func() { close(w.entered) })
		<-w.release
	}
	return w.SafeBuffer.Write(p)
}

// newHookedClaudeWorld is a Claude Code world that reports each accepted hook
// connection to accepted.
func newHookedClaudeWorld(t *testing.T, accepted func(), opts ...testenv.Option) *claudeWorld {
	t.Helper()
	orch := claudefake.New(t)
	w := newAgentWorld(t, layers.Options{Claude: claude.Options{Start: orch.Start, HookPath: claudeHookPath, StopTimeout: time.Second,
		OnHookAccepted: func(net.Addr) { accepted() }}}, opts...)
	cw := &claudeWorld{agentWorld: w, orch: orch}
	cw.integrationID = w.createIntegration(t, &sandrunv1.CreateAgentIntegrationRequest{
		Vendor: sandrunv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE, Name: "claude",
		Settings:    &sandrunv1.CreateAgentIntegrationRequest_ClaudeCode{ClaudeCode: &sandrunv1.ClaudeCodeSettings{}},
		Credentials: &sandrunv1.CreateAgentIntegrationRequest_ClaudeCodeCredentials{ClaudeCodeCredentials: &sandrunv1.ClaudeCodeCredentials{EnvironmentKey: claudeEnvKey}},
	})
	cw.profileID = w.createProfile(t, agentProfileProto("claude-agents", cw.integrationID, sandrunv1.GuestOs_GUEST_OS_LINUX, time.Hour))
	cw.proc(t)
	return cw
}

// spawnInBackground runs one spawn hook and closes the returned channel when
// the hook exits.
func spawnInBackground(t *testing.T, p *claudefake.Proc, orderID string) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, _, err := p.SpawnErr(claudefake.Spawn{OrderID: orderID, SessionID: "session_" + orderID, WorkOrder: claudeWorkOrder}); err != nil {
			t.Error(err)
		}
	}()
	return done
}

// TestClaudeRestartWithStalledLogHandler checks that an orchestrator output
// line that blocks the writer of the JSON handler, and with it every record of
// that handler, does not hold the restarts after crashes, also while a spawn
// hook waits for the sink.
func TestClaudeRestartWithStalledLogHandler(t *testing.T) {
	t.Parallel()
	sink := &stallingWriter{entered: make(chan struct{}), release: make(chan struct{})}
	accepted := make(chan struct{}, 1)
	w := newHookedClaudeWorld(t, func() { accepted <- struct{}{} }, testenv.Option(func(o *app.Options) {
		o.Logger = slog.New(slog.NewJSONHandler(sink, nil))
	}))
	// Release before the environment shuts down, whatever happens.
	releaseSink := sync.OnceFunc(func() { close(sink.release) })
	defer releaseSink()

	p := w.proc(t)
	if _, err := p.Spec.Stdout.Write([]byte(stallMarker + "\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sink.entered:
	case <-time.After(15 * time.Second):
		t.Fatal("the orchestrator output did not reach the stalled sink")
	}
	// Storing the request writes records, so this hook waits for the sink.
	hook := spawnInBackground(t, p, "stalled")
	select {
	case <-accepted:
	case <-time.After(15 * time.Second):
		t.Fatal("sandrun-api did not accept the hook")
	}
	// The second crash also covers the start record of a replacement.
	for started := 2; started <= 3; started++ {
		w.proc(t).Crash()
		eventually(t, "a replacement orchestrator", func() bool { return len(w.orch.Procs()) == started && len(w.orch.Running()) == 1 })
	}

	releaseSink()
	<-hook
	eventually(t, "the queued records", func() bool {
		logs := sink.String()
		return strings.Contains(logs, stallMarker) &&
			strings.Count(logs, `"msg":"claude_orchestrator_restart"`) == 2 &&
			strings.Count(logs, `"msg":"claude_orchestrator_started"`) == 3
	})
}

// TestClaudeStopJoinsHooksOfCrashedOrchestrator checks that a hook that still
// runs does not hold the restart after a crash, and that the watcher that stops
// later does not return before that hook ended.
func TestClaudeStopJoinsHooksOfCrashedOrchestrator(t *testing.T) {
	t.Parallel()
	accepted, release := make(chan struct{}), make(chan struct{})
	releaseHook := sync.OnceFunc(func() { close(release) })
	w := newHookedClaudeWorld(t, func() {
		close(accepted)
		<-release
	})
	defer releaseHook()

	p := w.proc(t)
	hook := spawnInBackground(t, p, "held")
	select {
	case <-accepted:
	case <-time.After(15 * time.Second):
		t.Fatal("sandrun-api did not accept the hook")
	}
	p.Crash()
	eventually(t, "a replacement orchestrator", func() bool { return len(w.orch.Procs()) == 2 && len(w.orch.Running()) == 1 })

	replacement := w.proc(t)
	if _, err := w.env.User(w.org.Admin).Profile.DeleteRunnerProfile(t.Context(), connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: w.profileID})); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the replacement stops", replacement.Exited)
	// Absence has no event to wait for. A watcher that does not wait for the
	// hook returns within this window.
	time.Sleep(200 * time.Millisecond)
	if strings.Contains(w.env.Logs.String(), `"msg":"vendor_watch_stopped"`) {
		t.Fatal("the watcher returned while a hook of the crashed orchestrator ran")
	}
	releaseHook()
	<-hook
	eventually(t, "the stopped watcher", func() bool {
		return strings.Contains(w.env.Logs.String(), `"msg":"vendor_watch_stopped"`)
	})
}
