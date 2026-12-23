// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func startStreamH2C(t *testing.T, handler http.Handler, window int) (*http.Client, string) {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	server.Config.Protocols = &protocols
	server.Start()
	t.Cleanup(server.Close)

	transport := &http.Transport{
		Protocols: &protocols,
		HTTP2:     &http.HTTP2Config{MaxReceiveBufferPerStream: window},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, err := transport.NewClientConn(ctx, "http", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	// RoundTrip uses this one connection for every request, including a
	// concurrent request while the dev session response is blocked.
	return &http.Client{Transport: conn}, server.URL
}

func TestDevSessionStalledResponse(t *testing.T) {
	t.Parallel()
	const relayLimit = 600 * time.Millisecond
	const writeGrace = 300 * time.Millisecond
	w := newWorkWorld(t, devsession.Timing{
		StreamLimit: relayLimit, WriteGracePeriod: writeGrace, KeepaliveInterval: 50 * time.Millisecond,
	})
	session, sandboxID := w.runningSession(t)
	orgID, sessionID, execID := w.org.ID, session.GetDevSessionId(), api.NewID()
	path := "download.txt"
	w.fake.SetFile(w.osOrg, sandboxID, "/home/dev/work/"+path, bytes.Repeat([]byte("x"), 2000))
	code := int64(7)
	final := &sandrunv1.ExecDevSessionResponse{Event: &sandrunv1.DevSessionExecEvent{
		Event: &sandrunv1.DevSessionExecEvent_Exited{Exited: &sandrunv1.DevSessionExecExited{
			Status: &sandrunv1.DevSessionExecExited_ExitCode{ExitCode: code},
		}},
	}}
	exec := &sandrunv1.ExecDevSessionRequest{
		OrganizationId: orgID, DevSessionId: sessionID, ExecId: execID, Command: []string{"test-command"},
	}
	for _, tc := range []struct {
		name, procedure string
		request         proto.Message
		window          int
		wantRelayExpiry bool
	}{
		{"exec output", sandrunv1connect.DevSessionServiceExecDevSessionProcedure, exec, 64, true},
		{"attach keepalive", sandrunv1connect.DevSessionServiceAttachDevSessionExecProcedure, &sandrunv1.AttachDevSessionExecRequest{
			OrganizationId: orgID, DevSessionId: sessionID, ExecId: execID,
		}, 1, true},
		{"file chunk", sandrunv1connect.DevSessionServiceReadDevSessionFileProcedure, &sandrunv1.ReadDevSessionFileRequest{
			OrganizationId: orgID, DevSessionId: sessionID, ReadId: api.NewID(), Path: path,
		}, 64, false},
		// The receive window fits the complete final exec event and no bytes
		// of the subsequent Connect end-of-stream envelope.
		{"terminal status", sandrunv1connect.DevSessionServiceExecDevSessionProcedure, exec, 5 + proto.Size(final), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expired := make(chan error, 1)
			// The handler reports its own return time, so that a late
			// observation by the test cannot satisfy the lower bound.
			finished := make(chan time.Time, 1)
			w.fake.SetExec(func(ctx context.Context, _ string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
				if !tc.wantRelayExpiry {
					return &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
				}
				// Observe cancellation even when the output callback is blocked.
				context.AfterFunc(ctx, func() { expired <- ctx.Err() })
				if err := p.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStdout, Data: bytes.Repeat([]byte("x"), 1024)}); err != nil {
					return nil, err
				}
				<-ctx.Done()
				return nil, ctx.Err()
			}, func(ctx context.Context, _, _ string, _ ownsand.AttachParams) (*ownsand.ExecResult, error) {
				<-ctx.Done()
				expired <- ctx.Err()
				return nil, ctx.Err()
			})
			handler := w.env.App.Handler()
			client, baseURL := startStreamH2C(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == tc.procedure {
					defer func() { finished <- time.Now() }()
				}
				handler.ServeHTTP(w, r)
			}), tc.window)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			msg, err := proto.Marshal(tc.request)
			if err != nil {
				t.Fatal(err)
			}
			body := binary.BigEndian.AppendUint32([]byte{0}, uint32(len(msg)))
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+tc.procedure, bytes.NewReader(append(body, msg...)))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/connect+proto")
			req.Header.Set("Authorization", "Bearer "+testenv.UserTokenPrefix+w.org.Member)
			start := time.Now()
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK || resp.ProtoMajor != 2 {
				t.Fatalf("response = %s %s, want HTTP/2 200", resp.Proto, resp.Status)
			}
			checkPeer := func() {
				t.Helper()
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/healthz", nil)
				if err != nil {
					t.Fatal(err)
				}
				resp, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				if _, err := io.Copy(io.Discard, resp.Body); err != nil || resp.StatusCode != http.StatusOK {
					t.Fatalf("peer request = %s, body error = %v", resp.Status, err)
				}
			}
			checkPeer()
			if tc.wantRelayExpiry {
				select {
				case err := <-expired:
					if !errors.Is(err, context.DeadlineExceeded) {
						t.Fatalf("upstream context = %v, want relay deadline", err)
					}
				case <-ctx.Done():
					t.Fatal("OwnSand relay did not expire")
				}
			}
			select {
			case returned := <-finished:
				if elapsed := returned.Sub(start); elapsed < relayLimit+writeGrace {
					t.Fatalf("stalled handler returned after %s, before the write deadline", elapsed)
				}
			case <-ctx.Done():
				t.Fatal("stalled handler did not return by the write deadline")
			}
			if _, err := io.Copy(io.Discard, resp.Body); err == nil {
				t.Fatal("stalled response ended without a transport error")
			}
			checkPeer()
		})
	}
}

func TestDevSessionFileReadPath(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	session, sandboxID := w.runningSession(t)
	client := w.env.User(w.org.Member).DevSession
	read := func(t *testing.T, path string) *connect.ServerStreamForClient[sandrunv1.ReadDevSessionFileResponse] {
		t.Helper()
		stream, err := client.ReadDevSessionFile(t.Context(), connect.NewRequest(&sandrunv1.ReadDevSessionFileRequest{
			OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(), ReadId: api.NewID(), Path: path,
		}))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = stream.Close() })
		return stream
	}

	for _, tc := range []struct {
		name, path, message string
	}{
		{"NUL", "a\x00b", "invalid path: must be valid UTF-8 without NUL"},
		{"empty", "", "invalid path: is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := read(t, tc.path)
			if stream.Receive() {
				t.Fatal("invalid path returned a file event")
			}
			calls := w.fake.Calls("ReadFile")
			if calls != 0 {
				t.Fatalf("OwnSand file reads = %d, want zero", calls)
			}
			var err *connect.Error
			if !errors.As(stream.Err(), &err) || err.Code() != connect.CodeInvalidArgument || err.Message() != tc.message {
				t.Fatalf("read error = %v, want invalid_argument: %s", stream.Err(), tc.message)
			}
			t.Logf("Connect returned %v with %d OwnSand file reads", err, calls)
		})
	}

	t.Run("relative", func(t *testing.T) {
		const path = "download.txt"
		data := []byte("test file")
		w.fake.SetFile(w.osOrg, sandboxID, "/home/dev/work/"+path, data)
		stream := read(t, path)
		if !stream.Receive() {
			t.Fatalf("missing file chunk: %v", stream.Err())
		}
		chunk := stream.Msg().GetChunk()
		if chunk == nil || chunk.GetOffset() != 0 || !bytes.Equal(chunk.GetData(), data) {
			t.Fatalf("unexpected file chunk: %v", chunk)
		}
		if !stream.Receive() {
			t.Fatalf("missing final file size: %v", stream.Err())
		}
		end := stream.Msg().GetEnd()
		if end == nil || end.GetSizeBytes() != int64(len(data)) {
			t.Fatalf("unexpected file end: %v", end)
		}
		if stream.Receive() || stream.Err() != nil {
			t.Fatalf("expected a completed file stream, got %v", stream.Err())
		}
		calls := w.fake.Calls("ReadFile")
		if calls != 1 {
			t.Fatalf("OwnSand file reads = %d, want one", calls)
		}
		t.Logf("Connect streamed %d bytes and final size %d with %d OwnSand file read", len(chunk.GetData()), end.GetSizeBytes(), calls)
	})
}

func TestDevSessionFileReadRotation(t *testing.T) {
	t.Parallel()
	const relayLimit = 200 * time.Millisecond
	w := newWorkWorld(t, devsession.Timing{StreamLimit: relayLimit, WriteGracePeriod: 2 * time.Second})
	session, sandboxID := w.runningSession(t)
	httpClient, baseURL := startStreamH2C(t, w.env.App.Handler(), 64)
	client := sandrunv1connect.NewDevSessionServiceClient(httpClient, baseURL)
	path := "download.txt"
	data := make([]byte, 1500)
	rand.Read(data)
	w.fake.SetFile(w.osOrg, sandboxID, "/home/dev/work/"+path, data)
	expired := make(chan error, 1)
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.OnFileRead = func(ctx context.Context, p ownsand.FileReadParams) {
			if p.Offset == 0 {
				context.AfterFunc(ctx, func() { expired <- ctx.Err() })
			}
		}
	})
	readID := api.NewID()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	read := func(offset int64) *connect.ServerStreamForClient[sandrunv1.ReadDevSessionFileResponse] {
		t.Helper()
		req := connect.NewRequest(&sandrunv1.ReadDevSessionFileRequest{
			OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(), ReadId: readID, Path: path, Offset: offset,
		})
		req.Header().Set("Authorization", "Bearer "+testenv.UserTokenPrefix+w.org.Member)
		stream, err := client.ReadDevSessionFile(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = stream.Close() })
		return stream
	}

	stream := read(0)
	// Wait for the first chunk to start filling the receive window. Keep it
	// blocked through relay rotation, then drain it during the write grace.
	_ = stream.ResponseHeader()
	select {
	case err := <-expired:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("upstream context = %v, want relay deadline", err)
		}
	case <-ctx.Done():
		t.Fatal("the blocked read did not reach its relay deadline")
	}
	if !stream.Receive() {
		t.Fatalf("missing first chunk: %v", stream.Err())
	}
	chunk := stream.Msg().GetChunk()
	if chunk.GetOffset() != 0 || !bytes.Equal(chunk.GetData(), data[:1000]) {
		t.Fatal("first chunk did not match the start of the snapshot")
	}
	if stream.Receive() || stream.Err() != nil {
		t.Fatalf("rotation should end with OK and no file end message: %v", stream.Err())
	}

	w.fake.SetFile(w.osOrg, sandboxID, "/home/dev/work/"+path, []byte("replacement"))
	next := chunk.GetOffset() + int64(len(chunk.GetData()))
	stream = read(next)
	if !stream.Receive() {
		t.Fatalf("missing resumed chunk: %v", stream.Err())
	}
	chunk = stream.Msg().GetChunk()
	if chunk.GetOffset() != next || !bytes.Equal(chunk.GetData(), data[next:]) {
		t.Fatal("resumed chunk did not match the rest of the original snapshot")
	}
	if !stream.Receive() || stream.Msg().GetEnd().GetSizeBytes() != int64(len(data)) || stream.Receive() || stream.Err() != nil {
		t.Fatalf("resumed read should complete with the original size and OK: %v", stream.Err())
	}
}

// TestDevSessionRotationBeforeTerminalEvent delays a successful upstream
// return past the relay cutoff while the request context and the write grace
// are still active. The handler must close with OK and no terminal event, and
// the client resumes with the same IDs.
func TestDevSessionRotationBeforeTerminalEvent(t *testing.T) {
	t.Parallel()
	const relayLimit = 200 * time.Millisecond
	// Return after the cutoff but well inside the write grace period.
	const lateReturn = relayLimit + 100*time.Millisecond
	w := newWorkWorld(t, devsession.Timing{StreamLimit: relayLimit, WriteGracePeriod: 5 * time.Second, KeepaliveInterval: time.Minute})
	session, sandboxID := w.runningSession(t)
	httpClient, baseURL := startStreamH2C(t, w.env.App.Handler(), 1<<20)
	client := sandrunv1connect.NewDevSessionServiceClient(httpClient, baseURL)
	auth := "Bearer " + testenv.UserTokenPrefix + w.org.Member
	code := int64(3)
	var lateExec atomic.Bool
	w.fake.SetExec(func(ctx context.Context, _ string, _ ownsand.ExecParams) (*ownsand.ExecResult, error) {
		if lateExec.Load() {
			// Ignore ctx on purpose: a successful return can arrive after the cutoff.
			time.Sleep(lateReturn)
		}
		return &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
	}, func(ctx context.Context, _, _ string, _ ownsand.AttachParams) (*ownsand.ExecResult, error) {
		return &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
	})
	wantExited := func(t *testing.T, ev *sandrunv1.DevSessionExecEvent) {
		t.Helper()
		if ev.GetExited() == nil || ev.GetExited().GetExitCode() != code {
			t.Fatalf("event = %v, want exit code %d", ev, code)
		}
	}

	t.Run("exec", func(t *testing.T) {
		execID := api.NewID()
		req := connect.NewRequest(&sandrunv1.ExecDevSessionRequest{
			OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(), ExecId: execID, Command: []string{"test-command"},
		})
		req.Header().Set("Authorization", auth)
		// Control: a result before the cutoff still ends with the exit event.
		stream, err := client.ExecDevSession(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Close()
		if !stream.Receive() {
			t.Fatalf("missing exit event before the cutoff: %v", stream.Err())
		}
		wantExited(t, stream.Msg().GetEvent())
		if stream.Receive() || stream.Err() != nil {
			t.Fatalf("control stream should end with OK: %v", stream.Err())
		}

		// The delayed execution has its own ID, distinct from the control
		// execution. The resumed attach must target that ID, and the fake
		// rejects any other, so a resume with the control ID cannot pass.
		delayedID := api.NewID()
		w.fake.SetExec(func(ctx context.Context, _ string, _ ownsand.ExecParams) (*ownsand.ExecResult, error) {
			if lateExec.Load() {
				// Ignore ctx on purpose: a successful return can arrive after the cutoff.
				time.Sleep(lateReturn)
			}
			return &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
		}, func(_ context.Context, _, id string, _ ownsand.AttachParams) (*ownsand.ExecResult, error) {
			if id != delayedID {
				return nil, fmt.Errorf("attach resumed exec %q, want the delayed exec %q", id, delayedID)
			}
			return &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
		})
		lateExec.Store(true)
		defer lateExec.Store(false)
		req = connect.NewRequest(&sandrunv1.ExecDevSessionRequest{
			OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(), ExecId: delayedID, Command: []string{"test-command"},
		})
		req.Header().Set("Authorization", auth)
		late, err := client.ExecDevSession(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		defer late.Close()
		if late.Receive() {
			t.Fatalf("rotation sent a terminal event: %v", late.Msg())
		}
		if err := late.Err(); err != nil {
			t.Fatalf("rotation should end with OK: %v", err)
		}
		// Resume with the same exec_id as the delayed request.
		attachReq := connect.NewRequest(&sandrunv1.AttachDevSessionExecRequest{
			OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(), ExecId: delayedID,
		})
		attachReq.Header().Set("Authorization", auth)
		resumed, err := client.AttachDevSessionExec(t.Context(), attachReq)
		if err != nil {
			t.Fatal(err)
		}
		defer resumed.Close()
		if !resumed.Receive() {
			t.Fatalf("missing resumed exit event: %v", resumed.Err())
		}
		wantExited(t, resumed.Msg().GetEvent())
	})

	t.Run("attach", func(t *testing.T) {
		execID := api.NewID()
		w.fake.SetExec(func(context.Context, string, ownsand.ExecParams) (*ownsand.ExecResult, error) {
			return &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
		}, func(ctx context.Context, _, _ string, _ ownsand.AttachParams) (*ownsand.ExecResult, error) {
			if lateExec.Load() {
				time.Sleep(lateReturn)
			}
			return &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
		})
		attach := func() *connect.ServerStreamForClient[sandrunv1.AttachDevSessionExecResponse] {
			req := connect.NewRequest(&sandrunv1.AttachDevSessionExecRequest{
				OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(), ExecId: execID,
			})
			req.Header().Set("Authorization", auth)
			stream, err := client.AttachDevSessionExec(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = stream.Close() })
			return stream
		}
		control := attach()
		if !control.Receive() {
			t.Fatalf("missing exit event before the cutoff: %v", control.Err())
		}
		wantExited(t, control.Msg().GetEvent())
		lateExec.Store(true)
		defer lateExec.Store(false)
		late := attach()
		if late.Receive() || late.Err() != nil {
			t.Fatalf("rotation should end with OK and no terminal event: %v %v", late.Msg(), late.Err())
		}
		lateExec.Store(false)
		resumed := attach()
		if !resumed.Receive() {
			t.Fatalf("missing resumed exit event: %v", resumed.Err())
		}
		wantExited(t, resumed.Msg().GetEvent())
	})

	t.Run("read", func(t *testing.T) {
		path := "late.txt"
		data := []byte("late file")
		w.fake.SetFile(w.osOrg, sandboxID, "/home/dev/work/"+path, data)
		var late atomic.Bool
		w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
			o.OnFileReadDone = func(context.Context, ownsand.FileReadParams) {
				if late.Load() {
					time.Sleep(lateReturn)
				}
			}
		})
		readID := api.NewID()
		read := func(offset int64) *connect.ServerStreamForClient[sandrunv1.ReadDevSessionFileResponse] {
			req := connect.NewRequest(&sandrunv1.ReadDevSessionFileRequest{
				OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(), ReadId: readID, Path: path, Offset: offset,
			})
			req.Header().Set("Authorization", auth)
			stream, err := client.ReadDevSessionFile(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = stream.Close() })
			return stream
		}
		// Control: a read that completes before the cutoff ends with the end message.
		control := read(0)
		if !control.Receive() || !bytes.Equal(control.Msg().GetChunk().GetData(), data) {
			t.Fatalf("missing control chunk: %v", control.Err())
		}
		if !control.Receive() || control.Msg().GetEnd().GetSizeBytes() != int64(len(data)) || control.Receive() || control.Err() != nil {
			t.Fatalf("control read should end with the file size: %v", control.Err())
		}

		late.Store(true)
		stream := read(0)
		if !stream.Receive() || !bytes.Equal(stream.Msg().GetChunk().GetData(), data) {
			t.Fatalf("missing chunk: %v", stream.Err())
		}
		if stream.Receive() || stream.Err() != nil {
			t.Fatalf("rotation should end with OK and no end message: %v %v", stream.Msg(), stream.Err())
		}
		late.Store(false)
		next := int64(len(data))
		resumed := read(next)
		if !resumed.Receive() || resumed.Msg().GetEnd().GetSizeBytes() != int64(len(data)) || resumed.Receive() || resumed.Err() != nil {
			t.Fatalf("resumed read should complete with the file size: %v", resumed.Err())
		}
	})
}
