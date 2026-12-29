// SPDX-License-Identifier: Apache-2.0

//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/delino-gateway/internal/login"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCloudRefreshSignalCLI(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	type command int
	const (
		cloudList command = iota
		mcpListAccounts
		mcpKeyPreview
		mcpIdle
	)
	for _, tc := range []struct {
		name    string
		signal  syscall.Signal
		bash    bool
		command command
	}{
		{name: "interrupt", signal: syscall.SIGINT},
		{name: "terminate", signal: syscall.SIGTERM},
		{name: "bash-interrupt", signal: syscall.SIGINT, bash: true},
		{name: "mcp-interrupt", signal: syscall.SIGINT, command: mcpListAccounts},
		{name: "mcp-terminate", signal: syscall.SIGTERM, command: mcpListAccounts},
		{name: "mcp-bash-interrupt", signal: syscall.SIGINT, bash: true, command: mcpListAccounts},
		{name: "preview-interrupt", signal: syscall.SIGINT, command: mcpKeyPreview},
		{name: "preview-terminate", signal: syscall.SIGTERM, command: mcpKeyPreview},
		{name: "preview-bash-interrupt", signal: syscall.SIGINT, bash: true, command: mcpKeyPreview},
		{name: "mcp-idle-interrupt", signal: syscall.SIGINT, command: mcpIdle},
		{name: "mcp-idle-terminate", signal: syscall.SIGTERM, command: mcpIdle},
		{name: "mcp-idle-eof", command: mcpIdle},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", config)
			t.Setenv("HOME", config)
			t.Setenv(login.StorageVariable, string(login.File))
			store, err := login.Open()
			if err != nil {
				t.Fatal(err)
			}
			started, reply := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(reply) })
			server := httptest.NewUnstartedServer(nil)
			url := "http://" + server.Listener.Addr().String()
			saved := login.Login{Kind: login.Cloud, URL: url, Resource: cloudResource, LogtoEndpoint: url, LogtoAppID: "native"}
			due := login.Secret{Token: "access-before", RefreshToken: "refresh-before", ExpiresAt: time.Now().Add(-time.Minute)}
			server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.command == mcpKeyPreview && r.URL.Path == executePath {
					var request struct{ Action string }
					if json.NewDecoder(r.Body).Decode(&request) != nil || request.Action != "identity.list" || r.Header.Get("Authorization") != "Bearer access-before" {
						t.Error("unexpected request during the key preview")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					// Make only the second lookup in the preview need to refresh.
					if _, err := store.Save(r.Context(), saved, due); err != nil {
						t.Error(err)
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					io.WriteString(w, `{"resultJson":"{\"Workspaces\":[{\"ID\":\"test-workspace\"}]}"}`)
					return
				}
				if tc.command == mcpIdle || r.URL.Path != "/oidc/token" || r.FormValue("refresh_token") != "refresh-before" {
					t.Error("unexpected request to the test issuer or Cloud API")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				close(started)
				<-reply
				io.WriteString(w, `{"access_token":"access-after","refresh_token":"refresh-after","expires_in":3600}`)
			})
			server.Start()
			defer server.Close()
			defer release()
			initial := due
			if tc.command == mcpKeyPreview {
				initial.ExpiresAt = time.Now().Add(time.Hour)
			}
			if _, err := store.Save(t.Context(), saved, initial); err != nil {
				t.Fatal(err)
			}

			args := []string{executable, "cloud", "list", "--url", server.URL, "--json"}
			if tc.command != cloudList {
				args = []string{executable, "mcp", "--cloud", "--no-browser", "--url", server.URL, "--json"}
			}
			if tc.command == mcpKeyPreview {
				args = append(args, "--allow", "manage")
			}
			continuation := filepath.Join(config, "continued")
			if tc.bash {
				args = append([]string{"bash", "-c", `"$@"; : > "$DELINO_GATEWAY_TEST_CONTINUATION"`, "bash"}, args...)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, args[0], args[1:]...)
			cmd.Env = []string{runAs + "=" + runAsCommand, "XDG_CONFIG_HOME=" + config, "HOME=" + config,
				login.StorageVariable + "=" + string(login.File), "TMPDIR=" + config, "GOCOVERDIR=" + config,
				"DELINO_GATEWAY_TEST_CONTINUATION=" + continuation}
			// Deliver the signal to the CLI and its calling shell, as a terminal would.
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			var mcpInput io.WriteCloser
			var mcpOutput, mcpWriter *os.File
			if tc.command != cloudList {
				mcpInput, err = cmd.StdinPipe()
				if err != nil {
					t.Fatal(err)
				}
				defer mcpInput.Close()
				mcpOutput, mcpWriter, err = os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				defer mcpOutput.Close()
				defer mcpWriter.Close()
				cmd.Stdout = mcpWriter
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			if tc.command != cloudList {
				mcpWriter.Close()
				client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
				session, err := client.Connect(ctx, &mcp.IOTransport{Reader: mcpOutput, Writer: mcpInput}, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer session.Close()
				if tc.command != mcpIdle {
					params := &mcp.CallToolParams{Name: "list_accounts"}
					if tc.command == mcpKeyPreview {
						params = &mcp.CallToolParams{Name: "issue_client_key", Arguments: map[string]any{"client": "codex", "model": "coding"}}
					}
					go func() { _, _ = session.CallTool(ctx, params) }()
				}
			}
			if tc.command != mcpIdle {
				select {
				case <-started:
				case err := <-done:
					t.Fatalf("command exited before refreshing: %v\n%s", err, &stderr)
				case <-ctx.Done():
					t.Fatal("command did not start the refresh")
				}
			}
			if tc.signal == 0 {
				if err := mcpInput.Close(); err != nil {
					t.Fatal(err)
				}
			} else if err := syscall.Kill(-cmd.Process.Pid, tc.signal); err != nil {
				t.Fatal(err)
			}
			if tc.command == mcpIdle {
				if err := <-done; err != nil {
					t.Fatalf("idle MCP command did not shut down normally: %v\n%s", err, &stderr)
				}
				return
			}
			select {
			case err := <-done:
				t.Fatalf("command exited before the rotation could be saved: %v\n%s", err, &stderr)
			case <-time.After(100 * time.Millisecond):
				release()
			}
			err = <-done
			if cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() != tc.signal || stdout.Len() != 0 {
				t.Errorf("expected termination by %s without further output, got %v, stdout %q", tc.signal, err, &stdout)
			}
			if _, err := os.Stat(continuation); tc.bash && !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the calling shell continued after the interrupt: %v", err)
			}
			var diagnostic struct{ Reason string }
			logs := bytes.TrimSpace(stderr.Bytes())
			last := logs[bytes.LastIndexByte(logs, '\n')+1:]
			if json.Unmarshal(last, &diagnostic) != nil || diagnostic.Reason != context.Canceled.Error() {
				t.Errorf("expected a cancellation diagnostic, got %q", &stderr)
			}
			removed, err := store.Remove(t.Context(), login.Cloud, server.URL, func(_ context.Context, _ login.Login, secret login.Secret) error {
				if secret.RefreshToken != "refresh-after" || secret.Token != "access-after" {
					t.Error("rotated tokens were not saved before exit")
				}
				return nil
			})
			if err != nil || !removed.Revoked {
				t.Fatalf("could not read the rotated login: %v", err)
			}
		})
	}
}
