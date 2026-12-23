// SPDX-License-Identifier: FSL-1.1-ALv2

package netpolicy

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	// nftCheckTimeout bounds one `unshare -rn nft -c` run, including a
	// direct subprocess that never exits.
	nftCheckTimeout = 10 * time.Second
	// nftCheckWaitDelay bounds the output copy after the direct subprocess
	// exited or was canceled, for example when a descendant keeps the
	// captured output pipe open.
	nftCheckWaitDelay = time.Second
)

// TestRulesetParsesWithNft checks the generated ruleset with `nft -c` in a
// new user and network namespace, which gives CAP_NET_ADMIN without root.
// It skips when nft, unshare or unprivileged user namespaces are unavailable.
// The ruleset comes from fixture routes, not HostRoutes, so the test needs
// neither the ip tool nor the host routing table.
func TestRulesetParsesWithNft(t *testing.T) {
	routes := []Route{
		{Prefix: netip.MustParsePrefix("0.0.0.0/0"), Interface: "eth0"},
		{Prefix: netip.MustParsePrefix("203.0.113.0/24"), Interface: "eth0"},
		{Prefix: netip.MustParsePrefix("2001:db8:1::/64"), Interface: "eth0"},
		{Prefix: netip.MustParsePrefix("::/0"), Interface: "eth0"},
	}
	onLink := []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}
	v4, v6 := Blocked(routes, onLink)
	taps := []TapGateway{
		{Tap: TapName(1), Gateway: netip.MustParseAddr("172.30.0.5"), Guest: netip.MustParseAddr("172.30.0.6")},
		{Tap: TapName(2), Gateway: netip.MustParseAddr("172.30.0.9"), Guest: netip.MustParseAddr("172.30.0.10")},
	}
	ruleset := Ruleset(v4, v6, taps)
	// Fail even when nft is skipped below: the script must carry the
	// fixture-derived IPv4 and IPv6 elements and both tap entries.
	for _, want := range []string{"203.0.113.0/24", "192.0.2.0/24", "2001:db8:1::/64", taps[0].Tap, taps[1].Tap} {
		if !strings.Contains(ruleset, want) {
			t.Fatalf("ruleset lacks %q:\n%s", want, ruleset)
		}
	}
	if _, err := exec.LookPath("nft"); err != nil {
		t.Skip("nft not installed")
	}
	if _, err := exec.LookPath("unshare"); err != nil {
		t.Skip("unshare not installed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), nftCheckTimeout)
	defer cancel()
	unavailable, err := checkNftRuleset(ctx, ruleset)
	if unavailable {
		t.Skipf("no unprivileged namespaces: %v", err)
	}
	if err != nil {
		t.Fatalf("nft rejected the ruleset: %v", err)
	}
}

// checkNftRuleset runs `nft -c` on the ruleset in a new user and network
// namespace. It reports whether the namespace is unavailable. A deadline or
// an output copy that outlives the subprocess is a failure, not an
// unavailable namespace, and the error carries the captured diagnostic.
func checkNftRuleset(ctx context.Context, ruleset string) (bool, error) {
	cmd := exec.CommandContext(ctx, "unshare", "-rn", "nft", "-c", "-f", "-")
	cmd.WaitDelay = nftCheckWaitDelay
	// Use the C locale for the unshare diagnostics checked below.
	cmd.Env = append(cmd.Environ(), "LC_ALL=C")
	cmd.Stdin = strings.NewReader(ruleset)
	output, err := cmd.CombinedOutput()
	if err == nil {
		return false, nil
	}
	diagnostic := strings.TrimSpace(string(output))
	// The context error and exec.ErrWaitDelay come first: a diagnostic
	// that a stalled or killed subprocess printed must not select the
	// namespace-unavailable skip.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return false, fmt.Errorf("nft check stopped: %w: %w\n%s", ctxErr, err, diagnostic)
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		return false, fmt.Errorf("nft check output not closed: %w\n%s", err, diagnostic)
	}
	firstLine, _, _ := strings.Cut(diagnostic, "\n")
	namespaceUnavailable := strings.HasPrefix(firstLine, "unshare: unshare failed: ") ||
		(strings.HasPrefix(firstLine, "unshare: write failed /proc/self/") &&
			strings.HasSuffix(firstLine, ": Operation not permitted"))
	return namespaceUnavailable, fmt.Errorf("%w\n%s", err, diagnostic)
}

func TestNftRulesetCheckWithInheritedLocale(t *testing.T) {
	for _, tc := range []struct {
		name        string
		diagnostic  string
		unavailable bool
	}{
		{"namespace denied", "unshare: unshare failed: Operation not permitted", true},
		{"UID mapping denied", "unshare: write failed /proc/self/uid_map: Operation not permitted", true},
		{"nft launch denied", "unshare: failed to execute nft: Operation not permitted", false},
		{"nft error", "/dev/stdin:1:1: Error: Could not process rule: Operation not permitted", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("PATH", dir)
			t.Setenv("LC_ALL", "de_DE.UTF-8")
			t.Setenv("NFT_TEST_DIAGNOSTIC", tc.diagnostic)
			// Check the subprocess locale without requiring a German locale on the host.
			script := `#!/bin/sh
if [ "$LC_ALL" != C ]; then
    echo 'expected LC_ALL=C' >&2
    exit 2
fi
printf '%s\n' "$NFT_TEST_DIAGNOSTIC" >&2
exit 1
`
			if err := os.WriteFile(filepath.Join(dir, "unshare"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), nftCheckTimeout)
			defer cancel()
			unavailable, err := checkNftRuleset(ctx, "")
			if unavailable != tc.unavailable || err == nil || !strings.Contains(err.Error(), tc.diagnostic) {
				t.Fatalf("checkNftRuleset = (%v, %v), want namespace unavailable %v and diagnostic %q", unavailable, err, tc.unavailable, tc.diagnostic)
			}
		})
	}
}

// writeFakeUnshare puts a fake `unshare` and the system tools it needs on
// PATH and returns the directory that the script shares with the test
// through NFT_TEST_DIR.
func writeFakeUnshare(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	// The fakes below call sleep, which the locale test's PATH does not provide.
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	t.Setenv("NFT_TEST_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "unshare"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

type nftCheckResult struct {
	unavailable bool
	err         error
	elapsed     time.Duration
}

// runNftCheckWithWatchdog runs checkNftRuleset in a goroutine so that a
// regression fails with a diagnostic and does not hang the test package. The
// goroutine ends when the caller's cleanup releases the fake subprocess.
func runNftCheckWithWatchdog(t *testing.T, timeout time.Duration) nftCheckResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	t.Cleanup(cancel)
	done := make(chan nftCheckResult, 1)
	go func() {
		start := time.Now()
		unavailable, err := checkNftRuleset(ctx, "")
		done <- nftCheckResult{unavailable, err, time.Since(start)}
	}()
	select {
	case result := <-done:
		return result
	case <-time.After(timeout + 2*nftCheckWaitDelay + 5*time.Second):
		t.Fatal("checkNftRuleset did not return after its deadline and wait delay")
		return nftCheckResult{}
	}
}

func readPID(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("fake subprocess did not record its PID: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatalf("invalid PID %q: %v", data, err)
	}
	return pid
}

func TestNftRulesetCheckSucceedsPromptly(t *testing.T) {
	writeFakeUnshare(t, "#!/bin/sh\nexit 0\n")
	result := runNftCheckWithWatchdog(t, nftCheckTimeout)
	if result.unavailable || result.err != nil {
		t.Fatalf("checkNftRuleset = (%v, %v), want (false, nil)", result.unavailable, result.err)
	}
}

func TestNftRulesetCheckStopsStalledSubprocess(t *testing.T) {
	// The fake prints a marker that looks like a namespace denial, records
	// its PID and readiness, and then replaces itself with a long sleep so
	// that the context kill reaches the process that holds the pipes.
	dir := writeFakeUnshare(t, `#!/bin/sh
echo 'unshare: unshare failed: Operation not permitted' >&2
echo $$ > "$NFT_TEST_DIR/pid"
: > "$NFT_TEST_DIR/ready"
exec sleep 60
`)
	// The deadline must leave time to start the shell and print the marker.
	const deadline = 3 * time.Second
	result := runNftCheckWithWatchdog(t, deadline)
	if result.unavailable {
		t.Fatalf("a stalled subprocess must not report an unavailable namespace: %v", result.err)
	}
	if !errors.Is(result.err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context.DeadlineExceeded", result.err)
	}
	if !strings.Contains(result.err.Error(), "unshare: unshare failed: Operation not permitted") {
		t.Fatalf("error lacks the captured marker: %v", result.err)
	}
	if result.elapsed >= deadline+nftCheckWaitDelay+2*time.Second {
		t.Fatalf("checkNftRuleset took %v for a %v deadline", result.elapsed, deadline)
	}
	if _, err := os.Stat(filepath.Join(dir, "ready")); err != nil {
		t.Fatalf("the fake subprocess never reached its stall: %v", err)
	}
	// Wait reaped the killed process, so signal 0 finds no process.
	if err := syscall.Kill(readPID(t, filepath.Join(dir, "pid")), 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("stalled subprocess still exists after the helper returned: kill(pid, 0) = %v", err)
	}
}

func TestNftRulesetCheckBoundsOutputHeldByDescendant(t *testing.T) {
	// The fake starts a background holder that inherits stdout and stderr and
	// then exits successfully. The holder stops only when the test creates
	// the release file, or after 30 seconds as a last resort.
	dir := writeFakeUnshare(t, `#!/bin/sh
(
    echo holder-started
    : > "$NFT_TEST_DIR/holder-started"
    n=0
    while [ ! -e "$NFT_TEST_DIR/release" ] && [ "$n" -lt 600 ]; do
        sleep 0.05
        n=$((n + 1))
    done
    : > "$NFT_TEST_DIR/holder-done"
) &
echo $! > "$NFT_TEST_DIR/holder-pid"
n=0
while [ ! -e "$NFT_TEST_DIR/holder-started" ] && [ "$n" -lt 200 ]; do
    sleep 0.05
    n=$((n + 1))
done
exit 0
`)
	// Register the holder cleanup before the launch. Closing Go's pipes does
	// not stop a descendant, so the cleanup releases the holder directly.
	t.Cleanup(func() {
		if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0o644); err != nil {
			t.Errorf("release the holder: %v", err)
			return
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(filepath.Join(dir, "holder-done")); err == nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		if data, err := os.ReadFile(filepath.Join(dir, "holder-pid")); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
		t.Error("the output holder did not stop after its release")
	})

	result := runNftCheckWithWatchdog(t, nftCheckTimeout)
	if _, err := os.Stat(filepath.Join(dir, "holder-done")); err == nil {
		t.Fatal("the holder finished before the helper returned, so the test did not bound a held pipe")
	}
	if result.unavailable {
		t.Fatalf("a held output pipe must not report an unavailable namespace: %v", result.err)
	}
	if !errors.Is(result.err, exec.ErrWaitDelay) {
		t.Fatalf("error = %v, want exec.ErrWaitDelay", result.err)
	}
	if errors.Is(result.err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, the wait delay must end the wait before the command deadline", result.err)
	}
	if !strings.Contains(result.err.Error(), "holder-started") {
		t.Fatalf("error lacks the captured holder output: %v", result.err)
	}
}
