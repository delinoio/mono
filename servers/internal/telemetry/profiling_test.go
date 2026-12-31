// SPDX-License-Identifier: FSL-1.1-ALv2

package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
)

// pyroscopeServer records the ingest requests that the Pyroscope SDK sends.
type pyroscopeServer struct {
	mu            sync.Mutex
	status        int
	paths         []string
	names         []string
	clientIDs     []string
	clientSecrets []string
	authorization []string
}

func (s *pyroscopeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paths = append(s.paths, r.URL.Path)
	s.names = append(s.names, r.URL.Query().Get("name"))
	s.clientIDs = append(s.clientIDs, r.Header.Get("CF-Access-Client-Id"))
	s.clientSecrets = append(s.clientSecrets, r.Header.Get("CF-Access-Client-Secret"))
	s.authorization = append(s.authorization, r.Header.Get("Authorization"))
	if s.status != 0 {
		http.Error(w, "pyroscope_diagnostic_marker", s.status)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// clearPyroscopeEnv removes PYROSCOPE_ADHOC_SERVER_ADDRESS for the duration
// of the test. The SDK reads it from the process environment and, when it is
// set (even to an empty value), uses it in place of the configured address.
func clearPyroscopeEnv(t *testing.T) {
	t.Helper()
	const name = "PYROSCOPE_ADHOC_SERVER_ADDRESS"
	t.Setenv(name, "")
	os.Unsetenv(name)
}

func profilingEnv(values map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		v, ok := values[name]
		return v, ok
	}
}

func TestProfilingOffWithoutAddress(t *testing.T) { //nolint:paralleltest // Not parallel: clearResourceEnv changes the process environment.
	clearResourceEnv(t)
	tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: io.Discard,
		LookupEnv: profilingEnv(map[string]string{EnvPyroscopeServerAddress: " \t"})})
	if err != nil {
		t.Fatal(err)
	}
	defer tel.Shutdown(context.Background())
	if tel.Profiling {
		t.Fatal("Profiling = true without an address")
	}
}

func TestNewRejectsInvalidProfilingConfig(t *testing.T) { //nolint:paralleltest // Not parallel: clearResourceEnv changes the process environment.
	clearResourceEnv(t)
	const secret = "profiling_secret_marker"
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{
			name: "no scheme",
			env:  map[string]string{EnvPyroscopeServerAddress: "pyroscope.example:4040/" + secret},
			want: "PYROSCOPE_SERVER_ADDRESS is not a valid http or https URL",
		},
		{
			name: "other scheme",
			env:  map[string]string{EnvPyroscopeServerAddress: "ftp://pyroscope.example/" + secret},
			want: "PYROSCOPE_SERVER_ADDRESS is not a valid http or https URL",
		},
		{
			name: "invalid escape",
			env:  map[string]string{EnvPyroscopeServerAddress: "http://pyroscope.example/%zz" + secret},
			want: "PYROSCOPE_SERVER_ADDRESS is not a valid http or https URL",
		},
		{
			name: "credentials in the address",
			env:  map[string]string{EnvPyroscopeServerAddress: "https://user:" + secret + "@pyroscope.example"},
			want: "PYROSCOPE_SERVER_ADDRESS must not contain credentials",
		},
		{
			name: "client ID without client secret",
			env: map[string]string{
				EnvPyroscopeServerAddress:    "https://pyroscope.example",
				EnvPyroscopeCFAccessClientID: secret,
			},
			want: "PYROSCOPE_CF_ACCESS_CLIENT_ID and PYROSCOPE_CF_ACCESS_CLIENT_SECRET must be set together",
		},
		{
			name: "client secret without client ID",
			env: map[string]string{
				EnvPyroscopeServerAddress:        "https://pyroscope.example",
				EnvPyroscopeCFAccessClientID:     " ",
				EnvPyroscopeCFAccessClientSecret: secret,
			},
			want: "PYROSCOPE_CF_ACCESS_CLIENT_ID and PYROSCOPE_CF_ACCESS_CLIENT_SECRET must be set together",
		},
		{
			name: "control character in the client secret",
			env: map[string]string{
				EnvPyroscopeServerAddress:        "https://pyroscope.example",
				EnvPyroscopeCFAccessClientID:     "client.access",
				EnvPyroscopeCFAccessClientSecret: secret + "\r\nX-Injected: 1",
			},
			want: "PYROSCOPE_CF_ACCESS_CLIENT_ID and PYROSCOPE_CF_ACCESS_CLIENT_SECRET must contain only visible ASCII characters",
		},
		{
			name: "space in the client ID",
			env: map[string]string{
				EnvPyroscopeServerAddress:        "https://pyroscope.example",
				EnvPyroscopeCFAccessClientID:     "client id",
				EnvPyroscopeCFAccessClientSecret: secret,
			},
			want: "PYROSCOPE_CF_ACCESS_CLIENT_ID and PYROSCOPE_CF_ACCESS_CLIENT_SECRET must contain only visible ASCII characters",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: io.Discard, LookupEnv: profilingEnv(tc.env)})
			if err == nil {
				tel.Shutdown(context.Background())
				t.Fatal("New accepted an invalid profiling configuration")
			}
			if err.Error() != tc.want {
				t.Fatalf("error = %q, want %q", err, tc.want)
			}
		})
	}
}

func TestProfilingUploadsProfilesOnShutdown(t *testing.T) {
	clearResourceEnv(t)
	clearPyroscopeEnv(t)
	t.Setenv("OTEL_SERVICE_NAME", "renamed-api")
	fixture := &pyroscopeServer{}
	srv := httptest.NewServer(fixture)
	defer srv.Close()

	var out bytes.Buffer
	tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: &out, LookupEnv: profilingEnv(map[string]string{
		// The SDK appends /ingest to the base path.
		EnvPyroscopeServerAddress: " " + srv.URL + "/base ",
		// Surrounding whitespace, such as a trailing line feed, is ignored.
		EnvPyroscopeCFAccessClientID:     "fixture-client.access\n",
		EnvPyroscopeCFAccessClientSecret: " fixture-client-secret",
	})})
	if err != nil {
		t.Fatal(err)
	}
	if !tel.Profiling {
		t.Fatal("Profiling = false with an address")
	}
	if err := tel.Shutdown(t.Context()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if len(fixture.paths) == 0 {
		t.Fatal("Shutdown sent no profiles")
	}
	for i, p := range fixture.paths {
		if p != "/base/ingest" {
			t.Errorf("path = %q, want /base/ingest", p)
		}
		// The SDK names a profile <application>{<labels>}.
		if !strings.HasPrefix(fixture.names[i], "renamed-api{") {
			t.Errorf("name = %q, want the resolved service name renamed-api", fixture.names[i])
		}
		if fixture.clientIDs[i] != "fixture-client.access" || fixture.clientSecrets[i] != "fixture-client-secret" {
			t.Errorf("service token headers = %q, %q", fixture.clientIDs[i], fixture.clientSecrets[i])
		}
		if fixture.authorization[i] != "" {
			t.Errorf("Authorization = %q, want none", fixture.authorization[i])
		}
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want no records", out.String())
	}
}

func TestProfilingFailuresStayOnStdout(t *testing.T) { //nolint:paralleltest // Not parallel: clearResourceEnv changes the process environment.
	clearResourceEnv(t)
	clearPyroscopeEnv(t)
	fixture := &pyroscopeServer{status: http.StatusInternalServerError}
	srv := httptest.NewServer(fixture)
	defer srv.Close()

	var out bytes.Buffer
	tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: &out,
		LookupEnv: profilingEnv(map[string]string{EnvPyroscopeServerAddress: srv.URL})})
	if err != nil {
		t.Fatal(err)
	}
	if err := tel.Shutdown(t.Context()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	stdout := out.String()
	if strings.Contains(stdout, "pyroscope_diagnostic_marker") || strings.Contains(stdout, srv.URL) {
		t.Fatalf("stdout contains the response or the address: %q", stdout)
	}
	records := 0
	for line := range strings.Lines(stdout) {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("stdout line %q: %v", line, err)
		}
		if record["msg"] != "telemetry_export_failed" || record["level"] != "ERROR" || record["error_class"] != string(failureUnclassified) {
			t.Errorf("record = %v", record)
		}
		records++
	}
	if records == 0 {
		t.Fatal("a rejected upload wrote no telemetry_export_failed record")
	}
}

func TestProfilerLoggerClassifiesErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		args []any
		want failureClass
	}{
		{name: "transport", args: []any{errors.Join(errors.New("do http request"), &url.Error{Op: "Post", URL: "http://x", Err: errors.New("refused")})}, want: failureTransport},
		{name: "deadline", args: []any{context.DeadlineExceeded}, want: failureDeadlineExceeded},
		{name: "first error", args: []any{"text", context.Canceled, context.DeadlineExceeded}, want: failureCanceled},
		{name: "no error", args: []any{"stack"}, want: failureUnclassified},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			l := profilerLogger{failureLogger: slog.New(slog.NewJSONHandler(&out, nil))}
			l.Infof("info %v", "x")
			l.Debugf("debug %v", "x")
			if out.Len() != 0 {
				t.Fatalf("info and debug wrote %q", out.String())
			}
			l.Errorf("upload profile: %v", tc.args...)
			var record map[string]any
			if err := json.Unmarshal(out.Bytes(), &record); err != nil {
				t.Fatal(err)
			}
			if record["msg"] != "telemetry_export_failed" || record["error_class"] != string(tc.want) {
				t.Fatalf("record = %v, want error_class %s", record, tc.want)
			}
			if strings.Contains(out.String(), "refused") || strings.Contains(out.String(), "stack") {
				t.Fatalf("record contains the message text: %q", out.String())
			}
		})
	}
}
