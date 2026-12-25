// SPDX-License-Identifier: Apache-2.0

package keys

// Disclosed records the person who received the token of a key version. Call it
// in the transaction that creates the version.
func (s *State) Disclosed(keyID, versionID, person string) {
	k := s.Keys[keyID]
	if k == nil {
		return
	}
	for i := range k.Versions {
		if k.Versions[i].ID == versionID {
			k.Versions[i].Holder = person
		}
	}
}
