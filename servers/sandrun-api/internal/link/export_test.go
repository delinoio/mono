// SPDX-License-Identifier: FSL-1.1-ALv2

package link

import (
	"context"

	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
)

func (l *Links) CachedClientForTest(orgID string) ownsandclient.Client {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.clients[orgID].client
}

// CachedRevisionForTest returns the credential revision of the cached client.
func (l *Links) CachedRevisionForTest(orgID string) (string, bool) {
	c, ok := l.cachedEntry(orgID)
	return c.revision, ok
}

// EvictObservedForTest runs the eviction that follows a missing link row, for
// a caller that observed the client cached at revision.
func (l *Links) EvictObservedForTest(orgID, revision string) {
	l.evictObserved(orgID, cachedClient{revision: revision}, true)
}

// ReconcileUncertainRemovalForTest runs the reconciliation that follows a
// failed final removal transaction.
func (l *Links) ReconcileUncertainRemovalForTest(ctx context.Context, orgID string) {
	l.reconcileUncertainRemoval(ctx, orgID)
}
