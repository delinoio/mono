// SPDX-License-Identifier: Apache-2.0

package operator

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/delino-gateway/internal/connect"
	"github.com/delinoio/mono/cmds/delino-gateway/internal/login"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"google.golang.org/protobuf/proto"
)

func TestAccountListingAfterRefreshWriteFailure(t *testing.T) {
	for _, name := range []string{"cli", "mcp"} {
		t.Run(name, func(t *testing.T) {
			config := t.TempDir()
			t.Setenv("HOME", config)
			t.Setenv("XDG_CONFIG_HOME", config)
			t.Setenv("AppData", config)
			t.Setenv(login.StorageVariable, string(login.File))
			store, err := login.Open()
			if err != nil {
				t.Fatal(err)
			}
			var refreshes, actions atomic.Int32
			backup := store.Path() + ".old"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oidc/token" {
					if refreshes.Add(1) != 1 || r.FormValue("refresh_token") != "refresh-before" {
						t.Error("the command retried the spent refresh token")
						w.WriteHeader(http.StatusBadRequest)
						io.WriteString(w, `{"error":"invalid_grant"}`)
						return
					}
					// Temporarily obstruct the index replacement without changing the saved grant.
					if err := os.Rename(store.Path(), backup); err != nil {
						t.Error(err)
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					if err := os.Mkdir(store.Path(), 0o700); err != nil {
						t.Error(err)
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					io.WriteString(w, `{"access_token":"access-after","refresh_token":"refresh-after","expires_in":3600}`)
					return
				}
				var request struct{ Action string }
				if r.URL.Path != executePath || r.Header.Get("Authorization") != "Bearer access-after" || json.NewDecoder(r.Body).Decode(&request) != nil {
					t.Error("the command did not use the new access token for a management call")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				actions.Add(1)
				result := `[]`
				switch request.Action {
				case "identity.list":
					// Restore the obsolete index before the next lookup in the same operation.
					if err := os.Remove(store.Path()); err != nil {
						t.Error(err)
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					if err := os.Rename(backup, store.Path()); err != nil {
						t.Error(err)
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					result = `{"Workspaces":[{"ID":"fixture"}]}`
				case "account.usage":
					result = `{"Accounts":[]}`
				case "model.list", "alias.list", "provider.list":
				default:
					t.Error("unexpected management action during account listing")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				json.NewEncoder(w).Encode(map[string]string{"resultJson": result})
			}))
			t.Cleanup(server.Close)
			saved := login.Login{Kind: login.Cloud, URL: server.URL, Resource: cloudResource, LogtoEndpoint: server.URL, LogtoAppID: "fixture"}
			if _, err := store.Save(t.Context(), saved, login.Secret{Token: "access-before", RefreshToken: "refresh-before", ExpiresAt: time.Now().Add(-time.Minute)}); err != nil {
				t.Fatal(err)
			}
			var logs string
			if name == "cli" {
				var warning lockedBuffer
				previous := slog.Default()
				slog.SetDefault(slog.New(slog.NewTextHandler(&warning, nil)))
				defer slog.SetDefault(previous)
				out, err := command(t, "", nil, "account", "list", "--cloud", "--url", server.URL, "--json")
				if err != nil || out != "[]\n" {
					t.Fatalf("account list did not complete: %v", err)
				}
				logs = warning.String()
			} else {
				p := startMCP(t, nil, "--cloud", "--no-browser", "--url", server.URL)
				var out struct{ Accounts []json.RawMessage }
				p.call("list_accounts", nil, &out)
				logs = p.stderr.String()
			}
			if refreshes.Load() != 1 || actions.Load() != 5 {
				t.Fatalf("expected one refresh and five management calls, got %d and %d", refreshes.Load(), actions.Load())
			}
			if strings.Count(logs, "cloud login --save") != 1 || strings.Contains(logs, "access-") || strings.Contains(logs, "refresh-") {
				t.Error("expected one sign-in warning without credentials")
			}
		})
	}
}

func TestParseAccount(t *testing.T) {
	t.Parallel()
	good := []string{"connect", "opencode-go", "--name", "go-1", "--pool", "plans"}
	o, err := parseAccount(append(slices.Clone(good), "--tier", "2", "--plan", "Go", "--fee", "10", "--renews", "2030-01-15", "--own-account", "--cloud", "--local-form", "--test"))
	if err != nil || o.target != "opencode-go" || *o.tier != 2 || o.plan.Name != "Go" || o.plan.CycleStart.Day() != 15 || !o.own || !o.cloud || !o.test || o.source != sourceForm {
		t.Fatalf("%+v %v", o, err)
	}
	for _, args := range [][]string{
		{}, {"connect"}, good[:4], {"connect", "x", "--pool", "p"}, append(slices.Clone(good), "extra"),
		append(slices.Clone(good), "--batch"), append(slices.Clone(good), "--open", "--oauth"), append(slices.Clone(good), "--yes"),
		append(slices.Clone(good), "--no-callback"), append(slices.Clone(good), "--test-model", "m"), append(slices.Clone(good), "--tier", "x"),
		append(slices.Clone(good), "--renews", "soon"), append(slices.Clone(good), "--fee", "-1"), append(slices.Clone(good), "--key-expiration", "2-days"),
		append(slices.Clone(good), "--name"), {"list", "x"}, {"list", "--own-account"}, {"status", "a", "--pool", "p"}, {"reconnect"},
		{"reconnect", "a", "--batch"}, {"reconnect", "a", "--tier", "1"}, {"remove"}, {"remove", "a", "--test"}, {"status", "--test"}, {"list", "--test"}, {"other"},
	} {
		if _, err := parseAccount(args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
	// Only the OpenRouter sign-in applies the key options. parseAccount refuses
	// them with every other option that selects the key.
	for _, option := range [][]string{{"--key-limit", "5"}, {"--key-expiration", "30-days"}} {
		for _, command := range [][]string{{"connect", "openrouter", "--name", "a", "--pool", "p"}, {"reconnect", "a"}} {
			for _, source := range []keySource{sourceStdin, sourcePrompt, sourceForm} {
				args := append(slices.Clone(command), string(source))
				if _, err := parseAccount(args); err != nil {
					t.Fatal(args, err)
				}
				if _, err := parseAccount(append(args, option...)); err == nil || err.Error() != accountUsage {
					t.Errorf("%q %q: %v", args, option, err)
				}
			}
			for _, source := range [][]string{nil, {"--oauth"}} {
				o, err := parseAccount(slices.Concat(command, source, option))
				if err != nil || o.key == (connect.KeyOptions{}) {
					t.Errorf("%q %q %q: %+v %v", command, source, option, o.key, err)
				}
			}
		}
		// A batch connect has no name, so it is otherwise valid.
		batch := []string{"connect", "openrouter", "--pool", "p", "--batch"}
		if _, err := parseAccount(batch); err != nil {
			t.Fatal(err)
		}
		if _, err := parseAccount(append(batch, option...)); err == nil || err.Error() != accountUsage {
			t.Errorf("batch %q: %v", option, err)
		}
	}
	// The OpenRouter sign-in creates a key, so refuse a wrong account before it.
	for field, option := range map[string][]string{"/Name": {"--name", " x"}, "/Pool": {"--pool", vendorKey + "\n"}, "/Tier": {"--tier", "101"}} {
		for _, source := range []string{"--oauth", "--stdin"} {
			if _, err := parseAccount(append(slices.Clone(good), option[0], option[1], source)); err == nil || !strings.Contains(err.Error(), field+": ") || strings.Contains(err.Error(), vendorKey) {
				t.Errorf("%s %s: %v", source, field, err)
			}
		}
	}
	if _, err := parseAccount([]string{"connect", "opencode-go", "--pool", " x", "--batch"}); err == nil || !strings.Contains(err.Error(), "/Pool: ") {
		t.Fatal(err)
	}
	// A person can paste a key as an option. Do not repeat it.
	if _, err := parseAccount(append(slices.Clone(good), "--"+vendorKey)); err == nil || strings.Contains(err.Error(), vendorKey) {
		t.Fatal(err)
	}
}

func TestReadKey(t *testing.T) {
	read := func(in io.Reader, args accountOptions) (keyEntry, error) {
		return keyInput{args: args, in: in, notice: io.Discard, service: connect.Service{ID: "x"}}.read(t.Context())
	}
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("SSH_TTY", "/dev/pts/0")
	t.Setenv(providerKeyVariable, vendorKey)
	want, _ := connect.NewSecret(vendorKey)
	if e, err := read(strings.NewReader("ignored"), accountOptions{}); err != nil || e.key != want || e.own {
		t.Fatal(err)
	}
	t.Setenv(providerKeyVariable, "")
	if e, err := read(strings.NewReader(vendorKey+"\r\n"), accountOptions{own: true}); err != nil || e.key != want || !e.own {
		t.Fatal(err)
	}
	if _, err := read(strings.NewReader(vendorKey+"\n"+vendorKey), accountOptions{}); !errors.Is(err, connect.ErrKey) {
		t.Fatal(err)
	}
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if _, err := read(null, accountOptions{}); err == nil || !strings.Contains(err.Error(), "--local-form") {
		t.Fatal(err)
	}
	// An agent can leave its standard input open without data.
	silent, _, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	old := firstByteTimeout
	firstByteTimeout = 10 * time.Millisecond
	defer func() { firstByteTimeout = old }()
	if _, err := read(silent, accountOptions{}); err == nil || !strings.Contains(err.Error(), "--local-form") {
		t.Fatal(err)
	}
	for _, source := range []keySource{sourcePrompt, sourceOAuth, sourceStdin} {
		if _, err := read(null, accountOptions{source: source}); err == nil {
			t.Error("accepted", source)
		}
	}
}

// The automatic choice is known only when the command reads the key. Refuse the
// key options there for every way that cannot apply them.
func TestReadKeyOptions(t *testing.T) {
	limited := accountOptions{own: true, key: connect.KeyOptions{LimitUSD: "5"}, noBrowser: true}
	openRouter := keyInput{args: limited, service: connect.Service{ID: connect.OpenRouterService}, notice: io.Discard}
	replace, other := openRouter, openRouter
	replace.replace, other.service.ID = true, "x"
	refused := func(name, stdin string, input keyInput) {
		t.Helper()
		var notice bytes.Buffer
		input.in, input.notice = strings.NewReader(stdin), &notice
		if _, err := input.read(t.Context()); !errors.Is(err, errKeyOptions) || notice.Len() != 0 {
			t.Errorf("%s: %v %q", name, err, notice.String())
		}
	}
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_TTY", "")
	t.Setenv("DISPLAY", ":0")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv(providerKeyVariable, vendorKey)
	refused("environment", "", openRouter)
	t.Setenv(providerKeyVariable, "")
	refused("standard input", vendorKey+"\n", openRouter)
	// These two would open the local page.
	refused("reconnect", "", replace)
	refused("other service", "", other)

	// A new OpenRouter account without another way signs in.
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	var notice bytes.Buffer
	openRouter.in, openRouter.notice = strings.NewReader(""), &notice
	if _, err := openRouter.read(ctx); !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(notice.String(), "Open this page") {
		t.Errorf("sign-in: %v %q", err, notice.String())
	}

	// An SSH session has no browser on every system. macOS and Windows do not
	// read DISPLAY.
	t.Setenv("SSH_TTY", "/dev/pts/0")
	refused("no browser", "", openRouter)
}

// A program can leave the pipe open after the key. A signal then cancels the
// context and must end the command.
func TestCancelOpenInput(t *testing.T) { //nolint:paralleltest // Not parallel: t.Setenv changes the process environment.
	for _, source := range []keySource{sourceAuto, sourceStdin, sourceBatch} {
		in, out, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer in.Close()
		defer out.Close()
		if _, err := io.WriteString(out, "a="+vendorKey+"\n"); err != nil {
			t.Fatal(err)
		}
		t.Setenv(providerKeyVariable, "")
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		input := keyInput{args: accountOptions{own: true, source: source}, in: in, notice: io.Discard}
		done := make(chan error, 1)
		go func() {
			if source == sourceBatch {
				_, err := input.batch(ctx)
				done <- err
				return
			}
			_, err := input.read(ctx)
			done <- err
		}()
		select {
		case err := <-done:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("%q: %v", source, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%q ignored the cancellation", source)
		}
	}
}

func TestReadBatch(t *testing.T) {
	t.Parallel()
	batch := func(text string, own bool) ([]connect.Account, error) {
		return keyInput{args: accountOptions{own: own}, pool: "plans", in: strings.NewReader(text)}.batch(t.Context())
	}
	got, err := batch("# mine\n\ngo-1=sk=1\n{\"Name\":\"go-2\",\"Secret\":\"sk-2\",\"Tier\":3,\"Plan\":{\"Name\":\"Go\"}}\n", true)
	first, _ := connect.NewSecret("sk=1")
	if err != nil || len(got) != 2 || got[0].Name != "go-1" || got[0].Key != first || *got[1].Tier != 3 || got[1].Plan.Name != "Go" {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := batch("a=sk-1", false); err == nil || !strings.Contains(err.Error(), "--own-account") {
		t.Fatal(err)
	}
	for _, text := range []string{"", "a", "=" + vendorKey, "a=", "a=" + vendorKey + "\na=" + vendorKey, "a=" + vendorKey + "\n" + vendorKey, `{"Name":"a","Key":"` + vendorKey + `"}`, `{"Name":"a","Secret":"` + vendorKey + `"} x`, "x=y\nz",
		"a\xff=" + vendorKey, "{\"Name\":\"a\",\"Secret\":\"" + vendorKey + "\xff\"}", strings.Repeat("x", 65537) + "=" + vendorKey, "a=" + strings.Repeat("k", 65537)} {
		if _, err := batch(text, true); err == nil || strings.Contains(err.Error(), vendorKey) {
			t.Errorf("%q: %v", text, err)
		}
	}
	// A closing bracket after the object must not hide the rest of the line.
	object := `{"Name":"a","Secret":"` + vendorKey + `"}`
	for _, rest := range []string{"}", "]", `}{"Name":"b","Secret":"` + vendorKey + `"}`} {
		if _, err := batch(object+rest, true); err == nil || !strings.Contains(err.Error(), "line 1 ") || strings.Contains(err.Error(), vendorKey) {
			t.Errorf("%q: %v", rest, err)
		}
	}
	if got, err := batch(object+" \t\r\n", true); err != nil || len(got) != 1 || got[0].Name != "a" {
		t.Fatal(got, err)
	}
	// The error names the line and the field, but not the value.
	for field, value := range map[string]string{
		"/Name":                    `"Name":" b"`,
		"/Tier":                    `"Name":"b","Tier":101`,
		"/Plan/Name":               `"Name":"b","Plan":{"Name":"` + vendorKey + `\n"}`,
		"/Plan/FeeUSD":             `"Name":"b","Plan":{"FeeUSD":"-1"}`,
		"/Plan/CycleMonths":        `"Name":"b","Plan":{"CycleMonths":37}`,
		"/Plan/Windows/0/Kind":     `"Name":"b","Plan":{"Windows":[{"Kind":"` + vendorKey + `","Anchor":"rolling"}]}`,
		"/Plan/Windows/0/TimeZone": `"Name":"b","Plan":{"Windows":[{"Kind":"daily","Anchor":"calendar","TimeZone":"` + vendorKey + `"}]}`,
	} {
		_, err := batch("a="+vendorKey+"\n\n{"+value+`,"Secret":"`+vendorKey+`"}`, true)
		if err == nil || !strings.Contains(err.Error(), "line 3 ") || !strings.Contains(err.Error(), field+": ") || strings.Contains(err.Error(), vendorKey) {
			t.Errorf("%s: %v", field, err)
		}
	}
	lines := make([]string, maxBatch)
	for i := range lines {
		lines[i] = fmt.Sprintf("a-%d=%s", i, vendorKey)
	}
	if got, err := batch(strings.Join(lines, "\n"), true); err != nil || len(got) != maxBatch {
		t.Fatal(len(got), err)
	}
	if _, err := batch(strings.Join(append(lines, "b="+vendorKey), "\n"), true); err == nil {
		t.Fatal("accepted more accounts than a pool can have")
	}
}

func TestReadBatchRejectsGatewayCredential(t *testing.T) {
	t.Parallel()
	const credential = "dgh_dummy"
	input := keyInput{
		args: accountOptions{own: true},
		pool: "plans",
		in:   strings.NewReader("go-1=sk-example\ngo-2=" + credential + "\n"),
	}
	accounts, err := input.batch(t.Context())
	if accounts != nil || err == nil || !strings.Contains(err.Error(), "line 2 ") ||
		!strings.Contains(err.Error(), "Nothing was saved") || strings.Contains(err.Error(), credential) {
		t.Fatal("expected the whole batch to be rejected with a sanitized line error")
	}
}

// callerFunc is a gateway that a test controls.
type callerFunc func(ctx context.Context, action string) error

func (f callerFunc) Call(ctx context.Context, action string, _, _ any) error { return f(ctx, action) }

// An interrupt can arrive before, between or during the calls of a batch. Every
// account has a result in all cases, and the result says which were not sent.
func TestInterruptedBatch(t *testing.T) {
	t.Parallel()
	accounts := []connect.Account{{Name: "a"}, {Name: "b"}, {Name: "c"}}
	for _, tc := range []struct {
		name string
		// The interrupt arrives in this call, or before the batch when it is 0.
		call int
		// during is true when the interrupt ends the call, and false when the
		// gateway already answered.
		during        bool
		unknown       string
		notAttempted  []string
		summaryPrefix string
	}{
		{name: "not interrupted", call: -1},
		{name: "before the first call", notAttempted: []string{"a", "b", "c"}, summaryPrefix: "3 of 3"},
		{name: "between calls", call: 1, notAttempted: []string{"b", "c"}, summaryPrefix: "2 of 3"},
		{name: "during a call", call: 2, during: true, unknown: "b", notAttempted: []string{"c"}, summaryPrefix: "2 of 3"},
		{name: "during the last call", call: 3, during: true, unknown: "c", summaryPrefix: "1 of 3"},
		{name: "after the last call", call: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.call == 0 {
				cancel()
			}
			calls := 0
			k := &connect.Connector{Caller: callerFunc(func(ctx context.Context, _ string) error {
				if calls++; calls == tc.call {
					cancel()
					if tc.during {
						return ctx.Err()
					}
				}
				return nil
			})}
			results := k.ConnectBatch(ctx, connect.Service{ID: "x"}, "plans", accounts)
			if len(results) != len(accounts) {
				t.Fatalf("%+v", results)
			}
			var unknown string
			var notAttempted []string
			for i, r := range results {
				if r.Name != accounts[i].Name || r.Service != "x" || r.Pool != "plans" {
					t.Errorf("%+v", r)
				}
				switch {
				case r.Status == connect.Unverified:
				case r.Error.Refused():
					if r.Error.Code != "not_attempted" || len(r.NextSteps) != 0 || !strings.Contains(r.Failure(), "saved nothing") {
						t.Errorf("%+v %+v", r, r.Error)
					}
					notAttempted = append(notAttempted, r.Name)
				default:
					unknown += r.Name
				}
			}
			if unknown != tc.unknown || !slices.Equal(notAttempted, tc.notAttempted) {
				t.Errorf("unknown %q, not attempted %q", unknown, notAttempted)
			}
			var out bytes.Buffer
			err := options{}.printResults(&out, results, true)
			want := ""
			if tc.summaryPrefix != "" {
				want = "accounts that need attention: " + tc.summaryPrefix + ". See the result"
			}
			got := ""
			if err != nil {
				got = err.Error()
			}
			if got != want {
				t.Errorf("summary %q, want %q", got, want)
			}
			if strings.Count(out.String(), "Account: ") != len(accounts) || strings.Count(out.String(), "Not attempted") != len(tc.notAttempted) {
				t.Error(out.String())
			}
		})
	}
}

// accountRun runs the command in its own process, like an agent does.
func accountRun(t *testing.T, input string, args ...string) (string, string, error) {
	t.Helper()
	command := self(t.Context(), runAsCommand, []string{"DISPLAY=", "WAYLAND_DISPLAY=", "SSH_TTY=x"}, append([]string{"account"}, args...)...)
	command.Stdin = strings.NewReader(input)
	var out, notice bytes.Buffer
	command.Stdout, command.Stderr = &out, &notice
	err := command.Run()
	if strings.Contains(out.String()+notice.String(), vendorKey) || strings.Contains(strings.Join(command.Args, " "), vendorKey) {
		t.Error("the command disclosed the key")
	}
	return out.String(), notice.String(), err
}

func decodeResult(t *testing.T, out string) connect.Result {
	t.Helper()
	var r connect.Result
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err, out)
	}
	return r
}

func TestAccountOnInstallation(t *testing.T) {
	m := liveGateway(t, login.Installation)
	t.Setenv("HOME", t.TempDir())
	// A missing statement stops the command before the gateway gets the key.
	if _, notice, err := accountRun(t, vendorKey, "connect", "plain", "--name", "x", "--pool", "plans"); err == nil || !strings.Contains(notice, "not_found") {
		t.Fatal(notice)
	}
	if _, notice, err := accountRun(t, vendorKey, "connect", "opencode-go", "--name", "go-1", "--pool", "plans"); err == nil || !strings.Contains(notice, "--own-account") {
		t.Fatal(notice)
	}
	if out, _, err := accountRun(t, "", "list"); err != nil || !strings.Contains(out, "No accounts") {
		t.Fatal(out, err)
	}
	out, notice, err := accountRun(t, vendorKey, "connect", "opencode-go", "--name", "go-1", "--pool", "plans", "--own-account", "--no-check", "--plan", "Go", "--renews", "2030-01-15", "--json")
	r := decodeResult(t, out)
	if err != nil || r.Status != connect.Unverified || r.Replaced || len(r.Providers) != 2 || r.Overview == nil || r.Overview.Plan != "Go" || *r.Overview.FeeUSD != "10" {
		t.Fatal(out, notice, err)
	}
	batch := []string{"connect", "opencode-go", "--pool", "plans", "--batch", "--own-account", "--no-check", "--json"}
	attempt := func() (at time.Time) {
		var rows []struct {
			Name   string
			Status struct{ LastAttempt time.Time }
		}
		must(t, m, "credential.list", struct{}{}, &rows)
		for _, r := range rows {
			if r.Name == "go-1" {
				at = r.Status.LastAttempt
			}
		}
		return at
	}
	// A wrong line stops the batch before the key of an earlier line changes.
	before := attempt()
	out, notice, err = accountRun(t, "go-1="+vendorKey+"\n{\"Name\":\"go-2\",\"Secret\":\""+vendorKey+"\",\"Plan\":{\"FeeUSD\":\"-1\"}}\n", batch...)
	if err == nil || out != "" || !strings.Contains(notice, "line 2 of the accounts is not valid. /Plan/FeeUSD") || before.IsZero() || !attempt().Equal(before) {
		t.Fatal(out, notice, err)
	}
	// An account that only the gateway can refuse does not stop the others.
	must(t, m, "credential.set", map[string]any{"Name": "shared", "Provider": "opencode-go", "Secret": "sk-shared"}, nil)
	out, _, err = accountRun(t, "go-1="+vendorKey+"\n{\"Name\":\"shared\",\"Secret\":\""+vendorKey+"\"}\n{\"Name\":\"go-2\",\"Secret\":\""+vendorKey+"\",\"Tier\":2}\n", batch...)
	var results []connect.Result
	if json.Unmarshal([]byte(out), &results) != nil || err == nil || len(results) != 3 || !results[0].Replaced || results[1].Status != connect.Failed || results[1].Error.Field != "/Name" || results[2].Status != connect.Unverified {
		t.Fatal(out, err)
	}
	if out, _, err = accountRun(t, "", "list"); err != nil || !strings.Contains(out, "go-2") || !strings.Contains(out, "verify") && !strings.Contains(out, "route_alias") {
		t.Fatal(out, err)
	}

	// A provider that this test controls shows the check, the test request and
	// the end of a block.
	must(t, m, "provider.set", map[string]any{"Name": "vendor", "BaseURL": vendor(t), "RequiresKey": true, "Operations": []string{"/v1/chat/completions", "/v1/models"}}, nil)
	must(t, m, "credential.set", map[string]any{"Name": "mine", "Provider": "vendor", "Secret": "sk-wrong", "OwnAccount": true}, nil)
	must(t, m, "pool.set", map[string]any{"Name": "mine", "Members": []map[string]any{{"Key": "mine"}}}, nil)
	must(t, m, "model.set", map[string]any{"Provider": "vendor", "ID": vendorModel, "InputUSD": "0.000001", "OutputUSD": "0.000002", "Context": 8000}, nil)
	out, notice, err = accountRun(t, "sk-also-wrong", "reconnect", "mine", "--no-check", "--test", "--json")
	if r = decodeResult(t, out); err == nil || r.Status != connect.Rejected || r.CheckedBy != connect.ByTestRequest {
		t.Fatal(out, notice, err)
	}
	if out, _, err = accountRun(t, "", "status", "mine", "--json"); err != nil || !strings.Contains(out, `"Status":"reconnect_needed"`) {
		t.Fatal(out, err)
	}
	out, notice, err = accountRun(t, vendorKey, "reconnect", "mine", "--no-check", "--test", "--json")
	if r = decodeResult(t, out); err != nil || r.Status != connect.Connected || !r.Replaced || !strings.Contains(notice, "can cost money") {
		t.Fatal(out, notice, err)
	}
	var aliases []any
	var keys []struct{ RevokedAt *time.Time }
	must(t, m, "alias.list", struct{}{}, &aliases)
	must(t, m, "key.list", struct{}{}, &keys)
	if len(aliases) != 0 {
		t.Fatal("the test left an alias", aliases)
	}
	// The free check uses the model index that the scheduler reads.
	out, notice, err = accountRun(t, vendorKey, "reconnect", "mine", "--json")
	if r = decodeResult(t, out); err != nil || r.Status != connect.Connected || r.CheckedBy != connect.ByModelList {
		t.Fatal(out, notice, err)
	}
	if out, _, err = accountRun(t, "", "status", "mine"); err != nil || !strings.Contains(out, "Models: 1, for example "+vendorModel) || !strings.Contains(out, "alias.set") {
		t.Fatal(out, err)
	}
	if out, _, err = accountRun(t, "", "status", "mine", "--test", "--test-model", "missing", "--json"); err != nil || decodeResult(t, out).Status != connect.Unverified {
		t.Fatal(out, err)
	}
	if out, _, err = accountRun(t, "", "status", "mine", "--test", "--json"); err != nil || decodeResult(t, out).Status != connect.Connected {
		t.Fatal(out, err)
	}
	if _, notice, err = accountRun(t, "", "remove", "mine"); err == nil || !strings.Contains(notice, "--yes") {
		t.Fatal(notice)
	}
	if out, _, err = accountRun(t, "", "remove", "mine", "--yes"); err != nil || !strings.Contains(out, "still valid at the provider") {
		t.Fatal(out, err)
	}
	if _, _, err = accountRun(t, "", "status", "mine"); err == nil {
		t.Fatal("the account still exists")
	}
}

// An answer that fails after the change does not show a refusal.
func TestUnconfirmedAccountChange(t *testing.T) { //nolint:paralleltest // Not parallel: t.Setenv changes the process environment.
	for _, tc := range []struct {
		status    int
		body      string
		confirmed bool
	}{
		{503, `{"code":"unavailable"}`, false},
		{200, `{"resultJson":`, false},
		{500, `<html>`, false},
		{403, `{"code":"permission_denied"}`, true},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var in struct{ Action string }
			_ = json.NewDecoder(r.Body).Decode(&in)
			w.Header().Set("Content-Type", "application/json")
			answer := "[]"
			switch in.Action {
			case "credential.revoke":
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
				return
			case "account.usage":
				answer = `{"Accounts":[{"Key":"mine","Providers":["vendor"],"Pools":["plans"],"Status":"active","Details":{}}]}`
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"resultJson": answer})
		}))
		t.Setenv("DELINO_GATEWAY_URL", srv.URL)
		t.Setenv("DELINO_GATEWAY_TOKEN", "session")
		t.Setenv("DELINO_GATEWAY_WORKSPACE", "ws")
		t.Setenv("HOME", t.TempDir())
		_, notice, err := accountRun(t, "", "remove", "mine", "--yes")
		if err == nil || strings.Contains(notice, "The gateway refused credential.revoke") != tc.confirmed || strings.Contains(notice, "did not confirm credential.revoke") == tc.confirmed {
			t.Errorf("%d %s: %s", tc.status, tc.body, notice)
		}
		srv.Close()
	}
}

// A refused account command names the field next to the code, in the
// diagnostic and in the result of the account.
func TestAccountRefusalNamesField(t *testing.T) {
	field := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Action string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "req-7")
		if in.Action == "catalog.search" {
			_ = json.NewEncoder(w).Encode(map[string]string{"resultJson": `[{"ID":"vendor","BaseURL":"https://vendor.test/v1","RequiresKey":true}]`})
			return
		}
		detail, err := proto.Marshal(&v1.Failure{Code: "invalid_input", Message: "This pool is wrong.", Field: field, Hint: "Use another pool."})
		if err != nil {
			t.Error(err)
		}
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": "invalid_argument", "details": []map[string]string{{"type": "delino.gateway.v1.Failure", "value": base64.RawStdEncoding.EncodeToString(detail)}}})
	}))
	defer srv.Close()
	t.Setenv("DELINO_GATEWAY_URL", srv.URL)
	t.Setenv("DELINO_GATEWAY_TOKEN", "session")
	t.Setenv("DELINO_GATEWAY_WORKSPACE", "ws")
	t.Setenv("HOME", t.TempDir())
	// account.connect keeps its refusal in the result of the account. list
	// returns the refusal of account.usage itself.
	connectArgs := []string{"connect", "vendor", "--name", "mine", "--pool", "plans", "--own-account"}
	for _, field = range []string{"/Pool", ""} {
		for _, args := range [][]string{connectArgs, {"list"}} {
			out, notice, err := accountRun(t, vendorKey, args...)
			if err == nil || !strings.Contains(notice, "code=invalid_argument request_id=req-7") ||
				strings.Contains(notice, "field=") != (field != "") || field != "" && !strings.Contains(notice, "request_id=req-7 field=/Pool\n") {
				t.Errorf("%q %q: %q %v", field, args, notice, err)
			}
			if args[0] == "connect" && (!strings.Contains(out, "\nCode: invalid_argument\n") ||
				strings.Contains(out, "Field:") != (field != "") || field != "" && !strings.Contains(out, "\nField: /Pool\n")) {
				t.Errorf("%q result: %q", field, out)
			}
			_, notice, err = accountRun(t, vendorKey, append(slices.Clone(args), "--json")...)
			var diagnostic map[string]any
			if err == nil || json.Unmarshal([]byte(notice), &diagnostic) != nil || diagnostic["code"] != "invalid_argument" || diagnostic["request_id"] != "req-7" {
				t.Errorf("%q %q: %q %v", field, args, notice, err)
			}
			if got, ok := diagnostic["field"]; ok != (field != "") || ok && got != field {
				t.Errorf("%q %q: field %v", field, args, got)
			}
		}
	}
}

var (
	pagePattern  = regexp.MustCompile(`http://127\.0\.0\.1:\d+/\S+`)
	tokenPattern = regexp.MustCompile(`name="token" value="([^"]+)"`)
)

// fillForm acts as the browser of the person.
func fillForm(t *testing.T, address string, fields url.Values) (int, string) {
	t.Helper()
	res, err := http.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	match := tokenPattern.FindSubmatch(body)
	if match == nil {
		t.Fatal(string(body))
	}
	fields.Set("token", string(match[1]))
	u, _ := url.Parse(address)
	req, _ := http.NewRequest("POST", address, strings.NewReader(fields.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://"+u.Host)
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ = io.ReadAll(res.Body)
	return res.StatusCode, string(body)
}

func TestAccountOnCloudWithLocalForm(t *testing.T) {
	liveGateway(t, login.Cloud)
	t.Setenv("HOME", t.TempDir())
	command := self(t.Context(), runAsCommand, []string{"DISPLAY=", "WAYLAND_DISPLAY="}, "account", "connect", "opencode-go", "--name", "go-1", "--pool", "plans", "--cloud", "--url", os.Getenv("DELINO_GATEWAY_URL"), "--local-form", "--no-check", "--json")
	var out bytes.Buffer
	command.Stdout = &out
	notice, err := command.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	address, all := "", ""
	lines := bufio.NewScanner(notice)
	for address == "" && lines.Scan() {
		all += lines.Text()
		address = pagePattern.FindString(lines.Text())
	}
	if address == "" {
		t.Fatal(all)
	}
	status, body := fillForm(t, address, url.Values{"key": {vendorKey}, "own": {"yes"}})
	rest, _ := io.ReadAll(notice)
	if err := command.Wait(); err != nil {
		t.Fatal(err, string(rest))
	}
	r := decodeResult(t, out.String())
	if status != 200 || !strings.Contains(body, "The gateway saved the key") || r.Status != connect.Unverified || r.Overview == nil || !r.Overview.Mine {
		t.Fatal(status, body, out.String())
	}
	if strings.Contains(all+string(rest)+out.String()+body, vendorKey) {
		t.Fatal("disclosed the key")
	}
}

// Next steps and the Error line quote names, model IDs and failure messages.
// Each control or format character must appear as an escape, and none may be
// removed, or a command names another stored value.
func TestAccountTextEscapesNextStepsAndErrors(t *testing.T) {
	t.Parallel()
	const hidden = "a\tb\x1bc\u007fd\u009be\u00adf\u200bg\u202eh\ufeffi\U000e0001j"
	const shown = `a\u0009b\u001bc\u007fd\u009be\u00adf\u200bg\u202eh\ufeffi\udb40\udc01j`
	const plain = `printf '%s\n' '{"Name":"a b"}' | it'\''s é` + "\u00a0" + `\`
	steps := []connect.Step{
		{Code: connect.StepRoute, Text: "text " + hidden, Command: "command " + hidden},
		{Code: connect.StepVerify, Text: plain, Command: plain},
	}
	wantSteps := "Next steps:\n  route_alias: text " + shown + "\n    command " + shown + "\n  verify: " + plain + "\n    " + plain + "\n"
	failure := &connect.Problem{Code: "invalid_argument", Message: "bad " + hidden, Field: "/" + hidden, Hint: "use " + hidden}
	result := connect.Result{Name: "n", Status: connect.Failed, CheckedBy: connect.Unchecked, Error: failure, NextSteps: steps}
	for name, tc := range map[string]struct {
		want  string
		print func(io.Writer) error
	}{
		"status": {"Account: n\n" + wantSteps, func(w io.Writer) error {
			return printAccount(w, connect.Report{Overview: connect.Overview{Name: "n"}, NextSteps: steps})
		}},
		"result": {"Account: n\nResult: failed\nError: bad " + shown + " use " + shown + "\nCode: invalid_argument\nField: /" + shown + "\n" + wantSteps, func(w io.Writer) error {
			return printResult(w, result)
		}},
	} {
		var out bytes.Buffer
		if err := tc.print(&out); err != nil || out.String() != tc.want {
			t.Errorf("%s: got %q, want %q, %v", name, out.String(), tc.want, err)
		}
	}
	// A command with a JSON input keeps the stored model ID.
	var model string
	if err := json.Unmarshal([]byte(`"`+escapedText("gpt\u009b\U000e0001")+`"`), &model); err != nil || model != "gpt\u009b\U000e0001" {
		t.Errorf("model %q, %v", model, err)
	}
	// JSON output keeps the data of the result.
	var out bytes.Buffer
	if err := (options{json: true}).printResults(&out, []connect.Result{result}, false); err == nil {
		t.Error("a failed result must fail the command")
	}
	if got := decodeResult(t, out.String()); got.Error.Message != failure.Message || !slices.Equal(got.NextSteps, steps) {
		t.Errorf("%+v", got)
	}
}
