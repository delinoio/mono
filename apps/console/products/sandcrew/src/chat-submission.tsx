// SPDX-License-Identifier: Apache-2.0
import type { Session } from "@delino/sandcrew-protos/v1/session_pb";
import {
  createContext,
  type ReactNode,
  useContext,
  useEffect,
  useEffectEvent,
  useMemo,
  useState,
} from "react";
import { useAuth } from "./auth.tsx";
import type { SessionSnapshot } from "./session-transcript.ts";

interface Submission {
  result: Promise<unknown>;
}

interface Send extends Submission {
  text: string;
  attempt: {
    clientMessageId: string;
    since: SessionSnapshot;
    submittedSequence: bigint;
    submittedRevision: number;
    submittedVisit: symbol;
  };
}

interface Restart extends Submission {
  request: { organizationId: string; sessionId: string; firstMessage: string };
  clientRequestId: string;
}

interface Pending {
  send: Map<string, Send>;
  restart: Map<string, Restart>;
}

const PendingContext = createContext<Pending | undefined>(undefined);

/** Keep only outstanding requests across routes in this signed-in console. */
export function ChatSubmissionProvider({ children }: { children: ReactNode }) {
  const { isAuthenticated, userId } = useAuth();
  const pending = useMemo<Pending>(
    () => ({ send: new Map(), restart: new Map() }),
    [isAuthenticated, userId],
  );
  return (
    <PendingContext.Provider value={pending}>
      {children}
    </PendingContext.Provider>
  );
}

export function useChatSubmissions() {
  const pending = useContext(PendingContext);
  if (!pending) throw new Error("Missing ChatSubmissionProvider");
  return pending;
}

/** A returning form observes the original request without replaying its actions. */
export function useSubmission<T extends Submission>(
  requests: Map<string, T>,
  session: Session,
  recover: (submission: T, error: unknown) => void,
) {
  const key = JSON.stringify([
    session.organizationId,
    session.sessionId,
    session.ownerUserId,
  ]);
  const [previous, setPrevious] = useState(() => requests.get(key));
  const onFailure = useEffectEvent(recover);
  useEffect(() => {
    if (!previous) return;
    let active = true;
    void previous.result.then(
      () => {
        if (active) setPrevious(undefined);
      },
      (error: unknown) => {
        if (!active) return;
        setPrevious(undefined);
        onFailure(previous, error);
      },
    );
    return () => {
      active = false;
    };
  }, [previous]);

  async function track<R>(submission: T & { result: Promise<R> }) {
    requests.set(key, submission);
    try {
      return await submission.result;
    } finally {
      if (requests.get(key) === submission) requests.delete(key);
    }
  }

  return { previous, track };
}
