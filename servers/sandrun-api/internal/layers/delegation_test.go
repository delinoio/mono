// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/internal/ratelimit"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/auth"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

const serviceID = "sandcrew-test"

// Keep the fixture's user tokens for setup. Machine tokens go through the
// production validator, including signature, audience and scope checks.
type delegationValidator struct {
	users  api.TokenValidator
	signed *auth.LogtoValidator
}

func (v delegationValidator) Validate(ctx context.Context, raw string) (logtojwt.Token, error) {
	if strings.HasPrefix(raw, testenv.UserTokenPrefix) {
		return v.users.Validate(ctx, raw)
	}
	return v.signed.Validate(ctx, raw)
}

func delegationTokens(t *testing.T) (testenv.Option, string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	const kid, issuer, audience = "test", "https://test.invalid/oidc", "https://sandrun.api.delino.io"
	keys, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: kid, Algorithm: string(jose.ES384), Use: "sig"}}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(keys) }))
	t.Cleanup(srv.Close)
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES384, Key: key}, (&jose.SignerOptions{}).WithHeader("kid", kid).WithType("at+jwt"))
	if err != nil {
		t.Fatal(err)
	}
	sign := func(scope string) string {
		raw, err := jwt.Signed(signer).Claims(map[string]any{
			"iss": issuer, "aud": audience, "exp": time.Now().Add(time.Hour).Unix(),
			"sub": serviceID, "client_id": serviceID, "scope": scope,
		}).Serialize()
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	return func(o *app.Options) {
		o.Logto = delegationValidator{o.Logto, auth.NewLogtoValidator(auth.LogtoConfig{Issuer: issuer, Audience: audience, JWKSURL: srv.URL})}
	}, sign("sandrun:act-for-user"), sign("sandrun:use")
}

func actingAs[T any](user string, msg *T) *connect.Request[T] {
	req := connect.NewRequest(msg)
	req.Header().Set("Delino-Acting-User", user)
	return req
}

// Exercise the live Connect handlers for every method in the schema. On an
// allowed RPC, an outsider reaches the membership check (or sees an empty list).
func TestDelegationRPCMatrix(t *testing.T) {
	t.Parallel()
	opt, token, unscoped := delegationTokens(t)
	w := newWorld(t, opt)
	_, key := w.env.NewAPIKey(w.org.ID, w.org.Owner)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	var methods []protoreflect.MethodDescriptor
	protoregistry.GlobalFiles.RangeFilesByPackage("delino.sandrun.v1", func(file protoreflect.FileDescriptor) bool {
		for i := 0; i < file.Services().Len(); i++ {
			rpcs := file.Services().Get(i).Methods()
			for j := 0; j < rpcs.Len(); j++ {
				methods = append(methods, rpcs.Get(j))
			}
		}
		return true
	})
	if len(methods) == 0 {
		t.Fatal("no SandRun RPCs registered")
	}
	for _, method := range methods {
		service := method.Parent()
		path := "/" + string(service.FullName()) + "/" + string(method.Name())
		client := connect.NewClient[dynamicpb.Message, emptypb.Empty](w.env.Server.Client(), w.env.Server.URL+path)
		call := func(bearer string, users ...string) error {
			msg := dynamicpb.NewMessage(method.Input())
			if field := method.Input().Fields().ByName("organization_id"); field != nil {
				msg.Set(field, protoreflect.ValueOfString(w.org.ID))
			}
			req := connect.NewRequest(msg)
			req.Header().Set("Authorization", "Bearer "+bearer)
			for _, user := range users {
				req.Header().Add("Delino-Acting-User", user)
			}
			if !method.IsStreamingServer() {
				_, err := client.CallUnary(ctx, req)
				return err
			}
			stream, err := client.CallServerStream(ctx, req)
			if err != nil {
				return err
			}
			defer stream.Close()
			for stream.Receive() {
			}
			return stream.Err()
		}
		if service.Name() == "AgentIntegrationService" {
			wantCode(t, path, call(testenv.UserTokenPrefix+w.org.Owner), connect.CodeUnimplemented)
			continue
		}
		want := connect.CodePermissionDenied
		switch {
		case service.Name() == "DevSessionService", method.FullName() == "delino.sandrun.v1.OrganizationService.GetOrganization":
			want = connect.CodeNotFound
		case method.FullName() == "delino.sandrun.v1.OrganizationService.ListOrganizations":
			want = 0
		}
		wantCode(t, path, call(token, "outsider"), want)
		wantCode(t, path+" missing scope", call(unscoped, "outsider"), connect.CodeUnauthenticated)
		wantCode(t, path+" missing user", call(token), connect.CodeUnauthenticated)
		wantCode(t, path+" empty user", call(token, ""), connect.CodeUnauthenticated)
		wantCode(t, path+" long user", call(token, strings.Repeat("a", 129)), connect.CodeUnauthenticated)
		wantCode(t, path+" control", call(token, "a\u0085b"), connect.CodeUnauthenticated)
		wantCode(t, path+" duplicate", call(token, w.org.Owner, w.org.Member), connect.CodeUnauthenticated)
		wantCode(t, path+" user token", call(testenv.UserTokenPrefix+w.org.Owner, ""), connect.CodeInvalidArgument)
		wantCode(t, path+" personal key", call(key, w.org.Member), connect.CodeInvalidArgument)
	}
	t.Logf("checked %d RPCs", len(methods))
}

func TestDelegatedSession(t *testing.T) {
	t.Parallel()
	opt, token, _ := delegationTokens(t)
	fake := ownsandfake.New()
	w := newWorkWorldWithOptions(t, fake, layers.Options{OwnSand: fake}, opt)
	ctx, cancel := context.WithTimeout(t.Context(), testenv.FixtureRPCTimeout())
	defer cancel()
	org := w.org
	service := w.env.Bearer(token)
	w.env.NewOrg("other")
	list, err := service.Organization.ListOrganizations(ctx, actingAs(org.Member, &sandrunv1.ListOrganizationsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if got := list.Msg.GetOrganizations(); len(got) != 1 || got[0].GetOrganizationId() != org.ID || got[0].GetCallerRole() != sandrunv1.Role_ROLE_MEMBER {
		t.Fatalf("member organizations = %v", got)
	}
	read, err := service.Organization.GetOrganization(ctx, actingAs(org.Admin, &sandrunv1.GetOrganizationRequest{OrganizationId: org.ID}))
	if err != nil || read.Msg.GetOrganization().GetCallerRole() != sandrunv1.Role_ROLE_ADMIN {
		t.Fatalf("admin organization = %v, %v", read, err)
	}

	admin := w.env.User(org.Admin)
	_, err = admin.Organization.UpdateOrganizationSettings(ctx, connect.NewRequest(&sandrunv1.UpdateOrganizationSettingsRequest{
		OrganizationId: org.ID, Settings: &sandrunv1.OrganizationSettings{MaxDevSessionsPerUser: proto.Int32(1)},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"max_dev_sessions_per_user"}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	profile := w.createProfile(t, devProfileProto("delegated", 0, 0))
	create := &sandrunv1.CreateDevSessionRequest{OrganizationId: org.ID, RunnerProfileId: profile}
	created, err := service.DevSession.CreateDevSession(ctx, actingAs(org.Member, create))
	if err != nil {
		t.Fatal(err)
	}
	session := created.Msg.GetDevSession()
	if session.GetOwnerUserId() != org.Member {
		t.Fatalf("owner = %q", session.GetOwnerUserId())
	}
	_, err = w.env.User(org.Member).DevSession.CreateDevSession(ctx, connect.NewRequest(create))
	wantCode(t, "direct session shares limit", err, connect.CodeResourceExhausted)
	_, err = service.DevSession.CreateDevSession(ctx, actingAs(org.Member, create))
	wantCode(t, "delegated session shares limit", err, connect.CodeResourceExhausted)
	other, err := service.DevSession.CreateDevSession(ctx, actingAs(org.Admin, create))
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.DevSession.DeleteDevSession(ctx, actingAs(org.Member, &sandrunv1.DeleteDevSessionRequest{
		OrganizationId: org.ID, DevSessionId: other.Msg.GetDevSession().GetDevSessionId(),
	}))
	wantCode(t, "member deletes another user's session", err, connect.CodePermissionDenied)
	id := session.GetDevSessionId()
	_, err = service.DevSession.WriteDevSessionFile(ctx, actingAs(org.Admin, &sandrunv1.WriteDevSessionFileRequest{OrganizationId: org.ID, DevSessionId: id}))
	wantCode(t, "admin writes another user's file", err, connect.CodePermissionDenied)
	_, err = service.DevSession.DeleteDevSession(ctx, actingAs(org.Admin, &sandrunv1.DeleteDevSessionRequest{OrganizationId: org.ID, DevSessionId: id}))
	if err != nil {
		t.Fatal(err)
	}

	events, err := admin.Audit.ListAuditEvents(ctx, connect.NewRequest(&sandrunv1.ListAuditEventsRequest{OrganizationId: org.ID}))
	if err != nil {
		t.Fatal(err)
	}
	wantActors := map[sandrunv1.AuditAction]string{
		sandrunv1.AuditAction_AUDIT_ACTION_DEV_SESSION_CREATED: org.Member,
		sandrunv1.AuditAction_AUDIT_ACTION_DEV_SESSION_DELETED: org.Admin,
	}
	for _, event := range events.Msg.GetEvents() {
		if event.GetTargetKind() != sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_DEV_SESSION && event.GetActorClientId() != "" {
			t.Fatalf("direct event has a client: %v", event)
		}
		if event.GetTargetId() != id {
			continue
		}
		if event.GetActorClientId() != serviceID || event.GetActorUserId() != wantActors[event.GetAction()] || event.GetSubjectUserId() != org.Member || event.GetActorApiKeyId() != "" {
			t.Fatalf("wrong delegated event: %v", event)
		}
		delete(wantActors, event.GetAction())
	}
	if len(wantActors) != 0 {
		t.Fatalf("missing audit events: %v", wantActors)
	}
	var rpcID string
	err = w.env.DB.Pool.QueryRow(ctx, `SELECT rpc_id FROM audit_events WHERE target_id=$1 AND actor_user_id=$2 AND actor_client_id=$3`, id, org.Member, serviceID).Scan(&rpcID)
	if err != nil {
		t.Fatal(err)
	}
	logs := w.env.Logs.String()
	if strings.Contains(logs, token) {
		t.Fatal("access token logged")
	}
	for line := range strings.Lines(logs) {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		if record["msg"] == "rpc" && record["rpc_id"] == rpcID && record["procedure"] == sandrunv1connect.DevSessionServiceCreateDevSessionProcedure &&
			record["actor_user_id"] == org.Member && record["actor_client_id"] == serviceID {
			return
		}
	}
	t.Fatal("missing delegated creation log with both actors")
}

func TestDelegatedClientAddressLimit(t *testing.T) {
	t.Parallel()
	opt, token, _ := delegationTokens(t)
	limits := testenv.GenerousLimits(time.Now)
	limits.PerClient = ratelimit.New(0.001, 1, time.Now)
	env := testenv.New(t, opt, testenv.WithLimits(limits))
	service := env.BearerWithTimeout(token, testenv.FixtureRPCTimeout())
	// In direct mode, changing the user and forwarding header must not
	// move a request to a different address bucket.
	call := func(user, forwarded string) error {
		req := actingAs(user, &sandrunv1.ListOrganizationsRequest{})
		req.Header().Set("X-Forwarded-For", forwarded)
		_, err := service.Organization.ListOrganizations(t.Context(), req)
		return err
	}
	wantCode(t, "alice", call("alice", "192.0.2.1"), 0)
	wantCode(t, "bob", call("bob", "192.0.2.2"), connect.CodeResourceExhausted)
}
