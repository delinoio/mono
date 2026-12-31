// SPDX-License-Identifier: FSL-1.1-ALv2

package config

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/internal/loglevel"
	"github.com/delinoio/mono/servers/internal/clientaddr"
)

func testKey(t *testing.T) string {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func lookup(env map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		v, ok := env[name]
		return v, ok
	}
}

func baseEnv(t *testing.T) map[string]string {
	return map[string]string{
		"ACCOUNTS_API_URL":        "https://accounts.api.delino.io",
		"SANDCREW_CLIENT_ID":      "crew",
		"LOGTO_M2M_CLIENT_ID":     "run",
		"LOGTO_M2M_CLIENT_SECRET": "test",
		"LOGTO_TOKEN_ENDPOINT":    "https://tenant.test/oidc/token",

		EnvDatabaseURL:  "postgres://sandrun@127.0.0.1/sandrun",
		EnvLogtoIssuer:  "https://tenant.logto.app/oidc",
		EnvSecretKeys:   "k1:" + testKey(t),
		"UNRELATED_VAR": "x",
	}
}

func TestLoadDirectDatabaseURL(t *testing.T) {
	t.Parallel()
	env := baseEnv(t)
	env[EnvDirectDatabaseURL] = " \t"
	cfg, err := Load(lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DirectDatabaseURL != "" {
		t.Fatalf("DirectDatabaseURL = %q, want empty", cfg.DirectDatabaseURL)
	}

	env[EnvDatabaseURL] = "postgres://sandrun@db.example:6432/sandrun"
	env[EnvDirectDatabaseURL] = " postgres://sandrun@db.example:5432/sandrun\n"
	if cfg, err = Load(lookup(env)); err != nil {
		t.Fatal(err)
	}
	if cfg.DatabaseURL != "postgres://sandrun@db.example:6432/sandrun" || cfg.DirectDatabaseURL != "postgres://sandrun@db.example:5432/sandrun" {
		t.Fatalf("DatabaseURL = %q, DirectDatabaseURL = %q", cfg.DatabaseURL, cfg.DirectDatabaseURL)
	}
}

func TestDirectoryConfiguration(t *testing.T) {
	t.Parallel()
	env := baseEnv(t)
	delete(env, "LOGTO_M2M_CLIENT_ID")
	if _, err := Load(lookup(env)); err == nil {
		t.Fatal("accepted incomplete machine identity")
	}
	env["LOGTO_M2M_CLIENT_ID"] = "run"
	env["LOGTO_M2M_CLIENT_SECRET"] = "test"
	env["SANDCREW_CLIENT_ID"] = "crew"
	env["LOGTO_TOKEN_ENDPOINT"] = "https://identity.example/token"
	cfg, err := Load(lookup(env))
	if err != nil || !slices.Equal(cfg.CORSOrigins, []string{"https://console.delino.io"}) {
		t.Fatalf("directory origin: %v", err)
	}
	env["LOGTO_TOKEN_ENDPOINT"] = "http://identity.example/token"
	if _, err := Load(lookup(env)); err == nil {
		t.Fatal("accepted insecure machine token endpoint")
	}
}

func TestDefaults(t *testing.T) {
	t.Parallel()
	cfg, err := Load(lookup(baseEnv(t)))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != "127.0.0.1:18400" || cfg.LogLevel != loglevel.Info || !cfg.RunMigrations {
		t.Fatalf("defaults = %+v", cfg)
	}
	if cfg.LogtoAudience != "https://sandrun.api.delino.io" || cfg.LogtoJWKSURL != "https://tenant.logto.app/oidc/jwks" {
		t.Fatalf("logto defaults = %q %q", cfg.LogtoAudience, cfg.LogtoJWKSURL)
	}
	if !slices.Equal(cfg.CORSOrigins, []string{"https://console.delino.io"}) {
		t.Fatalf("cors = %v", cfg.CORSOrigins)
	}
	if cfg.ClientAddressMode != clientaddr.ModeNone || cfg.MetricsAddr != "" {
		t.Fatalf("mode = %q metrics = %q", cfg.ClientAddressMode, cfg.MetricsAddr)
	}
	if cfg.SecretKeys == nil || cfg.SecretKeys.PrimaryKeyID() != "k1" {
		t.Fatal("secret keys not parsed")
	}
	if cfg.OwnSandAPIOrigin != "https://ownsand.api.delino.io" {
		t.Fatalf("origin = %q", cfg.OwnSandAPIOrigin)
	}
}

// TestLoadBooleanSettings checks that each boolean setting accepts the Go
// strconv.ParseBool spellings that the contract and the sample configuration
// document, trims ASCII white space, keeps its default when unset or empty,
// and rejects other values with a diagnostic that lists the accepted spellings.
func TestLoadBooleanSettings(t *testing.T) {
	t.Parallel()
	settings := []struct {
		name string
		def  bool
		get  func(Config) bool
	}{
		{EnvRunMigrations, true, func(c Config) bool { return c.RunMigrations }},
		{EnvTrustProxyClientAddress, false, func(c Config) bool { return c.TrustProxyClientAddress }},
		{EnvAllowDirectClientAddress, false, func(c Config) bool { return c.AllowDirectClientAddress }},
	}
	for _, setting := range settings {
		t.Run(setting.name, func(t *testing.T) {
			for _, tc := range []struct {
				value string
				set   bool
				want  bool
			}{
				{set: false, want: setting.def},
				{value: "", set: true, want: setting.def},
				{value: " \t", set: true, want: setting.def},
				{value: "true", set: true, want: true},
				{value: "false", set: true, want: false},
				{value: "1", set: true, want: true},
				{value: "0", set: true, want: false},
				{value: "t", set: true, want: true},
				{value: "T", set: true, want: true},
				{value: "TRUE", set: true, want: true},
				{value: "True", set: true, want: true},
				{value: "f", set: true, want: false},
				{value: "F", set: true, want: false},
				{value: "FALSE", set: true, want: false},
				{value: "False", set: true, want: false},
				{value: " true\n", set: true, want: true},
				{value: "\t0 ", set: true, want: false},
			} {
				env := baseEnv(t)
				if tc.set {
					env[setting.name] = tc.value
				}
				cfg, err := Load(lookup(env))
				if err != nil {
					t.Errorf("%s=%q: %v", setting.name, tc.value, err)
					continue
				}
				if got := setting.get(cfg); got != tc.want {
					t.Errorf("%s=%q (set %v): got %v, want %v", setting.name, tc.value, tc.set, got, tc.want)
				}
			}
			for _, value := range []string{"maybe", "yes", "no", "on", "2", "tRuE"} {
				env := baseEnv(t)
				env[setting.name] = value
				_, err := Load(lookup(env))
				if err == nil {
					t.Errorf("%s=%q: Load succeeded, want an error", setting.name, value)
					continue
				}
				for _, want := range []string{setting.name, "true or false", "1, t, T, TRUE, true, True, 0, f, F, FALSE, false, False"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("%s=%q: err = %q, want it to contain %q", setting.name, value, err, want)
					}
				}
			}
		})
	}
}

func TestOverrides(t *testing.T) {
	t.Parallel()
	env := baseEnv(t)
	env[EnvAddr] = ":8080"
	env[EnvLogLevel] = " DEBUG "
	env[EnvRunMigrations] = "false"
	env[EnvLogtoJWKSFile] = "/tmp/jwks.json"
	env[EnvLogtoAudience] = "https://sandrun.example"
	env[EnvCORSOrigins] = "https://console.delino.io, http://127.0.0.1:14100"
	env[EnvTrustProxyClientAddress] = "true"
	env[EnvAllowDirectClientAddress] = "true"
	env[EnvMetricsAddr] = "0.0.0.0:9400"
	env[EnvSecretKeys] = "new:" + testKey(t) + ",old:" + testKey(t)
	env[EnvOwnSandAPIOrigin] = "http://127.0.0.1:18300/"
	cfg, err := Load(lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != ":8080" || cfg.LogLevel != loglevel.Debug || cfg.RunMigrations || cfg.LogtoJWKSURL != "" || cfg.LogtoJWKSFile != "/tmp/jwks.json" {
		t.Fatalf("cfg = %+v", cfg)
	}
	if cfg.LogtoAudience != "https://sandrun.example" || len(cfg.CORSOrigins) != 2 || cfg.MetricsAddr != "0.0.0.0:9400" {
		t.Fatalf("cfg = %+v", cfg)
	}
	if cfg.OwnSandAPIOrigin != "http://127.0.0.1:18300" {
		t.Fatalf("origin = %q", cfg.OwnSandAPIOrigin)
	}
	if cfg.ClientAddressMode != clientaddr.ModeVerifiedProxy {
		t.Fatalf("mode = %q", cfg.ClientAddressMode)
	}
	if strings.Join(cfg.SecretKeys.KeyIDs(), ",") != "new,old" {
		t.Fatalf("keys = %v", cfg.SecretKeys.KeyIDs())
	}
	delete(env, EnvTrustProxyClientAddress)
	if cfg, err = Load(lookup(env)); err != nil || cfg.ClientAddressMode != clientaddr.ModeDirect {
		t.Fatalf("direct mode = %q, %v", cfg.ClientAddressMode, err)
	}
}

func TestLoadRejectsLogtoIssuerQueryAndFragment(t *testing.T) {
	t.Parallel()
	for _, override := range []struct {
		name, value string
	}{
		{},
		{EnvLogtoJWKSURL, "https://keys.example.test/jwks"},
		{EnvLogtoJWKSFile, "/local/jwks.json"},
	} {
		for _, suffix := range []string{"?key=value", "#fragment", "?", "#"} {
			env := baseEnv(t)
			env[EnvLogtoIssuer] += suffix
			if override.name != "" {
				env[override.name] = override.value
			}
			_, err := Load(lookup(env))
			if err == nil || !strings.Contains(err.Error(), EnvLogtoIssuer) {
				t.Errorf("issuer suffix %q with override %q: err = %v, want an error that names %s", suffix, override.name, err, EnvLogtoIssuer)
			}
		}
	}
}

func TestLoadKeepsValidLogtoEndpoints(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		env          map[string]string
		wantJWKSURL  string
		wantJWKSFile string
	}{
		{"derived JWKS URL", nil, "https://id.example.test/oidc/jwks", ""},
		{"explicit JWKS URL", map[string]string{EnvLogtoJWKSURL: "https://keys.example.test:8443/keys/jwks.json"}, "https://keys.example.test:8443/keys/jwks.json", ""},
		{"JWKS file only", map[string]string{EnvLogtoJWKSFile: "/local/jwks.json"}, "", "/local/jwks.json"},
	} {
		env := baseEnv(t)
		env[EnvLogtoIssuer] = "https://id.example.test/oidc"
		for k, v := range tc.env {
			env[k] = v
		}
		cfg, err := Load(lookup(env))
		if err != nil {
			t.Errorf("%s: Load error = %v", tc.name, err)
			continue
		}
		if cfg.LogtoJWKSURL != tc.wantJWKSURL || cfg.LogtoJWKSFile != tc.wantJWKSFile {
			t.Errorf("%s: JWKS URL = %q, file = %q, want %q, %q", tc.name, cfg.LogtoJWKSURL, cfg.LogtoJWKSFile, tc.wantJWKSURL, tc.wantJWKSFile)
		}
	}
}

func TestLoadAcceptsValidEndpointPorts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		port string
	}{
		{"maximum", ":65535"},
		{"zero", ":0"},
		{"absent", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			origin := "http://127.0.0.1" + tc.port
			endpoint := "https://example.test" + tc.port
			env := baseEnv(t)
			env[EnvOwnSandAPIOrigin] = origin + "/"
			env[EnvLogtoIssuer] = endpoint + "/oidc"
			env[EnvLogtoJWKSURL] = endpoint + "/keys/jwks.json"

			cfg, err := Load(lookup(env))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.OwnSandAPIOrigin != origin {
				t.Errorf("origin = %q, want %q", cfg.OwnSandAPIOrigin, origin)
			}
			if cfg.LogtoIssuer != env[EnvLogtoIssuer] || cfg.LogtoJWKSURL != env[EnvLogtoJWKSURL] {
				t.Errorf("Logto URLs = %q and %q, want %q and %q", cfg.LogtoIssuer, cfg.LogtoJWKSURL, env[EnvLogtoIssuer], env[EnvLogtoJWKSURL])
			}
		})
	}
}

func TestLoadEndpointPorts(t *testing.T) {
	t.Parallel()
	keyPEM, _ := testPEM(t, false)
	for _, setting := range []struct {
		name string
		path string
	}{
		{EnvOwnSandAPIOrigin, "/"},
		{EnvLogtoIssuer, "/oidc"},
		{EnvLogtoJWKSURL, "/keys/jwks.json"},
		{"ACCOUNTS_API_URL", "/"},
		{EnvGitHubAPIOrigin, "/"},
		{EnvGitHubWebOrigin, "/"},
	} {
		for _, authority := range []struct {
			host      string
			emptyPort bool
		}{
			{"example.test", false},
			{"example.test:8443", false},
			{"example.test:", true},
			{"[::1]", false},
			{"[::1]:8443", false},
			{"[::1]:", true},
		} {
			t.Run(setting.name+"/"+authority.host, func(t *testing.T) {
				env := gitHubEnv(t, keyPEM)
				env["LOGTO_M2M_CLIENT_ID"] = "run"
				env["LOGTO_M2M_CLIENT_SECRET"] = "test"
				env["SANDCREW_CLIENT_ID"] = "crew"
				env["LOGTO_TOKEN_ENDPOINT"] = "https://identity.example/token"
				env[setting.name] = "https://" + authority.host + setting.path
				_, err := Load(lookup(env))
				if authority.emptyPort {
					want := setting.name + " must use a port between 0 and 65535"
					if err == nil || err.Error() != want {
						t.Fatalf("Load error = %v, want %q", err, want)
					}
				} else if err != nil {
					t.Fatalf("Load error = %v, want a valid endpoint", err)
				}
			})
		}
	}
}

func TestLoadCORSOriginOverrides(t *testing.T) {
	t.Parallel()
	const (
		wantNoOrigin  = "CORS_ORIGINS must list at least one origin"
		wantBadOrigin = "CORS_ORIGINS must list origins such as https://console.delino.io"
	)
	for _, tc := range []struct {
		name, value string
		want        []string
		wantErr     string
	}{
		{"empty", "", []string{"https://console.delino.io"}, ""},
		{"ASCII whitespace", " \t\n\v\f\r ", []string{"https://console.delino.io"}, ""},
		{"commas", ",,", nil, wantNoOrigin},
		{"commas with spaces", ", ,", nil, wantNoOrigin},
		{"non-breaking space only", "\u00a0", nil, wantBadOrigin},
		{"non-breaking space entry", "https://a.example,\u00a0", nil, wantBadOrigin},
		{"leading non-breaking space", "\u00a0https://a.example", nil, wantBadOrigin},
		{"trailing ideographic space", "https://a.example\u3000", nil, wantBadOrigin},
		{"ASCII padded entries", " \t https://a.example \r\n,\v\fhttps://b.example ",
			[]string{"https://a.example", "https://b.example"}, ""},
		{"origins with empty entries", ", HTTPS://Console.Example.ORG:443 ,, http://127.0.0.1:13300 ,",
			[]string{"https://console.example.org", "http://127.0.0.1:13300"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := baseEnv(t)
			values[EnvCORSOrigins] = tc.value
			cfg, err := Load(lookup(values))
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("Load() error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(cfg.CORSOrigins, tc.want) {
				t.Errorf("CORSOrigins = %q, want %q", cfg.CORSOrigins, tc.want)
			}
		})
	}
}

func TestLoadCanonicalizesCORSOrigins(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		origins string
		want    []string
	}{
		{
			name:    "mixed origins",
			origins: "HTTPS://Console.Delino.io:443, http://Console.Delino.io:80, https://console.delino.io:8443, http://localhost:443, http://[0:0:0:0:0:0:0:1]:80, http://127.1:3000",
			want: []string{
				"https://console.delino.io",
				"http://console.delino.io",
				"https://console.delino.io:8443",
				"http://localhost:443",
				"http://[::1]",
				"http://127.0.0.1:3000",
			},
		},
		{
			name:    "alternate IP forms",
			origins: "http://0x7f.1:3000, http://2130706433:3000, https://[0:0:0:0:0:0:0:1]:443",
			want:    []string{"http://127.0.0.1:3000", "http://127.0.0.1:3000", "https://[::1]"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := baseEnv(t)
			env[EnvCORSOrigins] = tc.origins
			cfg, err := Load(lookup(env))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(cfg.CORSOrigins, tc.want) {
				t.Errorf("CORSOrigins = %q, want %q", cfg.CORSOrigins, tc.want)
			}
		})
	}
}

// TestLoadRejectsUnicodeHostCORSOrigins checks that a CORS origin with an
// internationalized host in its Unicode spelling stops the server at startup
// with Punycode guidance, because a browser sends the Punycode form, and that
// the Punycode spelling loads.
func TestLoadRejectsUnicodeHostCORSOrigins(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"https://b\u00fccher.example", "https://b%C3%BCcher.example", "https://console.delino.io, https://B\u00dcCHER.example"} {
		env := baseEnv(t)
		env[EnvCORSOrigins] = value
		_, err := Load(lookup(env))
		if err == nil || !strings.Contains(err.Error(), EnvCORSOrigins) || !strings.Contains(err.Error(), "Punycode") {
			t.Errorf("CORS_ORIGINS=%q: err = %v, want an error that names %s and Punycode", value, err, EnvCORSOrigins)
		}
	}
	env := baseEnv(t)
	env[EnvCORSOrigins] = "https://XN--BCHER-KVA.example:443"
	cfg, err := Load(lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"https://xn--bcher-kva.example"}; !slices.Equal(cfg.CORSOrigins, want) {
		t.Errorf("CORSOrigins = %q, want %q", cfg.CORSOrigins, want)
	}
}

func TestLoadInvalidSecretKeysOmitEntryFields(t *testing.T) {
	t.Parallel()
	env := baseEnv(t)
	env[EnvSecretKeys] = "placeholder-id:placeholder-material"
	_, err := Load(lookup(env))
	const want = "SANDRUN_SECRET_KEYS: secrets: entry 1: the key must be 32 bytes in base64"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	for ; err != nil; err = errors.Unwrap(err) {
		if strings.Contains(err.Error(), "placeholder") {
			t.Errorf("error chain contains an entry field: %v", err)
		}
	}
}

func TestLoadSecretKeysWhitespace(t *testing.T) {
	t.Parallel()
	material := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))

	env := baseEnv(t)
	env[EnvSecretKeys] = " \tk : " + material + " \n"
	if _, err := Load(lookup(env)); err != nil {
		t.Fatalf("ASCII white space around the entry: %v", err)
	}

	env[EnvSecretKeys] = "k:" + material + ",\u00a0old:" + material
	_, err := Load(lookup(env))
	const want = "SANDRUN_SECRET_KEYS: secrets: entry 2: the key ID must be 1 to 32 characters of letters, digits, '-' and '_'"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	for ; err != nil; err = errors.Unwrap(err) {
		if strings.Contains(err.Error(), material) || strings.Contains(err.Error(), "old") {
			t.Errorf("error chain contains an entry field: %v", err)
		}
	}
}

func TestLoadRejectsLineBreakInsideSecretKey(t *testing.T) {
	t.Parallel()
	material := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	const want = "SANDRUN_SECRET_KEYS: secrets: entry 1: the key must be 32 bytes in base64"
	for _, lineBreak := range []string{"\n", "\r\n"} {
		env := baseEnv(t)
		env[EnvSecretKeys] = "probe-kid-1:" + material[:20] + lineBreak + material[20:]
		if _, err := Load(lookup(env)); err == nil || err.Error() != want {
			t.Errorf("line break %q: err = %v, want %q", lineBreak, err, want)
		}
	}
}

func TestInvalid(t *testing.T) {
	t.Parallel()
	secretKey := testKey(t)
	for _, tc := range []struct {
		name, value, want string
	}{
		{EnvDatabaseURL, "", EnvDatabaseURL},
		{EnvLogtoIssuer, "", EnvLogtoIssuer},
		{EnvLogtoIssuer, "ftp://x", EnvLogtoIssuer},
		{EnvLogtoIssuer, "https://:443/oidc", EnvLogtoIssuer},
		{EnvLogtoIssuer, "https://example.test:65536/oidc", EnvLogtoIssuer},
		{EnvLogtoIssuer, "https://example.test:999999999999999999999999/oidc", EnvLogtoIssuer},
		{EnvLogtoIssuer, "https://id\u00a0.example.test/oidc", EnvLogtoIssuer},
		{EnvLogtoIssuer, "https://id%C2%A0.example.test/oidc", EnvLogtoIssuer},
		{EnvLogtoJWKSURL, "nope", EnvLogtoJWKSURL},
		{EnvLogtoJWKSURL, "https://id\u00a0.example.test/oidc/jwks", EnvLogtoJWKSURL},
		{EnvLogtoJWKSURL, "https://id%C2%A0.example.test/oidc/jwks", EnvLogtoJWKSURL},
		{EnvLogtoJWKSURL, "https://:443/oidc/jwks", EnvLogtoJWKSURL},
		{EnvLogtoJWKSURL, "https://example.test:65536/oidc/jwks", EnvLogtoJWKSURL},
		{EnvAddr, "nope", EnvAddr},
		{EnvMetricsAddr, "127.0.0.1:99999", EnvMetricsAddr},
		{EnvLogLevel, "İNFO", EnvLogLevel},
		{EnvRunMigrations, "maybe", EnvRunMigrations},
		{EnvTrustProxyClientAddress, "yes please", EnvTrustProxyClientAddress},
		{EnvAllowDirectClientAddress, "2", EnvAllowDirectClientAddress},
		{EnvCORSOrigins, "https://u@console.delino.io", EnvCORSOrigins},
		{EnvCORSOrigins, "https://:443", EnvCORSOrigins},
		{EnvCORSOrigins, "https://exa%25mple.test", EnvCORSOrigins},
		{EnvCORSOrigins, "https://ex<ample.test", EnvCORSOrigins},
		{EnvCORSOrigins, "https://valid.example, https://ex>ample.test", EnvCORSOrigins},
		{EnvCORSOrigins, "https://exam%C2%A0ple.test", EnvCORSOrigins},
		{EnvCORSOrigins, "https://1.2.3.4.5", EnvCORSOrigins},
		{EnvCORSOrigins, "https://console.delino.io?", EnvCORSOrigins},
		{EnvCORSOrigins, "https://console.delino.io/path", EnvCORSOrigins},
		{EnvCORSOrigins, "https://console.delino.io#", EnvCORSOrigins},
		{EnvCORSOrigins, "ftp://console.delino.io", EnvCORSOrigins},
		{EnvCORSOrigins, "http://[fe80::1%25eth0]", EnvCORSOrigins},
		{EnvSecretKeys, "", EnvSecretKeys},
		{EnvOwnSandAPIOrigin, "https://ownsand.example/api", EnvOwnSandAPIOrigin},
		{EnvOwnSandAPIOrigin, "ftp://x", EnvOwnSandAPIOrigin},
		{EnvOwnSandAPIOrigin, "http://:18300", EnvOwnSandAPIOrigin},
		{EnvOwnSandAPIOrigin, "https://example.test:65536", EnvOwnSandAPIOrigin},
		{EnvOwnSandAPIOrigin, "https://github\u00a0.example.test", EnvOwnSandAPIOrigin},
		{EnvOwnSandAPIOrigin, "https://github%C2%A0.example.test", EnvOwnSandAPIOrigin},
		{EnvSecretKeys, "k1", EnvSecretKeys},
		{EnvSecretKeys, "k1:" + secretKey[:20], EnvSecretKeys},
		{EnvSecretKeys, "k1:" + secretKey + ",k1:" + secretKey, EnvSecretKeys},
	} {
		env := baseEnv(t)
		env[tc.name] = tc.value
		_, err := Load(lookup(env))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s=%q: err = %v, want an error that names %s", tc.name, tc.value, err, tc.want)
			continue
		}
		if strings.Contains(err.Error(), secretKey) || (len(tc.value) > 20 && strings.Contains(err.Error(), secretKey[:20])) {
			t.Errorf("%s=%q: error contains the key", tc.name, tc.value)
		}
		if strings.Contains(tc.value, "://") && strings.Contains(err.Error(), tc.value) {
			t.Errorf("%s=%q: error contains the configured URL", tc.name, tc.value)
		}
	}
}

// databaseURLCases lists configured values whose padding must normalize the
// same way for the server and for the rollback helper. The expected database
// name is the one that pgx derives from the normalized URL.
var databaseURLCases = []struct {
	name, value, wantDatabase string
}{
	{"plain", "postgres://sandrun@db.example/sandrun", "sandrun"},
	{"ASCII padding", " \t\r\n\v\fpostgres://sandrun@db.example/sandrun \n", "sandrun"},
	{"percent-encoded space is kept", "postgres://sandrun@db.example/sandrun%20", "sandrun "},
	{"trailing space after query is trimmed", "postgres://sandrun@db.example/?dbname=sandrun ", "sandrun"},
	{"raw trailing non-breaking space in query", "postgres://sandrun@db.example/?dbname=sandrun ", "sandrun "},
	{"percent-encoded trailing non-breaking space", "postgres://sandrun@db.example/?dbname=sandrun%C2%A0", "sandrun "},
	{"leading non-breaking space is kept", " postgres://sandrun@db.example/sandrun", ""},
	{"trailing ideographic space in query", "postgres://sandrun@db.example/?dbname=sandrun　", "sandrun　"},
}

func parsedDatabase(t *testing.T, url string) (string, bool) {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return "", false
	}
	return cfg.ConnConfig.Database, true
}

func TestDatabaseURLsNormalizeBothURLs(t *testing.T) {
	t.Parallel()

	for _, tc := range databaseURLCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := map[string]string{EnvDatabaseURL: tc.value, EnvDirectDatabaseURL: tc.value}
			databaseURL, directURL := DatabaseURLs(lookup(env))
			if databaseURL != directURL {
				t.Fatalf("DatabaseURLs = %q and %q, want the same normalization for both", databaseURL, directURL)
			}
			if want := strings.Trim(tc.value, "\t\n\v\f\r "); databaseURL != want {
				t.Fatalf("DatabaseURLs = %q, want only ASCII white space trimmed (%q)", databaseURL, want)
			}
			got, ok := parsedDatabase(t, databaseURL)
			if tc.wantDatabase == "" {
				if ok {
					t.Fatalf("pgx accepted %q, want a parse error", databaseURL)
				}
				return
			}
			if !ok || got != tc.wantDatabase {
				t.Fatalf("pgx database = %q (parsed %v), want %q", got, ok, tc.wantDatabase)
			}
		})
	}
}

func TestDatabaseURLsUnsetAndBlank(t *testing.T) {
	t.Parallel()

	databaseURL, directURL := DatabaseURLs(lookup(map[string]string{EnvDirectDatabaseURL: " \t\r\n"}))
	if databaseURL != "" || directURL != "" {
		t.Fatalf("DatabaseURLs = %q and %q, want both empty", databaseURL, directURL)
	}
}

func TestRequiredAccountsSettings(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"ACCOUNTS_API_URL", "SANDCREW_CLIENT_ID", "LOGTO_M2M_CLIENT_ID", "LOGTO_M2M_CLIENT_SECRET", "LOGTO_TOKEN_ENDPOINT"} {
		values := baseEnv(t)
		delete(values, key)
		if _, err := Load(lookup(values)); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("missing %s: %v", key, err)
		}
	}
}
