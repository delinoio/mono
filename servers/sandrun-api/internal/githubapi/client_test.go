// SPDX-License-Identifier: FSL-1.1-ALv2

package githubapi_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi"
	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi/githubfake"
	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

func newClient(t *testing.T) (*githubapi.Client, *githubfake.Fake, *bytes.Buffer) {
	t.Helper()
	f := githubfake.New(nil)
	t.Cleanup(f.Server.Close)
	logs := &bytes.Buffer{}
	c := githubapi.New(f.Config(), nil, slog.New(slog.NewJSONHandler(logs, nil)), nil)
	return c, f, logs
}

// TestSignature checks the documented test vector and the rejections.
func TestSignature(t *testing.T) {
	t.Parallel()
	secret, body := []byte("It's a Secret to Everybody"), []byte("Hello, World!")
	want := "sha256=757107ea0eb2509fc211221cce984b8a37570b6d7586c22c46f4379c8b043e17"
	if got := githubapi.Sign(secret, body); got != want {
		t.Fatalf("sign = %s", got)
	}
	if !githubapi.VerifySignature(secret, body, want) || !githubapi.VerifySignature(secret, body, "sha256="+strings.ToUpper(want[7:])) {
		t.Fatal("valid signature rejected")
	}
	for _, bad := range []string{"", "sha256=", want[:len(want)-1], "sha1=" + want[7:], want[:len(want)-1] + "0", "sha256=" + strings.Repeat("zz", 32)} {
		if githubapi.VerifySignature(secret, body, bad) {
			t.Errorf("accepted %q", bad)
		}
	}
	if githubapi.VerifySignature([]byte("other"), body, want) || githubapi.VerifySignature(secret, []byte("Hello, World?"), want) {
		t.Fatal("accepted another secret or body")
	}
}

func TestAppJWT(t *testing.T) {
	t.Parallel()
	now := func() time.Time { return time.Unix(1_800_000_000, 0) }
	f := githubfake.New(now)
	t.Cleanup(f.Server.Close)
	c := githubapi.New(f.Config(), f.Server.Client(), slog.New(slog.DiscardHandler), now)

	raw, err := c.AppJWT()
	if err != nil {
		t.Fatal(err)
	}
	token, err := jwt.ParseSigned(raw, []jose.SignatureAlgorithm{jose.RS256})
	if err != nil {
		t.Fatal(err)
	}
	header, err := base64.RawURLEncoding.DecodeString(strings.SplitN(raw, ".", 2)[0])
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]string
	if err := json.Unmarshal(header, &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 2 || fields["alg"] != "RS256" || fields["typ"] != "JWT" {
		t.Fatalf("unexpected protected header: %s", header)
	}

	var claims map[string]json.RawMessage
	if err := token.Claims(&f.PrivateKey.PublicKey, &claims); err != nil {
		t.Fatal(err)
	}
	if len(claims) != 3 || string(claims["iss"]) != fmt.Sprintf("%q", f.ClientID) ||
		string(claims["iat"]) != "1799999940" || string(claims["exp"]) != "1800000540" {
		t.Fatalf("unexpected claims: %s", claims)
	}
}

func TestInstallationTokenCache(t *testing.T) {
	t.Parallel()
	c, f, _ := newClient(t)
	f.AddInstallation(1, "acme", "Organization")
	ctx := context.Background()
	t1, err := c.InstallationToken(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	t2, _ := c.InstallationToken(ctx, 1)
	if t1 != t2 || f.Calls("create_installation_token") != 1 {
		t.Fatalf("token not cached: %d calls", f.Calls("create_installation_token"))
	}
	if _, err := c.InstallationToken(ctx, 2); !githubapi.IsNotFound(err) {
		t.Fatalf("unknown installation: %v", err)
	}
	f.SetSuspended(1, true)
	if _, err := c.RunnerGroups(ctx, 1, "acme"); githubapi.StatusOf(err) != 403 {
		t.Fatalf("suspended: %v", err)
	}
}

func TestInstallationStateUsesAppJWT(t *testing.T) {
	t.Parallel()
	c, f, _ := newClient(t)
	f.AddInstallation(1, "acme", "Organization")
	for _, want := range []bool{false, true, false} {
		f.SetSuspended(1, want)
		got, err := c.InstallationState(t.Context(), 1)
		if err != nil || got.Suspended != want || got.Login != "acme" {
			t.Fatalf("installation suspended = %v, error = %v, want %v", got, err, want)
		}
	}
	if got := f.Calls("create_installation_token"); got != 0 {
		t.Fatalf("installation token requests = %d, want 0", got)
	}
}

func TestInstallationStateRejectsUnverifiableResponse(t *testing.T) {
	t.Parallel()
	_, f, _ := newClient(t)
	for _, tc := range []struct {
		name string
		body string
	}{
		{"missing state", `{"id":1,"account":{"login":"acme"}}`},
		{"invalid timestamp", `{"id":1,"account":{"login":"acme"},"suspended_at":"invalid"}`},
		{"invalid type", `{"id":1,"account":{"login":"acme"},"suspended_at":false}`},
		{"wrong installation", `{"id":2,"account":{"login":"acme"},"suspended_at":null}`},
		{"missing login", `{"id":1,"account":{},"suspended_at":null}`},
		{"blank login", `{"id":1,"account":{"login":" "},"suspended_at":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer upstream.Close()
			cfg := f.Config()
			cfg.APIOrigin = upstream.URL
			c := githubapi.New(cfg, upstream.Client(), slog.New(slog.DiscardHandler), nil)
			if _, err := c.InstallationState(t.Context(), 1); err == nil {
				t.Fatal("accepted unverifiable installation state")
			}
		})
	}
}

func TestInstallationStateRequiresCompleteJSON(t *testing.T) {
	t.Parallel()
	const response = `{"id":1,"account":{"login":"acme"},"suspended_at":null}`
	const bodyLimit = 4 << 20
	fake := githubfake.New(nil)
	t.Cleanup(fake.Server.Close)
	for _, tc := range []struct {
		name     string
		suffix   string
		short    bool
		wantFail bool
	}{
		{name: "complete with JSON whitespace", suffix: " \t\r\n"},
		{name: "exact size limit", suffix: strings.Repeat(" ", bodyLimit-len(response))},
		{name: "over size limit", suffix: strings.Repeat(" ", bodyLimit-len(response)+1), wantFail: true},
		{name: "short HTTP body", short: true, wantFail: true},
		{name: "trailing text", suffix: "private-response-detail", wantFail: true},
		{name: "second JSON value", suffix: " {}", wantFail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.short {
					w.Header().Set("Content-Length", fmt.Sprint(len(response)+1))
				}
				_, _ = fmt.Fprint(w, response, tc.suffix)
			}))
			t.Cleanup(upstream.Close)
			cfg := fake.Config()
			cfg.APIOrigin = upstream.URL
			var logs bytes.Buffer
			client := githubapi.New(cfg, upstream.Client(), slog.New(slog.NewJSONHandler(&logs, nil)), nil)
			got, err := client.InstallationState(t.Context(), 1)
			if tc.wantFail {
				if err == nil || err.Error() != "github get_installation: invalid response body" || got != (githubapi.InstallationState{}) {
					t.Fatalf("installation state = %+v, error = %v, want invalid response body", got, err)
				}
				if !strings.Contains(logs.String(), `"status":200`) || strings.Contains(logs.String(), "private-response-detail") {
					t.Fatal("expected a body-free diagnostic with the upstream HTTP status")
				}
				return
			}
			if err != nil || got != (githubapi.InstallationState{Login: "acme"}) {
				t.Fatalf("installation state = %+v, error = %v, want active acme installation", got, err)
			}
		})
	}
}

func TestDelayedUnauthorizedPreservesReplacementInstallationToken(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var mints, requests atomic.Int32
	token := func(number int32) string { return fmt.Sprintf("test-installation-token-%d", number) }
	delayedStarted := make(chan struct{})
	releaseDelayed := make(chan struct{})
	steps := []struct {
		tokenNumber int32
		status      int
	}{
		{1, http.StatusUnauthorized}, // Delayed until after token 2 succeeds.
		{1, http.StatusUnauthorized},
		{2, http.StatusOK},
		{2, http.StatusOK},
		{2, http.StatusUnauthorized},
		{3, http.StatusOK},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /app/installations/1/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		if err := json.NewEncoder(w).Encode(map[string]string{"token": token(mints.Add(1))}); err != nil {
			t.Errorf("encode token response: %v", err)
		}
	})
	mux.HandleFunc("GET /orgs/acme/actions/runner-groups", func(w http.ResponseWriter, r *http.Request) {
		call := int(requests.Add(1))
		if call > len(steps) {
			t.Errorf("unexpected runner group request %d", call)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		step := steps[call-1]
		if r.Header.Get("Authorization") != "Bearer "+token(step.tokenNumber) {
			t.Errorf("runner group request %d used the wrong bearer", call)
		}
		if call == 1 {
			close(delayedStarted)
			select {
			case <-releaseDelayed:
			case <-r.Context().Done():
				return
			}
		}
		w.WriteHeader(step.status)
		if step.status == http.StatusOK {
			_, _ = fmt.Fprint(w, `{"total_count":0,"runner_groups":[]}`)
		}
	})
	upstream := httptest.NewServer(mux)
	t.Cleanup(upstream.Close)
	f := githubfake.New(nil)
	t.Cleanup(f.Server.Close)
	cfg := f.Config()
	cfg.APIOrigin = upstream.URL
	c := githubapi.New(cfg, upstream.Client(), slog.New(slog.DiscardHandler), nil)

	list := func() error {
		_, err := c.RunnerGroups(ctx, 1, "acme")
		return err
	}
	requireUnauthorized := func(label string, err error) {
		t.Helper()
		var apiErr *githubapi.Error
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnauthorized || apiErr.Op != "list_runner_groups" {
			t.Fatalf("%s: got %v, want the runner group HTTP 401", label, err)
		}
	}
	requireSuccess := func(label string, wantMints int32) {
		t.Helper()
		if err := list(); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		if got := mints.Load(); got != wantMints {
			t.Fatalf("%s: got %d token mints, want %d", label, got, wantMints)
		}
	}

	delayedResult := make(chan error, 1)
	go func() { delayedResult <- list() }()
	select {
	case <-delayedStarted:
	case err := <-delayedResult:
		t.Fatalf("request returned before reaching the delayed handler: %v", err)
	case <-ctx.Done():
		t.Fatal("timed out waiting for the delayed request")
	}
	requireUnauthorized("reject the initial token", list())
	requireSuccess("mint and use the replacement token", 2)
	close(releaseDelayed)
	requireUnauthorized("return the delayed 401", <-delayedResult)
	requireSuccess("reuse the replacement after the delayed 401", 2)
	requireUnauthorized("reject the replacement token", list())
	requireSuccess("refresh after the current token is rejected", 3)
}

func TestRunners(t *testing.T) {
	t.Parallel()
	c, f, logs := newClient(t)
	f.AddInstallation(1, "acme", "Organization")
	ctx := context.Background()
	groups, err := c.RunnerGroups(ctx, 1, "acme")
	if err != nil || len(groups) != 2 || !groups[0].Default {
		t.Fatalf("groups = %v, %v", groups, err)
	}
	jit, err := c.GenerateJITConfig(ctx, 1, "acme", "sandrun-r1", 1, []string{"sandrun-linux"})
	if err != nil || jit.Runner.ID == 0 || jit.EncodedJITConfig == "" {
		t.Fatalf("jit = %v, %v", jit, err)
	}
	if _, err := c.GenerateJITConfig(ctx, 1, "acme", "sandrun-r1", 1, []string{"sandrun-linux"}); !errors.Is(err, githubapi.ErrRunnerNameTaken) {
		t.Fatalf("duplicate name: %v", err)
	}
	found, err := c.FindRunner(ctx, 1, "acme", "sandrun-r1")
	if err != nil || found == nil || found.ID != jit.Runner.ID {
		t.Fatalf("find = %v, %v", found, err)
	}
	if found, err := c.FindRunner(ctx, 1, "acme", "sandrun-r2"); err != nil || found != nil {
		t.Fatalf("find sandrun-r2: runner = %v, error = %v, want both nil", found, err)
	}
	f.SetBusy("sandrun-r1", true)
	if err := c.DeleteRunner(ctx, 1, "acme", jit.Runner.ID); !errors.Is(err, githubapi.ErrRunnerRefused) {
		t.Fatalf("busy delete: %v", err)
	}
	if runner, err := c.GetRunner(ctx, 1, "acme", jit.Runner.ID); err != nil || runner == nil || !runner.Busy {
		t.Fatalf("busy runner read: runner = %v, error = %v, want busy", runner, err)
	}
	f.SetBusy("sandrun-r1", false)
	if runner, err := c.GetRunner(ctx, 1, "acme", jit.Runner.ID); err != nil || runner == nil || runner.Busy {
		t.Fatalf("idle runner read: runner = %v, error = %v, want not busy", runner, err)
	}
	if err := c.DeleteRunner(ctx, 1, "acme", jit.Runner.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteRunner(ctx, 1, "acme", jit.Runner.ID); !errors.Is(err, githubapi.ErrRunnerNotFound) {
		t.Fatalf("delete of a removed runner: got %v, want ErrRunnerNotFound", err)
	}
	if runner, err := c.GetRunner(ctx, 1, "acme", jit.Runner.ID); err != nil || runner != nil {
		t.Fatalf("read of a removed runner: runner = %v, error = %v, want both nil", runner, err)
	}
	if strings.Contains(logs.String(), jit.EncodedJITConfig) || strings.Contains(logs.String(), "ghs_") {
		t.Fatal("logs contain a secret")
	}
	if !strings.Contains(logs.String(), `"status":409`) || !strings.Contains(logs.String(), `"status":422`) {
		t.Fatalf("errors not logged with their status: %s", logs.String())
	}
}

func TestDeleteRunnerSecondaryRateLimitBody(t *testing.T) {
	t.Parallel()
	const message = "You have exceeded a secondary rate limit. Private response detail."
	const response = `{"message":"` + message + `"}`
	// The client classifies at most 8 KiB of a 403 body.
	const classificationCap = 8 << 10
	padded := func(body string, size int) string { return body + strings.Repeat(" ", size-len(body)) }
	const ordinary = `{"message":"Resource not accessible by integration"}`
	for _, tc := range []struct {
		name         string
		body         string
		rateLimited  bool
		unclassified bool
	}{
		{name: "message", body: response, rateLimited: true},
		{name: "nested message", body: `{"errors":[` + response + `]}`},
		{name: "malformed JSON", body: response + " trailing data"},
		{name: "ordinary refusal", body: ordinary},
		{name: "body at the cap", body: padded(ordinary, classificationCap)},
		{name: "body one byte over the cap", body: padded(ordinary, classificationCap+1), unclassified: true},
		{name: "oversized body", body: response + strings.Repeat(" ", 64<<10), unclassified: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := githubfake.New(nil)
			t.Cleanup(fake.Server.Close)
			fake.AddInstallation(1, "acme", "Organization")
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodDelete {
					fake.Server.Config.Handler.ServeHTTP(w, r)
					return
				}
				w.Header().Set("X-RateLimit-Remaining", "10")
				w.WriteHeader(http.StatusForbidden)
				_, _ = fmt.Fprint(w, tc.body)
			}))
			t.Cleanup(server.Close)
			cfg := fake.Config()
			cfg.APIOrigin = server.URL
			var logs bytes.Buffer
			c := githubapi.New(cfg, server.Client(), slog.New(slog.NewJSONHandler(&logs, nil)), nil)
			err := c.DeleteRunner(t.Context(), 1, "acme", 42)
			if got := githubapi.RunnerDeletionStatus(err); got != http.StatusForbidden {
				t.Fatalf("runner deletion status = %d (%v), want 403", got, err)
			}
			if got := githubapi.IsRateLimited(err); got != tc.rateLimited {
				t.Errorf("rate limited = %t, want %t", got, tc.rateLimited)
			}
			if got := githubapi.IsUnclassifiedForbidden(err); got != tc.unclassified {
				t.Errorf("unclassified = %t, want %t", got, tc.unclassified)
			}
			if err.Error() != "github delete_runner: HTTP 403" || strings.Contains(logs.String(), "Private response detail") {
				t.Fatal("unexpected diagnostics for GitHub 403")
			}
		})
	}
}

// deadlineOnDelete is an http.RoundTripper that gives the response body read
// of each DELETE request a deadline of its own, and leaves every other request
// without one. The deadline ends a derived context, so the context of the
// caller stays active, like with http.Client.Timeout. It starts only when the
// response headers arrive, so a loaded runner that delays the request or the
// handler cannot spend the deadline before the response body is read.
type deadlineOnDelete struct {
	base    http.RoundTripper
	timeout time.Duration
}

func (d deadlineOnDelete) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodDelete {
		return d.base.RoundTrip(req)
	}
	ctx, cancel := context.WithCancel(req.Context())
	resp, err := d.base.RoundTrip(req.WithContext(ctx))
	if err != nil {
		cancel()
		return nil, err
	}
	timer := time.AfterFunc(d.timeout, cancel)
	resp.Body = cancelOnClose{ReadCloser: resp.Body, cancel: func() {
		timer.Stop()
		cancel()
	}}
	return resp, nil
}

type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c cancelOnClose) Close() error {
	defer c.cancel()
	return c.ReadCloser.Close()
}

func TestDeleteRunnerUnreadableForbiddenBody(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// stall holds the body open until the HTTP deadline instead of cutting it short.
		stall bool
	}{
		{name: "stalled body", stall: true},
		{name: "truncated body"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := githubfake.New(nil)
			t.Cleanup(fake.Server.Close)
			fake.AddInstallation(1, "acme", "Organization")
			release := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodDelete {
					fake.Server.Config.Handler.ServeHTTP(w, r)
					return
				}
				w.Header().Set("X-RateLimit-Remaining", "10")
				w.Header().Set("Content-Length", "1024")
				w.WriteHeader(http.StatusForbidden)
				_, _ = fmt.Fprint(w, `{"message":"`)
				if tc.stall {
					w.(http.Flusher).Flush()
					select {
					case <-r.Context().Done():
					case <-release:
					}
				}
			}))
			t.Cleanup(server.Close)
			t.Cleanup(func() { close(release) })
			cfg := fake.Config()
			cfg.APIOrigin = server.URL
			// The HTTP deadline is shorter than the test context, which stays active.
			// It covers only the response body read of the DELETE request, so a
			// loaded CI runner cannot spend it on another request or on the wait
			// for the response headers before the stalled body is reached.
			httpClient := &http.Client{Transport: deadlineOnDelete{base: http.DefaultTransport, timeout: 300 * time.Millisecond}}
			c := githubapi.New(cfg, httpClient, slog.New(slog.DiscardHandler), nil)
			ctx := t.Context()
			err := c.DeleteRunner(ctx, 1, "acme", 42)
			if ctx.Err() != nil {
				t.Fatal("the parent context ended; the test needs an active parent")
			}
			if got := githubapi.RunnerDeletionStatus(err); got != http.StatusForbidden {
				t.Fatalf("runner deletion status = %d (%v), want 403", got, err)
			}
			if githubapi.IsRateLimited(err) {
				t.Error("an unreadable body must not be reported as a rate limit")
			}
			if !githubapi.IsUnclassifiedForbidden(err) {
				t.Error("an unreadable 403 body was not marked as unclassified")
			}
		})
	}
}

func TestOAuth(t *testing.T) {
	t.Parallel()
	c, f, logs := newClient(t)
	f.AddInstallation(1, "acme", "Organization", "octo")
	f.AddInstallation(2, "octo", "User", "octo")
	f.AddInstallation(3, "other", "Organization", "someone")
	f.AddCode("code-1", "octo")
	ctx := context.Background()
	if _, err := c.ExchangeCode(ctx, "wrong"); !errors.Is(err, githubapi.ErrBadCode) {
		t.Fatalf("bad code: %v", err)
	}
	token, err := c.ExchangeCode(ctx, "code-1")
	if err != nil || !strings.HasPrefix(token, "ghu_") {
		t.Fatalf("token: %v", err)
	}
	list, err := c.UserInstallations(ctx, token)
	if err != nil || len(list) != 2 {
		t.Fatalf("installations = %v, %v", list, err)
	}
	for _, inst := range list {
		if inst.IsOrganization() != (inst.ID == 1) {
			t.Errorf("installation %d organization = %v", inst.ID, inst.IsOrganization())
		}
	}
	if strings.Contains(logs.String(), "code-1") || strings.Contains(logs.String(), token) {
		t.Fatal("logs contain a secret")
	}
	if got := c.InstallURL("s t"); got != f.Server.URL+"/apps/sandrun-test/installations/new?state=s+t" {
		t.Fatalf("install url = %s", got)
	}
}

func TestCheckOrganizationAdmin(t *testing.T) {
	t.Parallel()
	c, f, logs := newClient(t)
	inst := f.AddInstallation(1, "acme", "Organization", "octo", "reader")
	f.Update(func() { inst.NonAdmins = []string{"reader"} })
	ctx := context.Background()
	token := func(user string) string {
		t.Helper()
		f.AddCode("code-"+user, user)
		token, err := c.ExchangeCode(ctx, "code-"+user)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	admin, reader := token("octo"), token("reader")
	if err := c.CheckOrganizationAdmin(ctx, admin, "acme"); err != nil {
		t.Fatalf("admin: %v", err)
	}
	if err := c.CheckOrganizationAdmin(ctx, reader, "acme"); githubapi.StatusOf(err) != http.StatusForbidden {
		t.Fatalf("reader: %v", err)
	}
	if err := c.CheckOrganizationAdmin(ctx, admin, "other"); !githubapi.IsNotFound(err) {
		t.Fatalf("unknown organization: %v", err)
	}
	if strings.Contains(logs.String(), admin) || strings.Contains(logs.String(), reader) {
		t.Fatal("logs contain a secret")
	}
}

// TestCheckOrganizationAdminAnswer checks the request of the administrator
// check, and that a 200 without a runner listing is no positive answer.
func TestCheckOrganizationAdminAnswer(t *testing.T) {
	t.Parallel()
	for body, wantErr := range map[string]bool{
		`{"total_count":0,"runners":[]}`: false,
		`{}`:                             true,
		`null`:                           true,
		`[]`:                             true,
		``:                               true,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/orgs/acme/actions/runners" || r.URL.RawQuery != "per_page=1" ||
				r.Header.Get("Authorization") != "Bearer user-token" {
				t.Errorf("request %s %s", r.Method, r.URL)
			}
			_, _ = io.WriteString(w, body)
		}))
		c := githubapi.New(githubapi.Config{APIOrigin: server.URL}, nil, slog.New(slog.DiscardHandler), nil)
		if err := c.CheckOrganizationAdmin(t.Context(), "user-token", "acme"); (err != nil) != wantErr {
			t.Errorf("body %q: %v", body, err)
		}
		server.Close()
	}
}

func TestListDeliveries(t *testing.T) {
	t.Parallel()
	now := time.Now()
	c, f, _ := newClient(t)
	f.TargetClient = f.Server.Client()
	f.Target = f.Server.URL + "/nowhere" // answers 404
	for i := 0; i < 250; i++ {
		f.Send("workflow_job", map[string]int{"i": i})
	}
	list, err := c.ListDeliveries(context.Background(), now.Add(-time.Hour))
	if err != nil || len(list) != 250 || f.Calls("list_hook_deliveries") != 3 {
		t.Fatalf("list = %d, %v, calls %d", len(list), err, f.Calls("list_hook_deliveries"))
	}
	if list[0].ID < list[1].ID {
		t.Fatal("not newest first")
	}
	requested := list[0]
	if err := c.Redeliver(context.Background(), requested.ID); err != nil {
		t.Fatal(err)
	}
	// The fake answers 202 and sends the redelivery in a goroutine after the
	// response. Wait for that attempt to be recorded, so it cannot outlive the
	// test and the cleanup that closes the server.
	redelivered := func() bool {
		for _, d := range f.Deliveries() {
			if d.Redelivery && d.GUID == requested.GUID {
				if d.StatusCode != http.StatusNotFound {
					t.Fatalf("redelivery of %s answered %d, want 404 from the /nowhere target", d.GUID, d.StatusCode)
				}
				return true
			}
		}
		return false
	}
	deadline := time.Now().Add(10 * time.Second)
	for !redelivered() {
		if time.Now().After(deadline) {
			t.Fatalf("no completed redelivery of delivery %d (%s) within 10s", requested.ID, requested.GUID)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := c.Redeliver(context.Background(), 1); githubapi.StatusOf(err) != 404 {
		t.Fatalf("unknown delivery: %v", err)
	}
}

func TestListDeliveriesBeyondPage100(t *testing.T) {
	t.Parallel()
	since := time.Date(2026, time.November, 24, 0, 0, 0, 0, time.UTC)
	now := since
	f := githubfake.New(func() time.Time { return now })
	t.Cleanup(f.Server.Close)
	c := githubapi.New(f.Config(), nil, slog.New(slog.DiscardHandler), func() time.Time { return now })

	atCutoff := f.SendLost("workflow_job", nil)
	f.Update(func() { now = since.Add(time.Hour) })
	for range 10_000 {
		f.SendLost("workflow_job", nil)
	}

	list, err := c.ListDeliveries(t.Context(), since)
	if err != nil || len(list) != 10_001 || f.Calls("list_hook_deliveries") != 101 {
		t.Fatalf("list = %d deliveries, %v, %d page requests", len(list), err, f.Calls("list_hook_deliveries"))
	}
	if last := list[len(list)-1]; last.GUID != atCutoff || !last.DeliveredAt.Equal(since) {
		t.Fatalf("last delivery = %+v, want %s at %s", last, atCutoff, since)
	}
}

func TestListDeliveriesPagination(t *testing.T) {
	t.Parallel()
	since := time.Date(2026, time.November, 24, 0, 0, 0, 0, time.UTC)
	f := githubfake.New(nil)
	t.Cleanup(f.Server.Close)
	var foreignCalls atomic.Int32
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		foreignCalls.Add(1)
		http.Error(w, "unexpected request", http.StatusInternalServerError)
	}))
	t.Cleanup(foreign.Close)

	for _, tt := range []struct {
		name      string
		wantPages int32
		wantIDs   []int64
	}{
		{name: "end", wantPages: 1, wantIDs: []int64{1}},
		{name: "previous link only", wantPages: 1, wantIDs: []int64{1}},
		{name: "split links", wantPages: 2, wantIDs: []int64{1, 2}},
		{name: "combined links", wantPages: 2, wantIDs: []int64{1, 2}},
		{name: "comma cursor", wantPages: 2, wantIDs: []int64{1, 2}},
		{name: "comma cursor combined links", wantPages: 2, wantIDs: []int64{1, 2}},
		{name: "comma cursor split links", wantPages: 2, wantIDs: []int64{1, 2}},
		{name: "comma cursor before neighbor", wantPages: 2, wantIDs: []int64{1, 2}},
		{name: "comma cursor foreign origin", wantPages: 1, wantIDs: []int64{1}},
		{name: "cutoff", wantPages: 1, wantIDs: []int64{1}},
		{name: "foreign origin", wantPages: 1, wantIDs: []int64{1}},
		{name: "empty page with cursor", wantPages: 2, wantIDs: []int64{2}},
		{name: "empty later page", wantPages: 2, wantIDs: []int64{1}},
		{name: "null page", wantPages: 1},
		{name: "null later page", wantPages: 2},
		{name: "cycle", wantPages: 2},
		{name: "http error", wantPages: 2},
		{name: "canceled", wantPages: 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			// The canceled case owns its deadline: if the caller's cancellation never
			// reaches the server request, this timer releases the handler and the
			// bounded client context ends the call, so the subtest fails instead of
			// hanging until the package timeout.
			const cancelDeadline = 5 * time.Second
			release := make(chan struct{})
			timer := time.AfterFunc(cancelDeadline, func() { close(release) })
			defer timer.Stop()
			handlerSawCancel := make(chan struct{})
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				page := calls.Add(1)
				if page > tt.wantPages {
					t.Error("requested an extra page")
					http.Error(w, "unexpected request", http.StatusInternalServerError)
					return
				}
				items := []githubapi.Delivery{{ID: int64(page), DeliveredAt: since, StatusCode: 500}}
				origin := "http://" + r.Host
				var next string
				if page == 1 {
					switch tt.name {
					case "previous link only":
						w.Header().Set("Link", fmt.Sprintf(`<%s/app/hook/deliveries?cursor=0>; rel="prev"`, origin))
					case "split links", "combined links":
						prevLink := fmt.Sprintf(`<%s/app/hook/deliveries?cursor=0>; rel="prev"`, origin)
						nextLink := fmt.Sprintf(`<%s/app/hook/deliveries?cursor=2>; rel="next"`, origin)
						if tt.name == "split links" {
							w.Header().Add("Link", prevLink)
							w.Header().Add("Link", nextLink)
						} else {
							w.Header().Set("Link", prevLink+", "+nextLink)
						}
					case "comma cursor":
						w.Header().Set("Link", fmt.Sprintf(`<%s/app/hook/deliveries?cursor=abc,def>; rel="next"`, origin))
					case "comma cursor combined links", "comma cursor split links":
						// The neighbor's quoted title holds a comma, like the cursor does.
						prevLink := fmt.Sprintf(`<%s/app/hook/deliveries?cursor=0>; rel="prev"; title="Earlier, page"`, origin)
						nextLink := fmt.Sprintf(`<%s/app/hook/deliveries?cursor=abc,def>; rel="next"`, origin)
						if tt.name == "comma cursor split links" {
							w.Header().Add("Link", prevLink)
							w.Header().Add("Link", nextLink)
						} else {
							w.Header().Set("Link", prevLink+", "+nextLink)
						}
					case "comma cursor before neighbor":
						w.Header().Set("Link", fmt.Sprintf(`<%[1]s/app/hook/deliveries?cursor=abc,def>; rel="next", <%[1]s/app/hook/deliveries?cursor=0>; title="Earlier, page"; rel="prev"`, origin))
					case "comma cursor foreign origin":
						w.Header().Set("Link", fmt.Sprintf(`<%s/app/hook/deliveries?cursor=abc,def>; rel="next"`, foreign.URL))
					case "cutoff":
						items = append(items, githubapi.Delivery{ID: 2, DeliveredAt: since.Add(-time.Second), StatusCode: 500})
						next = "cursor=2"
					case "foreign origin":
						origin = foreign.URL
						next = "cursor=2"
					case "empty page with cursor":
						items = []githubapi.Delivery{}
						next = "cursor=2"
					case "null page":
						items = nil // encodes as null
					case "cycle", "http error", "canceled", "empty later page", "null later page":
						next = "cursor=2"
					}
				} else {
					wantRawQuery := "cursor=2"
					if strings.HasPrefix(tt.name, "comma cursor") {
						// The request must carry the cursor exactly as the Link target
						// wrote it, with its literal comma.
						wantRawQuery = "cursor=abc,def"
					}
					if r.URL.RawQuery != wantRawQuery {
						t.Errorf("requested raw query %q, want %q", r.URL.RawQuery, wantRawQuery)
					}
					switch tt.name {
					case "empty later page":
						items = []githubapi.Delivery{}
					case "null later page":
						items = nil // encodes as null
					case "cycle":
						next = "per_page=100"
					case "http error":
						http.Error(w, "listing failed", http.StatusBadGateway)
						return
					case "canceled":
						cancel()
						select {
						case <-r.Context().Done():
							close(handlerSawCancel)
						case <-release:
							t.Errorf("handler did not see the caller's cancellation within %v", cancelDeadline)
						}
						return
					}
				}
				if next != "" {
					w.Header().Set("Link", fmt.Sprintf(`<%s/app/hook/deliveries?%s>; rel="next"`, origin, next))
				}
				if err := json.NewEncoder(w).Encode(items); err != nil {
					t.Errorf("encode deliveries: %v", err)
				}
			}))
			t.Cleanup(upstream.Close)
			cfg := f.Config()
			cfg.APIOrigin = upstream.URL
			c := githubapi.New(cfg, upstream.Client(), slog.New(slog.DiscardHandler), nil)
			callCtx := ctx
			if tt.name == "canceled" {
				// Outlast the handler deadline so the handler reports first.
				var stop context.CancelFunc
				callCtx, stop = context.WithTimeout(ctx, cancelDeadline+2*time.Second)
				defer stop()
			}
			list, err := c.ListDeliveries(callCtx, since)

			switch tt.name {
			case "null page", "null later page":
				if err == nil || !strings.Contains(err.Error(), "invalid response body") {
					t.Errorf("null page error = %v", err)
				}
				if list != nil {
					t.Errorf("null page returned %d deliveries, want none", len(list))
				}
			case "cycle":
				if err == nil || !strings.Contains(err.Error(), "pagination cycle") {
					t.Errorf("cycle error = %v", err)
				}
			case "http error":
				if githubapi.StatusOf(err) != http.StatusBadGateway {
					t.Errorf("later page error = %v", err)
				}
			case "canceled":
				if !errors.Is(err, context.Canceled) {
					t.Errorf("cancellation error = %v", err)
				}
				// The client returns as soon as it sees the cancellation, which can be
				// before the server goroutine observes its request context closing
				// (observed on Windows runners), so wait for the handler instead of
				// sampling its state.
				select {
				case <-handlerSawCancel:
				case <-release:
					// The handler already reported the missed cancellation.
				}
			default:
				if err != nil {
					t.Errorf("list error = %v", err)
				}
			}
			var ids []int64
			for _, delivery := range list {
				ids = append(ids, delivery.ID)
			}
			if !slices.Equal(ids, tt.wantIDs) {
				t.Errorf("listed delivery IDs %v, want %v", ids, tt.wantIDs)
			}
			if pages := calls.Load(); pages != tt.wantPages {
				t.Errorf("listed %d pages, want %d", pages, tt.wantPages)
			}
		})
	}
	if calls := foreignCalls.Load(); calls != 0 {
		t.Errorf("foreign origin received %d requests", calls)
	}
}

// TestListPageLimit checks the 50-request cap of UserInstallations and
// RunnerGroups: a full last page with more items reported is an error without
// a partial result, and complete lists at and below the cap still succeed.
func TestListPageLimit(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name       string
		totalCount int
		// itemsOnPage returns the number of items of a page (1-based).
		itemsOnPage func(page int) int
		wantItems   int
		wantPages   int32
		wantErr     bool
	}{
		{name: "full page 50 with more reported", totalCount: 5001, itemsOnPage: func(int) int { return 100 }, wantPages: 50, wantErr: true},
		{name: "full page 50 reaching the total", totalCount: 5000, itemsOnPage: func(int) int { return 100 }, wantItems: 5000, wantPages: 50},
		{name: "short second page", totalCount: 101, itemsOnPage: func(page int) int {
			if page == 1 {
				return 100
			}
			return 1
		}, wantItems: 101, wantPages: 2},
	} {
		for _, endpoint := range []string{"installations", "runner_groups"} {
			t.Run(tt.name+"/"+endpoint, func(t *testing.T) {
				t.Parallel()
				var pages atomic.Int32
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, "/access_tokens") {
						w.WriteHeader(http.StatusCreated)
						_, _ = fmt.Fprint(w, `{"token":"installation-token","expires_at":"2099-01-01T00:00:00Z"}`)
						return
					}
					page, err := strconv.Atoi(r.URL.Query().Get("page"))
					if err != nil {
						t.Errorf("page query %q: %v", r.URL.RawQuery, err)
						http.Error(w, "bad page", http.StatusBadRequest)
						return
					}
					pages.Add(1)
					if page > 50 {
						t.Errorf("requested page %d beyond the 50-request cap", page)
					}
					items := make([]map[string]any, tt.itemsOnPage(page))
					for i := range items {
						items[i] = map[string]any{"id": (page-1)*100 + i + 1}
					}
					if err := json.NewEncoder(w).Encode(map[string]any{"total_count": tt.totalCount, endpoint: items}); err != nil {
						t.Errorf("encode list: %v", err)
					}
				}))
				t.Cleanup(upstream.Close)
				f := githubfake.New(nil)
				t.Cleanup(f.Server.Close)
				cfg := f.Config()
				cfg.APIOrigin = upstream.URL
				c := githubapi.New(cfg, upstream.Client(), slog.New(slog.DiscardHandler), nil)

				var got int
				var err error
				if endpoint == "installations" {
					var list []githubapi.Installation
					list, err = c.UserInstallations(t.Context(), "user-token")
					got = len(list)
				} else {
					var list []githubapi.RunnerGroup
					list, err = c.RunnerGroups(t.Context(), 1, "acme")
					got = len(list)
				}
				if tt.wantErr {
					if err == nil || !strings.Contains(err.Error(), "pagination limit") {
						t.Errorf("error = %v, want a pagination limit error", err)
					}
					if got != 0 {
						t.Errorf("returned %d items with the pagination error, want none", got)
					}
				} else if err != nil || got != tt.wantItems {
					t.Errorf("got %d items, error %v, want %d items", got, err, tt.wantItems)
				}
				if n := pages.Load(); n != tt.wantPages {
					t.Errorf("list requests = %d, want %d", n, tt.wantPages)
				}
			})
		}
	}
}

// blockingBodyTransport answers 200 at once and then serves a partial JSON
// body that blocks until the request context ends, like a stalled response.
// stalled receives one value once a body Read drained the partial data and
// began waiting on a context that was still live, so a test can tell that the
// stalled Read was reached before the context ended.
type blockingBodyTransport struct {
	stalled chan struct{}
	once    sync.Once
}

func newBlockingBodyTransport() *blockingBodyTransport {
	return &blockingBodyTransport{stalled: make(chan struct{}, 1)}
}

func (t *blockingBodyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       &blockingBody{ctx: req.Context(), data: []byte(`{"id":1,"account":{"login":"ac`), transport: t},
		Request:    req,
	}, nil
}

type blockingBody struct {
	ctx       context.Context
	data      []byte
	transport *blockingBodyTransport
}

func (b *blockingBody) Read(p []byte) (int, error) {
	if len(b.data) > 0 {
		n := copy(p, b.data)
		b.data = b.data[n:]
		return n, nil
	}
	// Signal only when the context is still live, so an early context end
	// leaves the signal unset and the test fails instead of passing.
	if b.ctx.Err() == nil {
		b.transport.once.Do(func() { b.transport.stalled <- struct{}{} })
	}
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}

func (*blockingBody) Close() error { return nil }

func TestResponseBodyReadReturnsContextError(t *testing.T) {
	t.Parallel()
	_, f, _ := newClient(t)
	// stalledWait bounds how long a test waits for the body Read to stall.
	const stalledWait = 5 * time.Second
	t.Run("canceled", func(t *testing.T) {
		transport := newBlockingBodyTransport()
		c := githubapi.New(f.Config(), &http.Client{Transport: transport}, slog.New(slog.DiscardHandler), nil)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		// Cancel only after the body Read reached the stalled wait, so the
		// error cannot come from a context that ended before the Read.
		go func() {
			select {
			case <-transport.stalled:
			case <-time.After(stalledWait):
				t.Error("body read did not reach the stalled Read before the wait elapsed")
			}
			cancel()
		}()
		state, err := c.InstallationState(ctx, 1)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
		if state != (githubapi.InstallationState{}) {
			t.Fatalf("partial page returned: %+v", state)
		}
	})
	t.Run("deadline", func(t *testing.T) {
		transport := newBlockingBodyTransport()
		c := githubapi.New(f.Config(), &http.Client{Transport: transport}, slog.New(slog.DiscardHandler), nil)
		// The deadline is generous for an in-process call so the body Read
		// reaches the stalled wait before the deadline ends the context.
		ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
		defer cancel()
		state, err := c.InstallationState(ctx, 1)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v, want context.DeadlineExceeded", err)
		}
		if state != (githubapi.InstallationState{}) {
			t.Fatalf("partial page returned: %+v", state)
		}
		select {
		case <-transport.stalled:
		default:
			t.Fatal("context ended before the body read reached the stalled Read")
		}
	})
}

// TestRenamedOrganizationResolvesByInstallation: after a rename, the former
// login answers 404 and the app JWT lookup by the numeric installation ID gives
// the current login and the unchanged account ID, which is what the runner
// cleanup needs to confirm a removal under the right organization.
func TestRenamedOrganizationResolvesByInstallation(t *testing.T) {
	t.Parallel()
	c, f, _ := newClient(t)
	const installationID, original, renamed = 1, "before", "after"
	f.AddInstallation(installationID, original, "Organization")
	jit, err := c.GenerateJITConfig(t.Context(), installationID, original, "rename-runner", 1, []string{"fixture-label"})
	if err != nil {
		t.Fatal(err)
	}
	before, err := c.InstallationState(t.Context(), installationID)
	if err != nil {
		t.Fatal(err)
	}
	f.SetAccountLogin(installationID, renamed)

	if err := c.DeleteRunner(t.Context(), installationID, original, jit.Runner.ID); !errors.Is(err, githubapi.ErrRunnerNotFound) {
		t.Fatalf("delete under the former login: got %v, want ErrRunnerNotFound", err)
	}
	if _, err := c.ListRunners(t.Context(), installationID, original); githubapi.StatusOf(err) != http.StatusNotFound {
		t.Fatalf("list under the former login: got %v, want HTTP 404", err)
	}
	state, err := c.InstallationState(t.Context(), installationID)
	if err != nil || state.Login != renamed || state.AccountID == 0 || state.AccountID != before.AccountID {
		t.Fatalf("installation state = %+v, %v, want login %q and account ID %d", state, err, renamed, before.AccountID)
	}
	runners, err := c.ListRunners(t.Context(), installationID, state.Login)
	if err != nil || len(runners) != 1 || runners[0].ID != jit.Runner.ID {
		t.Fatalf("list under the current login = %v, %v, want runner %d", runners, err, jit.Runner.ID)
	}
	if err := c.DeleteRunner(t.Context(), installationID, state.Login, jit.Runner.ID); err != nil {
		t.Fatalf("delete under the current login: %v", err)
	}
	if runners, err := c.ListRunners(t.Context(), installationID, state.Login); err != nil || len(runners) != 0 {
		t.Fatalf("list after the delete = %v, %v, want none", runners, err)
	}
}

func TestListRunnersRequiresTheReportedCount(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		// body returns the listing response of a page (1-based).
		body    func(page int) string
		want    int
		wantErr bool
	}{
		{name: "short page below the count", body: func(int) string { return `{"total_count":2,"runners":[{"id":1}]}` }, wantErr: true},
		{name: "empty page below the count", body: func(int) string { return `{"total_count":1,"runners":[]}` }, wantErr: true},
		{name: "short second page below the count", body: func(page int) string {
			if page == 1 {
				return runnerPage(102, 100)
			}
			return runnerPage(102, 1)
		}, wantErr: true},
		{name: "no count", body: func(int) string { return `{"runners":[]}` }, wantErr: true},
		{name: "complete short page", body: func(int) string { return `{"total_count":1,"runners":[{"id":1}]}` }, want: 1},
		{name: "complete empty listing", body: func(int) string { return `{"total_count":0,"runners":[]}` }},
		{name: "complete short second page", body: func(page int) string {
			if page == 1 {
				return runnerPage(101, 100)
			}
			return runnerPage(101, 1)
		}, want: 101},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/access_tokens") {
					w.WriteHeader(http.StatusCreated)
					_, _ = fmt.Fprint(w, `{"token":"installation-token","expires_at":"2099-01-01T00:00:00Z"}`)
					return
				}
				page, err := strconv.Atoi(r.URL.Query().Get("page"))
				if err != nil {
					t.Errorf("page query %q: %v", r.URL.RawQuery, err)
				}
				_, _ = fmt.Fprint(w, tt.body(page))
			}))
			t.Cleanup(upstream.Close)
			f := githubfake.New(nil)
			t.Cleanup(f.Server.Close)
			cfg := f.Config()
			cfg.APIOrigin = upstream.URL
			c := githubapi.New(cfg, upstream.Client(), slog.New(slog.DiscardHandler), nil)

			runners, err := c.ListRunners(t.Context(), 1, "acme")
			if tt.wantErr {
				if err == nil || runners != nil {
					t.Fatalf("list = %d runners, %v, want an error and no runners", len(runners), err)
				}
				return
			}
			if err != nil || len(runners) != tt.want {
				t.Fatalf("list = %d runners, %v, want %d", len(runners), err, tt.want)
			}
		})
	}
}

// runnerPage returns a runner listing response with the reported count and
// the number of entries.
func runnerPage(totalCount, entries int) string {
	return fmt.Sprintf(`{"total_count":%d,"runners":[%s]}`, totalCount, strings.TrimSuffix(strings.Repeat(`{"id":1},`, entries), ","))
}
