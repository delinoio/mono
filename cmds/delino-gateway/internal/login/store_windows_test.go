// SPDX-License-Identifier: Apache-2.0

//go:build windows

package login

import (
	"os"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// held is how long a test blocks the index. It is shorter than replaceWait.
const held = 200 * time.Millisecond

// A command reads the index without the lock while a writer can replace it.
func TestReadWaitsForAReplacement(t *testing.T) { //nolint:paralleltest // Not parallel: setup changes the process environment.
	for _, test := range []struct {
		name string
		// block makes the index unreadable, as a replacement does, and returns
		// the end of that state.
		block func(t *testing.T, path string) func() error
	}{
		{"sharing violation", func(t *testing.T, path string) func() error {
			name, err := windows.UTF16PtrFromString(path)
			if err != nil {
				t.Fatal(err)
			}
			h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
			if err != nil {
				t.Fatal(err)
			}
			return func() error { return windows.CloseHandle(h) }
		}},
		{"missing file", func(t *testing.T, path string) func() error {
			if err := os.Rename(path, path+".moved"); err != nil {
				t.Fatal(err)
			}
			return func() error { return os.Rename(path+".moved", path) }
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := setup(t, File)
			save(t, s, Login{Kind: Installation, URL: DefaultURL}, Secret{Token: "saved-token"})
			unlock, err := s.lock(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			unblock := test.block(t, s.Path())
			done := make(chan struct{})
			time.AfterFunc(held, func() {
				defer close(done)
				defer unlock()
				if err := unblock(); err != nil {
					t.Error(err)
				}
			})
			c := resolve(t, Request{})
			<-done
			if c.Token != "saved-token" {
				t.Fatalf("got %+v", c)
			}
		})
	}
}

// A reader without delete sharing, such as os.ReadFile, blocks the replacement.
func TestWriteWaitsForAReader(t *testing.T) { //nolint:paralleltest // Not parallel: setup changes the process environment.
	s := setup(t, File)
	l := Login{Kind: Installation, URL: DefaultURL}
	save(t, s, l, Secret{Token: "old-token"})
	reader, err := os.Open(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	time.AfterFunc(held, func() {
		defer close(done)
		if err := reader.Close(); err != nil {
			t.Error(err)
		}
	})
	save(t, s, l, Secret{Token: "new-token"})
	<-done
	if c := resolve(t, Request{}); c.Token != "new-token" {
		t.Fatalf("got %+v", c)
	}
}
