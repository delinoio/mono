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
  /**
   * The option of each request whose answer a reply confirmed, while the
   * transcript still shows the request as pending. The API accepts one answer
   * per request, so the console offers no further choice for these requests.
   */
  private readonly accepted = new Map<string, string>();
  /**
   * The option of each request with an answer call that has not settled yet.
   * Across chat visits the console keeps these requests locked, so another
   * visit cannot send a conflicting answer for the same request.
   */
  private readonly pending = new Map<string, string>();
  private readonly listeners = new Set<() => void>();
  private version = 0;

  /** Subscribes to changes of the accepted answers, for `useSyncExternalStore`. */
  readonly subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  /** Changes whenever the accepted answers change. */
  readonly getVersion = (): number => this.version;

  private notify(): void {
    this.version += 1;
    for (const listener of [...this.listeners]) listener();
  }

  private static requestKey(
    organizationId: string,
    sessionId: string,
    permissionRequestId: string,
  ): string {
    return JSON.stringify([organizationId, sessionId, permissionRequestId]);
  }

  /** The option whose answer the API accepted for this request, if any. */
  acceptedOption(
    organizationId: string,
    sessionId: string,
    permissionRequestId: string,
  ): string | undefined {
    return this.accepted.get(
      AnswerRetryStore.requestKey(
        organizationId,
        sessionId,
        permissionRequestId,
      ),
    );
  }

  /** The option of the answer that is still outstanding for this request. */
  pendingOption(
    organizationId: string,
    sessionId: string,
    permissionRequestId: string,
  ): string | undefined {
    return this.pending.get(
      AnswerRetryStore.requestKey(
        organizationId,
        sessionId,
        permissionRequestId,
      ),
    );
  }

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

  /**
   * Records the start of an answer call. It returns false when this request
   * already has an outstanding answer, so only one answer is sent at a time.
   */
  beginAnswer(
    organizationId: string,
    sessionId: string,
    permissionRequestId: string,
    optionId: string,
  ): boolean {
    const key = AnswerRetryStore.requestKey(
      organizationId,
      sessionId,
      permissionRequestId,
    );
    if (this.pending.has(key)) return false;
    this.pending.set(key, optionId);
    this.notify();
    return true;
  }

  /** Records that the outstanding answer call of this request settled. */
  endAnswer(
    organizationId: string,
    sessionId: string,
    permissionRequestId: string,
  ): void {
    const key = AnswerRetryStore.requestKey(
      organizationId,
      sessionId,
      permissionRequestId,
    );
    if (this.pending.delete(key)) this.notify();
  }

  /**
   * Forgets the ID of a choice that a reply confirmed, and records that the
   * request holds an accepted answer.
   */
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
    this.accepted.set(
      AnswerRetryStore.requestKey(
        organizationId,
        sessionId,
        permissionRequestId,
      ),
      optionId,
    );
    this.notify();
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
    let changed = false;
    for (const key of [...this.accepted.keys()]) {
      const [org, session, requestId] = JSON.parse(key) as string[];
      if (org === organizationId && session === sessionId) {
        if (!pending.has(requestId)) {
          this.accepted.delete(key);
          changed = true;
        }
      }
    }
    if (changed) this.notify();
  }

  /** Forgets every ID, for example when the user signs out. */
  clear(): void {
    this.ids.clear();
    if (this.pending.size > 0 || this.accepted.size > 0) {
      this.pending.clear();
      this.accepted.clear();
      this.notify();
    }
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
