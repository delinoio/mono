// SPDX-License-Identifier: FSL-1.1-ALv2

package releases

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/releasemanifest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
)

func release(version string, systems ...string) releasemanifest.Release {
	r := releasemanifest.Release{Version: version, Default: true}
	for _, system := range systems {
		r.Artifacts = append(r.Artifacts, releasemanifest.Artifact{
			Platform: system, URL: "https://example.com/agent-" + system, SHA256: strings.Repeat("ab", 32),
		})
	}
	return r
}

func fixture() releasemanifest.Manifest {
	return releasemanifest.Manifest{
		Schema: 1, Sequence: 2, RevokedVersions: []string{"v0.1.0"},
		Releases: []releasemanifest.Release{
			release("1.2.3", "linux-amd64", "windows-arm64"),
			release("1.2.4", "darwin-arm64"),
		},
	}
}

func TestCatalog(t *testing.T) {
	t.Parallel()
	m := fixture()
	rows, err := catalog(&m)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []row{
		{version: "1.2.3", platform: platforms["windows-arm64"], isDefault: true},
		{version: "1.2.4", platform: platforms["darwin-arm64"], isDefault: true},
		{version: "0.1.0", platform: platforms["linux-amd64"], revoked: true},
		{version: "v0.1.0", platform: platforms["windows-amd64"], revoked: true},
	} {
		if !slices.Contains(rows, r) {
			t.Errorf("missing row %+v", r)
		}
	}
	for name, invalid := range map[string]func(*releasemanifest.Manifest){
		"zero sequence":       func(m *releasemanifest.Manifest) { m.Sequence = 0 },
		"no default":          func(m *releasemanifest.Manifest) { m.Releases[0].Default = false; m.Releases[1].Default = false },
		"revoked default":     func(m *releasemanifest.Manifest) { m.RevokedVersions = []string{"v1.2.3"} },
		"invalid revocation":  func(m *releasemanifest.Manifest) { m.RevokedVersions = []string{"invalid"} },
		"unsupported version": func(m *releasemanifest.Manifest) { m.Releases[0].Version = "1.0.0-rc" },
		"duplicate release":   func(m *releasemanifest.Manifest) { m.Releases[0].Version = m.Releases[1].Version },
		"no artifacts":        func(m *releasemanifest.Manifest) { m.Releases[0].Artifacts = nil },
		"unknown platform":    func(m *releasemanifest.Manifest) { m.Releases[0].Artifacts[0].Platform = "unknown" },
		"duplicate platform":  func(m *releasemanifest.Manifest) { m.Releases[0].Artifacts[0].Platform = "windows-arm64" },
		"ambiguous default":   func(m *releasemanifest.Manifest) { m.Releases[0].Artifacts[0].Platform = "darwin-arm64" },
		"invalid digest":      func(m *releasemanifest.Manifest) { m.Releases[0].Artifacts[0].SHA256 = "ab" },
		"invalid URL":         func(m *releasemanifest.Manifest) { m.Releases[0].Artifacts[0].URL = "http://example.com" },
		"credentials":         func(m *releasemanifest.Manifest) { m.Releases[0].Artifacts[0].URL = "https://user@example.com" },
	} {
		t.Run(name, func(t *testing.T) {
			m := fixture()
			invalid(&m)
			if _, err := catalog(&m); err == nil {
				t.Fatal("accepted invalid catalog")
			}
		})
	}
}

func sign(t *testing.T, m releasemanifest.Manifest, key ed25519.PrivateKey) ([]byte, []byte) {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b, []byte(base64.RawStdEncoding.EncodeToString(ed25519.Sign(key, b)) + "\n")
}

// serve returns a fixed response for each of the two release requests.
// An artifact request would be a test failure.
func serve(t *testing.T, w *worker, manifest, signature []byte) error {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			_, _ = out.Write(manifest)
		case "/manifest.json.sig":
			_, _ = out.Write(signature)
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
			out.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	w.client = srv.Client()
	w.url = srv.URL + "/manifest.json"
	return w.refresh(t.Context())
}

func TestRejectBeforeDatabase(t *testing.T) {
	t.Parallel()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	w := worker{keys: []ed25519.PublicKey{pub}}
	m := fixture()
	data, sig := sign(t, m, key)
	if err := serve(t, &w, append(data, ' '), sig); !errors.Is(err, releasemanifest.ErrBadSignature) {
		t.Fatalf("modified bytes: %v", err)
	}
	if err := serve(t, &w, data, []byte("invalid")); !errors.Is(err, releasemanifest.ErrBadSignature) {
		t.Fatalf("bad signature: %v", err)
	}
	if err := serve(t, &w, data, append(sig, []byte(strings.Repeat(" ", releasemanifest.MaxSignatureBytes))...)); err == nil {
		t.Fatal("accepted oversized signature")
	}
	if err := serve(t, &w, make([]byte, releasemanifest.MaxManifestBytes+1), sig); err == nil || !strings.Contains(err.Error(), "oversized") {
		t.Fatalf("oversized manifest: %v", err)
	}
	m.Schema++
	data, sig = sign(t, m, key)
	if err := serve(t, &w, data, sig); err == nil {
		t.Fatal("accepted new schema")
	}
}

func TestRefreshAtStartupAndAfterFailure(t *testing.T) {
	t.Parallel()
	requests := make(chan struct{}, 2)
	server := httptest.NewTLSServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		requests <- struct{}{}
		out.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ticks := make(chan time.Time, 1)
	done := make(chan struct{})
	w := worker{url: server.URL, client: server.Client(), logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	go func() { defer close(done); w.run(ctx, ticks) }()
	for i := range 2 {
		if i > 0 {
			ticks <- time.Now()
		}
		select {
		case <-requests:
		case <-ctx.Done():
			t.Fatal("missed release refresh")
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not stop")
	}
}

func TestRefreshPersistsSignedCatalog(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	ctx := t.Context()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	// Construct a fresh worker on each request to exercise the persisted
	// checkpoint, including retries after a restart.
	refresh := func(m releasemanifest.Manifest) error {
		t.Helper()
		b, sig := sign(t, m, key)
		return serve(t, &worker{database: database, keys: []ed25519.PublicKey{pub}, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}, b, sig)
	}
	check := func(version string, count int) {
		t.Helper()
		var got string
		if err := database.Pool.QueryRow(ctx, "SELECT version FROM agent_releases WHERE host_os = 1 AND arch = 1 AND is_default").Scan(&got); err != nil || got != version {
			t.Fatalf("default: %q, %v, want %q", got, err, version)
		}
		batch, err := events.After(ctx, database.Pool, 0, 10)
		if err != nil || len(batch) != count {
			t.Fatalf("got %v, %v, want %d change events", batch, err, count)
		}
		for _, e := range batch {
			if e.Kind != events.KindAgentReleasesChanged {
				t.Errorf("unexpected event %+v", e)
			}
		}
	}
	m := fixture()
	for range 2 {
		if err := refresh(m); err != nil {
			t.Fatal(err)
		}
		check("1.2.3", 1)
	}
	m.Releases[0].Version = "1.2.5"
	for _, sequence := range []uint64{2, 1} {
		m.Sequence = sequence
		if err := refresh(m); !errors.Is(err, errRollback) {
			t.Fatalf("sequence %d: %v", sequence, err)
		}
		check("1.2.3", 1)
	}
	// Fail the event after the table and checkpoint writes. Both must roll back.
	if _, err := database.Pool.Exec(ctx, fmt.Sprintf("ALTER TABLE control_events ADD CONSTRAINT reject_releases CHECK (kind <> %d) NOT VALID", events.KindAgentReleasesChanged)); err != nil {
		t.Fatal(err)
	}
	m.Sequence = math.MaxUint64
	if err := refresh(m); err == nil {
		t.Fatal("committed without a change event")
	}
	check("1.2.3", 1)
	if _, err := database.Pool.Exec(ctx, "ALTER TABLE control_events DROP CONSTRAINT reject_releases"); err != nil {
		t.Fatal(err)
	}
	if err := refresh(m); err != nil {
		t.Fatal(err)
	}
	check("1.2.5", 2)
	m.Sequence--
	if err := refresh(m); !errors.Is(err, errRollback) {
		t.Fatalf("rollback near uint64 limit: %v", err)
	}
}

func TestConcurrentPublication(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	ctx := t.Context()
	m := fixture()
	rows, err := catalog(&m)
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for _, sequence := range []uint64{3, 4} {
		go func() {
			_, err := publish(ctx, database, sequence, sha256.Sum256([]byte{byte(sequence)}), rows)
			results <- err
		}()
	}
	for range 2 {
		if err := <-results; err != nil && !errors.Is(err, errRollback) {
			t.Fatal(err)
		}
	}
	var got string
	if err := database.Pool.QueryRow(ctx, "SELECT sequence::text FROM agent_release_checkpoint").Scan(&got); err != nil || got != "4" {
		t.Fatalf("checkpoint %s: %v", got, err)
	}
}
