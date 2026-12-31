// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
	rpc "github.com/delinoio/mono/protos/delino/sandflow/v1/sandflowv1connect"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/sandflow-api/internal/engine"
)

func inlineProgram(t *testing.T) *v1.SubmitProgramRequest {
	return &v1.SubmitProgramRequest{OrganizationId: actor.OrganizationID, RequestId: id(t), Name: "Deploy", Source: "export default async function run(input: string) { return input }", InputJson: `"ok"`}
}

func TestProgramDeliveryAndHistory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	billing := &testBilling{}
	s := &Service{DB: database(t), Billing: billing, Archive: new(archiveFixture)}
	c := client(t, s)
	m := inlineProgram(t)
	bad := proto.CloneOf(m)
	bad.RequestId = "0191BAAB-7179-75EC-A104-9CC1645730CA"
	if _, err := c.SubmitProgram(ctx, request(bad)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatal(err)
	}
	type delivery struct {
		res *connect.Response[v1.SubmitProgramResponse]
		err error
	}
	done := make(chan delivery, 4)
	for range cap(done) {
		go func() { res, err := c.SubmitProgram(ctx, request(proto.CloneOf(m))); done <- delivery{res, err} }()
	}
	var run *v1.Run
	for range cap(done) {
		result := <-done
		if result.err != nil {
			t.Fatal(result.err)
		}
		if run != nil && !proto.Equal(run, result.res.Msg.Run) {
			t.Fatal("concurrent retries created different runs")
		}
		run = result.res.Msg.Run
	}
	if run.Status != v1.Status_STATUS_RUNNING || run.Steps[0].Kind != v1.Kind_KIND_SCRIPT {
		t.Fatal(run)
	}
	list, err := c.ListWorkflows(ctx, request(&v1.ListWorkflowsRequest{}))
	if err != nil || len(list.Msg.Workflows) != 0 {
		t.Fatal("inline workflow leaked into library", err)
	}
	if _, err := c.StartRun(ctx, request(&v1.StartRunRequest{WorkflowId: run.WorkflowId, RequestId: id(t)})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatal("started inline definition", err)
	}
	billing.err = errors.New("billing unavailable")
	if _, err := c.SubmitProgram(ctx, request(inlineProgram(t))); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatal(err)
	}
	changed := proto.CloneOf(m)
	changed.Source += " "
	if _, err := c.SubmitProgram(ctx, request(changed)); connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Fatal(err)
	}
	watch, err := c.WatchRun(ctx, request(&v1.WatchRunRequest{RunId: run.RunId}))
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close()
	if !watch.Receive() || !proto.Equal(watch.Msg().GetRun(), run) {
		t.Fatal("missing initial snapshot", watch.Err())
	}
	stopped, err := c.Intervene(ctx, request(&v1.InterveneRequest{RunId: run.RunId, Action: v1.Action_ACTION_CANCEL}))
	if err != nil {
		t.Fatal(err)
	}
	if !watch.Receive() || !proto.Equal(watch.Msg().GetRun(), stopped.Msg.Run) || watch.Receive() || watch.Err() != nil {
		t.Fatal("missing terminal snapshot", watch.Err())
	}
	if err := s.archiveNext(ctx); err != nil || s.Archive.(*archiveFixture).key == "" {
		t.Fatal("inline archive", err)
	}
	retry, err := c.SubmitProgram(ctx, request(m))
	if err != nil || !proto.Equal(retry.Msg.Run, stopped.Msg.Run) {
		t.Fatal("lost prior delivery", err)
	}
}

func TestNamedEventDelivery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := &Service{DB: database(t)}
	c := client(t, s)
	started, err := c.SubmitProgram(ctx, request(inlineProgram(t)))
	if err != nil {
		t.Fatal(err)
	}
	run := started.Msg.Run
	var state execution
	var raw []byte
	if err := s.DB.Pool.QueryRow(ctx, "SELECT state FROM runs WHERE run_id=$1", run.RunId).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	state.Run.Status = engine.StatusWaiting
	state.Run.Steps[0].Status = engine.StatusSucceeded
	for _, event := range []string{"release", "release", "release", "other"} {
		state.Run.Steps = append(state.Run.Steps, engine.Step{ID: id(t), Kind: engine.KindEvent, Name: "display name", Payload: json.RawMessage(`{"event":"` + event + `"}`), Status: engine.StatusWaiting, Attempts: []engine.Attempt{{ID: id(t)}}})
	}
	raw, summary, err := encode(state)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Pool.Exec(ctx, "UPDATE runs SET state=$1,summary=$2,due_at=NULL WHERE run_id=$3", raw, summary, run.RunId); err != nil {
		t.Fatal(err)
	}
	msg := &v1.SendEventRequest{RunId: run.RunId, EventName: "release", StepId: &state.Run.Steps[1].ID, ValueJson: "null"}
	first, err := c.SendEvent(ctx, request(msg))
	if err != nil || first.Msg.Run.Steps[1].ResultJson != "null" || first.Msg.Run.Steps[2].Status != v1.Status_STATUS_WAITING {
		t.Fatal("targeted delivery", err)
	}
	if _, err := c.SendEvent(ctx, request(msg)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatal("stale step", err)
	}
	msg.StepId = nil
	msg.ValueJson = "123456789012345678901234567890"
	many, err := c.SendEvent(ctx, request(msg))
	if err != nil || many.Msg.Run.Steps[2].ResultJson != msg.ValueJson || many.Msg.Run.Steps[3].ResultJson != msg.ValueJson || many.Msg.Run.Status != v1.Status_STATUS_WAITING {
		t.Fatal("broadcast delivery", err)
	}
	msg.EventName = "other"
	last, err := c.SendEvent(ctx, request(msg))
	if err != nil || last.Msg.Run.Status != v1.Status_STATUS_RUNNING {
		t.Fatal("did not wake", err)
	}
}

func asKey[T any](secret string, msg *T) *connect.Request[T] {
	req := request(msg)
	req.Header().Set("Authorization", "Bearer "+secret)
	return req
}

func TestPersonalKeys(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	org := actor.OrganizationID
	directory := &directoryFixture{organization: org, member: id(t)}
	s := &Service{DB: database(t), Access: directory, Billing: &testBilling{}}
	srv := httptest.NewServer(s.Handler(identities{}))
	defer srv.Close()
	keys := rpc.NewApiKeyServiceClient(srv.Client(), srv.URL)
	c := rpc.NewWorkflowServiceClient(srv.Client(), srv.URL)
	create := &v1.CreateApiKeyRequest{OrganizationId: org, Name: "CI", ExpiresAt: timestamppb.New(time.Now().Add(-time.Hour))}
	if _, err := keys.CreateApiKey(ctx, request(create)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatal(err)
	}
	create.ExpiresAt = timestamppb.New(time.Now().Add(time.Hour))
	issue := func() *v1.CreateApiKeyResponse {
		r, err := keys.CreateApiKey(ctx, request(create))
		if err != nil {
			t.Fatal(err)
		}
		secret := r.Msg.Secret
		raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(secret, keyPrefix))
		if err != nil || len(raw) != 32 || !strings.HasPrefix(secret, keyPrefix) || !strings.HasPrefix(secret, r.Msg.ApiKey.DisplayPrefix) || r.Msg.ApiKey.DisplayPrefix == secret {
			t.Fatal("invalid secret or display prefix")
		}
		var count int
		digest := sha256.Sum256([]byte(secret))
		if err := s.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM personal_api_keys WHERE secret_hash=$1", digest[:]).Scan(&count); err != nil || count != 1 {
			t.Fatal(err)
		}
		return r.Msg
	}
	k := issue()
	list := &v1.ListApiKeysRequest{OrganizationId: org}
	revoke := &v1.RevokeApiKeyRequest{OrganizationId: org, ApiKeyId: k.ApiKey.ApiKeyId}
	if _, err := keys.ListApiKeys(ctx, asKey(k.Secret, list)); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal(err)
	}
	if _, err := keys.CreateApiKey(ctx, asKey(k.Secret, create)); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal(err)
	}
	if _, err := keys.RevokeApiKey(ctx, asKey(k.Secret, revoke)); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal(err)
	}
	program, err := c.SubmitProgram(ctx, asKey(k.Secret, inlineProgram(t)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetRun(ctx, request(&v1.GetRunRequest{RunId: program.Msg.Run.RunId})); err != nil {
		t.Fatal(err)
	}
	listed, err := keys.ListApiKeys(ctx, request(list))
	if err != nil || len(listed.Msg.ApiKeys) != 1 || listed.Msg.ApiKeys[0].LastUsedAt == nil || strings.Contains(listed.Msg.String(), k.Secret) {
		t.Fatal("invalid metadata", err)
	}
	revoked, err := keys.RevokeApiKey(ctx, request(revoke))
	if err != nil || revoked.Msg.ApiKey.State != v1.ApiKeyState_API_KEY_STATE_REVOKED {
		t.Fatal(err)
	}
	use := func(secret string) error {
		_, err := c.ListWorkflows(ctx, asKey(secret, &v1.ListWorkflowsRequest{}))
		return err
	}
	if connect.CodeOf(use(k.Secret)) != connect.CodeUnauthenticated {
		t.Fatal("revoked key accepted")
	}
	k = issue()
	if _, err := s.DB.Pool.Exec(ctx, "UPDATE personal_api_keys SET expires_at=now() WHERE api_key_id=$1", k.ApiKey.ApiKeyId); err != nil {
		t.Fatal(err)
	}
	if connect.CodeOf(use(k.Secret)) != connect.CodeUnauthenticated {
		t.Fatal("expired key accepted")
	}
	k = issue()
	directory.checkErr = productaccess.ErrUnavailable
	if connect.CodeOf(use(k.Secret)) != connect.CodeUnavailable {
		t.Fatal("directory failure ignored")
	}
	directory.checkErr = nil
	if err := use(k.Secret); err != nil {
		t.Fatal(err)
	}
	directory.member = id(t)
	if connect.CodeOf(use(k.Secret)) != connect.CodePermissionDenied || connect.CodeOf(use(k.Secret)) != connect.CodeUnauthenticated {
		t.Fatal("old membership key not revoked")
	}
	k = issue()
	directory.checkErr = productaccess.ErrDenied
	if connect.CodeOf(use(k.Secret)) != connect.CodePermissionDenied {
		t.Fatal("grant denial ignored")
	}
	directory.checkErr = nil
	if connect.CodeOf(use(k.Secret)) != connect.CodeUnauthenticated {
		t.Fatal("key survived departure")
	}
}

func TestWatchRunRechecksPersonalKey(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	s := &Service{DB: database(t), Access: testAccess{member: id(t)}, Billing: &testBilling{}}
	srv := httptest.NewServer(s.Handler(identities{}))
	defer srv.Close()
	keys := rpc.NewApiKeyServiceClient(srv.Client(), srv.URL)
	c := rpc.NewWorkflowServiceClient(srv.Client(), srv.URL)
	k, err := keys.CreateApiKey(ctx, request(&v1.CreateApiKeyRequest{OrganizationId: actor.OrganizationID, Name: "watcher"}))
	if err != nil {
		t.Fatal(err)
	}
	run, err := c.SubmitProgram(ctx, request(inlineProgram(t)))
	if err != nil {
		t.Fatal(err)
	}
	stream, err := c.WatchRun(ctx, asKey(k.Msg.Secret, &v1.WatchRunRequest{RunId: run.Msg.Run.RunId}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if !stream.Receive() || stream.Msg().GetRun() == nil {
		t.Fatal(stream.Err())
	}
	if _, err := keys.RevokeApiKey(ctx, request(&v1.RevokeApiKeyRequest{OrganizationId: actor.OrganizationID, ApiKeyId: k.Msg.ApiKey.ApiKeyId})); err != nil {
		t.Fatal(err)
	}
	if stream.Receive() || connect.CodeOf(stream.Err()) != connect.CodeUnauthenticated {
		t.Fatal("watch did not recheck key", stream.Err())
	}
}
