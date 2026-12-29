// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/oss-servers/gateway/hybrid"
	"github.com/delinoio/mono/oss-servers/gateway/privacy"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
)

type hybridLoggingPeer struct {
	gatewayv1connect.UnimplementedHybridServiceHandler
	replies chan func() (*connect.Response[v1.HybridRevision], error)
}

func (p hybridLoggingPeer) Fetch(ctx context.Context, _ *connect.Request[v1.HybridFetchRequest]) (*connect.Response[v1.HybridRevision], error) {
	select {
	case reply := <-p.replies:
		return reply()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type hybridLoggingStore struct {
	attemptTestStore
	commitErr error
}

func (s *hybridLoggingStore) Update(ctx context.Context, f func(*state) error) error {
	return s.attemptTestStore.Update(ctx, func(next *state) error {
		if err := f(next); err != nil {
			return err
		}
		return s.commitErr
	})
}

func TestHybridPolicyLogs(t *testing.T) { //nolint:paralleltest // The test replaces the process-wide logger.
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	const installation = "local-installation"
	const token = "private-installation-token"
	const key = "private-hybrid-signing-key-test-value"
	const diagnostic = "private upstream diagnostic"
	const wrongInstallation = "untrusted-installation"
	const expiry = time.Hour
	initial := `{"w":{"TimeoutSeconds":12},"x":{"TimeoutSeconds":15}}`
	changed := `{"w":{"TimeoutSeconds":20},"x":{"TimeoutSeconds":15}}`
	p := hybridLoggingPeer{replies: make(chan func() (*connect.Response[v1.HybridRevision], error), 1)}
	_, handler := gatewayv1connect.NewHybridServiceHandler(p)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := hybrid.New(hybrid.Config{
		Endpoint: server.URL, InstallationID: installation, Token: token,
		SigningKey: []byte(key), Validity: expiry, MaxAttempts: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	db := &hybridLoggingStore{}
	db.value.space("w").Config.TimeoutSeconds = 12
	db.value.space("x").Config.TimeoutSeconds = 15
	g := gateway{db: db, cloud: client}
	now := time.Now().UTC()
	fetch := func(id string, version uint64, doc string, expires time.Time) error {
		p.replies <- func() (*connect.Response[v1.HybridRevision], error) {
			return connect.NewResponse(&v1.HybridRevision{
				InstallationId: id, Version: version, Configuration: []byte(doc), ExpiresUnix: expires.Unix(),
			}), nil
		}
		return g.fetchPolicy(t.Context())
	}
	if err := fetch(installation, 1, initial, now.Add(expiry)); err != nil {
		t.Fatal(err)
	}
	p.replies <- func() (*connect.Response[v1.HybridRevision], error) {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New(diagnostic+" "+token+" "+key))
	}
	if err := g.fetchPolicy(t.Context()); err != hybrid.ErrSync {
		t.Fatalf("unauthenticated fetch returned %v", err)
	}
	for _, tc := range []struct {
		id      string
		version uint64
		doc     string
		expires time.Time
	}{
		{wrongInstallation, 2, changed, now.Add(expiry)},
		{installation, 2, changed, now.Add(-expiry)},
		{installation, 0, changed, now.Add(expiry)},
		{installation, 1, changed, now.Add(expiry)},
		{installation, 2, "", now.Add(expiry)},
		{installation, 2, `{"payload": "` + key + `"}`, now.Add(expiry)},
		{installation, 2, `{"` + token + `":{}}`, now.Add(expiry)},
		{installation, 2, `{"w":{"TimeoutSeconds":-1}}`, now.Add(expiry)},
		{installation, 2, `{"w":{"Providers":{"p":{"Name":"p","Mock":true}}}}`, now.Add(expiry)},
	} {
		if err := fetch(tc.id, tc.version, tc.doc, tc.expires); err != hybrid.ErrRevision {
			t.Fatalf("refused revision returned %v", err)
		}
		if !db.value.Hybrid.SyncFailed || db.value.Hybrid.Version != 1 || db.value.Spaces["w"].Config.TimeoutSeconds != 12 {
			t.Fatal("refused revision changed the last good policy")
		}
	}
	db.commitErr = errors.New("commit failed")
	if err := fetch(installation, 2, changed, now.Add(expiry)); err != db.commitErr {
		t.Fatalf("failed commit returned %v", err)
	}
	db.commitErr = nil
	for _, version := range []uint64{2, 2, 3} {
		if err := fetch(installation, version, changed, now.Add(expiry)); err != nil {
			t.Fatal(err)
		}
	}
	if db.value.Hybrid.SyncFailed || db.value.Hybrid.Version != 3 || db.value.Spaces["w"].Config.TimeoutSeconds != 20 {
		t.Fatal("accepted revisions did not update policy and lease")
	}

	var reasons []string
	applied := 0
	for line := range strings.Lines(output.String()) {
		var event struct {
			Level                string
			Message              string `json:"msg"`
			Reason               string
			InstallationID       string   `json:"installation_id"`
			WorkspaceID          string   `json:"workspace_id"`
			WorkspaceFingerprint string   `json:"workspace_fingerprint"`
			WorkspaceIDs         []string `json:"workspace_ids"`
			Version              uint64
			DigestPrefix         string `json:"digest_prefix"`
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		if event.InstallationID != installation {
			t.Errorf("unexpected installation ID %q", event.InstallationID)
		}
		switch event.Message {
		case "hybrid policy rejected":
			reasons = append(reasons, event.Reason)
			switch event.Reason {
			case "unknown_workspace":
				fingerprint := sha256.Sum256([]byte(token))
				if event.WorkspaceFingerprint != hex.EncodeToString(fingerprint[:6]) || event.WorkspaceID != "" {
					t.Error("unknown workspace was not identified by its fingerprint")
				}
			case "invalid_workspace_settings", "provider_registry":
				if event.WorkspaceID != "w" {
					t.Errorf("unexpected workspace ID %q for %s", event.WorkspaceID, event.Reason)
				}
			}
		case "hybrid policy applied":
			applied++
			digest := sha256.Sum256([]byte(changed))
			if event.Level != "INFO" || event.Version != 2 || event.DigestPrefix != hex.EncodeToString(digest[:6]) ||
				!slices.Equal(event.WorkspaceIDs, []string{"w"}) {
				t.Errorf("unexpected policy change event: %+v", event)
			}
		default:
			t.Errorf("unexpected log message %q", event.Message)
		}
	}
	wantReasons := []string{"unauthenticated", "installation_mismatch", "expired", "version", "digest",
		"missing_configuration", "invalid_document", "unknown_workspace", "invalid_workspace_settings", "provider_registry"}
	if !slices.Equal(reasons, wantReasons) || applied != 1 {
		t.Errorf("logged reasons %v and %d policy changes, want %v and one policy change", reasons, applied, wantReasons)
	}
	for _, private := range []string{token, key, diagnostic, wrongInstallation, "TimeoutSeconds"} {
		if strings.Contains(output.String(), private) {
			t.Error("hybrid logs contain private peer data")
		}
	}
}

func TestHybridPolicyRenewalAfterReload(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_800_000_000, 0).UTC()
	var s state
	s.space("w").Config.Providers = map[string]provider{"mock": {Name: "mock", Mock: true}}
	apply := func(version uint64, config string) {
		t.Helper()
		rev := hybrid.Revision{InstallationID: "i", Version: version, Configuration: []byte(config), Expires: now.Add(time.Minute)}
		if _, err := applyPolicy(&s, rev, now); err != nil {
			t.Fatal(err)
		}
		if s.Hybrid.Version != version || !s.Hybrid.LastSync.Equal(now) || !s.Hybrid.Expires.Equal(rev.Expires) {
			t.Fatalf("policy version or lease was not updated: %+v", s.Hybrid)
		}
	}
	reload := func() {
		t.Helper()
		data, err := json.Marshal(&s)
		if err != nil {
			t.Fatal(err)
		}
		s = state{}
		if err := json.Unmarshal(data, &s); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Second)
	}

	const initial = `{"w":{"Providers":{"mock":{"Name":"mock","Mock":true}},"Pools":{},"TimeoutSeconds":12}}`
	apply(1, initial)
	epoch := s.Spaces["w"].Epoch
	request := privacy.Request{
		Workspace: "w", Key: "k", ID: "request", Method: "POST", Path: "/v1/responses",
		Partition: "policy", Provider: "mock", Model: "m", Version: "v1",
		Secret: make([]byte, 32), AllowStore: true, CacheTTL: time.Minute,
	}
	if err := s.Privacy.Complete(request, []byte(`{"result":"ok"}`), "", false, now); err != nil {
		t.Fatal(err)
	}
	reload()
	apply(1, initial)
	if got := s.Spaces["w"].Epoch; got != epoch {
		t.Errorf("renewed policy changed epoch from %d to %d", epoch, got)
	}
	if body, ok := s.Privacy.Lookup(request, now); !ok || string(body) != `{"result":"ok"}` {
		t.Errorf("renewed policy lost the cached result: %q", body)
	}

	const timeout = `{"w":{"Providers":{"mock":{"Name":"mock","Mock":true}},"Pools":{},"TimeoutSeconds":15}}`
	apply(2, timeout)
	if sp := s.Spaces["w"]; sp.Epoch != epoch+1 || sp.Config.TimeoutSeconds != 15 {
		t.Fatalf("timeout update produced epoch %d and timeout %d", sp.Epoch, sp.Config.TimeoutSeconds)
	}
	if _, ok := s.Privacy.Lookup(request, now); ok {
		t.Fatal("timeout update retained a cached result")
	}
	reload()
	apply(2, timeout)
	if got := s.Spaces["w"].Epoch; got != epoch+1 {
		t.Fatalf("renewing the timeout update changed epoch to %d, want %d", got, epoch+1)
	}

	const deny = `{"w":{"Providers":{"mock":{"Name":"mock","Mock":true}},"TimeoutSeconds":15,"Policy":{"Access":{"Providers":[]}}}}`
	apply(3, deny)
	if sp := s.Spaces["w"]; sp.Epoch != epoch+2 || sp.Config.Policy.Access.Providers == nil || len(sp.Config.Policy.Access.Providers) != 0 {
		t.Fatalf("empty access list produced epoch %d and providers %#v", sp.Epoch, sp.Config.Policy.Access.Providers)
	}
}

func TestHybridPolicyEmptyProviderRegistry(t *testing.T) {
	t.Parallel()
	var s state
	if err := json.Unmarshal([]byte(`{"Spaces":{"w":{"Epoch":4,"Config":{"Providers":null}}}}`), &s); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0).UTC()
	rev := hybrid.Revision{
		InstallationID: "i", Version: 1, Expires: now.Add(time.Minute),
		Configuration: []byte(`{"w":{"Providers":{}}}`),
	}
	if _, err := applyPolicy(&s, rev, now); err != nil {
		t.Fatal(err)
	}
	if sp := s.Spaces["w"]; sp.Epoch != 4 || len(sp.Config.Providers) != 0 || !s.Hybrid.Expires.Equal(rev.Expires) {
		t.Fatalf("empty provider registry produced epoch %d, providers %#v and expiry %v", sp.Epoch, sp.Config.Providers, s.Hybrid.Expires)
	}
}
