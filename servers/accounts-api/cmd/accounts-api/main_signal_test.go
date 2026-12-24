// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/metrics"
)

// The tests in this file cover the signal wiring of the real process. Signal
// registration is process-global, so they re-execute the test binary as a helper
// process that runs the production shutdownContext, newServer and runServers, and
// signal that process from the parent.

const (
	// signalHelperEnv switches the test binary into helper-process mode.
	signalHelperEnv            = "ACCOUNTS_API_SIGNAL_HELPER"
	signalHelperHealthy        = "healthy"
	signalHelperMetricsFailure = "metrics-failure"
	signalHelperPublicFailure  = "public-failure"
	signalHelperSignalFailure  = "signal-public-failure"
	signalHelperSignalDeadline = "signal-public-failure-deadline"
	signalHelperWrappedClose   = "wrapped-close"
	signalHelperTemporaryError = "temporary-accept-error"
	// helperDrainTimeout is the drain timeout of the helper. It is far above
	// every limit the parent test waits for, so an exit that waits for the drain
	// to time out is distinguishable from a prompt one.
	helperDrainTimeout = 30 * time.Second
	// publicListenerClosedLine is the helper line printed after its public
	// listener closed.
	publicListenerClosedLine = "public_listener_closed"
	// signalObservedLine is the helper line printed after its signal context
	// was cancelled. A signal that the parent sent is delivered to the helper
	// asynchronously, so a parent that must not let the helper finish before
	// the signal arrived waits for this line (see signalAndWaitForObservation).
	signalObservedLine = "signal_observed"
	// registrationReleasedLine is the helper line printed when the code under
	// test releases the signal registration.
	registrationReleasedLine = "signal_registration_released"
)

var errPublicAccept = errors.New("public accept failed permanently")

// TestSignalHelperProcess is not a test. The signal tests re-execute the test
// binary into it. It serves /ping, /slow?ms=<n> (a handler that blocks for n
// milliseconds) and /hold (a handler that blocks until the parent releases it
// over the helper's stdin), prints "listening <addr>", "slow_started" and
// "hold_started" lines, reports "signal_observed" once a signal reached it, and
// exits with runServers' result. The failure-first
// modes use the first control byte to fail Accept and the third to finish the
// worker. The other modes use one byte to release the held request.
func TestSignalHelperProcess(t *testing.T) {
	mode := os.Getenv(signalHelperEnv)
	switch mode {
	case signalHelperHealthy, signalHelperMetricsFailure, signalHelperPublicFailure,
		signalHelperSignalFailure, signalHelperSignalDeadline, signalHelperWrappedClose, signalHelperTemporaryError:
	default:
		t.Skip("helper process for the signal tests")
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	// The innermost public listener reports its closure, so the parent probes
	// the port only after the close and never races it (see
	// waitForListenerClosure). The other wrappers close through it.
	closing := &closeNotifyingListener{Listener: newTestListener(t), closed: make(chan struct{})}
	go func() {
		<-closing.closed
		fmt.Println(publicListenerClosedLine)
	}()
	var listener net.Listener = closing
	metricsListener := newTestListener(t)
	releaseRequest := make(chan struct{})
	worker := func(ctx context.Context) { <-ctx.Done() }
	timeout := helperDrainTimeout
	switch mode {
	case signalHelperMetricsFailure, signalHelperPublicFailure:
		failListener := make(chan struct{})
		finishWorker := make(chan struct{})
		if mode == signalHelperMetricsFailure {
			metricsListener = gatedMetricsListener{Listener: metricsListener, fail: failListener}
		} else {
			publicListener := listener
			listener = acceptErrorOnCloseListener{Listener: publicListener, err: errPublicAccept}
			go func() {
				<-failListener
				_ = publicListener.Close()
			}()
		}
		timeout = shutdownTimeout
		worker = func(ctx context.Context) {
			<-ctx.Done()
			logger.Info("worker_draining")
			<-finishWorker
			logger.Info("worker_finished")
		}
		go releaseOnControlInput(failListener, releaseRequest, finishWorker)
	default:
		switch mode {
		case signalHelperSignalFailure, signalHelperSignalDeadline:
			listener = newSignalAcceptListener(listener, errPublicAccept, func() { fmt.Println("public_accept_failed") })
		case signalHelperWrappedClose:
			err := fmt.Errorf("public listener closed: %w", net.ErrClosed)
			listener = acceptErrorOnCloseListener{Listener: listener, err: err}
		case signalHelperTemporaryError:
			listener = &temporaryAcceptListener{Listener: listener}
		}
		if mode == signalHelperSignalDeadline {
			timeout = time.Second
		}
		go releaseOnControlInput(releaseRequest)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /ping", func(w http.ResponseWriter, r *http.Request) {})
	mux.HandleFunc("GET /slow", func(w http.ResponseWriter, r *http.Request) {
		ms, _ := strconv.Atoi(r.URL.Query().Get("ms"))
		fmt.Println("slow_started")
		time.Sleep(time.Duration(ms) * time.Millisecond)
	})
	mux.HandleFunc("GET /hold", func(w http.ResponseWriter, r *http.Request) {
		fmt.Println("hold_started")
		select {
		case <-releaseRequest:
		case <-r.Context().Done():
		}
		if err := r.Context().Err(); err != nil {
			logger.Info("held_request_cancelled", slog.Any("error", err))
			http.Error(w, "request cancelled", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, heldResponseBody)
	})

	serveMetrics := func(ctx context.Context) error {
		return metrics.Serve(ctx, metricsListener, http.NotFoundHandler(), logger)
	}
	ctx, stop := shutdownContext()
	go func() {
		<-ctx.Done()
		fmt.Println(signalObservedLine)
	}()
	// The code under test gets a stop that reports the release of the signal
	// registration. The helper's own stop below stays silent.
	releaseRegistration := func() {
		fmt.Println(registrationReleasedLine)
		stop()
	}
	fmt.Println("listening", listener.Addr().String())
	err := runServers(ctx, releaseRegistration, newServer(mux, logger), listener, logger, timeout, nil, worker, runAsync, serveMetrics)
	stop()
	if err != nil {
		logger.Error("server_exited", slog.Any("error", err))
		os.Exit(1)
	}
	os.Exit(0)
}

// releaseOnControlInput opens each gate after a byte from the parent. Closing
// the pipe during cleanup opens any remaining gates.
func releaseOnControlInput(gates ...chan struct{}) {
	var control [1]byte
	for _, gate := range gates {
		_, _ = io.ReadFull(os.Stdin, control[:])
		close(gate)
	}
}

type gatedMetricsListener struct {
	net.Listener
	fail <-chan struct{}
}

// signalAcceptListener selects the injected error on the second Accept and
// holds it until Shutdown closes the loopback listener.
type signalAcceptListener struct {
	net.Listener
	err      error
	onFailed func()
	closed   chan struct{}
	accepted bool
}

func newSignalAcceptListener(listener net.Listener, err error, onFailed func()) *signalAcceptListener {
	return &signalAcceptListener{Listener: listener, err: err, onFailed: onFailed, closed: make(chan struct{})}
}

func (l *signalAcceptListener) Accept() (net.Conn, error) {
	if !l.accepted {
		conn, err := l.Listener.Accept()
		l.accepted = err == nil
		return conn, err
	}
	err := l.err
	l.onFailed()
	<-l.closed
	return nil, err
}

func (l *signalAcceptListener) Close() error {
	err := l.Listener.Close()
	close(l.closed)
	return err
}

type temporaryAcceptListener struct {
	net.Listener
	failed bool
}

func (l *temporaryAcceptListener) Accept() (net.Conn, error) {
	if !l.failed {
		l.failed = true
		return nil, &net.DNSError{Err: "temporary accept failure", IsTemporary: true}
	}
	return l.Listener.Accept()
}

func (l gatedMetricsListener) Accept() (net.Conn, error) {
	<-l.fail
	return nil, errMetricsAccept
}

// helperProcess is a running helper process and the output it printed.
type helperProcess struct {
	t      *testing.T
	cmd    *exec.Cmd
	addr   string
	exited chan struct{}
	out    *syncBuffer
	// control is the write end of the helper's stdin. Each byte opens one gate.
	control io.WriteCloser
}

func startHelperProcess(t *testing.T, mode string) *helperProcess {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the helper process is signalled with POSIX signals")
	}
	out := &syncBuffer{}
	cmd := exec.Command(os.Args[0], "-test.run=^TestSignalHelperProcess$")
	cmd.Env = append(os.Environ(), signalHelperEnv+"="+mode)
	cmd.Stdout = out
	cmd.Stderr = out
	control, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("create the helper control pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		_ = control.Close()
		t.Fatalf("start helper: %v", err)
	}
	h := &helperProcess{t: t, cmd: cmd, exited: make(chan struct{}), out: out, control: control}
	// Wait runs once, here: it reaps the process and flushes the output copy.
	go func() {
		_ = cmd.Wait()
		close(h.exited)
	}()
	t.Cleanup(func() {
		// Closing the control pipe releases a handler that is still held; the
		// kill and the reap then end the process whatever state it is in.
		_ = control.Close()
		_ = cmd.Process.Kill()
		<-h.exited
	})

	line := h.waitForLine("listening ")
	h.addr = strings.TrimSpace(line[strings.Index(line, "listening ")+len("listening "):])
	return h
}

// findCompleteLine returns the first newline-terminated line that contains substr.
func findCompleteLine(output, substr string) (string, bool) {
	for {
		line, rest, complete := strings.Cut(output, "\n")
		if !complete {
			return "", false
		}
		if strings.Contains(line, substr) {
			return line, true
		}
		output = rest
	}
}

// waitForLine returns the first complete output line that contains substr.
func (h *helperProcess) waitForLine(substr string) string {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if line, ok := findCompleteLine(h.out.String(), substr); ok {
			return line
		}
		select {
		case <-h.exited:
			// cmd.Wait has finished copying the child's output.
			output := h.out.String()
			if line, ok := findCompleteLine(output, substr); ok {
				return line
			}
			h.t.Fatalf("helper exited before printing a line containing %q; output:\n%s", substr, output)
		case <-time.After(10 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for a line containing %q; output so far:\n%s", substr, h.out.String())
		}
	}
}

func TestFindCompleteLineWaitsForNewline(t *testing.T) {
	t.Parallel()
	var out syncBuffer
	for _, fragment := range []string{"listening 127.0.0.1:345", "67"} {
		_, _ = out.Write([]byte(fragment))
		if line, ok := findCompleteLine(out.String(), "listening "); ok {
			t.Fatalf("matched unterminated readiness line %q", line)
		}
	}
	_, _ = out.Write([]byte("\n"))
	if line, ok := findCompleteLine(out.String(), "listening "); !ok || line != "listening 127.0.0.1:34567" {
		t.Fatalf("readiness match = %q, %t, want the complete listener address", line, ok)
	}
}

func TestFindCompleteLineSnapshots(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		output string
		marker string
		want   string
	}{
		{
			name:   "first readiness line before unfinished output",
			output: "listening 127.0.0.1:34567\nlistening 127.0.0.1:45678\nunfinished",
			marker: "listening ",
			want:   "listening 127.0.0.1:34567",
		},
		{
			name:   "complete exit marker in final output",
			output: "listening 127.0.0.1:34567\n{\"msg\":\"server_exited\"}\n",
			marker: `"msg":"server_exited"`,
			want:   `{"msg":"server_exited"}`,
		},
		{
			name:   "unterminated readiness line in final output",
			output: "listening 127.0.0.1:345",
			marker: "listening ",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			line, ok := findCompleteLine(tc.output, tc.marker)
			if line != tc.want || ok != (tc.want != "") {
				t.Fatalf("match = %q, %t, want %q, %t", line, ok, tc.want, tc.want != "")
			}
		})
	}
}

func (h *helperProcess) signal(sig syscall.Signal) {
	h.t.Helper()
	if err := h.cmd.Process.Signal(sig); err != nil {
		h.t.Fatalf("signal %v: %v", sig, err)
	}
}

// wait waits for the helper to exit within limit and returns its wait status.
// It fails the test immediately when the helper is still running after limit,
// so a slow exit never reaches the caller; callers only see a real exit.
func (h *helperProcess) wait(limit time.Duration) syscall.WaitStatus {
	h.t.Helper()
	select {
	case <-h.exited:
	case <-time.After(limit):
		h.t.Fatalf("helper still running %v after the signal; output:\n%s", limit, h.out.String())
	}
	return h.cmd.ProcessState.Sys().(syscall.WaitStatus)
}

// signalDuringFailureDrain sends sig to a helper whose drain a listener failure
// started and returns after the helper observed the signal. Two things make
// this a precondition of the tests that use it:
//
//   - The drain does not wait for the signal, and the helper finishes it from the
//     control bytes alone. The kernel delivers a signal to a thread of the
//     helper asynchronously, so on a loaded machine the signal can still be in
//     flight after the helper released its signal registration at the end of
//     its run. Such a signal terminates the process with the default action
//     and the exit status of the helper is then the signal, not the error. The
//     test would measure the delivery latency of the signal instead of the
//     production shutdown order. The helper cannot finish before the parent
//     released it, so the parent releases it only after the observation.
//   - The test asserts that the first signal does not break the drain. That
//     holds only if the code under test kept the signal registration until the
//     signal arrived, so the helper must not have released it before.
func (h *helperProcess) signalDuringFailureDrain(sig syscall.Signal) {
	h.t.Helper()
	if strings.Contains(h.out.String(), registrationReleasedLine) {
		h.t.Fatalf("the signal registration was released before the first signal; output:\n%s", h.out.String())
	}
	h.signal(sig)
	h.waitForLine(signalObservedLine)
}

// release opens the next gate in the helper.
func (h *helperProcess) release() {
	h.t.Helper()
	if _, err := h.control.Write([]byte{1}); err != nil {
		h.t.Fatalf("write the release byte to the helper control pipe: %v; output:\n%s", err, h.out.String())
	}
}

// finished reports whether the helper has exited.
func (h *helperProcess) finished() bool {
	select {
	case <-h.exited:
		return true
	default:
		return false
	}
}

// waitForListenerClosure waits until the helper closed its public listener and
// checks that the port then refuses connections. Shutdown logs
// server_shutdown_started before it closes the listeners. A probe that polled
// the port in that window could complete its handshake into the accept queue
// of the listener just before the close, and the close then resets that
// connection, so the probe dials only after the helper reported the close.
func (h *helperProcess) waitForListenerClosure() {
	h.t.Helper()
	h.waitForLine(publicListenerClosedLine)
	dialer := net.Dialer{Timeout: listenerProbeTimeout}
	refused, err := probeTCPRefusal(h.addr, dialer.Dial)
	if err != nil {
		h.t.Fatalf("%v; helper output:\n%s", err, h.out.String())
	}
	if !refused {
		h.t.Fatalf("helper listener at %s still accepts connections after it closed; output:\n%s", h.addr, h.out.String())
	}
}

// heldResponseBody is the exact body the /hold handler writes when the test
// releases it with a live request context.
const heldResponseBody = "completed"

// asyncResponse is the outcome of a getAsync request. A client or body read
// failure sets err; status and body then hold whatever arrived before it.
type asyncResponse struct {
	status int
	body   string
	err    error
}

// checkHeld reports why the response is not the completed /hold response:
// a request or body read error, a status other than 200, or a body that is
// empty, truncated or otherwise not heldResponseBody.
func (r asyncResponse) checkHeld() error {
	switch {
	case r.err != nil:
		return fmt.Errorf("held request failed with status %d and body %q: %w", r.status, r.body, r.err)
	case r.status != http.StatusOK:
		return fmt.Errorf("held request status = %d, want %d (body %q)", r.status, http.StatusOK, r.body)
	case r.body != heldResponseBody:
		return fmt.Errorf("held request body = %q, want %q", r.body, heldResponseBody)
	}
	return nil
}

// getAsync starts a GET and delivers the status code and the whole body, or
// the client or body read error.
func getAsync(url string) <-chan asyncResponse {
	return getAsyncContext(context.Background(), url)
}

// getAsyncContext is getAsync with a request that ctx can cancel. It reads the
// body to completion so that a handler that fails after it wrote the headers
// cannot pass as a clean response.
func getAsyncContext(ctx context.Context, url string) <-chan asyncResponse {
	result := make(chan asyncResponse, 1)
	go func() {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			result <- asyncResponse{err: err}
			return
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			result <- asyncResponse{err: err}
			return
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		result <- asyncResponse{status: resp.StatusCode, body: string(body), err: err}
	}()
	return result
}

// TestHeldResponseCheckRejectsIncompleteBodies is the negative control for the
// held-response assertions: a synthetic empty or truncated body, a body read
// error, a wrong status and a client error must each fail with a diagnostic.
func TestHeldResponseCheckRejectsIncompleteBodies(t *testing.T) {
	t.Parallel()

	readErr := io.ErrUnexpectedEOF
	for _, tc := range []struct {
		name string
		resp asyncResponse
		want string
	}{
		{name: "complete", resp: asyncResponse{status: http.StatusOK, body: heldResponseBody}},
		{name: "empty body", resp: asyncResponse{status: http.StatusOK}, want: `body = ""`},
		{name: "truncated body", resp: asyncResponse{status: http.StatusOK, body: "complet"}, want: `body = "complet"`},
		{name: "body read error", resp: asyncResponse{status: http.StatusOK, body: "comp", err: readErr}, want: "unexpected EOF"},
		{name: "client error", resp: asyncResponse{err: errors.New("dial failed")}, want: "dial failed"},
		{name: "wrong status", resp: asyncResponse{status: http.StatusServiceUnavailable, body: "request cancelled"}, want: "status = 503"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := tc.resp.checkHeld()
			if tc.want == "" {
				if err != nil {
					t.Fatalf("checkHeld() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("checkHeld() = %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

// TestGetAsyncReadsHeldBodyToCompletion drives getAsync against servers that
// deliver the full, an empty and a cut-short body, so the helper itself
// surfaces what a status-only helper discarded.
func TestGetAsyncReadsHeldBodyToCompletion(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		wantErr bool
		want    string
	}{
		{
			name: "complete",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, heldResponseBody)
			},
		},
		{
			name:    "empty body",
			handler: func(w http.ResponseWriter, r *http.Request) {},
			want:    `body = ""`,
		},
		{
			// The declared length exceeds what is written. The flush sends the
			// headers and the prefix before the abort closes the connection,
			// so the client reads a prefix and then an unexpected EOF.
			name: "truncated body",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Length", strconv.Itoa(len(heldResponseBody)))
				_, _ = io.WriteString(w, heldResponseBody[:4])
				w.(http.Flusher).Flush()
				panic(http.ErrAbortHandler)
			},
			wantErr: true,
			want:    "unexpected EOF",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(tc.handler)
			t.Cleanup(server.Close)

			select {
			case resp := <-getAsync(server.URL):
				if tc.wantErr && resp.err == nil {
					t.Errorf("getAsync error = nil, want a body read error; response %+v", resp)
				}
				err := resp.checkHeld()
				if tc.want == "" {
					if err != nil {
						t.Fatalf("checkHeld() = %v, want nil", err)
					}
					return
				}
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("checkHeld() = %v, want an error containing %q", err, tc.want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("getAsync did not deliver a response within 5s")
			}
		})
	}
}

func TestSecondTerminationSignalTerminatesProcessDuringDrain(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run(sig.String(), func(t *testing.T) {
			// The helper restores the inherited SIGINT disposition when it
			// releases its signal registration at the start of the drain.
			if sig == syscall.SIGINT && signal.Ignored(os.Interrupt) {
				t.Skip("parent process inherited an ignored SIGINT disposition")
			}
			h := startHelperProcess(t, signalHelperHealthy)
			// The request outlives the whole test, so only the second signal can
			// end the process before helperDrainTimeout.
			getAsync("http://" + h.addr + "/slow?ms=60000")
			h.waitForLine("slow_started")

			h.signal(sig)
			h.waitForLine("server_shutdown_started")
			h.signal(sig)

			status := h.wait(5 * time.Second)
			if !status.Signaled() || status.Signal() != sig {
				t.Errorf("wait status = %v, want terminated by %v", status, sig)
			}
			if strings.Contains(h.out.String(), "server_shutdown_completed") {
				t.Errorf("output reports a completed shutdown:\n%s", h.out.String())
			}
		})
	}
}

func TestSingleTerminationSignalDrainsInFlightRequestAndExitsZero(t *testing.T) {
	h := startHelperProcess(t, signalHelperHealthy)
	// The /hold handler returns only when the test releases it, so the request
	// is guaranteed to be in flight while the signal and the shutdown happen.
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	status := getAsyncContext(ctx, "http://"+h.addr+"/hold")
	h.waitForLine("hold_started")
	requireHeld := func(stage string) {
		t.Helper()
		select {
		case got := <-status:
			t.Fatalf("held request finished with status %d body %q err %v %s; output:\n%s", got.status, got.body, got.err, stage, h.out.String())
		default:
		}
		if h.finished() {
			t.Fatalf("helper exited %s; output:\n%s", stage, h.out.String())
		}
	}
	requireHeld("before the signal")

	h.signal(syscall.SIGTERM)
	h.waitForLine("server_shutdown_started")
	h.waitForListenerClosure()
	requireHeld("while the shutdown waits for the held request")
	if strings.Contains(h.out.String(), "server_shutdown_completed") {
		t.Fatalf("shutdown completed while the request was still held; output:\n%s", h.out.String())
	}

	h.release()
	select {
	case got := <-status:
		if err := got.checkHeld(); err != nil {
			t.Errorf("in-flight request: %v; output:\n%s", err, h.out.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("held request did not finish within 5s of the release; output:\n%s", h.out.String())
	}
	ws := h.wait(5 * time.Second)
	if !ws.Exited() || ws.ExitStatus() != 0 {
		t.Errorf("wait status = %v, want exit status 0", ws)
	}
	h.waitForLine("server_shutdown_completed")
}

func TestSingleTerminationSignalWithoutTrafficExitsZero(t *testing.T) {
	h := startHelperProcess(t, signalHelperHealthy)

	status, err := requestSignalHelperPing(t.Context(), "http://"+h.addr, 5*time.Second)
	if err != nil {
		t.Fatalf("GET /ping before any signal: %v; output:\n%s", err, h.out.String())
	}
	if status != http.StatusOK {
		t.Errorf("GET /ping status = %d, want %d", status, http.StatusOK)
	}

	h.signal(syscall.SIGTERM)
	h.waitForLine("server_shutdown_completed")
	ws := h.wait(5 * time.Second)
	if !ws.Exited() || ws.ExitStatus() != 0 {
		t.Errorf("wait status = %v, want exit status 0", ws)
	}
}

func requestSignalHelperPing(ctx context.Context, baseURL string, timeout time.Duration) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/ping", nil)
	if err != nil {
		return 0, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}

func TestSignalHelperPingTimesOutWaitingForHeaders(t *testing.T) {
	t.Parallel()

	received := make(chan struct{})
	release := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ping", func(w http.ResponseWriter, r *http.Request) {
		close(received)
		<-release
	})
	server := httptest.NewServer(mux)
	t.Cleanup(func() {
		close(release)
		server.Close()
	})

	result := make(chan error, 1)
	go func() {
		_, err := requestSignalHelperPing(t.Context(), server.URL, 500*time.Millisecond)
		result <- err
	}()
	select {
	case err := <-result:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("GET /ping error = %v, want context deadline exceeded", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("GET /ping did not return before the test deadline")
	}
	select {
	case <-received:
	default:
		t.Fatal("server did not receive GET /ping before the request deadline")
	}
}

func TestFirstTerminationSignalPreservesMetricsFailureDrain(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run(sig.String(), func(t *testing.T) {
			h := startHelperProcess(t, signalHelperMetricsFailure)
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			status := getAsyncContext(ctx, "http://"+h.addr+"/hold")
			h.waitForLine("hold_started")

			h.release() // Fail the bound metrics listener's Accept call.
			h.waitForLine("server_shutdown_started")
			h.waitForListenerClosure()

			h.signalDuringFailureDrain(sig)
			h.release() // Let the request finish.
			select {
			case got := <-status:
				if err := got.checkHeld(); err != nil {
					t.Errorf("in-flight request: %v; output:\n%s", err, h.out.String())
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("held request did not finish after release; output:\n%s", h.out.String())
			}

			h.waitForLine(`"msg":"worker_draining"`)
			h.release() // Let the worker finish.
			ws := h.wait(5 * time.Second)
			if !ws.Exited() || ws.ExitStatus() != 1 {
				t.Fatalf("wait status = %v, want exit status 1; output:\n%s", ws, h.out.String())
			}
			h.waitForLine(`"msg":"worker_finished"`)
			exitLog := h.waitForLine(`"msg":"server_exited"`)
			if !strings.Contains(exitLog, errMetricsAccept.Error()) {
				t.Fatalf("exit log lacks the original metrics error: %s", exitLog)
			}
		})
	}
}

func TestServePublicListenerFailureDrainsProcess(t *testing.T) {
	for _, tc := range []struct {
		name   string
		signal syscall.Signal
	}{
		{name: "without signal"},
		{name: "with SIGTERM", signal: syscall.SIGTERM},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := startHelperProcess(t, signalHelperPublicFailure)
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			status := getAsyncContext(ctx, "http://"+h.addr+"/hold")
			h.waitForLine("hold_started")

			h.release() // Close the public socket and inject a permanent Accept error.
			h.waitForLine("server_shutdown_started")
			h.waitForListenerClosure()
			if tc.signal != 0 {
				h.signalDuringFailureDrain(tc.signal)
			}
			h.release() // Let the held request finish with a live context.
			select {
			case got := <-status:
				if err := got.checkHeld(); err != nil {
					t.Fatalf("in-flight response: %v; output:\n%s", err, h.out.String())
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("held request did not finish after release; output:\n%s", h.out.String())
			}

			h.waitForLine(`"msg":"worker_draining"`)
			h.release()
			ws := h.wait(5 * time.Second)
			if !ws.Exited() || ws.ExitStatus() != 1 {
				t.Fatalf("wait status = %v, want exit status 1; output:\n%s", ws, h.out.String())
			}
			h.waitForLine(`"msg":"worker_finished"`)
			exitLog := h.waitForLine(`"msg":"server_exited"`)
			if strings.Count(exitLog, errPublicAccept.Error()) != 1 {
				t.Fatalf("exit log must contain the original public listener error once: %s", exitLog)
			}
		})
	}
}

func TestServePublicListenerDuringSignalDrain(t *testing.T) {
	for _, tc := range []struct {
		mode     string
		wantExit int
	}{
		{mode: signalHelperSignalFailure, wantExit: 1},
		{mode: signalHelperHealthy},
		{mode: signalHelperWrappedClose},
		{mode: signalHelperTemporaryError},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			h := startHelperProcess(t, tc.mode)
			request := runAsync(func() error {
				req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+h.addr+"/hold", nil)
				if err != nil {
					return err
				}
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					return err
				}
				defer resp.Body.Close()
				body, err := io.ReadAll(resp.Body)
				if err != nil {
					return err
				}
				if resp.StatusCode != http.StatusOK || string(body) != "completed" {
					return fmt.Errorf("GET /hold = %d %q, want 200 completed", resp.StatusCode, body)
				}
				return nil
			})
			h.waitForLine("hold_started")
			if tc.mode == signalHelperSignalFailure {
				h.waitForLine("public_accept_failed")
			}

			h.signal(syscall.SIGTERM)
			h.waitForLine("server_shutdown_started")
			h.waitForListenerClosure()
			h.release()
			select {
			case err := <-request:
				if err != nil {
					t.Fatalf("in-flight request failed: %v; output:\n%s", err, h.out.String())
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("held request did not finish after release; output:\n%s", h.out.String())
			}

			ws := h.wait(5 * time.Second)
			if !ws.Exited() || ws.ExitStatus() != tc.wantExit {
				t.Fatalf("wait status = %v, want exit status %d; output:\n%s", ws, tc.wantExit, h.out.String())
			}
			if tc.wantExit == 0 {
				if strings.Contains(h.out.String(), `"msg":"server_exited"`) {
					t.Fatalf("clean shutdown logged server_exited; output:\n%s", h.out.String())
				}
				return
			}
			exitLog := h.waitForLine(`"msg":"server_exited"`)
			if strings.Count(exitLog, errPublicAccept.Error()) != 1 {
				t.Fatalf("exit log must contain the original public listener error once: %s", exitLog)
			}
		})
	}
}

// stopOrderFixtureDeadline bounds how long the stop-order fixture waits for
// the code under test to call stop before it fails on its own.
const stopOrderFixtureDeadline = 5 * time.Second

// awaitServeFunc is the awaitServe signature so the fixture can run a
// deliberately broken implementation in the regression test below.
type awaitServeFunc func(ctx context.Context, stop func(), srv *http.Server, serveErr <-chan error, logger *slog.Logger, timeout time.Duration) error

// runStopOrderFixture runs await with an already-cancelled context and reports
// every stop-order violation through errorf. serveErr only becomes ready inside
// stop. That keeps the select in awaitServe from racing between a ready ctx and
// a ready serveErr, and it models Serve returning once the drain has started.
//
// await runs in its own goroutine. If it never calls stop, the fixture waits
// for deadline, then releases await by delivering the Serve result itself,
// waits for the goroutine to return and reports a targeted failure. No
// goroutine outlives the fixture. The goroutine results are read only after
// the done channel delivers, which orders them after every write in stop.
func runStopOrderFixture(await awaitServeFunc, deadline time.Duration, errorf func(format string, args ...any)) {
	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	serveErr := make(chan error, 1)
	var logsAtStop string
	stopCalls := 0
	stop := func() {
		stopCalls++
		logsAtStop = logs.String()
		serveErr <- http.ErrServerClosed
	}
	done := make(chan error, 1)
	go func() {
		done <- await(ctx, stop, &http.Server{}, serveErr, logger, time.Second)
	}()

	var awaitErr error
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	select {
	case awaitErr = <-done:
	case <-timer.C:
		// stop was never called, so nothing delivers the Serve result and
		// await blocks on serveErr. The channel has capacity 1 and is empty
		// on this path, so the send cannot block.
		serveErr <- http.ErrServerClosed
		awaitErr = <-done
		errorf("stop was not called within %s: awaitServe is blocked waiting for Serve and the fixture released it; logs:\n%s", deadline, logs.String())
	}

	if awaitErr != nil {
		errorf("awaitServe = %v, want nil", awaitErr)
	}
	if stopCalls != 1 {
		errorf("stop called %d times, want 1", stopCalls)
	}
	if strings.Contains(logsAtStop, "server_shutdown_started") {
		errorf("stop ran after server_shutdown_started was logged:\n%s", logsAtStop)
	}
	if !strings.Contains(logs.String(), "server_shutdown_started") {
		errorf("logs lack server_shutdown_started:\n%s", logs.String())
	}
}

func TestAwaitServeCallsStopBeforeLoggingShutdownStarted(t *testing.T) {
	t.Parallel()
	runStopOrderFixture(awaitServe, stopOrderFixtureDeadline, t.Errorf)
}

func TestStopOrderFixtureFailsWithinDeadlineWhenStopIsNeverCalled(t *testing.T) {
	t.Parallel()
	// Not calling stop mirrors a regression that drops the stop() call from
	// awaitServe. The fixture must fail with a targeted message, not hang.
	skipsStop := func(ctx context.Context, _ func(), srv *http.Server, serveErr <-chan error, logger *slog.Logger, timeout time.Duration) error {
		return awaitServe(ctx, func() {}, srv, serveErr, logger, timeout)
	}
	var failures []string
	start := time.Now()
	runStopOrderFixture(skipsStop, 50*time.Millisecond, func(format string, args ...any) {
		failures = append(failures, fmt.Sprintf(format, args...))
	})
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("fixture took %s, want it bounded by its deadline", elapsed)
	}
	var sawDeadline, sawCalls bool
	for _, f := range failures {
		sawDeadline = sawDeadline || strings.Contains(f, "stop was not called within")
		sawCalls = sawCalls || strings.Contains(f, "stop called 0 times, want 1")
	}
	if !sawDeadline || !sawCalls {
		t.Errorf("failures = %q, want the deadline message and the call-count message", failures)
	}
}

func TestAwaitServeDoesNotCallStopWhenServeFailsFirst(t *testing.T) {
	serveErr := make(chan error, 1)
	serveErr <- fmt.Errorf("accept failed")
	stopCalled := false
	err := awaitServe(context.Background(), func() { stopCalled = true }, &http.Server{}, serveErr, newTestLogger(), time.Second)
	if err == nil {
		t.Fatal("awaitServe = nil, want the serve error")
	}
	if stopCalled {
		t.Error("stop called on the serve-error path, want it left to the caller's defer")
	}
}
