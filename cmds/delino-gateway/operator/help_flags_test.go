// SPDX-License-Identifier: Apache-2.0

package operator

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// unreadInput fails the test when a command reads standard input.
type unreadInput struct{ t *testing.T }

func (r unreadInput) Read([]byte) (int, error) {
	r.t.Error("read standard input")
	return 0, errors.New("unexpected read")
}

func TestHelpAndVersionFlagsAfterCommand(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	t.Setenv("DELINO_GATEWAY_URL", server.URL)
	t.Setenv("DELINO_GATEWAY_TOKEN", "tok")
	t.Setenv("DELINO_GATEWAY_CLOUD_TOKEN", "cloud-token")
	t.Setenv("DELINO_GATEWAY_LOGTO_ENDPOINT", server.URL)
	t.Setenv("DELINO_GATEWAY_LOGTO_APP_ID", "native")
	// Keeps a regressed serve from reaching a configured installation.
	t.Setenv("DATABASE_URL", "")

	commands := [][]string{
		{"rpc"},
		{"rpc", "key.issue"},
		{"rpc", "key.issue", "--input", "-"},
		{"rpc", "--input", "missing-file"},
		{"actions"},
		{"actions", "alias.set"},
		{"setup"},
		{"setup", "codex", "--model", "coding", "--undo"},
		{"login"},
		{"login", "user@example.org"},
		{"bootstrap"},
		{"bootstrap", "owner@example.org"},
		{"init"},
		{"init", "directory", "--port", "8080"},
		{"serve"},
		{"version"},
		{"cloud"},
		{"cloud", "login"},
		{"cloud", "rpc"},
		{"cloud", "register"},
		{"cloud", "list", "--url", server.URL},
		{"cloud", "get"},
		{"cloud", "publish", "installation", "1", "--input", "-"},
		{"cloud", "rotate"},
		{"cloud", "revoke"},
	}
	flags := []struct{ flag, output string }{
		{"-h", help},
		{"--help", help},
		{"--version", "Version: " + version + "\n"},
	}
	for _, password := range []string{"", "private-password"} {
		t.Setenv("DELINO_GATEWAY_PASSWORD", password)
		for _, prefix := range commands {
			for _, tt := range flags {
				args := append(slices.Clone(prefix), tt.flag)
				o, err := parse(args)
				if err != nil {
					t.Fatalf("%v: %v", args, err)
				}
				calls := 0
				bootstrap := func(context.Context, string, string) (any, error) {
					calls++
					return nil, errors.New("unexpected bootstrap")
				}
				var out bytes.Buffer
				err = run(t.Context(), o, unreadInput{t}, &out, bootstrap)
				if err != nil || out.String() != tt.output || calls != 0 {
					t.Errorf("%v: output %q, error %v, bootstrap calls %d", args, out.String(), err, calls)
				}
			}
		}
	}
	if n := requests.Load(); n != 0 {
		t.Fatalf("sent %d requests", n)
	}
}

func TestHelpAndVersionFlagsKeepOtherInvocations(t *testing.T) {
	t.Parallel()
	versionOutput := "Version: " + version + "\n"
	for _, tt := range []struct {
		args   []string
		output string
	}{
		{nil, help},
		{[]string{"-h"}, help},
		{[]string{"--help"}, help},
		{[]string{"help"}, help},
		{[]string{"h"}, help},
		{[]string{"--version"}, versionOutput},
		{[]string{"version"}, versionOutput},
		{[]string{"--json", "rpc", "--version"}, "{\"Version\":\"" + version + "\"}\n"},
	} {
		output, err := command(t, "", nil, tt.args...)
		if err != nil || output != tt.output {
			t.Errorf("%v: output %q, error %v", tt.args, output, err)
		}
	}
	for _, tt := range []struct {
		args    []string
		message string
	}{
		{[]string{"rpc", "--unknown"}, "unknown option"},
		{[]string{"rpc", "--help", "--unknown"}, "unknown option"},
		{[]string{"--help", "rpc"}, "invalid command or argument count"},
	} {
		output, err := command(t, "", nil, tt.args...)
		if output != "" || err == nil || !strings.Contains(err.Error(), tt.message) {
			t.Errorf("%v: output %q, error %v", tt.args, output, err)
		}
	}
}
