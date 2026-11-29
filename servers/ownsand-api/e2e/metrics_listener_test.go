// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

// TestFixtureIgnoresInheritedMetricsAddr checks that a METRICS_ADDR inherited
// from the developer's environment (for example from a running local dev
// server) neither blocks the control plane of the fixture nor makes it bind
// the inherited address: the fixture starts the control plane with the
// metrics listener disabled.
func TestFixtureIgnoresInheritedMetricsAddr(t *testing.T) { //nolint:paralleltest // Sets the inherited metrics address.
	// Not parallel: t.Setenv changes the environment for the whole test process.
	requireE2E(t)
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	accepted := make(chan struct{}, 1)
	go func() {
		for {
			c, err := held.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
			select {
			case accepted <- struct{}{}:
			default:
			}
		}
	}()
	t.Setenv("METRICS_ADDR", held.Addr().String())

	s := newStack(t, stackOptions{noSandboxes: true})

	requireFixtureMetricsDisabled(t, s, 0)

	s.killAPI(t)
	restartPosition := s.logs.position()
	s.restartAPI(t)
	requireFixtureMetricsDisabled(t, s, restartPosition)

	select {
	case <-accepted:
		t.Error("the control plane connected to the inherited metrics address")
	case <-time.After(100 * time.Millisecond):
	}
}

func requireFixtureMetricsDisabled(t *testing.T, s *stack, position int) {
	t.Helper()
	if err := s.logs.checkMetricsDisabled(s.api.name, strings.TrimPrefix(s.apiURL, "http://"), position); err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: server_started metrics_addr is empty", s.api.name)
}

func (l *logSink) checkMetricsDisabled(name, addr string, position int) error {
	payload, ok := l.serverStartedLog(name, addr, position)
	if !ok {
		return fmt.Errorf("%s: missing server_started log for %s", name, addr)
	}
	var event struct {
		MetricsAddr *string `json:"metrics_addr"`
	}
	if err := json.Unmarshal([]byte(payload), &event); err != nil {
		return fmt.Errorf("%s: invalid server_started metrics_addr: %w", name, err)
	}
	if event.MetricsAddr == nil {
		return fmt.Errorf("%s: server_started has no metrics_addr value", name)
	}
	if *event.MetricsAddr != "" {
		return fmt.Errorf("%s: server_started metrics_addr = %q, want empty", name, *event.MetricsAddr)
	}
	return nil
}

func TestCheckMetricsDisabledLog(t *testing.T) {
	t.Parallel()
	const name = "api-restarted"
	for _, tc := range []struct {
		name   string
		record string
		want   string
	}{
		{name: "empty", record: `,"metrics_addr":""`},
		{name: "nonempty", record: `,"metrics_addr":"127.0.0.1:9090"`, want: `server_started metrics_addr = "127.0.0.1:9090", want empty`},
		{name: "missing", want: "server_started has no metrics_addr value"},
		{name: "null", record: `,"metrics_addr":null`, want: "server_started has no metrics_addr value"},
		{name: "invalid", record: `,"metrics_addr":123`, want: "invalid server_started metrics_addr"},
		{name: "no current event", record: `,"metrics_addr":""`, want: "missing server_started log"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			logs := &logSink{}
			line := func(process, addr, fields string) string {
				return fmt.Sprintf(`%s: {"msg":"server_started","addr":%q%s}`, process, addr, fields)
			}
			appendLines(logs, line(name, ownerAddr, `,"metrics_addr":""`))
			position := logs.position()
			appendLines(logs,
				line("api", ownerAddr, `,"metrics_addr":""`),
				line(name, "127.0.0.1:41999", `,"metrics_addr":""`),
			)
			if tc.name != "no current event" {
				appendLines(logs, line(name, ownerAddr, tc.record))
			}
			err := logs.checkMetricsDisabled(name, ownerAddr, position)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("checkMetricsDisabled: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), name+": "+tc.want) {
				t.Fatalf("checkMetricsDisabled = %v, want %q", err, name+": "+tc.want)
			}
		})
	}
}
