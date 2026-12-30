// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"strings"
	"testing"
)

func TestRequiredAccountsSettings(t *testing.T) {
	for key, value := range map[string]string{
		"DATABASE_URL":            "postgres://localhost:1/test",
		"LOGTO_ISSUER":            "https://tenant.test/oidc",
		"ACCOUNTS_API_URL":        "https://accounts.api.delino.io",
		"LOGTO_TOKEN_ENDPOINT":    "https://tenant.test/oidc/token",
		"LOGTO_M2M_CLIENT_ID":     "client",
		"LOGTO_M2M_CLIENT_SECRET": "test",
	} {
		t.Setenv(key, value)
	}
	for _, key := range []string{"ACCOUNTS_API_URL", "LOGTO_TOKEN_ENDPOINT", "LOGTO_M2M_CLIENT_ID", "LOGTO_M2M_CLIENT_SECRET"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, " ")
			if err := run(t.Context(), "", true); err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("missing %s: %v", key, err)
			}
		})
	}

	for key, value := range map[string]string{
		"ACCOUNTS_API_URL":        "https://accounts.example/other",
		"LOGTO_TOKEN_ENDPOINT":    "http://tenant.example/token",
		"LOGTO_M2M_CLIENT_ID":     "invalid id",
		"LOGTO_M2M_CLIENT_SECRET": "invalid\nsecret",
	} {
		t.Run("invalid "+key, func(t *testing.T) {
			t.Setenv(key, value)
			if err := run(t.Context(), "", true); err == nil || !strings.Contains(err.Error(), key) || strings.Contains(err.Error(), value) {
				t.Errorf("invalid %s: %v", key, err)
			}
		})
	}
}
