// SPDX-License-Identifier: Apache-2.0

package store

import (
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/delidev/internal/testdb"
)

func TestSecret(t *testing.T) {
	t.Parallel()
	a, hash := NewSecret()
	b, _ := NewSecret()
	if a == b {
		t.Fatal("two secrets are equal")
	}
	if got, ok := ParseSecret(a); !ok || got != hash {
		t.Fatal("the parsed secret has another hash")
	}
	// The last character of 32 bytes has 2 unused bits, which must be zero.
	for _, text := range []string{"", a[:42], a + "A", strings.Repeat("!", 43), strings.Repeat("A", 42) + "B"} {
		if _, ok := ParseSecret(text); ok {
			t.Errorf("accepted %q", text)
		}
	}
}

func TestOpenHidesTheURL(t *testing.T) {
	t.Parallel()
	for _, url := range []string{"", "postgres://user:hunter2@[::1/db", "postgres://user:hunter2@127.0.0.1:1/db?sslmode=disable"} {
		_, err := Open(t.Context(), url, time.Now)
		if err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("got error %v, want one without the password", err)
		}
	}
}

func TestProcessesMigrateOneDatabase(t *testing.T) {
	t.Parallel()
	url := testdb.New(t)
	errs := make(chan error)
	const processes = 3
	for range processes {
		go func() {
			s, err := Open(t.Context(), url, time.Now)
			if err == nil {
				s.Close()
			}
			errs <- err
		}()
	}
	for range processes {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
}
