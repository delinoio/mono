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
import { type Query, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { mergeEvents } from "./transcript.ts";
import { StreamStatus, usePageVisible, useStream } from "./streams.ts";

/** The page size of ListSessionEvents. */
const EVENT_PAGE_SIZE = 500;

export type SessionAction = () => Promise<{ session?: Session }>;

/**
 * The state of the cached session at one moment. A reply to an action applies
 * only while the cache still matches the snapshot that the action was
 * attributed to; see runSessionAction.
 */
export interface SessionSnapshot {
  readonly query: Query | undefined;
  readonly updateCount: number | undefined;
}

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
    // A clean stream can reopen before React applies the queued updates.
    for (const { sequence } of added) {
      if (sequence > lastSequence.current) lastSequence.current = sequence;
    }
    setEvents((current) => mergeEvents(current, added));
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

  function snapshotSession(): SessionSnapshot {
    const query = queryClient
      .getQueryCache()
      .find({ queryKey: sessionKey, exact: true });
    // The query's data update count rises on every cache write: a streamed
    // session, a refetch such as the one after reconnecting, or a direct
    // write. Binding the count to the query object also covers an action that
    // outlives its chat visit.
    return { query, updateCount: query?.state.dataUpdateCount };
  }

  /**
   * Runs an action and applies the session in its reply unless the cache
   * changed since `since`, which defaults to the start of this call. A retry
   * of a request whose reply was lost passes the snapshot of its first
   * attempt: the API returns the stored first result for the same request
   * ID, so the reply describes the session as of that first attempt, and an
   * update that arrived between the attempts is newer.
   */
  async function runSessionAction(
    action: SessionAction,
    since: SessionSnapshot = snapshotSession(),
  ) {
    const filters = { queryKey: sessionKey, exact: true } as const;
    const cache = queryClient.getQueryCache();
    const { query, updateCount } = since;
    const { session } = await action();
    if (!session) return;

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

  // A stream that failed with not_found says the session is gone, but the
  // cached session still shows the old state and its actions. Read the session
  // again: a lookup that also reports a terminal error replaces the chat with
  // the error notice, so no action stays available on a session that no longer
  // exists. A lookup that succeeds keeps the chat, since the stream failure
  // alone does not prove the loss.
  const streamNotFound =
    stream.status === StreamStatus.Failed &&
    stream.error instanceof ConnectError &&
    stream.error.code === Code.NotFound;
  useEffect(() => {
    if (!streamNotFound) return;
    void queryClient.invalidateQueries({ queryKey: sessionKey, exact: true });
  }, [streamNotFound, queryClient, sessionKey]);

  return {
    events,
    loaded,
    loadError,
    retryLoad: () => setLoadGeneration((g) => g + 1),
    stream,
    updateSession,
    snapshotSession,
    runSessionAction,
  };
}
