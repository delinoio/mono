// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/delinoio/mono/go/sandrun"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// wireRecorder wraps a client transport and keeps the raw result of every
// JSON-RPC response, so a test sees the numbers as the server wrote them.
// The MCP client decodes structuredContent into float64 values, which hides
// the rounding that this test guards against.
type wireRecorder struct {
	mcp.Transport
	mu      sync.Mutex
	results []json.RawMessage
}

func (r *wireRecorder) Connect(ctx context.Context) (mcp.Connection, error) {
	conn, err := r.Transport.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &wireConnection{Connection: conn, recorder: r}, nil
}

func (r *wireRecorder) last(t *testing.T) json.RawMessage {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.results) == 0 {
		t.Fatal("no response recorded")
	}
	return r.results[len(r.results)-1]
}

type wireConnection struct {
	mcp.Connection
	recorder *wireRecorder
}

func (c *wireConnection) Read(ctx context.Context) (jsonrpc.Message, error) {
	msg, err := c.Connection.Read(ctx)
	if res, ok := msg.(*jsonrpc.Response); ok && err == nil && res.Error == nil {
		c.recorder.mu.Lock()
		c.recorder.results = append(c.recorder.results, bytes.Clone(res.Result))
		c.recorder.mu.Unlock()
	}
	return msg, err
}

// wireRange and wireExec decode an exec result with json.RawMessage fields,
// which keep each integer token as the server wrote it. A json.Number field
// does not: it also accepts a quoted number and drops the quotes.
type wireRange struct {
	From json.RawMessage `json:"from"`
	To   json.RawMessage `json:"to"`
}

type wireOutput struct {
	From    json.RawMessage `json:"from"`
	To      json.RawMessage `json:"to"`
	Omitted *wireRange      `json:"omitted"`
}

type wireExec struct {
	Stdout           wireOutput      `json:"stdout"`
	Stderr           wireOutput      `json:"stderr"`
	NextStdoutOffset json.RawMessage `json:"next_stdout_offset"`
	NextStderrOffset json.RawMessage `json:"next_stderr_offset"`
	OutputTruncated  []struct {
		MissingStdout *wireRange `json:"missing_stdout"`
		MissingStderr *wireRange `json:"missing_stderr"`
	} `json:"output_truncated"`
}

// isExactToken reports whether raw is the unquoted JSON number token of want.
func isExactToken(raw json.RawMessage, want int64) bool {
	return string(raw) == strconv.FormatInt(want, 10)
}

func decodeWireExec(t *testing.T, raw []byte) wireExec {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	var w wireExec
	if err := dec.Decode(&w); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return w
}

// TestExactTokenRequiresUnquotedNumber is the control of the token assertion:
// the decoded fields must reject a quoted number that has the correct digits.
func TestExactTokenRequiresUnquotedNumber(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, doc string
		want      bool
	}{
		{name: "number", doc: `{"next_stdout_offset":9223372036854775807}`, want: true},
		{name: "quoted number", doc: `{"next_stdout_offset":"9223372036854775807"}`},
		{name: "rounded number", doc: `{"next_stdout_offset":9223372036854776000}`},
		{name: "missing field", doc: `{}`},
	} {
		w := decodeWireExec(t, []byte(tc.doc))
		if got := isExactToken(w.NextStdoutOffset, math.MaxInt64); got != tc.want {
			t.Errorf("%s: isExactToken(%s) = %t, want %t", tc.name, w.NextStdoutOffset, got, tc.want)
		}
	}
}

// attachWait bounds how long a subtest waits for the synthetic upstream to
// record an attach request after a successful tool result.
const attachWait = 5 * time.Second

// attachRequest holds the stdout and stderr offsets of one attach request.
type attachRequest struct{ stdout, stderr int64 }

// nextAttach returns the next attach request that the synthetic upstream
// recorded. Its error names the tool call when no request arrives within wait
// or ctx ends first.
func nextAttach(ctx context.Context, attached <-chan attachRequest, wait time.Duration, label string) (attachRequest, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case got := <-attached:
		return got, nil
	case <-timer.C:
		return attachRequest{}, fmt.Errorf("%s did not attach upstream within %s", label, wait)
	case <-ctx.Done():
		return attachRequest{}, fmt.Errorf("%s did not attach upstream before the test ended", label)
	}
}

// awaitAttach is nextAttach that fails the test on error.
func awaitAttach(t *testing.T, attached <-chan attachRequest, wait time.Duration, label string) attachRequest {
	t.Helper()
	got, err := nextAttach(t.Context(), attached, wait, label)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// TestNextAttachFailsFastWithoutObservation is the control of the bounded
// wait: a successful tool result without an attach request must fail quickly
// and name the tool call.
func TestNextAttachFailsFastWithoutObservation(t *testing.T) {
	t.Parallel()
	start := time.Now()
	_, err := nextAttach(t.Context(), make(chan attachRequest), 10*time.Millisecond, "control exec_output")
	if err == nil || !strings.Contains(err.Error(), "control exec_output") {
		t.Fatalf("nextAttach error = %v, want one that names the tool call", err)
	}
	if elapsed := time.Since(start); elapsed > attachWait {
		t.Fatalf("nextAttach took %s, want under %s", elapsed, attachWait)
	}
}

// TestExecOutputKeepsExactIntegers checks that the structured content and the
// text fallback of exec_output keep every byte offset and range exactly,
// including values above 2^53, as an unquoted JSON number, and that a returned
// offset token read back unchanged names the same byte position. exec and the other tools share the addTool wrapper
// that restores the exact output.
func TestExecOutputKeepsExactIntegers(t *testing.T) {
	t.Parallel()

	const (
		headLen  = 2 // Bytes lost before the first kept chunk.
		chunkLen = 40000
	)
	attached := make(chan attachRequest, 16)
	type request = attachRequest
	_, handler := sandrunv1connect.NewDevSessionServiceHandler(execStreamFixture{
		attach: func(_ context.Context, req *sandrunv1.AttachDevSessionExecRequest, stream *connect.ServerStream[sandrunv1.AttachDevSessionExecResponse]) error {
			so, se := req.GetStdoutOffset(), req.GetStderrOffset()
			attached <- request{so, se}
			send := func(ev *sandrunv1.DevSessionExecEvent) error {
				return stream.Send(&sandrunv1.AttachDevSessionExecResponse{Event: ev})
			}
			exited := &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Exited{
				Exited: &sandrunv1.DevSessionExecExited{Status: &sandrunv1.DevSessionExecExited_ExitCode{}},
			}}
			// A request at the end of the synthetic output gets no more bytes:
			// adding the fixed lengths would wrap the int64 offsets of the reply.
			if so > math.MaxInt64-headLen-chunkLen || se > math.MaxInt64-6 {
				return send(exited)
			}
			// Skip headLen stdout bytes and 3 stderr bytes, then send a chunk
			// that is longer than the preview, so the result has an omitted range.
			if err := send(&sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_OutputTruncated{
				OutputTruncated: &sandrunv1.DevSessionExecOutputTruncated{StdoutOffset: so + headLen, StderrOffset: se + 3},
			}}); err != nil {
				return err
			}
			if err := send(&sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Stdout{
				Stdout: &sandrunv1.DevSessionExecOutput{Offset: so + headLen, Data: bytes.Repeat([]byte("a"), chunkLen)},
			}}); err != nil {
				return err
			}
			if err := send(&sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Stderr{
				Stderr: &sandrunv1.DevSessionExecOutput{Offset: se + 3, Data: []byte("xyz")},
			}}); err != nil {
				return err
			}
			return send(exited)
		},
	})
	upstream := httptest.NewUnstartedServer(handler)
	upstream.Config.Protocols = new(http.Protocols)
	upstream.Config.Protocols.SetUnencryptedHTTP2(true)
	upstream.Start()
	t.Cleanup(upstream.Close)

	s := New(Config{
		Client: func(context.Context) (*sandrun.Client, error) {
			return sandrun.New(sandrun.Options{BaseURL: upstream.URL, APIKey: "test-key"})
		},
		OrganizationID: "test-org",
		LookupEnv:      func(string) (string, bool) { return "", false },
		WorkDir:        t.TempDir(),
	})
	t.Cleanup(s.Close)
	st, ct := mcp.NewInMemoryTransports()
	if _, err := s.Connect(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	wire := &wireRecorder{Transport: ct}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), wire, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })

	const two53 = int64(1) << 53
	for _, tc := range []struct {
		name           string
		stdout, stderr int64
	}{
		{name: "small offsets", stdout: 1, stderr: 2},
		{name: "below 2^53", stdout: two53 - 100000, stderr: two53 - 100000},
		{name: "around 2^53", stdout: two53 - 1, stderr: two53 - 3},
		{name: "above 2^53", stdout: two53 + 5, stderr: 3*two53 + 1},
		{name: "int64 limit", stdout: math.MaxInt64 - chunkLen - headLen, stderr: math.MaxInt64 - 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The expected values come from the fixture arithmetic, not from the server.
			want := map[string]int64{
				"stdout.from": tc.stdout, "stdout.to": tc.stdout + headLen + chunkLen,
				"stdout.omitted.from": tc.stdout + headLen + headBytes, "stdout.omitted.to": tc.stdout + headLen + chunkLen - tailBytes,
				"stderr.from": tc.stderr, "stderr.to": tc.stderr + 3 + 3,
				"next_stdout_offset": tc.stdout + headLen + chunkLen, "next_stderr_offset": tc.stderr + 6,
				"missing_stdout.from": tc.stdout, "missing_stdout.to": tc.stdout + headLen,
				"missing_stderr.from": tc.stderr, "missing_stderr.to": tc.stderr + 3,
			}
			args := json.RawMessage(`{"session_id":"test-session","exec_id":"test-exec","stdout_offset":` +
				strconv.FormatInt(tc.stdout, 10) + `,"stderr_offset":` + strconv.FormatInt(tc.stderr, 10) + `}`)
			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "exec_output", Arguments: args})
			if err != nil {
				t.Fatal(err)
			}
			if res.IsError {
				t.Fatalf("exec_output error: %+v", res.Content)
			}
			if got := awaitAttach(t, attached, attachWait, "first exec_output"); got != (request{tc.stdout, tc.stderr}) {
				t.Fatalf("Attach offsets = %+v, want %d and %d", got, tc.stdout, tc.stderr)
			}

			var envelope struct {
				StructuredContent json.RawMessage `json:"structuredContent"`
				Content           []struct {
					Text string `json:"text"`
				} `json:"content"`
			}
			if err := json.Unmarshal(wire.last(t), &envelope); err != nil {
				t.Fatal(err)
			}
			if len(envelope.Content) != 1 {
				t.Fatalf("content = %+v, want one text block", envelope.Content)
			}
			// The text fallback holds the same document as structuredContent.
			if envelope.Content[0].Text != string(envelope.StructuredContent) {
				t.Error("text fallback differs from structuredContent")
			}
			for _, source := range []struct {
				name string
				raw  []byte
			}{
				{"structuredContent", envelope.StructuredContent},
				{"text", []byte(envelope.Content[0].Text)},
			} {
				w := decodeWireExec(t, source.raw)
				if len(w.OutputTruncated) != 1 || w.OutputTruncated[0].MissingStdout == nil || w.OutputTruncated[0].MissingStderr == nil || w.Stdout.Omitted == nil {
					t.Fatalf("%s lacks the expected ranges", source.name)
				}
				got := map[string]json.RawMessage{
					"stdout.from": w.Stdout.From, "stdout.to": w.Stdout.To,
					"stdout.omitted.from": w.Stdout.Omitted.From, "stdout.omitted.to": w.Stdout.Omitted.To,
					"stderr.from": w.Stderr.From, "stderr.to": w.Stderr.To,
					"next_stdout_offset": w.NextStdoutOffset, "next_stderr_offset": w.NextStderrOffset,
					"missing_stdout.from": w.OutputTruncated[0].MissingStdout.From, "missing_stdout.to": w.OutputTruncated[0].MissingStdout.To,
					"missing_stderr.from": w.OutputTruncated[0].MissingStderr.From, "missing_stderr.to": w.OutputTruncated[0].MissingStderr.To,
				}
				for field, wantValue := range want {
					if !isExactToken(got[field], wantValue) {
						t.Errorf("%s %s = %s, want %d", source.name, field, got[field], wantValue)
					}
				}
			}

			// A returned offset names the same byte position when read back.
			w := decodeWireExec(t, envelope.StructuredContent)
			back := json.RawMessage(`{"session_id":"test-session","exec_id":"test-exec","stdout_offset":` +
				string(w.NextStdoutOffset) + `,"stderr_offset":` + string(w.NextStderrOffset) + `}`)
			if res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "exec_output", Arguments: back}); err != nil || res.IsError {
				t.Fatalf("exec_output with the returned offsets = %+v, %v", res, err)
			}
			if got := awaitAttach(t, attached, attachWait, "round-trip exec_output"); got != (request{want["next_stdout_offset"], want["next_stderr_offset"]}) {
				t.Errorf("Attach offsets after the round trip = %+v, want %d and %d", got, want["next_stdout_offset"], want["next_stderr_offset"])
			}
		})
	}
}

// TestExactJSONMatchesSDKFormat checks that exactJSON writes the same
// document as the SDK for small numbers, so a client sees no change for them.
func TestExactJSONMatchesSDKFormat(t *testing.T) {
	t.Parallel()
	exit := int64(3)
	in := execResult{
		ExecID: "e<>&", ExitCode: &exit, Stdout: Output{Text: "é\n", To: 2}, NextStdoutOffset: 2,
		OutputTruncated: []Truncated{{MissingStdout: &sandrun.ByteRange{From: 1, To: 2}}},
	}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(generic) // The SDK's float64 round trip.
	if err != nil {
		t.Fatal(err)
	}
	if got := exactJSON(in); string(got) != string(want) {
		t.Fatalf("exactJSON = %s, want %s", got, want)
	}
	if got := exactJSON(math.NaN()); got != nil {
		t.Fatalf("exactJSON(NaN) = %s, want nil", got)
	}
	const wantMax = `{"n":9223372036854775807}`
	if got := exactJSON(map[string]int64{"n": math.MaxInt64}); string(got) != wantMax {
		t.Fatalf("exactJSON = %s, want %s", got, wantMax)
	}
}
