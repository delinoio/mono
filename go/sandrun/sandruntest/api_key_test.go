// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestCreateApiKeyName(t *testing.T) {
	t.Parallel()
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("test").GetOrganizationId()
	client := sandrunv1connect.NewApiKeyServiceClient(http.DefaultClient, s.URL)

	for _, tc := range []struct {
		label   string
		name    string
		wantErr string
	}{
		{label: "64 ASCII", name: strings.Repeat("a", 64)},
		{label: "65 ASCII", name: strings.Repeat("a", 65), wantErr: "invalid name: must be at most 64 characters"},
		{label: "64 Hangul", name: strings.Repeat("한", 64)},
		{label: "65 Hangul", name: strings.Repeat("한", 65), wantErr: "invalid name: must be at most 64 characters"},
		{label: "preserve surrounding spaces", name: "  한  "},
		{label: "empty", wantErr: "invalid name: is required"},
		{label: "whitespace only", name: " \t\u3000", wantErr: "invalid name: is required"},
		{label: "C0 control", name: "a\x1fb", wantErr: "invalid name: must not contain control characters"},
		{label: "DEL control", name: "a\x7fb", wantErr: "invalid name: must not contain control characters"},
		{label: "C1 control", name: "a\u0085b", wantErr: "invalid name: must not contain control characters"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			res, err := client.CreateApiKey(t.Context(), listTestRequest(&sandrunv1.CreateApiKeyRequest{
				OrganizationId: org, Name: tc.name,
			}))
			if tc.wantErr != "" {
				assertInvalidListFilter(t, err, tc.wantErr)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := res.Msg.GetApiKey().GetName(); got != tc.name {
				t.Errorf("created key name = %q, want %q", got, tc.name)
			}
		})
	}

	t.Run("invalid UTF-8", func(t *testing.T) {
		// The protobuf codec rejects invalid UTF-8 before it reaches the handler.
		service := &apiKeyService{s: s}
		_, err := service.CreateApiKey(t.Context(), connect.NewRequest(&sandrunv1.CreateApiKeyRequest{
			OrganizationId: org, Name: "a\xffb",
		}))
		assertInvalidListFilter(t, err, "invalid name: must be valid UTF-8")
	})
}

// TestCreateApiKeySecretFormat applies the sandrun-api personal key format to
// issued secrets. Strict decoding rejects nonzero unused bits in the last
// character, so the test issues enough keys that a secret whose last character
// is not chosen by the encoder fails it.
func TestCreateApiKeySecretFormat(t *testing.T) {
	t.Parallel()
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("test").GetOrganizationId()
	client := sandrunv1connect.NewApiKeyServiceClient(http.DefaultClient, s.URL)

	secrets := map[string]bool{}
	for range 64 {
		res, err := client.CreateApiKey(t.Context(), listTestRequest(&sandrunv1.CreateApiKeyRequest{
			OrganizationId: org, Name: "test key",
		}))
		if err != nil {
			t.Fatal(err)
		}
		secret := res.Msg.GetSecret()
		encoded, ok := strings.CutPrefix(secret, "sandrun_")
		random, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
		if !ok || len(encoded) != 43 || err != nil || len(random) != 32 {
			t.Fatalf("issued secret does not have the personal key format: length %d, %d decoded bytes, %v", len(secret), len(random), err)
		}
		if got, want := res.Msg.GetApiKey().GetDisplayPrefix(), secret[:len("sandrun_")+4]; got != want {
			t.Fatalf("display prefix = %q, want %q", got, want)
		}
		if secrets[secret] {
			t.Fatal("two keys have the same secret")
		}
		secrets[secret] = true
	}
}

func TestCreateApiKeyExpiry(t *testing.T) {
	t.Parallel()
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("test").GetOrganizationId()
	client := sandrunv1connect.NewApiKeyServiceClient(http.DefaultClient, s.URL)
	create := func(t *testing.T, expiresAt *timestamppb.Timestamp) (*connect.Response[sandrunv1.CreateApiKeyResponse], error) {
		t.Helper()
		return client.CreateApiKey(t.Context(), listTestRequest(&sandrunv1.CreateApiKeyRequest{
			OrganizationId: org, Name: "test key", ExpiresAt: expiresAt,
		}))
	}
	list := func(t *testing.T) *sandrunv1.ListApiKeysResponse {
		t.Helper()
		res, err := client.ListApiKeys(t.Context(), listTestRequest(&sandrunv1.ListApiKeysRequest{OrganizationId: org}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg
	}

	// The server stores the expiry with microsecond precision, so a response and a
	// list carry the truncated value. An aligned or omitted expiry stays as sent.
	future := timestamppb.New(time.Now().Add(time.Hour).Truncate(time.Microsecond))
	unaligned := timestamppb.New(time.Now().Add(time.Hour).Truncate(time.Microsecond).Add(789 * time.Nanosecond))
	for _, tt := range []struct{ sent, want *timestamppb.Timestamp }{
		{nil, nil}, {future, future}, {unaligned, timestamppb.New(unaligned.AsTime().Truncate(time.Microsecond))},
	} {
		res, err := create(t, tt.sent)
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Msg.GetApiKey().GetExpiresAt(); !proto.Equal(got, tt.want) {
			t.Errorf("created key expiry = %v, want %v", got, tt.want)
		}
	}
	before := list(t)
	if got := len(before.GetApiKeys()); got != 3 {
		t.Fatalf("listed %d keys after successful creation, want 3", got)
	}
	if got, want := before.GetApiKeys()[2].GetExpiresAt().AsTime(), unaligned.AsTime().Truncate(time.Microsecond); !got.Equal(want) {
		t.Errorf("listed key expiry = %v, want the truncated %v", got, want)
	}
	for _, tt := range []struct {
		name      string
		expiresAt *timestamppb.Timestamp
	}{
		{"past", timestamppb.New(time.Now().Add(-time.Hour))},
		{"now", timestamppb.Now()},
		{"invalid nanoseconds", &timestamppb.Timestamp{Seconds: future.GetSeconds(), Nanos: 1_000_000_000}},
		{"out-of-range seconds", timestamppb.New(time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC))},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := create(t, tt.expiresAt)
			if connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Errorf("create key: %v, want invalid_argument", err)
			}
			if after := list(t); !proto.Equal(after, before) {
				t.Errorf("keys after rejected creation = %v, want %v", after, before)
			}
		})
	}
}

func TestCreateApiKeyExpiryAtIssuance(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const org = "org-1"
		s := &Server{orgs: []*sandrunv1.Organization{{OrganizationId: org}}, apiKeyIDs: map[string]string{}}
		service := &apiKeyService{s: s}
		now := time.Now()
		req := connect.NewRequest(&sandrunv1.CreateApiKeyRequest{
			OrganizationId: org, Name: "test key", ExpiresAt: timestamppb.New(now),
		})
		_, err := service.CreateApiKey(t.Context(), req)
		if connect.CodeOf(err) != connect.CodeInvalidArgument || len(s.apiKeys) != 0 {
			t.Fatalf("create with expiry equal to issuance time: got %v and %d keys, want invalid_argument and no keys", err, len(s.apiKeys))
		}

		// The expiry is compared after truncation to microseconds, so an expiry
		// less than a microsecond after issuance normalizes to issuance time.
		req.Msg.ExpiresAt = timestamppb.New(now.Add(time.Nanosecond))
		_, err = service.CreateApiKey(t.Context(), req)
		if connect.CodeOf(err) != connect.CodeInvalidArgument || len(s.apiKeys) != 0 {
			t.Fatalf("create with expiry that truncates to issuance time: got %v and %d keys, want invalid_argument and no keys", err, len(s.apiKeys))
		}

		req.Msg.ExpiresAt = timestamppb.New(now.Add(time.Microsecond + time.Nanosecond))
		res, err := service.CreateApiKey(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Msg.GetApiKey().GetCreatedAt(); !proto.Equal(got, timestamppb.New(now)) {
			t.Errorf("created_at = %v, want %v", got, now)
		}
		if got, want := res.Msg.GetApiKey().GetExpiresAt(), timestamppb.New(now.Add(time.Microsecond)); !proto.Equal(got, want) {
			t.Errorf("expires_at = %v, want %v", got, want)
		}
	})
}

func TestExpiredApiKeyAuthentication(t *testing.T) {
	t.Parallel()
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("test").GetOrganizationId()
	admin := sandrunv1connect.NewApiKeyServiceClient(http.DefaultClient, s.URL)
	key, err := admin.CreateApiKey(t.Context(), listTestRequest(&sandrunv1.CreateApiKeyRequest{
		OrganizationId: org, Name: "test key", ExpiresAt: timestamppb.New(time.Now().Add(time.Hour)),
	}))
	if err != nil {
		t.Fatal(err)
	}
	client := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)
	list := func() error {
		req := connect.NewRequest(&sandrunv1.ListDevSessionsRequest{OrganizationId: org})
		req.Header().Set("Authorization", "Bearer "+key.Msg.GetSecret())
		_, err := client.ListDevSessions(t.Context(), req)
		return err
	}
	if err := list(); err != nil {
		t.Fatalf("list with unexpired key: %v", err)
	}

	s.mu.Lock()
	s.apiKeys[0].ExpiresAt = timestamppb.New(time.Now().Add(-time.Hour))
	s.mu.Unlock()

	if err := list(); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("list with expired key: %v, want unauthenticated", err)
	}
}

func TestListApiKeysExpiryBoundary(t *testing.T) {
	t.Parallel()
	const (
		active  = sandrunv1.ApiKeyState_API_KEY_STATE_ACTIVE
		expired = sandrunv1.ApiKeyState_API_KEY_STATE_EXPIRED
	)
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		expires := start.Add(time.Nanosecond)
		key := &sandrunv1.ApiKey{
			ApiKeyId: "key-1", OrganizationId: "org-1", Name: "test key",
			DisplayPrefix: "sandrun_abcd", State: active,
			CreatedAt: timestamppb.New(start), ExpiresAt: timestamppb.New(expires),
		}
		stored := proto.CloneOf(key)
		service := &apiKeyService{s: &Server{orgs: []*sandrunv1.Organization{{OrganizationId: key.GetOrganizationId()}}, apiKeys: []*sandrunv1.ApiKey{key}}}
		req := connect.NewRequest(&sandrunv1.ListApiKeysRequest{OrganizationId: key.GetOrganizationId()})
		for _, tt := range []struct {
			offset time.Duration
			state  sandrunv1.ApiKeyState
		}{
			{-time.Nanosecond, active},
			{0, expired},
			{time.Nanosecond, expired},
		} {
			time.Sleep(time.Until(expires.Add(tt.offset)))
			res, err := service.ListApiKeys(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			keys := res.Msg.GetApiKeys()
			if len(keys) != 1 {
				t.Fatalf("at expiry %+v: got %d keys, want 1", tt.offset, len(keys))
			}
			want := proto.CloneOf(stored)
			want.State = tt.state
			if keys[0] == key || !proto.Equal(keys[0], want) {
				t.Errorf("at expiry %+v: got %v, want a clone equal to %v", tt.offset, keys[0], want)
			}
			if !proto.Equal(key, stored) {
				t.Errorf("at expiry %+v: stored key changed to %v", tt.offset, key)
			}
		}
	})
}

func TestRevokeApiKeyPreservesTimestamp(t *testing.T) {
	t.Parallel()
	const revoked = sandrunv1.ApiKeyState_API_KEY_STATE_REVOKED
	req := connect.NewRequest(&sandrunv1.RevokeApiKeyRequest{OrganizationId: "org-1", ApiKeyId: "018f0000-0000-7000-8000-0000000000a1"})
	t.Run("first revoke", func(t *testing.T) {
		key := &sandrunv1.ApiKey{
			OrganizationId: req.Msg.GetOrganizationId(), ApiKeyId: req.Msg.GetApiKeyId(),
			State: sandrunv1.ApiKeyState_API_KEY_STATE_ACTIVE,
		}
		service := &apiKeyService{s: &Server{orgs: []*sandrunv1.Organization{{OrganizationId: key.GetOrganizationId()}}, apiKeys: []*sandrunv1.ApiKey{key}}}

		res, err := service.RevokeApiKey(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Msg.GetApiKey(); got.GetState() != revoked || got.GetRevokedAt() == nil {
			t.Fatalf("got key %v, want REVOKED with a timestamp", got)
		}
	})

	t.Run("retry and list", func(t *testing.T) {
		key := &sandrunv1.ApiKey{
			OrganizationId: req.Msg.GetOrganizationId(), ApiKeyId: req.Msg.GetApiKeyId(),
			State: revoked, RevokedAt: timestamppb.New(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		}
		want := proto.CloneOf(key)
		service := &apiKeyService{s: &Server{orgs: []*sandrunv1.Organization{{OrganizationId: key.GetOrganizationId()}}, apiKeys: []*sandrunv1.ApiKey{key}}}

		res, err := service.RevokeApiKey(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Msg.GetApiKey(); !proto.Equal(got, want) {
			t.Errorf("retry returned %v, want %v", got, want)
		}

		list, err := service.ListApiKeys(t.Context(), connect.NewRequest(&sandrunv1.ListApiKeysRequest{
			OrganizationId: req.Msg.GetOrganizationId(),
		}))
		if err != nil {
			t.Fatal(err)
		}
		if keys := list.Msg.GetApiKeys(); len(keys) != 1 || !proto.Equal(keys[0], want) {
			t.Errorf("list returned %v, want only %v", keys, want)
		}

		for _, missing := range []*sandrunv1.RevokeApiKeyRequest{
			{OrganizationId: req.Msg.GetOrganizationId(), ApiKeyId: "018f0000-0000-7000-8000-0000000000a2"},
			{OrganizationId: "org-2", ApiKeyId: req.Msg.GetApiKeyId()},
		} {
			_, err := service.RevokeApiKey(t.Context(), connect.NewRequest(missing))
			if connect.CodeOf(err) != connect.CodeNotFound {
				t.Errorf("revoke %v returned %v, want NotFound", missing, err)
			}
		}
	})
}
