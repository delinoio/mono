// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import type {
  QueryClient,
  QueryFunction,
  QueryKey,
} from "@tanstack/react-query";
import { useCallback, useEffect } from "react";
import type { BoundaryQuery } from "./components/ui.tsx";
import { isTerminalError } from "../../../src/shared/errors.ts";
import {
  hasRepeatedContinuation,
  nextPageTokenUnlessRepeated,
} from "../../../src/shared/pagination.ts";

interface TokenPage {
  nextPageToken: string;
}

interface PagedData {
  pages: readonly TokenPage[];
  pageParams: readonly unknown[];
}

function isPagedData(data: unknown): data is PagedData {
  if (typeof data !== "object" || data === null) return false;
  return (
    "pages" in data &&
    Array.isArray(data.pages) &&
    "pageParams" in data &&
    Array.isArray(data.pageParams)
  );
}

/**
 * Stands for a successful response that repeats a continuation token already
 * used in the list. A plain error, so `ErrorNotice` offers **Try again**, which
 * restarts from the first page instead of sending the token again.
 */
export const repeatedContinuationError = new Error(
  "Repeated list continuation token",
);

/**
 * Stands for a continuation request that the server rejected with
 * `invalid_argument`. A plain error, like `repeatedContinuationError`, so
 * `ErrorNotice` offers **Try again**: the rejected token is stale, and the
 * retry starts from the first page instead of sending it again.
 */
export const rejectedContinuationError = new Error(
  "Rejected list continuation token",
);

function isInvalidArgumentError(error: unknown): error is ConnectError {
  return error instanceof ConnectError && error.code === Code.InvalidArgument;
}

const continuationRejections = new WeakSet<object>();

/**
 * The rejected continuation tokens, by the cached data that holds the token. A
 * restart that fails clears which request failed, so the query no longer shows
 * the rejection. It is kept here, and not in a component, because every
 * observer of a cached list must see it, also one that mounts after that
 * restart. An entry goes away with its data.
 */
const rejections = new WeakMap<
  object,
  { dataUpdatedAt: number; error: Error }
>();

/**
 * Tags `invalid_argument` failures of a continuation page so
 * `rejectedContinuationOf` also sees a refresh that rejects a continuation.
 * A refresh runs as one query fetch without `fetchMore`, so the query state
 * does not say which page failed.
 */
export function markContinuationRejections<
  Page,
  Key extends QueryKey,
  PageParam,
>(
  queryFn: QueryFunction<Page, Key, PageParam>,
  initialPageParam: PageParam,
): QueryFunction<Page, Key, PageParam> {
  return async (context) => {
    try {
      return await queryFn(context);
    } catch (error) {
      if (
        context.pageParam !== initialPageParam &&
        isInvalidArgumentError(error)
      ) {
        continuationRejections.add(error);
      }
      throw error;
    }
  };
}

/** The part of a cached query that tells which request failed. */
interface QueryRequestState {
  state: {
    status: string;
    fetchMeta: { fetchMore?: { direction: string } } | null;
    data: PagedData | undefined;
    dataUpdatedAt: number;
    error: Error | null;
    errorUpdatedAt: number;
  };
}

/** The state of a blocked query when an invalidation asked for a refresh. */
interface SupersededContinuation {
  status: string;
  dataUpdatedAt: number;
  error: Error | null;
  errorUpdatedAt: number;
}

/**
 * The queries whose blocked continuation was superseded by an invalidation.
 * A failed query state is already invalidated, so `invalidateQueries` cannot
 * distinguish the older failure from a later write. Keep the invalidation
 * mark beside the query and drop it once the query state changes.
 */
const supersededContinuations = new WeakMap<object, SupersededContinuation>();

/**
 * Lets a later invalidation refresh a cached list from the first page even
 * while its failed continuation or repeated token would suppress automatic
 * refreshes. Call it before invalidating the queries of a service after a
 * successful write.
 */
export function supersedeContinuationFailures(
  queryClient: QueryClient,
  queryKey: QueryKey,
): void {
  for (const query of queryClient.getQueryCache().findAll({ queryKey })) {
    if (!isPagedData(query.state.data)) continue;
    // The cache stores untyped queries; the pagination options shape a list query.
    const list = query as unknown as QueryRequestState;
    if (refetchUnlessContinuationFailed(list)) continue;
    supersededContinuations.set(query, {
      status: query.state.status,
      dataUpdatedAt: query.state.dataUpdatedAt,
      error: query.state.error,
      errorUpdatedAt: query.state.errorUpdatedAt,
    });
  }
}

function invalidationSupersedesContinuation(query: QueryRequestState): boolean {
  const superseded = supersededContinuations.get(query);
  if (superseded === undefined) return false;
  const { state } = query;
  if (
    state.status === superseded.status &&
    state.dataUpdatedAt === superseded.dataUpdatedAt &&
    state.error === superseded.error &&
    state.errorUpdatedAt === superseded.errorUpdatedAt
  ) {
    return true;
  }
  supersededContinuations.delete(query);
  return false;
}

/**
 * Updates the cached pages of an infinite query without marking a failed
 * request as a success.
 *
 * Workaround: TanStack Query's `setQueryData` clears an error and updates
 * `dataUpdatedAt` even when the updater returns the same data
 * (TanStack/query#12443), and replacing the pages drops a continuation
 * rejection recorded for the previous data object. Until the cache can apply
 * an in-place data edit that preserves the failed query state, change only
 * `data` and carry the rejection to the new data identity with its original
 * update time. An updater that returns the cached data leaves the query
 * unchanged. Remove this helper when `setQueryData` preserves failed state.
 */
export function updateCachedPages<TData extends object>(
  queryClient: QueryClient,
  queryKey: QueryKey,
  update: (data: TData) => TData,
): void {
  const query = queryClient
    .getQueryCache()
    .find<TData, Error, TData>({ queryKey, exact: true });
  const current = query?.state.data;
  if (query === undefined || current === undefined) return;
  const next = update(current);
  if (next === current) return;
  const rejection = rejections.get(current);
  if (rejection !== undefined) {
    rejections.delete(current);
    rejections.set(next, rejection);
  }
  query.setState({ data: next });
}

/**
 * Whether the last request of the query failed on a later page.
 *
 * This is the state that `isFetchNextPageError` of the observer reports, but
 * read from the cached query, so an automatic refetch can ask it before it
 * starts. A refresh that rejects a continuation is also a later-page failure.
 */
export function lastRequestFailedOnLaterPage(
  query: QueryRequestState,
): boolean {
  return (
    query.state.status === "error" &&
    (query.state.fetchMeta?.fetchMore?.direction === "forward" ||
      (query.state.error !== null &&
        isInvalidArgumentError(query.state.error) &&
        continuationRejections.has(query.state.error)))
  );
}

/**
 * Whether an automatic refresh would replay cached pages and could send a
 * rejected continuation token again. A one-page refresh reads only the first
 * page; a multi-page refresh derives the next parameter from the new first
 * page.
 */
function replaySendsRejectedContinuation(query: QueryRequestState): boolean {
  if (isTerminalError(query.state.error)) return false;
  const data = query.state.data;
  if (data === undefined || data.pages.length <= 1) return false;
  const rejection = rejections.get(data);
  if (rejection?.dataUpdatedAt === query.state.dataUpdatedAt) return true;
  return (
    query.state.error !== null &&
    isInvalidArgumentError(query.state.error) &&
    continuationRejections.has(query.state.error)
  );
}

/**
 * Suppresses automatic refresh while a retryable continuation error is visible.
 * A refresh reloads cached pages and can clear the error without retrying the token.
 */
function refetchUnlessRetryableLaterPageFailed(
  query: QueryRequestState,
): boolean {
  if (isTerminalError(query.state.error)) return true;
  return (
    !lastRequestFailedOnLaterPage(query) &&
    !replaySendsRejectedContinuation(query)
  );
}

/**
 * Suppresses automatic refresh like `refetchUnlessRetryableLaterPageFailed`,
 * and also while the loaded pages end with a repeated continuation token, for
 * a list that the user pages by hand. A refresh replays the cached token chain
 * and cannot clear the repeated token on its own. A terminal full refresh error
 * can still retry.
 */
export function refetchUnlessRetryableOrRepeated(
  query: QueryRequestState,
): boolean {
  return (
    refetchUnlessRetryableLaterPageFailed(query) &&
    (!hasRepeatedContinuation(query.state.data) ||
      isTerminalError(query.state.error))
  );
}

/**
 * Lets React Query refetch the entry on its own trigger (window focus,
 * reconnect, mount of an observer) unless a later page failed or the
 * server returned a repeated continuation token.
 *
 * A refetch that succeeds can clear a later-page error and let
 * `useFollowAllPages` request the failed page before the user retries.
 * Keep the loaded pages and notice until the user retries or the list is
 * invalidated. A terminal full refresh can still retry on these triggers.
 */
function refetchUnlessContinuationFailed(query: QueryRequestState): boolean {
  if (invalidationSupersedesContinuation(query)) return true;
  return (
    !lastRequestFailedOnLaterPage(query) &&
    !replaySendsRejectedContinuation(query) &&
    (!hasRepeatedContinuation(query.state.data) ||
      isTerminalError(query.state.error))
  );
}

/**
 * Options for an infinite query of a `page_token` list.
 * Apply them to `useInfiniteQuery` and pass the query to
 * `useFollowAllPages`.
 */
export const FOLLOW_ALL_PAGES_OPTIONS = {
  pageParamKey: "pageToken",
  getNextPageParam: nextPageTokenUnlessRepeated,
  refetchOnWindowFocus: refetchUnlessContinuationFailed,
  refetchOnReconnect: refetchUnlessContinuationFailed,
  refetchOnMount: refetchUnlessContinuationFailed,
} as const;

/**
 * Cancel an uncached list fetch before invalidating after a successful write.
 * Invalidation can reuse a pending fetch when it has no cached data.
 */
export function cancelUncachedList(
  queryClient: QueryClient,
  queryKey: QueryKey,
  { exact = true } = {},
): Promise<void> {
  return queryClient.cancelQueries({
    queryKey,
    exact,
    fetchStatus: "fetching",
    predicate: (query) => query.state.data === undefined,
  });
}

/** The part of an infinite query result that `rejectedContinuationOf` reads. */
interface ContinuationRequestState {
  data: object | undefined;
  dataUpdatedAt: number;
  error: Error | null;
  isFetchNextPageError: boolean;
}

/**
 * The `invalid_argument` error with which the server rejected the continuation
 * token of the loaded pages, or null. The same token fails the same way, so the
 * caller must not send it again and offers a restart from the first page
 * instead. The rejection lasts until a request succeeds: a restart that fails
 * resets which request failed and keeps the pages that hold the rejected token.
 */
export function rejectedContinuationOf({
  data,
  dataUpdatedAt,
  error,
  isFetchNextPageError,
}: ContinuationRequestState): Error | null {
  // Only a later page can fail here, so the list has data.
  if (data === undefined) return null;
  if (
    error !== null &&
    isInvalidArgumentError(error) &&
    (isFetchNextPageError || continuationRejections.has(error))
  ) {
    // Safe during render: every observer writes the same entry.
    rejections.set(data, { dataUpdatedAt, error });
    return error;
  }
  // A success can keep the data object, but it replaces the update time.
  const rejection = rejections.get(data);
  return rejection?.dataUpdatedAt === dataUpdatedAt ? rejection.error : null;
}

/** The part of an infinite query result that `useFollowAllPages` reads. */
export interface PagedQuery {
  data: PagedData | undefined;
  dataUpdatedAt: number;
  error: Error | null;
  hasNextPage: boolean;
  isFetching: boolean;
  isFetchingNextPage: boolean;
  isFetchNextPageError: boolean;
  fetchNextPage: (options?: { cancelRefetch?: boolean }) => Promise<unknown>;
  refetch: (options?: { cancelRefetch?: boolean }) => Promise<unknown>;
}

/** The completeness of a list that the console reads page by page. */
export interface FollowedPages {
  /**
   * Whether the console can show loaded rows while more pages remain.
   */
  isIncomplete: boolean;
  /** Whether the console is loading a later page now. */
  isLoadingMore: boolean;
  /**
   * Whether the server rejected the continuation token of the loaded pages, so
   * a control that requests the next page must not send it again.
   */
  isContinuationRejected: boolean;
  /**
   * A transient later-page failure, a repeated continuation token or a
   * continuation token that the server rejected.
   */
  loadMoreError: Error | null;
  /**
   * Retries the failed page, or refreshes from the first page after a
   * repeated or rejected token. Returns the request so a retry control can
   * stay pending until it settles.
   */
  retryLoadMore: () => Promise<unknown> | void;
  /** The terminal error of the last later-page request. */
  terminalLoadMoreError: Error | null;
  /** The full-list error, excluding transient later-page errors. */
  error: Error | null;
}

/**
 * Follows the continuation token of an infinite query until the response has
 * none, so the list holds every row and a row that sorts after the first page
 * (the control plane lists in ascending ID order, so a new row is last) is
 * reachable.
 *
 * A failed later-page request stops the loop. A transient error leaves the
 * list incomplete and lets the user retry from the last loaded page. A
 * terminal error replaces the list. Automatic refetch triggers leave the
 * failed query in place (see `FOLLOW_ALL_PAGES_OPTIONS`). A repeated token
 * also leaves the list incomplete, but its retry starts at the first page. So
 * does a token that the server rejects with `invalid_argument`: the same
 * token fails the same way, so the retry refreshes the loaded pages from the
 * first page and follows the new token.
 * A terminal full refresh also stops paging until a refresh succeeds.
 */
export function useFollowAllPages(
  query: PagedQuery,
  enabled = true,
): FollowedPages {
  const {
    data,
    hasNextPage,
    isFetching,
    isFetchNextPageError,
    fetchNextPage,
    refetch,
  } = query;
  const hasTerminalError = isTerminalError(query.error);
  const repeatedContinuation = hasRepeatedContinuation(data);
  const rejection = rejectedContinuationOf(query);
  const rejectedContinuation = rejection !== null;

  // Several surfaces can observe one entry, and all of them run this effect
  // in the same commit. `cancelRefetch: false` joins the request that is in
  // flight instead of cancelling it and sending the same page again.
  //
  // `data` is a dependency because a response can arrive before React renders
  // the fetching state of the request before it. Then `hasNextPage` and
  // `isFetching` have the same values in two commits, and only the new page
  // tells the effect to request the page after it.
  //
  // A failed restart after a rejected token leaves `isFetchNextPageError`
  // unset while the cached pages still offer that token, so the rejection
  // itself must stop the loop.
  useEffect(() => {
    if (
      enabled &&
      hasNextPage &&
      !isFetching &&
      !isFetchNextPageError &&
      !hasTerminalError &&
      !rejectedContinuation
    ) {
      void fetchNextPage({ cancelRefetch: false });
    }
  }, [
    data,
    enabled,
    hasNextPage,
    isFetching,
    isFetchNextPageError,
    hasTerminalError,
    rejectedContinuation,
    fetchNextPage,
  ]);

  const continuationError = isFetchNextPageError ? query.error : null;
  const terminalLoadMoreError = isTerminalError(continuationError)
    ? continuationError
    : null;
  const loadMoreError = hasTerminalError
    ? null
    : repeatedContinuation
      ? repeatedContinuationError
      : rejectedContinuation
        ? rejectedContinuationError
        : continuationError;
  const restartsFromFirstPage = repeatedContinuation || rejectedContinuation;
  // Only the failed request decides what stays out of the full-list error. A
  // continuation notice does not: a restart after a repeated or rejected token
  // can fail on the first page while the cached pages still hold that token.
  // The query keeps the rejected error while the restart is in flight, so that
  // error is not a failed refresh either.
  const laterPageFailed =
    !hasTerminalError &&
    (isFetchNextPageError || (rejection !== null && query.error === rejection));

  const retryLoadMore = useCallback(() => {
    if (loadMoreError === null) return;
    if (restartsFromFirstPage) {
      return refetch({ cancelRefetch: false });
    }
    return fetchNextPage({ cancelRefetch: false });
  }, [fetchNextPage, loadMoreError, refetch, restartsFromFirstPage]);

  return {
    isIncomplete:
      terminalLoadMoreError === null &&
      data !== undefined &&
      (hasNextPage ||
        repeatedContinuation ||
        (!hasTerminalError && rejectedContinuation)),
    isLoadingMore: query.isFetchingNextPage,
    isContinuationRejected: !hasTerminalError && rejectedContinuation,
    loadMoreError,
    terminalLoadMoreError,
    retryLoadMore,
    error: laterPageFailed ? null : query.error,
  };
}

/**
 * Uses the full-list error for `QueryBoundary`. A transient later-page error
 * stays with the loaded rows and its retry in `MorePagesNotice`.
 */
export function boundaryOf<TData>(
  query: {
    data: TData | undefined;
    isPending: boolean;
    isFetching: boolean;
    refetch: () => unknown;
  },
  pages: Pick<FollowedPages, "error">,
): BoundaryQuery<TData> {
  return {
    data: query.data,
    error: pages.error,
    isPending: query.isPending,
    isFetching: query.isFetching,
    refetch: query.refetch,
  };
}
