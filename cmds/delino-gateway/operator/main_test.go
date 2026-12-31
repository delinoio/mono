// SPDX-License-Identifier: Apache-2.0

package operator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func command(t *testing.T, input string, bootstrap bootstrapFunc, args ...string) (string, error) {
	t.Helper()
	o, err := parse(args)
	if err != nil {
		return "", err
	}
	var out bytes.Buffer
	err = run(t.Context(), o, strings.NewReader(input), &out, bootstrap)
	return out.String(), err
}

func TestLocalBootstrap(t *testing.T) {
	t.Setenv("DELINO_GATEWAY_PASSWORD", "")
	t.Setenv("DELINO_GATEWAY_URL", "invalid")
	calls := 0
	bootstrap := func(_ context.Context, email, password string) (any, error) {
		calls++
		if email != "owner@example.org" || password != " preserve spaces " {
			t.Fatal("unexpected bootstrap input")
		}
		if calls > 1 {
			return nil, errors.New("private installation state")
		}
		return map[string]string{"Token": "session", "Workspace": "ws"}, nil
	}
	output, err := command(t, " preserve spaces \r\n", bootstrap, "bootstrap", "owner@example.org", "--json")
	if err != nil || output != "{\"Token\":\"session\",\"Workspace\":\"ws\"}\n" {
		t.Fatalf("output %q, error %v", output, err)
	}
	t.Setenv("DELINO_GATEWAY_PASSWORD", " preserve spaces ")
	output, err = command(t, "", bootstrap, "bootstrap", "owner@example.org")
	if calls != 2 || output != "" || err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal("bootstrap failure was not sanitized")
	}
}

func TestConnectRPC(t *testing.T) {
	t.Setenv("DELINO_GATEWAY_WORKSPACE", "default")
	t.Setenv("DELINO_GATEWAY_PASSWORD", "test-password")
	t.Setenv("DELINO_GATEWAY_TOKEN", "service-token")
	tests := []struct {
		action, workspace, auth, input, result, expected string
		args                                             []string
	}{
		{"login", "default", "", `{"Email":"user@example.org","Password":"test-password"}`, `{"Token":"session","Workspace":"ws"}`, "Request ID: req-1\nToken: session\nWorkspace: ws\n", []string{"login", "user@example.org"}},
		{"policy.set", "ws", "Bearer service-token", `{"Limits":{"Budget":9007199254740993}}`, `{"Budget":9007199254740993}`, "{\"Budget\":9007199254740993}\n", []string{"--json", "rpc", "policy.set", "--input", "-", "--workspace", "ws"}},
		{"request.list", "default", "Bearer service-token", "{}", "[]", "Request ID: req-1\nNo results.\n", []string{"rpc", "request.list"}},
	}
	for _, tt := range tests {
		t.Run(tt.action, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/gateway/delino.gateway.v1.ManagementService/Execute" || r.Header.Get("Connect-Protocol-Version") != "1" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Authorization") != tt.auth {
					t.Error("unexpected Connect headers or endpoint")
				}
				var msg map[string]string
				if json.NewDecoder(r.Body).Decode(&msg) != nil || msg["action"] != tt.action || msg["workspace"] != tt.workspace || msg["inputJson"] != tt.input {
					t.Error("unexpected management input")
				}
				json.NewEncoder(w).Encode(map[string]string{"resultJson": tt.result, "requestId": "req-1"})
			}))
			defer server.Close()
			t.Setenv("DELINO_GATEWAY_URL", server.URL+"/gateway/")
			output, err := command(t, tt.input, nil, tt.args...)
			if err != nil || output != tt.expected {
				t.Fatalf("output %q, error %v", output, err)
			}
		})
	}
}

func TestDeniedActionDoesNotExposeInput(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Request-ID", "req-2")
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`{"code":"permission_denied","message":"private input"}`))
	}))
	defer server.Close()
	output, err := command(t, "", nil, "rpc", "key.issue", "--url", server.URL)
	var failure *rpcFailure
	if output != "" || !errors.As(err, &failure) || failure.code != "permission_denied" || failure.requestID != "req-2" || strings.Contains(failure.Error(), "private") {
		t.Fatalf("invalid denied response: %q %v", output, err)
	}
}

func TestRejectRedirectAndInvalidResult(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusOK} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != executePath {
				t.Error("followed redirect")
			}
			w.Header().Set("Location", "/unexpected")
			w.WriteHeader(status)
			w.Write([]byte(`{"resultJson":"secret"}`))
		}))
		output, err := command(t, "", nil, "rpc", "key.issue", "--url", server.URL)
		server.Close()
		if output != "" || err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("expected safe error")
		}
	}
}

func TestSafeInputs(t *testing.T) {
	t.Setenv("DELINO_GATEWAY_PASSWORD", "")
	for _, raw := range []string{"http://example.org", "https://name:password@example.org", "http://127.0.0.1.example.org", "https://example.org?token=secret", "file:///tmp", "https://#fragment"} {
		if _, err := endpoint(raw); err == nil {
			t.Error("accepted unsafe URL")
		}
	}
	for _, input := range []string{"", "{}{}", "[]", "null", "secret"} {
		if _, err := readInput("-", strings.NewReader(input)); err == nil {
			t.Error("accepted invalid JSON input")
		}
	}
	f, err := os.CreateTemp(t.TempDir(), "input")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString("{}"); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	if b, err := readInput(f.Name(), nil); err != nil || string(b) != "{}" {
		t.Error("expected input file")
	}
	for _, args := range [][]string{{"login", "somebody", "secret"}, {"login", "somebody", "--password", "secret"}, {"bootstrap", "somebody"}, {"rpc", "key.issue", "--input"}} {
		if _, err := command(t, "secret\nextra\n", nil, args...); err == nil || strings.Contains(err.Error(), "secret") {
			t.Error("accepted unsafe invocation or echoed input")
		}
	}
	var out bytes.Buffer
	if err := (options{}).display(&out, []byte(`{"\u001b[31m":"\n\r\u001b"}`)); err != nil || strings.ContainsAny(out.String(), "\x1b\r") {
		t.Error("unsafe terminal output")
	}
}

func TestTextResultsPreservePrecisionAndOrder(t *testing.T) {
	t.Parallel()
	var output bytes.Buffer
	err := (options{}).display(&output, []byte(`[{"Name":"A","Budget":9007199254740993},{"Name":"B"}]`))
	if err != nil || output.String() != "[1]\nBudget: 9007199254740993\nName: A\n[2]\nName: B\n" {
		t.Fatalf("display %q, err %v", output.String(), err)
	}
}

// Format characters are invisible or reorder text in a terminal. They must
// never reach text output from any depth of a server result.
func TestTextResultsEscapeNestedValues(t *testing.T) {
	t.Parallel()
	// The server can send these characters literally or as escapes, and it can
	// format a nested value over several lines.
	const hidden = "\u202e\u200b\u007f\u009b\u00a0\U000e0001"
	nested := "{\"a" + hidden + "\": [\"b" + hidden + "\",\n\t{\"c\": \"d\\u001b\"}]}"
	for name, data := range map[string]string{
		"object":      `{"Outer":` + nested + `}`,
		"list":        `[{"Outer":` + nested + `},["` + hidden + `"],"` + hidden + `"]`,
		"scalar":      `"` + hidden + `"`,
		"description": `{"Name":"a","Example":` + nested + `,"InputSchema":` + nested + `}`,
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			var err error
			if name == "description" {
				err = printAction(&out, []byte(data))
			} else {
				err = (options{}).display(&out, []byte(data))
			}
			if err != nil {
				t.Fatal(err)
			}
			if i := strings.IndexFunc(out.String(), func(r rune) bool { return r != '\n' && !strconv.IsPrint(r) }); i >= 0 {
				t.Fatalf("literal control or format character in %q", out.String())
			}
			for _, escape := range []string{`\u202e`, `\u200b`, `\u007f`, `\u009b`, `\u00a0`, `\udb40\udc01`} {
				if name != "scalar" && !strings.Contains(out.String(), escape) {
					t.Errorf("missing %s in %q", escape, out.String())
				}
			}
		})
	}
	// A nested value stays a JSON document with the same data.
	var out bytes.Buffer
	if err := (options{}).display(&out, []byte(`{"Outer":`+nested+`}`)); err != nil {
		t.Fatal(err)
	}
	var want, got any
	if err := json.Unmarshal([]byte(nested), &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(out.String(), "Outer: ")), &got); err != nil || !reflect.DeepEqual(want, got) {
		t.Fatalf("nested value %q, %v", out.String(), err)
	}
	// JSON mode keeps the data of the server.
	out.Reset()
	data := `{"Outer":` + nested + `}`
	if err := (options{json: true}).display(&out, []byte(data)); err != nil || out.String() != data+"\n" {
		t.Fatalf("JSON output %q, %v", out.String(), err)
	}
}

// Run the command's real entry point in a subprocess so exit status and
// separate output streams are tested without compiling a second binary.
func TestCLIProcess(t *testing.T) { //nolint:paralleltest // Not parallel: replaces os.Args.
	if os.Getenv("DELINO_GATEWAY_CLI_TEST_CHILD") == "1" {
		os.Args = []string{"delino-gateway", "rpc", "policy.get", "--json"}
		Main(version)
		os.Exit(0)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Request-ID", "req-3")
		if r.Header.Get("Authorization") != "Bearer allowed" {
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"code":"permission_denied","message":"private input"}`))
			return
		}
		w.Write([]byte(`{"resultJson":"{\"Budget\":100}","requestId":"req-3"}`))
	}))
	defer server.Close()
	for _, token := range []string{"allowed", "denied"} {
		executable, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), executable, "-test.run=^TestCLIProcess$")
		cmd.Env = []string{"DELINO_GATEWAY_CLI_TEST_CHILD=1", "DELINO_GATEWAY_URL=" + server.URL, "DELINO_GATEWAY_TOKEN=" + token, "TMPDIR=" + t.TempDir(), "GOCOVERDIR=" + t.TempDir()}
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err = cmd.Run()
		if token == "allowed" {
			if err != nil || stdout.String() != "{\"Budget\":100}\n" || stderr.Len() != 0 {
				t.Fatalf("unexpected allowed output %q %q %v", stdout.String(), stderr.String(), err)
			}
			continue
		}
		var denied map[string]any
		if err == nil || cmd.ProcessState.ExitCode() != 1 || stdout.Len() != 0 || json.Unmarshal(stderr.Bytes(), &denied) != nil || denied["code"] != "permission_denied" || denied["request_id"] != "req-3" || strings.Contains(stderr.String(), "private") {
			t.Fatalf("unexpected denied output %q %q %v", stdout.String(), stderr.String(), err)
		}
	}
}

func TestHelpAndInputDiagnostics(t *testing.T) {
	t.Parallel()
	// Cloud rejects a personal sign-in without the organization.
	output, err := command(t, "", nil, "help")
	if err != nil || !strings.Contains(output, "DELINO_GATEWAY_CLOUD_ORGANIZATION_ID") {
		t.Fatalf("help %q, error %v", output, err)
	}
	_, err = command(t, "", nil, "version", "--input", "-")
	if err == nil || err.Error() != "--input works only with rpc and cloud publish" {
		t.Fatalf("error %v", err)
	}
}

func TestSizeLimitFailures(t *testing.T) {
	t.Parallel()
	var refused *rpcFailure
	_, err := readInput("-", strings.NewReader(`{"A":"`+strings.Repeat("a", inputLimit)+`"}`))
	if !errors.As(err, &refused) || refused.code != "resource_exhausted" || !strings.Contains(err.Error(), "64 MiB") {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Request-ID", "large")
		_, _ = w.Write(bytes.Repeat([]byte(" "), responseLimit+1))
	}))
	defer server.Close()
	output, err := command(t, "", nil, "rpc", "backup.create", "--url", server.URL)
	if output != "" || !errors.As(err, &refused) || refused.code != "out_of_range" || refused.requestID != "large" || !strings.Contains(err.Error(), "64 MiB response limit") {
		t.Fatal(err)
	}
}
