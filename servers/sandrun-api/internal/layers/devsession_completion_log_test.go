// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/delinoio/mono/go/ownsand"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// completionLogLimit is the relay StreamLimit of these tests. An OwnSand result
// of the fake must reach the handler before it, also on a loaded machine.
const completionLogLimit = time.Second

// logHold is one held log record. reached closes when the record arrives.
type logHold struct {
	message string
	reached chan struct{}
	release chan struct{}
}

// logGate is a slog.Handler that blocks the next record of one message, so a
// test can hold a synchronous log call past the relay cutoff.
type logGate struct {
	slog.Handler
	hold *atomic.Pointer[logHold]
}

func (g *logGate) Handle(ctx context.Context, r slog.Record) error {
	if h := g.hold.Load(); h != nil && h.message == r.Message && g.hold.CompareAndSwap(h, nil) {
		close(h.reached)
		<-h.release
	}
	return g.Handler.Handle(ctx, r)
}

func (g *logGate) WithAttrs(attrs []slog.Attr) slog.Handler {
	c := *g
	c.Handler = g.Handler.WithAttrs(attrs)
	return &c
}

func (g *logGate) WithGroup(name string) slog.Handler {
	c := *g
	c.Handler = g.Handler.WithGroup(name)
	return &c
}

type completionLogWorld struct {
	*workWorld
	gate      *logGate
	metrics   *sdkmetric.ManualReader
	client    sandrunv1connect.DevSessionServiceClient
	sessionID string
	sandboxID string
}

func newCompletionLogWorld(t *testing.T) *completionLogWorld {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	gate := &logGate{hold: &atomic.Pointer[logHold]{}}
	fake := ownsandfake.New()
	w := newWorkWorldWithOptions(t, fake,
		layers.Options{OwnSand: fake, DevSessionTiming: devsession.Timing{StreamLimit: completionLogLimit, WriteGracePeriod: 30 * time.Second, KeepaliveInterval: time.Minute}},
		func(o *app.Options) {
			gate.Handler = o.Logger.Handler()
			o.Logger = slog.New(gate)
			o.Metrics = provider
		})
	session, sandboxID := w.runningSession(t)
	httpClient, baseURL := startStreamH2C(t, w.env.App.Handler(), 1<<20)
	return &completionLogWorld{workWorld: w, gate: gate, metrics: reader,
		client:    sandrunv1connect.NewDevSessionServiceClient(httpClient, baseURL),
		sessionID: session.GetDevSessionId(), sandboxID: sandboxID}
}

// holdLog arms the gate for the next record of message. The returned function
// releases the record; the cleanup releases it when the test fails first, so the
// server can close.
func (w *completionLogWorld) holdLog(t *testing.T, message string) (*logHold, func()) {
	t.Helper()
	h := &logHold{message: message, reached: make(chan struct{}), release: make(chan struct{})}
	release := sync.OnceFunc(func() { close(h.release) })
	t.Cleanup(release)
	w.gate.hold.Store(h)
	return h, release
}

// waitPastCutoff waits until the held record arrives and then until the relay
// cutoff of its stream passed. The cutoff counts from before the record.
func waitPastCutoff(t *testing.T, h *logHold) {
	t.Helper()
	select {
	case <-h.reached:
	case <-time.After(5 * time.Second):
		t.Fatalf("the stream did not reach its %s log", h.message)
	}
	time.Sleep(completionLogLimit + 100*time.Millisecond)
}

func authorized[T any](w *completionLogWorld, msg *T) *connect.Request[T] {
	req := connect.NewRequest(msg)
	req.Header().Set("Authorization", "Bearer "+testenv.UserTokenPrefix+w.org.Member)
	return req
}

// TestDevSessionExecResultDuringCompletionLogStall holds the completion log of
// an exec across the relay cutoff and the expiry of the OwnSand result. The
// client must get the result while the log is still held, because it cannot
// get it from OwnSand again.
func TestDevSessionExecResultDuringCompletionLogStall(t *testing.T) {
	t.Parallel()
	w := newCompletionLogWorld(t)
	code := int64(3)
	var expired atomic.Bool
	result := func() (*ownsand.ExecResult, error) {
		if expired.Load() {
			return nil, connect.NewWireError(connect.CodeNotFound, errors.New("exec not found"))
		}
		return &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
	}
	w.fake.SetExec(func(context.Context, string, ownsand.ExecParams) (*ownsand.ExecResult, error) {
		return result()
	}, func(context.Context, string, string, ownsand.AttachParams) (*ownsand.ExecResult, error) {
		return result()
	})
	wantExit := func(t *testing.T, ev *sandrunv1.DevSessionExecEvent) {
		t.Helper()
		if ev.GetExited() == nil || ev.GetExited().GetExitCode() != code {
			t.Fatalf("event = %v, want exit code %d", ev, code)
		}
	}
	check := func(t *testing.T, stream interface {
		Receive() bool
		Err() error
	}, event func() *sandrunv1.DevSessionExecEvent, h *logHold, release func()) {
		t.Helper()
		select {
		case <-h.reached:
		case <-time.After(5 * time.Second):
			t.Fatal("the exec did not reach its completion log")
		}
		if !stream.Receive() {
			t.Fatalf("missing exit event while the completion log is held: %v", stream.Err())
		}
		wantExit(t, event())
		waitPastCutoff(t, h)
		expired.Store(true)
		release()
		if stream.Receive() || stream.Err() != nil {
			t.Fatalf("stream should end with OK after the exit event: %v %v", event(), stream.Err())
		}
	}

	execID := api.NewID()
	attachRequest := &sandrunv1.AttachDevSessionExecRequest{OrganizationId: w.org.ID, DevSessionId: w.sessionID, ExecId: execID}

	t.Run("exec", func(t *testing.T) {
		expired.Store(false)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		h, release := w.holdLog(t, "dev_session_exec_ended")
		// The session start already ran one exec for its workspace.
		before := w.fake.Calls("Exec")
		stream, err := w.client.ExecDevSession(ctx, authorized(w, &sandrunv1.ExecDevSessionRequest{
			OrganizationId: w.org.ID, DevSessionId: w.sessionID, ExecId: execID, Command: []string{"test-command"},
		}))
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Close()
		check(t, stream, func() *sandrunv1.DevSessionExecEvent { return stream.Msg().GetEvent() }, h, release)
		if calls := w.fake.Calls("Exec") - before; calls != 1 {
			t.Fatalf("OwnSand execs = %d, want one", calls)
		}
		assertExitedDevSessionExecs(t, w.metrics, 1)
	})

	t.Run("attach", func(t *testing.T) {
		expired.Store(false)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		h, release := w.holdLog(t, "dev_session_exec_ended")
		stream, err := w.client.AttachDevSessionExec(ctx, authorized(w, attachRequest))
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Close()
		check(t, stream, func() *sandrunv1.DevSessionExecEvent { return stream.Msg().GetEvent() }, h, release)
		// The exec subtest already counted this exec.
		assertExitedDevSessionExecs(t, w.metrics, 1)
	})
}

// TestDevSessionFileReadEndDuringCompletionLogStall holds the completion log of
// a file read across the relay cutoff and the expiry of the OwnSand snapshot.
// The client must get the end message while the log is still held, because the
// same read_id cannot be continued any more.
func TestDevSessionFileReadEndDuringCompletionLogStall(t *testing.T) {
	t.Parallel()
	w := newCompletionLogWorld(t)
	path := "log-gated.txt"
	data := make([]byte, 1500)
	rand.Read(data)
	w.fake.SetFile(w.osOrg, w.sandboxID, "/home/dev/work/"+path, data)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	h, release := w.holdLog(t, "dev_session_file_read")
	stream, err := w.client.ReadDevSessionFile(ctx, authorized(w, &sandrunv1.ReadDevSessionFileRequest{
		OrganizationId: w.org.ID, DevSessionId: w.sessionID, ReadId: api.NewID(), Path: path,
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	select {
	case <-h.reached:
	case <-time.After(5 * time.Second):
		t.Fatal("the read did not reach its completion log")
	}
	var got []byte
	var end *sandrunv1.DevSessionFileEnd
	for end == nil {
		if !stream.Receive() {
			t.Fatalf("missing end message while the completion log is held: %v after %d bytes", stream.Err(), len(got))
		}
		if chunk := stream.Msg().GetChunk(); chunk != nil {
			if chunk.GetOffset() != int64(len(got)) {
				t.Fatalf("chunk offset = %d, want %d", chunk.GetOffset(), len(got))
			}
			got = append(got, chunk.GetData()...)
		}
		end = stream.Msg().GetEnd()
	}
	if !bytes.Equal(got, data) || end.GetSizeBytes() != int64(len(data)) {
		t.Fatalf("read %d bytes with end size %d, want %d", len(got), end.GetSizeBytes(), len(data))
	}

	waitPastCutoff(t, h)
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.FileError = connect.NewWireError(connect.CodeNotFound, errors.New("read expired"))
	})
	release()
	if stream.Receive() || stream.Err() != nil {
		t.Fatalf("stream should end with OK after the end message: %v %v", stream.Msg(), stream.Err())
	}
}
