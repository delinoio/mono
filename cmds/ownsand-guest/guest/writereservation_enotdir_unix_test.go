// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// An acquisition intent in the workspace beside the destination loses its
// workspace when the destination directory becomes a regular file. Every
// lookup below that file fails with ENOTDIR, which is verified absence: the
// restart retires the intent and the regular file keeps its bytes.
func TestWriteRecoveryRetiresAcquisitionIntentBelowRegularFile(t *testing.T) { //nolint:paralleltest // Replaces the volume check and the reservation metadata lookup.
	h := newHarness(t, nil)
	dir := filepath.Join(t.TempDir(), "d")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	req := newInterruptedWrite(t, h)
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	req.Path = target
	originalLink, originalIdentity := stageLink, reservationIdentityOfFile
	defer func() { stageLink, reservationIdentityOfFile = originalLink, originalIdentity }()
	primary := h.srv.writes.reservationDir
	stageLink = func(seed string, pinned *os.File, staging string) error {
		if filepath.Dir(filepath.Dir(seed)) == primary {
			return writeVolumeMismatch
		}
		return originalLink(seed, pinned, staging)
	}
	stop := errors.New("simulated helper exit")
	var intent writeRecord
	calls := 0
	reservationIdentityOfFile = func(f *os.File) (fileIdentity, error) {
		calls++
		if calls == 1 {
			return originalIdentity(f)
		}
		var err error
		intent, err = readWriteRecord(h.srv.writes.recordPath(req.GetWriteId()))
		if err != nil {
			t.Fatal(err)
		}
		panic(stop)
	}
	func() {
		defer func() {
			if got := recover(); got != stop {
				t.Fatalf("expected interruption, got %v", got)
			}
		}()
		_, _ = h.srv.writes.apply(req)
	}()
	stageLink, reservationIdentityOfFile = originalLink, originalIdentity
	if intent.Reservation == nil || !intent.Reservation.Acquiring ||
		filepath.Dir(filepath.Dir(intent.Reservation.Dir)) != dir {
		t.Fatalf("want an acquisition intent in the workspace beside the destination: %+v", intent)
	}

	replaceDirWithFile(t, dir, "regular")
	h = restart(t, h, nil)
	if len(recordFiles(t, h)) != 0 {
		t.Fatalf("the intent below a regular file was kept: %v", recordFiles(t, h))
	}
	assertRegularFile(t, dir, "regular")
}
