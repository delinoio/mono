// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/service"
)

const launcherFailureSecretPath = `C:\Users\private\OwnSand Agent\run-test.exe`

func failingLauncherOps(t *testing.T, stage string, err error) launcherOps {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "launcher")
	payload := filepath.Join(dir, "run-test.exe")
	info, statErr := os.Stat(os.Args[0])
	if statErr != nil {
		t.Fatal(statErr)
	}
	ops := launcherOps{
		directory: func() (string, error) { return dir, nil },
		prepare: func(string, func(string, error)) (service.Payload, error) {
			return service.Payload{Path: payload}, nil
		},
		fileInfo: func(string) (fs.FileInfo, error) { return info, nil },
		run: func(context.Context, string, []string, *os.File) (int, error) {
			return exitError, errors.New("unexpected launcher action")
		},
	}
	switch stage {
	case "directory":
		ops.directory = func() (string, error) { return "", err }
	case "prepare":
		ops.prepare = func(string, func(string, error)) (service.Payload, error) {
			return service.Payload{}, err
		}
	case "inspect":
		ops.fileInfo = func(string) (fs.FileInfo, error) { return nil, err }
	case "run":
		ops.run = func(context.Context, string, []string, *os.File) (int, error) {
			return 0, err
		}
	default:
		t.Fatalf("unknown launcher failure stage %q", stage)
	}
	return ops
}

// runLauncherService drives runServiceLauncherWithOps through a real service
// handler and checks that a failed startup ends with the service-specific exit
// status and never reports Running.
func runLauncherService(t *testing.T, ops launcherOps, report func(string) error) (events []string) {
	t.Helper()
	dispatch := func(name string, h svc.Handler) error {
		if name != service.Name {
			t.Fatalf("dispatched service %q, want %q", name, service.Name)
		}
		actual, ok := h.(*handler)
		if !ok {
			t.Fatalf("dispatched handler %T, want *handler", h)
		}
		status := make(chan svc.Status, 8)
		specific, exit := h.Execute(nil, make(chan svc.ChangeRequest), status)
		if !specific || exit != uint32(exitError) {
			t.Fatalf("Execute = (%v, %d), want (true, %d)", specific, exit, exitError)
		}
		if actual.code != exitError {
			t.Fatalf("handler exit code = %d, want %d", actual.code, exitError)
		}
		close(status)
		for s := range status {
			if s.State == svc.Running {
				t.Fatalf("service reported Running after a failed startup: %+v", s)
			}
		}
		return nil
	}
	code := runServiceLauncherWithOps(config.Config{StateDir: "ignored"}, nil, dispatch, func(message string) error {
		events = append(events, message)
		return report(message)
	}, ops)
	if code != exitError {
		t.Fatalf("launcher exit code = %d, want %d", code, exitError)
	}
	return events
}

func TestLauncherStartupFailureReportsEventLogWhenServiceLogUnavailable(t *testing.T) { //nolint:paralleltest // Not parallel: replaces prepareServiceLog.
	prev := prepareServiceLog
	t.Cleanup(func() { prepareServiceLog = prev })
	const logFailure = "could not open agent.log (Windows error 5: Access is denied.)"
	prepareServiceLog = func(string) (*os.File, string) { return nil, logFailure }
	for _, tc := range []struct {
		name      string
		stage     string
		err       error
		wantEvent string
		wantExact bool
	}{
		{
			name:      "launcher directory lookup",
			stage:     "directory",
			err:       &os.PathError{Op: "known folder", Path: launcherFailureSecretPath, Err: windows.ERROR_FILE_NOT_FOUND},
			wantEvent: "could not find the service launcher directory (Windows error 2:",
		},
		{
			name:  "payload recovery",
			stage: "prepare",
			err: fmt.Errorf("read the service payload selection: %w",
				&os.PathError{Op: "open", Path: launcherFailureSecretPath, Err: windows.ERROR_ACCESS_DENIED}),
			wantEvent: "could not recover the service payload (Windows error 5:",
		},
		{
			name:      "payload inspection",
			stage:     "inspect",
			err:       &os.PathError{Op: "open", Path: launcherFailureSecretPath, Err: windows.ERROR_FILE_NOT_FOUND},
			wantEvent: "could not inspect the service payload (Windows error 2:",
		},
		{
			name:      "payload start",
			stage:     "run",
			err:       fmt.Errorf("launch the service payload: %w", windows.ERROR_ACCESS_DENIED),
			wantEvent: "could not run the service payload (Windows error 5:",
		},
		{
			name:      "unrecognized cause omitted",
			stage:     "run",
			err:       fmt.Errorf("synthetic private cause at %s", launcherFailureSecretPath),
			wantEvent: "could not run the service payload",
			wantExact: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events := runLauncherService(t, failingLauncherOps(t, tc.stage, tc.err), func(string) error {
				return errors.New("event log write failed")
			})
			if len(events) != 2 || events[0] != logFailure {
				t.Fatalf("startup events = %q, want the log setup failure and one launcher failure", events)
			}
			if tc.wantExact {
				if events[1] != tc.wantEvent {
					t.Fatalf("launcher event = %q, want %q", events[1], tc.wantEvent)
				}
			} else if !strings.HasPrefix(events[1], tc.wantEvent) {
				t.Fatalf("launcher event = %q, want prefix %q", events[1], tc.wantEvent)
			}
			if strings.Contains(events[1], launcherFailureSecretPath) || strings.Contains(events[1], "private") {
				t.Fatalf("launcher event exposes a path: %q", events[1])
			}
		})
	}
}

func TestLauncherStartupFailureUsesWritableServiceLog(t *testing.T) { //nolint:paralleltest // Not parallel: replaces prepareServiceLog.
	prev := prepareServiceLog
	t.Cleanup(func() { prepareServiceLog = prev })
	logPath := filepath.Join(t.TempDir(), "agent.log")
	var logCreated bool
	prepareServiceLog = func(string) (*os.File, string) {
		f, err := os.Create(logPath)
		if err != nil {
			t.Error(err)
			return nil, "could not open agent.log"
		}
		logCreated = true
		return f, ""
	}
	cause := fmt.Errorf("read the service payload selection: %w",
		&os.PathError{Op: "open", Path: launcherFailureSecretPath, Err: windows.ERROR_ACCESS_DENIED})
	events := runLauncherService(t, failingLauncherOps(t, "prepare", cause), func(string) error {
		return errors.New("event log unavailable")
	})
	if !logCreated {
		t.Fatal("the service log was not created")
	}
	if len(events) != 0 {
		t.Fatalf("startup events = %q, want none with a writable service log", events)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("decode service log record %q: %v", line, err)
		}
		if record["msg"] != "recover the service payload" {
			continue
		}
		found = true
		if record["component"] != "ownsand-agent" || record["level"] != "ERROR" || record["error"] != cause.Error() {
			t.Fatalf("structured launcher record = %v, want component, ERROR level and the full error %q", record, cause)
		}
	}
	if !found {
		t.Fatalf("service log = %s, want the launch recovery diagnostic", data)
	}
}
