// SPDX-License-Identifier: Apache-2.0

//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/delino-gateway/internal/login"
)

func TestCloudRefreshSignalCLI(t *testing.T) {
	const childURL = "DELINO_GATEWAY_CLOUD_SIGNAL_TEST_URL"
	if url := os.Getenv(childURL); url != "" {
		os.Args = []string{"delino-gateway", "cloud", "list", "--url", url, "--json"}
		main()
		os.Exit(0)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		signal syscall.Signal
		bash   bool
	}{
		{"interrupt", syscall.SIGINT, false},
		{"terminate", syscall.SIGTERM, false},
		{"bash-interrupt", syscall.SIGINT, true},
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
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/oidc/token" || r.FormValue("refresh_token") != "refresh-before" {
					t.Error("unexpected request to the test issuer or Cloud API")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				close(started)
				<-reply
				io.WriteString(w, `{"access_token":"access-after","refresh_token":"refresh-after","expires_in":3600}`)
			}))
			defer server.Close()
			defer release()
			saved := login.Login{Kind: login.Cloud, URL: server.URL, Resource: cloudResource, LogtoEndpoint: server.URL, LogtoAppID: "native"}
			if _, err := store.Save(t.Context(), saved, login.Secret{Token: "access-before", RefreshToken: "refresh-before", ExpiresAt: time.Now().Add(-time.Minute)}); err != nil {
				t.Fatal(err)
			}

			args := []string{executable, "-test.run=^TestCloudRefreshSignalCLI$"}
			if tc.bash {
				args = append([]string{"bash", "-c", `"$@"; echo continued`, "bash"}, args...)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, args[0], args[1:]...)
			cmd.Env = []string{"DELINO_GATEWAY_CLI_TEST_CHILD=1", childURL + "=" + server.URL, "XDG_CONFIG_HOME=" + config, "HOME=" + config,
				login.StorageVariable + "=" + string(login.File), "TMPDIR=" + config, "GOCOVERDIR=" + config}
			// Deliver the signal to the CLI and its calling shell, as a terminal would.
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case <-started:
			case err := <-done:
				t.Fatalf("command exited before refreshing: %v\n%s", err, &stderr)
			case <-ctx.Done():
				t.Fatal("command did not start the refresh")
			}
			if err := syscall.Kill(-cmd.Process.Pid, tc.signal); err != nil {
				t.Fatal(err)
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
			var diagnostic struct{ Reason string }
			if json.Unmarshal(stderr.Bytes(), &diagnostic) != nil || diagnostic.Reason != context.Canceled.Error() {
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
