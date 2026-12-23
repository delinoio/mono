// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/sandrun"
	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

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

// interruptDelay is how long interruptExecOutput waits, after the write that
// completes the output, before it cancels the context.
//
// The CLI runs each output write in its own goroutine and gives up on the
// write when the context ends (cancelableWriter). A cancellation from inside
// Write races with the write result: the CLI can abandon a write that has
// already reached the buffer, and then its offset stays at the last
// acknowledged byte. The test then saw "--stderr-offset 0" instead of
// "--stderr-offset 2" in the attach hint. Canceling after the write returned,
// and after the CLI acknowledged the event, tests the offsets of an
// acknowledged event. The delay is far above the time that the CLI needs to
// acknowledge an event, and the test context allows ten seconds.
const interruptDelay = 250 * time.Millisecond

type interruptExecOutput struct {
	bytes.Buffer
	cancel   context.CancelFunc
	canceled bool
}

func (w *interruptExecOutput) Write(p []byte) (int, error) {
	n, err := w.Buffer.Write(p)
	// Writes run one after the other: the CLI waits for each one before it
	// handles the next event, so no lock is needed.
	if !w.canceled && bytes.Contains(w.Bytes(), []byte(`"event":"stdout"`)) && bytes.Contains(w.Bytes(), []byte(`"event":"stderr"`)) {
		w.canceled = true
		time.AfterFunc(interruptDelay, w.cancel)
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
