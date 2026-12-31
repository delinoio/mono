// SPDX-License-Identifier: FSL-1.1-ALv2

package linux

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// recordKillEnv is a BASH_ENV file that records the arguments of every kill
// call of the script and delivers TEST_SIGNAL to it once, before the command
// that matches TEST_SIGNAL_AT. With TEST_SIGNAL_AFTER set, the signal precedes
// the command after that one instead. TEST_WAIT_FILE delays the delivery until
// the formatter stub is ready, and TEST_EXITED_PID_FILE until Bash has also
// reaped the formatter, which kill -0 reports only after the reap. The hook
// uses builtin kill so that the record holds only the script's own calls.
const recordKillEnv = `if [ -n "${TEST_SIGNAL_AT:-}" ]; then
  test_signal_pid="$$"
  kill() {
    printf '%s\n' "$*" >> "$TEST_KILL_LOG"
    builtin kill "$@"
  }
  trap '
    if [[ -n "$TEST_SIGNAL_AT" && "$BASH_COMMAND" == $TEST_SIGNAL_AT && "$BASH_SUBSHELL" == 0 ]]; then
      if [ -n "${TEST_SIGNAL_AFTER:-}" ]; then
        TEST_SIGNAL_AFTER=""
        TEST_SIGNAL_AT="*"
      else
        test_wait=0
        while [ -n "${TEST_WAIT_FILE:-}" ] && [ ! -e "$TEST_WAIT_FILE" ] && [ "$test_wait" -lt 2000 ]; do
          sleep 0.01
          test_wait=$((test_wait + 1))
        done
        test_wait=0
        while [ -n "${TEST_EXITED_PID_FILE:-}" ] && builtin kill -0 "$(cat "$TEST_EXITED_PID_FILE")" 2>/dev/null && [ "$test_wait" -lt 2000 ]; do
          sleep 0.01
          test_wait=$((test_wait + 1))
        done
        TEST_SIGNAL_AT=""
        builtin kill -s "$TEST_SIGNAL" "$test_signal_pid"
      fi
    fi' DEBUG
fi
`

// TestCancellationSignalsTheFormatterOnlyThroughItsJob delivers HUP, INT and
// TERM while the formatter runs, after it ended and before the script waited
// for it, and after that wait returned. A process ID that the script saved no
// longer belongs to the formatter once Bash reaped it, so the handler must
// address the formatter only through the job table, where Bash skips a
// process that ended.
func TestCancellationSignalsTheFormatterOnlyThroughItsJob(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix signals")
	}
	points := []struct {
		name   string
		mkfs   string
		exited bool // the formatter ended before the signal
		after  bool // signal after the matched command, not before it
	}{
		{name: "while the formatter runs", mkfs: stubSlowMkfs},
		{name: "after the formatter exited", mkfs: stubQuickMkfs, exited: true},
		{name: "after the wait returned", mkfs: stubQuickMkfs, exited: true, after: true},
	}
	signals := []struct {
		name string
		sig  syscall.Signal
		code int
	}{
		{"HUP", syscall.SIGHUP, 129},
		{"INT", syscall.SIGINT, 130},
		{"TERM", syscall.SIGTERM, 143},
	}
	for _, p := range points {
		for _, s := range signals {
			t.Run(p.name+"/"+s.name, func(t *testing.T) {
				t.Parallel()
				b := newRootfsBuild(t)
				const earlier = "an earlier image"
				if err := os.WriteFile(b.out, []byte(earlier), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := writeFixtureScript(filepath.Join(b.dir, "bin", "mkfs.ext4"), []byte(p.mkfs), 0o755); err != nil {
					t.Fatal(err)
				}
				hook := filepath.Join(b.dir, "signal.env")
				if err := os.WriteFile(hook, []byte(recordKillEnv), 0o644); err != nil {
					t.Fatal(err)
				}
				ready := filepath.Join(b.dir, "ready")
				record := filepath.Join(b.dir, "record")
				pidFile := filepath.Join(b.dir, "mkfs.pid")
				killLog := filepath.Join(b.dir, "kill.log")

				cmd := exec.Command("bash", b.script, b.out, "8")
				cmd.Env = append(append(os.Environ(), b.env...), stubApplets,
					"BASH_ENV="+hook, "TEST_SIGNAL_AT=wait *", "TEST_SIGNAL="+strconv.Itoa(int(s.sig)),
					"TEST_WAIT_FILE="+ready, "TEST_KILL_LOG="+killLog,
					"STUB_READY="+ready, "STUB_RECORD="+record, "STUB_PID="+pidFile)
				if p.exited {
					cmd.Env = append(cmd.Env, "TEST_EXITED_PID_FILE="+pidFile)
				}
				if p.after {
					cmd.Env = append(cmd.Env, "TEST_SIGNAL_AFTER=yes")
				}
				output := &lockedOutput{}
				cmd.Stdout = output
				cmd.Stderr = output
				// A formatter that outlives the script keeps the output pipe open.
				cmd.WaitDelay = 5 * time.Second
				t.Cleanup(func() {
					if p.exited {
						return
					}
					if text, err := os.ReadFile(pidFile); err == nil {
						if pid, err := strconv.Atoi(string(text)); err == nil {
							if proc, err := os.FindProcess(pid); err == nil {
								_ = proc.Kill()
							}
						}
					}
				})
				runErr := cmd.Run()

				var exit *exec.ExitError
				if !errors.As(runErr, &exit) || exit.ExitCode() != s.code {
					t.Fatalf("script exit = %v, want status %d\n%s", runErr, s.code, output.String())
				}
				// The job spec is the only target. A numeric ID could name a
				// process that the script does not own.
				calls, readErr := os.ReadFile(killLog)
				if readErr != nil {
					t.Fatalf("the handler did not address the formatter job: %v\n%s", readErr, output.String())
				}
				if got := strings.TrimSpace(string(calls)); got != "-TERM %+" {
					t.Fatalf("kill calls = %q, want only %q", got, "-TERM %+")
				}
				if !p.exited {
					got, readErr := os.ReadFile(record)
					if readErr != nil || strings.TrimSpace(string(got)) != "present" {
						t.Fatalf("formatter record = %q (%v), want it reaped before cleanup\n%s", got, readErr, output.String())
					}
				}
				data, readErr := os.ReadFile(b.out)
				if readErr != nil || string(data) != earlier {
					t.Fatalf("the earlier image = %q (%v), want it unchanged", data, readErr)
				}
				entries, dirErr := os.ReadDir(b.dir)
				if dirErr != nil {
					t.Fatal(dirErr)
				}
				for _, e := range entries {
					switch e.Name() {
					case "bin", "guest", "tmp", "rootfs.ext4", "ready", "record", "mkfs.pid", "signal.env", "kill.log":
					default:
						t.Fatalf("the interrupted build left %q behind", e.Name())
					}
				}
				b.requireNoScratch()
			})
		}
	}
}
