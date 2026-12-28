// SPDX-License-Identifier: Apache-2.0
import { AgentVendor } from "@delino/sandcrew-protos/v1/common_pb";
import {
  createContext,
  type ReactNode,
  useContext,
  useEffect,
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
 * The unfinished new-session forms. The form asks the user to leave it to add a
 * missing vendor credential or session secret, so the store lives above the
 * routes, not in the page. It is kept in memory only, never in browser storage,
 * because it holds the text of a prompt.
 */
class NewSessionDraftStore {
  private readonly drafts = new Map<string, NewSessionDraft>();

  read(key: string): NewSessionDraft | undefined {
    return this.drafts.get(key);
  }

  write(key: string, draft: NewSessionDraft): void {
    this.drafts.set(key, draft);
  }

  /**
   * Takes the draft out while a request creates its session, so that a form
   * opened meanwhile cannot start the same session a second time. The returned
   * callbacks settle the request, also after the form is gone.
   */
  beginCreation(key: string, submitted: NewSessionDraft) {
    this.drafts.delete(key);
    return {
      /**
       * Drops a copy of the sent text that a change of the form wrote back
       * meanwhile. A draft with a newer text stays.
       */
      created: (): void => {
        const draft = this.drafts.get(key);
        if (
          draft?.message === submitted.message &&
          draft.label === submitted.label
        ) {
          this.drafts.delete(key);
        }
      },
      /** Puts the sent draft back, unless the user typed a newer one. */
      failed: (): void => {
        if (!this.drafts.has(key)) this.drafts.set(key, submitted);
      },
    };
  }

  /** Forgets every draft, for example when the user signs out. */
  clear(): void {
    this.drafts.clear();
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
  const [initial] = useState(() => store.read(key) ?? emptyDraft());
  const [draft, setDraft] = useState(initial);
  useEffect(() => {
    // An untouched form stores nothing, so it cannot replace a draft that a
    // failed creation puts back.
    if (draft !== initial) store.write(key, draft);
  }, [store, key, draft, initial]);
  return {
    draft,
    setDraft,
    /** Call when a creation request for the current draft starts. */
    beginCreation: () => store.beginCreation(key, draft),
  };
}
