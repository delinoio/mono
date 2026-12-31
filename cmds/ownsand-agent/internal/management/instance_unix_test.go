// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package management

import (
	"path/filepath"
	"testing"
)

func TestOnlyOneSystemAgent(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "instance.lock")
	f, err := claimLock(path)
	if err != nil {
		t.Fatal(err)
	}
	if other, err := claimLock(path); err == nil {
		other.Close()
		f.Close()
		t.Fatal("admitted second system agent")
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := claimLock(path)
	if err != nil {
		t.Fatal(err)
	}
	next.Close()
}
