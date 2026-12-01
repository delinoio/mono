// SPDX-License-Identifier: FSL-1.1-ALv2

package netpolicy

import (
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
	unavailable, err := checkNftRuleset(ruleset)
	if unavailable {
		t.Skipf("no unprivileged namespaces: %v", err)
	}
	if err != nil {
		t.Fatalf("nft rejected the ruleset: %v", err)
	}
}

func checkNftRuleset(ruleset string) (bool, error) {
	cmd := exec.Command("unshare", "-rn", "nft", "-c", "-f", "-")
	// Use the C locale for the unshare diagnostics checked below.
	cmd.Env = append(cmd.Environ(), "LC_ALL=C")
	cmd.Stdin = strings.NewReader(ruleset)
	output, err := cmd.CombinedOutput()
	if err == nil {
		return false, nil
	}
	diagnostic := strings.TrimSpace(string(output))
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
			unavailable, err := checkNftRuleset("")
			if unavailable != tc.unavailable || err == nil || !strings.Contains(err.Error(), tc.diagnostic) {
				t.Fatalf("checkNftRuleset = (%v, %v), want namespace unavailable %v and diagnostic %q", unavailable, err, tc.unavailable, tc.diagnostic)
			}
		})
	}
}
