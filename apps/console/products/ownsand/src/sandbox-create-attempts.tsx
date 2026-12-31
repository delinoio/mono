// SPDX-License-Identifier: Apache-2.0
import type { MessageInitShape } from "@bufbuild/protobuf";
import type { ConnectError } from "@connectrpc/connect";
import type { CreateSandboxRequestSchema } from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  createContext,
  type ReactNode,
  useContext,
  useEffect,
  useState,
} from "react";

export const CREATE_RESERVATION_MS = 24 * 60 * 60 * 1000;

export enum CreateStatus {
  /** The first request is in flight. */
  Pending = "pending",
  /** The outcome is unknown, and a replay can recover it. */
  Unconfirmed = "unconfirmed",
  /** The outcome is unknown, and the replay window has ended. */
  Expired = "expired",
}

/** The values of the form that made a request, as its locked view shows them. */
export interface CreateForm {
  readonly source: string;
  readonly vcpu: number;
  readonly memory: number;
  readonly disk: number;
  readonly idleMinutes: number;
  /** The value of the maximum TTL field, which `noMaxTtl` disables. */
  readonly maxHours: number | null;
  readonly noMaxTtl: boolean;
  readonly network: string;
  readonly device: string;
  readonly labelText: string;
}

/** A create request whose outcome is not known yet. */
export interface CreateAttempt {
  /** The idempotency key of `request`. */
  readonly key: string;
  readonly request: MessageInitShape<typeof CreateSandboxRequestSchema> & {
    organizationId: string;
  };
  readonly form: CreateForm;
  readonly wallDeadline: number;
  readonly monotonicDeadline: number;
  readonly status: CreateStatus;
  /**
   * A replay is in flight. Like a pending first request, it is not offered to
   * a new draft until it settles.
   */
  readonly replaying: boolean;
  /**
   * The Unauthenticated rejection of the latest replay. While it is set, the
   * session is gone: the dialog offers sign-in and no retry, and the outcome
   * of the first request stays uncertain. The next outcome of any other kind
   * clears it.
   */
  readonly replayAuthError?: ConnectError;
  /**
   * The rejection of the latest replay. The rejection covers the replay
   * only, so the outcome of the first request stays uncertain. The next
   * outcome of any other kind clears it. An `unauthenticated` rejection is
   * kept in `replayAuthError` instead, because it disables the retry.
   */
  readonly replayError?: ConnectError;
  readonly sourceLabel: string;
  readonly deviceLabel: string | undefined;
  /** The selected duplicate device's state and ID suffix at submission. */
  readonly deviceSelectionSummary: string | undefined;
}

const NONE: readonly CreateAttempt[] = [];

// Routes can spell an organization ID in either case.
const organizationKey = (organizationId: string) =>
  organizationId.toLowerCase();

/**
 * The create requests whose outcome is not known yet, per organization. It
 * lives above the routes, so closing the dialog or leaving the page keeps the
 * request, its idempotency key and its deadlines for a replay. It is kept in
 * memory only: a reload drops it.
 */
export class CreateAttemptStore {
  readonly #attempts = new Map<string, readonly CreateAttempt[]>();
  readonly #listeners = new Set<() => void>();

  readonly subscribe = (listener: () => void): (() => void) => {
    this.#listeners.add(listener);
    return () => this.#listeners.delete(listener);
  };

  /** The attempts of an organization, oldest first. */
  list(organizationId: string): readonly CreateAttempt[] {
    return this.#attempts.get(organizationKey(organizationId)) ?? NONE;
  }

  add(attempt: CreateAttempt): void {
    const { organizationId } = attempt.request;
    this.#set(organizationId, [...this.list(organizationId), attempt]);
  }

  /**
   * Replaces one attempt. It does nothing when the attempt is gone, so a late
   * outcome cannot bring back a request that another reply already settled.
   */
  update(
    organizationId: string,
    key: string,
    change: (attempt: CreateAttempt) => CreateAttempt,
  ): void {
    const attempts = this.list(organizationId);
    if (!attempts.some((attempt) => attempt.key === key)) return;
    this.#set(
      organizationId,
      attempts.map((attempt) =>
        attempt.key === key ? change(attempt) : attempt,
      ),
    );
  }

  remove(organizationId: string, key: string): void {
    const attempts = this.list(organizationId);
    const next = attempts.filter((attempt) => attempt.key !== key);
    if (next.length !== attempts.length) this.#set(organizationId, next);
  }

  #set(organizationId: string, attempts: readonly CreateAttempt[]): void {
    this.#attempts.set(organizationKey(organizationId), attempts);
    for (const listener of this.#listeners) listener();
  }
}

const CreateAttemptContext = createContext<CreateAttemptStore | undefined>(
  undefined,
);

export function CreateAttemptProvider({ children }: { children: ReactNode }) {
  const [store] = useState(() => new CreateAttemptStore());
  return (
    <CreateAttemptContext.Provider value={store}>
      {children}
    </CreateAttemptContext.Provider>
  );
}

/** The store and the current attempts of one organization. */
export function useCreateAttempts(organizationId: string) {
  const store = useContext(CreateAttemptContext);
  if (store === undefined) {
    throw new Error("useCreateAttempts needs a CreateAttemptProvider");
  }
  // A plain state update, not `useSyncExternalStore`: that hook renders in the
  // sync lane, which would commit a navigation made in the same task before
  // the list refresh that a successful create starts.
  const [attempts, setAttempts] = useState(() => store.list(organizationId));
  useEffect(() => {
    const read = () => setAttempts(store.list(organizationId));
    const unsubscribe = store.subscribe(read);
    read();
    return unsubscribe;
  }, [store, organizationId]);
  return { store, attempts };
}
