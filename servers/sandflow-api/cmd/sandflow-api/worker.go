// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// Pass Rust tracing events to the service's OpenTelemetry bridge. Restrict
// fields to identifiers and statuses even if a dependency logs a diagnostic.
func workerEvent(line []byte) bool {
	var event struct {
		Level  string
		Fields map[string]any
	}
	if json.Unmarshal(line, &event) != nil {
		return false
	}
	message, _ := event.Fields["message"].(string)
	switch message {
	case "logto_machine_token_failed":
		workerTokenFailure(event.Fields)
		return false
	case "sandflow_worker_started", "sandflow_worker_failed", "sandflow_worker_stopped",
		"sandflow_attempt_failed", "sandflow_attempt_pending", "sandflow_session_cleanup_failed",
		"sandflow_run_advanced", "sandflow_access_deferred", "sandflow_workflow_undecodable", "sandflow_schedule_skipped":
	default:
		return false
	}
	var args []any
	for _, key := range []string{"run_id", "workflow_id", "step_id", "attempt_id", "scheduler", "status", "kind", "operation", "code", "stage"} {
		if v, ok := event.Fields[key]; ok {
			args = append(args, key, v)
		}
	}
	level := slog.LevelInfo
	if event.Level == "WARN" {
		level = slog.LevelWarn
	}
	if event.Level == "ERROR" {
		level = slog.LevelError
	}
	slog.Log(context.Background(), level, message, args...)
	return message == "sandflow_worker_started"
}

func workerTokenFailure(fields map[string]any) {
	resource, _ := fields["resource"].(string)
	scope, _ := fields["scope"].(string)
	// Only the worker's registered grant targets may cross the log bridge.
	switch [2]string{resource, scope} {
	case [2]string{"https://ownsand.api.delino.io", "ownsand:act-for-user"},
		[2]string{"https://accounts.api.delino.io", "accounts:product-access"},
		[2]string{"https://accounts.api.delino.io", "accounts:report-usage"},
		[2]string{"https://sandcrew.api.delino.io", "sandcrew:act-for-user"},
		[2]string{"https://sandrun.api.delino.io", "sandrun:act-for-user"}:
	default:
		return
	}
	kind, _ := fields["kind"].(string)
	attrs := []slog.Attr{slog.String("resource", resource), slog.String("scope", scope), slog.String("kind", kind)}
	switch kind {
	case "request", "timeout", "transport", "decode", "invalid_grant":
	case "status":
		status, ok := fields["status"].(float64)
		if !ok || status < 100 || status > 999 || status != float64(int(status)) {
			return
		}
		attrs = append(attrs, slog.Int("status", int(status)))
	default:
		return
	}
	slog.LogAttrs(context.Background(), slog.LevelWarn, "logto_machine_token_failed", attrs...)
}

// The API must not advertise readiness before the worker connects to Postgres.
// An unexpected exit stops the service so the supervisor replaces the pair.
func supervise(ctx context.Context, path string, stop context.CancelFunc) (<-chan error, error) {
	cmd := exec.CommandContext(ctx, path)
	// Only the API reads and writes archived runs.
	cmd.Env = slices.DeleteFunc(cmd.Environ(), func(value string) bool {
		return strings.HasPrefix(value, "R2_")
	})
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, errors.New("worker log pipe failed")
	}
	if err = cmd.Start(); err != nil {
		return nil, errors.New("worker launch failed")
	}
	done := make(chan error, 1)
	ready := make(chan struct{}, 1)
	go func() {
		scanner := bufio.NewScanner(pipe)
		for scanner.Scan() {
			if workerEvent(scanner.Bytes()) {
				select {
				case ready <- struct{}{}:
				default:
				}
			}
		}
		if scanner.Err() != nil {
			stop()
		}
		_ = cmd.Wait()
		var failure error
		if ctx.Err() == nil || scanner.Err() != nil {
			failure = errors.New("worker stopped")
		}
		done <- failure
		stop()
	}()
	select {
	case <-ready:
		return done, nil
	case <-done:
		return nil, errors.New("worker startup failed")
	case <-ctx.Done():
	case <-time.After(45 * time.Second):
	}
	stop()
	<-done
	return nil, errors.New("worker startup interrupted")
}
