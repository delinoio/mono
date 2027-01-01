// SPDX-License-Identifier: Apache-2.0
import { AgentVendor } from "@delino/sandcrew-protos/v1/common_pb";
import {
  createContext,
  type Dispatch,
  type ReactNode,
  type SetStateAction,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
} from "react";
import { useAuth } from "./auth.tsx";

/** The select value for "use the agent's default". */
export const AGENT_DEFAULT = "";

/** Everything that the user chose or typed in the new-session form. */
export interface NewSessionDraft {
  vendor: AgentVendor;
  /** `undefined` until the user chooses a runner profile. */
  explicitProfileId: string | undefined;
  message: string;
  label: string;
  secretIds: ReadonlySet<string>;
  modeId: string;
  optionValues: ReadonlyMap<string, string>;
}

function emptyDraft(): NewSessionDraft {
  return {
    vendor: AgentVendor.CLAUDE_CODE,
    explicitProfileId: undefined,
    message: "",
    label: "",
    secretIds: new Set(),
    modeId: AGENT_DEFAULT,
    optionValues: new Map(),
  };
}

/** Identifies the new-session draft of one user in one organization. */
export function newSessionDraftKey(
  organizationId: string,
  userId: string | undefined,
): string {
  return JSON.stringify([organizationId, userId]);
}

/**
 * A stored draft, the form that wrote it, identified by one value per form, and
 * the order of the write or failed submission that stored it.
 */
interface StoredDraft {
  draft: NewSessionDraft;
  writer: symbol;
  order: number;
}

/**
 * The unfinished new-session forms. The form asks the user to leave it to add a
 * missing vendor credential or session secret, so the store lives above the
 * routes, not in the page. It is kept in memory only, never in browser storage,
 * because it holds the text of a prompt.
 */
class NewSessionDraftStore {
  private readonly drafts = new Map<string, StoredDraft>();
  private readonly pending = new Set<symbol>();
  private readonly listeners = new Set<() => void>();
  private nextOrder = 0;

  read(key: string): NewSessionDraft | undefined {
    const stored = this.drafts.get(key);
    // A draft that the submitting form changed while its creation runs stays
    // detached until the reply arrives, so another form cannot submit it again.
    if (stored === undefined || this.pending.has(stored.writer)) {
      return undefined;
    }
    return stored.draft;
  }

  /** Subscribes to changes of the stored drafts, for open untouched forms. */
  subscribe(listener: () => void): () => void {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  }

  private notify(): void {
    for (const listener of [...this.listeners]) listener();
  }

  write(key: string, draft: NewSessionDraft, writer: symbol): void {
    this.store(key, draft, writer, this.takeOrder());
  }

  private takeOrder(): number {
    this.nextOrder += 1;
    return this.nextOrder;
  }

  private store(
    key: string,
    draft: NewSessionDraft,
    writer: symbol,
    order: number,
  ): void {
    this.drafts.set(key, { draft, writer, order });
    this.notify();
  }

  /**
   * Takes the draft out while a request creates its session, so that a form
   * opened meanwhile cannot start the same session a second time. The returned
   * callbacks settle the request, also after the form is gone.
   */
  beginCreation(key: string, submitted: NewSessionDraft, writer: symbol) {
    const submission = this.takeOrder();
    this.pending.add(writer);
    if (this.drafts.delete(key)) this.notify();
    return {
      /**
       * Drops a copy of the sent text that a change of the submitting form
       * wrote back meanwhile. A draft with a newer text stays, and so does a
       * draft that another form wrote, also with the sent text.
       */
      created: (): void => {
        this.pending.delete(writer);
        const stored = this.drafts.get(key);
        if (
          stored?.writer === writer &&
          stored.draft.message === submitted.message &&
          stored.draft.label === submitted.label
        ) {
          this.drafts.delete(key);
        }
        this.notify();
      },
      /**
       * Puts the sent draft back unless the user stored a newer draft or a
       * later submission failed. Comparing submission order keeps the newest
       * submitted draft when overlapping failures settle in either order.
       */
      failed: (): void => {
        this.pending.delete(writer);
        const stored = this.drafts.get(key);
        if (stored === undefined || stored.order < submission) {
          this.store(key, submitted, writer, submission);
          return;
        }
        this.notify();
      },
    };
  }

  /** Forgets every draft, for example when the user signs out. */
  clear(): void {
    if (this.drafts.size === 0) return;
    this.drafts.clear();
    this.notify();
  }
}

const NewSessionDraftContext = createContext<NewSessionDraftStore | undefined>(
  undefined,
);

/**
 * Keeps one store for the lifetime of the console. The drafts belong to the
 * signed-in user, so signing out drops them.
 */
export function NewSessionDraftProvider({ children }: { children: ReactNode }) {
  const [store] = useState(() => new NewSessionDraftStore());
  const { isAuthenticated } = useAuth();
  useEffect(() => {
    if (!isAuthenticated) store.clear();
  }, [store, isAuthenticated]);
  return (
    <NewSessionDraftContext.Provider value={store}>
      {children}
    </NewSessionDraftContext.Provider>
  );
}

/**
 * The draft of one new-session form. It starts from the stored draft of `key`
 * and stores every change. The caller keeps `key` for the lifetime of the form.
 */
export function useNewSessionDraft(key: string) {
  const store = useContext(NewSessionDraftContext);
  if (store === undefined) {
    throw new Error("useNewSessionDraft needs a NewSessionDraftProvider");
  }
  const [form] = useState(() => Symbol("new-session-form"));
  const [draft, setDraftState] = useState<NewSessionDraft>(
    () => store.read(key) ?? emptyDraft(),
  );
  const touched = useRef(false);
  const setDraft = useCallback<Dispatch<SetStateAction<NewSessionDraft>>>(
    (action) => {
      touched.current = true;
      setDraftState(action);
    },
    [],
  );
  useEffect(() => {
    // An untouched form stores nothing, so it cannot replace a draft that a
    // failed creation puts back.
    if (touched.current) store.write(key, draft, form);
  }, [store, key, draft, form]);
  useEffect(
    () =>
      store.subscribe(() => {
        // A form opened while a creation runs starts empty. Once that creation
        // fails it puts the sent draft back, and an untouched form shows it.
        // A changed form keeps its own text.
        if (touched.current) return;
        const stored = store.read(key);
        if (stored !== undefined) setDraftState(stored);
      }),
    [store, key],
  );
  return {
    draft,
    setDraft,
    /** Call when a creation request for the current draft starts. */
    beginCreation: () => store.beginCreation(key, draft, form),
  };
}
