// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

func TestCLISecretWithStderrPipe(t *testing.T) {
	t.Parallel()
	binary := filepath.Join(t.TempDir(), "delino")
	if output, err := exec.CommandContext(t.Context(), "go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build delino: %v\n%s", err, output)
	}

	const (
		orgID  = "01965e8f-7b9c-7000-8000-000000000001"
		keyID  = "01965e8f-7b9c-7000-8000-000000000002"
		name   = "test-key"
		prefix = "osk_test"
		secret = "osk_test_one_time_secret"
		token  = "osk_test_credential"
	)
	for _, tc := range []struct {
		name         string
		format       string
		brokenStderr bool
	}{
		{name: "closed stderr", format: "text", brokenStderr: true},
		{name: "writable stderr text", format: "text"},
		{name: "writable stderr JSON", format: "json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()

			var stderr bytes.Buffer
			cmd := exec.CommandContext(ctx, binary)
			cmd.Stderr = &stderr
			if tc.brokenStderr {
				reader, writer, err := os.Pipe()
				if err != nil {
					t.Fatalf("create stderr pipe: %v", err)
				}
				defer writer.Close()
				// Close the read end before the CLI starts. Other tests in this
				// package run in parallel and fork children. A child forked while
				// this read end is open inherits it until it calls exec, so a
				// close that happens after the fork does not fail the CLI's
				// stderr write while such a child is between fork and exec.
				if err := reader.Close(); err != nil {
					t.Fatalf("close stderr reader: %v", err)
				}
				cmd.Stderr = writer
			}

			var calls atomic.Int32
			handler := connect.NewUnaryHandler(ownsandv1connect.ApiKeyServiceCreateApiKeyProcedure,
				func(_ context.Context, req *connect.Request[ownsandv1.CreateApiKeyRequest]) (*connect.Response[ownsandv1.CreateApiKeyResponse], error) {
					if calls.Add(1) != 1 || req.Msg.GetOrganizationId() != orgID || req.Msg.GetName() != name || req.Header().Get("Authorization") != "Bearer "+token {
						return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("unexpected create request"))
					}
					return connect.NewResponse(&ownsandv1.CreateApiKeyResponse{
						ApiKey: &ownsandv1.ApiKey{
							ApiKeyId: keyID, OrganizationId: orgID, Name: name, KeyPrefix: prefix,
						},
						ApiKeySecret: secret,
					}), nil
				})
			server := httptest.NewUnstartedServer(handler)
			server.Config.Protocols = new(http.Protocols)
			server.Config.Protocols.SetUnencryptedHTTP2(true)
			server.Start()
			defer server.Close()

			cmd.Args = append(cmd.Args, "ownsand", "--api-url", server.URL, "--org", orgID, "--transport", "auto", "--no-color", "--output", tc.format, "api-key", "create", "--name", name)
			cmd.Env = append(cmd.Environ(), "OWNSAND_API_KEY="+token, "DELINO_CONFIG_DIR="+t.TempDir())
			stdout, err := cmd.Output()
			if tc.brokenStderr {
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
					t.Errorf("closed stderr: %v, want normal exit 1", err)
				}
			} else if err != nil {
				t.Errorf("writable stderr: %v, want exit 0 (stderr %q)", err, stderr.String())
			}
			if got := calls.Load(); got != 1 {
				t.Errorf("CreateApiKey requests = %d, want 1", got)
			}
			if tc.format == "json" {
				want := map[string]string{
					"api_key_id": keyID, "organization_id": orgID, "name": name,
					"key_prefix": prefix, "api_key_secret": secret,
				}
				var got map[string]string
				if err := json.Unmarshal(stdout, &got); err != nil || !maps.Equal(got, want) {
					t.Errorf("stdout = %q, want one JSON object with the metadata and secret", stdout)
				}
				if stderr.Len() != 0 {
					t.Errorf("stderr = %q, want empty stderr in JSON mode", stderr.String())
				}
				return
			}
			if string(stdout) != secret+"\n" {
				t.Errorf("stdout = %q, want the secret and one newline", stdout)
			}
			if !tc.brokenStderr {
				want := "api_key_id: " + keyID + "\nkey_prefix: " + prefix +
					"\nname: " + name + "\norganization_id: " + orgID +
					"\nThe secret is shown once; store it now.\n"
				if stderr.String() != want {
					t.Errorf("stderr = %q, want %q", stderr.String(), want)
				}
			}
		})
	}
}
