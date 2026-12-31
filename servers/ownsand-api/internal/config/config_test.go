// SPDX-License-Identifier: FSL-1.1-ALv2

package config

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/internal/loglevel"
	"github.com/delinoio/mono/servers/internal/clientaddr"
)

func env(values map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		v, ok := values[name]
		return v, ok
	}
}

func minimal() map[string]string {
	return map[string]string{
		"ACCOUNTS_API_ORIGIN":        "https://accounts.api.delino.io",
		"SANDRUN_CLIENT_ID":          "sandrun",
		"ACCOUNTS_M2M_CLIENT_ID":     "ownsand",
		"ACCOUNTS_M2M_CLIENT_SECRET": "test",
		"LOGTO_TOKEN_ENDPOINT":       "https://tenant.test/oidc/token",

		EnvDatabaseURL: "postgres://localhost/ownsand",
		EnvLogtoIssuer: "https://tenant.logto.app/oidc",
	}
}

func TestLoadDefaults(t *testing.T) {
	t.Parallel()
	cfg, err := Load(env(minimal()))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != DefaultAddr || cfg.LogtoAudience != DefaultAudience || cfg.LogtoJWKSURL != "https://tenant.logto.app/oidc/jwks" ||
		!cfg.RunMigrations || cfg.NonceKey != nil || cfg.TrustProxyClientAddress || cfg.AllowDirectClientAddress || cfg.ClientAddressMode != clientaddr.ModeNone {
		t.Fatalf("defaults = %+v", cfg)
	}
	if !slices.Equal(cfg.CORSOrigins, []string{"https://console.delino.io"}) {
		t.Fatalf("CORSOrigins = %q, want the default OwnSand console origin", cfg.CORSOrigins)
	}
}

func TestLoadDirectDatabaseURL(t *testing.T) {
	t.Parallel()
	v := minimal()
	v[EnvDirectDatabaseURL] = " \t"
	cfg, err := Load(env(v))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DirectDatabaseURL != "" {
		t.Fatalf("DirectDatabaseURL = %q, want empty", cfg.DirectDatabaseURL)
	}

	v[EnvDatabaseURL] = "postgres://db.example:6432/ownsand"
	v[EnvDirectDatabaseURL] = " postgres://db.example:5432/ownsand\n"
	if cfg, err = Load(env(v)); err != nil {
		t.Fatal(err)
	}
	if cfg.DatabaseURL != "postgres://db.example:6432/ownsand" || cfg.DirectDatabaseURL != "postgres://db.example:5432/ownsand" {
		t.Fatalf("DatabaseURL = %q, DirectDatabaseURL = %q", cfg.DatabaseURL, cfg.DirectDatabaseURL)
	}
}

func TestLoadValues(t *testing.T) {
	t.Parallel()
	v := minimal()
	v[EnvAddr] = "0.0.0.0:8080"
	v[EnvLogLevel] = "DEBUG"
	v[EnvLogtoJWKSFile] = "/etc/jwks.json"
	v[EnvNonceKey] = strings.Repeat("A", 43)
	v[EnvCORSOrigins] = "https://console.delino.io, http://127.0.0.1:3300"
	v[EnvTrustProxyClientAddress] = "true"
	v[EnvRunMigrations] = "false"
	cfg, err := Load(env(v))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != "0.0.0.0:8080" || cfg.LogLevel != loglevel.Debug || cfg.LogtoJWKSFile != "/etc/jwks.json" || cfg.LogtoJWKSURL != "" ||
		len(cfg.NonceKey) != 32 || len(cfg.CORSOrigins) != 2 || !cfg.TrustProxyClientAddress || cfg.RunMigrations {
		t.Fatalf("cfg = %+v", cfg)
	}
}

func TestLoadRejects(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(map[string]string){
		"missing database":  func(v map[string]string) { delete(v, EnvDatabaseURL) },
		"missing issuer":    func(v map[string]string) { delete(v, EnvLogtoIssuer) },
		"bad issuer":        func(v map[string]string) { v[EnvLogtoIssuer] = "tenant" },
		"bad addr":          func(v map[string]string) { v[EnvAddr] = "8080" },
		"bad level":         func(v map[string]string) { v[EnvLogLevel] = "loud" },
		"short nonce key":   func(v map[string]string) { v[EnvNonceKey] = "c2hvcnQ" },
		"previous alone":    func(v map[string]string) { v[EnvNonceKeyPrevious] = strings.Repeat("A", 43) },
		"bad origin":        func(v map[string]string) { v[EnvCORSOrigins] = "https://x/path" },
		"origin fragment":   func(v map[string]string) { v[EnvCORSOrigins] = "https://x#frag" },
		"origin bare hash":  func(v map[string]string) { v[EnvCORSOrigins] = "https://ownsand.example#" },
		"origin bare query": func(v map[string]string) { v[EnvCORSOrigins] = "https://console.example.org?" },
		"origin user info":  func(v map[string]string) { v[EnvCORSOrigins] = "https://user@console.example.org" },
		"origin in list": func(v map[string]string) {
			v[EnvCORSOrigins] = "https://ownsand.example, https://user:pw@console.example.org"
		},
		"bad trust boolean":        func(v map[string]string) { v[EnvTrustProxyClientAddress] = "maybe" },
		"bad direct boolean":       func(v map[string]string) { v[EnvAllowDirectClientAddress] = "maybe" },
		"bad migrate switch":       func(v map[string]string) { v[EnvRunMigrations] = "sometimes" },
		"bad test runtime boolean": func(v map[string]string) { v[EnvAllowTestRuntime] = "maybe" },
	} {
		v := minimal()
		mutate(v)
		if _, err := Load(env(v)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestLoadCORSOrigins(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, origins string
		ok            bool
	}{
		{"https origin", "https://console.example.org", true},
		{"http with port", "http://127.0.0.1:14100", true},
		{"list", "https://a.example, http://b.example:8080", true},
		{"IPv6 literal with port", "http://[::1]:80", true},
		{"loopback with port", "http://127.0.0.1:13100", true},
		{"hostless with port", "https://:443", false},
		{"hostless after valid", "https://a.example, https://:443", false},
		{"percent in host", "https://exa%25mple.test", false},
		{"left angle bracket in host", "https://ex<ample.test", false},
		{"right angle bracket in host after valid", "https://a.example, https://ex>ample.test", false},
		{"whitespace in host", "https://exam%C2%A0ple.test", false},
		{"trailing non-breaking space", "https://console.example.test\u00a0", false},
		{"leading non-breaking space", "\u00a0https://console.example.test", false},
		{"trailing non-breaking space in list", "https://console.example.test\u00a0, https://second.example.test", false},
		{"non-breaking space after valid entry", "https://second.example.test, https://console.example.test\u00a0", false},
		{"non-breaking space inside entry", "https://console\u00a0.example.test", false},
		{"ASCII whitespace around entries", " \thttps://a.example\n, \r http://b.example:8080\v\f ", true},
		{"bare query", "https://console.example.org?", false},
		{"user info", "https://user@console.example.org", false},
		{"user and password", "https://user:pw@console.example.org", false},
		{"query", "https://console.example.org?a=b", false},
		{"fragment", "https://console.example.org#f", false},
		{"path", "https://console.example.org/p", false},
		{"port out of range", "https://console.example.org:99999", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := minimal()
			v[EnvCORSOrigins] = tc.origins
			_, err := Load(env(v))
			if tc.ok != (err == nil) {
				t.Fatalf("Load(%q) err = %v, want ok=%v", tc.origins, err, tc.ok)
			}
			if err != nil && !strings.Contains(err.Error(), EnvCORSOrigins) {
				t.Errorf("error %q does not name %s", err, EnvCORSOrigins)
			}
		})
	}
}

func TestLoadCORSOriginOverrides(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, value string
		want        []string
	}{
		{"empty", "", []string{"https://console.delino.io"}},
		{"ASCII whitespace", " \t\n\v\f\r ", []string{"https://console.delino.io"}},
		{"commas", ",,", nil},
		{"commas with spaces", ", ,", nil},
		{"non-breaking space", "\u00a0", nil},
		{"non-breaking spaces in commas", "\u00a0, \u00a0,", nil},
		{"origins with empty entries", ", HTTPS://Console.Example.ORG:443 ,, http://127.0.0.1:14100 ,",
			[]string{"https://console.example.org", "http://127.0.0.1:14100"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := minimal()
			values[EnvCORSOrigins] = tc.value
			cfg, err := Load(env(values))
			if tc.want == nil {
				const wantErr = "CORS_ORIGINS must list at least one origin"
				if err == nil || err.Error() != wantErr {
					t.Fatalf("Load() error = %v, want %q", err, wantErr)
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
	v := minimal()
	v[EnvCORSOrigins] = "HTTPS://Console.Example.ORG:443, http://Console.Example.org:80, https://console.example.org:8443, http://localhost:443, http://[::1]:80, http://127.0.0.1:13100"
	cfg, err := Load(env(v))
	if err != nil {
		t.Fatalf("Load() err = %v", err)
	}
	want := []string{
		"https://console.example.org",
		"http://console.example.org",
		"https://console.example.org:8443",
		"http://localhost:443",
		"http://[::1]",
		"http://127.0.0.1:13100",
	}
	if !slices.Equal(cfg.CORSOrigins, want) {
		t.Errorf("CORSOrigins = %q, want %q", cfg.CORSOrigins, want)
	}
}

// TestLoadCanonicalizesIPv4CORSOrigins checks that every IPv4 spelling that a
// browser normalizes is stored as the dotted decimal origin that the browser
// sends in the Origin header, and that a host that browsers reject stops the
// server at startup.
func TestLoadCanonicalizesIPv4CORSOrigins(t *testing.T) {
	t.Parallel()
	v := minimal()
	v[EnvCORSOrigins] = "http://127.1:3000, http://0x7f.1:3000, http://2130706433:3000, http://0177.0.0.1:3000, http://127.0.0.1.:3000, http://127.0.0.1:80, http://127.0.0.1:3001"
	cfg, err := Load(env(v))
	if err != nil {
		t.Fatalf("Load() err = %v", err)
	}
	want := []string{
		"http://127.0.0.1:3000",
		"http://127.0.0.1:3000",
		"http://127.0.0.1:3000",
		"http://127.0.0.1:3000",
		"http://127.0.0.1:3000",
		"http://127.0.0.1",
		"http://127.0.0.1:3001",
	}
	if !slices.Equal(cfg.CORSOrigins, want) {
		t.Errorf("CORSOrigins = %q, want %q", cfg.CORSOrigins, want)
	}
	for _, value := range []string{"http://1.2.3.4.5", "http://256.1.1.1", "http://example.1", "http://4294967296"} {
		v := minimal()
		v[EnvCORSOrigins] = value
		_, err := Load(env(v))
		if err == nil || !strings.Contains(err.Error(), EnvCORSOrigins) {
			t.Errorf("CORS_ORIGINS=%q: err = %v, want an error that names %s", value, err, EnvCORSOrigins)
		}
	}
}

// TestLoadRejectsUnicodeHostCORSOrigins checks that a CORS origin with an
// internationalized host in its Unicode spelling stops the server at startup
// with Punycode guidance, because a browser sends the Punycode form, and that
// the Punycode spelling loads.
func TestLoadRejectsUnicodeHostCORSOrigins(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"https://b\u00fccher.example", "https://b%C3%BCcher.example", "https://ownsand.example, https://B\u00dcCHER.example"} {
		v := minimal()
		v[EnvCORSOrigins] = value
		_, err := Load(env(v))
		if err == nil || !strings.Contains(err.Error(), EnvCORSOrigins) || !strings.Contains(err.Error(), "Punycode") {
			t.Errorf("CORS_ORIGINS=%q: err = %v, want an error that names %s and Punycode", value, err, EnvCORSOrigins)
		}
	}
	v := minimal()
	v[EnvCORSOrigins] = "https://XN--BCHER-KVA.example:443"
	cfg, err := Load(env(v))
	if err != nil {
		t.Fatalf("Load() err = %v", err)
	}
	if want := []string{"https://xn--bcher-kva.example"}; !slices.Equal(cfg.CORSOrigins, want) {
		t.Errorf("CORSOrigins = %q, want %q", cfg.CORSOrigins, want)
	}
}

// TestLoadCanonicalizesIPv6CORSOrigins checks that every spelling of an IPv6
// host is stored in the compressed lower-case form that a browser sends in the
// Origin header, and that an address with a zone, which a browser rejects, stops
// the server at startup.
func TestLoadCanonicalizesIPv6CORSOrigins(t *testing.T) {
	t.Parallel()
	v := minimal()
	v[EnvCORSOrigins] = "https://[0:0:0:0:0:0:0:1]:443, https://[::1]:8443, https://[::ffff:192.0.2.1]:8443, HTTP://[2001:DB8:0:0:1:0:0:1]:80"
	cfg, err := Load(env(v))
	if err != nil {
		t.Fatalf("Load() err = %v", err)
	}
	want := []string{
		"https://[::1]",
		"https://[::1]:8443",
		"https://[::ffff:c000:201]:8443",
		"http://[2001:db8::1:0:0:1]",
	}
	if !slices.Equal(cfg.CORSOrigins, want) {
		t.Errorf("CORSOrigins = %q, want %q", cfg.CORSOrigins, want)
	}
	for _, value := range []string{"https://[fe80::1%25eth0]", "https://[::1%25eth0]:443"} {
		v := minimal()
		v[EnvCORSOrigins] = value
		if _, err := Load(env(v)); err == nil || !strings.Contains(err.Error(), EnvCORSOrigins) {
			t.Errorf("CORS_ORIGINS=%q: err = %v, want an error that names %s", value, err, EnvCORSOrigins)
		}
	}
}

func TestLoadR2AndSTUN(t *testing.T) {
	t.Parallel()
	v := minimal()
	v[EnvSTUNURLs] = "stun:a:3478, stun:b:3478"
	v[EnvR2Endpoint] = "https://acct.r2.cloudflarestorage.com"
	v[EnvR2Bucket] = "b"
	v[EnvR2AccessKeyID] = "k"
	v[EnvR2SecretAccessKey] = "s"
	v[EnvSnapshotPartSizeBytes] = "10485760"
	cfg, err := Load(env(v))
	if err != nil || len(cfg.STUNURLs) != 2 || !cfg.R2.Enabled || cfg.SnapshotPartSizeBytes != 10<<20 {
		t.Fatalf("cfg = %+v, %v", cfg, err)
	}
	for name, mutate := range map[string]func(map[string]string){
		"partial r2":     func(v map[string]string) { delete(v, EnvR2Bucket) },
		"bad stun":       func(v map[string]string) { v[EnvSTUNURLs] = "turn:x" },
		"tiny part size": func(v map[string]string) { v[EnvSnapshotPartSizeBytes] = "1024" },
	} {
		w := map[string]string{}
		for k, val := range v {
			w[k] = val
		}
		mutate(w)
		if _, err := Load(env(w)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestLoadSnapshotPartSize(t *testing.T) {
	t.Parallel()
	const rangeError = "SNAPSHOT_PART_SIZE_BYTES must be 5242880 to 5363466240 bytes"
	for _, tc := range []struct {
		name, value string
		want        int64
		wantErr     string
	}{
		{name: "default", want: 67_108_864},
		{name: "minimum", value: "5242880", want: 5_242_880},
		{name: "below minimum", value: "5242879", wantErr: rangeError},
		{name: "R2 single PUT limit", value: "5363466240", want: 5_363_466_240},
		{name: "above R2 single PUT limit", value: "5363466241", wantErr: rangeError},
		{name: "5 GiB", value: "5368709120", wantErr: rangeError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := minimal()
			if tc.value != "" {
				values[EnvSnapshotPartSizeBytes] = tc.value
			}
			cfg, err := Load(env(values))
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("Load() error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.SnapshotPartSizeBytes != tc.want {
				t.Errorf("SnapshotPartSizeBytes = %d, want %d", cfg.SnapshotPartSizeBytes, tc.want)
			}
		})
	}
}

func TestLoadR2Endpoint(t *testing.T) {
	t.Parallel()
	setR2 := func(v map[string]string, endpoint string) {
		v[EnvR2Endpoint], v[EnvR2Bucket], v[EnvR2AccessKeyID], v[EnvR2SecretAccessKey] = endpoint, "b", "k", "s"
	}
	for _, endpoint := range []string{
		"https://acct.example.test/storage",
		"https://acct.example.test/storage/",
		"https://acct.example.test//",
		"http://127.0.0.1:13100/s3",
		"https://acct.example.test?source=copy",
		"https://acct.example.test?",
		"https://acct.example.test#copy",
		"https://acct.example.test#",
		"https://acct.example.test/?source=copy",
		"https://acct.example.test/?",
		"https://acct.example.test/#copy",
		"https://acct.example.test/#",
		"https://r2%C2%A0.example.test",
		"https://r2%20.example.test",
		"https://r2%09.example.test",
		"https://r2%E2%80%83.example.test/",
		"https://r2%C2%A0.example.test:8443",
		"https://synthetic-user:synthetic-secret@acct.example.test",
		"https://synthetic-user@acct.example.test/",
		"http://:synthetic-secret@127.0.0.1:13100",
		"https://@acct.example.test",
		"https://synthetic-user:synthetic-secret@acct.example.test/storage",
		"https://synthetic-user:synthetic-secret@acct.example.test?source=copy",
		"https://synthetic-user:synthetic%zz@acct.example.test",
	} {
		v := minimal()
		setR2(v, endpoint)
		_, err := Load(env(v))
		if err == nil || !strings.Contains(err.Error(), EnvR2Endpoint) {
			t.Errorf("%q: err = %v, want an error that names %s", endpoint, err, EnvR2Endpoint)
			continue
		}
		for _, value := range []string{"example.test", "127.0.0.1", "/s3", "source=", "copy", "?", "#", "synthetic", "@"} {
			if strings.Contains(err.Error(), value) {
				t.Errorf("%q: error %q contains %q from the rejected value", endpoint, err, value)
			}
		}
	}
	for _, endpoint := range []string{
		"https://acct.example.test",
		"https://acct.example.test/",
		"http://127.0.0.1:13100",
		"http://127.0.0.1:13100/",
		"https://acct.r2.cloudflarestorage.com",
		"https://r2.example.test",
	} {
		v := minimal()
		setR2(v, endpoint)
		cfg, err := Load(env(v))
		if err != nil || !cfg.R2.Enabled {
			t.Errorf("%q: R2.Enabled = %v, err = %v", endpoint, cfg.R2.Enabled, err)
		}
	}
	if cfg, err := Load(env(minimal())); err != nil || cfg.R2.Enabled {
		t.Errorf("unset R2: R2.Enabled = %v, err = %v", cfg.R2.Enabled, err)
	}
	v := minimal()
	setR2(v, "https://acct.example.test")
	delete(v, EnvR2SecretAccessKey)
	if _, err := Load(env(v)); err == nil {
		t.Error("partial R2 configuration accepted")
	}
}

func TestLoadSTUNRateBurst(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"1", "799"} {
		v := minimal()
		v[EnvSTUNRateBurstBytes] = value
		_, err := Load(env(v))
		if err == nil || err.Error() != EnvSTUNRateBurstBytes+" must be at least 800 bytes" {
			t.Errorf("burst %s: error %v", value, err)
		}
	}
	v := minimal()
	cfg, err := Load(env(v))
	if err != nil || cfg.STUNRateBurstBytes != 4096 || cfg.STUNRateBytesPerSecond != 1024 {
		t.Fatalf("defaults: burst %d, rate %d, error %v", cfg.STUNRateBurstBytes, cfg.STUNRateBytesPerSecond, err)
	}
	v[EnvSTUNRateBurstBytes] = "800"
	cfg, err = Load(env(v))
	if err != nil || cfg.STUNRateBurstBytes != 800 {
		t.Fatalf("minimum burst: %d, error %v", cfg.STUNRateBurstBytes, err)
	}
	for _, value := range []string{"0", "-1", "abc"} {
		v[EnvSTUNRateBurstBytes] = value
		_, err := Load(env(v))
		if err == nil || err.Error() != EnvSTUNRateBurstBytes+" must be a positive integer" {
			t.Errorf("burst %s: error %v", value, err)
		}
	}
}

func TestLoadSTUNURLs(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, urls string
		ok         bool
	}{
		{"hostname and port", "stun:localhost:13478", true},
		{"hostname default port", "stun:stun.example.test", true},
		{"absolute hostname", "stun:Turn-1.Example.test.:3478", true},
		{"IPv4", "stun:127.0.0.1:3478", true},
		{"bracketed IPv6", "stun:[::1]:3478", true},
		{"bracketed IPv6 default port", "stun:[::1]", true},
		{"bracketed IPv6 with embedded IPv4", "stun:[::ffff:192.0.2.1]:3478", true},
		{"list", "stun:a:3478, stun:[::1]:3478", true},
		{"empty", "", false},
		{"whitespace only", " \t\n\v\f\r", false},
		{"delimiter only", ",", false},
		{"blank items only", " , ", false},
		{"hostless", "stun:", false},
		{"hostless after valid", "stun:a:3478, stun:", false},
		{"hostless with port", "stun::3478", false},
		{"host with a space", "stun:bad host:3478", false},
		{"host with a space after valid", "stun:a:3478, stun:bad host:3478", false},
		{"empty DNS label", "stun:stun..example.test", false},
		{"invalid DNS label", "stun:stun-.example.test", false},
		{"userinfo in host", "stun:user@stun.example.test", false},
		{"invalid IPv4", "stun:192.0.2.256:3478", false},
		{"bracketed hostname", "stun:[localhost]:3478", false},
		{"bracketed IPv4", "stun:[127.0.0.1]:3478", false},
		{"invalid IPv6", "stun:[::g]:3478", false},
		{"unclosed bracket", "stun:[::1", false},
		{"bracketed IPv6 with empty port", "stun:[::1]:", false},
		{"IPv6 with zone", "stun:[fe80::1%eth0]:3478", false},
		{"path after host", "stun:stun.example.test/ice", false},
		{"trailing slash", "stun:stun.example.test/", false},
		{"path before port", "stun:stun.example.test/ice:3478", false},
		{"path after port", "stun:stun.example.test:3478/ice", false},
		{"path in list", "stun:example.com, stun:stun.example.test/ice", false},
		{"query", "stun:a:3478?transport=udp", false},
		{"bare query", "stun:a:3478?", false},
		{"bare query without port", "stun:a?", false},
		{"fragment", "stun:a:3478#frag", false},
		{"bare fragment", "stun:a#", false},
		{"bare fragment with port", "stun:a:3478#", false},
		{"bracketed IPv6 with fragment", "stun:[::1]:3478#frag", false},
		{"bracketed IPv6 with bare query", "stun:[::1]?", false},
		{"fragment after valid", "stun:a:3478, stun:b:3478#frag", false},
		{"turn", "turn:a:3478", false},
		{"stuns", "stuns:a:5349", false},
		{"highest port", "stun:a:65535", true},
		{"lowest port", "stun:a:1", true},
		{"port above range", "stun:a:65536", false},
		{"port above range after valid", "stun:a:3478, stun:a:65536", false},
		{"negative port", "stun:a:-1", false},
		{"negative port after valid", "stun:a:3478, stun:a:-1", false},
		{"port zero", "stun:a:0", false},
		{"plus-signed port", "stun:stun.example.test:+3478", false},
		{"plus-signed port after valid", "stun:a:3478, stun:a:+3478", false},
		{"plus-signed port on IPv4", "stun:127.0.0.1:+3478", false},
		{"plus-signed port on bracketed IPv6", "stun:[::1]:+3478", false},
		{"plus-signed lowest port", "stun:a:+1", false},
		{"plus-signed highest port", "stun:a:+65535", false},
		{"plus-signed zero port", "stun:a:+0", false},
		{"leading-zero port", "stun:a:03478", true},
		{"leading-zero port on bracketed IPv6", "stun:[::1]:03478", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := minimal()
			v[EnvSTUNURLs] = tc.urls
			_, err := Load(env(v))
			if tc.ok != (err == nil) {
				t.Fatalf("Load(%q) err = %v, want ok=%v", tc.urls, err, tc.ok)
			}
			if want := EnvSTUNURLs + " must list stun: URLs with a host and no path"; err != nil && err.Error() != want {
				t.Fatalf("error = %q, want %q (no URL echo)", err, want)
			}
		})
	}
}

// TestLoadSTUNURLsRejectsTextAfterBracket covers a bracketed host that is
// followed by neither ":port" nor the end of the URL. Pion recurses without end
// on such a URL, so each Load runs with a deadline to keep the test run alive.
func TestLoadSTUNURLsRejectsTextAfterBracket(t *testing.T) {
	t.Parallel()

	for _, urls := range []string{
		"stun:[::1]x",
		"stun:[a]b",
		"stun:[::1]]",
		"stun:[::1]x:3478",
		"stun:ownsand-relay.api.delino.io:3478,stun:[::1]x",
	} {
		t.Run(urls, func(t *testing.T) {
			t.Parallel()

			v := minimal()
			v[EnvSTUNURLs] = urls
			result := make(chan error, 1)
			go func() {
				_, err := Load(env(v))
				result <- err
			}()
			select {
			case err := <-result:
				const want = "STUN_URLS must list stun: URLs with a host and no path"
				if err == nil || err.Error() != want {
					t.Fatalf("Load(%q) error = %v, want %q", urls, err, want)
				}
			case <-time.After(2 * time.Second):
				t.Fatalf("Load(%q) did not return", urls)
			}
		})
	}
}

func TestLoadSTUNURLsKeepSpelling(t *testing.T) {
	t.Parallel()

	v := minimal()
	v[EnvSTUNURLs] = "stun:a:03478, stun:[::1]:0065535, stun:b"
	cfg, err := Load(env(v))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"stun:a:03478", "stun:[::1]:0065535", "stun:b"}
	if !slices.Equal(cfg.STUNURLs, want) {
		t.Fatalf("STUNURLs = %v, want %v", cfg.STUNURLs, want)
	}
}

func TestLoadSTUNURLsDefault(t *testing.T) {
	t.Parallel()
	cfg, err := Load(env(minimal()))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.STUNURLs) != 1 || cfg.STUNURLs[0] != DefaultSTUNURL {
		t.Fatalf("STUNURLs = %v, want [%s]", cfg.STUNURLs, DefaultSTUNURL)
	}
	if DefaultSTUNURL != "stun:ownsand-relay.api.delino.io:3478" {
		t.Fatalf("DefaultSTUNURL = %q", DefaultSTUNURL)
	}
}

func TestLoadRelayOrigin(t *testing.T) {
	t.Parallel()
	cfg, err := Load(env(minimal()))
	if err != nil || cfg.RelayOrigin != "" {
		t.Fatalf("default RelayOrigin = %q, %v; want empty", cfg.RelayOrigin, err)
	}
	for _, tc := range []struct {
		name, value, want string
	}{
		{"production", "https://ownsand-relay.api.delino.io", "https://ownsand-relay.api.delino.io"},
		{"trailing slash", "https://ownsand-relay.api.delino.io/", "https://ownsand-relay.api.delino.io"},
		{"upper-case host", "https://OwnSand-Relay.API.delino.io", "https://ownsand-relay.api.delino.io"},
		{"default port", "https://ownsand-relay.api.delino.io:443", "https://ownsand-relay.api.delino.io"},
		{"loopback http", "http://127.0.0.1:18300", "http://127.0.0.1:18300"},
		{"whitespace", "  https://relay.example  ", "https://relay.example"},
		{"path", "https://relay.example/v1", ""},
		{"query", "https://relay.example?x=1", ""},
		{"bare query", "https://relay.example?", ""},
		{"fragment", "https://relay.example#x", ""},
		{"bare fragment", "https://relay.example#", ""},
		{"user info", "https://user@relay.example", ""},
		{"scheme", "wss://relay.example", ""},
		{"no host", "https://", ""},
		{"port out of range", "https://relay.example:65536", ""},
		{"port zero", "https://relay.example:0", ""},
		{"port zero with zeroes", "http://127.0.0.1:000", ""},
		{"lowest port", "https://relay.example:1", "https://relay.example:1"},
		{"highest port", "https://relay.example:65535", "https://relay.example:65535"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			v := minimal()
			v[EnvRelayOrigin] = tc.value
			cfg, err := Load(env(v))
			if tc.want == "" {
				if err == nil || !strings.Contains(err.Error(), EnvRelayOrigin) {
					t.Fatalf("Load(%q) = %q, %v; want an error that names %s", tc.value, cfg.RelayOrigin, err, EnvRelayOrigin)
				}
				return
			}
			if err != nil || cfg.RelayOrigin != tc.want {
				t.Fatalf("Load(%q) = %q, %v; want %q", tc.value, cfg.RelayOrigin, err, tc.want)
			}
		})
	}
}

func TestLoadClientAddressMode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		trust, allow string
		want         clientaddr.Mode
	}{
		{"neither", "", "", clientaddr.ModeNone},
		{"both false", "false", "false", clientaddr.ModeNone},
		{"direct", "", "true", clientaddr.ModeDirect},
		{"verified proxy", "true", "", clientaddr.ModeVerifiedProxy},
		{"verified proxy takes precedence", "true", "true", clientaddr.ModeVerifiedProxy},
		{"trust false allows direct", "false", "true", clientaddr.ModeDirect},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := minimal()
			if tc.trust != "" {
				v[EnvTrustProxyClientAddress] = tc.trust
			}
			if tc.allow != "" {
				v[EnvAllowDirectClientAddress] = tc.allow
			}
			cfg, err := Load(env(v))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.ClientAddressMode != tc.want {
				t.Fatalf("mode = %q, want %q", cfg.ClientAddressMode, tc.want)
			}
		})
	}
}

func TestLoadTestRuntimePlacement(t *testing.T) {
	t.Parallel()
	// The default excludes the nonisolating test runtime.
	for value, want := range map[string]bool{"": false, "false": false, "true": true} {
		v := minimal()
		v[EnvAllowTestRuntime] = value
		cfg, err := Load(env(v))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.AllowTestRuntimePlacement != want {
			t.Fatalf("%s=%q gives %v, want %v", EnvAllowTestRuntime, value, cfg.AllowTestRuntimePlacement, want)
		}
	}
}

func TestLoadRejectsNonASCIILogLevelThatFoldsToLevelName(t *testing.T) {
	t.Parallel()
	for name, value := range map[string]string{
		"U+0130 NFO":            "\u0130NFO",
		"U+0130 nfo":            "\u0130nfo",
		"U+0130 NFO with space": " \u0130NFO ",
		"loud":                  "loud",
		"KNFO":                  "KNFO",
		"dotless i nfo":         "\u0131nfo",
	} {
		v := minimal()
		v[EnvLogLevel] = value
		_, err := Load(env(v))
		if err == nil || err.Error() != "LOG_LEVEL must be one of debug, info, warn, error" {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestLoadAcceptsASCIILogLevelInAnyCase(t *testing.T) {
	t.Parallel()
	for value, want := range map[string]loglevel.Name{
		"DEBUG": loglevel.Debug,
		"WARN":  loglevel.Warn,
		"Error": loglevel.Error,
		"INFO":  loglevel.Info,
		"iNfO":  loglevel.Info,
		" Warn": loglevel.Warn,
		"":      loglevel.Info,
		" \t ":  loglevel.Info,
	} {
		v := minimal()
		v[EnvLogLevel] = value
		cfg, err := Load(env(v))
		if err != nil {
			t.Errorf("%q: %v", value, err)
			continue
		}
		if cfg.LogLevel != want {
			t.Errorf("%q: level = %q, want %q", value, cfg.LogLevel, want)
		}
	}
}

func TestSTUNAddrDefaults(t *testing.T) {
	t.Parallel()
	cfg, err := Load(env(minimal()))
	if err != nil || cfg.STUNAddr != "127.0.0.1:13478" {
		t.Fatalf("default STUNAddr = %q, %v", cfg.STUNAddr, err)
	}
	v := minimal()
	v[EnvSTUNAddr] = "0.0.0.0:3478"
	cfg, err = Load(env(v))
	if err != nil || cfg.STUNAddr != "0.0.0.0:3478" {
		t.Fatalf("explicit STUNAddr = %q, %v", cfg.STUNAddr, err)
	}
}

func TestLoadAccountsAndMetrics(t *testing.T) {
	t.Parallel()
	cfg, err := Load(env(minimal()))
	if err != nil {
		t.Fatal(err)
	}
	// The machine credential is required even when the metrics listener is off.
	if cfg.Accounts.ClientID != "ownsand" || cfg.Accounts.APIOrigin != "https://accounts.api.delino.io" || cfg.MetricsAddr != "" {
		t.Fatalf("defaults = %+v %q", cfg.Accounts, cfg.MetricsAddr)
	}
	v := minimal()
	v[EnvAccountsAPIOrigin] = "http://127.0.0.1:18100/"
	v[EnvLogtoTokenEndpoint] = "https://tenant.logto.app/oidc/token"
	v[EnvAccountsM2MClientID] = "m2m-id"
	v[EnvAccountsM2MClientSecret] = "m2m-secret"
	v[EnvMetricsAddr] = "0.0.0.0:9090"
	cfg, err = Load(env(v))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Accounts.APIOrigin != "http://127.0.0.1:18100" || cfg.Accounts.TokenEndpoint != "https://tenant.logto.app/oidc/token" ||
		cfg.Accounts.ClientID != "m2m-id" || cfg.Accounts.ClientSecret != "m2m-secret" || cfg.MetricsAddr != "0.0.0.0:9090" {
		t.Fatalf("cfg = %+v %q", cfg.Accounts, cfg.MetricsAddr)
	}
	for name, mutate := range map[string]func(map[string]string){
		"missing client id":      func(v map[string]string) { delete(v, EnvAccountsM2MClientID) },
		"missing client secret":  func(v map[string]string) { delete(v, EnvAccountsM2MClientSecret) },
		"missing endpoint":       func(v map[string]string) { delete(v, EnvLogtoTokenEndpoint) },
		"bad endpoint":           func(v map[string]string) { v[EnvLogtoTokenEndpoint] = "tenant/oidc/token" },
		"origin with path":       func(v map[string]string) { v[EnvAccountsAPIOrigin] = "https://accounts.api.delino.io/v1" },
		"origin without scheme":  func(v map[string]string) { v[EnvAccountsAPIOrigin] = "accounts.api.delino.io" },
		"origin with bare query": func(v map[string]string) { v[EnvAccountsAPIOrigin] = "http://127.0.0.1:18100?" },
		"origin with slash and bare query": func(v map[string]string) {
			v[EnvAccountsAPIOrigin] = "http://127.0.0.1:18100/?"
		},
		"origin with query":         func(v map[string]string) { v[EnvAccountsAPIOrigin] = "http://127.0.0.1:18100/?a=b" },
		"origin with bare fragment": func(v map[string]string) { v[EnvAccountsAPIOrigin] = "http://127.0.0.1:18100#" },
		"bad metrics addr":          func(v map[string]string) { v[EnvMetricsAddr] = "9090" },
	} {
		w := map[string]string{}
		for k, val := range v {
			w[k] = val
		}
		mutate(w)
		if _, err := Load(env(w)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestLoadAccountsAPIOriginQuery(t *testing.T) {
	t.Parallel()
	for _, origin := range []string{
		"http://127.0.0.1:18100?",
		"http://127.0.0.1:18100/?",
		"https://accounts.api.delino.io?",
		"https://accounts.api.delino.io/?",
		"https://accounts.api.delino.io/?a=b",
	} {
		v := minimal()
		v[EnvAccountsAPIOrigin] = origin
		_, err := Load(env(v))
		if err == nil || !strings.Contains(err.Error(), EnvAccountsAPIOrigin) {
			t.Errorf("%q: err = %v, want an error that names %s", origin, err, EnvAccountsAPIOrigin)
		}
	}
	for origin, want := range map[string]string{
		"https://accounts.api.delino.io":  "https://accounts.api.delino.io",
		"https://accounts.api.delino.io/": "https://accounts.api.delino.io",
		"http://127.0.0.1:18100":          "http://127.0.0.1:18100",
		"http://127.0.0.1:18100/":         "http://127.0.0.1:18100",
	} {
		v := minimal()
		v[EnvAccountsAPIOrigin] = origin
		cfg, err := Load(env(v))
		if err != nil || cfg.Accounts.APIOrigin != want {
			t.Errorf("%q: origin = %q, err = %v, want %q", origin, cfg.Accounts.APIOrigin, err, want)
		}
	}
}

// TestLoadAccountsAPIOriginUserInfo checks that user information in the origin
// stops the server at startup, and that the error names the variable without
// echoing the credentials.
func TestLoadAccountsAPIOriginUserInfo(t *testing.T) {
	t.Parallel()
	for _, origin := range []string{
		"https://user@accounts.example.test",
		"https://user:secret@accounts.example.test",
		"https://user:secret@accounts.example.test/",
		"https://:secret@accounts.example.test",
		"https://@accounts.example.test",
		"http://user:secret@127.0.0.1:18100",
	} {
		v := minimal()
		v[EnvAccountsAPIOrigin] = origin
		_, err := Load(env(v))
		if err == nil || !strings.Contains(err.Error(), EnvAccountsAPIOrigin) {
			t.Errorf("%q: err = %v, want an error that names %s", origin, err, EnvAccountsAPIOrigin)
			continue
		}
		if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "user") {
			t.Errorf("%q: error %q contains the credentials", origin, err)
		}
	}
	for origin, want := range map[string]string{
		"https://accounts.example.test":       "https://accounts.example.test",
		"https://accounts.example.test/":      "https://accounts.example.test",
		"https://accounts.example.test:8443":  "https://accounts.example.test:8443",
		"https://accounts.example.test:8443/": "https://accounts.example.test:8443",
		"http://127.0.0.1:18100/":             "http://127.0.0.1:18100",
	} {
		v := minimal()
		v[EnvAccountsAPIOrigin] = origin
		cfg, err := Load(env(v))
		if err != nil || cfg.Accounts.APIOrigin != want {
			t.Errorf("%q: origin = %q, err = %v, want %q", origin, cfg.Accounts.APIOrigin, err, want)
		}
	}
}

func TestLoadRejectsHostlessURLs(t *testing.T) {
	t.Parallel()
	const rejected = "https://:443"
	for _, tc := range []struct {
		env, value string
	}{
		{EnvAccountsAPIOrigin, rejected},
		{EnvLogtoIssuer, "https://:443/oidc"},
		{EnvLogtoJWKSURL, "https://:443/oidc/jwks"},
		{EnvR2Endpoint, rejected},
		{EnvLogtoTokenEndpoint, "https://:443/oidc/token"},
	} {
		t.Run(tc.env, func(t *testing.T) {
			v := minimal()
			v[EnvR2Endpoint], v[EnvR2Bucket], v[EnvR2AccessKeyID], v[EnvR2SecretAccessKey] = "https://acct.r2.cloudflarestorage.com", "b", "k", "s"
			v[EnvLogtoTokenEndpoint] = "https://logto.example.org/oidc/token"
			v[EnvAccountsM2MClientID], v[EnvAccountsM2MClientSecret] = "id", "secret"
			v[tc.env] = tc.value
			_, err := Load(env(v))
			if err == nil {
				t.Fatalf("Load accepted %s=%q", tc.env, tc.value)
			}
			if !strings.Contains(err.Error(), tc.env) {
				t.Errorf("error %q does not name %s", err, tc.env)
			}
			if strings.Contains(err.Error(), ":443") {
				t.Errorf("error %q contains the rejected value", err)
			}
		})
	}
}

// TestLoadRejectsUnicodeWhitespaceInURLHosts checks that a decoded host name
// with Unicode whitespace or a control character stops startup for every URL
// setting, with an error that names the setting and omits the value.
func TestLoadRejectsUnicodeWhitespaceInURLHosts(t *testing.T) {
	t.Parallel()
	hosts := []string{
		"svc\u3000.example.test",
		"svc%C2%A0.example.test",
		"svc%E3%80%80.example.test",
		"svc%09.example.test",
		"svc%00.example.test",
	}
	settings := []struct{ env, path string }{
		{EnvAccountsAPIOrigin, ""},
		{EnvLogtoIssuer, "/oidc"},
		{EnvLogtoJWKSURL, "/oidc/jwks"},
		{EnvLogtoTokenEndpoint, "/oidc/token"},
	}
	for _, setting := range settings {
		for _, host := range hosts {
			t.Run(setting.env+"/"+host, func(t *testing.T) {
				v := minimal()
				v[EnvLogtoTokenEndpoint] = "https://logto.example.org/oidc/token"
				v[EnvAccountsM2MClientID], v[EnvAccountsM2MClientSecret] = "id", "secret"
				v[setting.env] = "https://" + host + setting.path
				_, err := Load(env(v))
				if err == nil {
					t.Fatalf("Load accepted %s=%q", setting.env, v[setting.env])
				}
				if !strings.Contains(err.Error(), setting.env) {
					t.Errorf("error %q does not name %s", err, setting.env)
				}
				for _, leaked := range []string{"svc", "example.test", "\u3000", "%C2", "%E3", "%0"} {
					if strings.Contains(err.Error(), leaked) {
						t.Errorf("error %q contains %q from the rejected value", err, leaked)
					}
				}
			})
		}
	}
}

// TestLoadAcceptsValidURLHosts checks that the whitespace check keeps valid
// DNS names, ports and internationalized host names.
func TestLoadAcceptsValidURLHosts(t *testing.T) {
	t.Parallel()
	for _, authority := range []string{
		"svc.example.test",
		"svc.example.test:8443",
		"b\u00fccher.example.test",
		"xn--bcher-kva.example.test",
	} {
		t.Run(authority, func(t *testing.T) {
			v := minimal()
			v[EnvLogtoIssuer] = "https://" + authority + "/oidc"
			v[EnvLogtoJWKSURL] = "https://" + authority + "/oidc/jwks"
			v[EnvLogtoTokenEndpoint] = "https://" + authority + "/oidc/token"
			v[EnvAccountsM2MClientID], v[EnvAccountsM2MClientSecret] = "id", "secret"
			v[EnvAccountsAPIOrigin] = "https://" + authority + "/"
			cfg, err := Load(env(v))
			if err != nil {
				t.Fatalf("Load(%q) = %v", authority, err)
			}
			if cfg.Accounts.APIOrigin != "https://"+authority {
				t.Errorf("APIOrigin = %q, want %q", cfg.Accounts.APIOrigin, "https://"+authority)
			}
		})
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
			v := minimal()
			v[EnvLogtoIssuer] += suffix
			if override.name != "" {
				v[override.name] = override.value
			}
			_, err := Load(env(v))
			if err == nil || !strings.Contains(err.Error(), EnvLogtoIssuer) {
				t.Errorf("issuer suffix %q with override %q: err = %v, want an error that names %s", suffix, override.name, err, EnvLogtoIssuer)
			}
		}
	}
}

func TestLoadAcceptsLoopbackURLs(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"http://127.0.0.1:13100", "http://[::1]:80"} {
		t.Run(value, func(t *testing.T) {
			v := minimal()
			v[EnvAccountsAPIOrigin] = value
			v[EnvLogtoIssuer] = value + "/oidc"
			v[EnvR2Endpoint], v[EnvR2Bucket], v[EnvR2AccessKeyID], v[EnvR2SecretAccessKey] = value, "b", "k", "s"
			if _, err := Load(env(v)); err != nil {
				t.Fatalf("Load(%q) = %v", value, err)
			}
		})
	}
}

func TestLoadOutboundEndpointPorts(t *testing.T) {
	t.Parallel()
	endpoints := []struct {
		name, path string
		value      func(Config) string
	}{
		{EnvLogtoIssuer, "/oidc/", func(cfg Config) string { return cfg.LogtoIssuer }},
		{EnvLogtoJWKSURL, "/oidc/jwks", func(cfg Config) string { return cfg.LogtoJWKSURL }},
		{EnvLogtoTokenEndpoint, "/oidc/token", func(cfg Config) string { return cfg.Accounts.TokenEndpoint }},
		{EnvR2Endpoint, "/", func(cfg Config) string { return cfg.R2.Endpoint }},
		{EnvAccountsAPIOrigin, "/", func(cfg Config) string { return cfg.Accounts.APIOrigin }},
	}
	for _, endpoint := range endpoints {
		t.Run(endpoint.name, func(t *testing.T) {
			for _, tc := range []struct {
				name, authority string
				rejected        bool
			}{
				{name: "omitted", authority: "endpoint.example.test"},
				{name: "empty", authority: "endpoint.example.test:"},
				{name: "zero", authority: "endpoint.example.test:0"},
				{name: "max", authority: "endpoint.example.test:65535"},
				{name: "over max", authority: "endpoint.example.test:65536", rejected: true},
				{name: "IPv6 max", authority: "[::1]:65535"},
				{name: "IPv6 oversized", authority: "[::1]:999999999999999999999999", rejected: true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					v := minimal()
					v[EnvR2Endpoint], v[EnvR2Bucket], v[EnvR2AccessKeyID], v[EnvR2SecretAccessKey] = "https://r2.example.test", "b", "k", "s"
					v[EnvLogtoTokenEndpoint] = "https://logto.example.test/oidc/token"
					v[EnvAccountsM2MClientID], v[EnvAccountsM2MClientSecret] = "id", "secret"
					value := "https://" + tc.authority + endpoint.path
					v[endpoint.name] = value

					cfg, err := Load(env(v))
					if tc.rejected {
						want := endpoint.name + " must be an http or https URL"
						if endpoint.name == EnvAccountsAPIOrigin {
							want = endpoint.name + " must be an origin such as https://accounts.api.delino.io"
						}
						if err == nil || err.Error() != want {
							t.Fatalf("Load(%q) error = %v, want %q", value, err, want)
						}
						return
					}
					if err != nil {
						t.Fatalf("Load(%q) failed: %v", value, err)
					}
					want := value
					if endpoint.name == EnvAccountsAPIOrigin {
						want = strings.TrimSuffix(value, "/")
					}
					if got := endpoint.value(cfg); got != want {
						t.Errorf("%s = %q, want %q", endpoint.name, got, want)
					}
					if endpoint.name == EnvLogtoIssuer {
						wantJWKS := strings.TrimSuffix(value, "/") + "/jwks"
						if cfg.LogtoJWKSURL != wantJWKS {
							t.Errorf("derived JWKS URL = %q, want %q", cfg.LogtoJWKSURL, wantJWKS)
						}
					}
				})
			}
		})
	}
}

func TestSharedDirectory(t *testing.T) {
	t.Parallel()
	v := minimal()
	delete(v, EnvAccountsM2MClientID)
	if _, err := Load(env(v)); err == nil {
		t.Fatal("missing directory credential")
	}
	v[EnvAccountsM2MClientID] = "ownsand"
	v[EnvAccountsM2MClientSecret] = "test"
	v[EnvLogtoTokenEndpoint] = "https://tenant.example/oidc/token"
	cfg, err := Load(env(v))
	if err != nil || !slices.Equal(cfg.CORSOrigins, []string{"https://console.delino.io"}) {
		t.Fatalf("shared CORS: %v %v", cfg.CORSOrigins, err)
	}
	v[EnvCORSOrigins] = "https://custom.example"
	cfg, err = Load(env(v))
	if err != nil || !slices.Equal(cfg.CORSOrigins, []string{"https://custom.example"}) {
		t.Fatalf("explicit CORS: %v %v", cfg.CORSOrigins, err)
	}
	v[EnvAccountsAPIOrigin] = "http://accounts.example"
	if _, err := Load(env(v)); err == nil {
		t.Fatal("insecure directory origin")
	}
}

// TestLoadNonceKeySettings checks the outcomes that the configuration
// reference documents for the nonce key settings: an omitted, empty or
// whitespace-only value counts as unset, a nonblank invalid value fails, and a
// previous key needs a nonblank current key.
func TestLoadNonceKeySettings(t *testing.T) {
	t.Parallel()
	valid := strings.Repeat("A", 43)
	const blank = " \t\n\v\f\r "
	tests := []struct {
		name         string
		key          *string
		previous     *string
		wantErr      bool
		wantKey      bool
		wantPrevious bool
	}{
		{name: "both omitted"},
		{name: "key empty", key: ptr("")},
		{name: "key whitespace only", key: ptr(blank)},
		{name: "key valid", key: ptr(valid), wantKey: true},
		{name: "key valid with whitespace", key: ptr(" " + valid + "\n"), wantKey: true},
		{name: "key malformed", key: ptr("c2hvcnQ"), wantErr: true},
		{name: "key malformed with whitespace", key: ptr(" not a key "), wantErr: true},
		{name: "previous alone", previous: ptr(valid), wantErr: true},
		{name: "previous alone with blank key", key: ptr(blank), previous: ptr(valid), wantErr: true},
		{name: "previous blank", previous: ptr(blank)},
		{name: "previous blank with valid key", key: ptr(valid), previous: ptr(""), wantKey: true},
		{name: "previous malformed with valid key", key: ptr(valid), previous: ptr("c2hvcnQ"), wantErr: true},
		{name: "both valid", key: ptr(valid), previous: ptr(valid), wantKey: true, wantPrevious: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := minimal()
			if tt.key != nil {
				v[EnvNonceKey] = *tt.key
			}
			if tt.previous != nil {
				v[EnvNonceKeyPrevious] = *tt.previous
			}
			cfg, err := Load(env(v))
			if (err != nil) != tt.wantErr {
				t.Fatalf("Load error = %v, want error %t", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			if (cfg.NonceKey != nil) != tt.wantKey || (cfg.NonceKeyPrevious != nil) != tt.wantPrevious {
				t.Fatalf("NonceKey set = %t, NonceKeyPrevious set = %t, want %t and %t", cfg.NonceKey != nil, cfg.NonceKeyPrevious != nil, tt.wantKey, tt.wantPrevious)
			}
		})
	}
}

func ptr(s string) *string { return &s }

func TestRequiredAccountsSettings(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"ACCOUNTS_API_ORIGIN", "SANDRUN_CLIENT_ID", "ACCOUNTS_M2M_CLIENT_ID", "ACCOUNTS_M2M_CLIENT_SECRET", "LOGTO_TOKEN_ENDPOINT"} {
		values := minimal()
		delete(values, key)
		if _, err := Load(env(values)); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("missing %s: %v", key, err)
		}
	}
}

func TestDelegatedClientIDs(t *testing.T) {
	t.Parallel()
	v := minimal()
	cfg, err := Load(env(v))
	if err != nil || len(cfg.ActForUserClientIDs) != 0 {
		t.Fatal("delegation should default to off", err)
	}
	v[EnvSandCrewClientID] = "crew"
	v[EnvSandFlowClientID] = "flow"
	v[EnvActForUserClientIDs] = "one, two"
	cfg, err = Load(env(v))
	if err != nil || !slices.Equal(cfg.ActForUserClientIDs, []string{"crew", "flow", "one", "two"}) {
		t.Fatal(cfg.ActForUserClientIDs, err)
	}
	for _, bad := range []string{"sandrun", "ownsand", "a,,b", "a b"} {
		v[EnvActForUserClientIDs] = bad
		if _, err := Load(env(v)); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}
