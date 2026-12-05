// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"os"
	"path/filepath"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestWriteParentLookupErrors checks the status of the first write call for a
// missing parent, a non-directory parent, an unsearchable ancestor and a
// usable parent. Only a parent that is absent or not a directory is reported
// as a missing parent; a lookup that fails for another reason keeps its own
// status.
func TestWriteParentLookupErrors(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permission bits")
	}
	h := newHarness(t, nil)
	root := t.TempDir()

	locked := filepath.Join(root, "locked")
	if err := os.MkdirAll(filepath.Join(locked, "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Remove all access so that looking up locked/child fails with EACCES.
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o700) })

	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	usable := filepath.Join(root, "usable")
	if err := os.Mkdir(usable, 0o700); err != nil {
		t.Fatal(err)
	}

	const missingParent = "write: parent directory does not exist"
	cases := []struct {
		name    string
		path    string
		code    ownsandv1.ErrorCode
		message string
	}{
		{"missing parent", filepath.Join(root, "missing", "out"), ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, missingParent},
		{"non-directory parent", filepath.Join(file, "out"), ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, missingParent},
		{"non-directory ancestor", filepath.Join(file, "sub", "out"), ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, missingParent},
		{"unsearchable ancestor", filepath.Join(locked, "child", "out"), ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED, "write: permission denied"},
		{"usable parent", filepath.Join(usable, "out"), ownsandv1.ErrorCode_ERROR_CODE_UNSPECIFIED, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, errd := h.write(&ownsandv1.WriteFileRequest{
				SandboxId: testSandbox, WriteId: newID(t), Path: tc.path, BindingSalt: make([]byte, 32),
				Data: []byte("abc"), Finish: &ownsandv1.WriteFileFinish{SizeBytes: 3, Mode: 0o600},
			})
			if tc.code == ownsandv1.ErrorCode_ERROR_CODE_UNSPECIFIED {
				if errd != nil || !resp.GetFinished() {
					t.Fatalf("usable parent: %v %v", resp, errd)
				}
				if got, err := os.ReadFile(tc.path); err != nil || string(got) != "abc" {
					t.Fatalf("target = %q, %v", got, err)
				}
				return
			}
			if errd.GetCode() != tc.code || errd.GetMessage() != tc.message {
				t.Fatalf("error = %v, want %v %q", errd, tc.code, tc.message)
			}
		})
	}
}
