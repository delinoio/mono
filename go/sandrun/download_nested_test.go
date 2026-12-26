// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"testing/synctest"
)

// TestReplacePathSerializesNestedDestinations checks that a publication to a
// destination below another one cannot lose its backup when the containing
// destination is replaced, and that an independent sibling still publishes
// while the descendant is paused.
func TestReplacePathSerializesNestedDestinations(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	ancestor := filepath.Join(root, "tree")
	descendant := filepath.Join(ancestor, "inner", "file.txt")
	sibling := filepath.Join(root, "sibling.txt")
	stagedDescendant := filepath.Join(root, "staged-descendant")
	stagedAncestor := filepath.Join(root, "staged-ancestor")
	stagedSibling := filepath.Join(root, "staged-sibling")
	if err := os.MkdirAll(filepath.Dir(descendant), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(stagedAncestor, 0o755); err != nil {
		t.Fatal(err)
	}
	for path, value := range map[string]string{
		descendant:       "old",
		stagedDescendant: "new",
		filepath.Join(stagedAncestor, "other.txt"): "ancestor",
		stagedSibling: "sibling",
	} {
		if err := os.WriteFile(path, []byte(value), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	synctest.Test(t, func(t *testing.T) {
		paused := make(chan struct{})
		resume := make(chan struct{})
		descendantDone := make(chan error, 1)
		ancestorDone := make(chan error, 1)
		siblingDone := make(chan error, 1)
		publishErr := errors.New("publication failed")
		go func() {
			_, err := replacePath(t.Context(), stagedDescendant, descendant, func(from, to string) error {
				if from == stagedDescendant {
					close(paused)
					<-resume
					return publishErr
				}
				return os.Rename(from, to)
			})
			descendantDone <- err
		}()
		select {
		case <-paused:
		case err := <-descendantDone:
			t.Fatalf("descendant publication did not reach the rename barrier: %v", err)
		}
		go func() {
			_, err := replacePath(t.Context(), stagedAncestor, ancestor, func(from, to string) error {
				// The first rename moves the old ancestor tree aside, so the
				// descendant's failed publication must already be restored.
				if from == ancestor {
					if got, err := os.ReadFile(descendant); err != nil || string(got) != "old" {
						t.Errorf("descendant when the ancestor starts publishing = %q, %v, want the original bytes", got, err)
					}
				}
				return os.Rename(from, to)
			})
			ancestorDone <- err
		}()
		go func() {
			_, err := replacePath(t.Context(), stagedSibling, sibling, os.Rename)
			siblingDone <- err
		}()
		synctest.Wait()
		if len(ancestorDone) != 0 {
			t.Error("the containing destination published while a descendant held a backup")
		}
		if len(siblingDone) == 0 {
			t.Error("an independent sibling waited for the descendant publication")
		}

		close(resume)
		synctest.Wait()
		descendantErr, ancestorErr := <-descendantDone, <-ancestorDone
		if !errors.Is(descendantErr, publishErr) {
			t.Errorf("descendant error = %v, want the publication failure", descendantErr)
		}
		// A nil error is already reported above and has no message to inspect.
		if descendantErr != nil {
			if match := regexp.MustCompile(`backup at "([^"]+)"`).FindStringSubmatch(descendantErr.Error()); match != nil {
				if _, err := os.Lstat(match[1]); err != nil {
					t.Errorf("reported backup path is missing: %v", err)
				}
			}
		}
		if ancestorErr != nil {
			t.Errorf("ancestor error = %v", ancestorErr)
		}
		if err := <-siblingDone; err != nil {
			t.Errorf("sibling error = %v", err)
		}
	})
	if got, err := os.ReadFile(filepath.Join(ancestor, "other.txt")); err != nil || string(got) != "ancestor" {
		t.Errorf("ancestor content = %q, %v", got, err)
	}
}
