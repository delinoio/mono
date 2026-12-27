// SPDX-License-Identifier: Apache-2.0
import {
  createContext,
  type ReactNode,
  useContext,
  useEffect,
  useState,
} from "react";
import { uuidV7 } from "./api.ts";
import { useAuth } from "./auth.tsx";

/**
 * The `client_message_id` values of the permission answers that no reply
 * confirmed yet. The API returns the first result for a repeated ID and
 * rejects a new ID once an answer was accepted, so a retry of the same choice
 * must reuse the ID even when the user left the chat in between. The store
 * therefore lives above the routes, not in the chat page.
 */
export class AnswerRetryStore {
  private readonly ids = new Map<string, string>();

  private static key(
    organizationId: string,
    sessionId: string,
    permissionRequestId: string,
    optionId: string,
  ): string {
    return JSON.stringify([
      organizationId,
      sessionId,
      permissionRequestId,
      optionId,
    ]);
  }

  /** The ID to send for this choice; the first call for a choice stores it. */
  idFor(
    organizationId: string,
    sessionId: string,
    permissionRequestId: string,
    optionId: string,
  ): string {
    const key = AnswerRetryStore.key(
      organizationId,
      sessionId,
      permissionRequestId,
      optionId,
    );
    const id = this.ids.get(key) ?? uuidV7();
    this.ids.set(key, id);
    return id;
  }

  /** Forgets the ID of a choice that a reply confirmed. */
  confirm(
    organizationId: string,
    sessionId: string,
    permissionRequestId: string,
    optionId: string,
  ): void {
    this.ids.delete(
      AnswerRetryStore.key(
        organizationId,
        sessionId,
        permissionRequestId,
        optionId,
      ),
    );
  }

  /**
   * Forgets the IDs of the session's requests that are no longer pending in
   * its fully loaded transcript, so a settled request keeps no stale ID.
   */
  retainPending(
    organizationId: string,
    sessionId: string,
    pendingPermissionIds: readonly string[],
  ): void {
    const pending = new Set(pendingPermissionIds);
    for (const key of [...this.ids.keys()]) {
      const [org, session, requestId] = JSON.parse(key) as string[];
      if (org === organizationId && session === sessionId) {
        if (!pending.has(requestId)) this.ids.delete(key);
      }
    }
  }

  /** Forgets every ID, for example when the user signs out. */
  clear(): void {
    this.ids.clear();
  }
}

const AnswerRetryContext = createContext<AnswerRetryStore | undefined>(
  undefined,
);

/**
 * Keeps one store for the lifetime of the console. The IDs belong to the
 * signed-in user, so signing out drops them.
 */
export function AnswerRetryProvider({ children }: { children: ReactNode }) {
  const [store] = useState(() => new AnswerRetryStore());
  const { isAuthenticated } = useAuth();
  useEffect(() => {
    if (!isAuthenticated) store.clear();
  }, [store, isAuthenticated]);
  return (
    <AnswerRetryContext.Provider value={store}>
      {children}
    </AnswerRetryContext.Provider>
  );
}

export function useAnswerRetryStore(): AnswerRetryStore {
  const store = useContext(AnswerRetryContext);
  if (store === undefined) {
    throw new Error("useAnswerRetryStore needs an AnswerRetryProvider");
  }
  return store;
}
