// SPDX-License-Identifier: Apache-2.0

package secrets

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestEncryptedRotation(t *testing.T) {
	t.Parallel()
	key := bytes.Repeat([]byte{1}, 32)
	c, err := Seal(key, "w", "id", "", "private-value", "")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(c)
	if bytes.Contains(raw, []byte("private-value")) || bytes.Contains(c.Ciphertext, []byte("private-value")) {
		t.Fatal("plaintext in storage")
	}
	var loaded Credential
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if value, err := Resolve(ctx, key, "w", "id", "", loaded); err != nil || value != "private-value" {
		t.Fatal("reload failed")
	}
	for _, bad := range []struct {
		key           []byte
		workspace, id string
	}{
		{key, "w2", "id"}, {key, "w", "id2"}, {key[:16], "w", "id"}, {make([]byte, 32), "w", "id"},
	} {
		if value, err := Resolve(ctx, bad.key, bad.workspace, bad.id, "", c); err != ErrUnavailable || value != "" {
			t.Fatal("unbound credential")
		}
	}
	for _, bad := range [][2]string{{"", ""}, {"value", "ref"}, {"secret\nvalue", ""}, {" value", ""}} {
		if _, err := Seal(key, "w", "id", "", bad[0], bad[1]); err != ErrInvalid {
			t.Fatal("accepted invalid input")
		}
	}
	for _, value := range []string{"private-value", "replacement"} {
		next, err := Seal(key, "w", "id", "", value, "")
		if err != nil || bytes.Equal(c.Ciphertext, next.Ciphertext) {
			t.Fatal("rotation reused ciphertext")
		}
		if got, err := Resolve(ctx, key, "w", "id", "", next); got != value || err != nil {
			t.Fatal("failed to resolve replacement")
		}
	}
	loaded.Ciphertext[0] ^= 1
	if value, err := Resolve(ctx, key, "w", "id", "", loaded); err != ErrUnavailable || value != "" {
		t.Fatal("tamper accepted")
	}
}

const (
	testOrigin  = "https://provider.test"
	testBaseURL = testOrigin + "/v1"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fakeStore(t *testing.T, f roundTrip) {
	t.Helper()
	prev := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = prev })
	http.DefaultTransport = f
}

func configure(t *testing.T, s ...store) {
	t.Helper()
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SECRET_STORES", string(raw))
	t.Setenv("STORE_TEST_TOKEN", "fixture-auth")
	t.Setenv("STORE_TEST_ACCESS", "fixture-id")
	t.Setenv("STORE_TEST_SECRET", "fixture-secret")
}

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}

func TestResolveAndDeliver(t *testing.T) { //nolint:paralleltest // Not parallel: configure changes the process environment.
	for _, tc := range []struct {
		store                                            store
		method, readPath, writePath, readBody, writeBody string
	}{
		{store{Backend: vault, Endpoint: "https://vault.test", Mount: "kv", Field: "key"}, "POST", "/v1/kv/data/source", "/v1/kv/data/target",
			`{"data":{"data":{"key":"fixture-placeholder"},"metadata":{"destroyed":false}}}`, `{"data":{"version":9}}`},
		{store{Backend: infisical, Endpoint: "https://infisical.test", Project: "proj", Environment: "prod"}, "PATCH", "/api/v4/secrets/source", "/api/v4/secrets/target",
			`{"secret":{"secretKey":"source","secretValue":"fixture-placeholder","secretValueHidden":false}}`, `{"secret":{"secretKey":"target"}}`},
		{store{Backend: awsStore, Region: "eu-west-1", AccessKeyEnv: "STORE_TEST_ACCESS", SecretKeyEnv: "STORE_TEST_SECRET"}, "POST", "/", "/",
			`{"VersionId":"v1","VersionStages":["AWSCURRENT"],"SecretString":"fixture-placeholder"}`, `{"VersionId":"v2","VersionStages":["AWSCURRENT"]}`},
		{store{Backend: google, Project: "proj"}, "POST", "/v1/projects/proj/secrets/source/versions/latest:access", "/v1/projects/proj/secrets/target:addVersion",
			`{"name":"name","payload":{"data":"%s","dataCrc32c":"%d"}}`, `{"name":"name","state":"ENABLED"}`},
		{store{Backend: azure, Vault: "vault"}, "PUT", "/secrets/source", "/secrets/target",
			`{"id":"id","value":"fixture-placeholder","attributes":{"enabled":true}}`, `{"id":"id","value":"replacement","attributes":{"enabled":true}}`},
	} {
		t.Run(string(tc.store.Backend), func(t *testing.T) {
			read := tc.store
			read.Workspace, read.Ref, read.Purpose, read.Secret, read.TokenEnv = "w", "read", provider, "source", "STORE_TEST_TOKEN"
			read.Origin = testOrigin
			write := read
			write.Ref, write.Purpose, write.Secret, write.Origin = "write", delivery, "target", ""
			configure(t, read, write)
			if ValidateDelivery("w", "write") != nil || ValidateDelivery("other", "write") != ErrInvalid || ValidateDelivery("w", "read") != ErrInvalid {
				t.Fatal("delivery preflight did not enforce binding")
			}
			calls := 0
			expected := "before"
			fakeStore(t, func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Scheme != "https" || strings.Contains(r.URL.String(), "fixture-auth") || strings.Contains(r.URL.String(), "replacement") {
					t.Fatal("insecure URL")
				}
				var raw []byte
				if r.Body != nil {
					raw, _ = io.ReadAll(r.Body)
					r.Body.Close()
				}
				switch read.Backend {
				case vault:
					if r.Header.Get("X-Vault-Token") != "fixture-auth" {
						t.Fatal("missing Vault authentication")
					}
				case awsStore:
					if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") || r.Header.Get("X-Amz-Security-Token") != "fixture-auth" || r.URL.Host != "secretsmanager.eu-west-1.amazonaws.com" {
						t.Fatal("AWS signing failed")
					}
				default:
					if r.Header.Get("Authorization") != "Bearer fixture-auth" {
						t.Fatal("missing authorization")
					}
				}
				if calls <= 2 {
					method := "GET"
					if read.Backend == awsStore {
						method = "POST"
						if r.Header.Get("X-Amz-Target") != "secretsmanager.GetSecretValue" {
							t.Fatal("invalid AWS operation")
						}
					}
					if r.Method != method || r.URL.Path != tc.readPath {
						t.Fatal("incorrect read request")
					}
					body := strings.Replace(tc.readBody, "fixture-placeholder", expected, 1)
					if read.Backend == google {
						body = fmt.Sprintf(tc.readBody, base64.StdEncoding.EncodeToString([]byte(expected)), crc32.Checksum([]byte(expected), castagnoli))
					}
					return response(200, body), nil
				}
				value := "replacement"
				if read.Backend == google {
					value = base64.StdEncoding.EncodeToString([]byte(value))
				}
				if r.Method != tc.method || r.URL.Path != tc.writePath || !bytes.Contains(raw, []byte(value)) {
					t.Fatal("incorrect delivery request")
				}
				if read.Backend == awsStore && r.Header.Get("X-Amz-Target") != "secretsmanager.PutSecretValue" {
					t.Fatal("invalid delivery operation")
				}
				return response(200, tc.writeBody), nil
			})
			key := make([]byte, 32)
			c, err := Seal(key, "w", "id", testBaseURL, "", "read")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Seal(key, "other", "id", testBaseURL, "", "read"); err != ErrInvalid {
				t.Fatal("cross-workspace read")
			}
			if _, err := Seal(key, "w", "id", testBaseURL, "", "write"); err != ErrInvalid {
				t.Fatal("read delivery reference")
			}
			if err := Deliver(t.Context(), "w", "read", "replacement"); err != ErrDelivery {
				t.Fatal("write provider reference")
			}
			for _, expected = range []string{"before", "after"} {
				if value, err := Resolve(t.Context(), key, "w", "id", testBaseURL, c); err != nil || value != expected {
					t.Fatalf("refresh failed: %v", err)
				}
			}
			if err := Deliver(t.Context(), "w", "write", "replacement"); err != nil || calls != 3 {
				t.Fatalf("delivery failed: %v, calls=%d", err, calls)
			}
		})
	}
}

func TestFailedRefreshHasNoFallback(t *testing.T) { //nolint:paralleltest // Not parallel: configure changes the process environment.
	s := store{Workspace: "w", Ref: "read", Purpose: provider, Origin: testOrigin, Backend: infisical, Project: "proj", Environment: "prod", Endpoint: "https://store.test", Secret: "source", TokenEnv: "STORE_TEST_TOKEN"}
	configure(t, s)
	key := make([]byte, 32)
	c, err := Seal(key, "w", "id", testBaseURL, "", "read")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	fakeStore(t, func(r *http.Request) (*http.Response, error) {
		calls++
		switch calls {
		case 1:
			return response(200, `{"secret":{"secretKey":"source","secretValue":"private"}}`), nil
		case 2:
			return response(200, `{"secret":{"secretKey":"source","secretValue":"hidden","secretValueHidden":true}}`), nil
		case 3:
			return response(500, "fixture-auth private"), nil
		case 4:
			return response(200, strings.Repeat("x", 1<<20+1)), nil
		case 5:
			redirect := response(307, "")
			redirect.Header.Set("Location", "https://other.test")
			return redirect, nil
		case 6:
			return nil, fmt.Errorf("fixture-auth private")
		case 7:
			return response(200, `{"approval":{"status":"open"}}`), nil
		default:
			t.Fatal("unexpected retry")
		}
		return nil, nil
	})
	now := time.Unix(100, 0)
	var status Status
	for i := 0; i < 6; i++ {
		value, err := Resolve(t.Context(), key, "w", "id", testBaseURL, c)
		status.Record(now.Add(time.Duration(i)*time.Second), err)
		if i == 0 {
			if err != nil || value != "private" || !status.Verified {
				t.Fatal("failed first refresh")
			}
		} else if value != "" || err != ErrUnavailable || status.Verified || !status.LastSuccess.Equal(now) {
			t.Fatal("reused old credential or leaked diagnostics")
		}
	}
	status.Record(now, nil)
	if status.Verified || !status.LastAttempt.Equal(now.Add(5*time.Second)) || status.Mask != "********" {
		t.Fatal("status regression")
	}
	s.Purpose = delivery
	configure(t, s)
	if err := Deliver(t.Context(), "w", "read", "token"); err != ErrDelivery || calls != 7 {
		t.Fatal("pending approval counted as success")
	}
	if value, err := Resolve(t.Context(), key, "w", "id", testBaseURL, c); value != "" || err != ErrUnavailable {
		t.Fatal("deleted binding still resolves")
	}
	configure(t, s, s)
	if err := Deliver(t.Context(), "w", "read", "token"); err != ErrDelivery {
		t.Fatal("ambiguous delivery destination")
	}
	s.Endpoint = "http://store.test"
	configure(t, s)
	if err := Deliver(t.Context(), "w", "read", "token"); err != ErrDelivery {
		t.Fatal("unencrypted delivery accepted")
	}
}

func TestProviderOriginBinding(t *testing.T) { //nolint:paralleltest // Not parallel: configure changes the process environment.
	approved := store{Workspace: "w", Ref: "read", Purpose: provider, Origin: testOrigin, Backend: infisical, Project: "proj", Environment: "prod", Endpoint: "https://store.test", Secret: "source", TokenEnv: "STORE_TEST_TOKEN"}
	configure(t, approved)
	lookups := 0
	fakeStore(t, func(*http.Request) (*http.Response, error) {
		lookups++
		return response(200, `{"secret":{"secretKey":"source","secretValue":"private"}}`), nil
	})
	key := make([]byte, 32)
	c, err := Seal(key, "w", "id", testBaseURL, "", "read")
	if err != nil {
		t.Fatal(err)
	}
	for _, destination := range []string{testOrigin, testOrigin + "/other/path", "HTTPS://Provider.TEST/v1"} {
		if value, err := Resolve(t.Context(), key, "w", "id", destination, c); err != nil || value != "private" {
			t.Fatalf("%s: approved origin refused: %v", destination, err)
		}
	}

	lookups = 0
	refused := func(want error, destination string) {
		t.Helper()
		if _, err := Seal(key, "w", "id", destination, "", "read"); !errors.Is(err, want) {
			t.Errorf("%q: bound with %v", destination, err)
		}
		value, err := Resolve(t.Context(), key, "w", "id", destination, c)
		if value != "" || !errors.Is(err, ErrUnavailable) || !errors.Is(err, want) {
			t.Errorf("%q: resolved with %v", destination, err)
		}
	}
	for _, destination := range []string{
		"", "provider.test", "http://provider.test/v1", "https://other.test/v1",
		"https://provider.test.other.test", "https://api.provider.test", "https://provider.test:8443",
		"https://provider.test:443", "https://provider.test@other.test",
	} {
		refused(ErrOriginMismatch, destination)
	}
	// U+212A folds to k, so a comparison without the ASCII check would accept it.
	kelvin := approved
	kelvin.Origin = "https://k.test"
	configure(t, kelvin)
	refused(ErrOriginMismatch, "https://\u212a.test")

	incomplete := approved
	incomplete.Origin = ""
	configure(t, incomplete)
	refused(ErrOriginMissing, testBaseURL)
	if lookups != 0 {
		t.Fatalf("a refused reference read the store %d times", lookups)
	}
	configure(t, approved)
	if value, err := Resolve(t.Context(), key, "w", "id", testBaseURL, c); err != nil || value != "private" {
		t.Fatalf("approved binding: %v", err)
	}

	other := approved
	other.Ref = "other"
	write := incomplete
	write.Ref, write.Purpose = "write", delivery
	configure(t, incomplete, other, write)
	if _, err := Seal(key, "w", "id", testBaseURL, "", "other"); !errors.Is(err, ErrInvalid) {
		t.Fatal("accepted an incomplete provider registry", err)
	}
	if err := ValidateDelivery("w", "write"); err == nil {
		t.Fatal("accepted a delivery with an invalid registry")
	}
	configure(t, other, write)
	if err := ValidateDelivery("w", "write"); err != nil {
		t.Fatal("delivery required a provider origin", err)
	}

	for origin, valid := range map[string]bool{
		"http://localhost:8000": true, "http://127.0.0.1:8000": true, "http://[::1]:8000": true,
		"https://provider.test:8443": true,
		"http://provider.test":       false, "https://provider.test/": false, "https://provider.test/v1": false,
		"https://user@provider.test": false, "provider.test": false, "ftp://provider.test": false,
	} {
		s := approved
		s.Origin = origin
		configure(t, s)
		_, err := Seal(key, "w", "id", origin, "", "read")
		if valid && err != nil || !valid && err != ErrInvalid {
			t.Errorf("origin %q: %v", origin, err)
		}
	}
}

func TestInvalidBackendResponses(t *testing.T) {
	t.Parallel()
	for b, body := range map[backend]string{
		vault:     `{"data":{"data":{"key":"deleted"},"metadata":{"destroyed":true}}}`,
		infisical: `{"secret":{"secretKey":"other","secretValue":"mismatch"}}`,
		google:    `{"name":"resource","payload":{"data":"YWJj","dataCrc32c":"0"}}`,
		azure:     `{"id":"resource","attributes":{"enabled":true,"exp":1},"value":"expired"}`,
		awsStore:  `{"VersionId":"old","VersionStages":["AWSPREVIOUS"],"SecretString":"previous"}`,
	} {
		s := store{Backend: b, Secret: "secret", Field: "key"}
		if got, err := s.decode([]byte(body), ""); err != ErrUnavailable || got != "" {
			t.Fatalf("%s accepted an invalid response", b)
		}
	}
}
