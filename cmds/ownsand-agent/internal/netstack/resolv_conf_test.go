// SPDX-License-Identifier: FSL-1.1-ALv2

package netstack

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestResolvConfNameservers(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "resolv.conf")
	source := &resolvConfNameservers{path: path}
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want ...string) {
		t.Helper()
		if got := source.nameservers(); !slices.Equal(got, want) {
			t.Fatalf("nameservers = %v, want %v", got, want)
		}
	}
	check()
	write("# resolver configuration\nsearch example.test\nnameserver invalid\nnameserver 192.0.2.10\nnameserver fe80::53%en0\n")
	check("192.0.2.10:53", "[fe80::53%en0]:53")
	write("nameserver\n")
	check("192.0.2.10:53", "[fe80::53%en0]:53")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	check("192.0.2.10:53", "[fe80::53%en0]:53")
	write("nameserver 192.0.2.20\n")
	check("192.0.2.20:53")
}
