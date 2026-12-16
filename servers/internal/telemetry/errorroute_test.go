// SPDX-License-Identifier: FSL-1.1-ALv2

package telemetry

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"

	"go.opentelemetry.io/otel"
)

// isolateErrorRoute makes a test leave the process-wide SDK error route as it
// found it: the global handler and the target of sdkErrors. The SDK lets the
// first otel.SetErrorHandler call of a process assign the delegate of its
// default handler for good, so a test that restores only the handler it saw
// before would leave the writer of its New call as that delegate. Remove this
// helper together with the sdkErrors workaround.
func isolateErrorRoute(t *testing.T) {
	t.Helper()
	handler := otel.GetErrorHandler()
	target := sdkErrors.target.Load()
	t.Cleanup(func() {
		sdkErrors.target.Store(target)
		// The SDK logs a complaint when it sets the default handler again.
		if otel.GetErrorHandler() != handler {
			otel.SetErrorHandler(handler)
		}
	})
}

// recordingHandler is an SDK error handler that keeps the errors it receives.
type recordingHandler struct {
	mu   sync.Mutex
	errs []error
}

func (h *recordingHandler) Handle(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.errs = append(h.errs, err)
}

func (h *recordingHandler) messages() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for _, err := range h.errs {
		out = append(out, err.Error())
	}
	return out
}

// invalidDSNEnv makes New fail late: after the SDK error route is set, because
// the report client rejects the DSN.
func invalidDSNEnv(name string) (string, bool) {
	if name == EnvSentryDSN {
		return "not a dsn", true
	}
	return "", false
}

func TestFailedNewKeepsInstalledErrorHandler(t *testing.T) {
	clearResourceEnv(t)
	clearSentryEnv(t)
	isolateErrorRoute(t)
	custom := &recordingHandler{}
	otel.SetErrorHandler(custom)

	var out bytes.Buffer
	_, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: &out, LookupEnv: invalidDSNEnv})
	if err == nil || !strings.Contains(err.Error(), EnvSentryDSN) {
		t.Fatalf("New error = %v, want the invalid DSN error", err)
	}
	if got := otel.GetErrorHandler(); got != otel.ErrorHandler(custom) {
		t.Errorf("global handler after failed New = %T, want the handler installed before", got)
	}
	otel.Handle(errors.New("after_failed_new"))
	if got := custom.messages(); len(got) != 1 || got[0] != "after_failed_new" {
		t.Errorf("custom handler received %v, want the error after the failed New", got)
	}
	if out.Len() != 0 {
		t.Errorf("failed New wrote SDK diagnostics to its writer: %q", out.String())
	}
}

func TestFailedNewKeepsPreviousRouteTarget(t *testing.T) {
	clearResourceEnv(t)
	clearSentryEnv(t)
	isolateErrorRoute(t)

	var first bytes.Buffer
	tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: &first, LookupEnv: noEnv})
	if err != nil {
		t.Fatal(err)
	}
	defer tel.Shutdown(t.Context())
	var second bytes.Buffer
	if _, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: &second, LookupEnv: invalidDSNEnv}); err == nil {
		t.Fatal("New succeeded with an invalid DSN")
	}

	otel.Handle(errors.New("after_failed_new"))
	if !strings.Contains(first.String(), "telemetry_export_failed") {
		t.Errorf("writer of the earlier successful New received %q, want the SDK diagnostic", first.String())
	}
	if second.Len() != 0 {
		t.Errorf("failed New wrote SDK diagnostics to its writer: %q", second.String())
	}
}

// helperEnv selects the scenario of TestErrorRouteHelperProcess.
const helperEnv = "TELEMETRY_ERROR_ROUTE_HELPER"

const (
	helperFailedNew      = "failed-new"
	helperFixtureCleanup = "fixture-cleanup"
)

// runErrorRouteHelper runs the helper scenario in a fresh process, where the
// SDK error handler is still its default object, and returns what the scenario
// printed to standard output and standard error.
func runErrorRouteHelper(t *testing.T, scenario string) (stdout, stderr string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestErrorRouteHelperProcess$", "-test.count=1")
	cmd.Env = append(os.Environ(), helperEnv+"="+scenario)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		t.Fatalf("helper %s: %v\nstdout: %s\nstderr: %s", scenario, err, outBuf.String(), errBuf.String())
	}
	return outBuf.String(), errBuf.String()
}

// TestErrorRouteHelperProcess is the body of the fresh-process scenarios. It
// does nothing in an ordinary test run.
func TestErrorRouteHelperProcess(t *testing.T) {
	scenario := os.Getenv(helperEnv)
	if scenario == "" {
		t.Skip("runs only as a subprocess of the error route tests")
	}
	clearResourceEnv(t)
	clearSentryEnv(t)
	var out bytes.Buffer
	switch scenario {
	case helperFailedNew:
		if _, err := New(context.Background(), Options{ServiceName: "test-api", Stdout: &out, LookupEnv: invalidDSNEnv}); err == nil {
			t.Fatal("New succeeded with an invalid DSN")
		}
	case helperFixtureCleanup:
		// The fixture of the diagnostics test: a successful New, then the
		// cleanup that restores the route.
		t.Run("fixture", func(t *testing.T) {
			isolateErrorRoute(t)
			tel, err := New(context.Background(), Options{ServiceName: "test-api", Stdout: &out, LookupEnv: noEnv})
			if err != nil {
				t.Fatal(err)
			}
			otel.Handle(errors.New("inside_fixture"))
			_ = tel.Shutdown(context.Background())
		})
		if !strings.Contains(out.String(), "telemetry_export_failed") {
			t.Fatalf("the fixture did not receive the diagnostic: %q", out.String())
		}
		out.Reset()
	default:
		t.Fatalf("unknown scenario %q", scenario)
	}
	otel.Handle(errors.New("route_probe"))
	os.Stdout.WriteString("writer_bytes=" + strconv.Itoa(out.Len()) + "\n")
}

func TestFailedNewKeepsDefaultErrorHandlerInFreshProcess(t *testing.T) {
	stdout, stderr := runErrorRouteHelper(t, helperFailedNew)
	if !strings.Contains(stdout, "writer_bytes=0\n") {
		t.Errorf("failed New leaked its writer into the SDK error route: %q", stdout)
	}
	if !strings.Contains(stderr, "route_probe") {
		t.Errorf("an SDK error after the failed New did not reach the default route (stderr): %q", stderr)
	}
}

func TestFixtureCleanupRestoresRouteInFreshProcess(t *testing.T) {
	stdout, stderr := runErrorRouteHelper(t, helperFixtureCleanup)
	if !strings.Contains(stdout, "writer_bytes=0\n") {
		t.Errorf("the fixture writer received an error after cleanup: %q", stdout)
	}
	if !strings.Contains(stderr, "route_probe") {
		t.Errorf("an SDK error after the fixture cleanup did not reach the default route (stderr): %q", stderr)
	}
}
