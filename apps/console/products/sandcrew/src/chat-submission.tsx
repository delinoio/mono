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
import type { SessionSnapshot } from "./session-transcript.ts";

export interface FailedMessage {
  readonly text: string;
  readonly error: unknown;
}

/** One SendMessage submission, from the composer that starts it or a retry. */
export interface ComposerSend {
  readonly message: string;
  readonly clientMessageId: string;
  readonly since: SessionSnapshot;
  readonly fromDraft: boolean;
  readonly submittedRevision: number;
}

/** One RestartSessionFromTranscript submission. */
export interface RestartSubmission {
  readonly message: string;
  readonly clientRequestId: string;
}

interface ComposerState {
  text: string;
  revision: number;
  pending: ComposerSend | undefined;
  error: unknown;
  failedMessages: readonly FailedMessage[];
  unconfirmed: Map<string, { clientMessageId: string; since: SessionSnapshot }>;
}

interface RestartState {
  initialized: boolean;
  text: string;
  pending: RestartSubmission | undefined;
  error: unknown;
  incomplete: boolean;
  requestIds: Map<string, string>;
}

interface SessionState {
  composer: ComposerState;
  restart: RestartState;
}

const EMPTY_FAILED_MESSAGES: readonly FailedMessage[] = [];

function emptyComposer(): ComposerState {
  return {
    text: "",
    revision: 0,
    pending: undefined,
    error: undefined,
    failedMessages: EMPTY_FAILED_MESSAGES,
    unconfirmed: new Map(),
  };
}

function emptyRestart(): RestartState {
  return {
    initialized: false,
    text: "",
    pending: undefined,
    error: undefined,
    incomplete: false,
    requestIds: new Map(),
  };
}

function emptySession(): SessionState {
  return { composer: emptyComposer(), restart: emptyRestart() };
}

/**
 * The unsent draft and send recovery of each SandCrew chat, plus the first
 * message recovery of each ended chat restart, keyed by organization and
 * session. A send or restart can settle after its chat visit unmounted, so the
 * store lives above the routes, not in the chat page. It is kept in memory
 * only, never in browser storage, because it holds the text of a prompt.
 */
export class ChatSubmissionStore {
  private readonly sessions = new Map<string, SessionState>();
  private readonly listeners = new Set<() => void>();
  private version = 0;

  /** Subscribes to changes of the stored chat state, for `useSyncExternalStore`. */
  readonly subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  /** Changes whenever any stored chat state changes. */
  readonly getVersion = (): number => this.version;

  private notify(): void {
    this.version += 1;
    for (const listener of [...this.listeners]) listener();
  }

  private static key(organizationId: string, sessionId: string): string {
    return JSON.stringify([organizationId, sessionId]);
  }

  private read(
    organizationId: string,
    sessionId: string,
  ): SessionState | undefined {
    return this.sessions.get(
      ChatSubmissionStore.key(organizationId, sessionId),
    );
  }

  private entry(organizationId: string, sessionId: string): SessionState {
    const key = ChatSubmissionStore.key(organizationId, sessionId);
    let state = this.sessions.get(key);
    if (state === undefined) {
      state = emptySession();
      this.sessions.set(key, state);
    }
    return state;
  }

  composerText(organizationId: string, sessionId: string): string {
    return this.read(organizationId, sessionId)?.composer.text ?? "";
  }

  composerPending(
    organizationId: string,
    sessionId: string,
  ): ComposerSend | undefined {
    return this.read(organizationId, sessionId)?.composer.pending;
  }

  composerError(organizationId: string, sessionId: string): unknown {
    return this.read(organizationId, sessionId)?.composer.error;
  }

  composerFailedMessages(
    organizationId: string,
    sessionId: string,
  ): readonly FailedMessage[] {
    return (
      this.read(organizationId, sessionId)?.composer.failedMessages ??
      EMPTY_FAILED_MESSAGES
    );
  }

  editComposer(organizationId: string, sessionId: string, text: string): void {
    const composer = this.entry(organizationId, sessionId).composer;
    composer.revision += 1;
    composer.text = text;
    // A send error belongs to the failed draft; replacing it clears the
    // notice. Keep the error while the send is pending, because an edit then
    // leaves the pending call and its error to their own settlement.
    if (composer.pending === undefined) composer.error = undefined;
    this.notify();
  }

  /**
   * Records a SendMessage submission unless one is already pending for the
   * session. The same message text reuses its `client_message_id` and cached
   * session snapshot until a send of it succeeds.
   */
  beginComposerSend(
    organizationId: string,
    sessionId: string,
    message: string,
    fromDraft: boolean,
    snapshot: () => SessionSnapshot,
  ): ComposerSend | undefined {
    const composer = this.entry(organizationId, sessionId).composer;
    if (composer.pending !== undefined) return undefined;
    let attempt = composer.unconfirmed.get(message);
    if (attempt === undefined) {
      attempt = { clientMessageId: uuidV7(), since: snapshot() };
      composer.unconfirmed.set(message, attempt);
    }
    const submission: ComposerSend = {
      message,
      clientMessageId: attempt.clientMessageId,
      since: attempt.since,
      fromDraft,
      submittedRevision: composer.revision,
    };
    composer.pending = submission;
    composer.error = undefined;
    this.notify();
    return submission;
  }

  /**
   * Settles a successful SendMessage. Returns whether it cleared the submitted
   * draft, which happens only when the user did not edit the field after
   * sending.
   */
  finishComposerSend(
    organizationId: string,
    sessionId: string,
    submission: ComposerSend,
  ): boolean {
    const composer = this.read(organizationId, sessionId)?.composer;
    if (composer?.pending !== submission) return false;
    composer.pending = undefined;
    composer.unconfirmed.delete(submission.message);
    composer.failedMessages = composer.failedMessages.filter(
      (failed) => failed.text !== submission.message,
    );
    if (
      submission.fromDraft &&
      composer.revision === submission.submittedRevision
    ) {
      composer.text = "";
      this.notify();
      return true;
    }
    this.notify();
    return false;
  }

  /**
   * Settles a failed SendMessage. A failure whose draft is no longer in the
   * field, including one from a draft edited on a reopened chat visit, keeps
   * its own recovery notice so it does not replace the newer draft.
   */
  failComposerSend(
    organizationId: string,
    sessionId: string,
    submission: ComposerSend,
    error: unknown,
  ): void {
    const composer = this.read(organizationId, sessionId)?.composer;
    if (composer?.pending !== submission) return;
    composer.pending = undefined;
    if (
      !submission.fromDraft ||
      composer.revision !== submission.submittedRevision
    ) {
      composer.failedMessages = [
        ...composer.failedMessages.filter(
          (failed) => failed.text !== submission.message,
        ),
        { text: submission.message, error },
      ];
      composer.error = undefined;
    } else {
      composer.failedMessages = composer.failedMessages.filter(
        (failed) => failed.text !== submission.message,
      );
      composer.error = error;
    }
    this.notify();
  }

  restartText(
    organizationId: string,
    sessionId: string,
    initialText: string,
  ): string {
    const restart = this.read(organizationId, sessionId)?.restart;
    if (restart !== undefined && restart.initialized) return restart.text;
    return initialText;
  }

  /** Seeds the restart field once, before this visit stores any edit. */
  initializeRestart(
    organizationId: string,
    sessionId: string,
    initialText: string,
  ): void {
    const restart = this.entry(organizationId, sessionId).restart;
    if (restart.initialized) return;
    restart.initialized = true;
    restart.text = initialText;
  }

  restartPending(
    organizationId: string,
    sessionId: string,
  ): RestartSubmission | undefined {
    return this.read(organizationId, sessionId)?.restart.pending;
  }

  restartError(organizationId: string, sessionId: string): unknown {
    return this.read(organizationId, sessionId)?.restart.error;
  }

  restartIncomplete(organizationId: string, sessionId: string): boolean {
    return this.read(organizationId, sessionId)?.restart.incomplete ?? false;
  }

  /** The ID to send for this restart request; a retry of it reuses the ID. */
  restartRequestId(
    organizationId: string,
    sessionId: string,
    request: object,
  ): string {
    const restart = this.entry(organizationId, sessionId).restart;
    const requestKey = JSON.stringify(request);
    const id = restart.requestIds.get(requestKey) ?? uuidV7();
    restart.requestIds.set(requestKey, id);
    return id;
  }

  editRestart(organizationId: string, sessionId: string, text: string): void {
    const restart = this.entry(organizationId, sessionId).restart;
    // While a restart is pending the field is read-only, so no edit is
    // accepted and then discarded when the new session opens.
    if (restart.pending !== undefined) return;
    restart.initialized = true;
    restart.text = text;
    this.notify();
  }

  beginRestart(
    organizationId: string,
    sessionId: string,
    submission: RestartSubmission,
  ): boolean {
    const restart = this.entry(organizationId, sessionId).restart;
    if (restart.pending !== undefined) return false;
    restart.initialized = true;
    restart.text = submission.message;
    restart.pending = submission;
    restart.error = undefined;
    restart.incomplete = false;
    this.notify();
    return true;
  }

  completeRestart(
    organizationId: string,
    sessionId: string,
    submission: RestartSubmission,
  ): boolean {
    const restart = this.read(organizationId, sessionId)?.restart;
    if (restart?.pending !== submission) return false;
    restart.pending = undefined;
    restart.error = undefined;
    restart.incomplete = false;
    restart.initialized = true;
    restart.text = "";
    restart.requestIds.clear();
    this.notify();
    return true;
  }

  failRestartIncomplete(
    organizationId: string,
    sessionId: string,
    submission: RestartSubmission,
  ): void {
    const restart = this.read(organizationId, sessionId)?.restart;
    if (restart?.pending !== submission) return;
    restart.pending = undefined;
    restart.incomplete = true;
    this.notify();
  }

  failRestart(
    organizationId: string,
    sessionId: string,
    submission: RestartSubmission,
    error: unknown,
  ): void {
    const restart = this.read(organizationId, sessionId)?.restart;
    if (restart?.pending !== submission) return;
    restart.pending = undefined;
    restart.error = error;
    this.notify();
  }

  /** Drops the restart message that a late composer send delivered. */
  clearRestartTextIfMatches(
    organizationId: string,
    sessionId: string,
    text: string,
  ): void {
    const restart = this.read(organizationId, sessionId)?.restart;
    if (
      restart === undefined ||
      !restart.initialized ||
      restart.text !== text
    ) {
      return;
    }
    restart.text = "";
    this.notify();
  }

  /** Forgets every draft and recovery state, for example on sign-out. */
  clear(): void {
    if (this.sessions.size === 0) return;
    this.sessions.clear();
    this.notify();
  }
}

const ChatSubmissionContext = createContext<ChatSubmissionStore | undefined>(
  undefined,
);

/**
 * Keeps one store for the lifetime of the console. The drafts belong to the
 * signed-in user, so signing out drops them.
 */
export function ChatSubmissionProvider({ children }: { children: ReactNode }) {
  const [store] = useState(() => new ChatSubmissionStore());
  const { isAuthenticated } = useAuth();
  useEffect(() => {
    if (!isAuthenticated) store.clear();
  }, [store, isAuthenticated]);
  return (
    <ChatSubmissionContext.Provider value={store}>
      {children}
    </ChatSubmissionContext.Provider>
  );
}

export function useChatSubmissionStore(): ChatSubmissionStore {
  const store = useContext(ChatSubmissionContext);
  if (store === undefined) {
    throw new Error("useChatSubmissionStore needs a ChatSubmissionProvider");
  }
  return store;
}
