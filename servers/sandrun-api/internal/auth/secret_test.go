// SPDX-License-Identifier: FSL-1.1-ALv2

package auth

import (
	"strings"
	"testing"
)

func TestSecrets(t *testing.T) {
	t.Parallel()
	for _, kind := range []SecretKind{SecretAPIKey, SecretInvitation} {
		s, err := NewSecret(kind)
		if err != nil {
			t.Fatal(err)
		}
		prefix := kind.Prefix()
		if !strings.HasPrefix(s.Value, prefix) || len(s.Value) != len(prefix)+43 {
			t.Fatalf("%v: shape of %d bytes", kind, len(s.Value))
		}
		if strings.ContainsAny(s.Value[len(prefix):], "+/=") {
			t.Fatalf("%v: not unpadded base64url", kind)
		}
		if ClassifySecret(s.Value) != kind || !WellFormed(kind, s.Value) {
			t.Fatalf("%v: not recognized", kind)
		}
		if !HashEqual(s.Hash, HashSecret(s.Value)) || len(s.Hash) != 32 {
			t.Fatalf("%v: hash mismatch", kind)
		}
		if s.DisplayPrefix != s.Value[:len(prefix)+4] || DisplayPrefix(kind, s.Value) != s.DisplayPrefix {
			t.Fatalf("%v: display prefix %q", kind, s.DisplayPrefix)
		}
		// The two secrets of one kind differ.
		other, _ := NewSecret(kind)
		if other.Value == s.Value || HashEqual(other.Hash, s.Hash) {
			t.Fatalf("%v: repeated secret", kind)
		}
	}
	if ClassifySecret("eyJhbGciOi") != SecretUnknown {
		t.Fatal("a JWT is not a SandRun secret")
	}
	if ClassifySecret("sandrun_bad") != SecretAPIKey || ClassifySecret("sri_bad") != SecretInvitation {
		t.Fatal("a malformed value is classified by its prefix")
	}
	good, _ := NewSecret(SecretAPIKey)
	for _, bad := range []string{
		"sandrun_short",
		"sandrun_" + strings.Repeat("=", 43),
		"sandrun_" + strings.Repeat("A", 44),
		// The last character of 32 bytes in base64url carries 4 zero bits;
		// a value with other bits there is not a canonical encoding.
		"sandrun_" + strings.Repeat("A", 42) + "B",
		good.Value[:len(good.Value)-1] + "+",
		// The next two have the length of a valid API key, so that only
		// the prefix check can reject them.
		"sri_" + good.Value[len("sri_"):],
		"SANDRUN_" + good.Value[len("sandrun_"):],
	} {
		if WellFormed(SecretAPIKey, bad) {
			t.Errorf("WellFormed(%q) = true", bad)
		}
	}
	// The base64 decoder skips CR and LF, so a damaged value of the right
	// length can decode without an error to fewer than 32 bytes. All "A"
	// keeps the unused bits of the shorter value zero, which Strict accepts.
	for _, kind := range []SecretKind{SecretAPIKey, SecretInvitation} {
		canonical := kind.Prefix() + strings.Repeat("A", 43)
		if !WellFormed(kind, canonical) {
			t.Errorf("WellFormed(%q) = false", canonical)
		}
		for _, random := range []string{
			strings.Repeat("A", 42) + "\r",
			strings.Repeat("A", 42) + "\n",
			"\n" + strings.Repeat("A", 42),
			strings.Repeat("A", 20) + "\r" + strings.Repeat("A", 22),
			strings.Repeat("A", 20) + "\n" + strings.Repeat("A", 22),
			strings.Repeat("A", 20) + "\r\n\n" + strings.Repeat("A", 20),
			strings.Repeat("A", 43) + "\n",
		} {
			if bad := kind.Prefix() + random; WellFormed(kind, bad) {
				t.Errorf("WellFormed(%q) = true", bad)
			}
		}
	}
	if WellFormed(SecretUnknown, good.Value) {
		t.Fatal("unknown kind accepted")
	}
	if HashEqual([]byte{1}, []byte{1, 2}) {
		t.Fatal("hashes of different lengths are equal")
	}
}
