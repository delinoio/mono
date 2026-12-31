// SPDX-License-Identifier: Apache-2.0

package agent_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/delinoio/mono/go/byoa/acp"
	"github.com/delinoio/mono/go/byoa/agent"
	"github.com/delinoio/mono/go/byoa/byoatest"
	"github.com/delinoio/mono/go/byoa/codex"
)

func stuckInitialize(arguments []string) {
	if arguments[0] == "--version" {
		fmt.Println("9.9.9")
		return
	}
	if request := byoatest.NewStream().Read(); request["method"] != "initialize" {
		os.Exit(2)
	}
	if err := os.WriteFile(os.Getenv("BYOA_FAKE_INITIALIZE"), nil, 0o600); err != nil {
		os.Exit(3)
	}
	// Ignore stdin EOF. The finite sleep also bounds the fake's lifetime if
	// a regression prevents the driver from killing it.
	time.Sleep(30 * time.Second)
}

func TestFailedAgentStartStopsProcess(t *testing.T) { //nolint:paralleltest // Not parallel: byoatest.Use changes the process environment.
	path := byoatest.Use(t, "stuck initialize")
	for _, test := range []struct {
		name string
		new  func(string, *slog.Logger) agent.Driver
	}{
		{"codex", func(path string, log *slog.Logger) agent.Driver { return codex.New(path, log) }},
		{"acp", func(path string, log *slog.Logger) agent.Driver { return acp.NewGrok(path, log) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			initialized := filepath.Join(t.TempDir(), "initialize")
			t.Setenv("BYOA_FAKE_INITIALIZE", initialized)
			var log byoatest.ProcessLog
			driver := test.new(path, log.Log())
			t.Cleanup(driver.Close)

			deadline, end := context.WithTimeout(t.Context(), 20*time.Second)
			defer end()
			ctx, cancel := context.WithCancel(deadline)
			defer cancel()
			result := make(chan error, 1)
			go func() {
				result <- byoatest.Execute(ctx, driver, agent.RunRequest{Prompt: "work"}, nil).Err
			}()

			poll := time.NewTicker(10 * time.Millisecond)
			defer poll.Stop()
			for {
				_, err := os.Stat(initialized)
				if err == nil {
					break
				}
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
				select {
				case err := <-result:
					t.Fatalf("run returned before initialize: %v", err)
				case <-deadline.Done():
					t.Fatal("agent did not receive initialize")
				case <-poll.C:
				}
			}
			cancel()
			select {
			case err := <-result:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("run returned %v, want context.Canceled", err)
				}
				log.Expect(t, "9.9.9")
			case <-deadline.Done():
				t.Fatal("run did not return after cancellation")
			}
		})
	}
}
