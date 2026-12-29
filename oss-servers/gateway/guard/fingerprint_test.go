// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"testing"
)

func TestPolicyFingerprintDistinguishesGuardInputs(t *testing.T) {
	t.Parallel()
	first := Rule{ID: "one", Pattern: "abc", Action: Mask}
	second := Rule{ID: "two", Pattern: "cba", Action: Block}
	inputs := [][]Policy{
		{{Rules: []Rule{first, second}}},
		{{Rules: []Rule{second, first}}},
		{{Rules: []Rule{first}}, {Rules: []Rule{second}}},
		{{AllowNames: []string{}}},
		{{}},
		{{AllowNames: []string{"ab", "c"}}},
		{{AllowNames: []string{"a", "bc"}}},
		{{DenyNames: []string{"ab", "c"}}},
	}
	seen := map[[sha256.Size]byte]bool{}
	for i, policies := range inputs {
		digest, err := PolicyFingerprint(t.Context(), policies)
		if err != nil || seen[digest] {
			t.Fatalf("policy %d produced a duplicate fingerprint or error %v", i, err)
		}
		seen[digest] = true
		cloned, err := copyPolicies(t.Context(), policies)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := PolicyFingerprint(t.Context(), cloned); err != nil || got != digest {
			t.Errorf("policy %d fingerprint changed after copying, error %v", i, err)
		}
	}
}

func TestPolicyFingerprintChecksCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stop := &cancelAfterChecks{Context: ctx, cancel: cancel, remaining: 16}
	policies := []Policy{{AllowNames: slices.Repeat([]string{"fixture"}, 65536)}}
	if err := policies[0].Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := PolicyFingerprint(stop, policies); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled fingerprint returned %v", err)
	}
}
