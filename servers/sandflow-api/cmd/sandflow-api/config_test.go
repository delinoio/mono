// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"strings"
	"testing"
)

func validRequiredSettings(t *testing.T) {
	t.Helper()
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
}

func TestRequiredAccountsSettings(t *testing.T) {
	validRequiredSettings(t)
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

func TestListenAddressValidation(t *testing.T) {
	for key, values := range map[string][]string{
		"ADDR":         {"[]:8095", "not-a-host-port", ":99999"},
		"METRICS_ADDR": {"[]:9090", "not-a-host-port", ":99999"},
	} {
		for _, value := range values {
			t.Run(key+"="+value, func(t *testing.T) {
				validRequiredSettings(t)
				t.Setenv("ADDR", "")
				t.Setenv("METRICS_ADDR", "")
				t.Setenv(key, value)
				err := run(t.Context(), "", true)
				if err == nil || !strings.Contains(err.Error(), key) {
					t.Errorf("invalid %s: %v", key, err)
				}
			})
		}
	}
}

func TestListenSettings(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		t.Setenv("ADDR", "")
		t.Setenv("METRICS_ADDR", "")
		addr, metricsAddr, err := listenSettings()
		if err != nil || addr != "127.0.0.1:8095" || metricsAddr != "" {
			t.Fatalf("defaults: addr=%q metricsAddr=%q err=%v", addr, metricsAddr, err)
		}
	})
	for _, addr := range []string{":8080", "127.0.0.1:8095", "[::1]:8095", "localhost:8095"} {
		t.Run(addr, func(t *testing.T) {
			t.Setenv("ADDR", addr)
			t.Setenv("METRICS_ADDR", "127.0.0.1:9090")
			gotAddr, gotMetricsAddr, err := listenSettings()
			if err != nil || gotAddr != addr || gotMetricsAddr != "127.0.0.1:9090" {
				t.Fatalf("valid address: addr=%q metricsAddr=%q err=%v", gotAddr, gotMetricsAddr, err)
			}
		})
	}
	t.Run("empty metrics", func(t *testing.T) {
		t.Setenv("ADDR", ":8080")
		t.Setenv("METRICS_ADDR", "")
		_, metricsAddr, err := listenSettings()
		if err != nil || metricsAddr != "" {
			t.Fatalf("empty metrics: metricsAddr=%q err=%v", metricsAddr, err)
		}
	})
}
