// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"testing"

	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/config"
)

const envLogtoStandInToken = "OWNSAND_E2E_LOGTO_STAND_IN_TOKEN"

// runLogtoStandIn validates the fixture token before signaling readiness.
// It uses the production config loader and validator without external services.
func runLogtoStandIn() {
	token := os.Getenv(envLogtoStandInToken)
	if token == "" {
		return
	}
	cfg, err := config.Load(func(name string) (string, bool) {
		switch name {
		case config.EnvDatabaseURL:
			return "postgres://unused.invalid/fixture", true
		case config.EnvAddr, config.EnvLogtoIssuer, config.EnvLogtoAudience, config.EnvLogtoJWKSFile:
			return os.LookupEnv(name)
		default:
			return "", false
		}
	})
	if err != nil {
		log.Fatal(err)
	}
	validator := auth.NewLogtoValidator(auth.LogtoConfig{
		Issuer: cfg.LogtoIssuer, Audience: cfg.LogtoAudience, JWKSFile: cfg.LogtoJWKSFile,
	})
	if _, err := validator.Validate(context.Background(), token); err != nil {
		log.Fatalf("fixture token validation with audience %q: %v", cfg.LogtoAudience, err)
	}
	if cfg.LogtoAudience != testAudience {
		log.Fatalf("loaded audience = %q, want %q", cfg.LogtoAudience, testAudience)
	}

	listener, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("{\"msg\":\"server_started\",\"addr\":%q}\n", listener.Addr())
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	log.Fatal(http.Serve(listener, mux))
}

func TestFixtureLogtoAudience(t *testing.T) { //nolint:paralleltest // The test changes the parent environment.
	// Not parallel: the subprocess launcher reads the parent environment.
	bins := t.TempDir()
	copyRestartStandIn(t, bins, "ownsand-api")

	for _, tc := range []struct {
		name     string
		audience string
	}{
		{name: "unset"},
		{name: "foreign", audience: "https://different-audience.invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(config.EnvLogtoAudience, tc.audience)
			if tc.audience == "" {
				if err := os.Unsetenv(config.EnvLogtoAudience); err != nil {
					t.Fatal(err)
				}
			}
			logs := &logSink{}
			t.Cleanup(func() { logs.dump(t) })
			s := &stack{t: t, bins: bins, userSub: "e2e-logto-user", logs: logs}
			env := s.fixtureLogtoEnv(t.TempDir())
			s.startAPI(append(env, envLogtoStandInToken+"="+s.userToken()))
			s.killAPI(t)
			s.restartAPI(t)
		})
	}
}
