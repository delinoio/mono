// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"os/exec"
	"testing"

	"golang.org/x/sys/unix"
)

func TestVerifyWriteReservationACL(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	if output, err := exec.Command("/bin/chmod", "-N", dir).CombinedOutput(); err != nil {
		t.Fatalf("remove ACL: %v: %s", err, output)
	}
	if err := verifyWriteReservationACL(fd); err != nil {
		t.Fatalf("reservation without ACL: %v", err)
	}
	if output, err := exec.Command("/bin/chmod", "+a", "everyone allow add_file,delete_child", dir).CombinedOutput(); err != nil {
		t.Fatalf("add ACL: %v: %s", err, output)
	}
	if err := verifyWriteReservationACL(fd); !errors.Is(err, errUnverifiedStaging) {
		t.Fatalf("reservation with ACL: got %v, want unverified identity", err)
	}
}
