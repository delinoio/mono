// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	collectorpb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	"google.golang.org/protobuf/proto"
)

const fatalLogChildEnv = "GATEWAY_API_TEST_FATAL_LOG_CHILD"

type fatalLogRecord struct {
	Message string
	Stage   string
	Level   string
}

type fatalLogCollector struct {
	mu     sync.Mutex
	logs   []fatalLogRecord
	events []fatalLogRecord
}

func (c *fatalLogCollector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	defer c.mu.Unlock()
	switch r.URL.Path {
	case "/v1/logs":
		var req collectorpb.ExportLogsServiceRequest
		if err := proto.Unmarshal(body, &req); err != nil {
			http.Error(w, "invalid OTLP logs", http.StatusBadRequest)
			return
		}
		for _, resource := range req.GetResourceLogs() {
			for _, scope := range resource.GetScopeLogs() {
				for _, record := range scope.GetLogRecords() {
					entry := fatalLogRecord{
						Message: record.GetBody().GetStringValue(),
						Level:   record.GetSeverityText(),
					}
					for _, attr := range record.GetAttributes() {
						// The OTLP slog bridge turns the error-valued stage
						// attribute into the record exception message.
						if attr.GetKey() == "stage" || attr.GetKey() == string(semconv.ExceptionMessageKey) {
							entry.Stage = attr.GetValue().GetStringValue()
						}
					}
					c.logs = append(c.logs, entry)
				}
			}
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
	case "/api/42/envelope/":
		scanner := bufio.NewScanner(bytes.NewReader(body))
		scanner.Buffer(nil, 1<<20)
		scanner.Scan()
		for scanner.Scan() {
			var header struct {
				Type string `json:"type"`
			}
			_ = json.Unmarshal(scanner.Bytes(), &header)
			if !scanner.Scan() {
				break
			}
			if header.Type != "event" {
				continue
			}
			var event map[string]any
			if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
				http.Error(w, "invalid Sentry event", http.StatusBadRequest)
				return
			}
			entry := fatalLogRecord{}
			entry.Message, _ = event["message"].(string)
			if contexts, ok := event["contexts"].(map[string]any); ok {
				if attrs, ok := contexts["log_attributes"].(map[string]any); ok {
					entry.Stage, _ = attrs["stage"].(string)
				}
			}
			c.events = append(c.events, entry)
		}
	}
	w.WriteHeader(http.StatusOK)
}

func fatalLogRunEnv(database, addr string) map[string]string {
	return map[string]string{
		"DATABASE_URL":                        database,
		"ADDR":                                addr,
		"MASTER_KEY":                          base64.StdEncoding.EncodeToString(make([]byte, 32)),
		"LOGTO_ISSUER":                        "https://example.org/oidc",
		"ACCOUNTS_API_URL":                    "https://accounts.example.org",
		"LOGTO_M2M_CLIENT_ID":                 "gateway",
		"LOGTO_M2M_CLIENT_SECRET":             "test-secret",
		"PROVIDER_ORIGINS":                    "https://api.openai.com",
		"MODELS_DEV_URL":                      "off",
		"PUBLIC_ORIGIN":                       "https://gateway.api.delino.io",
		"CORS_ORIGINS":                        "https://console.delino.io",
		"OTEL_RESOURCE_ATTRIBUTES":            "",
		"OTEL_SERVICE_NAME":                   "",
		"OTEL_EXPORTER_OTLP_ENDPOINT":         "",
		"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT": "",
		"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT":    "",
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT":  "",
		"OTEL_METRIC_EXPORT_INTERVAL":         "3600000",
		"OTEL_BLRP_SCHEDULE_DELAY":            "3600000",
		"OTEL_BLRP_EXPORT_TIMEOUT":            "30000",
		"SENTRY_DSN":                          "",
		"SENTRY_ENVIRONMENT":                  "test",
		"SENTRY_RELEASE":                      "test-release",
		"SENTRYGODEBUG":                       "",
		"PYROSCOPE_SERVER_ADDRESS":            "",
		"FLY_APP_NAME":                        "",
	}
}

// TestMainLogsFatalBeforeTelemetryShutdown re-executes the test binary as
// gateway-api and checks that a failure after telemetry setup reaches stdout,
// OTLP and GlitchTip before the telemetry shutdown drops the record.
func TestMainLogsFatalBeforeTelemetryShutdown(t *testing.T) {
	t.Parallel()
	if os.Getenv(fatalLogChildEnv) == "1" {
		main()
		os.Exit(0)
	}

	t.Run("database", func(t *testing.T) {
		runFatalLogChild(t, "postgres://gateway@127.0.0.1:1/gateway?connect_timeout=1", "127.0.0.1:0", "database")
	})
	t.Run("listen", func(t *testing.T) {
		database := fixture.NewEmptyURL(t)
		held, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = held.Close() })
		runFatalLogChild(t, database, held.Addr().String(), "listen")
	})
}

func runFatalLogChild(t *testing.T, database, addr, wantStage string) {
	t.Helper()
	collector := &fatalLogCollector{}
	endpoint := httptest.NewServer(collector)
	defer endpoint.Close()

	env := fatalLogRunEnv(database, addr)
	env["OTEL_EXPORTER_OTLP_ENDPOINT"] = endpoint.URL
	env["SENTRY_DSN"] = strings.Replace(endpoint.URL, "http://", "http://publickey@", 1) + "/42"
	env[fatalLogChildEnv] = "1"

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestMainLogsFatalBeforeTelemetryShutdown$")
	cmd.Env = make([]string, 0, len(env))
	for name, value := range env {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		status := -1
		if cmd.ProcessState != nil {
			status = cmd.ProcessState.ExitCode()
		}
		t.Fatalf("run error = %v, exit status = %d, want 1 (stdout: %s, stderr: %s)", err, status, &stdout, &stderr)
	}

	var stdoutRecords []fatalLogRecord
	for _, line := range strings.Split(stdout.String(), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record struct {
			Message string `json:"msg"`
			Stage   string `json:"stage"`
			Level   string `json:"level"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("invalid JSON log %q: %v", line, err)
		}
		if record.Message == "gateway_server_failed" {
			stdoutRecords = append(stdoutRecords, fatalLogRecord{Message: record.Message, Stage: record.Stage, Level: record.Level})
		}
	}
	want := fatalLogRecord{Message: "gateway_server_failed", Stage: wantStage, Level: "ERROR"}
	if len(stdoutRecords) != 1 || stdoutRecords[0] != want {
		t.Fatalf("stdout gateway_server_failed records = %+v, want %+v", stdoutRecords, want)
	}

	collector.mu.Lock()
	defer collector.mu.Unlock()
	wantLogs := []fatalLogRecord{{Message: "gateway_server_failed", Stage: wantStage, Level: "ERROR"}}
	if !slices.Equal(collector.logs, wantLogs) {
		t.Errorf("OTLP log records = %+v, want %+v", collector.logs, wantLogs)
	}
	wantEvents := []fatalLogRecord{{Message: "gateway_server_failed", Stage: wantStage}}
	if !slices.Equal(collector.events, wantEvents) {
		t.Errorf("GlitchTip events = %+v, want %+v", collector.events, wantEvents)
	}
}
