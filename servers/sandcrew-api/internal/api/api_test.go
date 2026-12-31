// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"net/http"
	"testing"
)

func TestClientAddress(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ peer, forwarded, want string }{
		{"203.0.113.9:1234", "", "203.0.113.9"},
		// A direct client cannot choose its address.
		{"203.0.113.9:1234", "198.51.100.1", "203.0.113.9"},
		{"172.18.0.1:1234", "198.51.100.1, 203.0.113.7", "203.0.113.7"},
		{"[::1]:1234", "2001:db8::1", "2001:db8::1"},
		{"127.0.0.1:1234", "unknown", ""},
		{"172.18.0.1:1234", "", "172.18.0.1"},
		{"pipe", "", ""},
	} {
		h := http.Header{}
		if tc.forwarded != "" {
			h.Set("X-Forwarded-For", tc.forwarded)
		}
		ip, ok := clientAddress(tc.peer, h)
		if ok != (tc.want != "") || ok && ip.String() != tc.want {
			t.Fatal(tc, ip, ok)
		}
	}
}

func TestPages(t *testing.T) {
	t.Parallel()
	for in, want := range map[int32]int{0: 50, 1: 1, 200: 200, 201: 200} {
		if n, err := pageSize(in); err != nil || n != want {
			t.Fatal(in, n, err)
		}
	}
	rows, token := cut([]string{"a", "b", "c"}, 2, func(s string) string { return s })
	var after string
	if err := decodeToken(token, &after); err != nil || len(rows) != 2 || after != "b" {
		t.Fatal(rows, after, err)
	}
	if _, token := cut(rows, 2, func(s string) string { return s }); token != "" {
		t.Fatal(token)
	}
}
