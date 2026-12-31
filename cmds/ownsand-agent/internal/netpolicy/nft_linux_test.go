// SPDX-License-Identifier: FSL-1.1-ALv2

package netpolicy

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os/exec"
	"strings"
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
	t.Parallel()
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
