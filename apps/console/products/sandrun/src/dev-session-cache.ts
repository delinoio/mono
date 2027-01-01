// SPDX-License-Identifier: Apache-2.0
import type { Timestamp } from "@bufbuild/protobuf/wkt";
import type { Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import {
  RequestEndReason,
  RequestState,
  RunnerEndReason,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  DevSessionService,
  type DevSession,
  type ListDevSessionsResponse,
} from "@delino/sandrun-protos/v1/dev_session_pb";
import type { InfiniteData, QueryClient } from "@tanstack/react-query";
import { TERMINAL_REQUEST_STATES } from "./format.ts";

/** The terminal result that a work mutation reports for one dev session. */
export interface EndedDevSession {
  /** The ID of the dev session, which is the ID of its request. */
  devSessionId: string;
  state: RequestState;
  endReason: RequestEndReason;
  endedAt?: Timestamp;
}

/**
 * The terminal result of the dev session whose request a successful
 * `CancelRequest` returned, or `undefined` when the response ends no dev
 * session. The request keeps the ID of the dev session.
 */
export function canceledDevSession(request?: {
  requestId: string;
  kind: WorkloadKind;
  state: RequestState;
  endReason: RequestEndReason;
  endedAt?: Timestamp;
}): EndedDevSession | undefined {
  if (
    request === undefined ||
    request.kind !== WorkloadKind.DEV_SESSION ||
    !TERMINAL_REQUEST_STATES.has(request.state)
  ) {
    return undefined;
  }
  return {
    devSessionId: request.requestId,
    state: request.state,
    endReason: request.endReason,
    endedAt: request.endedAt,
  };
}

/**
 * The terminal result of the dev session that a successful `DeleteDevSession`
 * returned, or `undefined` when the response holds no ended session.
 */
export function deletedDevSession(session?: {
  devSessionId: string;
  state: RequestState;
  endReason: RequestEndReason;
  endedAt?: Timestamp;
}): EndedDevSession | undefined {
  if (session === undefined || !TERMINAL_REQUEST_STATES.has(session.state)) {
    return undefined;
  }
  return {
    devSessionId: session.devSessionId,
    state: session.state,
    endReason: session.endReason,
    endedAt: session.endedAt,
  };
}

/**
 * The terminal result of the dev session that a successful `DeleteRunner`
 * ended, or `undefined` when the response ends no dev session. Deleting the
 * runner of an active dev session ends the session with `ENDED` and
 * `SESSION_DELETED`. The control plane answers `DELETING` until the sandbox is
 * gone and the runner is already `DELETING` when the session has ended, so
 * either state tells that the session cannot be active.
 *
 * A runner that was already terminal for a reason other than a user deletion
 * (for example `SANDBOX_ENDED`) ended the session on its own. The control
 * plane then returns the stored runner as `FAILED`, so `FAILED` ends the cached
 * session too. The session is `ENDED` with an unspecified reason, because the
 * response does not tell why the session ended, and a `FAILED` runner with no
 * stated reason is never taken as a user deletion. The list refetch that
 * follows reads the authoritative state and reason, such as
 * `SESSION_TTL_EXPIRED`.
 */
export function deletedRunnerDevSession(runner?: {
  requestId: string;
  kind: WorkloadKind;
  state: RunnerState;
  endReason?: RunnerEndReason;
  endedAt?: Timestamp;
}): EndedDevSession | undefined {
  if (
    runner === undefined ||
    runner.kind !== WorkloadKind.DEV_SESSION ||
    runner.requestId === "" ||
    (runner.state !== RunnerState.DELETING &&
      runner.state !== RunnerState.DELETED &&
      runner.state !== RunnerState.FAILED)
  ) {
    return undefined;
  }
  // An unspecified reason tells a user deletion only while the runner is
  // `DELETING` or `DELETED`. A `FAILED` runner ended on its own.
  const deletedByUser =
    runner.endReason === RunnerEndReason.DELETED_BY_USER ||
    (runner.state !== RunnerState.FAILED &&
      (runner.endReason === undefined ||
        runner.endReason === RunnerEndReason.UNSPECIFIED));
  return {
    devSessionId: runner.requestId,
    state: RequestState.ENDED,
    endReason: deletedByUser
      ? RequestEndReason.SESSION_DELETED
      : RequestEndReason.UNSPECIFIED,
    endedAt: runner.endedAt,
  };
}

/**
 * Whether the cached state already passed the state that an action response
 * reports. A pause response reports `PAUSING` and a resume response reports
 * `RESUME_QUEUED` or `RESUMING`. The list polls every five seconds while a
 * session shows one of those states, so a poll can observe the completed
 * state before the action response arrives. A response must not roll the
 * completed state back to the state in between, but only a list read that
 * finished after the action started can show that later state. A cached filter
 * from an earlier pause or resume cycle can hold a later-looking state that
 * belongs to the previous cycle.
 */
function followsDevSessionAction(
  cached: RequestState,
  updated: RequestState,
): boolean {
  switch (updated) {
    case RequestState.PAUSING:
      return (
        cached === RequestState.PAUSED ||
        cached === RequestState.RESUME_QUEUED ||
        cached === RequestState.RESUMING
      );
    case RequestState.PAUSED:
      return (
        cached === RequestState.RESUME_QUEUED ||
        cached === RequestState.RESUMING
      );
    case RequestState.RESUME_QUEUED:
      return (
        cached === RequestState.RESUMING || cached === RequestState.RUNNING
      );
    case RequestState.RESUMING:
      return cached === RequestState.RUNNING;
    default:
      return false;
  }
}

/**
 * The time of the last published list read for each row of a cached Dev
 * Sessions query. The query timestamp also advances when a cache write changes
 * another row, so a row needs its own read time to tell whether a list read
 * observed that row after an action started.
 */
const listedDevSessionReads = new WeakMap<object, Map<string, number>>();

const trackedDevSessionQueryClients = new WeakSet<QueryClient>();
const devSessionListQueries = new WeakSet<object>();
const pendingDevSessionReads = new WeakMap<object, Map<string, number>>();

/**
 * Records row read times when a tracked Dev Sessions query publishes fetched
 * pages. Each page records the time its request started before publication, so
 * a delayed response cannot make an earlier-cycle observation look newer than
 * an action, a multi-page refetch keeps the observation time of every fetched
 * page, and a canceled refetch commits nothing. A continuation fetch preserves
 * the read times of retained pages. A manual cache write does not change the
 * row read times.
 */
function trackDevSessionListQuery(
  queryClient: QueryClient,
  query: object,
): void {
  devSessionListQueries.add(query);
  if (trackedDevSessionQueryClients.has(queryClient)) return;
  trackedDevSessionQueryClients.add(queryClient);
  queryClient.getQueryCache().subscribe((event) => {
    if (event.type !== "updated" || !devSessionListQueries.has(event.query)) {
      return;
    }
    if (event.action.type === "fetch") {
      pendingDevSessionReads.delete(event.query);
      return;
    }
    if (event.action.type !== "success" || event.action.manual === true) {
      return;
    }
    const data = event.query.state.data as
      InfiniteData<ListDevSessionsResponse> | undefined;
    if (data === undefined || !Array.isArray(data.pages)) return;
    const pending = pendingDevSessionReads.get(event.query);
    const previous = listedDevSessionReads.get(event.query);
    const rowReads = new Map<string, number>();
    for (const page of data.pages) {
      for (const session of page.devSessions) {
        const readAt =
          pending?.get(session.devSessionId) ??
          previous?.get(session.devSessionId);
        if (readAt !== undefined) {
          rowReads.set(session.devSessionId, readAt);
        }
      }
    }
    pendingDevSessionReads.delete(event.query);
    listedDevSessionReads.set(event.query, rowReads);
  });
}

/**
 * Applies the dev session that a successful `PauseDevSession` or
 * `ResumeDevSession` returned to the cached Dev Sessions lists of an
 * organization, before the lists refetch, so the row shows the new state and its
 * next action at once. A row that ended meanwhile, or whose own list read
 * finished after the action started and already shows the state after the
 * returned state, stays as it is. Other rows, filters and pages do not change.
 */
export async function updateCachedDevSession(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
  updated: DevSession | undefined,
  actionStartedAt: number,
): Promise<void> {
  if (updated === undefined) return;
  const queryKey = createConnectQueryKey({
    schema: DevSessionService.method.listDevSessions,
    input: { organizationId },
    transport,
    cardinality: "infinite",
  });
  // See endCachedDevSession for the canceled reads and the skipped writes.
  await queryClient.cancelQueries({ queryKey, fetchStatus: "fetching" });
  for (const query of queryClient.getQueryCache().findAll({ queryKey })) {
    const rowReadAt =
      listedDevSessionReads.get(query)?.get(updated.devSessionId) ?? 0;
    const readAfterAction = rowReadAt > actionStartedAt;
    const match = (session: DevSession) =>
      session.devSessionId === updated.devSessionId &&
      !TERMINAL_REQUEST_STATES.has(session.state) &&
      !(
        readAfterAction && followsDevSessionAction(session.state, updated.state)
      );
    queryClient.setQueryData<InfiniteData<ListDevSessionsResponse>>(
      query.queryKey,
      (data) =>
        data?.pages.some((page) => page.devSessions.some(match))
          ? {
              ...data,
              pages: data.pages.map((page) => ({
                ...page,
                devSessions: page.devSessions.map((session) =>
                  match(session) ? updated : session,
                ),
              })),
            }
          : undefined,
    );
  }
}

/** The part of a Dev Sessions list key that tells which sessions it lists. */
interface DevSessionListInput {
  includeEnded?: unknown;
  states?: unknown;
}

function listsEndedSessions(key: readonly unknown[]): boolean {
  const options = key[1];
  const input: DevSessionListInput | undefined =
    typeof options === "object" && options !== null && "input" in options
      ? (options.input as DevSessionListInput | undefined)
      : undefined;
  // A state filter overrides include_ended, so a row that changes state may
  // stay in that list. Keeping it as a terminal row is the safe choice.
  return (
    input?.includeEnded === true ||
    (Array.isArray(input?.states) && input.states.length > 0)
  );
}

function endDevSession(
  data: InfiniteData<ListDevSessionsResponse>,
  ended: EndedDevSession,
  keepEnded: boolean,
): InfiniteData<ListDevSessionsResponse> {
  let changed = false;
  const pages = data.pages.map((page) => {
    const match = (session: DevSession) =>
      session.devSessionId === ended.devSessionId &&
      !TERMINAL_REQUEST_STATES.has(session.state);
    if (!page.devSessions.some(match)) return page;
    changed = true;
    const devSessions = keepEnded
      ? page.devSessions.map((session) =>
          match(session)
            ? {
                ...session,
                state: ended.state,
                endReason: ended.endReason,
                endedAt: ended.endedAt ?? session.endedAt,
              }
            : session,
        )
      : page.devSessions.filter((session) => !match(session));
    return { ...page, devSessions };
  });
  return changed ? { ...data, pages } : data;
}

function devSessionListQueryKey(transport: Transport, organizationId: string) {
  return createConnectQueryKey({
    schema: DevSessionService.method.listDevSessions,
    input: { organizationId },
    transport,
    cardinality: "infinite",
  });
}

function applyEndedDevSessions(
  queryClient: QueryClient,
  queryKey: readonly unknown[],
  ended: readonly EndedDevSession[],
  skipQueryHash?: string,
): void {
  for (const query of queryClient.getQueryCache().findAll({ queryKey })) {
    if (query.queryHash === skipQueryHash) continue;
    const keepEnded = listsEndedSessions(query.queryKey);
    queryClient.setQueryData<InfiniteData<ListDevSessionsResponse>>(
      query.queryKey,
      (data) => {
        if (data === undefined) return undefined;
        let next = data;
        for (const session of ended) {
          next = endDevSession(next, session, keepEnded);
        }
        // Returning `undefined` skips the write. A write with unchanged data
        // would still turn an error state into success, clear the error and
        // advance `dataUpdatedAt` in a list that holds no matching active row.
        return next === data ? undefined : next;
      },
    );
  }
}

/**
 * Applies the terminal result of a successful work mutation to the cached
 * Dev Sessions lists of an organization, before the lists refetch. A list that
 * shows ended sessions marks the session terminal, so it shows no active state
 * and no Delete action. A list that omits ended sessions drops that row. Other
 * rows, filters and pages stay as they are, and a list that holds no matching
 * active row keeps its data, error and timestamp. An error or a pending read of the lists keeps this
 * result on screen until a refetch replaces it.
 */
export async function endCachedDevSession(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
  ended: EndedDevSession | undefined,
): Promise<void> {
  if (ended === undefined) return;
  const queryKey = devSessionListQueryKey(transport, organizationId);
  // A read that started before the mutation can finish with the old state
  // after the update below. Cancel it; invalidation restarts the active lists.
  await queryClient.cancelQueries({ queryKey, fetchStatus: "fetching" });
  applyEndedDevSessions(queryClient, queryKey, [ended]);
}

/**
 * Applies the ended dev sessions that a Dev Sessions list page returned to the
 * cached Dev Sessions lists of the organization, before the read publishes its
 * page, and keeps every session that the cached lists already know has ended
 * terminal or omits it in the returned page. Every owner and ended filter
 * therefore keeps a known ended session terminal or omits its row, even when
 * switching back to a cached filter or a stale read returns the old state.
 * The returned page can publish with the query only after every page of the
 * read arrives, so the query tracks the row read times after publication. The
 * request start time bounds the observation, because a delayed response can
 * still carry a state from before an action. Other rows, filters and pages stay
 * as they are, and a list that holds no matching active row keeps its data,
 * error and timestamp.
 */
export function syncListedDevSessions(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
  sourceQueryKey: readonly unknown[],
  page: ListDevSessionsResponse,
  requestStartedAt: number,
): ListDevSessionsResponse {
  const queryKey = devSessionListQueryKey(transport, organizationId);
  const ended: EndedDevSession[] = [];
  for (const session of page.devSessions) {
    if (!TERMINAL_REQUEST_STATES.has(session.state)) continue;
    ended.push({
      devSessionId: session.devSessionId,
      state: session.state,
      endReason: session.endReason,
      endedAt: session.endedAt,
    });
  }
  const sourceQuery = queryClient
    .getQueryCache()
    .find({ queryKey: sourceQueryKey, exact: true });
  const sourceQueryHash = sourceQuery?.queryHash;
  if (sourceQuery !== undefined) {
    trackDevSessionListQuery(queryClient, sourceQuery);
  }
  if (ended.length > 0) {
    applyEndedDevSessions(queryClient, queryKey, ended, sourceQueryHash);
  }
  const knownEnded = new Map<string, EndedDevSession>();
  for (const query of queryClient.getQueryCache().findAll({ queryKey })) {
    const data = queryClient.getQueryData<
      InfiniteData<ListDevSessionsResponse>
    >(query.queryKey);
    for (const listPage of data?.pages ?? []) {
      for (const session of listPage.devSessions) {
        if (
          !TERMINAL_REQUEST_STATES.has(session.state) ||
          knownEnded.has(session.devSessionId)
        ) {
          continue;
        }
        knownEnded.set(session.devSessionId, {
          devSessionId: session.devSessionId,
          state: session.state,
          endReason: session.endReason,
          endedAt: session.endedAt,
        });
      }
    }
  }
  for (const session of ended) {
    if (!knownEnded.has(session.devSessionId)) {
      knownEnded.set(session.devSessionId, session);
    }
  }
  const keepEnded = listsEndedSessions(sourceQueryKey);
  let changed = false;
  const devSessions: DevSession[] = [];
  for (const session of page.devSessions) {
    if (TERMINAL_REQUEST_STATES.has(session.state)) {
      devSessions.push(session);
      continue;
    }
    const endedSession = knownEnded.get(session.devSessionId);
    if (endedSession === undefined) {
      devSessions.push(session);
      continue;
    }
    changed = true;
    if (!keepEnded) continue;
    devSessions.push({
      ...session,
      state: endedSession.state,
      endReason: endedSession.endReason,
      endedAt: endedSession.endedAt ?? session.endedAt,
    });
  }
  const result = changed ? { ...page, devSessions } : page;
  if (sourceQuery !== undefined) {
    let pending = pendingDevSessionReads.get(sourceQuery);
    if (pending === undefined) {
      pending = new Map();
      pendingDevSessionReads.set(sourceQuery, pending);
    }
    for (const session of result.devSessions) {
      pending.set(session.devSessionId, requestStartedAt);
    }
  }
  return result;
}

/**
 * Whether any cached Dev Sessions list of the organization holds the dev
 * session in a terminal state. A delete confirmation uses it to reject a stale
 * row that another filter already knows has ended before it sends a delete.
 */
export function cachedDevSessionEnded(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
  devSessionId: string,
): boolean {
  const queryKey = devSessionListQueryKey(transport, organizationId);
  return queryClient
    .getQueryCache()
    .findAll({ queryKey })
    .some((query) => {
      const data = queryClient.getQueryData<
        InfiniteData<ListDevSessionsResponse>
      >(query.queryKey);
      return data?.pages.some((page) =>
        page.devSessions.some(
          (session) =>
            session.devSessionId === devSessionId &&
            TERMINAL_REQUEST_STATES.has(session.state),
        ),
      );
    });
}
