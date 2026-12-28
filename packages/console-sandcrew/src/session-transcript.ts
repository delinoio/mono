// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, createClient } from "@connectrpc/connect";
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
import { useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { mergeEvents } from "./transcript.ts";
import { StreamStatus, usePageVisible, useStream } from "./streams.ts";

/** The page size of ListSessionEvents. */
export const EVENT_PAGE_SIZE = 500;

export type SessionAction = () => Promise<{ session?: Session }>;

export type SessionActionOptions = {
  /**
   * The action repeats an earlier request under the same request ID, so the
   * API can answer with the stored result of the first attempt. That reply can
   * be older than a session update that arrived since, and the console cannot
   * tell: it never applies the reply and only requests fresh metadata.
   */
  replay?: boolean;
};

/**
 * The transcript of one session for its owner: it loads the stored events
 * with ListSessionEvents, then streams new events and session changes with
 * WatchSession from the last sequence it has. The stream reconnects after
 * it ends and stays open only while the page is visible, so the server can
 * suppress notifications for a session that the owner is looking at.
 * WatchSession replays transcript events but not session changes, so each
 * reopened stream reloads the session once it caught up. A stream that fails
 * with not_found reports `sessionGone` and reloads the session once.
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
          if (page.nextSequence === 0n) break;
          // Only zero completes the history. A cursor that does not advance
          // would loop forever, and the events read so far can be only a part
          // of the history, so it fails the load instead.
          if (page.nextSequence <= after) {
            throw new ConnectError(
              "the history cursor did not advance",
              Code.Internal,
            );
          }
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
    },
    [queryClient, sessionKey],
  );

  async function runSessionAction(
    action: SessionAction,
    { replay = false }: SessionActionOptions = {},
  ) {
    const filters = { queryKey: sessionKey, exact: true } as const;
    const cache = queryClient.getQueryCache();
    const query = cache.find(filters);
    // The query's data update count rises on every cache write: a streamed
    // session, a refetch such as the one after reconnecting, or a direct
    // write. Binding the count to the query object also covers an action that
    // outlives its chat visit.
    const updateCount = query?.state.dataUpdateCount;
    const { session } = await action();
    if (!session) return;
    if (replay) {
      void queryClient.invalidateQueries(filters);
      return;
    }

    const unchanged = () =>
      cache.find(filters) === query &&
      updateCount === query?.state.dataUpdateCount;
    if (unchanged()) {
      // A lookup in flight, such as the one the caughtUp case starts, began
      // before this reply and can resolve with an older state. Cancel it
      // first, as the stream's session case does, so it cannot overwrite the
      // reply later. Cancelling yields, so a newer write can land meanwhile:
      // check the query again before applying the reply.
      await queryClient.cancelQueries(filters);
      if (unchanged()) {
        updateSession(session);
        return;
      }
    }
    // The action reply has no server revision. Keep the current snapshot and
    // start a fresh lookup, which a later WatchSession update can supersede.
    void queryClient.invalidateQueries(filters);
  }

  const streamKey = `${organizationId}:${sessionId}`;
  const stream = useStream(
    async (signal, onLive, onActivity) => {
      const client = createClient(SessionService, transport);
      for await (const response of client.watchSession(
        { organizationId, sessionId, afterSequence: lastSequence.current },
        { signal },
      )) {
        if (signal.aborted) return;
        onActivity();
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

  // A terminal not_found from WatchSession means the session is gone, but
  // nothing else tells the cached session metadata. Look it up again: a
  // deleted session then fails GetSession with not_found too, and the chat
  // page shows the not-found notice instead of the stale session.
  const sessionGone =
    stream.status === StreamStatus.Failed &&
    stream.error instanceof ConnectError &&
    stream.error.code === Code.NotFound;
  useEffect(() => {
    if (sessionGone) {
      void queryClient.invalidateQueries({ queryKey: sessionKey, exact: true });
    }
  }, [sessionGone, queryClient, sessionKey]);

  return {
    events,
    loaded,
    loadError,
    retryLoad: () => setLoadGeneration((g) => g + 1),
    stream,
    sessionGone,
    updateSession,
    runSessionAction,
  };
}
