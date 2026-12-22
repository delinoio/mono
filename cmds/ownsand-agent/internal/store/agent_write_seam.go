// SPDX-License-Identifier: FSL-1.1-ALv2

package store

// SetAgentWriteHookForTest installs a hook that Store.UpdateAgent calls with
// the encoded agent.json content just before it writes the file atomically.
// A test uses it to count the writes and to read what each write would save.
// When the hook returns an error, UpdateAgent returns that error and writes
// nothing, which keeps the previous file. The hook is per Store, so a test of
// another Store is not affected. It returns the function that removes the
// hook. A hook must not call methods of the same Store. Production code never
// calls it.
func (s *Store) SetAgentWriteHookForTest(fn func(data []byte) error) (restore func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agentWriteHook = fn
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.agentWriteHook = nil
	}
}
