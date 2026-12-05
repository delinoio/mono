// SPDX-License-Identifier: FSL-1.1-ALv2

package telemetry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"

	"github.com/grafana/pyroscope-go"
)

// Environment variables of continuous profiling. An empty
// PYROSCOPE_SERVER_ADDRESS turns continuous profiling off. The Cloudflare
// Access service token is optional, but its client ID and client secret must
// be set together.
const (
	EnvPyroscopeServerAddress        = "PYROSCOPE_SERVER_ADDRESS"
	EnvPyroscopeCFAccessClientID     = "PYROSCOPE_CF_ACCESS_CLIENT_ID"
	EnvPyroscopeCFAccessClientSecret = "PYROSCOPE_CF_ACCESS_CLIENT_SECRET"
)

// Request headers of a Cloudflare Access service token. See
// https://developers.cloudflare.com/cloudflare-one/identity/service-tokens/.
const (
	headerCFAccessClientID     = "CF-Access-Client-Id"
	headerCFAccessClientSecret = "CF-Access-Client-Secret"
)

// errProfilerFailure stands for a profiler failure that the SDK reported
// without an error value.
var errProfilerFailure = errors.New("profiler failure")

// profilingConfig is the validated configuration of continuous profiling.
type profilingConfig struct {
	address string
	// headers holds the Cloudflare Access service token headers, or nothing
	// when the service token is not set.
	headers map[string]string
}

// readProfilingConfig reads the continuous profiling variables. It returns
// false when PYROSCOPE_SERVER_ADDRESS is empty. The errors are fixed texts,
// so that the address and the service token stay out of the startup error.
func readProfilingConfig(lookup func(string) (string, bool)) (profilingConfig, bool, error) {
	address, _ := lookup(EnvPyroscopeServerAddress)
	address = strings.TrimSpace(address)
	if address == "" {
		return profilingConfig{}, false, nil
	}
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return profilingConfig{}, false, errors.New(EnvPyroscopeServerAddress + " is not a valid http or https URL")
	}
	if u.User != nil {
		return profilingConfig{}, false, errors.New(EnvPyroscopeServerAddress + " must not contain credentials")
	}
	clientID, _ := lookup(EnvPyroscopeCFAccessClientID)
	clientSecret, _ := lookup(EnvPyroscopeCFAccessClientSecret)
	clientID = strings.TrimSpace(clientID)
	clientSecret = strings.TrimSpace(clientSecret)
	// Cloudflare Access rejects a request with only one of the two headers.
	// Reject one value alone, so that a missing value does not go unnoticed.
	if (clientID == "") != (clientSecret == "") {
		return profilingConfig{}, false, errors.New(EnvPyroscopeCFAccessClientID + " and " + EnvPyroscopeCFAccessClientSecret +
			" must be set together")
	}
	cfg := profilingConfig{address: address}
	if clientID != "" {
		// net/http rejects a header value with control characters only when
		// it sends the request. Check the values at startup instead.
		if !visibleASCII(clientID) || !visibleASCII(clientSecret) {
			return profilingConfig{}, false, errors.New(EnvPyroscopeCFAccessClientID + " and " + EnvPyroscopeCFAccessClientSecret +
				" must contain only visible ASCII characters")
		}
		cfg.headers = map[string]string{
			headerCFAccessClientID:     clientID,
			headerCFAccessClientSecret: clientSecret,
		}
	}
	return cfg, true, nil
}

// visibleASCII tells whether s contains only the visible ASCII characters
// from '!' to '~'.
func visibleASCII(s string) bool {
	for i := range len(s) {
		if s[i] < '!' || s[i] > '~' {
			return false
		}
	}
	return true
}

// startProfiler starts the Pyroscope profiler, which pushes the default
// profile types of the SDK (CPU, and allocated and in-use heap objects and
// bytes) every 15 seconds. applicationName becomes the service_name label of
// the profiles. The SDK sends cfg.headers with each upload.
func startProfiler(cfg profilingConfig, applicationName string, failureLogger *slog.Logger) (*pyroscope.Profiler, error) {
	profiler, err := pyroscope.Start(pyroscope.Config{
		ApplicationName: applicationName,
		ServerAddress:   cfg.address,
		HTTPHeaders:     cfg.headers,
		Logger:          profilerLogger{failureLogger: failureLogger},
	})
	if err != nil {
		// The address was validated before, so the error does not contain it.
		return nil, fmt.Errorf("continuous profiling did not start: %w", err)
	}
	return profiler, nil
}

// stopProfiler uploads the profiles of the current period and stops the
// profiler. It returns when ctx is done at the latest. The SDK has no
// context for these calls, so they continue in the background after ctx is
// done.
func stopProfiler(ctx context.Context, profiler *pyroscope.Profiler) error {
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Stop does not upload the profiles of the current period. Flush
		// first, and wait for the uploads.
		profiler.Flush(true)
		_ = profiler.Stop()
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// profilerLogger receives the messages of the Pyroscope SDK. It writes each
// error message as telemetry_export_failed with a fixed error class to
// failureLogger, which writes to standard output only. The message text can
// contain the response body of the server, so it stays out of the record.
// The info and debug messages, which describe the configuration and each
// upload, are dropped.
type profilerLogger struct {
	failureLogger *slog.Logger
}

func (profilerLogger) Infof(string, ...any)  {}
func (profilerLogger) Debugf(string, ...any) {}

func (l profilerLogger) Errorf(_ string, args ...any) {
	err := errProfilerFailure
	for _, arg := range args {
		if argErr, ok := arg.(error); ok {
			err = argErr
			break
		}
	}
	logFailure(l.failureLogger, "telemetry_export_failed", err)
}
