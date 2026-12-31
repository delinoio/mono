// SPDX-License-Identifier: FSL-1.1-ALv2

package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/delinoio/mono/internal/fsutil"
)

// linkedCaseVariant adds Agent.json as a second directory entry of the
// confirmed record. Only a case-sensitive volume can hold both names.
func linkedCaseVariant(t *testing.T, dir string) string {
	t.Helper()
	variant := filepath.Join(dir, "Agent.json")
	if err := os.Link(filepath.Join(dir, AgentFile), variant); err != nil {
		if errors.Is(err, os.ErrExist) {
			t.Skip("the volume ignores case")
		}
		t.Fatal(err)
	}
	return variant
}

// A case-variant hard link to the record is a separate entry, so the final
// deletion removes it. Otherwise it survives the deletion of agent.json and no
// later start finds it.
func TestFinishRemovalDeletesCaseVariantHardLinkOfRecord(t *testing.T) {
	t.Parallel()
	st, dir := confirmedRemovalFixture(t)
	linkedCaseVariant(t, dir)

	finished, err := st.FinishConfirmedRemoval(context.Background())
	if err != nil || !finished {
		t.Fatalf("FinishConfirmedRemoval = %v, %v; want a finished removal", finished, err)
	}
	requireOnlyEnrollmentLock(t, dir)
}

// The linked variant goes with the other entries, while a failed deletion of
// another entry keeps the record under its exact name for the retry.
func TestFinishRemovalKeepsRecordBesideCaseVariantHardLinkWhenAnotherEntryFails(t *testing.T) { //nolint:paralleltest // Not parallel: replaces store.removeAll.
	st, dir := confirmedRemovalFixture(t)
	variant := linkedCaseVariant(t, dir)
	identityPath := filepath.Join(dir, IdentityFile)
	restore := SetRemoveAllForTest(func(path string) error {
		if path == identityPath {
			return errors.New("identity is stuck")
		}
		return fsutil.RemoveAll(path)
	})
	t.Cleanup(restore)

	finished, err := st.FinishConfirmedRemoval(context.Background())
	if err == nil || finished {
		t.Fatalf("FinishConfirmedRemoval = %v, %v; want the identity deletion error", finished, err)
	}
	if _, err := os.Lstat(variant); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the linked variant after the failed cleanup: %v", err)
	}
	if !st.ConfirmedRemoval() {
		t.Fatal("the confirmed record is not readable after the failed cleanup")
	}

	restore()
	finished, err = st.FinishConfirmedRemoval(context.Background())
	if err != nil || !finished {
		t.Fatalf("retry = %v, %v; want a finished removal", finished, err)
	}
	requireOnlyEnrollmentLock(t, dir)
}
