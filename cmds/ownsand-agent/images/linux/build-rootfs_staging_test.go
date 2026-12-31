// SPDX-License-Identifier: FSL-1.1-ALv2

package linux

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const stubApplets = "STUB_APPLETS=sh\nls\nbusybox\ninit"

// runSized runs the script with an explicit image size argument.
func (b *rootfsBuild) runSized(size string) (string, error) {
	cmd := exec.Command("bash", b.script, b.out, size)
	cmd.Env = append(append(os.Environ(), b.env...), stubApplets)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// requireMkfs skips the test when no mkfs.ext4 is installed.
func requireMkfs(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("mkfs.ext4"); err != nil {
		if _, statErr := os.Stat("/usr/sbin/mkfs.ext4"); statErr != nil {
			t.Skip("mkfs.ext4 is not available")
		}
	}
}

// requireOutputDirEntries checks that the output directory holds exactly
// the wanted entries, so a staged file left beside the output fails the test.
func (b *rootfsBuild) requireOutputDirEntries(want ...string) {
	b.t.Helper()
	outDir := filepath.Dir(b.out)
	entries, err := os.ReadDir(outDir)
	if err != nil {
		b.t.Fatal(err)
	}
	got := map[string]bool{}
	for _, e := range entries {
		got[e.Name()] = true
	}
	if outDir == b.dir {
		// The harness directory also holds its stubs, guest and scratch.
		for _, name := range []string{"bin", "guest", "tmp", "-scratch"} {
			delete(got, name)
		}
	}
	if len(got) != len(want) {
		b.t.Fatalf("output directory entries = %v, want %v", got, want)
	}
	for _, name := range want {
		if !got[name] {
			b.t.Fatalf("output directory entries = %v, want %v", got, want)
		}
	}
}

var rollbackTools = [...]string{"truncate", "mkfs.ext4"}

// Log each tool only after it sees a regular staged file. In the formatting
// case, log truncate after the real command has successfully allocated it.
const stubRollbackTool = `#!/usr/bin/env bash
set -eu
tool="${0##*/}"
staged="${!#}"
if [[ ! -f "$staged" || -L "$staged" ]]; then
  printf '%s: expected a regular staged file at %s\n' "$tool" "$staged" >&2
  exit 1
fi
if [[ "$tool" == truncate && "$tool" != "$STUB_FAILURE_TOOL" ]]; then
  "$STUB_REAL_TRUNCATE" "$@"
fi
printf '%s\0%s\0' "$tool" "$staged" >> "$STUB_TOOL_LOG"
if [[ "$tool" == "$STUB_FAILURE_TOOL" ]]; then
  exit "$STUB_FAILURE_STATUS"
fi
`

func (b *rootfsBuild) requireToolFailure(failTool string) {
	b.t.Helper()
	const failureStatus = 42
	realTruncate, err := exec.LookPath("truncate")
	if err != nil {
		b.t.Fatal(err)
	}
	bin := filepath.Join(b.dir, "bin")
	for _, tool := range rollbackTools {
		if err := writeFixtureScript(filepath.Join(bin, tool), []byte(stubRollbackTool), 0o755); err != nil {
			b.t.Fatal(err)
		}
	}
	logPath := filepath.Join(bin, "rollback-tools.log")
	out, runErr := b.run(stubApplets,
		"STUB_REAL_TRUNCATE="+realTruncate,
		"STUB_TOOL_LOG="+logPath,
		"STUB_FAILURE_TOOL="+failTool,
		"STUB_FAILURE_STATUS="+strconv.Itoa(failureStatus),
	)
	log, err := os.ReadFile(logPath)
	if os.IsNotExist(err) {
		b.t.Fatalf("no truncate invocation recorded before expected %s failure\n%s", failTool, out)
	}
	if err != nil {
		b.t.Fatalf("read tool log: %v\n%s", err, out)
	}
	want := rollbackTools[:]
	if failTool == "truncate" {
		want = want[:1]
	}
	records, terminated := strings.CutSuffix(string(log), "\x00")
	fields := strings.Split(records, "\x00")
	if !terminated || len(fields) != 2*len(want) {
		b.t.Fatalf("expected %d NUL-terminated tool and path pairs (tool log: %q)\n%s", len(want), log, out)
	}
	var staged string
	for i, tool := range want {
		if got := fields[2*i]; got != tool {
			b.t.Fatalf("tool at position %d = %q, want %q (tool log: %q)\n%s", i+1, got, tool, log, out)
		}
		path := fields[2*i+1]
		if i == 0 {
			staged = path
			if filepath.Dir(filepath.Dir(staged)) != filepath.Dir(b.out) || filepath.Base(staged) != filepath.Base(b.out) {
				b.t.Fatalf("%s received %q, want a staged image beside %q\n%s", tool, staged, b.out, out)
			}
		} else if path != staged {
			b.t.Fatalf("%s received %q, want the image allocated at %q\n%s", tool, path, staged, out)
		}
	}
	requireFailure(b.t, out, runErr)
	if status := runErr.(*exec.ExitError).ExitCode(); status != failureStatus {
		b.t.Fatalf("exit status = %d, want injected %s failure status %d\n%s", status, failTool, failureStatus, out)
	}
}

func TestAllocationOrFormatFailureKeepsAnExistingImage(t *testing.T) {
	t.Parallel()
	requireMkfs(t)
	for _, tool := range rollbackTools {
		t.Run(tool, func(t *testing.T) {
			for _, parent := range []struct {
				name string
				dir  string
			}{
				{name: "ordinary", dir: "image-output"},
				{name: "embedded-newline", dir: "image\noutput"},
			} {
				t.Run(parent.name, func(t *testing.T) {
					b := newRootfsBuild(t)
					outDir := filepath.Join(b.dir, parent.dir)
					if err := os.Mkdir(outDir, 0o755); err != nil {
						t.Fatal(err)
					}
					b.out = filepath.Join(outDir, filepath.Base(b.out))
					if out, err := b.runSized("8"); err != nil {
						t.Fatalf("the first build failed: %v\n%s", err, out)
					}
					before, err := os.ReadFile(b.out)
					if err != nil {
						t.Fatal(err)
					}
					b.requireToolFailure(tool)
					after, err := os.ReadFile(b.out)
					if err != nil {
						t.Fatalf("the earlier image is gone: %v", err)
					}
					if !bytes.Equal(before, after) {
						t.Fatal("the earlier image changed")
					}
					b.requireOutputDirEntries("rootfs.ext4")
					b.requireNoScratch()
				})
			}
		})
	}
}

func TestAllocationOrFormatFailureCreatesNoImage(t *testing.T) {
	t.Parallel()
	for _, tool := range rollbackTools {
		t.Run(tool, func(t *testing.T) {
			b := newRootfsBuild(t)
			b.requireToolFailure(tool)
			if _, statErr := os.Stat(b.out); !os.IsNotExist(statErr) {
				t.Fatalf("the failed build left an output file: %v", statErr)
			}
			b.requireOutputDirEntries()
			b.requireNoScratch()
		})
	}
}

func TestSuccessfulBuildReplacesAnEarlierImage(t *testing.T) {
	t.Parallel()
	requireMkfs(t)
	b := newRootfsBuild(t)
	if err := os.WriteFile(b.out, []byte("an earlier image"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := b.runSized("12")
	if err != nil {
		t.Fatalf("the build failed: %v\n%s", err, out)
	}
	info, statErr := os.Stat(b.out)
	if statErr != nil {
		t.Fatal(statErr)
	}
	if want := int64(12 << 20); info.Size() != want {
		t.Fatalf("image size = %d, want %d", info.Size(), want)
	}
	// The ext4 superblock magic 0xEF53 sits at byte offset 1080.
	data, err := os.ReadFile(b.out)
	if err != nil {
		t.Fatal(err)
	}
	if data[1080] != 0x53 || data[1081] != 0xEF {
		t.Fatalf("no ext4 superblock magic at offset 1080: % x", data[1080:1082])
	}
	if info.Mode().Perm()&0o600 != 0o600 {
		t.Fatalf("image mode = %v, want owner read and write", info.Mode().Perm())
	}
	if want := "wrote " + b.out + "\n"; !bytes.HasSuffix([]byte(out), []byte(want)) {
		t.Fatalf("output = %q, want suffix %q", out, want)
	}
	b.requireOutputDirEntries("rootfs.ext4")
	b.requireNoScratch()
}

func TestSuccessfulBuildReplacesAnImageWithALongName(t *testing.T) {
	t.Parallel()
	const formatted = "a formatted image"
	const mkfs = `#!/usr/bin/env bash
set -eu
printf '%s' '` + formatted + `' > "${!#}"
`
	for _, length := range []int{247, 248, 255} {
		t.Run(strconv.Itoa(length), func(t *testing.T) {
			b := newRootfsBuild(t)
			name := strings.Repeat("a", length)
			b.out = filepath.Join(b.dir, name)
			if err := os.WriteFile(b.out, []byte("an earlier image"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := writeFixtureScript(filepath.Join(b.dir, "bin", "mkfs.ext4"), []byte(mkfs), 0o755); err != nil {
				t.Fatal(err)
			}
			if out, err := b.run(stubApplets); err != nil {
				t.Fatalf("the build failed: %v\n%s", err, out)
			}
			data, err := os.ReadFile(b.out)
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != formatted {
				t.Fatalf("image contents = %q, want %q", data, formatted)
			}
			b.requireOutputDirEntries(name)
			b.requireNoScratch()
		})
	}
}

func TestDirectoryAtTheOutputPathFailsTheBuild(t *testing.T) {
	t.Parallel()
	b := newRootfsBuild(t)
	if err := os.Mkdir(b.out, 0o755); err != nil {
		t.Fatal(err)
	}
	const sentinel = "keep this file\n"
	sentinelPath := filepath.Join(b.out, "sentinel")
	if err := os.WriteFile(sentinelPath, []byte(sentinel), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := b.run(stubApplets)
	requireFailure(t, out, err)
	if want := "output path is a directory: " + b.out; !strings.Contains("\n"+out, "\n"+want+"\n") {
		t.Fatalf("want diagnostic %q, got:\n%s", want, out)
	}
	entries, err := os.ReadDir(b.out)
	if err != nil || len(entries) != 1 || entries[0].Name() != "sentinel" {
		t.Fatalf("want only the sentinel in %s, got %v (read error: %v)", b.out, entries, err)
	}
	data, err := os.ReadFile(sentinelPath)
	if err != nil || string(data) != sentinel {
		t.Fatalf("sentinel = %q, want %q (read error: %v)", data, sentinel, err)
	}
}

func TestDirectoryCreatedDuringFormattingFailsTheBuild(t *testing.T) {
	t.Parallel()
	b := newRootfsBuild(t)
	const mkfs = `#!/usr/bin/env bash
set -eu
mkdir -- "$STUB_OUTPUT"
printf 'keep this file\n' > "$STUB_OUTPUT/sentinel"
`
	if err := writeFixtureScript(filepath.Join(b.dir, "bin", "mkfs.ext4"), []byte(mkfs), 0o755); err != nil {
		t.Fatal(err)
	}

	out, err := b.run(stubApplets, "STUB_OUTPUT="+b.out)
	requireFailure(t, out, err)
	if !strings.Contains(out, b.out) || strings.Contains(out, "wrote ") {
		t.Fatalf("want a diagnostic naming %s and no success message:\n%s", b.out, out)
	}
	entries, err := os.ReadDir(b.out)
	if err != nil || len(entries) != 1 || entries[0].Name() != "sentinel" {
		t.Fatalf("want only the sentinel in %s, got %v (read error: %v)", b.out, entries, err)
	}
	data, err := os.ReadFile(filepath.Join(b.out, "sentinel"))
	if err != nil || string(data) != "keep this file\n" {
		t.Fatalf("sentinel = %q (read error: %v)", data, err)
	}
	b.requireOutputDirEntries("rootfs.ext4")
	b.requireNoScratch()
}

// stubSlowMkfs stays alive until it gets TERM. It then lingers briefly, records
// whether the staged image still exists and its PID's last words, and exits.
// A script that cleans up without reaping it sees "gone" in the record.
const stubSlowMkfs = `#!/usr/bin/env bash
set -u
staged="${!#}"
trap 'sleep 0.3; if [ -f "$staged" ]; then echo present > "$STUB_RECORD"; else echo gone > "$STUB_RECORD"; fi; exit 0' TERM
printf '%s' "$$" > "$STUB_PID"
: > "$STUB_READY"
while :; do sleep 0.05; done
`

// lockedOutput collects a child's output. The os/exec copy goroutine writes to
// it while a test reads it, for example to report a readiness timeout before
// the child has exited, so every access takes the lock.
type lockedOutput struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (o *lockedOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.Write(p)
}

func (o *lockedOutput) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.String()
}

func TestTerminationDuringFormattingReapsTheFormatterBeforeCleanup(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix signals")
	}
	b := newRootfsBuild(t)
	const earlier = "an earlier image"
	if err := os.WriteFile(b.out, []byte(earlier), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeFixtureScript(filepath.Join(b.dir, "bin", "mkfs.ext4"), []byte(stubSlowMkfs), 0o755); err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(b.dir, "ready")
	record := filepath.Join(b.dir, "record")
	pidFile := filepath.Join(b.dir, "mkfs.pid")

	cmd := exec.Command("bash", b.script, b.out, "8")
	cmd.Env = append(append(os.Environ(), b.env...), stubApplets,
		"STUB_READY="+ready, "STUB_RECORD="+record, "STUB_PID="+pidFile)
	// One writer for both streams keeps os/exec to a single copy goroutine.
	output := &lockedOutput{}
	cmd.Stdout = output
	cmd.Stderr = output
	// A formatter that outlives the script keeps the output pipe open.
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var waitErr error // read only after done closes
	go func() {
		waitErr = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-done
		// Stop a formatter that a failing script left running.
		if text, err := os.ReadFile(pidFile); err == nil {
			if pid, err := strconv.Atoi(string(text)); err == nil {
				if proc, err := os.FindProcess(pid); err == nil {
					_ = proc.Kill()
				}
			}
		}
	})

	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the formatter never started\n%s", output.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Signal only the script, as a supervisor that knows only its PID does.
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the script did not exit after TERM")
	}
	var exit *exec.ExitError
	if !errors.As(waitErr, &exit) || exit.ExitCode() != 143 {
		t.Fatalf("script exit = %v, want status 143\n%s", waitErr, output.String())
	}
	got, readErr := os.ReadFile(record)
	if readErr != nil {
		t.Fatalf("the formatter was not reaped before the script exited: %v\n%s", readErr, output.String())
	}
	if strings.TrimSpace(string(got)) != "present" {
		t.Fatalf("formatter saw its staged image %q when it finished, want present: cleanup ran before the formatter stopped", got)
	}
	pidText, pidErr := os.ReadFile(pidFile)
	if pidErr != nil {
		t.Fatal(pidErr)
	}
	pid, convErr := strconv.Atoi(string(pidText))
	if convErr != nil {
		t.Fatal(convErr)
	}
	if proc, findErr := os.FindProcess(pid); findErr == nil && proc.Signal(syscall.Signal(0)) == nil {
		t.Fatalf("formatter %d is still running", pid)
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
		case "bin", "guest", "tmp", "rootfs.ext4", "ready", "record", "mkfs.pid":
		default:
			t.Fatalf("the interrupted build left %q behind", e.Name())
		}
	}
	b.requireNoScratch()
}

// debugSignalEnv is a BASH_ENV file for tests that must deliver a signal at an
// exact point of the script. Its DEBUG trap runs before the command whose text
// matches the pattern in TEST_SIGNAL_AT, waits for TEST_WAIT_FILE so that the
// formatter stub has installed its handler, and then signals the shell itself.
// The trap acts only in the top-level shell that matches, so the stubs, which
// also read BASH_ENV, are unaffected. It tells the top-level shell from its
// subshells with BASH_SUBSHELL, not BASHPID, because macOS ships Bash 3.2,
// which has no BASHPID and fails under set -u.
const debugSignalEnv = `if [ -n "${TEST_SIGNAL_AT:-}" ]; then
  test_signal_pid="$$"
  trap '
    if [[ "$BASH_COMMAND" == $TEST_SIGNAL_AT && "$BASH_SUBSHELL" == 0 ]]; then
      test_wait=0
      while [ -n "${TEST_WAIT_FILE:-}" ] && [ ! -e "$TEST_WAIT_FILE" ] && [ "$test_wait" -lt 2000 ]; do
        sleep 0.01
        test_wait=$((test_wait + 1))
      done
      TEST_SIGNAL_AT=""
      kill -s "$TEST_SIGNAL" "$test_signal_pid"
    fi' DEBUG
fi
`

// stubQuickMkfs formats nothing and exits at once with success.
const stubQuickMkfs = `#!/usr/bin/env bash
set -u
printf '%s' "$$" > "$STUB_PID"
: > "$STUB_READY"
`

// TestTerminationAroundTheFormatterLaunchSignalsOnlyTheFormatter delivers HUP,
// INT and TERM to the build shell at three points: before the formatter is
// launched, after Bash launched it but before the script saved its PID, and
// after the script reaped it. The cancellation reaches the shell only, as a
// supervisor that knows just the script PID sends it.
func TestTerminationAroundTheFormatterLaunchSignalsOnlyTheFormatter(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix signals")
	}
	type point struct {
		name string
		// at is the pattern for the BASH_COMMAND that the signal precedes.
		at string
		// mkfs is the formatter stub.
		mkfs string
		// started tells whether the formatter runs when the signal arrives.
		started bool
		// reaped tells whether the formatter has already ended.
		reaped bool
	}
	points := []point{
		{name: "before the launch", at: `"$mkfs"*`, mkfs: stubSlowMkfs},
		{name: "before the PID assignment", at: `mkfs_pid=\$!`, mkfs: stubSlowMkfs, started: true},
		{name: "after the reap", at: `trap - HUP INT TERM`, mkfs: stubQuickMkfs, reaped: true},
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
			for _, hasOutput := range []bool{true, false} {
				name := p.name + "/" + s.name + "/first build"
				if hasOutput {
					name = p.name + "/" + s.name + "/earlier image"
				}
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					b := newRootfsBuild(t)
					const earlier = "an earlier image"
					if hasOutput {
						if err := os.WriteFile(b.out, []byte(earlier), 0o644); err != nil {
							t.Fatal(err)
						}
					}
					if err := writeFixtureScript(filepath.Join(b.dir, "bin", "mkfs.ext4"), []byte(p.mkfs), 0o755); err != nil {
						t.Fatal(err)
					}
					hook := filepath.Join(b.dir, "signal.env")
					if err := os.WriteFile(hook, []byte(debugSignalEnv), 0o644); err != nil {
						t.Fatal(err)
					}
					ready := filepath.Join(b.dir, "ready")
					record := filepath.Join(b.dir, "record")
					pidFile := filepath.Join(b.dir, "mkfs.pid")
					// An unrelated process must survive the cancellation.
					bystander := exec.Command("sleep", "60")
					if err := bystander.Start(); err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() {
						_ = bystander.Process.Kill()
						_ = bystander.Wait()
					})

					cmd := exec.Command("bash", b.script, b.out, "8")
					cmd.Env = append(append(os.Environ(), b.env...), stubApplets,
						"BASH_ENV="+hook, "TEST_SIGNAL_AT="+p.at, "TEST_SIGNAL="+strconv.Itoa(int(s.sig)),
						"TEST_WAIT_FILE="+ready, "STUB_READY="+ready, "STUB_RECORD="+record, "STUB_PID="+pidFile)
					if !p.started && !p.reaped {
						// The formatter must not be needed before it exists.
						cmd.Env = append(cmd.Env, "TEST_WAIT_FILE=")
					}
					output := &lockedOutput{}
					cmd.Stdout = output
					cmd.Stderr = output
					// A formatter that outlives the script keeps the output pipe open.
					cmd.WaitDelay = 5 * time.Second
					t.Cleanup(func() {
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
					if strings.Contains(output.String(), "wrote ") {
						t.Fatalf("a canceled build must not publish:\n%s", output.String())
					}
					if p.started {
						got, readErr := os.ReadFile(record)
						if readErr != nil {
							t.Fatalf("the formatter was not reaped before the script exited: %v\n%s", readErr, output.String())
						}
						if strings.TrimSpace(string(got)) != "present" {
							t.Fatalf("formatter saw its staged image %q when it finished, want present: cleanup ran before the formatter stopped", got)
						}
					}
					if text, err := os.ReadFile(pidFile); err == nil {
						pid, convErr := strconv.Atoi(string(text))
						if convErr != nil {
							t.Fatal(convErr)
						}
						if proc, findErr := os.FindProcess(pid); findErr == nil && proc.Signal(syscall.Signal(0)) == nil {
							t.Fatalf("formatter %d is still running", pid)
						}
					} else if p.started || p.reaped {
						t.Fatalf("the formatter never started: %v", err)
					}
					if err := bystander.Process.Signal(syscall.Signal(0)); err != nil {
						t.Fatalf("the cancellation stopped an unrelated process: %v", err)
					}
					data, readErr := os.ReadFile(b.out)
					if hasOutput {
						if readErr != nil || string(data) != earlier {
							t.Fatalf("the earlier image = %q (%v), want it unchanged", data, readErr)
						}
					} else if !errors.Is(readErr, os.ErrNotExist) {
						t.Fatalf("the first build left an output behind: %q (%v)", data, readErr)
					}
					entries, dirErr := os.ReadDir(b.dir)
					if dirErr != nil {
						t.Fatal(dirErr)
					}
					for _, e := range entries {
						switch e.Name() {
						case "bin", "guest", "tmp", "rootfs.ext4", "ready", "record", "mkfs.pid", "signal.env":
						default:
							t.Fatalf("the interrupted build left %q behind", e.Name())
						}
					}
					b.requireNoScratch()
				})
			}
		}
	}
}
