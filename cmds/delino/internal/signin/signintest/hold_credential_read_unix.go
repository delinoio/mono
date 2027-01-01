// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package signintest

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/internal/credstore"
)

// HoldCredentialRead replaces the credential file in dir with a named pipe, so
// a read of it stays pending. It returns a function that waits until a read is
// pending. The cleanup lets that read finish with the synthetic content.
func HoldCredentialRead(t *testing.T, dir, content string) func() {
	t.Helper()
	path := filepath.Join(dir, credstore.FileName)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	var writer *os.File
	t.Cleanup(func() {
		if writer == nil {
			return
		}
		if _, err := writer.WriteString(content); err != nil {
			t.Error(err)
		}
		if err := writer.Close(); err != nil {
			t.Error(err)
		}
	})
	return func() {
		t.Helper()
		// A non-blocking open for writing succeeds only once a reader has
		// the pipe open.
		for stop := time.Now().Add(10 * time.Second); writer == nil; time.Sleep(time.Millisecond) {
			f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
			if err == nil {
				writer = f
			} else if !errors.Is(err, syscall.ENXIO) || time.Now().After(stop) {
				t.Fatalf("no pending read: %v", err)
			}
		}
	}
}
