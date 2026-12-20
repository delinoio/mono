// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"testing"

	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmacl"
)

// The disk fixture accepts a mask only when it grants the data-write rights.
// A mask that merely differs from the read-only subset must not pass.
func TestHasDiskWriteGrant(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		mask windows.ACCESS_MASK
		want bool
	}{
		{"read and execute only", vmacl.ReadExecute, false},
		{"empty", 0, false},
		{"delete beyond read", vmacl.ReadExecute | windows.DELETE, false},
		{"attribute write beyond read", vmacl.ReadExecute | windows.FILE_WRITE_ATTRIBUTES, false},
		{"write data without append", vmacl.ReadExecute | windows.FILE_WRITE_DATA, false},
		{"append data without write", vmacl.ReadExecute | windows.FILE_APPEND_DATA, false},
		{"write data and append data", vmacl.ReadExecute | windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA, true},
		{"generic file write", windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE, true},
		{"generic write right", windows.GENERIC_READ | windows.GENERIC_WRITE, true},
		{"generic all right", windows.GENERIC_ALL, true},
		{"all file access", windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1ff, true},
	} {
		if got := hasDiskWriteGrant(tc.mask); got != tc.want {
			t.Errorf("%s: hasDiskWriteGrant(%#x) = %v, want %v", tc.name, uint32(tc.mask), got, tc.want)
		}
	}
}
