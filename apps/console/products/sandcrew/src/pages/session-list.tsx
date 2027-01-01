// SPDX-License-Identifier: Apache-2.0
import {
  createConnectQueryKey,
  createInfiniteQueryOptions,
  useTransport,
} from "@connectrpc/connect-query";
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import { SessionState } from "@delino/sandcrew-protos/v1/common_pb";
import {
  type ListSessionsResponse,
  type Session,
  SessionService,
} from "@delino/sandcrew-protos/v1/session_pb";
import {
  type InfiniteData,
  type Query,
  type QueryCache,
  type QueryClient,
  type QueryKey,
  useInfiniteQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { BadgeVariant } from "delino-ui/badge";
import { Button } from "delino-ui/button";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "delino-ui/segmented-control";
import { shortIdText } from "delino-ui/short-id";
import { StatCard, StatGrid } from "delino-ui/stat-card";
import { useEffect, useMemo, useState } from "react";
import { SESSION_PAGE_SIZE } from "../api.ts";
import {
  scheduledDeletionText,
  SessionStateBadge,
} from "../components/session-state.tsx";
import { useOrg } from "../components/shell.tsx";
import {
  Empty,
  ErrorNotice,
  ListPagination,
  PageHeader,
  QueryBoundary,
  StateBadge,
  showsFullError,
} from "../components/ui.tsx";
import { formatTime, sessionTitle, vendorName } from "../format.ts";
import { useI18n } from "../i18n.ts";
import { Link, orgPath, RouteId, sessionPath, useRouter } from "../router.tsx";
import {
  readSessionFilter,
  SessionFilter,
  writeSessionFilter,
} from "../storage.ts";
import { StreamStatus, usePageVisible, useStream } from "../streams.ts";

type SessionPages = InfiniteData<ListSessionsResponse>;

/** Replaces or removes one session in cached session list pages. */
export function updateSessionPages(
  data: SessionPages | undefined,
  sessionId: string,
  next: Session | undefined,
): { data: SessionPages | undefined; found: boolean } {
  if (data === undefined) return { data, found: false };
  let found = false;
  const pages = data.pages.map((page) => {
    if (!page.sessions.some((s) => s.sessionId === sessionId)) return page;
    found = true;
    return {
      ...page,
      sessions:
        next === undefined
          ? page.sessions.filter((s) => s.sessionId !== sessionId)
          : page.sessions.map((s) => (s.sessionId === sessionId ? next : s)),
    };
  });
  return { data: found ? { ...data, pages } : data, found };
}

/**
 * Gives the tokens that a fetch has already received. Load more continues the
 * cached pages, so their tokens count; a refresh starts from the first page
 * again and learns its tokens afresh.
 */
function continuationTokens(context: {
  client: QueryClient;
  queryKey: QueryKey;
  pageParam?: unknown;
}): Set<string> {
  const tokens = new Set<string>();
  if (!context.pageParam) return tokens;
  const cached = context.client.getQueryData<SessionPages>(context.queryKey);
  for (const page of cached?.pages ?? []) {
    if (page.nextPageToken) tokens.add(page.nextPageToken);
  }
  return tokens;
}

/** The settled error state of a query, with the fetch metadata that marks it. */
type QueryFailure = Pick<
  Query["state"],
  | "status"
  | "error"
  | "errorUpdatedAt"
  | "errorUpdateCount"
  | "fetchFailureCount"
  | "fetchFailureReason"
  | "fetchMeta"
>;

function captureFailure(query: Query): QueryFailure {
  const { state } = query;
  return {
    status: state.status,
    error: state.error,
    errorUpdatedAt: state.errorUpdatedAt,
    errorUpdateCount: state.errorUpdateCount,
    fetchFailureCount: state.fetchFailureCount,
    fetchFailureReason: state.fetchFailureReason,
    fetchMeta: state.fetchMeta,
  };
}

/**
 * Whether the last "Show more" of a loaded list failed and the list is idle.
 * A refetch of the loaded pages succeeds without that page and clears the
 * failure with its retry, so it must not run until the page has loaded.
 */
function hasFailedContinuation(query: { state: Query["state"] }): boolean {
  return (
    query.state.status === "error" &&
    query.state.fetchStatus === "idle" &&
    query.state.data !== undefined &&
    query.state.fetchMeta?.fetchMore !== undefined
  );
}

/**
 * A settled refresh failure of a list with loaded pages. A continuation
 * fetch succeeds without refreshing those pages, so the refresh-failed
 * notice and its retry must survive that fetch until a refresh succeeds.
 */
function captureRefreshFailure(query: Query): QueryFailure | undefined {
  if (
    query.state.status !== "error" ||
    query.state.fetchStatus !== "idle" ||
    query.state.data === undefined ||
    hasFailedContinuation(query)
  ) {
    return undefined;
  }
  return captureFailure(query);
}

/** Whether the last loaded page names a page that the list does not hold. */
function hasNextPage(data: unknown): boolean {
  const pages = (data as SessionPages | undefined)?.pages;
  return Boolean(pages?.[pages.length - 1]?.nextPageToken);
}

function createSessionListOptions(
  transport: Transport,
  organizationId: string,
  filter: SessionFilter,
  userId: string | undefined,
) {
  const options = createInfiniteQueryOptions(
    SessionService.method.listSessions,
    {
      organizationId,
      pageSize: SESSION_PAGE_SIZE,
      pageToken: "",
      owner:
        filter === SessionFilter.Mine
          ? { case: "ownedByCaller", value: true }
          : { case: undefined },
    },
    {
      transport,
      pageParamKey: "pageToken",
      getNextPageParam: (last) => last.nextPageToken || undefined,
    },
  );

  // Query gives all pages in a fetch one signal. Keep the changes until Query
  // commits the whole result, including any older pages carried into Load more.
  let snapshot:
    | {
        signal: AbortSignal;
        isPending: () => boolean;
        refreshAfterCommit: () => void;
        lastPage?: ListSessionsResponse;
        changes: Map<string, Session | undefined>;
        // Nonempty continuation tokens that this fetch has received.
        tokens: Set<string>;
      }
    | undefined;
  return {
    recordChange(sessionId: string, session: Session | undefined) {
      if (snapshot?.isPending()) snapshot.changes.set(sessionId, session);
    },
    queryOptions: {
      ...options,
      async queryFn(context: Parameters<typeof options.queryFn>[0]) {
        if (snapshot?.signal !== context.signal) {
          const { signal, client, queryKey } = context;
          snapshot = {
            signal,
            isPending: () => {
              const status = client.getQueryState(queryKey)?.fetchStatus;
              return (
                !signal.aborted && status !== undefined && status !== "idle"
              );
            },
            refreshAfterCommit: () => {
              void client.invalidateQueries({
                queryKey,
                exact: true,
                type: "active",
                predicate: (query) =>
                  query.state.status === "success" &&
                  query.state.fetchStatus === "idle",
              });
            },
            changes: new Map(),
            tokens: continuationTokens(context),
          };
        }
        const pending = snapshot;
        const page = await options.queryFn(context);
        // Reject a repeated token before Query commits the page: the
        // continuation would loop over pages that the list already holds. The
        // tokens belong to one fetch, so a later healthy reload may reuse them.
        if (page.nextPageToken) {
          if (pending.tokens.has(page.nextPageToken)) {
            throw new ConnectError(
              "the list continuation token repeated",
              Code.Internal,
            );
          }
          pending.tokens.add(page.nextPageToken);
        }
        pending.lastPage = page;
        return page;
      },
      structuralSharing(oldData: unknown, newData: unknown) {
        let data = newData as SessionPages;
        // Only a fetch result contains a page returned by queryFn. Stream
        // writes go through this callback too, and keep the pending changes.
        const pending = snapshot;
        if (pending?.lastPage && data.pages.includes(pending.lastPage)) {
          snapshot = undefined;
          let missingSession = false;
          for (const [sessionId, session] of pending.changes) {
            const result = updateSessionPages(data, sessionId, session);
            data = result.data ?? data;
            missingSession ||=
              oldData === undefined &&
              !result.found &&
              session !== undefined &&
              (filter === SessionFilter.All || session.ownerUserId === userId);
          }
          if (missingSession) {
            // Invalidating during the uncached fetch reuses that fetch.
            // Wait for Query to commit the result before asking for a new page.
            queueMicrotask(pending.refreshAfterCommit);
          }
        }
        return options.structuralSharing(oldData, data);
      },
    },
  };
}

/**
 * Invalidates the cached session lists that match `queryKey`. A list that is
 * loading a further page ("Show more"), or has that load paused while the
 * browser is offline, is not cancelled: the default
 * invalidation would cancel that fetch and refetch only the cached pages, so
 * the user's click would append nothing. Such a list is invalidated without
 * cancelling and again once its continuation settles, which reloads it then.
 *
 * A list whose last "Show more" failed is reloaded too, and keeps the failure:
 * a successful reload of the loaded pages would make the list look complete
 * while the page is still missing, and drop the retry for it.
 */
async function reconcileSessionLists(
  queryClient: QueryClient,
  queryKey: QueryKey,
  predicate: (query: Query) => boolean = () => true,
): Promise<void> {
  const cache = queryClient.getQueryCache();
  const continuing = cache.findAll({ queryKey, predicate }).filter(
    (query) =>
      // A fetch paused by a lost connection keeps its continuation too.
      query.state.fetchStatus !== "idle" &&
      query.state.fetchMeta?.fetchMore !== undefined,
  );
  const failed = cache
    .findAll({ queryKey, predicate })
    .filter(hasFailedContinuation);
  const rest = (query: Query) =>
    predicate(query) && !continuing.includes(query) && !failed.includes(query);
  const pending = [
    queryClient.invalidateQueries({ queryKey, predicate: rest }),
  ];
  for (const query of failed) {
    pending.push(reloadKeepingFailedContinuation(query));
  }
  for (const query of continuing) {
    pending.push(
      queryClient.invalidateQueries(
        { queryKey, predicate: (other) => other === query },
        { cancelRefetch: false },
      ),
      settled(cache, query).then(() =>
        // A failed continuation keeps its error and retry for the user.
        query.state.status === "error"
          ? undefined
          : queryClient.invalidateQueries({
              queryKey,
              predicate: (other) => other === query,
            }),
      ),
    );
  }
  await Promise.all(pending);
}

/**
 * Reloads the loaded pages of a list whose last "Show more" failed, then puts
 * the failure back: the reload starts at the first page, so it succeeds
 * without the page that failed. The retry then requests the next page token
 * of the reloaded pages. A reload that fails keeps its own error, and a list
 * whose reloaded last page has no next token is complete, so neither gets the
 * old failure.
 *
 * Remove this when TanStack Query keeps a forward-page error through a
 * refetch of the loaded pages.
 */
async function reloadKeepingFailedContinuation(query: Query): Promise<void> {
  const failure = captureFailure(query);
  query.invalidate();
  // The list is static while its failed continuation waits for its retry, so
  // QueryClient invalidation skips it. Fetch the loaded pages directly.
  if (!query.isActive()) return;
  await query.fetch().catch(() => undefined);
  if (
    query.state.status === "success" &&
    query.state.fetchStatus === "idle" &&
    hasNextPage(query.state.data)
  ) {
    query.setState(failure);
  }
}

/**
 * Applies one watched row change to every cached session list that holds the
 * row. `setQueriesData` writes the data as a success, which clears a settled
 * failure of the same query: a failed Show more (its retry notice and Try
 * again action) or a failed background refresh. The write changes only rows,
 * so it does not answer either failure. Restore the failure of each query that
 * holds the row before the write, with the fetch metadata that marks a
 * forward-page error, so the loaded rows stay current and the retry still
 * requests the same page. A repeated snapshot of the cached row still clears
 * the error through the write while structural sharing keeps the data
 * reference, so membership is judged before the write.
 *
 * Scope: only queries that were settled in error with loaded data; lists
 * without a failure, and lists that do not hold the row, are unchanged.
 * Remove this when TanStack Query offers a data write that keeps the error
 * state of a query.
 */
function patchSessionLists(
  queryClient: QueryClient,
  queryKey: QueryKey,
  sessionId: string,
  next: Session | undefined,
): void {
  const failures: { query: Query; failure: QueryFailure }[] = [];
  for (const query of queryClient.getQueryCache().findAll({ queryKey })) {
    if (
      query.state.status === "error" &&
      query.state.fetchStatus === "idle" &&
      query.state.data !== undefined &&
      updateSessionPages(query.state.data as SessionPages, sessionId, next)
        .found
    ) {
      failures.push({ query, failure: captureFailure(query) });
    }
  }
  queryClient.setQueriesData<SessionPages>({ queryKey }, (data) => {
    const result = updateSessionPages(data, sessionId, next);
    return result.found ? result.data : undefined;
  });
  for (const { query, failure } of failures) {
    query.setState(failure);
  }
}

/** Resolves once `query` is no longer fetching or paused. */
function settled(cache: QueryCache, query: Query): Promise<void> {
  return new Promise((resolve) => {
    if (query.state.fetchStatus === "idle") return resolve();
    const unsubscribe = cache.subscribe((event) => {
      if (event.query === query && query.state.fetchStatus === "idle") {
        unsubscribe();
        resolve();
      }
    });
  });
}

/**
 * Keeps the cached session lists of an organization current with
 * WatchSessions while the page is visible. A new session reloads the list.
 * WatchSessions has no replay cursor, so each stream reloads the list once
 * its first response confirms the subscription: a reopened stream (after a
 * failure, a server rotation or a hidden page) and also the first one, which
 * can start from a fresh cached list that missed changes while the page was
 * closed.
 */
function useWatchSessions(
  organizationId: string,
  userId: string | undefined,
  filter: SessionFilter,
  lists: Record<SessionFilter, ReturnType<typeof createSessionListOptions>>,
) {
  const transport = useTransport();
  const queryClient = useQueryClient();
  const visible = usePageVisible();
  const key = `${organizationId}:${filter}`;
  const queryKey = createConnectQueryKey({
    schema: SessionService.method.listSessions,
    input: { organizationId },
    transport,
    cardinality: "infinite",
  });
  const activeKey = lists[filter].queryOptions.queryKey;
  return useStream(
    async (signal, onLive, onActivity) => {
      const client = createClient(SessionService, transport);
      let live = false;
      for await (const response of client.watchSessions(
        { organizationId },
        { signal },
      )) {
        if (signal.aborted) return;
        onActivity();
        // Only a response confirms the subscription; marking the stream
        // live earlier would reset the reconnect backoff on every attempt.
        if (!live) {
          live = true;
          onLive();
          const activeQuery = queryClient
            .getQueryCache()
            .find({ queryKey: activeKey });
          const restartInitialLoad =
            activeQuery !== undefined &&
            activeQuery.state.data === undefined &&
            activeQuery.state.fetchStatus !== "idle";
          if (restartInitialLoad) {
            // React Query reuses an in-flight fetch without cached data.
            // Cancel it so reconciliation starts after registration.
            void queryClient.cancelQueries({
              queryKey: activeKey,
              exact: true,
            });
          }
          void reconcileSessionLists(
            queryClient,
            queryKey,
            // A failed load keeps its error and retry until the user acts.
            (query) =>
              query.state.data !== undefined ||
              (query === activeQuery &&
                (query.state.status === "pending" || restartInitialLoad)),
          );
        }
        const event = response.event;
        if (event.case !== "session" && event.case !== "sessionDeleted") {
          continue;
        }
        const sessionId = event.value.sessionId;
        const next = event.case === "session" ? event.value : undefined;
        for (const list of Object.values(lists)) {
          list.recordChange(sessionId, next);
        }
        // Presence is judged against the selected list only. Another filter's
        // cache can hold the row while the selected list does not.
        const activeData = queryClient.getQueryData<SessionPages>(activeKey);
        const inActiveList = updateSessionPages(
          activeData,
          sessionId,
          next,
        ).found;
        patchSessionLists(queryClient, queryKey, sessionId, next);
        if (
          !inActiveList &&
          next !== undefined &&
          (filter === SessionFilter.All || next.ownerUserId === userId) &&
          activeData !== undefined
        ) {
          void reconcileSessionLists(queryClient, queryKey);
        }
      }
    },
    { enabled: visible, key },
  );
}

/** Route `SESSION_LIST`. */
export function SessionListPage() {
  const { organizationId, userId, leaveOnNotFound } = useOrg();
  const { navigate } = useRouter();
  const { lang, t } = useI18n();
  const [filter, setFilter] = useState(readSessionFilter);
  const transport = useTransport();
  const queryClient = useQueryClient();
  const formatNumber = useMemo(
    () => new Intl.NumberFormat(lang).format,
    [lang],
  );
  const lists = useMemo(
    () => ({
      [SessionFilter.Mine]: createSessionListOptions(
        transport,
        organizationId,
        SessionFilter.Mine,
        userId,
      ),
      [SessionFilter.All]: createSessionListOptions(
        transport,
        organizationId,
        SessionFilter.All,
        userId,
      ),
    }),
    [organizationId, transport, userId],
  );
  const configuredStaleTime =
    queryClient.getDefaultOptions().queries?.staleTime ?? 0;
  // The default callback accepts any Query at runtime; Query's generic
  // parameters do not relate its type to this list's infinite-query instance.
  const defaultStaleTime =
    typeof configuredStaleTime === "function"
      ? (configuredStaleTime as unknown as (
          query: unknown,
        ) => number | "static")
      : () => configuredStaleTime;
  const list = useInfiniteQuery({
    ...lists[filter].queryOptions,
    // A list whose last Show more failed is never stale, so no automatic
    // refetch replaces the loaded pages without the missing page, including
    // when its filter becomes selected again. Reconcile reloads it explicitly
    // and restores the failure.
    staleTime: (query) =>
      hasFailedContinuation(query) ? "static" : defaultStaleTime(query),
  });
  const listQueryKey = lists[filter].queryOptions.queryKey;
  const [preservedRefreshError, setPreservedRefreshError] = useState<unknown>();
  const fetchNextPage: typeof list.fetchNextPage = async (options) => {
    const query = queryClient
      .getQueryCache()
      .find({ queryKey: listQueryKey, exact: true });
    const failure =
      query === undefined ? undefined : captureRefreshFailure(query);
    if (failure !== undefined) setPreservedRefreshError(failure.error);
    const result = await list.fetchNextPage(options);
    if (
      failure !== undefined &&
      query !== undefined &&
      query.state.status === "success" &&
      query.state.fetchStatus === "idle"
    ) {
      query.setState(failure);
    }
    if (failure !== undefined) setPreservedRefreshError(undefined);
    return result;
  };
  // A continuation fetch keeps the previous refresh error in Query state
  // while it runs, but marks it as a forward-page failure. Keep the
  // refresh-failed notice visible until that fetch settles.
  const paginatedList =
    preservedRefreshError !== undefined &&
    list.error === preservedRefreshError &&
    list.isFetchNextPageError
      ? { ...list, isFetchNextPageError: false }
      : list;
  const watch = useWatchSessions(organizationId, userId, filter, lists);
  useEffect(() => {
    if (leaveOnNotFound(list.error)) return;
    leaveOnNotFound(watch.error);
  }, [list.error, watch.error, leaveOnNotFound]);

  const loadedSessions =
    !showsFullError(list) && list.data !== undefined
      ? list.data.pages.flatMap((p) => p.sessions)
      : undefined;
  const summary = useMemo(() => {
    let active = 0;
    let needsInput = 0;
    let paused = 0;
    let ended = 0;
    for (const s of loadedSessions ?? []) {
      switch (s.state) {
        case SessionState.WAITING_FOR_INPUT:
          needsInput++;
          break;
        case SessionState.PAUSING:
        case SessionState.PAUSED:
          paused++;
          break;
        case SessionState.ENDED:
          ended++;
          break;
        case SessionState.QUEUED:
        case SessionState.STARTING:
        case SessionState.RUNNING:
        case SessionState.RESUME_QUEUED:
        case SessionState.RESUMING:
          active++;
          break;
      }
    }
    return { active, needsInput, paused, ended };
  }, [loadedSessions]);

  return (
    <>
      <PageHeader
        title={t("nav.sessions")}
        description={t("sessions.description")}
        action={
          <Button
            onClick={() =>
              navigate(orgPath(RouteId.SessionNew, organizationId))
            }
          >
            {t("nav.newSession")}
          </Button>
        }
      />
      {loadedSessions !== undefined && loadedSessions.length > 0 ? (
        <StatGrid className="kpi-grid">
          <StatCard
            label={t("sessions.kpi.active")}
            value={formatNumber(summary.active)}
            detail={list.hasNextPage ? t("sessions.kpi.loadedOnly") : undefined}
          />
          <StatCard
            label={t("sessions.kpi.needsInput")}
            value={formatNumber(summary.needsInput)}
            detail={list.hasNextPage ? t("sessions.kpi.loadedOnly") : undefined}
          />
          <StatCard
            label={t("sessions.kpi.paused")}
            value={formatNumber(summary.paused)}
            detail={list.hasNextPage ? t("sessions.kpi.loadedOnly") : undefined}
          />
          <StatCard
            label={t("sessions.kpi.ended")}
            value={formatNumber(summary.ended)}
            detail={list.hasNextPage ? t("sessions.kpi.loadedOnly") : undefined}
          />
        </StatGrid>
      ) : null}
      <div className="toolbar toolbar-card">
        <SegmentedControl
          aria-label={t("sessions.filter")}
          value={filter}
          onValueChange={(value) => {
            const next =
              value === SessionFilter.All
                ? SessionFilter.All
                : SessionFilter.Mine;
            setFilter(next);
            writeSessionFilter(next);
          }}
        >
          <SegmentedControlItem value={SessionFilter.Mine}>
            {t("sessions.mine")}
          </SegmentedControlItem>
          <SegmentedControlItem value={SessionFilter.All}>
            {t("sessions.all")}
          </SegmentedControlItem>
        </SegmentedControl>
        <div className="toolbar-status">
          {watch.status === StreamStatus.Live ? (
            <StateBadge text={t("sessions.live")} tone={BadgeVariant.Success} />
          ) : null}
          {watch.status === StreamStatus.Reconnecting ? (
            <span className="muted" role="status">
              {t("sessions.reconnecting")}
            </span>
          ) : null}
        </div>
      </div>
      {watch.status === StreamStatus.Failed ? (
        // The cached list stays visible, but it no longer changes.
        <ErrorNotice
          title={t("chat.liveUpdatesStopped")}
          error={watch.error}
          onRetry={watch.retry}
        />
      ) : null}
      <QueryBoundary query={paginatedList} loading={t("sessions.loading")}>
        {(data) => {
          const sessions = data.pages.flatMap((p) => p.sessions);
          if (sessions.length === 0) {
            if (list.hasNextPage) {
              return (
                <Empty title={t("sessions.empty.loadedTitle")}>
                  {t("sessions.empty.loadedBody")}
                </Empty>
              );
            }
            return filter === SessionFilter.Mine ? (
              <Empty title={t("sessions.empty.mine")}>
                {t("sessions.empty.body")}{" "}
                <Link to={orgPath(RouteId.SessionNew, organizationId)}>
                  {t("sessions.empty.start")}
                </Link>
              </Empty>
            ) : (
              <Empty title={t("sessions.empty.all")} />
            );
          }
          return (
            <ul className="list" aria-label={t("nav.sessions")}>
              {sessions.map((s) => (
                <SessionRow
                  key={s.sessionId}
                  session={s}
                  own={s.ownerUserId === userId}
                />
              ))}
            </ul>
          );
        }}
      </QueryBoundary>
      <ListPagination query={{ ...paginatedList, fetchNextPage }} />
    </>
  );
}

function SessionRow({ session, own }: { session: Session; own: boolean }) {
  const i18n = useI18n();
  const { t, lang } = i18n;
  const deletion = scheduledDeletionText(session, i18n);
  const title = sessionTitle(session, t);
  const metadata = t(
    session.endedAt !== undefined ? "sessions.rowEnded" : "sessions.row",
    {
      vendor: vendorName(session.vendor, t),
      owner: own
        ? t("sessions.ownerYou")
        : session.ownerUserId || t("sessions.ownerOther"),
      created: formatTime(session.createdAt, lang),
      ended: formatTime(session.endedAt, lang),
    },
  );
  return (
    <li className="list-row">
      <div className="list-main">
        <Link
          to={sessionPath(session.organizationId, session.sessionId)}
          className="list-title"
          aria-label={`${title} · ${metadata} · ${shortIdText(session.sessionId)}`}
        >
          {title}
        </Link>
        <span className="muted">{metadata}</span>
        {deletion !== undefined ? (
          <span className="muted">{deletion}</span>
        ) : null}
      </div>
      <SessionStateBadge session={session} />
    </li>
  );
}
