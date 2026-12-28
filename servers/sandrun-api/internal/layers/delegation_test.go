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

	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/internal/clientaddr"
	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/internal/productaccess"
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
	opt, sign := delegationSigner(t)
	return opt, sign(serviceID, auth.DelegatedScope), sign(serviceID, auth.RequiredScope)
}

func delegationSigner(t *testing.T) (testenv.Option, func(clientID, scope string) string) {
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
	sign := func(clientID, scope string) string {
		raw, err := jwt.Signed(signer).Claims(map[string]any{
			"iss": issuer, "aud": audience, "exp": time.Now().Add(time.Hour).Unix(),
			"sub": clientID, "client_id": clientID, "scope": scope,
		}).Serialize()
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	return func(o *app.Options) {
		o.Logto = delegationValidator{o.Logto, auth.NewLogtoValidator(auth.LogtoConfig{Issuer: issuer, Audience: audience, JWKSURL: srv.URL})}
	}, sign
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

type delegatedDirectory struct {
	api.Directory
	admin, member   productaccess.Grant
	direct, revoked bool
	// sandcrewRevoked ends the grant that SandCrew itself holds for the viewer.
	sandcrewRevoked bool
}

func (directory *delegatedDirectory) Check(_ context.Context, user, org string) (productaccess.Grant, error) {
	if org == directory.admin.OrganizationID {
		if user == "admin" {
			return directory.admin, nil
		}
		if user == "viewer" && directory.direct {
			return directory.member, nil
		}
	}
	return productaccess.Grant{}, productaccess.ErrDenied
}

func (directory *delegatedDirectory) CheckDelegated(_ context.Context, user, org, client string) (productaccess.Grant, error) {
	if user == "viewer" && org == directory.member.OrganizationID && (client == serviceID && !directory.sandcrewRevoked || client == "workflow" && !directory.revoked) {
		return directory.member, nil
	}
	return productaccess.Grant{}, productaccess.ErrDenied
}

func TestSharedDelegatedSession(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	org := api.NewID()
	directory := &delegatedDirectory{
		admin:  productaccess.Grant{OrganizationID: org, MembershipID: api.NewID(), Name: "Studio", Created: time.Now(), Role: accounts.ProductRole_PRODUCT_ROLE_ADMIN},
		member: productaccess.Grant{OrganizationID: org, MembershipID: api.NewID(), Name: "Studio", Created: time.Now(), Role: accounts.ProductRole_PRODUCT_ROLE_MEMBER},
	}
	opt, token, _ := delegationTokens(t)
	fake := ownsandfake.New()
	fake.AddOrg(org, ownsandKey('a'))
	env := testenv.New(t, testenv.WithLayerOptions(layers.Options{OwnSand: fake}, &layers.Layers{}), opt, func(options *app.Options) {
		options.Directory = directory
		options.SandCrewClientID = serviceID
	})
	env.StopBackground()
	admin := env.User("admin")
	if _, err := admin.OwnSandLink.SetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.SetOwnSandLinkRequest{OrganizationId: org, OwnsandOrganizationId: org, OwnsandApiKey: ownsandKey('a')})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("manual link: %v", err)
	}
	link, err := admin.OwnSandLink.GetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.GetOwnSandLinkRequest{OrganizationId: org}))
	if err != nil || link.Msg.GetLink().GetOwnsandOrganizationId() != org || link.Msg.Link.CredentialSet {
		t.Fatalf("managed link: %v %v", link, err)
	}
	_, err = admin.OwnSandLink.RemoveOwnSandLink(ctx, connect.NewRequest(&sandrunv1.RemoveOwnSandLinkRequest{OrganizationId: org}))
	wantCode(t, "remove managed link", err, connect.CodeFailedPrecondition)
	profile, err := admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: org, Profile: devProfileProto("delegated", 0, 0)}))
	if err != nil {
		t.Fatal(err)
	}
	service := env.Bearer(token)
	// The viewer has no local membership and no direct SandRun grant. Only the
	// grant that SandCrew holds for the viewer authorizes the profile list.
	var memberships int
	if err := env.DB.Pool.QueryRow(ctx, `SELECT count(*) FROM memberships WHERE organization_id=$1 AND user_id='viewer'`, org).Scan(&memberships); err != nil || memberships != 0 {
		t.Fatalf("local memberships of the viewer before delegation = %d, %v", memberships, err)
	}
	profiles, err := service.DevSession.ListDevSessionProfiles(ctx, actingAs("viewer", &sandrunv1.ListDevSessionProfilesRequest{OrganizationId: org}))
	if err != nil || len(profiles.Msg.GetProfiles()) != 1 || profiles.Msg.Profiles[0].GetRunnerProfileId() != profile.Msg.Profile.RunnerProfileId {
		t.Fatalf("delegated profile list = %v, %v", profiles, err)
	}
	_, err = env.User("viewer").DevSession.ListDevSessionProfiles(ctx, connect.NewRequest(&sandrunv1.ListDevSessionProfilesRequest{OrganizationId: org}))
	wantCode(t, "direct profile list", err, connect.CodeNotFound)
	create := actingAs("viewer", &sandrunv1.CreateDevSessionRequest{OrganizationId: org, RunnerProfileId: profile.Msg.Profile.RunnerProfileId})
	create.Header().Set("Delino-Origin-Client", "workflow")
	created, err := service.DevSession.CreateDevSession(ctx, create)
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.DevSession.DevSessionId
	var activation string
	if err := env.DB.Pool.QueryRow(ctx, `SELECT (SELECT membership_id::text FROM sandrun_activations)`).Scan(&activation); err != nil || activation != directory.admin.MembershipID {
		t.Fatalf("activation = %q, %v", activation, err)
	}
	get := &sandrunv1.GetDevSessionRequest{OrganizationId: org, DevSessionId: id}
	delegated := actingAs("viewer", get)
	_, err = service.DevSession.GetDevSession(ctx, delegated)
	wantCode(t, "different origin", err, connect.CodeNotFound)
	delegated.Header().Set("Delino-Origin-Client", "workflow")
	if _, err := service.DevSession.GetDevSession(ctx, delegated); err != nil {
		t.Fatal(err)
	}
	if err := env.App.Service.CheckSessionDispatch(ctx, org, "viewer", id); err != nil {
		t.Fatal(err)
	}
	directory.direct = true
	for _, client := range []*testenv.Clients{admin, env.User("viewer")} {
		_, err = client.DevSession.GetDevSession(ctx, connect.NewRequest(get))
		wantCode(t, "direct read", err, connect.CodeNotFound)
		_, err = client.DevSession.DeleteDevSession(ctx, connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{OrganizationId: org, DevSessionId: id}))
		wantCode(t, "direct delete", err, connect.CodeNotFound)
		list, err := client.DevSession.ListDevSessions(ctx, connect.NewRequest(&sandrunv1.ListDevSessionsRequest{OrganizationId: org}))
		if err != nil || len(list.Msg.DevSessions) != 0 {
			t.Fatalf("sessions: %v %v", list, err)
		}
		_, err = client.Work.GetRequest(ctx, connect.NewRequest(&sandrunv1.GetRequestRequest{OrganizationId: org, RequestId: id}))
		wantCode(t, "direct request", err, connect.CodeNotFound)
		requests, err := client.Work.ListRequests(ctx, connect.NewRequest(&sandrunv1.ListRequestsRequest{OrganizationId: org}))
		if err != nil || len(requests.Msg.Requests) != 0 {
			t.Fatalf("requests: %v %v", requests, err)
		}
	}
	directory.revoked = true
	_, err = service.DevSession.GetDevSession(ctx, delegated)
	wantCode(t, "revoked origin", err, connect.CodeNotFound)
	wantCode(t, "revoked dispatch", env.App.Service.CheckSessionDispatch(ctx, org, "viewer", id), connect.CodeNotFound)

	// Revoking the grant of SandCrew itself denies the profile list and a new
	// session, with no local membership to fall back on.
	directory.sandcrewRevoked = true
	_, err = service.DevSession.ListDevSessionProfiles(ctx, actingAs("viewer", &sandrunv1.ListDevSessionProfilesRequest{OrganizationId: org}))
	wantCode(t, "revoked sandcrew profile list", err, connect.CodeNotFound)
	_, err = service.DevSession.CreateDevSession(ctx, actingAs("viewer", &sandrunv1.CreateDevSessionRequest{OrganizationId: org, RunnerProfileId: profile.Msg.Profile.RunnerProfileId}))
	wantCode(t, "revoked sandcrew create", err, connect.CodeNotFound)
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

func TestDelegatedServiceUserLimit(t *testing.T) {
	t.Parallel()
	opt, sign := delegationSigner(t)
	clock := new(testenv.Clock)
	limits := api.DefaultLimits(clock.Now)
	env := testenv.New(t, opt, testenv.WithLimits(limits), func(o *app.Options) {
		o.ClientAddressMode = clientaddr.ModeVerifiedProxy
	})
	sandCrew := env.BearerWithTimeout(sign(serviceID, auth.DelegatedScope), testenv.FixtureRPCTimeout())
	sandFlow := env.BearerWithTimeout(sign("sandflow-test", auth.DelegatedScope), testenv.FixtureRPCTimeout())
	call := func(client sandrunv1connect.OrganizationServiceClient, user, forwarded string) error {
		req := actingAs(user, &sandrunv1.ListOrganizationsRequest{})
		if forwarded != "" {
			req.Header().Set("X-Forwarded-For", forwarded)
		}
		_, err := client.ListOrganizations(t.Context(), req)
		return err
	}

	const originalAddr, nextAddr = "192.0.2.1", "192.0.2.2"
	for range 60 {
		wantCode(t, "SandCrew for alice", call(sandCrew.Organization, "alice", originalAddr), 0)
	}
	err := call(sandCrew.Organization, "alice", originalAddr)
	wantCode(t, "SandCrew for alice with an exhausted bucket", err, connect.CodeResourceExhausted)
	if !strings.Contains(err.Error(), "retry in 1 s") {
		t.Fatalf("rate limit response has no retry delay: %v", err)
	}
	wantCode(t, "SandCrew for bob", call(sandCrew.Organization, "bob", originalAddr), 0)
	wantCode(t, "SandFlow for alice", call(sandFlow.Organization, "alice", originalAddr), 0)
	wantCode(t, "SandCrew for alice from another address", call(sandCrew.Organization, "alice", nextAddr), connect.CodeResourceExhausted)
	wantCode(t, "SandCrew for alice without an address", call(sandCrew.Organization, "alice", ""), connect.CodeResourceExhausted)
	if ok, _ := limits.PerClient.Allow(originalAddr, 60); !ok {
		t.Fatal("delegated calls charged the address bucket")
	}

	clock.Advance(time.Second / 2)
	wantCode(t, "SandCrew for alice after refill", call(sandCrew.Organization, "alice", ""), 0)
	wantCode(t, "SandCrew for alice after spending the refill", call(sandCrew.Organization, "alice", ""), connect.CodeResourceExhausted)
}
