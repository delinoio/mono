// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
)

// rpcRecord is one debug record that logRPC wrote.
type rpcRecord struct {
	message   string
	procedure string
	code      string
	text      string
}

// rpcRecorder is a goroutine-safe slog handler that keeps the RPC records of
// a test client. It keeps the rendered attributes of every record so that a
// test can check that no credential or content reached the log.
type rpcRecorder struct {
	mu      sync.Mutex
	records []rpcRecord
}

func (h *rpcRecorder) Enabled(context.Context, slog.Level) bool { return true }
func (h *rpcRecorder) WithAttrs([]slog.Attr) slog.Handler       { return h }
func (h *rpcRecorder) WithGroup(string) slog.Handler            { return h }

func (h *rpcRecorder) Handle(_ context.Context, record slog.Record) error {
	rec := rpcRecord{message: record.Message}
	var text strings.Builder
	text.WriteString(record.Message)
	record.Attrs(func(attr slog.Attr) bool {
		fmt.Fprintf(&text, " %s=%s", attr.Key, attr.Value.String())
		switch attr.Key {
		case "rpc":
			rec.procedure = attr.Value.String()
		case "code":
			rec.code = attr.Value.String()
		}
		return true
	})
	rec.text = text.String()
	h.mu.Lock()
	h.records = append(h.records, rec)
	h.mu.Unlock()
	return nil
}

// forMethod returns the records of the relay RPC with this method name.
func (h *rpcRecorder) forMethod(method string) []rpcRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []rpcRecord
	for _, rec := range h.records {
		if strings.HasPrefix(rec.message, "ownsand rpc") && strings.HasSuffix(rec.procedure, "/"+method) {
			out = append(out, rec)
		}
	}
	return out
}

func (h *rpcRecorder) all() []rpcRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]rpcRecord(nil), h.records...)
}

// recordRPCs makes the client keep its debug records in the returned recorder.
func recordRPCs(c *Client) *rpcRecorder {
	h := &rpcRecorder{}
	c.logger = slog.New(h)
	return h
}

// requireNoSecrets fails if a record contains a credential or a payload.
func requireNoSecrets(t *testing.T, h *rpcRecorder, secrets ...string) {
	t.Helper()
	for _, rec := range h.all() {
		for _, secret := range append(secrets, testAPIKey) {
			if strings.Contains(rec.text, secret) {
				t.Fatalf("log record %q contains %q", rec.text, secret)
			}
		}
	}
}

// requireOneRecordPerCall checks that every relay call of the method logged
// exactly one record, and returns the records in call order.
func requireOneRecordPerCall(t *testing.T, cp *fakeCP, h *rpcRecorder, method string) []rpcRecord {
	t.Helper()
	recs := h.forMethod(method)
	if calls := cp.relayCount(method); calls == 0 || len(recs) != calls {
		t.Fatalf("%s: %d relay calls and %d log records, want one record per call: %+v", method, calls, len(recs), recs)
	}
	return recs
}

const streamLogPayload = "payload-must-not-be-logged"

// A relay stream that the SDK stops at its terminal event is never read to
// its end, so the stream close must log the call once.
func TestRelayStreamStoppedAtTerminalEventLogsOnce(t *testing.T) {
	t.Parallel()
	t.Run("exec", func(t *testing.T) {
		cp := newFakeCP(t)
		cp.agent.run = func(_ []string, e *fakeExec) {
			e.write(0, []byte(streamLogPayload))
			e.finish(exitedEvent(0))
		}
		c := cp.client(t, TransportRelay)
		logs := recordRPCs(c)
		if _, err := cp.handle(t, c).Exec(t.Context(), ExecParams{Command: []string{"run"}}); err != nil {
			t.Fatal(err)
		}
		recs := requireOneRecordPerCall(t, cp, logs, "Exec")
		if len(recs) != 1 || recs[0].message != "ownsand rpc" || recs[0].code != "" {
			t.Fatalf("records = %+v, want one successful record", recs)
		}
		requireNoSecrets(t, logs, streamLogPayload)
	})
	t.Run("attach exec", func(t *testing.T) {
		cp := newFakeCP(t)
		cp.agent.run = func(_ []string, e *fakeExec) {
			e.write(0, []byte(streamLogPayload))
			e.finish(exitedEvent(0))
		}
		res, err := cp.handle(t, cp.client(t, TransportRelay)).Exec(t.Context(), ExecParams{Command: []string{"run"}})
		if err != nil {
			t.Fatal(err)
		}
		c := cp.client(t, TransportRelay)
		logs := recordRPCs(c)
		if _, err := cp.handle(t, c).AttachExec(t.Context(), res.ExecID, AttachParams{}); err != nil {
			t.Fatal(err)
		}
		// The first client made the Exec call; this client made only the attach.
		if got := len(logs.forMethod("Exec")); got != 0 {
			t.Fatalf("the attach client logged %d Exec records", got)
		}
		recs := requireOneRecordPerCall(t, cp, logs, "AttachExec")
		if len(recs) != 1 || recs[0].message != "ownsand rpc" || recs[0].code != "" {
			t.Fatalf("records = %+v, want one successful record", recs)
		}
		requireNoSecrets(t, logs, streamLogPayload)
	})
	t.Run("read file", func(t *testing.T) {
		cp := newFakeCP(t)
		cp.agent.setFile("/f", []byte(streamLogPayload))
		c := cp.client(t, TransportRelay)
		logs := recordRPCs(c)
		if _, err := cp.handle(t, c).ReadFile(t.Context(), "/f", io.Discard); err != nil {
			t.Fatal(err)
		}
		recs := requireOneRecordPerCall(t, cp, logs, "ReadFile")
		if len(recs) != 1 || recs[0].message != "ownsand rpc" || recs[0].code != "" {
			t.Fatalf("records = %+v, want one successful record", recs)
		}
		requireNoSecrets(t, logs, streamLogPayload)
	})
}

// A stream that ends before the SDK stops it still logs exactly once: the
// close after the end or error that Receive already logged adds no record.
func TestRelayStreamEndOrWireErrorLogsOnce(t *testing.T) {
	t.Parallel()
	t.Run("eof", func(t *testing.T) {
		// The relay ends the first Exec call without any event, so Receive
		// returns EOF. The SDK then retries; each call logs one record.
		cp := newFakeCP(t)
		cp.agent.run = lineRun(1, 0)
		cp.relayScript = func(method string, n int) relayAction {
			if method == "Exec" && n == 1 {
				return relayAction{noAccept: true}
			}
			return relayAction{}
		}
		c := cp.client(t, TransportRelay)
		logs := recordRPCs(c)
		if _, err := cp.handle(t, c).Exec(t.Context(), ExecParams{Command: []string{"run"}}); err != nil {
			t.Fatal(err)
		}
		recs := requireOneRecordPerCall(t, cp, logs, "Exec")
		if len(recs) < 2 {
			t.Fatalf("%d Exec records, want at least the EOF call and the retry", len(recs))
		}
		for _, rec := range recs {
			if rec.message != "ownsand rpc" || rec.code != "" {
				t.Fatalf("record %+v, want a successful record: EOF is not a failure", rec)
			}
		}
	})
	t.Run("wire error", func(t *testing.T) {
		cp := newFakeCP(t)
		cp.relayScript = func(method string, _ int) relayAction {
			if method == "ReadFile" {
				return relayAction{err: connect.NewError(connect.CodeInvalidArgument, errors.New("bad read"))}
			}
			return relayAction{}
		}
		cp.agent.setFile("/f", []byte(streamLogPayload))
		c := cp.client(t, TransportRelay)
		logs := recordRPCs(c)
		if _, err := cp.handle(t, c).ReadFile(t.Context(), "/f", io.Discard); err == nil {
			t.Fatal("ReadFile succeeded, want the relay error")
		}
		recs := requireOneRecordPerCall(t, cp, logs, "ReadFile")
		for _, rec := range recs {
			if rec.message != "ownsand rpc failed" || rec.code != connect.CodeInvalidArgument.String() {
				t.Fatalf("record %+v, want a failed record with code invalid_argument", rec)
			}
		}
		requireNoSecrets(t, logs, streamLogPayload)
	})
}
