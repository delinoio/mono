// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsand "github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// fixtureBound is the time that a cancellation fixture gives a command. It is
// a limit of the fixture itself and does not derive from the command context,
// so a regression that detaches an RPC from that context fails the test with
// a diagnostic instead of hanging it until the package test timeout.
const fixtureBound = 10 * time.Second

// holdOutcome names what ended the wait of a fixture handler.
type holdOutcome int

const (
	// holdRequestCanceled means the request context of the handler ended,
	// which is what a cancellation of the command causes.
	holdRequestCanceled holdOutcome = iota + 1
	// holdReleased means the fixture released the handler.
	holdReleased
	// holdFixtureDeadline means that neither of the two happened within the
	// bound of the fixture.
	holdFixtureDeadline
)

func (o holdOutcome) String() string {
	switch o {
	case holdRequestCanceled:
		return "request canceled"
	case holdReleased:
		return "released by the fixture"
	case holdFixtureDeadline:
		return "fixture deadline"
	}
	return fmt.Sprintf("unknown outcome %d", int(o))
}

// boundedFixture holds fake RPC handlers in flight and bounds a command run
// with a timer that is independent of the command context.
type boundedFixture struct {
	bound       time.Duration
	release     chan struct{}
	releaseOnce sync.Once

	mu       sync.Mutex
	outcomes []holdOutcome
	// observed receives every recorded outcome, so a test waits for the
	// handler to see the cancellation, which the server learns after the
	// command has ended.
	observed chan holdOutcome
}

func newBoundedFixture(bound time.Duration) *boundedFixture {
	return &boundedFixture{bound: bound, release: make(chan struct{}), observed: make(chan holdOutcome, 16)}
}

// record stores the outcome of one handler wait.
func (fx *boundedFixture) record(outcome holdOutcome) {
	fx.mu.Lock()
	fx.outcomes = append(fx.outcomes, outcome)
	fx.mu.Unlock()
	select {
	case fx.observed <- outcome:
	default:
	}
}

// waitOutcome waits for the next recorded handler outcome with a timer that
// is independent of the command context.
func (fx *boundedFixture) waitOutcome() (holdOutcome, error) {
	timer := time.NewTimer(fx.bound)
	defer timer.Stop()
	select {
	case outcome := <-fx.observed:
		return outcome, nil
	case <-timer.C:
		return 0, fmt.Errorf("no handler outcome within the fixture bound of %s", fx.bound)
	}
}

// heldError is the reply of a handler after its wait. It never returns a nil
// error, because a handler must not answer with a nil response.
func heldError(requestCtx context.Context) error {
	if err := requestCtx.Err(); err != nil {
		return err
	}
	return connect.NewError(connect.CodeUnavailable, errors.New("the fixture released the handler"))
}

// releaseHandlers ends every wait of a handler. It is safe to call twice.
func (fx *boundedFixture) releaseHandlers() {
	fx.releaseOnce.Do(func() { close(fx.release) })
}

// serve starts an unencrypted HTTP/2 loopback server for handler. The
// cleanup releases the handlers before it closes the server, because the
// server waits for handlers that are still in flight.
func (fx *boundedFixture) serve(t testing.TB, handler http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(handler)
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	t.Cleanup(srv.Close)
	t.Cleanup(fx.releaseHandlers)
	return srv
}

// hold keeps a handler in flight until its request context ends, the fixture
// releases it or the fixture deadline passes, and records which of the three
// happened. After a request cancellation it keeps holding the reply until the
// fixture releases the handler, so that the command reports its own result
// before the server answers.
func (fx *boundedFixture) hold(requestCtx context.Context) holdOutcome {
	timer := time.NewTimer(fx.bound)
	defer timer.Stop()
	var outcome holdOutcome
	select {
	case <-requestCtx.Done():
		outcome = holdRequestCanceled
		fx.record(outcome)
		select {
		case <-fx.release:
		case <-timer.C:
		}
	case <-fx.release:
		outcome = holdReleased
		fx.record(outcome)
	case <-timer.C:
		outcome = holdFixtureDeadline
		fx.record(outcome)
	}
	return outcome
}

// holdIgnoringCancellation models a server that never reacts to the
// cancellation of the request: only the fixture ends the wait.
func (fx *boundedFixture) holdIgnoringCancellation() holdOutcome {
	timer := time.NewTimer(2 * fx.bound)
	defer timer.Stop()
	outcome := holdReleased
	select {
	case <-fx.release:
	case <-timer.C:
		outcome = holdFixtureDeadline
	}
	fx.record(outcome)
	return outcome
}

// holdOutcomes returns the recorded outcomes in order.
func (fx *boundedFixture) holdOutcomes() []holdOutcome {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	return append([]holdOutcome(nil), fx.outcomes...)
}

// await runs fn on its own goroutine and waits for it with a timer that does
// not derive from any command context. When the bound passes, it releases the
// handlers, waits for fn to return and reports an error with the recorded
// handler outcomes, so a command that cannot end fails explicitly.
func (fx *boundedFixture) await(fn func() int) (int, error) {
	done := make(chan int, 1)
	go func() { done <- fn() }()
	timer := time.NewTimer(fx.bound)
	defer timer.Stop()
	select {
	case code := <-done:
		return code, nil
	case <-timer.C:
	}
	fx.releaseHandlers()
	grace := time.NewTimer(fx.bound)
	defer grace.Stop()
	select {
	case code := <-done:
		return code, fmt.Errorf("the command did not end within the fixture bound of %s and ended with exit %d only after the fixture released the handlers (handler outcomes: %v)", fx.bound, code, fx.holdOutcomes())
	case <-grace.C:
		return 0, fmt.Errorf("the command did not end within the fixture bound of %s and still ran %s after the fixture released the handlers (handler outcomes: %v)", fx.bound, fx.bound, fx.holdOutcomes())
	}
}

// runCommand runs the CLI against a loopback server with ctx as the command
// context and returns the outcome. It fails the test, after the fixture has
// released the handlers, when the command does not end within the bound.
func (fx *boundedFixture) runCommand(t testing.TB, ctx context.Context, args ...string) result {
	t.Helper()
	res, err := fx.runCommandErr(ctx, args...)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (fx *boundedFixture) runCommandErr(ctx context.Context, args ...string) (result, error) {
	var stdout, stderr bytes.Buffer
	code, err := fx.await(func() int {
		return Run(ctx, Env{
			Args:   args,
			Stdout: &stdout,
			Stderr: &stderr,
			LookupEnv: func(key string) (string, bool) {
				if key == ownsand.EnvAPIKey {
					return "osk_testkey", true
				}
				return "", false
			},
		})
	})
	if err != nil {
		return result{}, err
	}
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}, nil
}

// TestBoundedFixtureFailsExplicitlyWhenTheServerIgnoresCancellation checks
// the independent bound of the cancellation fixtures. The fake server never
// reacts to the cancellation of the request and the command context has no
// deadline of its own, so only the fixture bound can end the run. The bound
// must release the handler, wait for the command and report an explicit
// diagnostic instead of hanging.
func TestBoundedFixtureFailsExplicitlyWhenTheServerIgnoresCancellation(t *testing.T) {
	t.Parallel()
	fx := newBoundedFixture(300 * time.Millisecond)
	mux := http.NewServeMux()
	mux.Handle(ownsandv1connect.OrganizationServiceListOrganizationsProcedure, connect.NewUnaryHandler(
		ownsandv1connect.OrganizationServiceListOrganizationsProcedure,
		func(context.Context, *connect.Request[ownsandv1.ListOrganizationsRequest]) (*connect.Response[ownsandv1.ListOrganizationsResponse], error) {
			fx.holdIgnoringCancellation()
			return nil, connect.NewError(connect.CodeUnavailable, errors.New("fixture released the handler"))
		},
	))
	srv := fx.serve(t, mux)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := time.Now()
	_, err := fx.runCommandErr(ctx, "--no-color", "--api-url", srv.URL, "org", "list")
	if err == nil {
		t.Fatal("the run of a command that the server holds forever did not fail")
	}
	if !strings.Contains(err.Error(), "did not end within the fixture bound of 300ms") ||
		!strings.Contains(err.Error(), "released by the fixture") {
		t.Fatalf("diagnostic %q does not name the fixture bound and the released handler", err)
	}
	if elapsed := time.Since(started); elapsed >= fixtureBound {
		t.Fatalf("the failure took %s, which does not show an independent bound of 300ms", elapsed)
	}
	if got := fx.holdOutcomes(); len(got) != 1 || got[0] != holdReleased {
		t.Fatalf("handler outcomes %v, want one release by the fixture", got)
	}
}
