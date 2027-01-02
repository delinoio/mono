// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

type recordedLog struct {
	level   slog.Level
	message string
}

// recordingHandler captures records written through the default slog logger.
type recordingHandler struct {
	mu      sync.Mutex
	records []recordedLog
}

func (h *recordingHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *recordingHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, recordedLog{level: r.Level, message: r.Message})
	return nil
}

func (h *recordingHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *recordingHandler) WithGroup(string) slog.Handler      { return h }

func awaitLogRecord(t *testing.T, logs *recordingHandler, substring string) recordedLog {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		logs.mu.Lock()
		var matched *recordedLog
		all := append([]recordedLog(nil), logs.records...)
		for i := range logs.records {
			if strings.Contains(logs.records[i].message, substring) {
				record := logs.records[i]
				matched = &record
				break
			}
		}
		logs.mu.Unlock()
		if matched != nil {
			return *matched
		}
		if time.Now().After(deadline) {
			t.Fatalf("no log record contains %q; records: %+v", substring, all)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// serveWithDefaultLogger runs serve on a loopback listener with the default
// slog logger replaced by a recording handler.
func serveWithDefaultLogger(t *testing.T, handler http.Handler) (string, *recordingHandler) {
	t.Helper()
	logs := &recordingHandler{}
	previous := slog.Default()
	slog.SetDefault(slog.New(logs))
	t.Cleanup(func() { slog.SetDefault(previous) })

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- (&gateway{}).serve(ctx, listener, handler, time.Second)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				t.Errorf("serve returned %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("gateway did not stop")
		}
	})
	return "http://" + listener.Addr().String(), logs
}

func TestServeLogsHandlerPanicAsStructuredError(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	url, logs := serveWithDefaultLogger(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))
	client := &http.Client{Timeout: 5 * time.Second}
	res, err := client.Get(url)
	if err == nil {
		res.Body.Close()
		t.Fatal("client got a response, want an aborted connection")
	}
	record := awaitLogRecord(t, logs, "http: panic serving")
	if record.level != slog.LevelError {
		t.Errorf("level = %v, want ERROR", record.level)
	}
	if !strings.Contains(record.message, "boom") {
		t.Errorf("message = %q, want panic value boom", record.message)
	}
	if !strings.Contains(record.message, "goroutine ") {
		t.Errorf("message = %q, want panic stack trace", record.message)
	}
}

func TestServeLogsSuperfluousWriteHeaderAsStructuredError(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	url, logs := serveWithDefaultLogger(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.WriteHeader(http.StatusTeapot)
	}))
	client := &http.Client{Timeout: 5 * time.Second}
	res, err := client.Get(url)
	if err != nil {
		t.Fatalf("client error = %v, want a response", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("client status = %d, want the first committed status 200", res.StatusCode)
	}
	record := awaitLogRecord(t, logs, "superfluous response.WriteHeader")
	if record.level != slog.LevelError {
		t.Errorf("level = %v, want ERROR", record.level)
	}
}
