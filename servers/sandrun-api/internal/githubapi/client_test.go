// SPDX-License-Identifier: FSL-1.1-ALv2

package githubapi_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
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

type appJWTTestTransport func(*http.Request) (*http.Response, error)

func (trip appJWTTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return trip(req)
}

func TestFakeRejectsInvalidAppJWT(t *testing.T) {
	t.Parallel()
	const unixNow = 1_800_000_000
	now := func() time.Time { return time.Unix(unixNow, 0) }
	f := githubfake.New(now)
	t.Cleanup(f.Server.Close)
	f.AddInstallation(1, "acme", "Organization")
	f.ClientSecret = strings.Repeat("s", 32)
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	date := func(sec int64) *jwt.NumericDate { return jwt.NewNumericDate(time.Unix(sec, 0)) }
	claims := jwt.Claims{Issuer: f.ClientID, IssuedAt: date(unixNow - 60), Expiry: date(unixNow + 540)}
	sign := func(alg jose.SignatureAlgorithm, key any, claims jwt.Claims) string {
		t.Helper()
		signer, err := jose.NewSigner(jose.SigningKey{Algorithm: alg, Key: key}, nil)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := jwt.Signed(signer).Claims(claims).Serialize()
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	encode := base64.RawURLEncoding.EncodeToString
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	unsigned := encode([]byte(`{"alg":"none"}`)) + "." + encode(payload) + "."
	rs256 := func(iss string, iat, exp *jwt.NumericDate) string {
		return sign(jose.RS256, f.PrivateKey, jwt.Claims{Issuer: iss, IssuedAt: iat, Expiry: exp})
	}

	for _, tc := range []struct {
		name   string
		header string
	}{
		{"wrong RSA key", "Bearer " + sign(jose.RS256, otherKey, claims)},
		{"HS256", "Bearer " + sign(jose.HS256, []byte(f.ClientSecret), claims)},
		{"RS384", "Bearer " + sign(jose.RS384, f.PrivateKey, claims)},
		{"unsigned", "Bearer " + unsigned},
		{"wrong issuer", "Bearer " + rs256("another-client", claims.IssuedAt, claims.Expiry)},
		{"expired", "Bearer " + rs256(f.ClientID, claims.IssuedAt, date(unixNow))},
		{"lifetime exceeds limit", "Bearer " + rs256(f.ClientID, claims.IssuedAt, date(unixNow+541))},
		{"future issue time", "Bearer " + rs256(f.ClientID, date(unixNow+1), claims.Expiry)},
		{"missing issue time", "Bearer " + rs256(f.ClientID, nil, claims.Expiry)},
		{"missing expiry", "Bearer " + rs256(f.ClientID, claims.IssuedAt, nil)},
		{"malformed", "Bearer abc"},
		{"missing bearer prefix", rs256(f.ClientID, claims.IssuedAt, claims.Expiry)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			httpClient := f.Server.Client()
			client := &http.Client{Transport: appJWTTestTransport(func(req *http.Request) (*http.Response, error) {
				req = req.Clone(req.Context())
				req.Header.Set("Authorization", tc.header)
				resp, err := httpClient.Do(req)
				if err != nil {
					return nil, err
				}
				var body struct {
					Message string `json:"message"`
				}
				if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
					t.Errorf("decode fake response: %v", err)
				}
				if resp.StatusCode != http.StatusUnauthorized || body.Message != "bad jwt" {
					t.Errorf("got HTTP %d with message %q, want HTTP 401 with message bad jwt", resp.StatusCode, body.Message)
				}
				return resp, nil
			})}
			c := githubapi.New(f.Config(), client, slog.New(slog.DiscardHandler), now)
			if _, err := c.InstallationState(t.Context(), 1); githubapi.StatusOf(err) != http.StatusUnauthorized {
				t.Fatalf("InstallationState returned %v, want HTTP 401", err)
			}
		})
	}
}

func TestInstallationTokenCache(t *testing.T) {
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

func TestFakeInstallationTokenExpiry(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.January, 2, 3, 4, 5, 123000000, time.UTC)
	clock := func() time.Time { return now }
	f := githubfake.New(clock)
	t.Cleanup(f.Server.Close)
	f.AddInstallation(1, "acme", "Organization")

	httpClient := f.Server.Client()
	c := githubapi.New(f.Config(), httpClient, slog.New(slog.DiscardHandler), clock)
	jwt, err := c.AppJWT()
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.Server.URL+"/app/installations/1/access_tokens", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("token issuance status = %d, want %d", resp.StatusCode, http.StatusCreated)
	}
	var issued struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&issued); err != nil {
		t.Fatal(err)
	}
	if issued.Token == "" || issued.ExpiresAt.IsZero() {
		t.Fatal("token response is missing the token or its expiry")
	}

	for _, tc := range []struct {
		name   string
		offset time.Duration
		status int
	}{
		{"before", -time.Nanosecond, http.StatusOK},
		{"at", 0, http.StatusUnauthorized},
		{"after", time.Nanosecond, http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.Update(func() { now = issued.ExpiresAt.Add(tc.offset) })
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.Server.URL+"/orgs/acme/actions/runner-groups", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+issued.Token)
			resp, err := httpClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tc.status {
				t.Fatalf("runner groups status = %d, want %d", resp.StatusCode, tc.status)
			}
			t.Logf("runner groups returned HTTP %d", resp.StatusCode)
		})
	}
}

func TestInstallationStateUsesAppJWT(t *testing.T) {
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

func TestInstallationSuspensionInAppAndUserResponses(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 2, 3, 4, 5, 123000000, time.FixedZone("UTC+09", 9*60*60))
	clock := func() time.Time { return now }
	f := githubfake.New(clock)
	t.Cleanup(f.Server.Close)
	c := githubapi.New(f.Config(), f.Server.Client(), slog.New(slog.DiscardHandler), clock)

	f.AddInstallation(501, "acme", "Organization", "octo")
	f.AddInstallation(502, "private", "Organization", "someone")
	f.SetSuspended(502, true)
	f.AddCode("suspension-test-code", "octo")
	token, err := c.ExchangeCode(t.Context(), "suspension-test-code")
	if err != nil {
		t.Fatal(err)
	}

	for _, suspended := range []bool{false, true, false} {
		f.SetSuspended(501, suspended)
		got, err := c.InstallationState(t.Context(), 501)
		if err != nil || got.Suspended != suspended || got.Login != "acme" {
			t.Fatalf("app lookup suspended = %v, error = %v, want %v", got, err, suspended)
		}
		list, err := c.UserInstallations(t.Context(), token)
		if err != nil || len(list) != 1 || list[0].ID != 501 {
			t.Fatalf("user installations = %v, error = %v, want only installation 501", list, err)
		}
		stamp := list[0].SuspendedAt
		if suspended {
			if stamp == nil {
				t.Fatal("suspended user installation has no suspended_at timestamp")
			}
			if want := now.UTC().Format(time.RFC3339); *stamp != want {
				t.Fatalf("user installation suspended_at = %q, want %q", *stamp, want)
			}
		} else if stamp != nil {
			t.Fatalf("active user installation suspended_at = %q, want nil", *stamp)
		}
	}
}

func TestInstallationSuspensionTimeIsStoredAndShared(t *testing.T) {
	t.Parallel()
	// Every read of the fake clock moves it, so a fake that formats the clock on
	// each read cannot give equal or stable timestamps. The test and the fake
	// server read the clock from different goroutines.
	var mu sync.Mutex
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	advancing := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(time.Minute)
		return now
	}
	f := githubfake.New(advancing)
	t.Cleanup(f.Server.Close)
	httpClient := f.Server.Client()
	c := githubapi.New(f.Config(), httpClient, slog.New(slog.DiscardHandler), advancing)

	f.AddInstallation(501, "acme", "Organization", "octo")
	f.AddCode("suspension-time-code", "octo")
	token, err := c.ExchangeCode(t.Context(), "suspension-time-code")
	if err != nil {
		t.Fatal(err)
	}
	// The client reports only whether the app lookup is suspended, so the test
	// reads the suspended_at field of that response itself.
	appStamp := func(label string) *string {
		t.Helper()
		jwt, err := c.AppJWT()
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.Server.URL+"/app/installations/501", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+jwt)
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatalf("%s: app lookup: %v", label, err)
		}
		defer resp.Body.Close()
		var body struct {
			SuspendedAt *string `json:"suspended_at"`
		}
		if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&body) != nil {
			t.Fatalf("%s: app lookup status = %d, want a JSON body with HTTP 200", label, resp.StatusCode)
		}
		return body.SuspendedAt
	}
	userStamp := func(label string) *string {
		t.Helper()
		list, err := c.UserInstallations(t.Context(), token)
		if err != nil || len(list) != 1 || list[0].ID != 501 {
			t.Fatalf("%s: user installations = %v, error = %v, want only installation 501", label, list, err)
		}
		return list[0].SuspendedAt
	}
	// both returns the shared timestamp, or nil when both endpoints report null.
	both := func(label string) *string {
		t.Helper()
		app, user := appStamp(label), userStamp(label)
		show := func(stamp *string) string {
			if stamp == nil {
				return "null"
			}
			return *stamp
		}
		if show(app) != show(user) {
			t.Fatalf("%s: app suspended_at = %s, user suspended_at = %s, want equal", label, show(app), show(user))
		}
		return app
	}

	if stamp := both("active"); stamp != nil {
		t.Fatalf("active installation suspended_at = %q, want null", *stamp)
	}

	f.SetSuspended(501, true)
	first := both("first suspension")
	if first == nil {
		t.Fatal("suspended installation suspended_at is null, want a timestamp")
	}
	if again := both("second read"); again == nil || *again != *first {
		t.Fatalf("suspended_at changed between reads: %v, want %q", again, *first)
	}
	state, err := c.InstallationState(t.Context(), 501)
	if err != nil || !state.Suspended {
		t.Fatalf("installation state = %v, error = %v, want suspended", state, err)
	}

	f.SetSuspended(501, true)
	if again := both("repeated suspension"); again == nil || *again != *first {
		t.Fatalf("suspended_at after a repeated suspension = %v, want the stored %q", again, *first)
	}

	f.SetSuspended(501, false)
	if stamp := both("unsuspended"); stamp != nil {
		t.Fatalf("unsuspended installation suspended_at = %q, want null", *stamp)
	}

	f.SetSuspended(501, true)
	second := both("second suspension")
	if second == nil {
		t.Fatal("re-suspended installation suspended_at is null, want a timestamp")
	}
	if *second == *first {
		t.Fatalf("re-suspended installation suspended_at = %q, want a fresh time after %q", *second, *first)
	}
}

func TestInstallationStateRejectsUnverifiableResponse(t *testing.T) {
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
	f.SetBusy("sandrun-r1", false)
	if err := c.DeleteRunner(ctx, 1, "acme", jit.Runner.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteRunner(ctx, 1, "acme", jit.Runner.ID); !errors.Is(err, githubapi.ErrRunnerNotFound) {
		t.Fatalf("delete of a removed runner: got %v, want ErrRunnerNotFound", err)
	}
	if strings.Contains(logs.String(), jit.EncodedJITConfig) || strings.Contains(logs.String(), "ghs_") {
		t.Fatal("logs contain a secret")
	}
	if !strings.Contains(logs.String(), `"status":409`) || !strings.Contains(logs.String(), `"status":422`) {
		t.Fatalf("errors not logged with their status: %s", logs.String())
	}
}

func TestFakeJITRunnerNamesAreScopedToOrganization(t *testing.T) {
	t.Parallel()
	c, f, _ := newClient(t)
	const alphaID, betaID, name = 10, 20, "named-runner"
	f.AddInstallation(alphaID, "alpha", "Organization")
	f.AddInstallation(betaID, "beta", "Organization")
	ctx := t.Context()
	labels := []string{"fixture-label"}

	register := func(installationID int64, org string) int64 {
		t.Helper()
		jit, err := c.GenerateJITConfig(ctx, installationID, org, name, 1, labels)
		if err != nil {
			t.Fatalf("register %q in %s: %v", name, org, err)
		}
		return jit.Runner.ID
	}
	checkRunner := func(installationID int64, org string, wantID int64) {
		t.Helper()
		runner, err := c.FindRunner(ctx, installationID, org, name)
		if err != nil {
			t.Fatalf("find %q in %s: %v", name, org, err)
		}
		if wantID == 0 {
			if runner != nil {
				t.Fatalf("find %q in %s: got runner ID %d, want no runner", name, org, runner.ID)
			}
			return
		}
		if runner == nil || runner.ID != wantID {
			t.Fatalf("find %q in %s: got %v, want runner ID %d", name, org, runner, wantID)
		}
	}

	alphaRunnerID := register(alphaID, "alpha")
	checkRunner(betaID, "beta", 0)
	betaRunnerID := register(betaID, "beta")
	if alphaRunnerID == 0 || betaRunnerID == 0 || alphaRunnerID == betaRunnerID {
		t.Fatalf("alpha runner ID = %d, beta runner ID = %d, want distinct nonzero IDs", alphaRunnerID, betaRunnerID)
	}
	checkRunner(alphaID, "alpha", alphaRunnerID)
	checkRunner(betaID, "beta", betaRunnerID)

	if _, err := c.GenerateJITConfig(ctx, betaID, "BETA", name, 7, labels); !errors.Is(err, githubapi.ErrRunnerNameTaken) {
		t.Fatalf("register duplicate name in BETA group 7: got %v, want ErrRunnerNameTaken", err)
	}
	if err := c.DeleteRunner(ctx, alphaID, "alpha", alphaRunnerID); err != nil {
		t.Fatalf("delete alpha runner: %v", err)
	}
	checkRunner(alphaID, "alpha", 0)
	checkRunner(betaID, "beta", betaRunnerID)
}

func TestFakeBusyStateIsAddressedByRunnerID(t *testing.T) {
	t.Parallel()
	c, f, _ := newClient(t)
	const alphaID, betaID, name = 10, 20, "named-runner"
	f.AddInstallation(alphaID, "alpha", "Organization")
	f.AddInstallation(betaID, "beta", "Organization")
	ctx := t.Context()
	labels := []string{"fixture-label"}
	alpha, err := c.GenerateJITConfig(ctx, alphaID, "alpha", name, 1, labels)
	if err != nil {
		t.Fatalf("register %q in alpha: %v", name, err)
	}
	beta, err := c.GenerateJITConfig(ctx, betaID, "beta", name, 1, labels)
	if err != nil {
		t.Fatalf("register %q in beta: %v", name, err)
	}

	// The name alone no longer selects one registration.
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("SetBusy with a name that two organizations share did not panic")
			}
		}()
		f.SetBusy(name, true)
	}()
	for _, runner := range f.Runners() {
		if runner.Busy {
			t.Fatalf("runner %d is busy after the rejected SetBusy call", runner.ID)
		}
	}

	f.SetBusyByID(alpha.Runner.ID, true)
	if err := c.DeleteRunner(ctx, alphaID, "alpha", alpha.Runner.ID); !errors.Is(err, githubapi.ErrRunnerRefused) {
		t.Fatalf("delete busy alpha runner: got %v, want ErrRunnerRefused", err)
	}
	if err := c.DeleteRunner(ctx, betaID, "beta", beta.Runner.ID); err != nil {
		t.Fatalf("delete idle beta runner of the same name: %v", err)
	}
	if exists, err := c.RunnerExists(ctx, alphaID, "alpha", alpha.Runner.ID); err != nil || !exists {
		t.Fatalf("busy alpha runner after the refused delete: exists = %t, error = %v", exists, err)
	}

	f.SetBusyByID(alpha.Runner.ID, false)
	if err := c.DeleteRunner(ctx, alphaID, "alpha", alpha.Runner.ID); err != nil {
		t.Fatalf("delete alpha runner after it became idle: %v", err)
	}

	// SetBusy still serves a name that one registration holds.
	only, err := c.GenerateJITConfig(ctx, alphaID, "alpha", "unique-runner", 1, labels)
	if err != nil {
		t.Fatal(err)
	}
	f.SetBusy("unique-runner", true)
	if err := c.DeleteRunner(ctx, alphaID, "alpha", only.Runner.ID); !errors.Is(err, githubapi.ErrRunnerRefused) {
		t.Fatalf("delete busy unique runner: got %v, want ErrRunnerRefused", err)
	}

	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("SetBusyByID with an unknown runner ID did not panic")
			}
		}()
		f.SetBusyByID(999999, true)
	}()
}

func TestFakeRunnerOwnershipSurvivesOrganizationRename(t *testing.T) {
	t.Parallel()
	c, f, _ := newClient(t)
	const originalID, otherID = 1, 2
	const original, renamed, name = "before", "after", "rename-runner"
	f.AddInstallation(originalID, original, "Organization")
	labels := []string{"fixture-label"}
	jit, err := c.GenerateJITConfig(t.Context(), originalID, original, name, 1, labels)
	if err != nil {
		t.Fatal(err)
	}
	runnerID := jit.Runner.ID

	f.SetAccountLogin(originalID, renamed)
	f.AddInstallation(otherID, original, "Organization")

	found, err := c.FindRunner(t.Context(), originalID, renamed, name)
	if err != nil || found == nil || found.ID != runnerID {
		t.Fatalf("list under current login: got %v, %v, want runner %d", found, err, runnerID)
	}
	if exists, err := c.RunnerExists(t.Context(), originalID, renamed, runnerID); err != nil || !exists {
		t.Fatalf("read under current login: exists = %t, error = %v", exists, err)
	}
	if _, err := c.GenerateJITConfig(t.Context(), originalID, "AFTER", name, 7, labels); !errors.Is(err, githubapi.ErrRunnerNameTaken) {
		t.Fatalf("duplicate under current login: got %v, want ErrRunnerNameTaken", err)
	}
	if found, err := c.FindRunner(t.Context(), otherID, original, name); err != nil || found != nil {
		t.Fatalf("list under reused login: got %v, %v, want both nil", found, err)
	}
	if exists, err := c.RunnerExists(t.Context(), otherID, original, runnerID); err != nil || exists {
		t.Fatalf("read under reused login: exists = %t, error = %v", exists, err)
	}
	if runner, ok := f.RunnerByName(name); !ok || runner.Org != renamed {
		t.Fatalf("fixture snapshot: found = %t, login = %q, want %q", ok, runner.Org, renamed)
	}
	if err := c.DeleteRunner(t.Context(), originalID, renamed, runnerID); err != nil {
		t.Fatal(err)
	}
	if runners := f.Runners(); len(runners) != 0 {
		t.Fatalf("fixture has %d registrations after deletion, want none", len(runners))
	}
}

func TestFakeRunnerSnapshotsIsolateLabels(t *testing.T) {
	t.Parallel()
	c, f, _ := newClient(t)
	f.AddInstallation(1, "acme", "Organization")

	const name = "snapshot-runner"
	wantLabels := []string{"self-hosted", "fixture-label"}
	first, err := c.GenerateJITConfig(t.Context(), 1, "acme", name, 1, wantLabels[1:])
	if err != nil {
		t.Fatal(err)
	}
	second, err := c.GenerateJITConfig(t.Context(), 1, "acme", "snapshot-runner-second", 1, wantLabels[1:])
	if err != nil {
		t.Fatal(err)
	}

	checkLabels := func(source string, labels []string) {
		t.Helper()
		if !slices.Equal(labels, wantLabels) {
			t.Errorf("%s labels = %q, want %q", source, labels, wantLabels)
		}
	}
	firstList, secondList := f.Runners(), f.Runners()
	if len(firstList) != 2 || len(secondList) != 2 {
		t.Fatalf("Runners returned %d and %d runners, want 2 each", len(firstList), len(secondList))
	}
	if firstList[0].ID != first.Runner.ID || firstList[1].ID != second.Runner.ID {
		t.Fatalf("Runners IDs = [%d %d], want [%d %d]", firstList[0].ID, firstList[1].ID, first.Runner.ID, second.Runner.ID)
	}
	if !slices.Equal(firstList[0].Labels, wantLabels) {
		t.Fatalf("initial labels = %q, want %q", firstList[0].Labels, wantLabels)
	}
	firstList[0].Labels[1] = "edited-list-result"
	checkLabels("second list", secondList[0].Labels)
	named, ok := f.RunnerByName(name)
	if !ok || len(named.Labels) != len(wantLabels) {
		t.Fatalf("lookup %q found = %t, labels = %q, want a runner with %d labels", name, ok, named.Labels, len(wantLabels))
	}
	checkLabels("name lookup", named.Labels)

	named.Labels[1] = "edited-name-result"
	checkLabels("second list after editing name lookup", secondList[0].Labels)
	checkLabels("fresh list", f.Runners()[0].Labels)
	if _, ok := f.RunnerByName("missing-runner"); ok {
		t.Error("RunnerByName found an unregistered runner")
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

// deadlineOnDelete is an http.RoundTripper that gives each DELETE request a
// deadline of its own, which covers the response body read, and leaves every
// other request without one. The deadline ends a derived context, so the
// context of the caller stays active, like with http.Client.Timeout.
type deadlineOnDelete struct {
	base    http.RoundTripper
	timeout time.Duration
}

func (d deadlineOnDelete) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodDelete {
		return d.base.RoundTrip(req)
	}
	ctx, cancel := context.WithTimeout(req.Context(), d.timeout)
	resp, err := d.base.RoundTrip(req.WithContext(ctx))
	if err != nil {
		cancel()
		return nil, err
	}
	resp.Body = cancelOnClose{ReadCloser: resp.Body, cancel: cancel}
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
			// It covers only the DELETE request. A client-wide http.Client.Timeout
			// also bound the installation token request, which a loaded CI runner
			// can delay beyond a short deadline before the stalled body is reached.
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

func TestFakeDeleteRunnerOrganization(t *testing.T) {
	c, f, _ := newClient(t)
	const ownerID, otherID = 1, 2
	f.AddInstallation(ownerID, "acme", "Organization")
	f.AddInstallation(otherID, "other", "Organization")
	ctx := t.Context()

	register := func(name string) int64 {
		t.Helper()
		jit, err := c.GenerateJITConfig(ctx, ownerID, "acme", name, 1, []string{"sandrun-linux"})
		if err != nil {
			t.Fatal(err)
		}
		return jit.Runner.ID
	}
	idle := register("idle")
	busy := register("busy")
	f.SetBusy("busy", true)

	// The client treats 404 and 204 as success. Check the fake's HTTP status directly.
	checkDelete := func(installationID int64, org string, runnerID int64, wantStatus int) {
		t.Helper()
		token, err := c.InstallationToken(ctx, installationID)
		if err != nil {
			t.Fatal(err)
		}
		url := fmt.Sprintf("%s/orgs/%s/actions/runners/%d", f.Server.URL, org, runnerID)
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := f.Server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != wantStatus {
			t.Errorf("delete runner %d through %s: got HTTP %d, want %d", runnerID, org, resp.StatusCode, wantStatus)
		}
	}

	checkDelete(otherID, "other", idle, http.StatusNotFound)
	checkDelete(otherID, "other", busy, http.StatusNotFound)
	for _, name := range []string{"idle", "busy"} {
		if runner, ok := f.RunnerByName(name); !ok || runner.Org != "acme" {
			t.Errorf("runner %q no longer registered to acme after out-of-scope deletion", name)
		}
	}

	f.Update(func() { f.FailDelete = http.StatusServiceUnavailable })
	checkDelete(otherID, "other", busy, http.StatusServiceUnavailable)
	f.Update(func() { f.FailDelete = 0 })

	checkDelete(ownerID, "ACME", busy, http.StatusUnprocessableEntity)
	checkDelete(ownerID, "ACME", idle, http.StatusNoContent)
	checkDelete(ownerID, "ACME", idle, http.StatusNotFound)
}

func TestOAuth(t *testing.T) {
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

func TestFakeUserInstallationsPagination(t *testing.T) {
	t.Parallel()
	c, f, _ := newClient(t)
	f.AddCode("pagination-code", "octo")
	token, err := c.ExchangeCode(t.Context(), "pagination-code")
	if err != nil {
		t.Fatal(err)
	}
	f.AddInstallation(102, "private", "Organization", "someone")
	if list, err := c.UserInstallations(t.Context(), token); err != nil || len(list) != 0 {
		t.Fatalf("empty listing: got %d installations, error %v", len(list), err)
	}
	for id := int64(101); id >= 1; id-- {
		f.AddInstallation(id, fmt.Sprintf("org-%d", id), "Organization", "octo")
	}
	f.SetSuspended(101, true)

	list, err := c.UserInstallations(t.Context(), token)
	if err != nil || len(list) != 101 {
		t.Fatalf("got %d installations, error %v, want 101 installations", len(list), err)
	}
	if last := list[100]; last.ID != 101 || last.SuspendedAt == nil {
		t.Errorf("last installation = %+v, want suspended installation 101", last)
	}
	if calls := f.Calls("list_user_installations"); calls != 3 {
		t.Errorf("list requests = %d, want 1 for the empty list and 2 for 101 installations", calls)
	}
	checkFakeListPages(t, f, "/user/installations", token, "installations")
}

func TestFakeRunnerGroupsPagination(t *testing.T) {
	t.Parallel()
	c, f, _ := newClient(t)
	inst := f.AddInstallation(1, "acme", "Organization")
	f.Update(func() { inst.Groups = nil })
	if list, err := c.RunnerGroups(t.Context(), 1, "acme"); err != nil || len(list) != 0 {
		t.Fatalf("empty listing: got %d runner groups, error %v", len(list), err)
	}
	f.Update(func() {
		for id := int64(1); id <= 101; id++ {
			inst.Groups = append(inst.Groups, githubapi.RunnerGroup{ID: id, Name: fmt.Sprintf("group-%d", id)})
		}
	})

	list, err := c.RunnerGroups(t.Context(), 1, "acme")
	if err != nil || len(list) != 101 {
		t.Fatalf("got %d runner groups, error %v, want 101 runner groups", len(list), err)
	}
	if last := list[100]; last.ID != 101 || last.Name != "group-101" {
		t.Errorf("last runner group = %+v, want group-101", last)
	}
	if calls := f.Calls("list_runner_groups"); calls != 3 {
		t.Errorf("list requests = %d, want 1 for the empty list and 2 for 101 runner groups", calls)
	}
	token, err := c.InstallationToken(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	checkFakeListPages(t, f, "/orgs/acme/actions/runner-groups", token, "runner_groups")
}

// TestFakeRunnersPagination checks that the organization runner listing
// filters by organization and exact name before it pages, orders by ascending
// ID, reports the filtered count as total_count on every page, and answers an
// empty array beyond the last page.
func TestFakeRunnersPagination(t *testing.T) {
	t.Parallel()
	c, f, _ := newClient(t)
	f.AddInstallation(1, "acme", "Organization")
	f.AddInstallation(2, "other", "Organization")
	// Interleave runners of both organizations so that the IDs of the acme
	// runners are not contiguous.
	for i := 0; i < 101; i++ {
		f.AddRunner(1, fmt.Sprintf("runner-%03d", i), "fixture-label")
		f.AddRunner(2, fmt.Sprintf("foreign-%03d", i), "fixture-label")
	}
	f.AddRunner(2, "runner-000", "fixture-label") // same name in another organization
	acme := []int64{}
	for _, r := range f.Runners() {
		if r.Org == "acme" {
			acme = append(acme, r.ID)
		}
	}
	if len(acme) != 101 {
		t.Fatalf("acme has %d runners, want 101", len(acme))
	}
	token, err := c.InstallationToken(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	list := func(query string) (total int, ids []int64, names []string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.Server.URL+"/orgs/acme/actions/runners?"+query, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := f.Server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("list %q: status = %d, want 200", query, resp.StatusCode)
		}
		var envelope map[string]json.RawMessage
		if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(envelope["total_count"], &total); err != nil {
			t.Fatalf("list %q: total_count %s: %v", query, envelope["total_count"], err)
		}
		var runners []githubapi.Runner
		if err := json.Unmarshal(envelope["runners"], &runners); err != nil || runners == nil {
			t.Fatalf("list %q: runners = %s, error %v, want an array", query, envelope["runners"], err)
		}
		for _, r := range runners {
			ids = append(ids, r.ID)
			names = append(names, r.Name)
		}
		return total, ids, names
	}

	for _, tt := range []struct {
		query string
		first int // index into acme of the first expected runner
		count int
	}{
		{query: "page=1&per_page=100", first: 0, count: 100},
		{query: "page=2&per_page=100", first: 100, count: 1},
		{query: "page=3&per_page=100"},
		{query: fmt.Sprintf("page=%d&per_page=100", math.MaxInt)},
		{query: "page=2&per_page=2", first: 2, count: 2},
		{query: "", first: 0, count: 30},
		{query: "page=0&per_page=-1", first: 0, count: 30},
		{query: "page=1&per_page=101", first: 0, count: 100},
	} {
		t.Run(tt.query, func(t *testing.T) {
			total, ids, _ := list(tt.query)
			if total != 101 {
				t.Errorf("total_count = %d, want 101 for every page", total)
			}
			if len(ids) != tt.count {
				t.Fatalf("got %d runners, want %d", len(ids), tt.count)
			}
			for i, id := range ids {
				if want := acme[tt.first+i]; id != want {
					t.Fatalf("runner %d ID = %d, want %d (ascending ID order)", i, id, want)
				}
			}
		})
	}

	t.Run("exact name before paging", func(t *testing.T) {
		total, ids, names := list("name=runner-000&per_page=1")
		if total != 1 || len(ids) != 1 || ids[0] != acme[0] || names[0] != "runner-000" {
			t.Errorf("name filter: total %d, ids %v, names %v, want only the acme runner-000", total, ids, names)
		}
		if total, ids, _ := list("name=runner-000&page=2&per_page=1"); total != 1 || len(ids) != 0 {
			t.Errorf("name filter beyond the end: total %d, ids %v, want total 1 and no runners", total, ids)
		}
		if total, ids, _ := list("name=runner-0&per_page=100"); total != 0 || len(ids) != 0 {
			t.Errorf("partial name: total %d, ids %v, want no match", total, ids)
		}
	})

	t.Run("FindRunner still finds the exact name", func(t *testing.T) {
		found, err := c.FindRunner(t.Context(), 1, "acme", "runner-100")
		if err != nil || found == nil || found.ID != acme[100] {
			t.Errorf("FindRunner = %+v, error %v, want the 101st acme runner", found, err)
		}
	})
}

// TestFakeRejectsAbsentRunnerGroup checks that the fake answers 422 for a
// nonzero runner group that the organization does not have, as GitHub does. The
// rejection creates no registration and does not consume a runner ID, so the
// next valid request gets the ID after the baseline runner. A group of another
// organization is absent too.
func TestFakeRejectsAbsentRunnerGroup(t *testing.T) {
	t.Parallel()
	c, f, _ := newClient(t)
	f.AddInstallation(1, "acme", "Organization")
	other := f.AddInstallation(2, "other", "Organization")
	f.Update(func() {
		other.Groups = append(other.Groups, githubapi.RunnerGroup{ID: 99, Name: "other-only"})
	})
	token, err := c.InstallationToken(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	post := func(name string, group int64) (int, string) {
		t.Helper()
		body := fmt.Sprintf(`{"name":%q,"runner_group_id":%d,"labels":["fixture-label"]}`, name, group)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.Server.URL+"/orgs/acme/actions/runners/generate-jitconfig", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := f.Server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, strings.TrimSpace(string(raw))
	}

	baseline, err := c.GenerateJITConfig(t.Context(), 1, "acme", "baseline", 1, []string{"fixture-label"})
	if err != nil {
		t.Fatalf("valid runner group 1: %v", err)
	}
	for _, group := range []int64{2, 8, 99, -1} {
		status, body := post("absent-group", group)
		if status != http.StatusUnprocessableEntity || body != `{"message":"Validation Failed"}` {
			t.Errorf("runner group %d: answer = %d %s, want 422 Validation Failed", group, status, body)
		}
	}
	if runners := f.Runners(); len(runners) != 1 || runners[0].ID != baseline.Runner.ID {
		t.Fatalf("runner inventory = %+v after rejected requests, want only the baseline runner", runners)
	}
	if n := f.Calls("generate_jitconfig"); n != 5 {
		t.Errorf("generate_jitconfig calls = %d, want the baseline and the 4 rejected requests counted", n)
	}

	// The rejected requests did not advance the runner ID counter.
	jit, err := c.GenerateJITConfig(t.Context(), 1, "acme", "valid-group", 7, []string{"fixture-label"})
	if err != nil {
		t.Fatalf("valid runner group 7: %v", err)
	}
	if jit.Runner.ID != baseline.Runner.ID+1 || jit.Runner.RunnerGroupID != 7 {
		t.Errorf("runner = %+v, want ID %d in group 7", jit.Runner, baseline.Runner.ID+1)
	}
	if runners := f.Runners(); len(runners) != 2 || runners[1].Name != "valid-group" {
		t.Errorf("runner inventory = %+v, want baseline and valid-group", runners)
	}
	// The existing client path reports the rejection as an HTTP 422.
	if _, err := c.GenerateJITConfig(t.Context(), 1, "acme", "absent-group", 8, []string{"fixture-label"}); githubapi.StatusOf(err) != http.StatusUnprocessableEntity {
		t.Errorf("client with absent group: error %v, want HTTP 422", err)
	}
}

// TestFakeOnlyServesExactDocumentedRoutes checks that the fake matches the
// runner-groups and generate-jitconfig routes exactly. A wrong collection name
// or an extra segment gets the standard 404, is not counted as an operation,
// does not run the JIT gate and leaves the runner inventory unchanged.
func TestFakeOnlyServesExactDocumentedRoutes(t *testing.T) {
	t.Parallel()
	c, f, _ := newClient(t)
	f.AddInstallation(1, "acme", "Organization")
	token, err := c.InstallationToken(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	var gateCalls atomic.Int32
	f.Update(func() { f.JITGate = func() { gateCalls.Add(1) } })

	const jitBody = `{"name":"stray","runner_group_id":1,"labels":["fixture-label"]}`
	do := func(method, path, body string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, f.Server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := f.Server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, strings.TrimSpace(string(raw))
	}

	for _, tt := range []struct{ method, path string }{
		{http.MethodGet, "/orgs/acme/actions/runner-groups/extra/segments"},
		{http.MethodGet, "/orgs/acme/actions/runner-groups/1"},
		{http.MethodPost, "/orgs/acme/actions/anything/generate-jitconfig"},
		{http.MethodPost, "/orgs/acme/actions/runner-groups/generate-jitconfig"},
		{http.MethodPost, "/orgs/acme/actions/runners/extra/generate-jitconfig"},
		{http.MethodPost, "/orgs/acme/actions/extra/runners/generate-jitconfig"},
		{http.MethodPost, "/orgs/acme/actions/generate-jitconfig"},
	} {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			status, body := do(tt.method, tt.path, jitBody)
			if status != http.StatusNotFound || body != `{"message":"Not Found"}` {
				t.Errorf("answer = %d %s, want 404 {\"message\":\"Not Found\"}", status, body)
			}
		})
	}
	if n := gateCalls.Load(); n != 0 {
		t.Errorf("JIT gate ran %d times for malformed paths, want 0", n)
	}
	if n := len(f.Runners()); n != 0 {
		t.Errorf("runner inventory has %d runners, want 0", n)
	}
	for _, op := range []string{"list_runner_groups", "generate_jitconfig", "org_runner-groups_extra_segments", "org_anything_generate-jitconfig"} {
		if n := f.Calls(op); n != 0 {
			t.Errorf("Calls(%q) = %d, want 0", op, n)
		}
	}

	if status, _ := do(http.MethodGet, "/orgs/acme/actions/runner-groups", ""); status != http.StatusOK {
		t.Errorf("exact runner-groups route: status = %d, want 200", status)
	}
	if status, _ := do(http.MethodPost, "/orgs/acme/actions/runners/generate-jitconfig", jitBody); status != http.StatusCreated {
		t.Errorf("exact generate-jitconfig route: status = %d, want 201", status)
	}
	if f.Calls("list_runner_groups") != 1 || f.Calls("generate_jitconfig") != 1 || gateCalls.Load() != 1 || len(f.Runners()) != 1 {
		t.Errorf("exact routes: list calls %d, JIT calls %d, gate runs %d, runners %d, want 1 each",
			f.Calls("list_runner_groups"), f.Calls("generate_jitconfig"), gateCalls.Load(), len(f.Runners()))
	}
}

func checkFakeListPages(t *testing.T, f *githubfake.Fake, path, token, listKey string) {
	t.Helper()
	for _, tt := range []struct {
		query string
		first int64
		count int
	}{
		{query: "page=1&per_page=100", first: 1, count: 100},
		{query: "page=2&per_page=100", first: 101, count: 1},
		{query: "page=3&per_page=100"},
		{query: fmt.Sprintf("page=%d&per_page=100", math.MaxInt)},
		{query: "page=2&per_page=2", first: 3, count: 2},
		{query: "", first: 1, count: 30},
		{query: "page=0&per_page=-1", first: 1, count: 30},
		{query: "page=1&per_page=101", first: 1, count: 100},
	} {
		t.Run(tt.query, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.Server.URL+path+"?"+tt.query, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+token)
			resp, err := f.Server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			var envelope map[string]json.RawMessage
			if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
				t.Fatal(err)
			}
			var total int
			if err := json.Unmarshal(envelope["total_count"], &total); err != nil || total != 101 {
				t.Errorf("total_count = %d, error %v, want 101", total, err)
			}
			var items []struct {
				ID int64 `json:"id"`
			}
			if err := json.Unmarshal(envelope[listKey], &items); err != nil || items == nil || len(items) != tt.count {
				t.Fatalf("%s = %s, error %v, want an array of %d items", listKey, envelope[listKey], err, tt.count)
			}
			for i, item := range items {
				if want := tt.first + int64(i); item.ID != want {
					t.Fatalf("item %d ID = %d, want %d", i, item.ID, want)
				}
			}
		})
	}
}

func TestListDeliveries(t *testing.T) {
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
