// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// rejectedWire is the wire protocol of a rejected body fixture.
type rejectedWire int

const (
	rejectedConnectUnary rejectedWire = iota
	rejectedConnectStream
	rejectedGRPC
	rejectedGRPCWeb
)

// envelope frames msg like a Connect streaming or gRPC message.
func envelope(flags byte, msg []byte) []byte {
	out := make([]byte, 5, 5+len(msg))
	out[0] = flags
	binary.BigEndian.PutUint32(out[1:], uint32(len(msg)))
	return append(out, msg...)
}

// clientCode returns the Connect code that the client of the fixture received.
// It reads the status the way the protocol's client does, apart from the
// server code under test.
func (w rejectedWire) clientCode(t *testing.T, resp *http.Response, body []byte) connect.Code {
	t.Helper()
	parse := func(text string) connect.Code {
		var code connect.Code
		if err := code.UnmarshalText([]byte(text)); err != nil {
			t.Fatalf("response code %q: %v (body %q)", text, err, body)
		}
		return code
	}
	grpc := func(value string) connect.Code {
		n, err := strconv.Atoi(value)
		if err != nil {
			t.Fatalf("grpc-status %q: %v (status %d, header %v, trailer %v, body %q)", value, err, resp.StatusCode, resp.Header, resp.Trailer, body)
		}
		return connect.Code(n)
	}
	switch w {
	case rejectedConnectUnary:
		var wire struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(body, &wire); err != nil {
			t.Fatalf("unary error body %q: %v", body, err)
		}
		return parse(wire.Code)
	case rejectedConnectStream:
		if len(body) < 5 || body[0]&0b10 == 0 {
			t.Fatalf("the response does not start with an end-of-stream envelope: %q", body)
		}
		data := body[5:]
		if body[0]&1 != 0 {
			zr, err := gzip.NewReader(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			if data, err = io.ReadAll(zr); err != nil {
				t.Fatal(err)
			}
		}
		var wire struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(data, &wire); err != nil {
			t.Fatalf("end-of-stream message %q: %v", data, err)
		}
		return parse(wire.Error.Code)
	case rejectedGRPC:
		return grpc(resp.Trailer.Get("Grpc-Status"))
	default:
		return grpc(resp.Header.Get("Grpc-Status"))
	}
}

// TestRelayGateLogsRejectedBody checks that a request that Connect rejects
// while it reads or decodes the body, after the gate opened the relay stream,
// logs the status that the client received in the rpc and relay_rpc records,
// on every wire protocol, and not the cancellation that Connect's cleanup
// causes. The agent sees a stream close and no request frame.
func TestRelayGateLogsRejectedBody(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org, agent, sandboxID := runningSandbox(t, env)
	relay := agent.ConnectRelay(serveRelay)
	relay.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })
	stop := keepAlive(relay)
	defer stop()

	const (
		writeProcedure = ownsandv1connect.RelayServiceWriteFileProcedure
		readProcedure  = ownsandv1connect.RelayServiceReadFileProcedure
	)
	// authorizeFor returns the grant of the procedure's operation.
	authorizeFor := func(t *testing.T, procedure string) string {
		t.Helper()
		id, _ := uuidv7.NewString()
		salt, _ := relaybinding.NewSalt()
		if procedure == writeProcedure {
			write := &ownsandv1.WriteFileRequest{OrganizationId: org.ID, SandboxId: sandboxID, WriteId: id, Path: "/tmp/x", BindingSalt: salt, Data: []byte("chunk")}
			return authorize(t, org.OwnerClient, org.ID, sandboxID, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, id, relaybinding.WriteFileDigest(write))
		}
		read := &ownsandv1.ReadFileRequest{OrganizationId: org.ID, SandboxId: sandboxID, ReadId: id, Path: "/etc/hostname", BindingSalt: salt}
		return authorize(t, org.OwnerClient, org.ID, sandboxID, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_READ_FILE, id, relaybinding.ReadFileDigest(read))
	}

	tooLarge := bytes.Repeat([]byte{0}, api.MaxRequestBytes+1)
	for _, tc := range []struct {
		name        string
		procedure   string
		wire        rejectedWire
		contentType string
		header      map[string]string
		body        []byte
		want        connect.Code
	}{
		{"unary proto that does not decode", writeProcedure, rejectedConnectUnary, "application/proto", nil, []byte{0xff, 0xff, 0xff}, connect.CodeInvalidArgument},
		{"unary JSON that does not parse", writeProcedure, rejectedConnectUnary, "application/json", nil, []byte(`{"organizationId":`), connect.CodeInvalidArgument},
		{"unary body above the size limit", writeProcedure, rejectedConnectUnary, "application/proto", nil, tooLarge, connect.CodeResourceExhausted},
		{"stream JSON that does not parse", readProcedure, rejectedConnectStream, "application/connect+json", nil, envelope(0, []byte(`{"organizationId":`)), connect.CodeInvalidArgument},
		{"stream message above the size limit", readProcedure, rejectedConnectStream, "application/connect+proto", nil, envelope(0, tooLarge), connect.CodeResourceExhausted},
		{"stream with gzip status", readProcedure, rejectedConnectStream, "application/connect+json", map[string]string{"Connect-Accept-Encoding": "gzip"}, envelope(0, []byte(`{"organizationId":`)), connect.CodeInvalidArgument},
		{"grpc message that does not decode", readProcedure, rejectedGRPC, "application/grpc+proto", nil, envelope(0, []byte{0xff, 0xff, 0xff}), connect.CodeInvalidArgument},
		{"grpc-web message that does not decode", readProcedure, rejectedGRPCWeb, "application/grpc-web+proto", nil, envelope(0, []byte{0xff, 0xff, 0xff}), connect.CodeInvalidArgument},
	} {
		t.Run(tc.name, func(t *testing.T) {
			grant := authorizeFor(t, tc.procedure)
			rpcBefore := countRPCCode(env, tc.procedure, tc.want)
			canceledBefore := countRPCCode(env, tc.procedure, connect.CodeCanceled)

			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, env.Server.URL+tc.procedure, bytes.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+testenv.UserToken(org.Owner))
			req.Header.Set(api.RelayGrantHeader, grant)
			req.Header.Set("Content-Type", tc.contentType)
			req.Header.Set("Connect-Protocol-Version", "1")
			req.Header.Set("Te", "trailers")
			for k, v := range tc.header {
				req.Header.Set(k, v)
			}
			resp, err := env.Server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if _, gzipped := tc.header["Connect-Accept-Encoding"]; gzipped && (len(body) == 0 || body[0]&1 == 0) {
				t.Fatalf("the end-of-stream envelope is not compressed: %q", body)
			}
			if got := tc.wire.clientCode(t, resp, body); got != tc.want {
				t.Fatalf("the client received %s, want %s", got, tc.want)
			}

			id := streamOf(t, relay, grant)
			relay.WaitFrameT(t, "stream close", func(f *ownsandv1.DataFrame) bool { return f.GetStreamId() == id && f.GetRelayStreamClose() != nil })
			if n := countRequestFrames(relay, id); n != 0 {
				t.Fatalf("the agent received %d request frames for the rejected body, want 0", n)
			}
			waitRelayRPC(t, env, grant, tc.want)
			waitRPCCode(t, env, tc.procedure, tc.want, rpcBefore, time.Now().Add(5*time.Second))
			// Give a late cleanup record time to appear, then require that
			// the call has one relay_rpc record with the client's code.
			time.Sleep(200 * time.Millisecond)
			lines := relayRPCLines(env, grant)
			if len(lines) != 1 || !strings.Contains(lines[0], `"code":"`+tc.want.String()+`"`) {
				t.Fatalf("relay_rpc records of the grant, want one with code %s:\n%s", tc.want, strings.Join(lines, "\n"))
			}
			if n := countRPCCode(env, tc.procedure, connect.CodeCanceled); n != canceledBefore {
				t.Fatalf("a rejected body logged %d new canceled rpc records, want 0", n-canceledBefore)
			}
		})
	}
}
