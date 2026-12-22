// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	ownsand "github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// notifyReader reports the first Read call on started and then delegates, so
// a test knows that the command is blocked in a read of standard input.
type notifyReader struct {
	r       io.Reader
	once    sync.Once
	started chan struct{}
}

func newNotifyReader(r io.Reader) *notifyReader {
	return &notifyReader{r: r, started: make(chan struct{})}
}

func (n *notifyReader) Read(p []byte) (int, error) {
	n.once.Do(func() { close(n.started) })
	return n.r.Read(p)
}

// blockedStdin returns a standard input that delivers no data until the test
// ends. The test ends the blocked read in t.Cleanup, so that no goroutine of
// the test outlives it.
func blockedStdin(t *testing.T) *notifyReader {
	t.Helper()
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close(); _ = pr.Close() })
	return newNotifyReader(pr)
}

// runInterrupted runs one invocation with stdin that never delivers data,
// waits until the command reads it, cancels the context as an interrupt does
// and returns the result. The test fails when the command does not end after
// the cancellation.
func runInterrupted(t *testing.T, r *runner, args ...string) result {
	t.Helper()
	stdin := blockedStdin(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out, errb bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- Run(ctx, Env{
			Args:   args,
			Stdin:  stdin,
			Stdout: &out,
			Stderr: &errb,
			LookupEnv: func(k string) (string, bool) {
				v, ok := r.env[k]
				return v, ok
			},
			LoginPollInterval: 10 * time.Millisecond,
		})
	}()
	select {
	case <-stdin.started:
	case code := <-done:
		t.Fatalf("the command ended with %d before it read standard input: %s", code, errb.String())
	case <-time.After(30 * time.Second):
		t.Fatal("the command did not read standard input")
	}
	cancel()
	select {
	case code := <-done:
		return result{code: code, stdout: out.String(), stderr: errb.String()}
	case <-time.After(30 * time.Second):
		t.Fatal("the command did not end after the cancellation")
	}
	return result{}
}

func TestMemberAcceptInterruptedWhileReadingStandardInput(t *testing.T) {
	r := newRunner(t)
	res := runInterrupted(t, r, "--no-color", "member", "accept")
	if res.code != ExitInterrupted {
		t.Fatalf("exit %d, want %d (stderr %q)", res.code, ExitInterrupted, res.stderr)
	}
	if !strings.Contains(res.stderr, "error: interrupted") {
		t.Fatalf("stderr %q does not say that the command was interrupted", res.stderr)
	}
	for _, c := range r.f.callNames() {
		if c == "AcceptInvitation" {
			t.Fatal("AcceptInvitation was sent after the interrupt")
		}
	}
}

func TestMemberAcceptDeadlineWhileReadingStandardInput(t *testing.T) {
	r := newRunner(t)
	stdin := blockedStdin(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	var out, errb bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- Run(ctx, Env{
			Args:   []string{"--no-color", "member", "accept"},
			Stdin:  stdin,
			Stdout: &out,
			Stderr: &errb,
			LookupEnv: func(k string) (string, bool) {
				v, ok := r.env[k]
				return v, ok
			},
		})
	}()
	var code int
	select {
	case code = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the command did not end after its deadline")
	}
	select {
	case <-stdin.started:
	default:
		t.Fatal("the command ended without a read of standard input")
	}
	want := result{code: ExitError, stderr: "error: read the invitation secret: context deadline exceeded\n"}
	if got := (result{code: code, stdout: out.String(), stderr: errb.String()}); got != want {
		t.Fatalf("member accept after the deadline = %+v, want %+v", got, want)
	}
	if calls := r.f.callNames(); len(calls) != 0 {
		t.Errorf("API received calls after the deadline: %v", calls)
	}
}

func TestMemberAcceptRPCCancellation(t *testing.T) {
	for _, tc := range []struct {
		name       string
		interrupt  bool
		wantCode   int
		wantStderr string
	}{
		{"local interrupt", true, ExitInterrupted, "error: interrupted\n"},
		{"server cancellation", false, ExitError, "error: canceled: fixture server cancellation\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			release := make(chan struct{})
			defer close(release)
			handler := connect.NewUnaryHandler(
				ownsandv1connect.MemberServiceAcceptInvitationProcedure,
				func(context.Context, *connect.Request[ownsandv1.AcceptInvitationRequest]) (*connect.Response[ownsandv1.AcceptInvitationResponse], error) {
					if tc.interrupt {
						cancel()
						// Keep the RPC in flight until the client reports its result.
						select {
						case <-release:
						case <-time.After(30 * time.Second):
						}
					}
					return nil, connect.NewError(connect.CodeCanceled, errors.New("fixture server cancellation"))
				},
			)
			srv := httptest.NewUnstartedServer(handler)
			srv.Config.Protocols = new(http.Protocols)
			srv.Config.Protocols.SetUnencryptedHTTP2(true)
			srv.Start()
			t.Cleanup(srv.Close)

			var out, errb bytes.Buffer
			code := Run(ctx, Env{
				Args:   []string{"--no-color", "--api-url", srv.URL, "member", "accept"},
				Stdin:  strings.NewReader("osi_fixture\n"),
				Stdout: &out,
				Stderr: &errb,
				LookupEnv: func(key string) (string, bool) {
					if key == ownsand.EnvAPIKey {
						return "osk_testkey", true
					}
					return "", false
				},
			})
			if code != tc.wantCode || out.Len() != 0 || errb.String() != tc.wantStderr {
				t.Fatalf("exit %d, stdout %q, stderr %q; want exit %d, empty stdout, stderr %q", code, out.String(), errb.String(), tc.wantCode, tc.wantStderr)
			}
		})
	}
}

func TestOrganizationListRPCCancellation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		cancelOnEntry bool
		deadline      time.Duration
		serverError   error
		wantCode      int
		wantStderr    string
	}{
		{
			name: "local interrupt", cancelOnEntry: true,
			wantCode: ExitInterrupted, wantStderr: "error: interrupted\n",
		},
		{
			name:        "server cancellation",
			serverError: connect.NewError(connect.CodeCanceled, errors.New("fixture server cancellation")),
			wantCode:    ExitError,
			wantStderr:  "error: canceled: fixture server cancellation\n",
		},
		{
			name: "local deadline", deadline: 2 * time.Second,
			wantCode: ExitError, wantStderr: "error: deadline_exceeded: context deadline exceeded\n",
		},
		{name: "success", wantCode: ExitOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			timeout := 15 * time.Second
			if tc.deadline > 0 {
				timeout = tc.deadline
			}
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			fx := newBoundedFixture(fixtureBound)
			handler := connect.NewUnaryHandler(
				ownsandv1connect.OrganizationServiceListOrganizationsProcedure,
				func(requestCtx context.Context, _ *connect.Request[ownsandv1.ListOrganizationsRequest]) (*connect.Response[ownsandv1.ListOrganizationsResponse], error) {
					if tc.cancelOnEntry {
						cancel()
					}
					if tc.cancelOnEntry || tc.deadline > 0 {
						// Hold the response until the client has reported its result.
						fx.hold(requestCtx)
						return nil, heldError(requestCtx)
					}
					if tc.serverError != nil {
						return nil, tc.serverError
					}
					return connect.NewResponse(&ownsandv1.ListOrganizationsResponse{
						Organizations: []*ownsandv1.Organization{{Name: "fixture organization"}},
					}), nil
				},
			)
			srv := fx.serve(t, handler)

			res := fx.runCommand(t, ctx, "--no-color", "--api-url", srv.URL, "org", "list")
			if res.code != tc.wantCode || res.stderr != tc.wantStderr {
				t.Fatalf("exit %d, stderr %q; want exit %d, stderr %q", res.code, res.stderr, tc.wantCode, tc.wantStderr)
			}
			if tc.wantCode == ExitOK {
				if !strings.Contains(res.stdout, "fixture organization") {
					t.Fatalf("stdout %q does not contain the organization", res.stdout)
				}
			} else if res.stdout != "" {
				t.Fatalf("stdout %q, want empty output", res.stdout)
			}
			if tc.cancelOnEntry || tc.deadline > 0 {
				requireRequestCanceled(t, fx)
			}
		})
	}
}

// requireRequestCanceled fails unless the fixture observed exactly one request
// that the command canceled, which shows that the cancellation of the command
// reached the RPC.
func requireRequestCanceled(t testing.TB, fx *boundedFixture) {
	t.Helper()
	outcome, err := fx.waitOutcome()
	if err != nil {
		t.Fatalf("the server did not observe request cancellation: %v", err)
	}
	if outcome != holdRequestCanceled {
		t.Fatalf("handler outcome %q, want %q", outcome, holdRequestCanceled)
	}
}

func TestSandboxCreateRPCCancellation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		interrupt  bool
		deadline   time.Duration
		wantCode   int
		wantStderr string
	}{
		{name: "local interrupt", interrupt: true, wantCode: ExitInterrupted, wantStderr: "error: interrupted\n"},
		{name: "server cancellation", wantCode: ExitError, wantStderr: "error: canceled: fixture server cancellation\n"},
		{name: "local deadline", deadline: 2 * time.Second, wantCode: ExitError, wantStderr: "error: context deadline exceeded\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			timeout := 5 * time.Second
			if tc.deadline > 0 {
				timeout = tc.deadline
			}
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			arrived := make(chan struct{})
			var firstRequest sync.Once
			fx := newBoundedFixture(fixtureBound)
			handler := connect.NewUnaryHandler(
				ownsandv1connect.SandboxServiceCreateSandboxProcedure,
				func(requestCtx context.Context, _ *connect.Request[ownsandv1.CreateSandboxRequest]) (*connect.Response[ownsandv1.CreateSandboxResponse], error) {
					firstRequest.Do(func() { close(arrived) })
					if tc.interrupt {
						cancel()
					}
					if tc.interrupt || tc.deadline > 0 {
						// Keep the RPC in flight until the client reports its result.
						fx.hold(requestCtx)
					}
					return nil, connect.NewError(connect.CodeCanceled, errors.New("fixture server cancellation"))
				},
			)
			server := fx.serve(t, handler)

			res := fx.runCommand(t, ctx,
				"--no-color", "--api-url", server.URL,
				"--org", "01900000-0000-7000-a000-000000000010",
				"sandbox", "create", "--image", "linux", "--idle-ttl", "30m", "--max-ttl", "1h",
				"--vcpu", "1", "--memory", "512", "--disk", "10", "--wait=false",
			)
			if res.code != tc.wantCode || res.stdout != "" || res.stderr != tc.wantStderr {
				t.Fatalf("exit %d, stdout %q, stderr %q; want exit %d, empty stdout, stderr %q", res.code, res.stdout, res.stderr, tc.wantCode, tc.wantStderr)
			}
			select {
			case <-arrived:
			default:
				t.Fatal("the server did not receive CreateSandbox")
			}
			if tc.interrupt || tc.deadline > 0 {
				requireRequestCanceled(t, fx)
			}
		})
	}
}

// waitFixtureIDs are the organization and sandbox IDs of the create and wait
// fixtures, in the UUID v7 format that the SDK validates.
const (
	waitFixtureOrg     = "01900000-0000-7000-a000-000000000010"
	waitFixtureSandbox = "01900000-0000-7000-a000-000000000020"
	waitFixtureCreated = "Created sandbox " + waitFixtureSandbox + "; waiting until it is ready...\n"
)

// TestSandboxCreateWaitCancellation runs `sandbox create` with the default
// wait against a loopback server whose CreateSandbox reply is CREATING. Each
// case sends one CreateSandbox request and decides how the wait ends.
func TestSandboxCreateWaitCancellation(t *testing.T) {
	t.Parallel()
	type waitEnd int
	const (
		// endInterruptInPoll cancels the command while GetSandbox is in flight.
		endInterruptInPoll waitEnd = iota + 1
		// endInterruptInDelay cancels the command after the first GetSandbox
		// reply, while the SDK waits for the next poll.
		endInterruptInDelay
		// endServerCancellation answers GetSandbox with a wire cancellation
		// while the command context is live.
		endServerCancellation
		// endDeadline lets the command deadline pass while GetSandbox is in
		// flight.
		endDeadline
		// endRunning answers GetSandbox with RUNNING.
		endRunning
	)
	for _, tc := range []struct {
		name       string
		end        waitEnd
		deadline   time.Duration
		wantCode   int
		wantStderr string
		// wantCanceled is true when the server must see the cancellation of
		// the in-flight GetSandbox request.
		wantCanceled bool
		wantPolls    int
	}{
		{
			name: "interrupt while GetSandbox is in flight", end: endInterruptInPoll,
			wantCode: ExitInterrupted, wantStderr: waitFixtureCreated + "error: interrupted\n",
			wantCanceled: true, wantPolls: 1,
		},
		{
			name: "interrupt during the poll delay", end: endInterruptInDelay,
			wantCode: ExitInterrupted, wantStderr: waitFixtureCreated + "error: interrupted\n",
			wantPolls: 1,
		},
		{
			name: "server cancellation with a live context", end: endServerCancellation,
			wantCode: ExitError, wantStderr: waitFixtureCreated + "error: canceled: fixture server cancellation\n",
			wantPolls: 1,
		},
		{
			name: "local deadline", end: endDeadline, deadline: 2 * time.Second,
			wantCode: ExitError, wantStderr: waitFixtureCreated + "error: context deadline exceeded\n",
			wantCanceled: true, wantPolls: 1,
		},
		{name: "success", end: endRunning, wantCode: ExitOK, wantStderr: waitFixtureCreated, wantPolls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			timeout := 15 * time.Second
			if tc.deadline > 0 {
				timeout = tc.deadline
			}
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			fx := newBoundedFixture(fixtureBound)
			var (
				mu      sync.Mutex
				creates int
				polls   int
			)
			sandbox := func(state ownsandv1.SandboxState) *ownsandv1.Sandbox {
				return &ownsandv1.Sandbox{
					SandboxId: waitFixtureSandbox, OrganizationId: waitFixtureOrg, State: state,
					CreateTime: timestamppb.Now(),
				}
			}
			mux := http.NewServeMux()
			mux.Handle(ownsandv1connect.SandboxServiceCreateSandboxProcedure, connect.NewUnaryHandler(
				ownsandv1connect.SandboxServiceCreateSandboxProcedure,
				func(context.Context, *connect.Request[ownsandv1.CreateSandboxRequest]) (*connect.Response[ownsandv1.CreateSandboxResponse], error) {
					mu.Lock()
					creates++
					mu.Unlock()
					return connect.NewResponse(&ownsandv1.CreateSandboxResponse{Sandbox: sandbox(ownsandv1.SandboxState_SANDBOX_STATE_CREATING)}), nil
				},
			))
			mux.Handle(ownsandv1connect.SandboxServiceGetSandboxProcedure, connect.NewUnaryHandler(
				ownsandv1connect.SandboxServiceGetSandboxProcedure,
				func(requestCtx context.Context, _ *connect.Request[ownsandv1.GetSandboxRequest]) (*connect.Response[ownsandv1.GetSandboxResponse], error) {
					mu.Lock()
					polls++
					n := polls
					mu.Unlock()
					if n > 1 {
						// The poll interval is 2 seconds, so a second poll shows that
						// the wait went on after the case ended it.
						return nil, connect.NewError(connect.CodeInternal, errors.New("fixture saw an unexpected second GetSandbox"))
					}
					switch tc.end {
					case endInterruptInPoll:
						cancel()
						fx.hold(requestCtx)
						return nil, heldError(requestCtx)
					case endInterruptInDelay:
						// Cancel while the SDK sleeps before the next poll.
						time.AfterFunc(200*time.Millisecond, cancel)
						return connect.NewResponse(&ownsandv1.GetSandboxResponse{Sandbox: sandbox(ownsandv1.SandboxState_SANDBOX_STATE_CREATING)}), nil
					case endServerCancellation:
						return nil, connect.NewError(connect.CodeCanceled, errors.New("fixture server cancellation"))
					case endDeadline:
						fx.hold(requestCtx)
						return nil, heldError(requestCtx)
					}
					return connect.NewResponse(&ownsandv1.GetSandboxResponse{Sandbox: sandbox(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)}), nil
				},
			))
			srv := fx.serve(t, mux)

			res := fx.runCommand(t, ctx, "--no-color", "--api-url", srv.URL, "--org", waitFixtureOrg,
				"sandbox", "create", "--image", "linux", "--idle-ttl", "30m", "--max-ttl", "1h",
				"--vcpu", "1", "--memory", "512", "--disk", "10")
			if res.code != tc.wantCode || res.stderr != tc.wantStderr {
				t.Fatalf("exit %d, stderr %q; want exit %d, stderr %q", res.code, res.stderr, tc.wantCode, tc.wantStderr)
			}
			if tc.wantCode == ExitOK {
				if !strings.Contains(res.stdout, waitFixtureSandbox) {
					t.Fatalf("stdout %q does not carry the sandbox ID", res.stdout)
				}
			} else if res.stdout != "" {
				t.Fatalf("stdout %q, want empty output", res.stdout)
			}
			if tc.wantCanceled {
				requireRequestCanceled(t, fx)
			}
			mu.Lock()
			defer mu.Unlock()
			if creates != 1 || polls != tc.wantPolls {
				t.Fatalf("%d CreateSandbox and %d GetSandbox requests, want 1 and %d", creates, polls, tc.wantPolls)
			}
		})
	}
}

func TestFileWriteInterruptedWhileReadingStandardInput(t *testing.T) {
	r := newRunner(t)
	res := runInterrupted(t, r, "--no-color", "file", "write", r.f.sb, "/tmp/x")
	if res.code != ExitInterrupted {
		t.Fatalf("exit %d, want %d (stderr %q)", res.code, ExitInterrupted, res.stderr)
	}
	if !strings.Contains(res.stderr, "interrupted; the write was not finished") {
		t.Fatalf("stderr %q does not say that the write was not finished", res.stderr)
	}
	r.f.mu.Lock()
	writes := r.f.writes
	r.f.mu.Unlock()
	if writes != 0 {
		t.Fatalf("%d WriteFile requests were sent after the interrupt", writes)
	}
}

// Data on standard input and in --secret-file keeps working through the
// ctx-aware reader.
func TestMemberAcceptAndFileWriteStillReadStandardInput(t *testing.T) {
	r := newRunner(t)
	r.stdin = "osi_from_stdin\n"
	if res := r.run("member", "accept"); res.code != ExitOK {
		t.Fatalf("member accept: exit %d (stderr %q)", res.code, res.stderr)
	}
	r.stdin = "hello"
	if res := r.run("file", "write", r.f.sb, "/tmp/x"); res.code != ExitOK {
		t.Fatalf("file write: exit %d (stderr %q)", res.code, res.stderr)
	}
}

func TestCtxReaderPassesDataAndEOF(t *testing.T) {
	cr := newCtxReader(context.Background(), strings.NewReader("abc"))
	got, err := io.ReadAll(cr)
	if err != nil || string(got) != "abc" {
		t.Fatalf("ReadAll = %q, %v", got, err)
	}
}

const ctxReaderPhaseTimeout = 30 * time.Second

func readCtxAsync(r *ctxReader, buf []byte) <-chan readResult {
	done := make(chan readResult, 1)
	go func() {
		n, err := r.Read(buf)
		done <- readResult{n: n, err: err}
	}()
	return done
}

func cancelReadAfterStart(t *testing.T, cancel context.CancelFunc, started <-chan struct{}, done <-chan readResult) {
	t.Helper()
	select {
	case <-started:
	case end := <-done:
		t.Fatalf("Read returned (%d, %v) before the underlying read started", end.n, end.err)
	case <-time.After(ctxReaderPhaseTimeout):
		t.Fatal("the underlying read did not start before the deadline")
	}
	select {
	case end := <-done:
		t.Fatalf("Read returned (%d, %v) before cancellation", end.n, end.err)
	default:
	}
	cancel()
}

func requireCanceledRead(t *testing.T, done <-chan readResult, phase string) {
	t.Helper()
	select {
	case end := <-done:
		if end.n != 0 || !errors.Is(end.err, context.Canceled) {
			t.Fatalf("%s returned (%d, %v), want (0, context.Canceled)", phase, end.n, end.err)
		}
	case <-time.After(ctxReaderPhaseTimeout):
		t.Fatalf("%s did not return before the deadline", phase)
	}
}

func TestCtxReaderReturnsTheContextErrorWhileBlocked(t *testing.T) {
	stdin := blockedStdin(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cr := newCtxReader(ctx, stdin)
	buf := make([]byte, 8)
	done := readCtxAsync(cr, buf)
	cancelReadAfterStart(t, cancel, stdin.started, done)
	requireCanceledRead(t, done, "initial Read after cancellation")
	requireCanceledRead(t, readCtxAsync(cr, buf), "repeat Read after cancellation")
}

type pipeReadRecorder struct {
	pipe     *io.PipeReader
	received chan string
}

func (r *pipeReadRecorder) Read(buf []byte) (int, error) {
	n, err := r.pipe.Read(buf)
	r.received <- string(buf[:n])
	return n, err
}

// After Read returned for the context, a late result of the abandoned read
// must not reach the caller's buffer.
func TestCtxReaderDoesNotWriteToTheCallerBufferAfterCancellation(t *testing.T) {
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close(); _ = pr.Close() })
	received := make(chan string, 1)
	stdin := newNotifyReader(&pipeReadRecorder{pipe: pr, received: received})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cr := newCtxReader(ctx, stdin)
	const sentinel = "........"
	buf := []byte(sentinel)
	done := readCtxAsync(cr, buf)
	cancelReadAfterStart(t, cancel, stdin.started, done)
	requireCanceledRead(t, done, "initial Read after cancellation")

	const late = "late"
	written := make(chan readResult, 1)
	go func() {
		n, err := pw.Write([]byte(late))
		written <- readResult{n: n, err: err}
	}()
	select {
	case result := <-written:
		if result.n != len(late) || result.err != nil {
			t.Fatalf("late pipe write returned (%d, %v), want (%d, nil)", result.n, result.err, len(late))
		}
	case <-time.After(ctxReaderPhaseTimeout):
		t.Fatal("the late pipe write did not complete before the deadline")
	}
	select {
	case got := <-received:
		if got != late {
			t.Fatalf("the abandoned read received %q, want %q", got, late)
		}
	case <-time.After(ctxReaderPhaseTimeout):
		t.Fatal("the abandoned read did not report receiving late input before the deadline")
	}
	if string(buf) != sentinel {
		t.Fatalf("the caller buffer contains %q after cancellation, want %q", buf, sentinel)
	}
}

// execSignalWriter closes signal when it receives the first write that
// contains marker, so a test interrupts an exec only after the CLI has
// written the output that the fixture sent. It fails every write after the
// first marker write when failAfter is set.
type execSignalWriter struct {
	marker    string
	failAfter error
	signal    chan struct{}

	mu     sync.Mutex
	once   sync.Once
	marked bool
	buf    bytes.Buffer
}

func newExecSignalWriter(marker string, failAfter error) *execSignalWriter {
	return &execSignalWriter{marker: marker, failAfter: failAfter, signal: make(chan struct{})}
}

func (w *execSignalWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.marked && w.failAfter != nil {
		return 0, w.failAfter
	}
	n, err := w.buf.Write(p)
	if strings.Contains(string(p), w.marker) {
		w.marked = true
		w.once.Do(func() { close(w.signal) })
	}
	return n, err
}

func (w *execSignalWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// runExecInterrupted runs a stalling exec, cancels the context once the CLI
// wrote the marker to standard output and returns the result.
func runExecInterrupted(t *testing.T, r *runner, stdout *execSignalWriter, args ...string) result {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var errb bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- Run(ctx, Env{
			Args:   args,
			Stdin:  strings.NewReader(""),
			Stdout: stdout,
			Stderr: &errb,
			LookupEnv: func(k string) (string, bool) {
				v, ok := r.env[k]
				return v, ok
			},
		})
	}()
	select {
	case <-stdout.signal:
	case code := <-done:
		t.Fatalf("the command ended with %d before it wrote the output: stdout %q, stderr %q", code, stdout.String(), errb.String())
	case <-time.After(20 * time.Second):
		t.Fatal("the command did not write the output")
	}
	cancel()
	select {
	case code := <-done:
		return result{code: code, stdout: stdout.String(), stderr: errb.String()}
	case <-time.After(20 * time.Second):
		t.Fatal("the command did not end after the cancellation")
	}
	return result{}
}

const execInterruptDiagnostic = "error: interrupted; the command keeps running in the sandbox\n"

// TestExecJSONInterruptFlushesHeldBackBytes checks that an interrupt writes
// the held-back bytes of an incomplete character in JSON mode and leaves the
// output unchanged when nothing is held back, with --binary and in text mode.
func TestExecJSONInterruptFlushesHeldBackBytes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		command   string
		json      bool
		execFlags []string
		marker    string
	}{
		{name: "held back bytes", command: "stall-partial", json: true, marker: `"data":"a"`},
		{name: "no held back bytes", command: "stall-complete", json: true, marker: `"data":"ab"`},
		{name: "binary", command: "stall-partial", json: true, execFlags: []string{"--binary"}, marker: `"data_base64"`},
		{name: "text", command: "stall-partial", marker: "a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			stdout := newExecSignalWriter(tc.marker, nil)
			args := []string{"--no-color"}
			if tc.json {
				args = append(args, "--format", "json")
			}
			args = append(args, "sandbox", "exec")
			args = append(args, tc.execFlags...)
			args = append(args, r.f.sb, "--", tc.command)
			res := runExecInterrupted(t, r, stdout, args...)
			if res.code != ExitInterrupted || res.stderr != execInterruptDiagnostic {
				t.Fatalf("exit %d, stderr %q; want exit %d, stderr %q", res.code, res.stderr, ExitInterrupted, execInterruptDiagnostic)
			}
			var got []string
			if tc.json {
				for _, event := range decodeExecJSONEvents(t, res.stdout) {
					if k, _ := event["event"].(string); k == "stdout" {
						got = append(got, fmt.Sprintf("%v:%v:%v", event["offset"], event["data"], event["data_base64"]))
					}
				}
			}
			switch tc.name {
			case "held back bytes":
				if want := []string{"0:a:<nil>", "1:�:<nil>"}; !slices.Equal(got, want) {
					t.Fatalf("stdout events %q, want %q (stdout %q)", got, want, res.stdout)
				}
			case "no held back bytes":
				if want := []string{"0:ab:<nil>"}; !slices.Equal(got, want) {
					t.Fatalf("stdout events %q, want %q (stdout %q)", got, want, res.stdout)
				}
			case "binary":
				if want := []string{"0:<nil>:YeKC"}; !slices.Equal(got, want) {
					t.Fatalf("stdout events %q, want %q (stdout %q)", got, want, res.stdout)
				}
			case "text":
				if res.stdout != "a\xe2\x82" {
					t.Fatalf("stdout %q, want the raw bytes", res.stdout)
				}
			}
		})
	}
}

// TestExecJSONInterruptFlushWriteErrorExitsWithError checks that a failed
// write of the held-back bytes follows the ordinary output error handling.
func TestExecJSONInterruptFlushWriteErrorExitsWithError(t *testing.T) {
	t.Parallel()
	r := newRunner(t)
	stdout := newExecSignalWriter(`"data":"a"`, errDiskFull)
	res := runExecInterrupted(t, r, stdout, "--no-color", "--format", "json", "sandbox", "exec", r.f.sb, "--", "stall-partial")
	if want := "error: " + errDiskFull.Error() + "\n"; res.code != ExitError || res.stderr != want {
		t.Fatalf("exit %d, stderr %q; want exit %d, stderr %q", res.code, res.stderr, ExitError, want)
	}
	if strings.Contains(res.stdout, "�") {
		t.Fatalf("stdout %q contains the replacement text that the writer rejected", res.stdout)
	}
}
