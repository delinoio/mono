// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

// rpcRecord is one `rpc` log record.
type rpcRecord struct {
	Procedure  string `json:"procedure"`
	Code       string `json:"code"`
	UserID     string `json:"user_id"`
	DurationMS *int64 `json:"duration_ms"`
}

// rpcRecords returns the `rpc` records of one procedure from the JSON logs.
func rpcRecords(t *testing.T, env *testenv.Env, procedure string) []rpcRecord {
	t.Helper()
	var out []rpcRecord
	for _, line := range strings.Split(env.Logs.String(), "\n") {
		if line == "" {
			continue
		}
		var rec struct {
			Msg string `json:"msg"`
			rpcRecord
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line is not JSON: %q: %v", line, err)
		}
		if rec.Msg == "rpc" && rec.Procedure == procedure {
			out = append(out, rec.rpcRecord)
		}
	}
	return out
}

// wantOneRPCRecord checks that a procedure wrote exactly one `rpc` record with
// the code, an empty user_id and a duration.
func wantOneRPCRecord(t *testing.T, env *testenv.Env, label, procedure, code string) {
	t.Helper()
	records := rpcRecords(t, env, procedure)
	if len(records) != 1 {
		t.Errorf("%s: %d rpc records for %s, want 1:\n%s", label, len(records), procedure, env.Logs.String())
		return
	}
	if got := records[0]; got.Code != code || got.UserID != "" || got.DurationMS == nil {
		t.Errorf("%s: rpc record %+v, want code %q, empty user_id and a duration_ms", label, got, code)
	}
}

// grpcWebFrameHeader is a gRPC or gRPC-Web message frame header that announces
// length bytes of message without sending them.
func grpcWebFrameHeader(length uint32) []byte {
	header := make([]byte, 5)
	binary.BigEndian.PutUint32(header[1:], length)
	return header
}

// logsHoldPayload reports whether any key or value of the JSON log records, at
// any nesting, holds the payload bytes. A search of the raw output is not
// enough: the JSON handler escapes control characters, writes U+FFFD for each
// invalid UTF-8 byte of a string and writes a byte slice as base64.
func logsHoldPayload(t *testing.T, logs string, payload []byte) bool {
	t.Helper()
	asString := string([]rune(string(payload)))
	holds := func(s string) bool {
		if strings.Contains(s, asString) {
			return true
		}
		decoded, err := base64.StdEncoding.DecodeString(s)
		return err == nil && bytes.Contains(decoded, payload)
	}
	var walk func(value any) bool
	walk = func(value any) bool {
		switch v := value.(type) {
		case string:
			return holds(v)
		case []any:
			return slices.ContainsFunc(v, walk)
		case map[string]any:
			for key, child := range v {
				if holds(key) || walk(child) {
					return true
				}
			}
		}
		return false
	}
	for line := range strings.SplitSeq(logs, "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("log line is not JSON: %q: %v", line, err)
		}
		if walk(record) {
			return true
		}
	}
	return false
}

func TestRPCRecordPayloadDetection(t *testing.T) {
	t.Parallel()
	payload := []byte{0x0f, 0xff, 0xff, 0xff}
	body := append(append([]byte("before"), payload...), "after"...)
	logged := func(attr slog.Attr) string {
		var out bytes.Buffer
		slog.New(slog.NewJSONHandler(&out, nil)).Info("rpc", attr)
		return out.String()
	}
	for name, attr := range map[string]slog.Attr{
		"string":                slog.String("body", string(payload)),
		"string within a value": slog.String("body", string(body)),
		"byte slice":            slog.Any("body", payload),
		"byte slice with more":  slog.Any("body", body),
		"grouped string":        slog.Group("request", slog.String("body", string(payload))),
		"nested byte slice":     slog.Any("request", []any{map[string]any{"body": payload}}),
	} {
		if !logsHoldPayload(t, logged(attr), payload) {
			t.Errorf("%s: the payload was not detected in %s", name, logged(attr))
		}
	}
	metadata := logged(slog.Group("request", slog.String("procedure", "/s/M"), slog.Int("bytes", len(payload))))
	if logsHoldPayload(t, metadata, payload) {
		t.Errorf("metadata only: a payload was detected in %s", metadata)
	}
}

// TestRPCRecordForEarlyFailures checks that a request which connect-go rejects
// before it runs the interceptors (an undecodable message, a message over the
// read limit) writes exactly one `rpc` record, without an authentication
// rejection record, for every procedure.
func TestRPCRecordForEarlyFailures(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	oversized := make([]byte, 2*requestLimit)
	// Field 1 with the wire type 7 does not exist, so the message is invalid.
	garbage := []byte{0x0f, 0xff, 0xff, 0xff}

	for _, procedure := range procedures(t) {
		status, body := post(t, env, procedure, "application/proto", "", oversized, int64(len(oversized)))
		wantResourceExhausted(t, procedure+" oversized", status, body)
		wantOneRPCRecord(t, env, procedure+" oversized", procedure, "resource_exhausted")
	}
	// An invalid message is a second request to the same procedure, so
	// count the records of a procedure that no request above used twice.
	invalidProcedure := "/delino.accounts.v1.UsageService/ListBillingStatusChanges"
	before := len(rpcRecords(t, env, invalidProcedure))
	status, body := post(t, env, invalidProcedure, "application/proto", "", garbage, int64(len(garbage)))
	if status != http.StatusBadRequest || !strings.Contains(body, `"code":"invalid_argument"`) {
		t.Errorf("invalid message: status %d body %q, want 400 invalid_argument", status, body)
	}
	records := rpcRecords(t, env, invalidProcedure)
	if len(records) != before+1 {
		t.Fatalf("invalid message: %d rpc records, want %d:\n%s", len(records), before+1, env.Logs.String())
	}
	if got := records[len(records)-1]; got.Code != "invalid_argument" || got.UserID != "" || got.DurationMS == nil {
		t.Errorf("invalid message: rpc record %+v, want invalid_argument, empty user_id and a duration_ms", got)
	}

	// The protocol of the request does not change the logged code.
	grpcWebProcedure := "/delino.accounts.v1.CreditService/GetBalance"
	before = len(rpcRecords(t, env, grpcWebProcedure))
	frame := grpcWebFrameHeader(2 * requestLimit)
	post(t, env, grpcWebProcedure, "application/grpc-web+proto", "", frame, int64(len(frame)))
	records = rpcRecords(t, env, grpcWebProcedure)
	if len(records) != before+1 || records[len(records)-1].Code != "resource_exhausted" {
		t.Errorf("grpc-web oversized message: rpc records %+v, want one more resource_exhausted record", records)
	}

	// A native gRPC response carries its status in a trailer, not in the
	// body, and the logged code must still be the actual status.
	grpcProcedure := "/delino.accounts.v1.CreditService/ListLedgerEntries"
	before = len(rpcRecords(t, env, grpcProcedure))
	frame = grpcWebFrameHeader(2 * requestLimit)
	post(t, env, grpcProcedure, "application/grpc", "", frame, int64(len(frame)))
	records = rpcRecords(t, env, grpcProcedure)
	if len(records) != before+1 {
		t.Fatalf("grpc oversized message: %d rpc records, want %d:\n%s", len(records), before+1, env.Logs.String())
	}
	if got := records[len(records)-1]; got.Code != "resource_exhausted" || got.UserID != "" || got.DurationMS == nil {
		t.Errorf("grpc oversized message: rpc record %+v, want resource_exhausted, empty user_id and a duration_ms", got)
	}
	grpcInvalidProcedure := "/delino.accounts.v1.CreditService/GetSubscription"
	before = len(rpcRecords(t, env, grpcInvalidProcedure))
	frame = append(grpcWebFrameHeader(uint32(len(garbage))), garbage...)
	post(t, env, grpcInvalidProcedure, "application/grpc", "", frame, int64(len(frame)))
	records = rpcRecords(t, env, grpcInvalidProcedure)
	if len(records) != before+1 {
		t.Fatalf("grpc invalid message: %d rpc records, want %d:\n%s", len(records), before+1, env.Logs.String())
	}
	if got := records[len(records)-1]; got.Code != "invalid_argument" || got.UserID != "" || got.DurationMS == nil {
		t.Errorf("grpc invalid message: rpc record %+v, want invalid_argument, empty user_id and a duration_ms", got)
	}

	// An unknown path under a service prefix is not a procedure.
	unknown := "/delino.accounts.v1.CreditService/NoSuchProcedure"
	if status, _ := post(t, env, unknown, "application/proto", "", garbage, int64(len(garbage))); status != http.StatusNotFound {
		t.Errorf("unknown procedure: status %d, want 404", status)
	}
	if records := rpcRecords(t, env, unknown); len(records) != 0 {
		t.Errorf("unknown procedure wrote rpc records: %+v", records)
	}

	// The requests were rejected before authentication, and the log holds no
	// request body.
	logs := env.Logs.String()
	if strings.Contains(logs, "auth_rejected") {
		t.Errorf("an early failure reached the authentication interceptor:\n%s", logs)
	}
	if logsHoldPayload(t, logs, garbage) {
		t.Errorf("the log holds a request body:\n%s", logs)
	}
}

// TestRPCRecordIsWrittenOnce checks that a request which reaches the
// interceptors still writes one `rpc` record: a rejected call, a successful
// call and an application error.
func TestRPCRecordIsWrittenOnce(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	const listProcedure = "/delino.accounts.v1.BillingAccountService/ListBillingAccounts"
	const getProcedure = "/delino.accounts.v1.BillingAccountService/GetBillingAccount"

	// Rejected by the authentication interceptor: no token.
	_, err := env.Client("").ListBillingAccounts(ctx(), connect.NewRequest(&accountsv1.ListBillingAccountsRequest{}))
	wantCode(t, err, connect.CodeUnauthenticated)
	wantOneRPCRecord(t, env, "unauthenticated", listProcedure, "unauthenticated")

	// Success.
	client := env.Client(env.Issuer.UserToken(t, "user-once"))
	if _, err := client.ListBillingAccounts(ctx(), connect.NewRequest(&accountsv1.ListBillingAccountsRequest{})); err != nil {
		t.Fatalf("ListBillingAccounts: %v", err)
	}
	records := rpcRecords(t, env, listProcedure)
	if len(records) != 2 || records[1].Code != "ok" || records[1].UserID != "user-once" {
		t.Errorf("rpc records %+v, want the unauthenticated record and one ok record for user-once", records)
	}

	// Application error from the handler.
	_, err = client.GetBillingAccount(ctx(), connect.NewRequest(&accountsv1.GetBillingAccountRequest{BillingAccountId: "no-such-account"}))
	if err == nil {
		t.Fatal("GetBillingAccount of an unknown account succeeded")
	}
	records = rpcRecords(t, env, getProcedure)
	if len(records) != 1 || records[0].Code != connect.CodeOf(err).String() || records[0].UserID != "user-once" {
		t.Errorf("rpc records %+v, want one %s record for user-once", records, connect.CodeOf(err))
	}
}
