// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/delidev/internal/testdb"
	"github.com/delinoio/mono/oss-servers/delidev/relay"
)

func env(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestLoad(t *testing.T) {
	c, err := load(env(map[string]string{"DATABASE_URL": "postgres://db", "TRUSTED_PROXIES": "10.0.0.0/8, ::1/128,", "LOG_LEVEL": "debug"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.addr != defaultAddr || c.level != slog.LevelDebug || len(c.relay.TrustedProxies) != 2 {
		t.Errorf("got %+v", c)
	}
}

func TestLoadErrorsNameTheVariableOnly(t *testing.T) {
	for name, value := range map[string]string{"DATABASE_URL": "", "ADDR": "hunter2", "LOG_LEVEL": "hunter2", "TRUSTED_PROXIES": "hunter2"} {
		values := map[string]string{"DATABASE_URL": "postgres://db"}
		values[name] = value
		_, err := load(env(values))
		if err == nil || !strings.Contains(err.Error(), name) || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestLoadPush(t *testing.T) {
	file := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(file, []byte("from file"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := load(env(map[string]string{
		"DATABASE_URL": "postgres://db", "APNS_KEY_FILE": file, "APNS_KEY_ID": "k", "APNS_TEAM_ID": "t", "APNS_TOPIC": "io.example",
		"APNS_ENVIRONMENT": "sandbox", "FCM_SERVICE_ACCOUNT": "account",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if a := c.relay.APNs; a == nil || string(a.Key) != "from file" || a.KeyID != "k" || a.TeamID != "t" || a.Topic != "io.example" || a.Environment != relay.APNsSandbox {
		t.Error("the APNs configuration is wrong")
	}
	if c.relay.FCM == nil || string(c.relay.FCM.ServiceAccount) != "account" {
		t.Error("the FCM configuration is wrong")
	}
	for name, values := range map[string]map[string]string{
		"APNS_TOPIC":               {"APNS_KEY": "hunter2"},
		"APNS_KEY_FILE":            {"APNS_KEY": "hunter2", "APNS_KEY_FILE": file},
		"FCM_SERVICE_ACCOUNT_FILE": {"FCM_SERVICE_ACCOUNT_FILE": file + "/hunter2"},
	} {
		values["DATABASE_URL"] = "postgres://db"
		if _, err := load(env(values)); err == nil || !strings.Contains(err.Error(), name) || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestCommands(t *testing.T) {
	for _, test := range []struct {
		args           []string
		code           int
		stdout, stderr string
	}{
		{nil, 0, "Usage:", ""},
		{[]string{"help"}, 0, "DATABASE_URL", ""},
		{[]string{"version"}, 0, version, ""},
		{[]string{"unknown"}, 2, "", "Usage:"},
		{[]string{"serve", "extra"}, 2, "", "Usage:"},
		{[]string{"serve"}, 2, "", "DATABASE_URL is required"},
	} {
		var stdout, stderr bytes.Buffer
		code := run(t.Context(), test.args, env(nil), &stdout, &stderr)
		if code != test.code || !strings.Contains(stdout.String(), test.stdout) || !strings.Contains(stderr.String(), test.stderr) {
			t.Errorf("%v: got %d, %q, %q", test.args, code, stdout.String(), stderr.String())
		}
	}
}

func TestServeUntilTheSignal(t *testing.T) {
	url := testdb.New(t)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	logs, stdout := io.Pipe()
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"serve"}, env(map[string]string{"DATABASE_URL": url, "ADDR": "127.0.0.1:0"}), stdout, io.Discard)
		_ = stdout.Close()
	}()
	decoder := json.NewDecoder(logs)
	var started struct{ Msg, Address string }
	for _, want := range []string{"relay_starting", "relay_started"} {
		if err := decoder.Decode(&started); err != nil || started.Msg != want {
			t.Fatalf("got %+v, %v, want %s", started, err, want)
		}
	}
	go func() { _, _ = io.Copy(io.Discard, logs) }()
	client := http.Client{Timeout: 10 * time.Second}
	res, err := client.Get("http://" + started.Address + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("got status %d", res.StatusCode)
	}
	health := func() (int, string) {
		var stderr bytes.Buffer
		code := run(t.Context(), []string{"healthcheck"}, env(map[string]string{"ADDR": started.Address}), io.Discard, &stderr)
		return code, stderr.String()
	}
	if code, text := health(); code != 0 {
		t.Errorf("the health check of a running relay failed: %s", text)
	}
	stop()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("got exit code %d", code)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the relay did not stop")
	}
	if code, text := health(); code != 1 || text != "the relay does not answer\n" {
		t.Errorf("the health check of a stopped relay returned %d %q", code, text)
	}
}
