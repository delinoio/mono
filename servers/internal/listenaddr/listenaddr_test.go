// SPDX-License-Identifier: FSL-1.1-ALv2

package listenaddr

import (
	"strings"
	"testing"
)

func TestValidateAccepts(t *testing.T) {
	t.Parallel()
	for _, value := range []string{
		":8080",
		"127.0.0.1:0",
		"[::1]:65535",
		"[fe80::1%eth0]:80",
		"localhost:80",
		"123.example.com:80",
		"1.2.3.example.:443",
		"1.2.3:80",
		"1.2.3.4.5:80",
		"256.0.0.1.:80",
		"api.example.com.:443",
		"a-b.c:1",
	} {
		if err := Validate("ADDR", value); err != nil {
			t.Errorf("Validate(%q) = %v", value, err)
		}
	}
}

func TestValidateRejects(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 64)
	for value, want := range map[string]string{
		"127.0.0.1":        "STUN_ADDR must be a host:port address",
		":70000":           `STUN_ADDR port must be a number from 0 to 65535; got "70000"`,
		":http":            `STUN_ADDR port must be a number from 0 to 65535; got "http"`,
		"[]:80":            `STUN_ADDR host must not be empty brackets; got "[]:80"`,
		"[]:0":             `STUN_ADDR host must not be empty brackets; got "[]:0"`,
		"not a host:80":    `STUN_ADDR host must be a hostname or IP address; got "not a host"`,
		"256.0.0.1:8080":   `STUN_ADDR host must be a hostname or IP address; got "256.0.0.1"`,
		"127.0.0.256:8080": `STUN_ADDR host must be a hostname or IP address; got "127.0.0.256"`,
		"127.00.0.1:8080":  `STUN_ADDR host must be a hostname or IP address; got "127.00.0.1"`,
		"-bad.example:80":  "STUN_ADDR host must be a hostname or IP address",
		"bad..example:80":  "STUN_ADDR host must be a hostname or IP address",
		long + ".com:80":   "STUN_ADDR host must be a hostname or IP address",
		"under_score:80":   "STUN_ADDR host must be a hostname or IP address",
	} {
		err := Validate("STUN_ADDR", value)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Validate(%q) = %v; want an error containing %q", value, err, want)
		}
	}
}
