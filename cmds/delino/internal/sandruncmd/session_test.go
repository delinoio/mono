// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// decodeRunningSessionID decodes the JSON output of a session create that
// waited for the session and returns its ID. It reports invalid JSON, a state
// other than running, and a dev_session_id that is missing, null, not a string
// or empty, instead of panicking on a type assertion.
func decodeRunningSessionID(stdout string) (string, error) {
	var session map[string]any
	if err := json.Unmarshal([]byte(stdout), &session); err != nil {
		return "", fmt.Errorf("decode session create output: %w", err)
	}
	if state := session["state"]; state != sandrunv1.RequestState_REQUEST_STATE_RUNNING.String() {
		return "", fmt.Errorf("session state = %v, want %s", state, sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	}
	id, ok := session["dev_session_id"].(string)
	if !ok || id == "" {
		return "", fmt.Errorf("dev_session_id = %#v, want a non-empty string", session["dev_session_id"])
	}
	return id, nil
}

func TestSessionListRejectsOutOfRangeAPIPort(t *testing.T) {
	t.Parallel()
	const invalidOrigin = "https://127.0.0.1:65536"
	const wantDiagnostic = "error: sandrun: invalid base URL: want a port between 0 and 65535\n"
	f := newFixture(t)
	f.env[EnvOrganization] = f.org
	f.env[EnvAPIKey] = f.srv.APIKey
	f.env[EnvAPIURL] = invalidOrigin

	attempts := 0
	f.httpClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		return nil, errors.New("unexpected HTTP request")
	})}
	r := f.run("", "session", "list")
	if r.code != ExitUsage || !strings.HasPrefix(r.stderr, wantDiagnostic) || strings.Contains(r.stderr, invalidOrigin) {
		t.Errorf("session list = exit %d, stderr %q, want exit %d and a sanitized port diagnostic", r.code, r.stderr, ExitUsage)
	}
	if attempts != 0 {
		t.Errorf("session list attempted %d HTTP requests, want none", attempts)
	}
}

func TestSessionWaitBoundUsageErrors(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.env[EnvOrganization] = f.org
	f.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected request: %s", r.URL.Path)
		return nil, errors.New("unexpected request")
	})}

	for _, command := range []struct{ name, arg, flag string }{
		{"create", "linux", "--wait"},
		{"wait", "session-id", "--timeout"},
	} {
		for _, value := range []string{"0", "0s", "0d", "", "soon"} {
			args := []string{"session", command.name, command.arg, command.flag + "=" + value}
			r := f.run("", args...)
			if r.code != ExitUsage || r.stdout != "" ||
				!strings.Contains(r.stderr, command.flag+":") || !strings.Contains(r.stderr, "duration") {
				t.Errorf("sandrun %v = %d, stdout %q, stderr %q, want usage error for %s", args, r.code, r.stdout, r.stderr, command.flag)
			}
		}
	}
}

func TestSessionCommands(t *testing.T) { //nolint:paralleltest // Not parallel: t.Setenv changes the process environment.
	if runtime.GOOS == "windows" {
		t.Skip("the fake guest runs POSIX sh commands")
	}
	f := newFixture(t)
	ws := filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	f.srv.AddDevSessionProfile(f.org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, ws)
	f.env[EnvAPIKey] = f.srv.APIKey
	f.env[EnvOrganization] = f.org

	r := f.ok("", "session", "profiles")
	if !strings.Contains(r.stdout, "linux") || !strings.Contains(r.stdout, ws) {
		t.Fatalf("profiles = %s", r.stdout)
	}
	f.srv.NewSessionState = sandrunv1.RequestState_REQUEST_STATE_QUEUED
	f.srv.PromoteAfterGets = 2
	r = f.ok("", "--output", "json", "session", "create", "linux", "--label", "ci", "--wait", "30s")
	id, err := decodeRunningSessionID(r.stdout)
	if err != nil {
		t.Fatalf("create --wait = %s: %v", r.stdout, err)
	}
	if r := f.run("", "session", "create", "missing"); r.code != ExitError || !strings.Contains(r.stderr, "not_found") {
		t.Fatalf("unknown profile = %d %s", r.code, r.stderr)
	}
	f.srv.PromoteAfterGets = 0
	r = f.ok("", "session", "list")
	if !strings.Contains(r.stdout, id) {
		t.Fatalf("list = %s", r.stdout)
	}

	// Exit status propagation.
	r = f.run("", "session", "exec", id, "--", "sh", "-c", "echo out; echo err >&2; exit 3")
	if r.code != 3 || r.stdout != "out\n" || r.stderr != "err\n" {
		t.Fatalf("exec = %d %q %q", r.code, r.stdout, r.stderr)
	}
	if r := f.run("", "session", "exec", "--env", "X=1", id, "sh", "-c",
		`test "$X" = 1 && test "$1" = --no-color`, "sh", "--no-color"); r.code != 0 {
		t.Fatalf("exec env and guest flag = %d %s", r.code, r.stderr)
	}
	if r := f.run("", "session", "exec", id, "--", "sh", "-c", "kill -TERM $$"); r.code != ExitSignalBase+15 {
		t.Fatalf("signal exit = %d", r.code)
	}
	if r := f.run("", "session", "exec", id, "--", "sandrun-no-such-program"); r.code != ExitCommandNotStart {
		t.Fatalf("missing program = %d %s", r.code, r.stderr)
	}
	if r := f.run("", "session", "exec", "--timeout", "100ms", id, "--", "sleep", "5"); r.code != ExitExecTimedOut {
		t.Fatalf("timeout = %d", r.code)
	}
	r = f.run("", "--output", "json", "session", "exec", id, "--", "sh", "-c", "echo hi; exit 7")
	lines := strings.Split(strings.TrimSpace(r.stdout), "\n")
	var last map[string]any
	_ = json.Unmarshal([]byte(lines[len(lines)-1]), &last)
	if r.code != 0 || last["event"] != "exited" || last["exit_code"] != float64(7) || !strings.Contains(r.stdout, `"data":"hi\n"`) {
		t.Fatalf("json exec = %d %s", r.code, r.stdout)
	}
	const splitUTF8 = `printf 'a\342\202'; sleep 0.5; printf '\254z'`
	r = f.ok("", "--output", "json", "session", "exec", id, "--", "sh", "-c", splitUTF8)
	var joined strings.Builder
	for _, event := range parseExecJSONLines(t, r.stdout) {
		if event.Event == "stdout" {
			joined.WriteString(event.Data)
		}
	}
	if joined.String() != "a€z" {
		t.Fatalf("JSON exec events = %s", r.stdout)
	}
	if r := f.ok("", "session", "exec", id, "--", "sh", "-c", splitUTF8); r.stdout != "a€z" {
		t.Fatalf("text exec stdout = %q", r.stdout)
	}

	// Sync and download.
	if _, err := exec.LookPath("git"); err == nil {
		repo := f.wd
		// Isolate the fixture repository from host Git configuration: a global
		// core.excludesFile, XDG ignore file or template info/exclude naming
		// hello.txt would otherwise drop the only file from the sync listing
		// (git ls-files --exclude-standard). t.Setenv makes the SDK subprocesses
		// inherit the isolation.
		t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
		t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
		unsetRepositoryLocalGitEnv(t)
		cmd := exec.Command("git", "-C", repo, "init", "-q", "--template=")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init: %s", out)
		}
		if err := os.WriteFile(filepath.Join(repo, "hello.txt"), []byte("hello"), 0o644); err != nil {
			t.Fatal(err)
		}
		// Force-add so the file is listed even if an ignore rule still names it.
		if out, err := exec.Command("git", "-C", repo, "add", "-f", "hello.txt").CombinedOutput(); err != nil {
			t.Fatalf("git add -f: %s", out)
		}
		r = f.ok("", "session", "sync", id)
		if !strings.Contains(r.stdout, "Uploaded 1") {
			t.Fatalf("sync = %s %s", r.stdout, r.stderr)
		}
		r = f.ok("", "--output", "json", "session", "sync", id, ".", "--force")
		if !strings.Contains(r.stdout, `"skipped":1`) {
			t.Fatalf("second sync = %s", r.stdout)
		}
		r = f.ok("", "session", "download", id, "hello.txt", "copy.txt")
		if b, err := os.ReadFile(filepath.Join(repo, "copy.txt")); err != nil || string(b) != "hello" {
			t.Fatalf("download = %s %v", r.stdout, err)
		}
	}
	if r := f.run("", "session", "download", id, "missing", "x"); r.code != ExitError || !strings.Contains(r.stderr, "not_found") {
		t.Fatalf("download missing = %d %s", r.code, r.stderr)
	}

	// A session that is not running rejects commands with exit status 1.
	f.srv.SetSessionState(id, sandrunv1.RequestState_REQUEST_STATE_STARTING)
	if r := f.run("", "session", "exec", id, "--", "true"); r.code != ExitError || !strings.Contains(r.stderr, "failed_precondition") {
		t.Fatalf("exec in a starting session = %d %s", r.code, r.stderr)
	}
	r = f.ok("", "--output", "json", "session", "delete", id)
	if !strings.Contains(r.stdout, "REQUEST_STATE_ENDED") {
		t.Fatalf("delete = %s", r.stdout)
	}
}

// TestSessionWaitTimeoutReportsQueuedState runs the wait on virtual time so the
// timeout expiring between two polls does not depend on loopback scheduling.
func TestSessionWaitTimeoutReportsQueuedState(t *testing.T) {
	t.Parallel()
	const getSession = sandrunv1connect.DevSessionServiceGetDevSessionProcedure
	f := newFixture(t)
	f.env[EnvOrganization] = f.org
	const id = "01990000-0000-7000-8000-000000000001"

	synctest.Test(t, func(t *testing.T) {
		polls := 0
		f.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != getSession {
				return nil, fmt.Errorf("unexpected request %s", r.URL.Path)
			}
			polls++
			body, err := proto.Marshal(&sandrunv1.GetDevSessionResponse{DevSession: &sandrunv1.DevSession{
				DevSessionId: id, State: sandrunv1.RequestState_REQUEST_STATE_QUEUED,
			}})
			if err != nil {
				return nil, err
			}
			return &http.Response{
				StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/proto"}},
				Body: io.NopCloser(bytes.NewReader(body)), Request: r,
			}, nil
		})}

		// The timeout is shorter than the default two-second polling interval,
		// so it expires while the wait sleeps after the first QUEUED reply.
		start := time.Now()
		r := f.run("", "session", "wait", id, "--timeout", "1s")
		if r.code != ExitError || r.stderr != "error: the dev session is still queued after 1s\n" {
			t.Fatalf("session wait = %d, stderr %q", r.code, r.stderr)
		}
		if !strings.Contains(r.stdout, "state: REQUEST_STATE_QUEUED") || !strings.Contains(r.stdout, "dev_session_id: "+id) {
			t.Fatalf("session wait stdout = %q, want the queued session", r.stdout)
		}
		if polls != 1 {
			t.Errorf("got %d polls, want 1", polls)
		}
		if got := time.Since(start); got != time.Second {
			t.Errorf("wait took %s of virtual time, want 1s", got)
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSessionCreateWaitFailures(t *testing.T) {
	t.Parallel()
	const getSession = sandrunv1connect.DevSessionServiceGetDevSessionProcedure
	const queued = sandrunv1.RequestState_REQUEST_STATE_QUEUED
	const starting = sandrunv1.RequestState_REQUEST_STATE_STARTING
	denied := connect.NewError(connect.CodePermissionDenied, errors.New("nope"))
	unavailable := make([]error, 50)
	for i := range unavailable {
		unavailable[i] = connect.NewError(connect.CodeUnavailable, errors.New("unavailable"))
	}

	for _, tc := range []struct {
		name     string
		wait     string
		faults   []error
		state    sandrunv1.RequestState
		cancel   bool
		stderr   string
		maxPolls int
	}{
		{name: "deadline before first read", wait: "300ms", faults: unavailable, state: queued, stderr: "error: the dev session is still queued after 300ms\n", maxPolls: 1},
		{name: "first poll fails", wait: "30s", faults: []error{denied}, state: queued, stderr: "error: permission_denied: nope\n", maxPolls: 1},
		{name: "later poll fails", wait: "30s", faults: []error{nil, denied}, state: starting, stderr: "error: permission_denied: nope\n", maxPolls: 2},
		{name: "parent canceled", wait: "30s", state: starting, cancel: true, stderr: "error: context canceled\n", maxPolls: 1},
	} {
		for _, format := range []string{"text", "json"} {
			t.Run(tc.name+"/"+format, func(t *testing.T) {
				t.Parallel()
				f := newFixture(t)
				f.env[EnvOrganization] = f.org
				f.srv.AddDevSessionProfile(f.org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, f.wd)
				f.srv.NewSessionState = queued
				f.srv.Fail(getSession, tc.faults...)

				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				// Return a different state from polling so the test can distinguish it from creation.
				if tc.state == starting {
					f.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
						if r.URL.Path == getSession {
							if f.srv.Calls(getSession) == 0 {
								session := f.srv.Sessions()[0]
								f.srv.SetSessionState(session.GetDevSessionId(), starting)
							} else if tc.cancel {
								// The SDK has received the first response when it starts the second poll.
								cancel()
								return nil, r.Context().Err()
							}
						}
						return http.DefaultTransport.RoundTrip(r)
					})}
				}

				r := f.runContext(ctx, "", "--output", format, "session", "create", "linux", "--wait", tc.wait)
				if r.code != ExitError || r.stderr != tc.stderr {
					t.Fatalf("create --wait = %d, stderr %q, want %d and %q", r.code, r.stderr, ExitError, tc.stderr)
				}
				sessions := f.srv.Sessions()
				if len(sessions) != 1 {
					t.Fatalf("created %d sessions, want one", len(sessions))
				}
				id := sessions[0].GetDevSessionId()
				if format == "json" {
					var session struct {
						ID    string `json:"dev_session_id"`
						State string `json:"state"`
					}
					if err := json.Unmarshal([]byte(r.stdout), &session); err != nil || session.ID != id || session.State != tc.state.String() {
						t.Fatalf("create --wait JSON = %q (%v), want %s in %s", r.stdout, err, id, tc.state)
					}
				} else if strings.Count(r.stdout, "dev_session_id: "+id+"\n") != 1 || !strings.Contains(r.stdout, "\nstate: "+tc.state.String()+"\n") {
					t.Fatalf("create --wait text = %q, want %s in %s", r.stdout, id, tc.state)
				}
				if got := f.srv.Calls(getSession); got > tc.maxPolls {
					t.Errorf("got %d polls, want at most %d", got, tc.maxPolls)
				}
				if got := f.srv.Calls(sandrunv1connect.DevSessionServiceDeleteDevSessionProcedure); got != 0 {
					t.Errorf("got %d deletes, want none", got)
				}
			})
		}
	}

	t.Run("explicit wait deadline before first read", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.env[EnvOrganization] = f.org
		f.srv.AddDevSessionProfile(f.org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, f.wd)
		f.srv.NewSessionState = queued
		f.ok("", "session", "create", "linux")
		id := f.srv.Sessions()[0].GetDevSessionId()
		f.srv.Fail(getSession, unavailable...)
		if r := f.run("", "session", "wait", id, "--timeout", "300ms"); r.code != ExitError || r.stdout != "" || r.stderr != "error: context deadline exceeded\n" {
			t.Fatalf("session wait = %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
		}
	})
}

// TestSessionPauseAndResume pauses and resumes a session, waits for it and shows
// the states of a pause.
func TestSessionPauseAndResume(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.srv.AddDevSessionProfile(f.org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
	f.env[EnvAPIKey] = f.srv.APIKey
	f.env[EnvOrganization] = f.org
	var created struct {
		ID string `json:"dev_session_id"`
	}
	if err := json.Unmarshal([]byte(f.ok("", "--output", "json", "session", "create", "linux").stdout), &created); err != nil {
		t.Fatal(err)
	}
	id := created.ID
	if r := f.ok("", "session", "pause", id); !strings.Contains(r.stdout, "PAUSING") {
		t.Fatalf("pause = %s", r.stdout)
	}
	if r := f.run("", "session", "resume", id); r.code != ExitError || !strings.Contains(r.stderr, "failed_precondition") {
		t.Fatalf("resume while PAUSING = %d %s", r.code, r.stderr)
	}
	if r := f.ok("", "session", "get", id); !strings.Contains(r.stdout, "PAUSED") || !strings.Contains(r.stdout, "paused_at") {
		t.Fatalf("get = %s", r.stdout)
	}
	if r := f.ok("", "session", "list"); !strings.Contains(r.stdout, id) || !strings.Contains(r.stdout, "paused") {
		t.Fatalf("list = %s", r.stdout)
	}
	if r := f.run("", "session", "exec", id, "--", "true"); r.code != ExitError || !strings.Contains(r.stderr, "failed_precondition") {
		t.Fatalf("exec while PAUSED = %d %s", r.code, r.stderr)
	}
	r := f.ok("", "session", "resume", id)
	if !strings.Contains(r.stdout, "RESUME_QUEUED") || !strings.Contains(r.stdout, "resume_queued_at") {
		t.Fatalf("resume = %s", r.stdout)
	}
	// The queue commands need a Logto token instead of a personal API key.
	delete(f.env, EnvAPIKey)
	if r := f.ok("", "status"); !strings.Contains(r.stdout, id) || !strings.Contains(r.stdout, "(1 queued)") {
		t.Fatalf("status = %s", r.stdout)
	}
	if r := f.ok("", "request", "list", "--state", "resume-queued"); !strings.Contains(r.stdout, id) {
		t.Fatalf("resume-queued requests = %s", r.stdout)
	}
	for _, state := range []string{"pausing", "paused", "resuming"} {
		if r := f.ok("", "request", "list", "--state", state); strings.Contains(r.stdout, id) {
			t.Fatalf("%s requests = %s", state, r.stdout)
		}
	}
	f.env[EnvAPIKey] = f.srv.APIKey
	if r := f.ok("", "session", "wait", id, "--timeout", "30s"); !strings.Contains(r.stdout, "RUNNING") {
		t.Fatalf("wait = %s", r.stdout)
	}
	// A profile without a maximum lifetime says so.
	if _, err := sandrunv1connect.NewRunnerProfileServiceClient(http.DefaultClient, f.srv.URL).CreateRunnerProfile(t.Context(), withToken(f.srv.AccessToken, &sandrunv1.CreateRunnerProfileRequest{
		OrganizationId: f.org, Profile: &sandrunv1.RunnerProfile{Name: "unlimited", WorkloadKind: sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION,
			GuestOs: sandrunv1.GuestOs_GUEST_OS_LINUX, IdleTtl: durationpb.New(time.Hour), MaxQueueWait: durationpb.New(time.Minute)},
	})); err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(f.ok("", "session", "profiles").stdout) {
		if strings.HasPrefix(line, "unlimited") && !slices.Equal(strings.Fields(line)[len(strings.Fields(line))-3:], []string{"1h0m0s", "none", "1m0s"}) {
			t.Errorf("profile line %q", line)
		}
	}
	for _, args := range [][]string{{"session", "pause"}, {"session", "resume", id, "extra"}} {
		if r := f.run("", args...); r.code != ExitUsage || !strings.Contains(r.stderr, "<session-id>") {
			t.Errorf("%v = %d %s", args, r.code, r.stderr)
		}
	}
}

func withToken[T any](token string, msg *T) *connect.Request[T] {
	req := connect.NewRequest(msg)
	req.Header().Set("Authorization", "Bearer "+token)
	return req
}

func TestSessionCreateRetry(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.srv.AddDevSessionProfile(f.org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
	f.env[EnvAPIKey] = f.srv.APIKey
	f.env[EnvOrganization] = f.org
	for range 2 {
		f.ok("", "session", "create", "linux", "--client-request-id", "0193a000-0000-7000-8000-000000000001")
	}
	if n := len(f.srv.Sessions()); n != 1 {
		t.Fatalf("got %d sessions", n)
	}
}
