// SPDX-License-Identifier: Apache-2.0
import type { QueryClient } from "@tanstack/react-query";
import { useSyncExternalStore } from "react";

/**
 * The dev sessions whose pause or resume request has no answer yet. The store
 * belongs to a query client, not to the Dev Sessions page, so the guard
 * survives leaving the route and returning while the request is still pending.
 */
interface PendingPauseStore {
  snapshot: ReadonlySet<string>;
  listeners: Set<() => void>;
}

const stores = new WeakMap<QueryClient, PendingPauseStore>();

function storeOf(queryClient: QueryClient): PendingPauseStore {
  let store = stores.get(queryClient);
  if (store === undefined) {
    store = { snapshot: new Set(), listeners: new Set() };
    stores.set(queryClient, store);
  }
  return store;
}

/** Identifies one dev session of one organization. */
export function pendingPauseKey(
  organizationId: string,
  devSessionId: string,
): string {
  return `${organizationId}:${devSessionId}`;
}

function replaceSnapshot(
  store: PendingPauseStore,
  change: (ids: Set<string>) => void,
) {
  const next = new Set(store.snapshot);
  change(next);
  store.snapshot = next;
  for (const listener of store.listeners) listener();
}

/**
 * Marks a dev session as pending. It returns false when its request is already
 * pending. The check reads the store, not rendered state, so two clicks before
 * a re-render cannot both pass.
 */
export function beginPendingPause(
  queryClient: QueryClient,
  key: string,
): boolean {
  const store = storeOf(queryClient);
  if (store.snapshot.has(key)) return false;
  replaceSnapshot(store, (ids) => ids.add(key));
  return true;
}

/** Releases the guard of a dev session after its request has been settled. */
export function endPendingPause(queryClient: QueryClient, key: string): void {
  const store = storeOf(queryClient);
  if (!store.snapshot.has(key)) return;
  replaceSnapshot(store, (ids) => ids.delete(key));
}

/** Subscribes a component to the pending dev sessions of a query client. */
export function usePendingPauses(
  queryClient: QueryClient,
): ReadonlySet<string> {
  const store = storeOf(queryClient);
  return useSyncExternalStore(
    (listener) => {
      store.listeners.add(listener);
      return () => {
        store.listeners.delete(listener);
      };
    },
    () => store.snapshot,
  );
}
