// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import type { QueryClient, QueryKey } from "@tanstack/react-query";
import { useCallback, useEffect, useState } from "react";
import { type BoundaryQuery, isTerminalError } from "./components/ui.tsx";

interface TokenPage {
  nextPageToken: string;
}

interface PagedData {
  pages: readonly TokenPage[];
  pageParams: readonly unknown[];
}

function wasTokenUsed(token: string, pageParams: readonly unknown[]): boolean {
  return token !== "" && pageParams.includes(token);
}

export function hasRepeatedContinuation(data: PagedData | undefined): boolean {
  if (data === undefined) return false;
  const last = data.pages.at(-1);
  return (
    last !== undefined && wasTokenUsed(last.nextPageToken, data.pageParams)
  );
}

/**
 * The `getNextPageParam` of a list that has no used-token loop of its own: it
 * offers the next token unless the current chain already used it.
 */
export function getNextPageParam(
  last: TokenPage,
  _pages: readonly TokenPage[],
  _lastPageParam: unknown,
  pageParams: readonly unknown[],
): string | undefined {
  return wasTokenUsed(last.nextPageToken, pageParams)
    ? undefined
    : last.nextPageToken || undefined;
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

function isInvalidArgumentError(error: unknown): boolean {
  return error instanceof ConnectError && error.code === Code.InvalidArgument;
}

/** The part of a cached query that tells which request failed. */
interface QueryRequestState {
  state: {
    status: string;
    fetchMeta: { fetchMore?: { direction: string } } | null;
  };
}

/**
 * Whether the last request of the query failed on a later page.
 *
 * This is the state that `isFetchNextPageError` of the observer reports, but
 * read from the cached query, so an automatic refetch can ask it before it
 * starts.
 */
export function lastRequestFailedOnLaterPage(
  query: QueryRequestState,
): boolean {
  return (
    query.state.status === "error" &&
    query.state.fetchMeta?.fetchMore?.direction === "forward"
  );
}

/**
 * Suppresses automatic refresh while a retryable continuation error is visible.
 * A refresh reloads cached pages and can clear the error without retrying the token.
 */
function refetchUnlessRetryableLaterPageFailed(
  query: QueryRequestState & { state: { error: Error | null } },
): boolean {
  return (
    !lastRequestFailedOnLaterPage(query) || isTerminalError(query.state.error)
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
  query: QueryRequestState & {
    state: { data: PagedData | undefined; error: Error | null };
  },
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
function refetchUnlessContinuationFailed(
  query: QueryRequestState & {
    state: { data: PagedData | undefined; error: Error | null };
  },
): boolean {
  return (
    !lastRequestFailedOnLaterPage(query) &&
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
  getNextPageParam,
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

/** The part of an infinite query result that `useRejectedContinuation` reads. */
interface ContinuationRequestState {
  data: unknown;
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
export function useRejectedContinuation({
  data,
  dataUpdatedAt,
  error,
  isFetchNextPageError,
}: ContinuationRequestState): Error | null {
  const [rejection, setRejection] = useState<{
    data: unknown;
    dataUpdatedAt: number;
    error: Error;
  } | null>(null);
  const fresh =
    isFetchNextPageError && isInvalidArgumentError(error) ? error : null;
  if (fresh !== null && fresh !== rejection?.error) {
    setRejection({ data, dataUpdatedAt, error: fresh });
  }
  if (fresh !== null) return fresh;
  // A success replaces the update time, and another cached list has other data.
  return rejection !== null &&
    rejection.data === data &&
    rejection.dataUpdatedAt === dataUpdatedAt
    ? rejection.error
    : null;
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
  fetchNextPage: (options?: { cancelRefetch?: boolean }) => unknown;
  refetch: (options?: { cancelRefetch?: boolean }) => unknown;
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
   * repeated or rejected token.
   */
  retryLoadMore: () => void;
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

  // Several surfaces can observe one entry, and all of them run this effect
  // in the same commit. `cancelRefetch: false` joins the request that is in
  // flight instead of cancelling it and sending the same page again.
  //
  // `data` is a dependency because a response can arrive before React renders
  // the fetching state of the request before it. Then `hasNextPage` and
  // `isFetching` have the same values in two commits, and only the new page
  // tells the effect to request the page after it.
  useEffect(() => {
    if (
      enabled &&
      hasNextPage &&
      !isFetching &&
      !isFetchNextPageError &&
      !hasTerminalError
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
    fetchNextPage,
  ]);

  const continuationError = isFetchNextPageError ? query.error : null;
  const terminalLoadMoreError = isTerminalError(continuationError)
    ? continuationError
    : null;
  const rejection = useRejectedContinuation(query);
  const rejectedContinuation = rejection !== null;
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
      void refetch({ cancelRefetch: false });
    } else {
      void fetchNextPage({ cancelRefetch: false });
    }
  }, [fetchNextPage, loadMoreError, refetch, restartsFromFirstPage]);

  return {
    isIncomplete:
      terminalLoadMoreError === null &&
      data !== undefined &&
      (hasNextPage || repeatedContinuation),
    isLoadingMore: query.isFetchingNextPage,
    isContinuationRejected: !hasTerminalError && rejectedContinuation,
    loadMoreError,
    terminalLoadMoreError,
    retryLoadMore,
    error: laterPageFailed ? null : query.error,
  };
}

/**
 * Flattens the rows of every page and keeps one row for each ID. A change
 * between two page requests can repeat a row on the boundary of two pages.
 */
export function uniqueRows<T>(
  pages: ReadonlyArray<readonly T[]>,
  idOf: (row: T) => string,
): T[] {
  const byId = new Map<string, T>();
  for (const rows of pages) {
    for (const row of rows) byId.set(idOf(row), row);
  }
  return [...byId.values()];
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
