// SPDX-License-Identifier: Apache-2.0
import {
  createContext,
  type ReactNode,
  useContext,
  useEffect,
  useState,
} from "react";
import { useAuth } from "./auth.tsx";
import type { SessionSnapshot } from "./session-transcript.ts";

/**
 * The attempt identity of a message text that no send reply confirmed yet.
 * The API stores a message before the resume that can fail, so a retry of the
 * same text repeats its `client_message_id` and the API deduplicates the
 * stored message. The store lives above the routes, so leaving and reopening
 * the chat keeps the ID until a send of that text succeeds.
 */
export interface MessageSendAttempt {
  readonly clientMessageId: string;
  readonly since: SessionSnapshot;
  readonly submittedSequence: bigint;
  readonly submittedRevision: number;
  /** Identifies the composer visit that submitted the attempt. */
  readonly submittedVisit: symbol;
}

export class MessageRetryStore {
  private readonly attempts = new Map<string, MessageSendAttempt>();

  private static key(
    organizationId: string,
    sessionId: string,
    message: string,
  ): string {
    return JSON.stringify([organizationId, sessionId, message]);
  }

  get(
    organizationId: string,
    sessionId: string,
    message: string,
  ): MessageSendAttempt | undefined {
    return this.attempts.get(
      MessageRetryStore.key(organizationId, sessionId, message),
    );
  }

  set(
    organizationId: string,
    sessionId: string,
    message: string,
    attempt: MessageSendAttempt,
  ): void {
    this.attempts.set(
      MessageRetryStore.key(organizationId, sessionId, message),
      attempt,
    );
  }

  delete(organizationId: string, sessionId: string, message: string): void {
    this.attempts.delete(
      MessageRetryStore.key(organizationId, sessionId, message),
    );
  }

  /** Forgets every ID, for example when the user signs out. */
  clear(): void {
    this.attempts.clear();
  }
}

const MessageRetryContext = createContext<MessageRetryStore | undefined>(
  undefined,
);

/**
 * Keeps one store for the lifetime of the console. The IDs belong to the
 * signed-in user, so signing out drops them.
 */
export function MessageRetryProvider({ children }: { children: ReactNode }) {
  const [store] = useState(() => new MessageRetryStore());
  const { isAuthenticated } = useAuth();
  useEffect(() => {
    if (!isAuthenticated) store.clear();
  }, [store, isAuthenticated]);
  return (
    <MessageRetryContext.Provider value={store}>
      {children}
    </MessageRetryContext.Provider>
  );
}

export function useMessageRetryStore(): MessageRetryStore {
  const store = useContext(MessageRetryContext);
  if (store === undefined) {
    throw new Error("useMessageRetryStore needs a MessageRetryProvider");
  }
  return store;
}
