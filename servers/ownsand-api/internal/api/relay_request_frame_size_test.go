// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// pathForFrameSize returns an absolute guest path with which the request frame
// of the first streams of a relay connection encodes to exactly size bytes.
func pathForFrameSize(t *testing.T, size int, sandboxID string, request func(path string) proto.Message) string {
	t.Helper()
	path := func(n int) string { return "/" + strings.Repeat("a", n) }
	encoded := func(n int) int { return datapath.EncodedSize(datapath.MustNewFrame(1, sandboxID, request(path(n)))) }
	n := size - encoded(0)
	for encoded(n) > size {
		n--
	}
	for encoded(n) < size {
		n++
	}
	if got := encoded(n); got != size {
		t.Fatalf("no path makes a frame of %d bytes, got %d", size, got)
	}
	return path(n)
}

// TestRelayFileRequestFrameLimit checks that ReadFile and WriteFile forward a
// request whose frame is at most datapath.MaxFrameSize and reject a larger one
// promptly, without a request frame and without keeping the relay stream. The
// fake agent grants the smallest window the contract allows, so a larger frame
// could never be sent.
func TestRelayFileRequestFrameLimit(t *testing.T) {
	t.Parallel()
	// The request deadline is far above the bound of each call below, so a
	// request that waits for send credit cannot pass as a rejected one.
	env := testenv.New(t, func(o *app.Options) {
		o.RelayTiming = &api.RelayTiming{Rotation: 30 * time.Second, Keepalive: time.Second, Acceptance: 10 * time.Second,
			RequestDeadline: 5 * time.Minute, GrantAck: time.Second, Signaling: 2 * time.Second}
	})
	org, agent, sandboxID := runningSandbox(t, env)
	r := agent.ConnectRelayWithWindow(datapath.MaxFrameSize, func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
		switch {
		case f.GetFileReadRequest() != nil:
			s.Send(&ownsandv1.RequestAccepted{})
			s.Send(&ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_End{End: &ownsandv1.FileReadEnd{}}})
		case f.GetFileWriteChunk() != nil:
			w := f.GetFileWriteChunk()
			s.Send(&ownsandv1.WriteFileResponse{WriteId: w.GetWriteId(), Offset: w.GetOffset(), Length: int64(len(w.GetData()))})
		}
	})
	r.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })
	salt, _ := relaybinding.NewSalt()
	key := env.Clients(org.APIKey)

	readFile := func(t *testing.T, grant string, m *ownsandv1.ReadFileRequest, matched bool) error {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		counter := &countingTransport{base: env.Server.Client().Transport}
		client := env.ClientsWithHTTP(&http.Client{Transport: counter}, org.APIKey, grantHeader(grant)).Relay
		before := usageOf(t, env, org.ID)
		stream, err := client.ReadFile(ctx, connect.NewRequest(m))
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Close()
		for stream.Receive() {
		}
		// Connect writes the final status after the handler returns, even
		// when the relay rejects the request frame before forwarding it.
		if err := env.App.DrainUsage(ctx); err != nil {
			t.Fatal(err)
		}
		want := counter.n.Load()
		if want == 0 {
			t.Fatal("ReadFile returned an empty response body")
		}
		if !matched {
			want = 0
		}
		after := usageOf(t, env, org.ID)
		if got := after[meterRelay] - before[meterRelay]; got != want {
			t.Errorf("ReadFile egress = %d bytes, want %d", got, want)
		}
		if stream.Err() != nil && after[meterClassA] != before[meterClassA] {
			t.Error("failed ReadFile added a Class A call")
		}
		return stream.Err()
	}

	// call runs one relay RPC under the grant within a bound.
	call := func(t *testing.T, grant string, request proto.Message) error {
		t.Helper()
		switch m := request.(type) {
		case *ownsandv1.ReadFileRequest:
			return readFile(t, grant, m, true)
		case *ownsandv1.WriteFileRequest:
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			client := env.ClientsWith(org.APIKey, grantHeader(grant)).Relay
			resp, err := client.WriteFile(ctx, connect.NewRequest(m))
			if err == nil && resp.Msg.GetLength() != int64(len(m.GetData())) {
				t.Fatalf("WriteFile acknowledged %d bytes, want %d", resp.Msg.GetLength(), len(m.GetData()))
			}
			return err
		}
		t.Fatalf("unexpected request %T", request)
		return nil
	}
	forwarded := func(stream uint64) (requests []*ownsandv1.DataFrame) {
		for _, f := range r.Frames() {
			if f.GetStreamId() == stream && (f.GetFileReadRequest() != nil || f.GetFileWriteChunk() != nil) {
				requests = append(requests, f)
			}
		}
		return requests
	}
	var lastStream uint64
	// expect checks the result of one call. A rejected call leaves the agent
	// with a stream open and a stream close only.
	expect := func(t *testing.T, grant string, request proto.Message, frameSize int, ok bool) {
		t.Helper()
		err := call(t, grant, request)
		// Stream IDs increase, so this is the stream of this call also when an
		// earlier call used the same grant.
		stream := r.WaitFrameT(t, "stream open of the call", func(f *ownsandv1.DataFrame) bool {
			return f.GetRelayStreamOpen().GetGrantId() == grant && f.GetStreamId() > lastStream
		}).GetStreamId()
		lastStream = stream
		if ok {
			if err != nil {
				t.Fatalf("call = %v, want success", err)
			}
			got := forwarded(stream)
			if len(got) != 1 || (frameSize != 0 && datapath.EncodedSize(got[0]) != frameSize) {
				t.Fatalf("forwarded %d request frames, want one of %d bytes", len(got), frameSize)
			}
			return
		}
		if testenv.Code(err) != connect.CodeInvalidArgument {
			t.Fatalf("call = %v, want invalid_argument", err)
		}
		r.WaitFrameT(t, "stream close", func(f *ownsandv1.DataFrame) bool {
			return f.GetStreamId() == stream && f.GetRelayStreamClose() != nil
		})
		if got := forwarded(stream); len(got) != 0 {
			t.Fatalf("the agent got %d request frames for a rejected call", len(got))
		}
		waitRelayRPC(t, env, grant, connect.CodeInvalidArgument)
		g := env.App.Plane.Grants.Get(grant)
		if g == nil {
			t.Fatal("the grant was lost")
		}
		conn := env.App.Plane.Relays.Get(g.DeviceID, g.ChannelGen)
		if conn == nil {
			t.Fatal("the relay connection was lost")
		}
		testenv.Eventually(t, "the relay stream is released", func() bool { return conn.StreamCount() == 0 })
	}

	readRequest := func(readID string) func(path string) proto.Message {
		return func(path string) proto.Message {
			return &ownsandv1.ReadFileRequest{OrganizationId: org.ID, SandboxId: sandboxID, ReadId: readID, Path: path, BindingSalt: salt}
		}
	}
	writeRequest := func(writeID string, offset int64) func(path string) proto.Message {
		data := make([]byte, datapath.MaxFileChunkSize)
		return func(path string) proto.Message {
			return &ownsandv1.WriteFileRequest{OrganizationId: org.ID, SandboxId: sandboxID, WriteId: writeID, Path: path, BindingSalt: salt, Offset: offset, Data: data}
		}
	}
	newID := func() string {
		id, err := uuidv7.NewString()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	readGrant := func(t *testing.T, m proto.Message) string {
		req := m.(*ownsandv1.ReadFileRequest)
		return authorize(t, key, org.ID, sandboxID, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_READ_FILE, req.GetReadId(), relaybinding.ReadFileDigest(req))
	}
	writeGrant := func(t *testing.T, m proto.Message) string {
		req := m.(*ownsandv1.WriteFileRequest)
		return authorize(t, key, org.ID, sandboxID, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, req.GetWriteId(), relaybinding.WriteFileDigest(req))
	}

	// The subtests share one relay connection and run in order.
	for _, tc := range []struct {
		name      string
		request   func(path string) proto.Message
		grant     func(t *testing.T, m proto.Message) string
		path      string
		frameSize int
		ok        bool
	}{
		{name: "ReadFile at the limit", request: readRequest(newID()), grant: readGrant, frameSize: datapath.MaxFrameSize, ok: true},
		{name: "ReadFile above the limit", request: readRequest(newID()), grant: readGrant, frameSize: datapath.MaxFrameSize + 1},
		{name: "ReadFile with a long path", request: readRequest(newID()), grant: readGrant, path: "/" + strings.Repeat("a", 1_200_000)},
		{name: "WriteFile at the limit", request: writeRequest(newID(), 0), grant: writeGrant, frameSize: datapath.MaxFrameSize, ok: true},
		{name: "WriteFile above the limit", request: writeRequest(newID(), 0), grant: writeGrant, frameSize: datapath.MaxFrameSize + 1},
		{name: "WriteFile with a long path", request: writeRequest(newID(), 0), grant: writeGrant, path: "/" + strings.Repeat("a", 70_000)},
		{name: "WriteFile of a full chunk", request: writeRequest(newID(), 0), grant: writeGrant, path: "/tmp/x", ok: true},
	} {
		if !t.Run(tc.name, func(t *testing.T) {
			path := tc.path
			if path == "" {
				path = pathForFrameSize(t, tc.frameSize, sandboxID, tc.request)
			}
			m := tc.request(path)
			expect(t, tc.grant(t, m), m, tc.frameSize, tc.ok)
		}) {
			return
		}
	}

	t.Run("ReadFile rejected before grant match", func(t *testing.T) {
		m := readRequest(newID())("/tmp/x").(*ownsandv1.ReadFileRequest)
		grant := readGrant(t, m)
		m.Offset = -1
		if err := readFile(t, grant, m, false); testenv.Code(err) != connect.CodeInvalidArgument {
			t.Fatalf("invalid offset: %v, want invalid_argument", err)
		}
		m.Offset = 0
		m.ReadId = newID()
		if err := readFile(t, grant, m, false); testenv.Code(err) != connect.CodePermissionDenied {
			t.Fatalf("mismatched grant: %v, want permission_denied", err)
		}
	})

	t.Run("later WriteFile chunk", func(t *testing.T) {
		writeID := newID()
		first := writeRequest(writeID, 0)("/tmp/x")
		grant := writeGrant(t, first)
		expect(t, grant, first, 0, true)
		later := writeRequest(writeID, datapath.MaxFileChunkSize)("/" + strings.Repeat("a", 70_000))
		expect(t, grant, later, 0, false)
	})
}
