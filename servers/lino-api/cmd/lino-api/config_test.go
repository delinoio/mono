// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"strings"
	"testing"
)

func TestConfig(t *testing.T) {
	t.Parallel()
	settings := map[string]string{
		"DATABASE_URL":               "postgres://localhost/lino",
		"LOGTO_ISSUER":               "https://auth.example.test/oidc",
		"LOGTO_JWKS_URL":             "https://auth.example.test/oidc/jwks",
		"LOGTO_TOKEN_ENDPOINT":       "https://auth.example.test/oidc/token",
		"SANDCREW_M2M_CLIENT_ID":     "lino",
		"SANDCREW_M2M_CLIENT_SECRET": "test-value",
	}
	get := func(name string) string { return settings[name] }
	c, err := load(get, false)
	if err != nil || c.addr != ":8080" || !c.migrate || c.crewOrigin != sandCrew {
		t.Fatalf("defaults: %v", err)
	}
	for name, v := range map[string]string{
		"LOGTO_JWKS_URL":             "http://example.test",
		"LOGTO_TOKEN_ENDPOINT":       "https://a:b@example.test",
		"SANDCREW_API_ORIGIN":        "https://example.test/not-an-origin",
		"SANDCREW_M2M_CLIENT_SECRET": "invalid value",
		"DATABASE_URL":               "postgres://broken@example.test:abc/db",
		"RUN_MIGRATIONS":             "nonsense",
		"ADDR":                       "localhost:99999",
	} {
		prev := settings[name]
		settings[name] = v
		if _, err = load(get, false); err == nil || strings.Contains(err.Error(), v) || !strings.Contains(err.Error(), name) {
			t.Errorf("%s failure: %v", name, err)
		}
		settings[name] = prev
	}
	settings["SANDCREW_API_ORIGIN"] = "http://127.0.0.1:8080"
	settings["SHARE_LOGTO_APP_ID"] = "mobile"
	if _, err = load(get, false); err == nil {
		t.Error("accepted plaintext in production")
	}
	if c, err = load(get, true); err != nil || c.addr != "127.0.0.1:18900" || c.shareEndpoint != "https://auth.example.test" {
		t.Fatalf("development: %v", err)
	}
	settings["LOGTO_ISSUER"] = "https://auth.example.test/wrong"
	if _, err = load(get, true); err == nil {
		t.Fatal("accepted invalid issuer prefix")
	}
	settings["LOGTO_ISSUER"] = "https://auth.example.test/oidc"
	settings["SHARE_LOGTO_APP_ID"] = settings["SANDCREW_M2M_CLIENT_SECRET"]
	if _, err = load(get, true); err == nil {
		t.Fatal("published the delegated credential")
	}
}
