// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var errFakePrivilegeDenied = errors.New("a required privilege is not held by the client")

func isFakePrivilegeDenied(err error) bool { return errors.Is(err, errFakePrivilegeDenied) }

func TestProbeSymlinkCreationAcceptsCapableHost(t *testing.T) {
	t.Parallel()
	scratch := t.TempDir()
	var links []string
	create := func(oldname, newname string) error {
		links = append(links, filepath.Base(newname)+"->"+oldname)
		return nil
	}
	denied, err := probeSymlinkCreation(scratch, create, isFakePrivilegeDenied, false, true, false)
	if denied != nil || err != nil {
		t.Fatalf("probe = %v, %v, want success", denied, err)
	}
	if len(links) != 2 {
		t.Fatalf("probe created %v, want one link per kind", links)
	}
	for _, name := range []string{"probe-file-target", "probe-directory-target"} {
		if _, err := os.Stat(filepath.Join(scratch, name)); err != nil {
			t.Errorf("probe target is missing: %v", err)
		}
	}
}

func TestProbeSymlinkCreationSkipsOnlyOnPrivilegeDenial(t *testing.T) {
	t.Parallel()
	wrapped := &os.LinkError{Op: "symlink", Old: "a", New: "b", Err: errFakePrivilegeDenied}
	denied, err := probeSymlinkCreation(t.TempDir(), func(string, string) error { return wrapped }, isFakePrivilegeDenied, true)
	if err != nil || !errors.Is(denied, errFakePrivilegeDenied) || !strings.Contains(denied.Error(), "directory link") {
		t.Fatalf("probe = %v, %v, want a typed privilege denial for the directory kind", denied, err)
	}
}

func TestProbeSymlinkCreationFailsOnOtherErrors(t *testing.T) {
	t.Parallel()
	other := errors.New("the volume does not support reparse points")
	denied, err := probeSymlinkCreation(t.TempDir(), func(string, string) error { return other }, isFakePrivilegeDenied, false)
	if denied != nil || !errors.Is(err, other) || !strings.Contains(err.Error(), "file link") {
		t.Fatalf("probe = %v, %v, want a failure that names the kind", denied, err)
	}
}

func TestLinkApplyFailureNamesLinkAndTarget(t *testing.T) {
	t.Parallel()
	if err := linkApplyFailure([]byte("warning only\r\n"), "nested\\new\\link", "../../target.txt"); err != nil {
		t.Fatalf("output without a marker = %v, want nil", err)
	}
	out := []byte("SANDRUN-LINK-FAILED nested\\new\\link\r\n")
	err := linkApplyFailure(out, "nested/new/link", "../../target.txt")
	if err == nil {
		t.Fatal("a failure marker should fail the fixture")
	}
	for _, want := range []string{"nested/new/link", "../../target.txt", "SANDRUN-LINK-FAILED"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}
