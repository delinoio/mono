// SPDX-License-Identifier: Apache-2.0

package catalog

// Offers reports whether a provider is known to list a model. Its own index
// decides. Without one, the models.dev data or a manual entry is sufficient.
// It reads only stored models, so a caller must adopt the models that it needs.
func (s *State) Offers(workspace, provider, id string) bool {
	inv := s.Workspaces[workspace][provider]
	if inv == nil {
		return false
	}
	m, ok := inv.Models[id]
	return ok && (m.Fields["ID"].Source != Manual || inv.Status.LastSuccess.IsZero())
}
