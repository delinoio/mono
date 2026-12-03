// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// recordingReporter records the failures that closeRuntime reports.
type recordingReporter struct {
	messages []string
}

func (r *recordingReporter) Helper() {}

func (r *recordingReporter) Errorf(format string, args ...any) {
	r.messages = append(r.messages, fmt.Sprintf(format, args...))
}

func TestCloseRuntimeReportsCloseError(t *testing.T) {
	t.Parallel()
	rec := &recordingReporter{}
	closeRuntime(rec, func() error { return errors.New("delete guest helper: busy") })
	if len(rec.messages) != 1 {
		t.Fatalf("reported %d failures, want 1: %v", len(rec.messages), rec.messages)
	}
	if !strings.Contains(rec.messages[0], "delete guest helper: busy") {
		t.Fatalf("failure %q does not carry the close error", rec.messages[0])
	}
}

func TestCloseRuntimeStaysQuietOnSuccess(t *testing.T) {
	t.Parallel()
	rec := &recordingReporter{}
	closeRuntime(rec, func() error { return nil })
	if len(rec.messages) != 0 {
		t.Fatalf("reported failures on a clean close: %v", rec.messages)
	}
}
