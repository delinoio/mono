// SPDX-License-Identifier: FSL-1.1-ALv2

package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"log/slog"
	"maps"
	"strings"
	"testing"
)

func valid() map[string]string {
	return map[string]string{
		"ACCOUNTS_API_URL": "https://accounts.api.delino.io",

		"DATABASE_URL":          "postgres://user:pass@localhost/test",
		"LOGTO_ISSUER":          "https://tenant.test/oidc",
		"LOGTO_TOKEN_ENDPOINT":  "https://tenant.test/oidc/token",
		"SANDRUN_M2M_CLIENT_ID": "app", "SANDRUN_M2M_CLIENT_SECRET": "private",
		"SANDCREW_SECRET_KEYS": "first:" + base64.StdEncoding.EncodeToString(make([]byte, 32)),
		"R2_ENDPOINT":          "https://bucket.test/", "R2_BUCKET": "chunks", "R2_ACCESS_KEY_ID": "access", "R2_SECRET_ACCESS_KEY": "private",
	}
}
func load(m map[string]string) (Config, error) {
	return Load(func(n string) (string, bool) { v, ok := m[n]; return v, ok })
}
func TestLoad(t *testing.T) {
	t.Parallel()
	m := valid()
	c, err := load(m)
	if err != nil ||
		c.Addr != "127.0.0.1:18700" ||
		c.MetricsAddr != "" || !c.RunMigrations ||
		c.LogLevel != slog.LevelInfo ||
		c.LogtoAudience != DefaultAudience ||
		c.LogtoJWKSURL != m["LOGTO_ISSUER"]+"/jwks" ||
		c.SandRunAPIOrigin != SandRunResource || c.OwnSandAPIURL != OwnSandResource || c.EnableOwnSandSessions ||
		c.R2Endpoint != "https://bucket.test" ||
		c.VAPID != nil ||
		c.PostHogHost != "https://us.i.posthog.com" ||
		len(c.CORSOrigins) != 1 || c.CORSOrigins[0] != "https://console.delino.io" {
		t.Fatal("defaults", err)
	}
	for k := range m {
		bad := maps.Clone(m)
		delete(bad, k)
		if _, err := load(bad); err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("missing %s: %v", k, err)
		}
	}
	maps.Copy(m, map[string]string{"ADDR": ":8080",
		"METRICS_ADDR":            "127.0.0.1:19700",
		"CORS_ORIGINS":            "https://EXAMPLE.TEST:443, http://127.0.0.1:13700",
		"RUN_MIGRATIONS":          "false",
		"ENABLE_OWNSAND_SESSIONS": "true",
		"LOG_LEVEL":               "DEBUG",
		"POSTHOG_API_KEY":         "api",
		"LOGTO_AUDIENCE":          "demo"})
	c, err = load(m)
	if err != nil ||
		c.Addr != ":8080" ||
		c.MetricsAddr != m["METRICS_ADDR"] ||
		c.LogLevel != slog.LevelDebug ||
		c.RunMigrations || !c.EnableOwnSandSessions ||
		c.LogtoAudience != "demo" ||
		c.PostHogAPIKey != "api" || strings.Join(c.CORSOrigins, ",") != "https://example.test,http://127.0.0.1:13700" {
		t.Fatal("overrides", err)
	}
}
func TestInvalid(t *testing.T) {
	t.Parallel()
	for k, values := range map[string][]string{
		"ACCOUNTS_API_URL":        {"https://accounts.example/path"},
		"ADDR":                    {"invalid"},
		"METRICS_ADDR":            {":99999"},
		"LOG_LEVEL":               {"trace", "İNFO"},
		"DATABASE_URL":            {"junk", "postgres:junk", "postgres://private@host:abc/test", "postgres://host/db?pool_health_check_period=0"},
		"RUN_MIGRATIONS":          {"perhaps"},
		"ENABLE_OWNSAND_SESSIONS": {"perhaps"},
		"LOGTO_ISSUER":            {"https://host/oidc?"},
		"LOGTO_TOKEN_ENDPOINT":    {"file:///secret"},
		"LOGTO_JWKS_URL":          {"http://:80"},
		"SANDRUN_API_ORIGIN":      {"https://host/path"},
		"OWNSAND_API_URL":         {"https://host/path", "http://host", "https://private@host"},
		"CORS_ORIGINS":            {"*", " , ", "https://example.org/", "https://a#", "http://a?", "https://u:p@host", "http://bücher.test"},
		"SANDCREW_SECRET_KEYS":    {"private:bad", "private-material"}, "R2_BUCKET": {"a/b"}, "R2_ENDPOINT": {"https://r/path", "https://r/%2f", "https://r?", " https://r", "https://r\n", "https://r\u00a0", "https://r#", "https://r:99999", "http://private@host", "http://r\x7f"},
		"POSTHOG_HOST": {"ftp://host"},
	} {
		for _, v := range values {
			m := valid()
			m[k] = v
			if _, err := load(m); err == nil || !strings.Contains(err.Error(), k) || strings.Contains(err.Error(), "private") {
				t.Errorf("bad %s validation: %v", k, err)
			}
		}
	}
}
func TestInvalidSecretKeyEntry(t *testing.T) {
	t.Parallel()
	m := valid()
	m["SANDCREW_SECRET_KEYS"] = m["SANDCREW_SECRET_KEYS"] + ",zqid-bravo:AAAA"
	_, err := load(m)
	want := "invalid SANDCREW_SECRET_KEYS: entry 2: the key must be 32 bytes in base64"
	if err == nil || err.Error() != want {
		t.Fatal(err)
	}
}
func TestVAPID(t *testing.T) {
	t.Parallel()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	pub, _ := key.PublicKey.Bytes()
	priv, _ := key.Bytes()
	m := valid()
	m["VAPID_PUBLIC_KEY"] = base64.RawURLEncoding.EncodeToString(pub)
	m["VAPID_PRIVATE_KEY"] = base64.RawURLEncoding.EncodeToString(priv)
	m["VAPID_SUBJECT"] = "mailto:ops@example.test"
	if c, err := load(m); err != nil ||
		c.VAPID == nil {
		t.Fatal(err)
	}
	for _, k := range []string{"VAPID_PUBLIC_KEY", "VAPID_PRIVATE_KEY", "VAPID_SUBJECT"} {
		for _, v := range []string{"", "bad", "mailto:", "http://example.test"} {
			bad := maps.Clone(m)
			bad[k] = v
			if _, err := load(bad); err == nil || strings.Contains(err.Error(), m["VAPID_PRIVATE_KEY"]) {
				t.Error(k)
			}
		}
	}
}
