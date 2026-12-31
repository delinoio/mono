// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/cmds/delino/internal/signin"
	"github.com/delinoio/mono/cmds/delino/internal/signin/signintest"
	"github.com/delinoio/mono/go/uuidv7"
	crew "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	ca "github.com/delinoio/mono/protos/delino/sandcrew/v1/sandcrewv1connect"
	flow "github.com/delinoio/mono/protos/delino/sandflow/v1"
	fa "github.com/delinoio/mono/protos/delino/sandflow/v1/sandflowv1connect"
)

func handle[I, O any](mux *http.ServeMux, path string, fn func(*I) *O) {
	mux.Handle(path, connect.NewUnaryHandler(path, func(_ context.Context, r *connect.Request[I]) (*connect.Response[O], error) {
		return connect.NewResponse(fn(r.Msg)), nil
	}))
}

func serviceCLI(t *testing.T, mux *http.ServeMux, service string) func(string, ...string) result {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-key" || r.Header.Get("Delino-Organization-Id") != "org" {
			t.Error("wrong service headers")
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	env := plainEnv(t)
	prefix := strings.ToUpper(service)
	env[prefix+"_API_KEY"] = "fixture-key"
	env[prefix+"_API_URL"] = server.URL
	env[prefix+"_ORG"] = "org"
	return func(stdin string, args ...string) result {
		t.Helper()
		var out, diag bytes.Buffer
		code := Run(t.Context(), Env{Args: append([]string{service}, args...), Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &diag, LookupEnv: func(name string) (string, bool) { v, ok := env[name]; return v, ok }})
		if strings.Contains(out.String()+diag.String(), "fixture-key") {
			t.Fatal("printed service credential")
		}
		return result{code, out.String(), diag.String()}
	}
}

func TestSandCrewSessionModes(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	calls := make(chan *crew.CreateSessionRequest, 3)
	handle(mux, ca.SessionServiceCreateSessionProcedure, func(m *crew.CreateSessionRequest) *crew.CreateSessionResponse {
		calls <- m
		return &crew.CreateSessionResponse{Session: &crew.Session{SessionId: "session", Label: "evil\x1b[2J\n"}}
	})
	call := serviceCLI(t, mux, "sandcrew")
	schema := filepath.Join(t.TempDir(), "schema.json")
	if err := os.WriteFile(schema, []byte(`{"type":"object"}`), 0600); err != nil {
		t.Fatal(err)
	}
	r := call("from stdin", "--verbose", "session", "create", "--vendor", "claude-code", "--os", "linux", "--image", "linux", "--vcpu", "2", "--disk", "20", "--memory", "4096", "--priority", "high", "--max-queue-wait", "2m", "--workspace", "/w", "--permission-mode", "ask", "--secret", "one", "--secret", "two", "--fallback-vendor", "openai-codex", "--output-schema-file", schema, "--label", "review")
	if r.code != 0 || !strings.Contains(r.stdout, `evil\x1b[2J\n`) || !strings.Contains(r.stderr, "CreateSession") || strings.Contains(r.stderr, "from stdin") {
		t.Fatal(r)
	}
	m := <-calls
	spec := m.SandboxSpec
	if m.OrganizationId != "org" || !uuidv7.Valid(m.ClientRequestId) || m.FirstMessage != "from stdin" || m.Label != "review" || m.PermissionMode != crew.PermissionMode_PERMISSION_MODE_ASK || len(m.SessionSecretIds) != 2 || len(m.FallbackVendors) != 1 || m.OutputSchemaJson != `{"type":"object"}` || spec.GetBaseImage() != crew.GuestOs_GUEST_OS_LINUX || spec.VcpuCount != 2 || spec.MemoryMib != 4096 || spec.DiskGib != 20 || spec.Priority != crew.SandboxPriority_SANDBOX_PRIORITY_HIGH || spec.MaxQueueWait.AsDuration() != 2*time.Minute || spec.WorkspacePath != "/w" {
		t.Fatal(m)
	}
	r = call("", "session", "attach", "existing", "--vendor", "openai-codex", "--workspace", "/src", "--message", "hello", "--output", "json")
	if r.code != 0 || !json.Valid([]byte(r.stdout)) || !strings.Contains(r.stdout, `"session_id":"session"`) {
		t.Fatal(r)
	}
	if m := <-calls; m.ExistingSandboxId != "existing" || m.SandboxSpec != nil || m.WorkspacePath != "/src" || m.FirstMessage != "hello" {
		t.Fatal(m)
	}
	if r := call("", "session", "create", "--profile", "old", "--vendor", "openai-codex", "--message", "hi"); r.code != 0 {
		t.Fatal(r)
	}
	if m := <-calls; m.RunnerProfileId != "old" || m.SandboxSpec != nil {
		t.Fatal(m)
	}
}

func TestSandCrewPrivateInput(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	const private = "private-value"
	handle(mux, ca.CredentialServiceSetVendorCredentialProcedure, func(m *crew.SetVendorCredentialRequest) *crew.SetVendorCredentialResponse {
		if string(m.Value) != private || m.Scope != crew.CredentialScope_CREDENTIAL_SCOPE_USER || m.Kind != crew.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_API_KEY {
			t.Error("wrong credential request")
		}
		return &crew.SetVendorCredentialResponse{Credential: &crew.VendorCredential{VendorCredentialId: "cred"}}
	})
	const path = ca.CredentialServiceSetSessionSecretProcedure
	mux.Handle(path, connect.NewUnaryHandler(path, func(_ context.Context, r *connect.Request[crew.SetSessionSecretRequest]) (*connect.Response[crew.SetSessionSecretResponse], error) {
		if r.Msg.Value != private {
			t.Error("wrong file value")
		}
		if r.Msg.Name == "BAD" {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New(private))
		}
		return connect.NewResponse(&crew.SetSessionSecretResponse{Secret: &crew.SessionSecret{Name: r.Msg.Name}}), nil
	}))
	call := serviceCLI(t, mux, "sandcrew")
	file := filepath.Join(t.TempDir(), "input")
	if err := os.WriteFile(file, []byte(private), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		code int
		args []string
	}{
		{0, []string{"credential", "set", "--vendor", "claude-code", "--verbose"}},
		{0, []string{"secret", "set", "--name", "OK", "--value-file", file, "--output=json"}},
		{1, []string{"secret", "set", "--name", "BAD", "--verbose"}},
		{2, []string{"secret", "set", "--name", "BAD", "--value=" + private}},
		{2, []string{"credential", "set", "--vendor", "claude-code", "--value", private}},
	} {
		r := call(private+"\n", tc.args...)
		if r.code != tc.code || strings.Contains(r.stdout+r.stderr, private) {
			t.Errorf("unexpected status %d or private output", r.code)
		}
	}
}

func TestSandFlowRun(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	const source = "export default async function run(){return 1}"
	run := &flow.Run{RunId: "run", Status: flow.Status_STATUS_RUNNING}
	handle(mux, fa.WorkflowServiceSubmitProgramProcedure, func(m *flow.SubmitProgramRequest) *flow.SubmitProgramResponse {
		if m.OrganizationId != "org" || m.Source != source || m.InputJson != "true" || m.Name != "test" || !uuidv7.Valid(m.RequestId) || m.GetDefaultVendor() != flow.Vendor_VENDOR_OPENAI_CODEX {
			t.Error(m)
		}
		return &flow.SubmitProgramResponse{Run: run}
	})
	const path = fa.WorkflowServiceWatchRunProcedure
	mux.Handle(path, connect.NewServerStreamHandler(path, func(_ context.Context, r *connect.Request[flow.WatchRunRequest], s *connect.ServerStream[flow.WatchRunResponse]) error {
		if r.Msg.RunId != "run" {
			t.Error(r.Msg)
		}
		if err := s.Send(&flow.WatchRunResponse{Event: &flow.WatchRunResponse_Keepalive{Keepalive: &flow.Keepalive{}}}); err != nil {
			return err
		}
		for _, v := range []*flow.Run{run, {RunId: "run", Status: flow.Status_STATUS_SUCCEEDED}} {
			if err := s.Send(&flow.WatchRunResponse{Event: &flow.WatchRunResponse_Run{Run: v}}); err != nil {
				return err
			}
		}
		return nil
	}))
	handle(mux, fa.WorkflowServiceSendEventProcedure, func(m *flow.SendEventRequest) *flow.SendEventResponse {
		if m.RunId != "run" || m.EventName != "ready" || m.GetStepId() != "step" || m.ValueJson != "true" {
			t.Error(m)
		}
		return &flow.SendEventResponse{Run: run}
	})
	handle(mux, fa.WorkflowServiceInterveneProcedure, func(m *flow.InterveneRequest) *flow.InterveneResponse {
		if m.RunId != "run" || !(m.Action == flow.Action_ACTION_APPROVE && m.StepId == "step" || m.Action == flow.Action_ACTION_CANCEL && m.StepId == "") {
			t.Error(m)
		}
		return &flow.InterveneResponse{Run: run}
	})
	call := serviceCLI(t, mux, "sandflow")
	args := []string{"run", "submit", "--name", "test", "--input-json", "true", "--vendor", "openai-codex", "--output=json"}
	r := call(source, append(args, "--wait")...)
	if r.code != 0 || strings.Count(r.stdout, "\n") != 2 || !strings.Contains(r.stdout, "STATUS_SUCCEEDED") {
		t.Fatal(r)
	}
	file := filepath.Join(t.TempDir(), "run.ts")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		append(args, "--file", file), {"run", "watch", "run"}, {"run", "event", "run", "--name", "ready", "--step-id", "step", "--value-json", "true"},
		{"run", "intervene", "run", "--action", "approve", "--step-id", "step"}, {"run", "cancel", "run"},
	} {
		if r := call("", args...); r.code != 0 || !strings.Contains(r.stdout, "STATUS_RUNNING") {
			t.Error(r)
		}
	}
}

func TestSandServiceKeys(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	handle(mux, ca.ApiKeyServiceCreateApiKeyProcedure, func(m *crew.CreateApiKeyRequest) *crew.CreateApiKeyResponse {
		if m.Name != "name" || m.ExpiresAt == nil {
			t.Error(m)
		}
		return &crew.CreateApiKeyResponse{ApiKey: &crew.ApiKey{ApiKeyId: "created"}, Secret: "new-secret"}
	})
	handle(mux, fa.ApiKeyServiceCreateApiKeyProcedure, func(m *flow.CreateApiKeyRequest) *flow.CreateApiKeyResponse {
		if m.Name != "name" || m.ExpiresAt == nil {
			t.Error(m)
		}
		return &flow.CreateApiKeyResponse{ApiKey: &flow.ApiKey{ApiKeyId: "created"}, Secret: "new-secret"}
	})
	handle(mux, ca.ApiKeyServiceListApiKeysProcedure, func(m *crew.ListApiKeysRequest) *crew.ListApiKeysResponse {
		if m.OrganizationId != "org" || m.PageToken != "p" {
			t.Error(m)
		}
		return &crew.ListApiKeysResponse{ApiKeys: []*crew.ApiKey{{ApiKeyId: "created", Name: "key"}}}
	})
	handle(mux, fa.ApiKeyServiceListApiKeysProcedure, func(m *flow.ListApiKeysRequest) *flow.ListApiKeysResponse {
		if m.OrganizationId != "org" || m.PageToken != "p" {
			t.Error(m)
		}
		return &flow.ListApiKeysResponse{ApiKeys: []*flow.ApiKey{{ApiKeyId: "created", Name: "key"}}}
	})
	handle(mux, ca.ApiKeyServiceRevokeApiKeyProcedure, func(m *crew.RevokeApiKeyRequest) *crew.RevokeApiKeyResponse {
		if m.OrganizationId != "org" || m.ApiKeyId != "created" {
			t.Error(m)
		}
		return &crew.RevokeApiKeyResponse{ApiKey: &crew.ApiKey{ApiKeyId: m.ApiKeyId, State: crew.ApiKeyState_API_KEY_STATE_REVOKED}}
	})
	handle(mux, fa.ApiKeyServiceRevokeApiKeyProcedure, func(m *flow.RevokeApiKeyRequest) *flow.RevokeApiKeyResponse {
		if m.OrganizationId != "org" || m.ApiKeyId != "created" {
			t.Error(m)
		}
		return &flow.RevokeApiKeyResponse{ApiKey: &flow.ApiKey{ApiKeyId: m.ApiKeyId, State: flow.ApiKeyState_API_KEY_STATE_REVOKED}}
	})
	for _, svc := range []string{"sandcrew", "sandflow"} {
		call := serviceCLI(t, mux, svc)
		r := call("", "api-key", "create", "--name", "name", "--expires-in", "30d")
		if r.code != 0 || r.stdout != "new-secret\n" || !strings.Contains(r.stderr, "created") || strings.Contains(r.stderr, "new-secret") {
			t.Fatal(r)
		}
		r = call("", "--output", "json", "api-key", "create", "--name", "name", "--expires-in", "30d")
		if r.code != 0 || !json.Valid([]byte(r.stdout)) || strings.Count(r.stdout, "new-secret") != 1 || r.stderr != "" {
			t.Fatal(r)
		}
		r = call("", "api-key", "list", "--page-token", "p")
		if r.code != 0 || !strings.Contains(r.stdout, "created") {
			t.Fatal(r)
		}
		r = call("", "api-key", "revoke", "created", "--output=json")
		if r.code != 0 || !strings.Contains(r.stdout, "API_KEY_STATE_REVOKED") {
			t.Fatal(r)
		}

	}
}

func TestSandCommandValidation(t *testing.T) {
	t.Parallel()
	env := plainEnv(t)
	env["SANDCREW_ORG"] = "org"
	env["SANDFLOW_ORG"] = "org"
	for _, line := range []string{
		"sandcrew secret set --name KEY --value-file=", "sandflow run submit --name p --file=", "sandcrew session attach sb --os linux", "sandcrew session attach sb --vendor nope", "sandcrew session create --vendor claude-code --profile old --os linux",
		"sandcrew session create --vendor claude-code --os linux --vcpu -1 --disk 4 --memory 42", "sandcrew session create --vendor claude-code --profile p --permission-mode read-only --secret id",
		"sandflow run submit --name test --input-json [", "sandflow run event id --name missing", "sandflow run intervene id --action nope", "sandflow run cancel id extra", "sandcrew org list --output yaml", "sandcrew api-key list --api-url https://user:private@host",
	} {
		r := run(t.Context(), env, strings.Fields(line)...)
		if r.code != 2 || r.stdout != "" || strings.Contains(r.stderr, "private") {
			t.Errorf("%s: %+v", line, r)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if r := run(ctx, env, "sandcrew", "session", "list"); r.code != 130 {
		t.Fatal(r)
	}
}

func TestSandFlowLoginAndSavedOrganization(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	const path = fa.WorkflowServiceListWorkflowsProcedure
	mux.Handle(path, connect.NewUnaryHandler(path, func(_ context.Context, r *connect.Request[flow.ListWorkflowsRequest]) (*connect.Response[flow.ListWorkflowsResponse], error) {
		if r.Header().Get("Delino-Organization-Id") != "saved" || r.Header().Get("Authorization") != "Bearer login-token" {
			t.Error("wrong saved organization or access token")
		}
		return connect.NewResponse(&flow.ListWorkflowsResponse{}), nil
	}))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	env := plainEnv(t)
	env["SANDFLOW_API_URL"] = srv.URL
	dir := env[signin.EnvConfigDir]
	signintest.NewLogto(t).SignIn(t, dir, map[string]string{signin.SandFlow.Resource: "login-token"})
	if err := os.Mkdir(filepath.Join(dir, "sandflow"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sandflow", "config.json"), []byte(`{"organization_id":"saved"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if r := run(t.Context(), env, "sandflow", "workflow", "list", "--output=json"); r.code != 0 || r.stdout != "{\"workflows\":[]}\n" {
		t.Fatal(r)
	}
	if code := Run(t.Context(), Env{Args: []string{"sandflow", "help"}, Stdout: io.Discard, Stderr: io.Discard}); code != 0 {
		t.Fatal(code)
	}
}

func TestOldLoginGuidanceForSecretInput(t *testing.T) {
	t.Parallel()
	env := plainEnv(t)
	env["SANDCREW_ORG"] = "org"
	signintest.Store(t, env[signin.EnvConfigDir], "https://login.example", "session", "refresh", []string{signin.OwnSand.Resource, signin.SandRun.Resource}, nil)
	var out, diag bytes.Buffer
	code := Run(t.Context(), Env{Args: []string{"sandcrew", "secret", "set", "--name", "KEY"}, Stdin: strings.NewReader("do-not-print"), Stdout: &out, Stderr: &diag, LookupEnv: func(k string) (string, bool) { v, ok := env[k]; return v, ok }})
	if code != 1 || out.Len() != 0 || !strings.Contains(diag.String(), "delino login") || strings.Contains(diag.String(), "do-not-print") {
		t.Fatalf("unexpected secret input diagnostic (exit %d)", code)
	}
}
