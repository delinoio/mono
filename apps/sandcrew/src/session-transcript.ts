// SPDX-License-Identifier: Apache-2.0
import { createClient } from "@connectrpc/connect";
import {
  callUnaryMethod,
  createConnectQueryKey,
  useTransport,
} from "@connectrpc/connect-query";
import {
  type GetSessionResponse,
  GetSessionResponseSchema,
  type Session,
  SessionService,
  type TranscriptEvent,
} from "@delino/sandcrew-protos/v1/session_pb";
import { create } from "@bufbuild/protobuf";
import { type Query, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { mergeEvents } from "./transcript.ts";
import { usePageVisible, useStream } from "./streams.ts";

/** The page size of ListSessionEvents. */
export const EVENT_PAGE_SIZE = 500;

export type SessionAction = () => Promise<{ session?: Session }>;

// Bind the revision to the cache entry so an action can outlive its chat visit.
const sessionRevisions = new WeakMap<Query, number>();

/**
 * The transcript of one session for its owner: it loads the stored events
 * with ListSessionEvents, then streams new events and session changes with
 * WatchSession from the last sequence it has. The stream reconnects after
 * it ends and stays open only while the page is visible, so the server can
 * suppress notifications for a session that the owner is looking at.
 * WatchSession replays transcript events but not session changes, so each
 * reopened stream reloads the session once it caught up.
 */
export function useSessionTranscript(
  organizationId: string,
  sessionId: string,
  enabled: boolean,
) {
  const transport = useTransport();
  const queryClient = useQueryClient();
  const visible = usePageVisible();
  const [events, setEvents] = useState<readonly TranscriptEvent[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [loadError, setLoadError] = useState<unknown>();
  const [loadGeneration, setLoadGeneration] = useState(0);
  const lastSequence = useRef(0n);

  const addEvents = useCallback((added: readonly TranscriptEvent[]) => {
    setEvents((current) => {
      const next = mergeEvents(current, added);
      const last = next.at(-1)?.sequence ?? 0n;
      if (last > lastSequence.current) lastSequence.current = last;
      return next;
    });
  }, []);

  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    setLoadError(undefined);
    void (async () => {
      try {
        let after = lastSequence.current;
        for (;;) {
          const page = await callUnaryMethod(
            transport,
            SessionService.method.listSessionEvents,
            {
              organizationId,
              sessionId,
              afterSequence: after,
              pageSize: EVENT_PAGE_SIZE,
            },
            { signal: controller.signal },
          );
          addEvents(page.events);
          if (page.nextSequence === 0n || page.nextSequence <= after) break;
          after = page.nextSequence;
        }
        if (!controller.signal.aborted) setLoaded(true);
      } catch (e) {
        if (!controller.signal.aborted) setLoadError(e);
      }
    })();
    return () => controller.abort();
  }, [
    enabled,
    organizationId,
    sessionId,
    transport,
    addEvents,
    loadGeneration,
  ]);

  const sessionKey = useMemo(
    () =>
      createConnectQueryKey({
        schema: SessionService.method.getSession,
        input: { organizationId, sessionId },
        transport,
        cardinality: "finite",
      }),
    [organizationId, sessionId, transport],
  );
  const updateSession = useCallback(
    (session: Session) => {
      queryClient.setQueryData<GetSessionResponse>(sessionKey, () =>
        create(GetSessionResponseSchema, { session }),
      );
      const query = queryClient
        .getQueryCache()
        .find({ queryKey: sessionKey, exact: true });
      if (query) {
        sessionRevisions.set(query, (sessionRevisions.get(query) ?? 0) + 1);
      }
    },
    [queryClient, sessionKey],
  );

  async function runSessionAction(action: SessionAction) {
    const filters = { queryKey: sessionKey, exact: true } as const;
    const cache = queryClient.getQueryCache();
    const query = cache.find(filters);
    const revision = query && sessionRevisions.get(query);
    const { session } = await action();
    if (!session) return;

    if (
      cache.find(filters) === query &&
      revision === (query && sessionRevisions.get(query))
    ) {
      updateSession(session);
      return;
    }
    // The action reply has no server revision. Keep the current snapshot and
    // start a fresh lookup, which a later WatchSession update can supersede.
    void queryClient.invalidateQueries(filters);
  }

  const streamKey = `${organizationId}:${sessionId}`;
  const stream = useStream(
    async (signal, onLive) => {
      const client = createClient(SessionService, transport);
      for await (const response of client.watchSession(
        { organizationId, sessionId, afterSequence: lastSequence.current },
        { signal },
      )) {
        if (signal.aborted) return;
        const event = response.event;
        switch (event.case) {
          case "transcriptEvent":
            addEvents([event.value]);
            break;
          case "session":
            // This complete stream value supersedes a lookup already in flight.
            // Cancel first so Query can revert its fetch state before the write.
            await queryClient.cancelQueries({
              queryKey: sessionKey,
              exact: true,
            });
            if (signal.aborted) return;
            updateSession(event.value);
            break;
          case "caughtUp":
            onLive();
            // The stream replays transcript events but not session changes,
            // and the session can change before any stream subscribes: the
            // first stream after the session load, or a reopened one.
            void queryClient.invalidateQueries({
              queryKey: sessionKey,
              exact: true,
            });
            break;
          default:
            break;
        }
      }
    },
    {
      enabled: enabled && loaded && visible,
      key: streamKey,
    },
  );

  return {
    events,
    loaded,
    loadError,
    retryLoad: () => setLoadGeneration((g) => g + 1),
    stream,
    updateSession,
    runSessionAction,
  };
}
