// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/bridge"
)

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{nil, {"serve"}, {"run"}, {"run", "--state-dir"}, {"run", "--state-dir", filepath.Join(t.TempDir(), "missing")}} {
		var stdout, stderr bytes.Buffer
		if code := run(context.Background(), args, &stdout, &stderr); code != bridge.ExitUsage {
			t.Fatalf("run(%q) = %d, want %d", args, code, bridge.ExitUsage)
		}
		if stdout.Len() != 0 {
			t.Fatalf("run(%q) wrote events: %s", args, stdout.String())
		}
	}
}

func TestVersion(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"version"}, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "protocol 1.0") {
		t.Fatalf("version: %d %q", code, stdout.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("version wrote stderr: %q", stderr.String())
	}
}

// version takes no arguments: an unknown option or an operand is a usage
// error that prints usage on stderr and nothing on stdout.
func TestVersionRejectsExtraArguments(t *testing.T) {
	for _, args := range [][]string{{"version", "--x"}, {"version", "extra"}} {
		var stdout, stderr bytes.Buffer
		if code := run(context.Background(), args, &stdout, &stderr); code != bridge.ExitUsage {
			t.Fatalf("run(%q) = %d, want %d", args, code, bridge.ExitUsage)
		}
		if stdout.Len() != 0 {
			t.Fatalf("run(%q) wrote stdout: %q", args, stdout.String())
		}
		if stderr.String() != usage {
			t.Fatalf("run(%q) stderr = %q, want usage", args, stderr.String())
		}
	}
}

// A state directory without start.json fails the start with exit code 2,
// after hello and a bridge_error on stdout, and writes bridge.log.
func TestRunWithoutStartConfig(t *testing.T) {
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"run", "--state-dir", dir}, &stdout, &stderr); code != bridge.ExitStartFailed {
		t.Fatalf("exit code %d, stderr %s", code, stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], `"hello"`) || !strings.Contains(lines[2], "AGENT_START_FAILED") {
		t.Fatalf("stdout %q", lines)
	}
	if !strings.Contains(stderr.String(), `"msg":"start failed"`) {
		t.Fatalf("stderr %q", stderr.String())
	}
	if data, err := os.ReadFile(filepath.Join(dir, "bridge.log")); err != nil || !bytes.Equal(data, stderr.Bytes()) {
		t.Fatalf("bridge.log %q %v", data, err)
	}
}

type failingLogSink struct{}

func (failingLogSink) Write([]byte) (int, error) {
	return 0, io.ErrClosedPipe
}

func TestRunWritesLogFileWhenStderrFails(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if code := run(context.Background(), []string{"run", "--state-dir", dir}, io.Discard, failingLogSink{}); code != bridge.ExitStartFailed {
		t.Fatalf("exit code %d, want %d", code, bridge.ExitStartFailed)
	}
	data, err := os.ReadFile(filepath.Join(dir, "bridge.log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range []string{`"msg":"start failed"`, `"msg":"bridge exiting"`} {
		if !bytes.Contains(data, []byte(record)) {
			t.Errorf("bridge.log missing %s: %s", record, data)
		}
	}
}

func TestLogWritersWriteStderrWhenFileFails(t *testing.T) {
	t.Parallel()
	var stderr bytes.Buffer
	w := logWriters{stderr: &stderr, file: failingLogSink{}}
	record := `{"msg":"start failed"}` + "\n"
	if n, err := w.Write([]byte(record)); n != 0 || err == nil {
		t.Fatalf("Write = (%d, %v), want 0 and a write error", n, err)
	}
	if stderr.String() != record {
		t.Fatalf("stderr = %q, want %q", stderr.String(), record)
	}
}

func TestRunWritesStderrWhenLogFileCannotOpen(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "bridge.log"), 0o700); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := run(context.Background(), []string{"run", "--state-dir", dir}, io.Discard, &stderr); code != bridge.ExitStartFailed {
		t.Fatalf("exit code %d, want %d", code, bridge.ExitStartFailed)
	}
	for _, message := range []string{"sandcrew-bridge: bridge.log:", `"msg":"start failed"`} {
		if !strings.Contains(stderr.String(), message) {
			t.Errorf("stderr missing %q: %s", message, stderr.String())
		}
	}
}
