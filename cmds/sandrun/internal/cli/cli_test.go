// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/cmds/internal/credstore"
	"github.com/delinoio/mono/go/sandrun"
	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

type fixture struct {
	t          *testing.T
	srv        *sandruntest.Server
	org        string
	cfg        string
	env        map[string]string
	wd         string
	httpClient *http.Client
}

// newFixture starts a fake sandrun-api and stores Logto tokens that the fake
// accepts, so commands run without a Logto tenant.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	srv := sandruntest.New()
	t.Cleanup(srv.Close)
	org := srv.AddOrganization("acme").GetOrganizationId()
	cfg := t.TempDir()
	st := credstore.Store{Dir: cfg, Program: "sandrun"}
	if err := st.Save(&credstore.Credentials{
		LogtoEndpoint: "https://logto.example.com", AppID: "app", Resource: DefaultLogtoResource,
		RefreshToken: "refresh", AccessToken: srv.AccessToken, AccessTokenExpiry: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	return &fixture{t: t, srv: srv, org: org, cfg: cfg, wd: t.TempDir(), env: map[string]string{
		EnvAPIURL: srv.URL, EnvConfigDir: cfg, EnvNoColor: "1",
	}}
}

type result struct {
	code           int
	stdout, stderr string
}

type execJSONLine struct {
	Event string `json:"event"`
	// Offset is a pointer so the decoder records whether the field was present:
	// a numeric zero, an omitted field and a null must stay distinguishable.
	Offset        *int64         `json:"offset,omitempty"`
	Data          string         `json:"data,omitempty"`
	MissingStdout *execJSONRange `json:"missing_stdout,omitempty"`
	MissingStderr *execJSONRange `json:"missing_stderr,omitempty"`
}

// execOutputLine returns the expected stdout or stderr event, which always
// carries a numeric offset, including zero.
func execOutputLine(event string, offset int64, data string) execJSONLine {
	return execJSONLine{Event: event, Offset: &offset, Data: data}
}

type execJSONRange struct {
	From *int64 `json:"from"`
	To   *int64 `json:"to"`
}

// decodeExecJSONLines decodes JSON exec events and rejects a stdout or stderr
// event whose offset is omitted or null. Other events keep their own checks:
// the comparison against the expected lines requires them to carry no offset.
func decodeExecJSONLines(output string) ([]execJSONLine, error) {
	var got []execJSONLine
	for line := range strings.SplitSeq(strings.TrimSuffix(output, "\n"), "\n") {
		var event execJSONLine
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			return nil, fmt.Errorf("decode exec event %q: %w", line, err)
		}
		if (event.Event == sandrun.ExecEventStdout.String() || event.Event == sandrun.ExecEventStderr.String()) && event.Offset == nil {
			return nil, fmt.Errorf("exec %s event %q has no numeric offset", event.Event, line)
		}
		got = append(got, event)
	}
	return got, nil
}

func parseExecJSONLines(t *testing.T, output string) []execJSONLine {
	t.Helper()
	got, err := decodeExecJSONLines(output)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func checkExecJSONLines(t *testing.T, output string, want ...execJSONLine) {
	t.Helper()
	got := parseExecJSONLines(t, output)
	if !reflect.DeepEqual(got, want) {
		wantJSON, _ := json.Marshal(want)
		t.Fatalf("exec events:\n%s\nwant: %s", output, wantJSON)
	}
}

func TestExecJSONDecoderRequiresOutputOffset(t *testing.T) {
	const withOffset = `{"event":"stdout","exec_id":"exec","offset":0,"data":"a"}`
	got, err := decodeExecJSONLines(withOffset)
	if err != nil {
		t.Fatalf("numeric zero offset rejected: %v", err)
	}
	if want := []execJSONLine{execOutputLine("stdout", 0, "a")}; !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded %+v, want %+v", got, want)
	}
	for _, tc := range []struct{ name, line string }{
		{"omitted stdout", `{"event":"stdout","exec_id":"exec","data":"a"}`},
		{"null stdout", `{"event":"stdout","exec_id":"exec","offset":null,"data":"a"}`},
		{"omitted stderr", `{"event":"stderr","exec_id":"exec","data":"a"}`},
		{"null stderr", `{"event":"stderr","exec_id":"exec","offset":null,"data":"a"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := decodeExecJSONLines(tc.line); err == nil {
				t.Fatalf("decoder accepted %s", tc.line)
			}
		})
	}
	// Lines that differ only in the offset must not compare equal.
	omitted, err := json.Marshal(map[string]any{"event": "started", "exec_id": "exec"})
	if err != nil {
		t.Fatal(err)
	}
	got, err = decodeExecJSONLines(string(omitted))
	if err != nil || len(got) != 1 || got[0].Offset != nil {
		t.Fatalf("non-output event decoded as %+v, err %v", got, err)
	}
	if reflect.DeepEqual(got[0], execJSONLine{Event: "started", Offset: new(int64(0))}) {
		t.Fatal("an omitted offset compares equal to a zero offset")
	}
}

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

func TestDecodeRunningSessionID(t *testing.T) {
	const running = `"state":"REQUEST_STATE_RUNNING"`
	id, err := decodeRunningSessionID(`{` + running + `,"dev_session_id":"dev-1"}`)
	if err != nil || id != "dev-1" {
		t.Fatalf("valid output decoded as %q, err %v", id, err)
	}
	for _, tc := range []struct{ name, stdout string }{
		{"invalid JSON", `{`},
		{"not an object", `[]`},
		{"missing state", `{"dev_session_id":"dev-1"}`},
		{"queued state", `{"state":"REQUEST_STATE_QUEUED","dev_session_id":"dev-1"}`},
		{"missing id", `{` + running + `}`},
		{"null id", `{` + running + `,"dev_session_id":null}`},
		{"numeric id", `{` + running + `,"dev_session_id":42}`},
		{"empty id", `{` + running + `,"dev_session_id":""}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if id, err := decodeRunningSessionID(tc.stdout); err == nil {
				t.Fatalf("decoder accepted %s as %q", tc.stdout, id)
			}
		})
	}
}

func TestExecJSONDecodesUTF8AcrossChunks(t *testing.T) {
	stdout, stderr := sandrun.ExecEventStdout, sandrun.ExecEventStderr
	var output bytes.Buffer
	w := execWriter{a: &app{fmt: FormatJSON, env: Env{Stdout: &output}}}
	for _, ev := range []sandrun.ExecEvent{
		{Kind: stdout, Offset: 0, Data: []byte("h\xc3")},
		{Kind: stderr, Offset: 0, Data: []byte("\xe2")},
		{Kind: stdout, Offset: 2, Data: []byte("\xa9 \xe2\x82")},
		{Kind: stderr, Offset: 1, Data: []byte("\x82\xac")},
		{Kind: stdout, Offset: 6, Data: []byte("\xac")},
		{Kind: stdout, Offset: 7, Data: []byte("\xffa\xe2\x82")},
		{Kind: stderr, Offset: 3, Data: []byte("\xc3")},
		{Kind: sandrun.ExecEventOutputTruncated, MissingStdout: sandrun.ByteRange{From: 11, To: 13}},
		{Kind: stderr, Offset: 4, Data: []byte("\xa9")},
		{Kind: stdout, Offset: 13, Data: []byte("\xacz\xf0")},
		{Kind: stdout, Offset: 17, Data: []byte("b")},
	} {
		ev.ExecID = "exec"
		if err := w.event(ev); err != nil {
			t.Fatal(err)
		}
	}
	checkExecJSONLines(t, output.String(),
		execOutputLine("stdout", 0, "h"),
		execOutputLine("stdout", 1, "é "),
		execOutputLine("stderr", 0, "€"),
		execOutputLine("stdout", 4, "€"),
		execOutputLine("stdout", 7, "�a"),
		execOutputLine("stdout", 9, "�"),
		execJSONLine{
			Event:         "output_truncated",
			MissingStdout: &execJSONRange{From: new(int64(11)), To: new(int64(13))},
			MissingStderr: &execJSONRange{From: new(int64(0)), To: new(int64(0))},
		},
		execOutputLine("stderr", 3, "é"),
		execOutputLine("stdout", 13, "�z"),
		execOutputLine("stdout", 15, "�"),
		execOutputLine("stdout", 17, "b"),
	)
}

func TestExecJSONGroupsMalformedUTF8AcrossChunks(t *testing.T) {
	for _, kind := range []sandrun.ExecEventKind{sandrun.ExecEventStdout, sandrun.ExecEventStderr} {
		for _, tc := range []struct {
			name    string
			chunks  []string
			offsets []int64
			texts   []string
		}{
			{"one chunk", []string{"\xff\xfez"}, []int64{0}, []string{"�z"}},
			{"split run", []string{"\xff", "\xfez"}, []int64{0, 2}, []string{"�", "z"}},
			{"no new text", []string{"\xff", "\xfe", "z"}, []int64{0, 2}, []string{"�", "z"}},
			{"literal replacement", []string{"\xff\xef", "\xbf", "\xbd", "\xfe"}, []int64{0, 1, 4}, []string{"�", "�", "�"}},
			{"invalidated prefix", []string{"\xff\xe2", "\x82", "z"}, []int64{0, 3}, []string{"�", "z"}},
		} {
			t.Run(kind.String()+"/"+tc.name, func(t *testing.T) {
				var output bytes.Buffer
				w := execWriter{a: &app{fmt: FormatJSON, env: Env{Stdout: &output}}}
				var offset int64
				for _, chunk := range tc.chunks {
					if err := w.event(sandrun.ExecEvent{Kind: kind, Offset: offset, Data: []byte(chunk)}); err != nil {
						t.Fatal(err)
					}
					offset += int64(len(chunk))
				}
				var want []execJSONLine
				for i, data := range tc.texts {
					want = append(want, execOutputLine(kind.String(), tc.offsets[i], data))
				}
				checkExecJSONLines(t, output.String(), want...)
			})
		}
	}
}

func TestExecJSONMalformedUTF8ResetsOnlyAffectedStream(t *testing.T) {
	stdout, stderr := sandrun.ExecEventStdout, sandrun.ExecEventStderr
	var output bytes.Buffer
	w := execWriter{a: &app{fmt: FormatJSON, env: Env{Stdout: &output}}}
	for _, ev := range []sandrun.ExecEvent{
		{Kind: stdout, Offset: 0, Data: []byte("\xff")},
		{Kind: stderr, Offset: 0, Data: []byte("\xff")},
		{Kind: stdout, Offset: 1, Data: []byte("\xfe")},
		{Kind: sandrun.ExecEventOutputTruncated, MissingStdout: sandrun.ByteRange{From: 2, To: 4}},
		{Kind: stdout, Offset: 4, Data: []byte("\xfe")},
		{Kind: stderr, Offset: 1, Data: []byte("\xfez")},
		{Kind: stdout, Offset: 6, Data: []byte("\xfe")},
	} {
		if err := w.event(ev); err != nil {
			t.Fatal(err)
		}
		if ev.Kind == sandrun.ExecEventOutputTruncated && (w.stdout.invalidRun || !w.stderr.invalidRun) {
			t.Fatal("truncation must reset the malformed run for stdout only")
		}
	}
	checkExecJSONLines(t, output.String(),
		execOutputLine("stdout", 0, "�"),
		execOutputLine("stderr", 0, "�"),
		execJSONLine{
			Event:         "output_truncated",
			MissingStdout: &execJSONRange{From: new(int64(2)), To: new(int64(4))},
			MissingStderr: &execJSONRange{From: new(int64(0)), To: new(int64(0))},
		},
		execOutputLine("stdout", 4, "�"),
		execOutputLine("stderr", 2, "z"),
		execOutputLine("stdout", 6, "�"),
	)
}

func TestExecJSONWritesDistinctTruncationRanges(t *testing.T) {
	var output bytes.Buffer
	w := execWriter{a: &app{fmt: FormatJSON, env: Env{Stdout: &output}}}
	if err := w.event(sandrun.ExecEvent{
		Kind:          sandrun.ExecEventOutputTruncated,
		ExecID:        "exec",
		MissingStdout: sandrun.ByteRange{From: 11, To: 13},
		MissingStderr: sandrun.ByteRange{From: 21, To: 24},
	}); err != nil {
		t.Fatal(err)
	}
	checkExecJSONLines(t, output.String(), execJSONLine{
		Event:         "output_truncated",
		MissingStdout: &execJSONRange{From: new(int64(11)), To: new(int64(13))},
		MissingStderr: &execJSONRange{From: new(int64(21)), To: new(int64(24))},
	})
}

func TestExecJSONFlushesUTF8BeforeResult(t *testing.T) {
	for _, tc := range []struct {
		event string
		err   error
	}{
		{event: "exited"},
		{event: "stream_error", err: &sandrun.ExecStreamError{
			ExecID: "exec", StdoutOffset: 3, StderrOffset: 2, Err: errors.New("stream broke"),
		}},
	} {
		t.Run(tc.event, func(t *testing.T) {
			var output bytes.Buffer
			a := &app{fmt: FormatJSON, env: Env{Stdout: &output}, logger: slog.Default()}
			w := execWriter{a: a}
			for _, ev := range []sandrun.ExecEvent{
				{Kind: sandrun.ExecEventStdout, ExecID: "exec", Data: []byte("\xff\xe2\x82")},
				{Kind: sandrun.ExecEventStderr, ExecID: "exec", Data: []byte("x\xe2")},
			} {
				if err := w.event(ev); err != nil {
					t.Fatal(err)
				}
			}
			res := &sandrun.ExecResult{Kind: sandrun.ExecResultExited, ExecID: "exec", StdoutOffset: 3, StderrOffset: 2}
			err := a.finishExec(context.Background(), "session", &w, res, tc.err)
			if tc.err != nil {
				var exit *exitError
				if !errors.As(err, &exit) || exit.code != ExitDataPath {
					t.Fatalf("finishExec = %v, want exit %d", err, ExitDataPath)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			checkExecJSONLines(t, output.String(),
				execOutputLine("stdout", 0, "�"),
				execOutputLine("stderr", 0, "x"),
				execOutputLine("stdout", 1, "�"),
				execOutputLine("stderr", 1, "�"),
				execJSONLine{Event: tc.event},
			)
		})
	}
}

type failingExecOutput struct {
	bytes.Buffer
	err    error
	failAt int
	writes int
}

func (w *failingExecOutput) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == w.failAt {
		return 0, w.err
	}
	return w.Buffer.Write(p)
}

func TestSessionExecAndAttachGuestExitTwo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake guest runs POSIX sh commands")
	}
	f := newFixture(t)
	f.srv.AddDevSessionProfile(f.org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, f.wd)
	f.env[EnvAPIKey] = f.srv.APIKey
	f.env[EnvOrganization] = f.org
	var session struct {
		ID string `json:"dev_session_id"`
	}
	if err := json.Unmarshal([]byte(f.ok("", "--output", "json", "session", "create", "linux").stdout), &session); err != nil {
		t.Fatal(err)
	}

	const command = "printf 'out\\000\\377'; printf 'err\\377\\000' >&2; exit 2"
	want := result{code: 2, stdout: "out\x00\xff", stderr: "err\xff\x00"}
	if got := f.run("", "session", "exec", session.ID, "--", "sh", "-c", command); got != want {
		t.Errorf("exec = %#v, want %#v", got, want)
	}
	requests := f.srv.ExecRequests()
	if len(requests) != 1 {
		t.Fatalf("got %d exec requests, want 1", len(requests))
	}
	if got := f.run("", "session", "attach", session.ID, requests[0].GetExecId()); got != want {
		t.Errorf("attach = %#v, want %#v", got, want)
	}

	got := f.run("", "session", "exec", session.ID)
	if got.code != ExitUsage || got.stdout != "" || !strings.HasSuffix(got.stderr, "\nRun 'sandrun help' for usage.\n") {
		t.Errorf("invalid invocation = %#v, want exit 2 and usage diagnostics on stderr", got)
	}
}

func TestSessionExecAndAttachOutputWriteFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake guest runs POSIX sh commands")
	}
	f := newFixture(t)
	f.srv.AddDevSessionProfile(f.org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, f.wd)
	f.env[EnvAPIKey] = f.srv.APIKey
	f.env[EnvOrganization] = f.org
	var session struct {
		ID string `json:"dev_session_id"`
	}
	if err := json.Unmarshal([]byte(f.ok("", "--output", "json", "session", "create", "linux").stdout), &session); err != nil {
		t.Fatal(err)
	}

	for _, command := range []string{"exec", "attach"} {
		for _, tc := range []struct {
			name, format string
			failStderr   bool
		}{
			{name: "stdout", format: "text"},
			{name: "stderr", format: "text", failStderr: true},
			{name: "json", format: "json"},
		} {
			t.Run(command+"/"+tc.name, func(t *testing.T) {
				execArgs := []string{"session", "exec", session.ID, "--", "sh", "-c", "printf out; printf err >&2"}
				args := execArgs
				if command == "attach" {
					f := *f
					f.t = t
					f.ok("", execArgs...)
					requests := f.srv.ExecRequests()
					args = []string{"session", "attach", session.ID, requests[len(requests)-1].GetExecId()}
				}

				var stdout, stderr failingExecOutput
				failed := &stdout
				failAt := 1
				if tc.failStderr {
					failed = &stderr
				}
				if tc.format == "json" && command == "exec" {
					failAt = 2 // The first line reports the start event.
				}
				failed.failAt = failAt
				failed.err = errors.New("local output write failed")
				code := Run(t.Context(), Env{
					Args:      append([]string{"--output", tc.format}, args...),
					Stdout:    &stdout,
					Stderr:    &stderr,
					LookupEnv: func(k string) (string, bool) { v, ok := f.env[k]; return v, ok },
				})
				if code != ExitError || !strings.HasSuffix(stderr.String(), "error: local output write failed\n") {
					t.Errorf("exit = %d, stderr = %q, want exit 1 and the write error", code, stderr.String())
				}
				if failed.writes < failAt || strings.Contains(stdout.String(), `"event":"stream_error"`) {
					t.Errorf("writes to failing output = %d, stdout = %q", failed.writes, stdout.String())
				}
			})
		}
	}
}

type interruptExecOutput struct {
	bytes.Buffer
	cancel context.CancelFunc
}

func (w *interruptExecOutput) Write(p []byte) (int, error) {
	n, err := w.Buffer.Write(p)
	if bytes.Contains(w.Bytes(), []byte(`"event":"stdout"`)) && bytes.Contains(w.Bytes(), []byte(`"event":"stderr"`)) {
		w.cancel()
	}
	return n, err
}

func TestSessionExecJSONResumesBufferedUTF8(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake guest runs POSIX sh commands")
	}
	f := newFixture(t)
	f.srv.AddDevSessionProfile(f.org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, f.wd)
	f.env[EnvAPIKey] = f.srv.APIKey
	f.env[EnvOrganization] = f.org
	var session struct {
		ID string `json:"dev_session_id"`
	}
	if err := json.Unmarshal([]byte(f.ok("", "--output", "json", "session", "create", "linux").stdout), &session); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stdout := &interruptExecOutput{cancel: cancel}
	var stderr bytes.Buffer
	// Wait for a local file so the continuation cannot reach the first CLI call.
	const command = `printf 'a\342\202'; printf 'ok' >&2; while [ ! -f resume ]; do sleep 0.1; done; printf '\254'`
	code := Run(ctx, Env{
		Args:      []string{"--output", "json", "session", "exec", session.ID, "--", "sh", "-c", command},
		Stdout:    stdout,
		Stderr:    &stderr,
		LookupEnv: func(k string) (string, bool) { v, ok := f.env[k]; return v, ok },
	})
	if code != ExitInterrupted {
		t.Fatalf("interrupted exec = %d %s", code, stderr.String())
	}
	// The two guest pipes can become readable in either order.
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("interrupted exec events = %s", stdout.String())
	}
	if strings.Contains(lines[1], `"event":"stdout"`) {
		lines[1], lines[2] = lines[2], lines[1]
	}
	checkExecJSONLines(t, strings.Join(lines, "\n"),
		execJSONLine{Event: "started"},
		execOutputLine("stderr", 0, "ok"),
		execOutputLine("stdout", 0, "a"),
	)
	const detached = "interrupted. Detached from the output stream after the command started. Continue with: sandrun "
	_, hint, ok := strings.Cut(stderr.String(), detached)
	if !ok || !strings.HasSuffix(strings.TrimSpace(hint), "--stdout-offset 1 --stderr-offset 2") {
		t.Fatalf("attach hint = %s", stderr.String())
	}
	if err := os.WriteFile(filepath.Join(f.wd, "resume"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	attached := f.ok("", strings.Fields(hint)...)
	checkExecJSONLines(t, attached.stdout,
		execOutputLine("stdout", 1, "€"),
		execJSONLine{Event: "exited"},
	)
}

func TestExecAttachAfterUnconfirmedStart(t *testing.T) {
	for _, tc := range []struct {
		name     string
		retained bool
	}{
		{name: "no admission"},
		{name: "retained terminal result", retained: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			f := &unconfirmedExecFixture{
				cancel: cancel, retained: tc.retained,
				requested: make(chan string, 1),
				attached:  make(chan *sandrunv1.AttachDevSessionExecRequest, 1),
			}
			_, handler := sandrunv1connect.NewDevSessionServiceHandler(f)
			srv := httptest.NewUnstartedServer(handler)
			srv.Config.Protocols = new(http.Protocols)
			srv.Config.Protocols.SetUnencryptedHTTP2(true)
			srv.Start()
			t.Cleanup(srv.Close)

			env := func(key string) (string, bool) {
				switch key {
				case EnvAPIKey:
					return sandruntest.DefaultAPIKey, true
				case EnvNoColor:
					return "1", true
				default:
					return "", false
				}
			}
			var stdout, stderr bytes.Buffer
			code := Run(ctx, Env{
				Args:      []string{"--api-url", srv.URL, "--org", "org", "--output", "text", "session", "exec", "session", "--", "command"},
				Stdout:    &stdout,
				Stderr:    &stderr,
				LookupEnv: env,
			})
			var execID string
			select {
			case execID = <-f.requested:
				if execID == "" {
					t.Fatal("exec request omitted its ID")
				}
			default:
				t.Fatalf("fixture did not receive the exec request: exit %d, stderr %q", code, &stderr)
			}
			wantHint := "session attach session " + execID + " --org=org --api-url=" + srv.URL + " --output=text --stdout-offset 0 --stderr-offset 0"
			const unconfirmed = "interrupted. Command start is unconfirmed. Check with: sandrun "
			_, hint, ok := strings.Cut(stderr.String(), unconfirmed)
			if code != ExitInterrupted || stdout.Len() != 0 || !ok || strings.TrimSpace(hint) != wantHint {
				t.Fatalf("exec = %d, stdout %q, stderr %q, want interrupt and hint %q", code, &stdout, &stderr, wantHint)
			}

			attachCtx, cancelAttach := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancelAttach()
			stdout.Reset()
			stderr.Reset()
			code = Run(attachCtx, Env{Args: strings.Fields(hint), Stdout: &stdout, Stderr: &stderr, LookupEnv: env})
			select {
			case req := <-f.attached:
				if req.GetExecId() != execID || req.GetStdoutOffset() != 0 || req.GetStderrOffset() != 0 {
					t.Fatalf("attach request = %v, want exec ID %s and zero offsets", req, execID)
				}
			default:
				t.Fatalf("fixture did not receive the attach request: exit %d, stderr %q", code, &stderr)
			}
			if tc.retained {
				if code != ExitOK || stdout.String() != "retained output" || stderr.Len() != 0 {
					t.Fatalf("attach = %d, stdout %q, stderr %q, want retained output", code, &stdout, &stderr)
				}
			} else if code != ExitDataPath || stdout.Len() != 0 || !strings.Contains(stderr.String(), "not_found: exec is not retained") {
				t.Fatalf("attach = %d, stdout %q, stderr %q, want not_found", code, &stdout, &stderr)
			}
		})
	}
}

type unconfirmedExecFixture struct {
	sandrunv1connect.UnimplementedDevSessionServiceHandler
	cancel    context.CancelFunc
	retained  bool
	requested chan string
	attached  chan *sandrunv1.AttachDevSessionExecRequest
}

func (f *unconfirmedExecFixture) ExecDevSession(ctx context.Context, req *connect.Request[sandrunv1.ExecDevSessionRequest], _ *connect.ServerStream[sandrunv1.ExecDevSessionResponse]) error {
	select {
	case f.requested <- req.Msg.GetExecId():
	case <-ctx.Done():
		return ctx.Err()
	}
	f.cancel()
	<-ctx.Done()
	return ctx.Err()
}

func (f *unconfirmedExecFixture) AttachDevSessionExec(ctx context.Context, req *connect.Request[sandrunv1.AttachDevSessionExecRequest], stream *connect.ServerStream[sandrunv1.AttachDevSessionExecResponse]) error {
	select {
	case f.attached <- req.Msg:
	case <-ctx.Done():
		return ctx.Err()
	}
	if !f.retained {
		return connect.NewError(connect.CodeNotFound, errors.New("exec is not retained"))
	}
	output := &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Stdout{
		Stdout: &sandrunv1.DevSessionExecOutput{Data: []byte("retained output")},
	}}
	if err := stream.Send(&sandrunv1.AttachDevSessionExecResponse{Event: output}); err != nil {
		return err
	}
	return stream.Send(&sandrunv1.AttachDevSessionExecResponse{Event: &sandrunv1.DevSessionExecEvent{
		Event: &sandrunv1.DevSessionExecEvent_Exited{
			Exited: &sandrunv1.DevSessionExecExited{Status: &sandrunv1.DevSessionExecExited_ExitCode{}},
		},
	}})
}

func TestExecAttachCommandQuotesArguments(t *testing.T) {
	const value = "--api-url=http://[::1]:8080"
	for _, tc := range []struct {
		label   string
		windows bool
		input   string
		want    string
	}{
		{"empty flag value", false, "--output=", "--output="},
		{"IPv6 POSIX", false, value, "'" + value + "'"},
		{"IPv6 PowerShell", true, value, "'" + value + "'"},
		{"quotes POSIX", false, "--org=a'b $c", `'--org=a'"'"'b $c'`},
		{"quotes PowerShell", true, "--org=a'b‘’‚‛ $c", `'--org=a''b‘‘’’‚‚‛‛ $c'`},
	} {
		t.Run(tc.label, func(t *testing.T) {
			if got := quoteAttachArg(tc.input, tc.windows); got != tc.want {
				t.Fatalf("quoted arg = %q, want %q", got, tc.want)
			}
		})
	}
}

func (f *fixture) run(stdin string, args ...string) result {
	f.t.Helper()
	return f.runContext(context.Background(), stdin, args...)
}

func (f *fixture) runContext(ctx context.Context, stdin string, args ...string) result {
	f.t.Helper()
	var out, errb bytes.Buffer
	code := Run(ctx, Env{
		Args: args, Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errb,
		LookupEnv:  func(k string) (string, bool) { v, ok := f.env[k]; return v, ok },
		Getwd:      func() (string, error) { return f.wd, nil },
		HTTPClient: f.httpClient,
	})
	return result{code: code, stdout: out.String(), stderr: errb.String()}
}

func (f *fixture) ok(stdin string, args ...string) result {
	f.t.Helper()
	r := f.run(stdin, args...)
	if r.code != 0 {
		f.t.Fatalf("sandrun %v exited %d: %s%s", args, r.code, r.stdout, r.stderr)
	}
	return r
}

func TestOwnSandLinkAPIKeyInputSize(t *testing.T) {
	const limit = 1 << 20
	setLink := sandrunv1connect.OwnSandLinkServiceSetOwnSandLinkProcedure
	atLimit := strings.Repeat("k", limit)
	for _, tc := range []struct {
		name         string
		stdin        string
		file         string
		wantCode     int
		wantRequests int
		wantKey      string
	}{
		{name: "oversized stdin", stdin: atLimit + "Z", wantCode: ExitUsage},
		{name: "exact limit stdin", stdin: atLimit, wantRequests: 1, wantKey: atLimit},
		{name: "short stdin with CRLF", stdin: "short-key\r\n", wantRequests: 1, wantKey: "short-key"},
		{name: "oversized file", file: atLimit + "Z", wantRequests: 1, wantKey: atLimit + "Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			var mu sync.Mutex
			requests := 0
			f.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if strings.HasSuffix(r.URL.Path, setLink) {
					mu.Lock()
					requests++
					mu.Unlock()
				}
				return http.DefaultTransport.RoundTrip(r)
			})}
			args := []string{"--org", f.org, "ownsand", "link", "--ownsand-org", "os-org"}
			if tc.file != "" {
				path := filepath.Join(t.TempDir(), "key")
				if err := os.WriteFile(path, []byte(tc.file), 0o600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--api-key-file", path)
			}
			r := f.run(tc.stdin, args...)
			if r.code != tc.wantCode {
				t.Fatalf("exit code = %d, want %d: %.200s", r.code, tc.wantCode, r.stderr)
			}
			if tc.wantCode == ExitUsage && !strings.Contains(r.stderr, "exceeds the 1 MiB limit") {
				t.Fatalf("stderr = %.200s, want the limit diagnostic", r.stderr)
			}
			if strings.Contains(r.stdout+r.stderr, "kkkkkkkk") {
				t.Fatal("the credential was printed")
			}
			mu.Lock()
			got := requests
			mu.Unlock()
			if got != tc.wantRequests {
				t.Fatalf("SetOwnSandLink requests = %d, want %d", got, tc.wantRequests)
			}
			if _, key := f.srv.OwnSandLink(f.org); key != tc.wantKey {
				t.Fatalf("stored key has %d bytes, want %d", len(key), len(tc.wantKey))
			}
		})
	}
}

func TestUsageErrors(t *testing.T) {
	f := newFixture(t)
	for _, args := range [][]string{
		{}, {"nope"}, {"org"}, {"org", "nope"}, {"--output", "yaml", "org", "list"},
		{"org", "create"}, {"org", "create", "a", "b"}, {"profile", "create", "--vcpu", "99999999999", "--name", "x"},
		{"profile", "create", "--name", "x", "--kind", "bad", "--os", "linux"}, {"session", "exec", "id"},
		{"session", "create", "linux", "--wait", "soon"}, {"mcp", "--pass-env", "BAD-NAME"},
	} {
		if r := f.run("", args...); r.code != ExitUsage {
			t.Errorf("sandrun %v exited %d, want 2: %s", args, r.code, r.stderr)
		}
	}
	if r := f.run("", "org", "list", "--org"); r.code != ExitUsage {
		t.Errorf("missing flag value exited %d", r.code)
	}
	if r := f.ok("", "help"); !strings.Contains(r.stdout, "session") || !strings.Contains(r.stdout, "org-settings") {
		t.Errorf("help: %s", r.stdout)
	}
	if r := f.ok("", "session", "exec", "--help"); !strings.Contains(r.stdout, "-timeout") {
		t.Errorf("subcommand help: %s", r.stdout)
	}
	// A command that needs an organization fails before any request.
	if r := f.run("", "member", "list"); r.code != ExitUsage || !strings.Contains(r.stderr, "sandrun org use") {
		t.Errorf("no organization: %d %s", r.code, r.stderr)
	}
}

func TestRootTerminatorUsageAndHelp(t *testing.T) {
	const (
		execUsage   = "usage: sandrun session exec [flags] <session-id> -- <command> [arguments]"
		statusUsage = "usage: sandrun status [flags]"
	)
	f := newFixture(t)
	f.env[EnvOrganization] = f.org
	attempts := 0
	f.httpClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		return nil, errors.New("unexpected HTTP request")
	})}
	for _, tc := range []struct {
		name, message string
		args          []string
	}{
		{"grouped help operand", execUsage, []string{"--", "session", "exec", "--help"}},
		{"command-level exec terminator", execUsage, []string{"session", "exec", "--", "--help"}},
		{"command-specific flag operand", execUsage, []string{"--", "session", "exec", "--cwd"}},
		{"single help operand", statusUsage, []string{"--", "status", "--help"}},
		{"command-level status terminator", statusUsage, []string{"status", "--", "--help"}},
		{"global flag operands", statusUsage, []string{"--", "status", "--output", "invalid"}},
		{"command-level global flag operands", statusUsage, []string{"status", "--", "--output", "invalid"}},
		{"literal value before root terminator", statusUsage, []string{"--org", "--", "--", "status", "--help"}},
		{"terminated long help token", `unknown command "--help"`, []string{"--", "--help"}},
		{"terminated short help token", `unknown command "-h"`, []string{"--", "-h"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := f.run("", tc.args...)
			wantStderr := "error: " + tc.message + "\nRun 'sandrun help' for usage.\n"
			if r.code != ExitUsage || r.stdout != "" || r.stderr != wantStderr {
				t.Errorf("exit = %d, stdout = %q, stderr = %q, want exit 2, empty stdout and stderr %q",
					r.code, r.stdout, r.stderr, wantStderr)
			}
		})
	}
	for _, args := range [][]string{
		{"session", "exec", "--help"},
		{"--org", "--", "session", "exec", "--help"},
		{"status", "--help"},
	} {
		r := f.run("", args...)
		if r.code != ExitOK || r.stderr != "" || !strings.Contains(r.stdout, "Flags:") {
			t.Errorf("sandrun %v: exit = %d, stdout = %q, stderr = %q, want successful command help", args, r.code, r.stdout, r.stderr)
		}
	}
	if attempts != 0 {
		t.Errorf("attempted %d HTTP requests, want none", attempts)
	}
}

func TestRootTerminatorKeepsGlobalOptions(t *testing.T) {
	f := newFixture(t)
	const procedure = sandrunv1connect.OrganizationServiceListOrganizationsProcedure
	for i, args := range [][]string{
		{"--output", "json", "--", "org", "list"},
		{"org", "list", "--output", "json"},
	} {
		r := f.ok("", args...)
		var list struct {
			Organizations []struct {
				ID string `json:"organization_id"`
			} `json:"organizations"`
		}
		if err := json.Unmarshal([]byte(r.stdout), &list); err != nil {
			t.Fatalf("sandrun %v: decode JSON output %q: %v", args, r.stdout, err)
		}
		if r.stderr != "" || len(list.Organizations) != 1 || list.Organizations[0].ID != f.org {
			t.Errorf("sandrun %v: stdout = %q, stderr = %q, want one organization and empty stderr", args, r.stdout, r.stderr)
		}
		if got := f.srv.Calls(procedure); got != i+1 {
			t.Errorf("sandrun %v: total list RPCs = %d, want %d", args, got, i+1)
		}
	}
}

type argumentCaptureExec struct {
	sandrunv1connect.UnimplementedDevSessionServiceHandler
	requests chan *sandrunv1.ExecDevSessionRequest
}

func (h argumentCaptureExec) ExecDevSession(ctx context.Context, req *connect.Request[sandrunv1.ExecDevSessionRequest], stream *connect.ServerStream[sandrunv1.ExecDevSessionResponse]) error {
	select {
	case h.requests <- req.Msg:
	case <-ctx.Done():
		return ctx.Err()
	}
	started := &sandrunv1.DevSessionExecStarted{ExecId: req.Msg.GetExecId()}
	if err := stream.Send(&sandrunv1.ExecDevSessionResponse{Event: &sandrunv1.DevSessionExecEvent{
		Event: &sandrunv1.DevSessionExecEvent_Started{Started: started},
	}}); err != nil {
		return err
	}
	return stream.Send(&sandrunv1.ExecDevSessionResponse{Event: &sandrunv1.DevSessionExecEvent{
		Event: &sandrunv1.DevSessionExecEvent_Exited{
			Exited: &sandrunv1.DevSessionExecExited{Status: &sandrunv1.DevSessionExecExited_ExitCode{}},
		},
	}})
}

func TestRootTerminatorExecGuestArguments(t *testing.T) {
	const sessionID = "019abcde-1234-7abc-8def-012345abcdef"
	f := newFixture(t)
	requests := make(chan *sandrunv1.ExecDevSessionRequest, 1)
	_, handler := sandrunv1connect.NewDevSessionServiceHandler(argumentCaptureExec{requests: requests})
	srv := httptest.NewUnstartedServer(handler)
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	t.Cleanup(srv.Close)
	f.env[EnvAPIURL] = srv.URL
	f.env[EnvOrganization] = f.org

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for _, tc := range []struct {
		args []string
		cwd  string
	}{
		{args: []string{"--", "session", "exec", sessionID, "--", "printf", "--help"}},
		{args: []string{"session", "exec", sessionID, "--cwd", "/guest", "--", "printf", "--help"}, cwd: "/guest"},
	} {
		r := f.runContext(ctx, "", tc.args...)
		if r.code != ExitOK || r.stdout != "" || r.stderr != "" {
			t.Fatalf("sandrun %v: exit = %d, stdout = %q, stderr = %q, want success with no output",
				tc.args, r.code, r.stdout, r.stderr)
		}
		select {
		case req := <-requests:
			if req.GetDevSessionId() != sessionID || req.GetWorkingDirectory() != tc.cwd ||
				!slices.Equal(req.GetCommand(), []string{"printf", "--help"}) {
				t.Errorf("sandrun %v: session ID = %q, guest cwd = %q, guest argv = %q",
					tc.args, req.GetDevSessionId(), req.GetWorkingDirectory(), req.GetCommand())
			}
		default:
			t.Fatalf("sandrun %v: no exec RPC", tc.args)
		}
	}
}

func TestUsageErrorColor(t *testing.T) {
	const (
		rootError   = "sandrun: flag provided but not defined: -unknown"
		subError    = "org list: flag provided but not defined: -unknown"
		formatError = `unknown output format "yaml" (want text or json)`
		rootBool    = `sandrun: invalid boolean value "invalid" for -no-color: parse error`
		subBool     = `org list: invalid boolean value "invalid" for -no-color: parse error`
		usageHint   = "\nRun 'sandrun help' for usage.\n"
	)
	for _, tc := range []struct {
		name    string
		args    []string
		noColor *string
		red     bool
		message string
	}{
		{name: "root flag error", args: []string{"--no-color", "--unknown"}, message: rootError},
		{name: "subcommand flag error", args: []string{"org", "list", "--no-color", "--unknown"}, message: subError},
		{name: "root format error", args: []string{"--no-color", "--output", "yaml", "org", "list"}, message: formatError},
		{name: "subcommand format error", args: []string{"org", "list", "--no-color", "--output", "yaml"}, message: formatError},
		{name: "root opt-out reaches subcommand", args: []string{"--no-color", "org", "list", "--unknown"}, message: subError},
		{name: "default red", args: []string{"org", "list", "--unknown"}, red: true, message: subError},
		{name: "NO_COLOR present", args: []string{"org", "list", "--unknown"}, noColor: new("1"), message: subError},
		{name: "NO_COLOR empty", args: []string{"org", "list", "--unknown"}, noColor: new(""), message: subError},
		{name: "NO_COLOR with false flag", args: []string{"org", "list", "--no-color=false", "--unknown"}, noColor: new(""), message: subError},
		{name: "flag after first error", args: []string{"org", "list", "--unknown", "--no-color"}, red: true, message: subError},
		{name: "flag after terminator", args: []string{"org", "list", "--", "--no-color"}, red: true, message: "usage: sandrun org list [flags]"},
		{name: "root invalid boolean keeps opt-out", args: []string{"--no-color", "--no-color=invalid"}, message: rootBool},
		{name: "subcommand invalid boolean keeps opt-out", args: []string{"--no-color", "org", "list", "--no-color=invalid"}, message: subBool},
		{name: "invalid boolean keeps NO_COLOR", args: []string{"org", "list", "--no-color=invalid"}, noColor: new("1"), message: subBool},
		{name: "invalid boolean keeps explicit false", args: []string{"org", "list", "--no-color=false", "--no-color=invalid"}, red: true, message: subBool},
		{name: "invalid boolean without a prior value", args: []string{"org", "list", "--no-color=invalid"}, red: true, message: subBool},
		{name: "explicit false keeps color", args: []string{"org", "list", "--no-color=false", "--unknown"}, red: true, message: subError},
		{name: "subcommand reverses root opt-out", args: []string{"--no-color", "org", "list", "--no-color=false", "--unknown"}, red: true, message: subError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			if tc.noColor == nil {
				delete(f.env, EnvNoColor)
			} else {
				f.env[EnvNoColor] = *tc.noColor
			}
			attempts := 0
			f.httpClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				attempts++
				return nil, errors.New("unexpected HTTP request")
			})}

			prefix := "error:"
			if tc.red {
				prefix = "\x1b[31merror:\x1b[0m"
			}
			wantStderr := prefix + " " + tc.message + usageHint
			r := f.run("", tc.args...)
			if r.code != ExitUsage || r.stdout != "" || r.stderr != wantStderr {
				t.Errorf("exit = %d, stdout = %q, stderr = %q, want exit %d, empty stdout, and stderr %q",
					r.code, r.stdout, r.stderr, ExitUsage, wantStderr)
			}
			if attempts != 0 {
				t.Errorf("attempted %d HTTP requests, want none", attempts)
			}
		})
	}
}

func TestOperandHelp(t *testing.T) {
	for _, tc := range []struct {
		name   string
		args   []string
		prefix string
	}{
		{name: "exec", args: []string{"session", "exec", "--help"}, prefix: "Usage: sandrun session exec [flags] <session-id> -- <command> [arguments]\n\nFlags:\n"},
		{name: "exec short", args: []string{"session", "exec", "-h"}, prefix: "Usage: sandrun session exec [flags] <session-id> -- <command> [arguments]\n\nFlags:\n"},
		{name: "download", args: []string{"session", "download", "--help"}, prefix: "Usage: sandrun session download [flags] <session-id> <guest-path> <local-path>\n\nFlags:\n"},
		{name: "unchanged without operands", args: []string{"session", "list", "--help"}, prefix: "Usage: sandrun session list [flags]\n\nFlags:\n"},
		{name: "unchanged sync", args: []string{"session", "sync", "--help"}, prefix: "Usage: sandrun session sync [flags]\n\nFlags:\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			r := f.run("", tc.args...)
			if r.code != ExitOK || r.stderr != "" || !strings.HasPrefix(r.stdout, tc.prefix+"  -") {
				t.Errorf("sandrun %v: exit = %d, stderr = %q, stdout = %q, want exit %d, empty stderr and stdout starting with %q",
					tc.args, r.code, r.stderr, r.stdout, ExitOK, tc.prefix)
			}
		})
	}
}

// The operand synopsis of a usage error is the one that the help shows.
func TestOperandUsageErrorsMatchHelp(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{args: []string{"session", "exec"}, want: "usage: sandrun session exec [flags] <session-id> -- <command> [arguments]"},
		{args: []string{"session", "download", "only-one"}, want: "usage: sandrun session download [flags] <session-id> <guest-path> <local-path>"},
	} {
		f := newFixture(t)
		r := f.run("", tc.args...)
		if r.code != ExitUsage || !strings.Contains(r.stderr, tc.want+"\n") {
			t.Errorf("sandrun %v: exit = %d, stderr = %q, want exit %d and %q", tc.args, r.code, r.stderr, ExitUsage, tc.want)
		}
		help := f.run("", append(tc.args[:2:2], "--help")...)
		if !strings.HasPrefix(help.stdout, "U"+strings.TrimPrefix(tc.want, "u")+"\n") {
			t.Errorf("sandrun %v --help: stdout = %q, want the usage line %q", tc.args[:2], help.stdout, tc.want)
		}
	}
}

func TestSessionListRejectsOutOfRangeAPIPort(t *testing.T) {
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

func TestCredentialPrecedenceAndErrors(t *testing.T) {
	f := newFixture(t)
	f.ok("", "--org", f.org, "session", "list")
	if f.srv.LastCredential() != sandruntest.CredentialAccessToken {
		t.Fatal("the stored Logto token was not used")
	}
	f.env[EnvAPIKey] = f.srv.APIKey
	f.ok("", "--org", f.org, "session", "list")
	if f.srv.LastCredential() != sandruntest.CredentialAPIKey {
		t.Fatal("SANDRUN_API_KEY did not take precedence")
	}
	r := f.run("", "org", "list")
	if r.code != ExitError || !strings.Contains(r.stderr, "permission_denied") {
		t.Fatalf("org list with an API key = %d %s", r.code, r.stderr)
	}
	if strings.Contains(r.stderr, f.srv.APIKey) || strings.Contains(r.stdout, f.srv.APIKey) {
		t.Fatal("the API key was printed")
	}
	delete(f.env, EnvAPIKey)

	// Without stored tokens or an API key, the error says what to do.
	f.env[EnvConfigDir] = t.TempDir()
	r = f.run("", "org", "list")
	if r.code != ExitError || !strings.Contains(r.stderr, "sandrun login") || !strings.Contains(r.stderr, EnvAPIKey) {
		t.Fatalf("no credential = %d %s", r.code, r.stderr)
	}
	f.env[EnvConfigDir] = f.cfg

	// A server error exits 1 with the Connect code.
	r = f.run("", "--org", f.org, "request", "get", "missing")
	if r.code != ExitError || !strings.Contains(r.stderr, "not_found") {
		t.Fatalf("server error = %d %s", r.code, r.stderr)
	}
	// A network error exits 1.
	f.env[EnvAPIURL] = "http://127.0.0.1:1"
	if r := f.run("", "org", "list"); r.code != ExitError {
		t.Fatalf("network error = %d %s", r.code, r.stderr)
	}
}

func TestCredentialInput(t *testing.T) {
	f := newFixture(t)
	r := f.ok("ownsand-key-from-stdin\n", "--org", f.org, "ownsand", "link", "--ownsand-org", "os-org")
	if _, key := f.srv.OwnSandLink(f.org); key != "ownsand-key-from-stdin" {
		t.Fatalf("stdin key = %q", key)
	}
	if strings.Contains(r.stdout+r.stderr, "ownsand-key-from-stdin") {
		t.Fatal("the credential from stdin was printed")
	}
	file := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(file, []byte("ownsand-key-from-file\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r = f.ok("", "--org", f.org, "ownsand", "link", "--ownsand-org", "os-org", "--api-key-file", file)
	if _, key := f.srv.OwnSandLink(f.org); key != "ownsand-key-from-file" {
		t.Fatalf("file key = %q", key)
	}
	if strings.Contains(r.stdout+r.stderr, "ownsand-key-from-file") {
		t.Fatal("the credential was printed")
	}
	if r := f.run("", "--org", f.org, "ownsand", "link", "--ownsand-org", "os-org"); r.code != ExitUsage {
		t.Fatalf("empty stdin = %d", r.code)
	}
	// There is no flag that takes a credential value.
	if r := f.run("", "--org", f.org, "ownsand", "link", "--ownsand-org", "os-org", "--api-key", "k"); r.code != ExitUsage {
		t.Fatalf("--api-key accepted: %d", r.code)
	}

	f.ok(`{"environment_key": "ek", "webhook_secret": "ws"}`, "--org", f.org, "integration", "create", "--vendor", "openai-codex", "--name", "codex")
	_, reqs := f.srv.Integrations()
	if c := reqs[0].GetOpenaiCodexCredentials(); c.GetEnvironmentKey() != "ek" || c.GetWebhookSecret() != "ws" {
		t.Fatalf("integration credentials = %v", c)
	}
	r = f.run("not json super-secret", "--org", f.org, "integration", "create", "--vendor", "cursor", "--name", "c")
	if r.code != ExitUsage || strings.Contains(r.stderr, "super-secret") {
		t.Fatalf("invalid credentials = %d %s", r.code, r.stderr)
	}
}

func TestAPIKeyCreateExpiry(t *testing.T) {
	for _, tc := range []struct {
		name     string
		flag     string
		duration time.Duration
		invalid  bool
	}{
		{name: "empty", flag: "--expires-in=", invalid: true},
		{name: "zero", flag: "--expires-in=0", invalid: true},
		{name: "zero seconds", flag: "--expires-in=0s", invalid: true},
		{name: "zero days", flag: "--expires-in=0d", invalid: true},
		{name: "negative", flag: "--expires-in=-1s", invalid: true},
		{name: "malformed", flag: "--expires-in=invalid", invalid: true},
		{name: "hours", flag: "--expires-in=1h", duration: time.Hour},
		{name: "days", flag: "--expires-in=1d", duration: 24 * time.Hour},
		{name: "omitted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			var mu sync.Mutex
			var requests []*sandrunv1.CreateApiKeyRequest
			const procedure = sandrunv1connect.ApiKeyServiceCreateApiKeyProcedure
			mux := http.NewServeMux()
			mux.Handle(procedure, connect.NewUnaryHandler(procedure, func(_ context.Context, req *connect.Request[sandrunv1.CreateApiKeyRequest]) (*connect.Response[sandrunv1.CreateApiKeyResponse], error) {
				mu.Lock()
				requests = append(requests, req.Msg)
				mu.Unlock()
				return connect.NewResponse(&sandrunv1.CreateApiKeyResponse{
					ApiKey: &sandrunv1.ApiKey{Name: "fixture"},
					Secret: "fixture-secret",
				}), nil
			}))
			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)
			f.env[EnvAPIURL] = srv.URL
			f.httpClient = srv.Client()
			args := []string{"--org", f.org, "api-key", "create", "--name", "fixture"}
			if tc.flag != "" {
				args = append(args, tc.flag)
			}
			start := time.Now()
			r := f.run("", args...)
			end := time.Now()

			mu.Lock()
			defer mu.Unlock()
			if tc.invalid {
				if r.code != ExitUsage || r.stdout != "" || !strings.Contains(r.stderr, "--expires-in:") {
					t.Errorf("exit = %d, stdout = %q, stderr = %q, want an expiry usage error and empty stdout", r.code, r.stdout, r.stderr)
				}
				if len(requests) != 0 {
					t.Errorf("create requests = %d, want 0", len(requests))
				}
				return
			}
			if r.code != ExitOK || r.stdout != "fixture-secret\n" || len(requests) != 1 {
				t.Fatalf("exit = %d, stdout = %q, stderr = %q, create requests = %d, want success and 1 request", r.code, r.stdout, r.stderr, len(requests))
			}
			expiresAt := requests[0].GetExpiresAt()
			if tc.duration == 0 {
				if expiresAt != nil {
					t.Errorf("expiry = %v, want absent", expiresAt)
				}
				return
			}
			if err := expiresAt.CheckValid(); err != nil {
				t.Fatalf("invalid expiry: %v", err)
			}
			if got := expiresAt.AsTime(); got.Before(start.Add(tc.duration)) || got.After(end.Add(tc.duration)) {
				t.Errorf("expiry = %v, want %v after a time between %v and %v", got, tc.duration, start, end)
			}
		})
	}
}

func TestOutputFormats(t *testing.T) {
	f := newFixture(t)
	r := f.ok("", "org", "list")
	if !strings.Contains(r.stdout, "NAME") && !strings.Contains(r.stdout, "name") || !strings.Contains(r.stdout, "acme") {
		t.Fatalf("table = %s", r.stdout)
	}
	r = f.ok("", "--output", "json", "org", "list")
	var list struct {
		Organizations []map[string]any `json:"organizations"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &list); err != nil || len(list.Organizations) != 1 || list.Organizations[0]["organization_id"] != f.org {
		t.Fatalf("json = %s %v", r.stdout, err)
	}

	// api-key create prints only the secret on stdout in text mode.
	r = f.ok("", "--org", f.org, "api-key", "create", "--name", "agent")
	secret := strings.TrimSpace(r.stdout)
	if !strings.HasPrefix(secret, "sandrun_") || strings.Contains(r.stdout, "agent") || !strings.Contains(r.stderr, "agent") {
		t.Fatalf("secret output: stdout %q stderr %q", r.stdout, r.stderr)
	}
	r = f.ok("", "--org", f.org, "--output", "json", "api-key", "create", "--name", "agent2")
	if err := checkAPIKeyCreateJSON(r.stdout, "agent2"); err != nil {
		t.Fatalf("api-key create --output json: %v (stdout %q)", err, r.stdout)
	}
	r = f.ok("", "--org", f.org, "api-key", "list")
	if strings.Contains(r.stdout, secret) {
		t.Fatal("api-key list printed a secret")
	}

	// Color is on by default and off with --no-color or NO_COLOR.
	delete(f.env, EnvNoColor)
	if r := f.run("", "nope"); !strings.Contains(r.stderr, "\x1b[") {
		t.Fatalf("no color by default: %q", r.stderr)
	}
	if r := f.run("", "--no-color", "nope"); strings.Contains(r.stderr, "\x1b[") {
		t.Fatalf("color with --no-color: %q", r.stderr)
	}
}

// checkAPIKeyCreateJSON validates the JSON that `api-key create --output json`
// prints. It reports a malformed document, or a missing, null or non-string
// secret, as an error instead of panicking on an unchecked type assertion.
func checkAPIKeyCreateJSON(stdout, wantName string) error {
	var key map[string]any
	if err := json.Unmarshal([]byte(stdout), &key); err != nil {
		return fmt.Errorf("stdout is not a JSON object: %w", err)
	}
	secret, ok := key["secret"].(string)
	if !ok {
		return fmt.Errorf("secret = %#v, want a string", key["secret"])
	}
	if !strings.HasPrefix(secret, "sandrun_") {
		return errors.New("secret does not start with the sandrun_ prefix")
	}
	if key["name"] != wantName {
		return fmt.Errorf("name = %#v, want %q", key["name"], wantName)
	}
	return nil
}

func TestCheckAPIKeyCreateJSON(t *testing.T) {
	for _, tc := range []struct {
		name    string
		stdout  string
		wantErr string
	}{
		{name: "valid", stdout: `{"secret":"sandrun_abc","name":"agent2"}`},
		{name: "not json", stdout: "sandrun_abc", wantErr: "not a JSON object"},
		{name: "not an object", stdout: `["sandrun_abc"]`, wantErr: "not a JSON object"},
		{name: "missing secret", stdout: `{"name":"agent2"}`, wantErr: "secret = <nil>, want a string"},
		{name: "null secret", stdout: `{"secret":null,"name":"agent2"}`, wantErr: "secret = <nil>, want a string"},
		{name: "non-string secret", stdout: `{"secret":7,"name":"agent2"}`, wantErr: "secret = 7, want a string"},
		{name: "wrong prefix", stdout: `{"secret":"other_abc","name":"agent2"}`, wantErr: "sandrun_ prefix"},
		{name: "wrong name", stdout: `{"secret":"sandrun_abc","name":"other"}`, wantErr: `name = "other", want "agent2"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkAPIKeyCreateJSON(tc.stdout, "agent2")
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("err = %v, want nil", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("err = %v, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}

func TestListHeaderColorModes(t *testing.T) {
	for _, tc := range []struct {
		command   string
		header    string
		jsonField string
	}{
		{"request", "id  kind  state  priority  profile  queued\n", "requests"},
		{"runner", "id  kind  state  os  request  device\n", "runners"},
		{"session", "id  profile  os  state  label  queued\n", "dev_sessions"},
		{"profile", "id  name  kind  os  resources  priority  warm\n", "profiles"},
	} {
		t.Run(tc.command, func(t *testing.T) {
			f := newFixture(t)
			f.env[EnvOrganization] = f.org
			delete(f.env, EnvNoColor)
			if got := f.ok("", tc.command, "list").stdout; got != strings.ToUpper(tc.header) {
				t.Errorf("default output = %q, want %q", got, strings.ToUpper(tc.header))
			}
			if got := f.ok("", "--no-color", tc.command, "list").stdout; got != tc.header {
				t.Errorf("--no-color output = %q, want %q", got, tc.header)
			}
			f.env[EnvNoColor] = ""
			if got := f.ok("", tc.command, "list").stdout; got != tc.header {
				t.Errorf("empty NO_COLOR output = %q, want %q", got, tc.header)
			}
			wantJSON := `{"` + tc.jsonField + `":[]}` + "\n"
			if got := f.ok("", "--output", "json", tc.command, "list").stdout; got != wantJSON {
				t.Errorf("JSON output = %q, want %q", got, wantJSON)
			}
		})
	}
}

func TestConcurrentSessionListHeaders(t *testing.T) {
	f := newFixture(t)
	f.env[EnvOrganization] = f.org
	delete(f.env, EnvNoColor)

	for range 16 {
		t.Run("session list", func(t *testing.T) {
			t.Parallel()
			r := f.run("", "session", "list")
			const want = "ID  PROFILE  OS  STATE  LABEL  QUEUED\n"
			if r.code != ExitOK || r.stdout != want || r.stderr != "" {
				t.Errorf("session list exited %d, stdout = %q, stderr = %q, want success with %q", r.code, r.stdout, r.stderr, want)
			}
		})
	}
}

func TestEmptyJSONLists(t *testing.T) {
	f := newFixture(t)
	r := f.ok("", "--output", "json", "--org", f.org, "api-key", "list")
	if r.stdout != "{\"api_keys\":[]}\n" || r.stderr != "" {
		t.Errorf("empty API key list: stdout = %q, stderr = %q", r.stdout, r.stderr)
	}

	f.ok("", "org", "delete", f.org)
	r = f.ok("", "--output", "json", "org", "list")
	if r.stdout != "{\"organizations\":[]}\n" || r.stderr != "" {
		t.Errorf("empty organization list: stdout = %q, stderr = %q", r.stdout, r.stderr)
	}
}

func TestJSONListIncludesAllPages(t *testing.T) {
	f := newFixture(t)
	handler := connect.NewUnaryHandler(sandrunv1connect.OrganizationServiceListOrganizationsProcedure,
		func(_ context.Context, req *connect.Request[sandrunv1.ListOrganizationsRequest]) (*connect.Response[sandrunv1.ListOrganizationsResponse], error) {
			switch req.Msg.GetPageToken() {
			case "":
				return connect.NewResponse(&sandrunv1.ListOrganizationsResponse{
					Organizations: []*sandrunv1.Organization{{OrganizationId: "first", CallerRole: sandrunv1.Role_ROLE_OWNER}},
					NextPageToken: "second-page",
				}), nil
			case "second-page":
				return connect.NewResponse(&sandrunv1.ListOrganizationsResponse{
					Organizations: []*sandrunv1.Organization{{OrganizationId: "second", Name: "Dev <team>"}},
				}), nil
			default:
				return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("unexpected page token"))
			}
		})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	f.env[EnvAPIURL] = srv.URL
	f.httpClient = srv.Client()

	r := f.ok("", "--output", "json", "org", "list")
	if r.stderr != "" || !strings.HasSuffix(r.stdout, "\n") || strings.Count(r.stdout, "\n") != 1 {
		t.Fatalf("want one JSON line: stdout = %q, stderr = %q", r.stdout, r.stderr)
	}
	var got map[string][]map[string]string
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
		t.Fatalf("decode list JSON %q: %v", r.stdout, err)
	}
	want := map[string][]map[string]string{
		"organizations": {
			{"organization_id": "first", "caller_role": "ROLE_OWNER"},
			{"organization_id": "second", "name": "Dev <team>"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("organization list = %s, want %v", r.stdout, want)
	}
}

const wantGitHubInstallBrowserSignIn = "Before you open the URL, sign in to the SandRun console in the browser you will use. Use the same SandRun account you used to generate the URL."

func TestGitHubInstallURLHelp(t *testing.T) {
	f := newFixture(t)
	r := f.ok("", "github", "install-url", "--org", f.org, "--help")
	if !strings.Contains(r.stdout, wantGitHubInstallBrowserSignIn) || r.stderr != "" {
		t.Errorf("help stdout = %q, stderr = %q, want the browser instruction on stdout only", r.stdout, r.stderr)
	}
	if calls := f.srv.Calls(sandrunv1connect.GitHubServiceCreateGitHubInstallUrlProcedure); calls != 0 {
		t.Errorf("help made %d install URL requests, want 0", calls)
	}
}

type gitHubInstallURLFixture struct {
	sandrunv1connect.UnimplementedGitHubServiceHandler
	response *sandrunv1.CreateGitHubInstallUrlResponse
}

func (f gitHubInstallURLFixture) CreateGitHubInstallUrl(context.Context, *connect.Request[sandrunv1.CreateGitHubInstallUrlRequest]) (*connect.Response[sandrunv1.CreateGitHubInstallUrlResponse], error) {
	return connect.NewResponse(f.response), nil
}

func TestGitHubInstallURLOutput(t *testing.T) {
	f := newFixture(t)
	const url = "https://github.com/apps/sandrun/installations/new?state=test-state"
	const expiry = "2030-01-02T03:04:05Z"
	_, handler := sandrunv1connect.NewGitHubServiceHandler(gitHubInstallURLFixture{
		response: &sandrunv1.CreateGitHubInstallUrlResponse{
			Url:        url,
			ExpireTime: timestamppb.New(time.Date(2030, time.January, 2, 3, 4, 5, 0, time.UTC)),
		},
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	f.env[EnvAPIURL] = srv.URL
	f.httpClient = srv.Client()

	text := f.ok("", "github", "install-url", "--org", f.org)
	if text.stdout != url+"\n" {
		t.Errorf("text stdout = %q, want the URL and a newline", text.stdout)
	}
	wantStderr := wantGitHubInstallBrowserSignIn + "\nOpen the URL before " + expiry + ". The SandRun console completes the link.\n"
	if text.stderr != wantStderr {
		t.Errorf("text stderr = %q, want %q", text.stderr, wantStderr)
	}

	jsonOutput := f.ok("", "github", "install-url", "--org", f.org, "--output", "json")
	var response map[string]string
	if err := json.Unmarshal([]byte(jsonOutput.stdout), &response); err != nil {
		t.Fatalf("decode install URL JSON: %v", err)
	}
	if len(response) != 2 || response["url"] != url || response["expire_time"] != expiry || jsonOutput.stderr != "" {
		t.Errorf("JSON stdout = %q, stderr = %q, want the URL and expiry on stdout only", jsonOutput.stdout, jsonOutput.stderr)
	}
}

type installURLFailingWriter struct{ err error }

func (w installURLFailingWriter) Write([]byte) (int, error) { return 0, w.err }

func TestGitHubInstallURLWriteError(t *testing.T) {
	f := newFixture(t)
	writeErr := errors.New("stdout write failed")
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			var stderr bytes.Buffer
			code := Run(context.Background(), Env{
				Args:   []string{"github", "install-url", "--org", f.org, "--output", format},
				Stdout: installURLFailingWriter{err: writeErr},
				Stderr: &stderr,
				LookupEnv: func(key string) (string, bool) {
					value, ok := f.env[key]
					return value, ok
				},
			})
			if code != ExitError || stderr.String() != "error: "+writeErr.Error()+"\n" {
				t.Fatalf("exit = %d, stderr = %q, want exit %d and only the write error", code, stderr.String(), ExitError)
			}
		})
	}
}

type organizationListFixture struct {
	sandrunv1connect.UnimplementedOrganizationServiceHandler
	organizations []*sandrunv1.Organization
}

func (f organizationListFixture) ListOrganizations(context.Context, *connect.Request[sandrunv1.ListOrganizationsRequest]) (*connect.Response[sandrunv1.ListOrganizationsResponse], error) {
	return connect.NewResponse(&sandrunv1.ListOrganizationsResponse{Organizations: f.organizations}), nil
}

func TestOrgListMarksSelectedUUIDRegardlessOfCase(t *testing.T) {
	const selected = "019abcde-1234-7abc-8def-012345abcdef"
	const other = "019abcde-1234-7abc-8def-012345abcdea"
	f := newFixture(t)
	_, handler := sandrunv1connect.NewOrganizationServiceHandler(organizationListFixture{
		organizations: []*sandrunv1.Organization{{OrganizationId: selected}, {OrganizationId: other}},
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	f.env[EnvAPIURL] = srv.URL
	f.httpClient = srv.Client()
	jsonList := f.ok("", "--output", "json", "org", "list").stdout

	for _, source := range []string{"flag", "environment", "settings"} {
		for _, spelling := range []struct{ name, id string }{
			{"lowercase", selected},
			{"uppercase", strings.ToUpper(selected)},
			{"mixed-case", "019aBCde-1234-7aBc-8DeF-012345abcdef"},
		} {
			t.Run(source+"/"+spelling.name, func(t *testing.T) {
				f := *f
				f.t = t
				args := []string{"org", "list"}
				saved := other
				delete(f.env, EnvOrganization)
				switch source {
				case "flag":
					args = append(args, "--org", spelling.id)
					f.env[EnvOrganization] = other
				case "environment":
					f.env[EnvOrganization] = spelling.id
				case "settings":
					saved = spelling.id
				}
				config := []byte(`{"organization_id":"` + saved + `"}`)
				if err := os.WriteFile(filepath.Join(f.cfg, configFile), config, 0o600); err != nil {
					t.Fatal(err)
				}

				out := f.ok("", args...).stdout
				var marked []string
				for line := range strings.SplitSeq(out, "\n") {
					fields := strings.Fields(line)
					if len(fields) >= 2 && fields[0] == "*" {
						marked = append(marked, fields[1])
					}
				}
				if !slices.Equal(marked, []string{selected}) || !strings.Contains(out, other) {
					t.Fatalf("want only %s marked with %s listed, got:\n%s", selected, other, out)
				}
				if got := f.ok("", append(args, "--output", "json")...).stdout; got != jsonList {
					t.Fatalf("selection changed JSON output: got %q, want %q", got, jsonList)
				}
			})
		}
	}
}

// 'org use' writes config.json through a synced atomic replace: the file is
// private on Linux and macOS and no temporary file stays in the directory.
func TestOrgUseWritesPrivateSettingsWithoutLeftovers(t *testing.T) {
	f := newFixture(t)
	f.ok("", "org", "use", f.org)
	path := filepath.Join(f.cfg, configFile)
	b, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(b), f.org) {
		t.Fatalf("settings file = %q, %v", b, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", path, err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Fatalf("settings mode = %v, want 0600", got)
		}
	}
	entries, err := os.ReadDir(f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp") {
			t.Fatalf("temporary file left behind: %s", e.Name())
		}
	}
}

// An empty organization ID is a usage error in both credential modes. It must
// not reach the lookup or rewrite config.json; a nonempty ID still saves.
func TestOrgUseRejectsEmptyID(t *testing.T) {
	for _, mode := range []string{"logto", "api-key"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			if mode == "api-key" {
				f.env[EnvAPIKey] = f.srv.APIKey
			}
			path := filepath.Join(f.cfg, configFile)
			seed := []byte("{\"organization_id\":\"seeded-org\"}\n")
			if err := os.WriteFile(path, seed, 0o600); err != nil {
				t.Fatal(err)
			}
			r := f.run("", "org", "use", "")
			if r.code != ExitUsage || r.stdout != "" || !strings.Contains(r.stderr, "organization-id") {
				t.Fatalf("org use \"\" = %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
			}
			if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, seed) {
				t.Fatalf("config.json = %q, %v; want unchanged %q", got, err, seed)
			}
			f.ok("", "org", "use", f.org)
			if got, err := os.ReadFile(path); err != nil || !strings.Contains(string(got), f.org) {
				t.Fatalf("config.json after nonempty use = %q, %v", got, err)
			}
		})
	}
}

func TestOrgUseAndSettings(t *testing.T) {
	f := newFixture(t)
	other := f.srv.AddOrganization("other").GetOrganizationId()
	f.ok("", "org", "use", f.org)
	r := f.ok("", "org", "list")
	if !strings.Contains(r.stdout, "* ") && !strings.Contains(r.stdout, "*  ") {
		t.Fatalf("selected organization not marked: %s", r.stdout)
	}
	f.ok("", "member", "list")
	if r := f.run("", "org", "use", "missing"); r.code != ExitError {
		t.Fatalf("org use of an unknown organization = %d", r.code)
	}
	r = f.ok("", "--output", "json", "org-settings", "get")
	if strings.TrimSpace(r.stdout) != "{}" {
		t.Fatalf("settings = %s", r.stdout)
	}
	f.ok("", "org-settings", "set-dev-session-limit", "2")
	r = f.ok("", "org-settings", "get")
	if !strings.Contains(r.stdout, "max_dev_sessions_per_user: 2") {
		t.Fatalf("settings = %s", r.stdout)
	}
	f.ok("", "org-settings", "clear-dev-session-limit")
	if r := f.ok("", "org-settings", "get"); !strings.Contains(r.stdout, "none") {
		t.Fatalf("cleared settings = %s", r.stdout)
	}
	if r := f.run("", "org-settings", "set-dev-session-limit", "0"); r.code != ExitUsage {
		t.Fatalf("limit 0 = %d", r.code)
	}
	// SANDRUN_ORG and --org override the stored organization.
	f.env[EnvOrganization] = other
	r = f.ok("", "--output", "json", "member", "list")
	if !strings.Contains(r.stdout, other) {
		t.Fatalf("SANDRUN_ORG not used: %s", r.stdout)
	}
	r = f.ok("", "--org", f.org, "--output", "json", "member", "list")
	if !strings.Contains(r.stdout, f.org) {
		t.Fatalf("--org not used: %s", r.stdout)
	}
}

type organizationGetFixture struct {
	sandrunv1connect.UnimplementedOrganizationServiceHandler
	organization *sandrunv1.Organization
}

func (f organizationGetFixture) GetOrganization(context.Context, *connect.Request[sandrunv1.GetOrganizationRequest]) (*connect.Response[sandrunv1.GetOrganizationResponse], error) {
	return connect.NewResponse(&sandrunv1.GetOrganizationResponse{Organization: f.organization}), nil
}

func TestOrgSettingsGetOmittedFields(t *testing.T) {
	limit := int32(3)
	for _, tc := range []struct {
		name       string
		org        *sandrunv1.Organization
		wantCode   int
		wantText   string
		wantJSON   string
		wantStderr bool
	}{
		{name: "settings omitted", org: &sandrunv1.Organization{OrganizationId: "o"}, wantText: "max_dev_sessions_per_user: none\n", wantJSON: "{}"},
		{name: "organization omitted", wantCode: ExitError, wantStderr: true},
		{
			name:     "limit present",
			org:      &sandrunv1.Organization{OrganizationId: "o", Settings: &sandrunv1.OrganizationSettings{MaxDevSessionsPerUser: &limit}},
			wantText: "max_dev_sessions_per_user: 3\n",
			wantJSON: `{"max_dev_sessions_per_user":3}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			_, handler := sandrunv1connect.NewOrganizationServiceHandler(organizationGetFixture{organization: tc.org})
			srv := httptest.NewServer(handler)
			t.Cleanup(srv.Close)
			f.env[EnvOrganization] = f.org
			f.env[EnvAPIURL] = srv.URL
			f.httpClient = srv.Client()
			for _, format := range []string{"text", "json"} {
				args := []string{"org-settings", "get"}
				want := tc.wantText
				if format == "json" {
					args = append([]string{"--output", "json"}, args...)
					want = tc.wantJSON
					if want != "" {
						want += "\n"
					}
				}
				r := f.run("", args...)
				if r.code != tc.wantCode {
					t.Fatalf("%s: exit = %d, want %d: %s%s", format, r.code, tc.wantCode, r.stdout, r.stderr)
				}
				if tc.wantCode != 0 {
					want = ""
				}
				if r.stdout != want {
					t.Errorf("%s: stdout = %q, want %q", format, r.stdout, want)
				}
				if tc.wantStderr && r.stderr == "" {
					t.Errorf("%s: want an error on stderr", format)
				}
			}
		})
	}
}

func TestStatus(t *testing.T) {
	const (
		active  = sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE
		invalid = sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_INVALID
	)
	for _, tc := range []struct {
		name      string
		state     sandrunv1.OwnSandLinkState
		hasDevice bool
		wantText  string
	}{
		{name: "absent", wantText: "Devices\n  An admin must link an OwnSand organization to see devices."},
		{name: "invalid", state: invalid, wantText: "Devices\n  An admin must replace the OwnSand API key to see devices."},
		{name: "active with device", state: active, hasDevice: true, wantText: "mac-mini"},
		{name: "active without devices", state: active, wantText: "Devices (0)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.srv.AddRequest(&sandrunv1.Request{RequestId: "r1", OrganizationId: f.org, State: sandrunv1.RequestState_REQUEST_STATE_QUEUED, Kind: sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB})
			// Non-queued requests are open too. The status queue must list only the
			// queued request, so dropping the QUEUED state filter fails this test.
			notQueued := []string{"r-starting", "r-running"}
			f.srv.AddRequest(&sandrunv1.Request{RequestId: notQueued[0], OrganizationId: f.org, State: sandrunv1.RequestState_REQUEST_STATE_STARTING, Kind: sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB})
			f.srv.AddRequest(&sandrunv1.Request{RequestId: notQueued[1], OrganizationId: f.org, State: sandrunv1.RequestState_REQUEST_STATE_RUNNING, Kind: sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB})
			f.srv.AddRunner(&sandrunv1.Runner{RunnerId: "n1", OrganizationId: f.org, State: sandrunv1.RunnerState_RUNNER_STATE_BUSY})
			switch tc.state {
			case active:
				f.ok("fixture-key\n", "--org", f.org, "ownsand", "link", "--ownsand-org", "os-org")
			case invalid:
				// The shared fake provisions active links. Override the read to model an invalid link.
				proxyURL, err := url.Parse(f.srv.URL)
				if err != nil {
					t.Fatal(err)
				}
				const procedure = sandrunv1connect.OwnSandLinkServiceGetOwnSandLinkProcedure
				mux := http.NewServeMux()
				mux.Handle("/", httputil.NewSingleHostReverseProxy(proxyURL))
				mux.Handle(procedure, connect.NewUnaryHandler(procedure,
					func(context.Context, *connect.Request[sandrunv1.GetOwnSandLinkRequest]) (*connect.Response[sandrunv1.GetOwnSandLinkResponse], error) {
						return connect.NewResponse(&sandrunv1.GetOwnSandLinkResponse{
							Link: &sandrunv1.OwnSandLink{State: invalid},
						}), nil
					}))
				srv := httptest.NewUnstartedServer(mux)
				srv.Config.Protocols = new(http.Protocols)
				srv.Config.Protocols.SetUnencryptedHTTP2(true)
				srv.Start()
				t.Cleanup(srv.Close)
				f.env[EnvAPIURL] = srv.URL
			}
			if tc.hasDevice {
				f.srv.AddDevice(&sandrunv1.DeviceCapacity{OwnsandDeviceId: "d1", Name: "mac-mini", State: sandrunv1.DeviceState_DEVICE_STATE_ONLINE})
			}

			text := f.ok("", "--org", f.org, "status")
			for _, want := range []string{"1 queued", "busy: 1", "r1", "github-job", tc.wantText} {
				if !strings.Contains(text.stdout, want) {
					t.Errorf("status lacks %q: %s", want, text.stdout)
				}
			}
			for _, id := range notQueued {
				if strings.Contains(text.stdout, id) {
					t.Errorf("status lists non-queued request %q: %s", id, text.stdout)
				}
			}
			if tc.state == active && strings.Contains(text.stdout, "An admin") {
				t.Errorf("active status includes setup guidance: %s", text.stdout)
			}
			jsonResult := f.ok("", "--org", f.org, "--output", "json", "status")
			if text.stderr != "" || jsonResult.stderr != "" {
				t.Errorf("status wrote to stderr: text = %q, JSON = %q", text.stderr, jsonResult.stderr)
			}
			var got map[string]any
			if err := json.Unmarshal([]byte(jsonResult.stdout), &got); err != nil {
				t.Fatalf("decode status JSON %q: %v", jsonResult.stdout, err)
			}
			want := map[string]any{
				"queue": []any{map[string]any{
					"request_id": "r1", "organization_id": f.org, "state": "REQUEST_STATE_QUEUED", "kind": "WORKLOAD_KIND_GITHUB_JOB",
				}},
				"runners_by_state": map[string]any{"busy": float64(1)},
				"devices":          []any{},
			}
			wantCalls := 0
			if tc.state == active {
				wantCalls = 2
			} else {
				want["ownsand_link_required"] = true
			}
			if tc.hasDevice {
				want["devices"] = []any{map[string]any{"ownsand_device_id": "d1", "name": "mac-mini", "state": "DEVICE_STATE_ONLINE"}}
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("status JSON = %s, want %v", jsonResult.stdout, want)
			}
			if got := f.srv.Calls(sandrunv1connect.WorkServiceGetCapacityProcedure); got != wantCalls {
				t.Errorf("capacity calls = %d, want %d", got, wantCalls)
			}
		})
	}
}

func TestStatusRPCError(t *testing.T) {
	for _, tc := range []struct {
		procedure string
		code      connect.Code
	}{
		{sandrunv1connect.WorkServiceListRequestsProcedure, connect.CodeUnavailable},
		{sandrunv1connect.WorkServiceListRunnersProcedure, connect.CodeUnavailable},
		{sandrunv1connect.OwnSandLinkServiceGetOwnSandLinkProcedure, connect.CodeUnavailable},
		{sandrunv1connect.WorkServiceGetCapacityProcedure, connect.CodeUnavailable},
		{sandrunv1connect.WorkServiceGetCapacityProcedure, connect.CodeFailedPrecondition},
	} {
		for _, output := range []string{"text", "json"} {
			t.Run(tc.procedure+"/"+tc.code.String()+"/"+output, func(t *testing.T) {
				f := newFixture(t)
				f.ok("fixture-key\n", "--org", f.org, "ownsand", "link", "--ownsand-org", "os-org")
				const message = "status fixture failure"
				f.srv.Fail(tc.procedure, connect.NewError(tc.code, errors.New(message)))
				r := f.run("", "--org", f.org, "--output", output, "status")
				if r.code != ExitError || r.stdout != "" || !strings.Contains(r.stderr, tc.code.String()+": "+message) {
					t.Errorf("status exit = %d, stdout = %q, stderr = %q", r.code, r.stdout, r.stderr)
				}
			})
		}
	}
}

func TestRequestCancel(t *testing.T) {
	f := newFixture(t)
	f.srv.AddRequest(&sandrunv1.Request{RequestId: "r1", OrganizationId: f.org, State: sandrunv1.RequestState_REQUEST_STATE_QUEUED, Kind: sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB})
	if r := f.run("", "--org", f.org, "request", "cancel", "r1"); r.code != 0 {
		t.Fatalf("cancel = %d %s", r.code, r.stderr)
	}
	// The exit code alone passes for a no-op command, so read the request back
	// through the CLI and check the state change.
	got := f.ok("", "--org", f.org, "--output", "json", "request", "get", "r1")
	var request sandrunv1.Request
	if err := protojson.Unmarshal([]byte(got.stdout), &request); err != nil {
		t.Fatalf("decode request get output %q: %v", got.stdout, err)
	}
	if request.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED ||
		request.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER {
		t.Fatalf("request after cancel: state = %s, end reason = %s", request.GetState(), request.GetEndReason())
	}
}

func TestRunEscapesConnectErrorMessage(t *testing.T) {
	f := newFixture(t)
	f.env[EnvOrganization] = f.org
	f.srv.Fail(sandrunv1connect.DevSessionServiceGetDevSessionProcedure,
		connect.NewError(connect.CodeInternal, errors.New("sample\x1b\nmessage\u2028")))
	r := f.run("", "session", "get", "sample")
	const want = "error: internal: sample\\x1b\\nmessage\\u2028\n"
	if r.code != ExitError || r.stderr != want {
		t.Fatalf("session get exit = %d, stderr = %q, want exit %d and %q", r.code, r.stderr, ExitError, want)
	}
}

func TestSessionDownloadRejectsEmptyDestination(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.env[EnvOrganization] = f.org
	f.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected RPC: %s", r.URL.Path)
		return nil, errors.New("unexpected RPC")
	})}
	const marker = "keep"
	markerPath := filepath.Join(f.wd, "marker.txt")
	if err := os.WriteFile(markerPath, []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}

	r := f.run("", "session", "download", "session-id", "guest.txt", "")
	if r.code != ExitUsage || r.stdout != "" || !strings.Contains(r.stderr, "local-path must not be empty") {
		t.Errorf("download exit = %d, stdout = %q, stderr = %q, want an empty destination usage error", r.code, r.stdout, r.stderr)
	}
	entries, err := os.ReadDir(f.wd)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "marker.txt" {
		t.Errorf("working directory entries = %v, want only marker.txt", entries)
	}
	if data, err := os.ReadFile(markerPath); err != nil || string(data) != marker {
		t.Errorf("marker.txt = %q, error = %v, want %q", data, err, marker)
	}
}

func TestSessionDownloadEscapesGuestEntryNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake guest runs POSIX sh commands")
	}
	f := newFixture(t)
	f.srv.AddDevSessionProfile(f.org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, f.wd)
	f.env[EnvAPIKey] = f.srv.APIKey
	f.env[EnvOrganization] = f.org
	created := f.ok("", "--output", "json", "session", "create", "linux")
	var session sandrunv1.DevSession
	if err := protojson.Unmarshal([]byte(created.stdout), &session); err != nil {
		t.Fatal(err)
	}
	id := session.GetDevSessionId()

	const name = "café\x1b\x07\n\r\t.txt"
	const escaped = `café\x1b\x07\n\r\t.txt`
	f.ok("", "session", "exec", id, "--", "sh", "-c",
		`mkdir rejected warnings && ln -s ../outside-sample "rejected/$1" && mkfifo "warnings/$1"`, "fixture", name)

	const progress = "download: preparing\ndownload: downloading\ndownload: applying\n"
	rejected := f.run("", "session", "download", id, "rejected", "rejected-output")
	want := progress + "error: sandrun: the archive entry " + escaped + " is a symbolic link that resolves outside the destination\n"
	if rejected.code != ExitError || rejected.stderr != want {
		t.Fatalf("rejected exit = %d, stderr = %q, want exit %d and %q", rejected.code, rejected.stderr, ExitError, want)
	}

	const warningSuffix = ": skipped an archive entry of an unsupported type"
	warned := f.ok("", "session", "download", id, "warnings", "text-output")
	want = progress + "warning: " + escaped + warningSuffix + "\n"
	if warned.stderr != want {
		t.Fatalf("text stderr = %q, want %q", warned.stderr, want)
	}

	warned = f.ok("", "--output", "json", "session", "download", id, "warnings", "json-output")
	var download sandrun.DownloadResult
	if err := json.Unmarshal([]byte(warned.stdout), &download); err != nil {
		t.Fatal(err)
	}
	if warned.stderr != "" || !slices.Equal(download.Warnings, []string{name + warningSuffix}) {
		t.Fatalf("JSON download warnings = %q, stderr = %q", download.Warnings, warned.stderr)
	}
}

func TestSessionDownloadEscapesDestinationInSummary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake guest runs POSIX sh commands and Windows file names cannot hold a newline")
	}
	f := newFixture(t)
	f.srv.AddDevSessionProfile(f.org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, f.wd)
	f.env[EnvAPIKey] = f.srv.APIKey
	f.env[EnvOrganization] = f.org
	created := f.ok("", "--output", "json", "session", "create", "linux")
	var session sandrunv1.DevSession
	if err := protojson.Unmarshal([]byte(created.stdout), &session); err != nil {
		t.Fatal(err)
	}
	id := session.GetDevSessionId()
	f.ok("", "session", "exec", id, "--", "sh", "-c", `printf data > file.txt`)

	const textName, jsonName = "text\nout.txt", "json\nout.txt"
	text := f.ok("", "session", "download", id, "file.txt", textName)
	if want := "Downloaded 1 files (4 bytes) to " + filepath.Join(f.wd, `text\nout.txt`) + ".\n"; text.stdout != want {
		t.Errorf("text stdout = %q, want %q", text.stdout, want)
	}
	if data, err := os.ReadFile(filepath.Join(f.wd, textName)); err != nil || string(data) != "data" {
		t.Errorf("downloaded file = %q, error = %v, want data under the raw name", data, err)
	}

	r := f.ok("", "--output", "json", "session", "download", id, "file.txt", jsonName)
	var download sandrun.DownloadResult
	if err := json.Unmarshal([]byte(r.stdout), &download); err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(f.wd, jsonName); download.LocalPath != want {
		t.Errorf("JSON LocalPath = %q, want %q", download.LocalPath, want)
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

func TestSessionCommands(t *testing.T) {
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
