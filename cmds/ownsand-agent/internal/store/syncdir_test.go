// SPDX-License-Identifier: FSL-1.1-ALv2

package store

import (
	"os"
	"runtime"
	"testing"
)

func pendingIdentity() *Identity {
	return &Identity{PrivateKeySeed: []byte("0123456789abcdef0123456789abcdef")}
}

// The file keeps its format and mode.
func TestSaveIdentityDurableKeepsFormat(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := pendingIdentity()
	if err := s.SaveIdentity(id); err != nil {
		t.Fatal(err)
	}
	plain, err := os.ReadFile(s.Path(IdentityFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveIdentityDurable(id); err != nil {
		t.Fatal(err)
	}
	durable, err := os.ReadFile(s.Path(IdentityFile))
	if err != nil {
		t.Fatal(err)
	}
	if string(plain) != string(durable) {
		t.Fatalf("durable file differs from SaveIdentity output:\n%s\nvs\n%s", durable, plain)
	}
}

// The durable identity file matches a fixed literal, so a changed JSON tag or
// encoding fails even when both writers change together, and it keeps mode
// 0600 because it holds the device private key seed.
func TestSaveIdentityDurableWritesGoldenFileWithPrivateMode(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	const wantPending = "{\n" +
		"  \"device_id\": \"\",\n" +
		"  \"organization_id\": \"\",\n" +
		"  \"private_key_seed\": \"MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=\"\n" +
		"}\n"
	enrolled := pendingIdentity()
	enrolled.DeviceID = "device-1"
	enrolled.OrganizationID = "organization-1"
	const wantEnrolled = "{\n" +
		"  \"device_id\": \"device-1\",\n" +
		"  \"organization_id\": \"organization-1\",\n" +
		"  \"private_key_seed\": \"MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=\"\n" +
		"}\n"

	cases := []struct {
		name string
		id   *Identity
		want string
	}{
		{name: "pending", id: pendingIdentity(), want: wantPending},
		{name: "enrolled", id: enrolled, want: wantEnrolled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err := s.SaveIdentityDurable(tc.id); err != nil {
				t.Fatal(err)
			}
			path := s.Path(IdentityFile)
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("identity file = %q, want %q", got, tc.want)
			}
			// Windows has no POSIX permission bits to assert.
			if runtime.GOOS == "windows" {
				return
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if mode := info.Mode().Perm(); mode != 0o600 {
				t.Fatalf("identity file mode = %o, want 600", mode)
			}
		})
	}
}
