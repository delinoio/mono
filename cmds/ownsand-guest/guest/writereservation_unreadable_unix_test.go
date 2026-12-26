// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// interruptBeforeReservationIdentity stops creation after the reservation
// directory exists and while the intent is still an acquisition.
func interruptBeforeReservationIdentity(t *testing.T, h *harness, write func()) writeRecord {
	t.Helper()
	original := reservationIdentityOfFile
	defer func() { reservationIdentityOfFile = original }()
	stop := errors.New("simulated helper exit")
	var intent writeRecord
	reservationIdentityOfFile = func(*os.File) (fileIdentity, error) {
		panic(stop)
	}
	func() {
		defer func() {
			if got := recover(); got != stop {
				t.Fatalf("expected to interrupt the reservation, got %v", got)
			}
		}()
		write()
	}()
	records := recordFiles(t, h)
	if len(records) != 1 {
		t.Fatalf("write records = %v", records)
	}
	intent, err := readWriteRecord(filepath.Join(h.srv.writes.dir, records[0]))
	if err != nil {
		t.Fatal(err)
	}
	if intent.Reservation == nil || !intent.Reservation.Acquiring || !exists(t, intent.Reservation.Dir) {
		t.Fatalf("want a durable intent for the new reservation: %+v", intent)
	}
	return intent
}

// A helper that stops between the creation of a reservation directory and its
// mode repair leaves the permissions that the umask allowed, 0300 under a 0400
// umask. A helper without the privilege to read it must still recover it.
func TestWriteRecoveryOfUnreadableReservation(t *testing.T) { //nolint:paralleltest // Replaces the reservation metadata lookup.
	for _, tc := range []struct {
		name     string
		occupied bool
	}{
		{name: "empty"},
		{name: "unrelated content", occupied: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, nil)
			req := newInterruptedWrite(t, h)
			intent := interruptBeforeReservationIdentity(t, h, func() {
				_, _ = h.srv.writes.apply(req)
			})
			dir := intent.Reservation.Dir
			unrelated := filepath.Join(dir, "unrelated")
			if tc.occupied {
				if err := os.WriteFile(unrelated, []byte("keep"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Chmod(dir, 0o300); err != nil {
				t.Fatal(err)
			}
			// Restore access so that the temporary directory can be removed.
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

			h = restart(t, h, nil)
			if names := recordFiles(t, h); len(names) != 0 {
				t.Fatalf("write records after recovery = %v", names)
			}
			if exists(t, dir) != tc.occupied {
				t.Fatalf("reservation exists = %v, want %v", !tc.occupied, tc.occupied)
			}
			if tc.occupied {
				info, err := os.Stat(dir)
				if err != nil || info.Mode().Perm() != 0o300 {
					t.Fatalf("preserved reservation mode = %v, %v", info, err)
				}
				if got, err := os.ReadFile(unrelated); err != nil || string(got) != "keep" {
					t.Fatalf("unrelated content = %q, %v", got, err)
				}
			}
			if got, err := os.ReadFile(req.GetPath()); err != nil || string(got) != "old" {
				t.Fatalf("destination = %q, %v", got, err)
			}
			if _, errd := h.write(req); errd != nil {
				t.Fatal(errd)
			}
		})
	}
}
