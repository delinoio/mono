// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	rpc "github.com/delinoio/mono/protos/delino/sandcrew/v1/sandcrewv1connect"
	run "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
)

func TestPersonalKeys(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	e := newEnv(t, captureDefaultLogs)
	keys := func(token string) rpc.ApiKeyServiceClient {
		return rpc.NewApiKeyServiceClient(&http.Client{Transport: transport{token}}, e.url)
	}
	human := keys(e.token(alice))
	other := dbtest.ID(t)
	e.fake.SetMember(other, alice, run.Role_ROLE_OWNER)
	create := &pb.CreateApiKeyRequest{OrganizationId: e.org, Name: "automation", ExpiresAt: timestamppb.New(time.Now().Add(-time.Hour))}
	fails(t, connect.CodeInvalidArgument, human.CreateApiKey, create)
	create.ExpiresAt = timestamppb.New(time.Now().Add(time.Hour))
	first := call(t, human.CreateApiKey, create)
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(first.Secret, "sandcrew_"))
	hash := sha256.Sum256([]byte(first.Secret))
	if err != nil || len(raw) != 32 || !strings.HasPrefix(first.Secret, "sandcrew_") || !scalar[bool](e, "SELECT secret_hash=$1 FROM personal_api_keys", hash[:]) {
		t.Fatal("invalid key format or digest")
	}
	client := e.with(first.Secret)
	orgs := call(t, client.orgs.ListOrganizations, &pb.ListOrganizationsRequest{})
	if len(orgs.Organizations) != 1 || orgs.Organizations[0].OrganizationId != e.org {
		t.Fatal(orgs)
	}
	call(t, client.orgs.GetOrganizationSettings, &pb.GetOrganizationSettingsRequest{OrganizationId: e.org})
	call(t, client.orgs.ListRunnerProfiles, &pb.ListRunnerProfilesRequest{OrganizationId: e.org})
	call(t, client.creds.ListVendorCredentials, &pb.ListVendorCredentialsRequest{OrganizationId: e.org})
	call(t, client.creds.ListSessionSecrets, &pb.ListSessionSecretsRequest{OrganizationId: e.org})
	list := &pb.ListSessionsRequest{OrganizationId: e.org}
	call(t, client.ListSessions, list)
	fails(t, connect.CodeNotFound, client.ListSessions, &pb.ListSessionsRequest{OrganizationId: other})
	denied := connect.CodePermissionDenied
	revoke := &pb.RevokeApiKeyRequest{OrganizationId: e.org, ApiKeyId: first.ApiKey.ApiKeyId}
	page := &pb.ListApiKeysRequest{OrganizationId: e.org, PageSize: 1}
	fails(t, denied, keys(first.Secret).ListApiKeys, page)
	fails(t, denied, keys(first.Secret).CreateApiKey, create)
	fails(t, denied, keys(first.Secret).RevokeApiKey, revoke)
	fails(t, denied, client.orgs.UpdateOrganizationSettings, &pb.UpdateOrganizationSettingsRequest{})
	fails(t, denied, client.orgs.AllowRunnerProfile, &pb.AllowRunnerProfileRequest{OrganizationId: e.org, RunnerProfileId: dbtest.ID(t)})
	fails(t, denied, client.creds.SetVendorCredential, &pb.SetVendorCredentialRequest{})
	fails(t, denied, client.creds.DeleteSessionSecret, &pb.DeleteSessionSecretRequest{})
	fails(t, denied, client.push.GetWebPushConfig, &pb.GetWebPushConfigRequest{})
	fails(t, connect.CodeNotFound, keys(e.token(bob)).RevokeApiKey, revoke)
	second := call(t, human.CreateApiKey, create)
	result := call(t, human.ListApiKeys, page)
	if result.NextPageToken == "" || len(result.ApiKeys) != 1 || result.ApiKeys[0].LastUsedAt == nil {
		t.Fatal(result)
	}
	page.PageToken = result.NextPageToken
	if call(t, human.ListApiKeys, page).ApiKeys[0].ApiKeyId != second.ApiKey.ApiKeyId {
		t.Fatal("wrong page")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	stream, err := client.WatchSessions(ctx, connect.NewRequest(&pb.WatchSessionsRequest{OrganizationId: e.org}))
	if err != nil || !stream.Receive() {
		t.Fatal("key did not open a watch", err)
	}
	defer stream.Close()
	if call(t, human.RevokeApiKey, revoke).ApiKey.State != pb.ApiKeyState_API_KEY_STATE_REVOKED {
		t.Fatal("not revoked")
	}
	for stream.Receive() {
	}
	if connect.CodeOf(stream.Err()) != connect.CodeUnauthenticated {
		t.Fatal("watch survived revocation", stream.Err())
	}
	fails(t, connect.CodeUnauthenticated, client.ListSessions, list)
	e.exec("UPDATE personal_api_keys SET expires_at=now() WHERE api_key_id=$1", second.ApiKey.ApiKeyId)
	fails(t, connect.CodeUnauthenticated, e.with(second.Secret).ListSessions, list)
	third := call(t, human.CreateApiKey, create)
	e.fake.SetMember(e.org, alice, 0)
	fails(t, connect.CodeNotFound, e.with(third.Secret).ListSessions, list)
	e.fake.SetMember(e.org, alice, run.Role_ROLE_OWNER)
	fails(t, connect.CodeNotFound, e.with(third.Secret).ListSessions, list)
	e.stop()
	reconciling(e)
	e.start()
	e.eventually("retirement of keys of the previous membership", func() bool { return e.count("personal_api_keys") == 0 })
	fails(t, connect.CodeUnauthenticated, e.with(third.Secret).ListSessions, list)
	if strings.Contains(e.logs.String(), first.Secret) {
		t.Fatal("logged API key")
	}
}
