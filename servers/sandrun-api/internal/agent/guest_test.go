// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"context"
	"errors"
	"os/exec"
	"os/user"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/go/ownsand"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

type stepExecClient struct {
	ownsandclient.Client
	result *ownsand.ExecResult
	err    error
}

func (c stepExecClient) Exec(context.Context, string, ownsand.ExecParams) (*ownsand.ExecResult, error) {
	return c.result, c.err
}

type startExecClient struct {
	ownsandclient.Client
	calls int
}

func (c *startExecClient) Exec(_ context.Context, _ string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
	c.calls++
	return nil, p.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStarted})
}

func TestStartProgramRejectsDoubleQuoteOnWindows(t *testing.T) {
	const doubleQuotedPool = `team"a`
	for _, tt := range []struct {
		name  string
		guest sandrunv1.GuestOs
		pool  string
	}{
		{name: "Windows rejects a double quote", guest: windows, pool: doubleQuotedPool},
		{name: "Windows accepts apostrophes", guest: windows, pool: "Bob's team’s pool"},
		{name: "Linux accepts a double quote", guest: linux, pool: doubleQuotedPool},
		{name: "macOS accepts a double quote", guest: sandrunv1.GuestOs_GUEST_OS_MACOS, pool: doubleQuotedPool},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := &startExecClient{}
			guest := &work.Guest{Client: client, Runner: &work.Runner{GuestOS: tt.guest}}
			result, err := StartProgram(t.Context(), guest, Program{Args: []string{"agent", "worker", "--pool", tt.pool, "start"}})
			if tt.guest == windows && tt.pool == doubleQuotedPool {
				want := StepError{Step: "start the runner program", Code: -1, Msg: windowsDoubleQuoteMessage}
				var got *StepError
				if !errors.As(err, &got) || *got != want || client.calls != 0 || result.ProgramExecID != "" {
					t.Fatalf("StartProgram = (%+v, %#v), exec calls = %d; want empty result, %#v, and no exec", result, err, client.calls, want)
				}
				return
			}
			if err != nil || client.calls != 1 || result.ProgramExecID == "" {
				t.Fatalf("StartProgram = (%+v, %v), exec calls = %d; want an exec ID and one exec", result, err, client.calls)
			}
		})
	}
}

// startTimeExecClient reports a start with an optional guest start time.
type startTimeExecClient struct {
	ownsandclient.Client
	startTime *time.Time
	execID    string
}

func (c *startTimeExecClient) Exec(_ context.Context, _ string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
	c.execID = p.ExecID
	return nil, p.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStarted, StartTime: c.startTime})
}

func TestStartProgramReservedExecNeedsGuestStartTime(t *testing.T) {
	const reservedID = "reserved-exec"
	started := time.Unix(1700000000, 0)
	for _, tt := range []struct {
		name      string
		reserved  string
		startTime *time.Time
		wantErr   bool
	}{
		{name: "reserved exec without start time stays unconfirmed", reserved: reservedID, wantErr: true},
		{name: "reserved exec with start time is confirmed", reserved: reservedID, startTime: &started},
		{name: "unreserved exec without start time is confirmed", reserved: ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := &startTimeExecClient{startTime: tt.startTime}
			guest := &work.Guest{Client: client, ProgramExecID: tt.reserved, Runner: &work.Runner{GuestOS: linux}}
			result, err := StartProgram(t.Context(), guest, Program{Args: []string{"agent", "start"}})
			if tt.wantErr {
				if !errors.Is(err, work.ErrStartUnconfirmed) || result.ProgramExecID != "" {
					t.Fatalf("StartProgram = (%+v, %v); want empty result and ErrStartUnconfirmed", result, err)
				}
				return
			}
			if err != nil || result.ProgramExecID == "" || result.ProgramExecID != client.execID {
				t.Fatalf("StartProgram = (%+v, %v), exec ID %q; want a confirmed start of the sent exec", result, err, client.execID)
			}
			if tt.reserved != "" && result.ProgramExecID != tt.reserved {
				t.Fatalf("ProgramExecID = %q, want reserved %q", result.ProgramExecID, tt.reserved)
			}
		})
	}
}

func TestRunStep(t *testing.T) {
	const step = "install runner"
	zero, nonzero := int64(0), int64(12)
	sigKill := int32(9)
	exitCodes := map[int64]string{nonzero: "installer failed"}
	transportErr := errors.New("connection lost")
	timeout := &StepError{Step: step, Code: -1, Msg: "timed out"}
	for _, tt := range []struct {
		name    string
		result  *ownsand.ExecResult
		execErr error
		want    *StepError
	}{
		{name: "timed out with zero exit", result: &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: &zero, TimedOut: true}, want: timeout},
		{name: "timed out with mapped exit", result: &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: &nonzero, TimedOut: true}, want: timeout},
		{name: "timed out without exit", result: &ownsand.ExecResult{Kind: ownsand.ExecResultFailed, TimedOut: true}, want: timeout},
		{name: "success", result: &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: &zero}},
		{name: "mapped exit", result: &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: &nonzero}, want: &StepError{Step: step, Code: nonzero, Msg: "installer failed"}},
		{name: "ended by signal", result: &ownsand.ExecResult{Kind: ownsand.ExecResultExited, Signal: &sigKill}, want: &StepError{Step: step, Code: -1, Msg: "ended by signal 9"}},
		{name: "signal on a failed result", result: &ownsand.ExecResult{Kind: ownsand.ExecResultFailed, Signal: &sigKill}, want: &StepError{Step: step, Code: -1, Msg: ownsand.ExecResultFailed.String()}},
		{name: "exited without code or signal", result: &ownsand.ExecResult{Kind: ownsand.ExecResultExited}, want: &StepError{Step: step, Code: -1, Msg: ownsand.ExecResultExited.String()}},
		{name: "transport error", execErr: transportErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			g := &work.Guest{Client: stepExecClient{result: tt.result, err: tt.execErr}, Runner: &work.Runner{GuestOS: linux}}
			err := RunStep(t.Context(), g, step, ":", time.Second, exitCodes)
			if tt.execErr != nil {
				if !errors.Is(err, tt.execErr) || err.Error() != "install runner: connection lost" {
					t.Fatalf("RunStep error = %v, want wrapped transport error with step name", err)
				}
				return
			}
			if tt.want == nil {
				if err != nil {
					t.Fatalf("RunStep error = %v, want nil", err)
				}
				return
			}
			var got *StepError
			if !errors.As(err, &got) || *got != *tt.want {
				t.Fatalf("RunStep error = %#v, want %#v", err, tt.want)
			}
		})
	}
}

// runPosixPrelude runs the POSIX script prelude under /bin/sh with a clean
// environment (plus env) and returns the HOME and PATH that it exports.
func runPosixPrelude(t *testing.T, env ...string) (home, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX prelude needs /bin/sh")
	}
	script := ScriptPrelude(sandrunv1.GuestOs_GUEST_OS_LINUX, ".extra/bin") + "printf '%s\\n%s\\n' \"$HOME\" \"$PATH\"\n"
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Env = append([]string{"PATH=/usr/bin:/bin"}, env...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("run prelude: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 2 {
		t.Fatalf("unexpected prelude output %q", out)
	}
	return lines[0], lines[1]
}

func TestPosixPreludeResolvesAccountHomeWithoutHome(t *testing.T) {
	t.Parallel()
	account, err := user.Current()
	if err != nil || !strings.HasPrefix(account.HomeDir, "/") {
		t.Skip("current account has no absolute home directory")
	}
	for name, env := range map[string][]string{"unset": nil, "empty": {"HOME="}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home, path := runPosixPrelude(t, env...)
			if home != account.HomeDir {
				t.Fatalf("HOME = %q, want account home %q", home, account.HomeDir)
			}
			wantPrefix := account.HomeDir + "/.local/bin:" + account.HomeDir + "/.extra/bin:"
			if !strings.HasPrefix(path, wantPrefix) {
				t.Fatalf("PATH = %q, want prefix %q", path, wantPrefix)
			}
		})
	}
}

func TestPosixPreludeKeepsExplicitHome(t *testing.T) {
	t.Parallel()
	home, path := runPosixPrelude(t, "HOME=/custom/home")
	if home != "/custom/home" {
		t.Fatalf("HOME = %q, want /custom/home", home)
	}
	if !strings.HasPrefix(path, "/custom/home/.local/bin:/custom/home/.extra/bin:") {
		t.Fatalf("PATH = %q", path)
	}
}
