// SPDX-License-Identifier: Apache-2.0

package main

import "testing"

func TestCompile(t *testing.T) {
	t.Parallel()
	providers := []byte(`{"data":[{"name":"A","slug":"a","datacenters":["US","CA"]}]}`)
	page := []byte(`<a class="card_1" href="/docs/providers/example"><span class="name_1">A &amp; B</span><code class="prefix_1">ab<!-- -->/</code></a>
<a class="card_2" href="/docs/providers/no_prefix"><span class="name_1">No prefix</span></a>`)
	rows, err := compile("2026-01-01", providers, page)
	if err != nil || len(rows) != 4 || rows[1][2] != "ab" || rows[1][3] != "A & B" || rows[2][2] != "no_prefix" || rows[3][5] != "CA US" {
		t.Fatalf("snapshot: %v %v", rows, err)
	}
	for _, bad := range [][]byte{nil, append(page, []byte(`<a class="card_3">`)...)} {
		if _, err := compile("", providers, bad); err == nil {
			t.Fatal("accepted incomplete catalog")
		}
	}
	if _, err := compile("", []byte("{}"), page); err == nil {
		t.Fatal("accepted empty source")
	}
}
