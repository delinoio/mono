// SPDX-License-Identifier: Apache-2.0
import type {
  DescMessage,
  DescMethodUnary,
  MessageInitShape,
  MessageShape,
} from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  createInfiniteQueryOptions,
  useTransport,
} from "@connectrpc/connect-query";
import {
  type InfiniteData,
  type Query,
  type QueryCache,
  type QueryClient,
  type QueryFilters,
  useInfiniteQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { useEffect } from "react";

/**
 * Page size of the lists that the pages read in one request. The server
 * lowers larger values to 200.
 */
export const LIST_PAGE_SIZE = 200;

/** The page of a list RPC that this app reads completely. */
interface ListPage<Item> {
  items: Item[];
  /** The continuation token; an empty string marks the last page. */
  nextPageToken: string;
}

/**
 * Whether a list that reads on with a button must hold that button back. A
 * refresh of the loaded pages holds the continuation token of its first page
 * until it finishes, and reading on with the cached token would cancel the
 * refresh or skip rows. An offline refresh is paused, not fetching, so only
 * `fetchStatus` covers both. After a failed refresh the list waits for its
 * retry.
 */
export function isReadOnBlocked(query: {
  fetchStatus: "fetching" | "paused" | "idle";
  isRefetchError: boolean;
}): boolean {
  return query.fetchStatus !== "idle" || query.isRefetchError;
}

/**
 * Whether the last loaded page of a list returned an empty token, which is the
 * only end of a list. A page can be empty and still have a next page, so a
 * list without rows is not an empty list before this. A repeated token does
 * not end the list either; it is a pagination failure.
 */
export function isListExhausted(
  data: { pages: readonly { nextPageToken: string }[] } | undefined,
): boolean {
  return data?.pages.at(-1)?.nextPageToken === "";
}

/** The state of a list that is read through all of its pages. */
export interface AllPages<Item> {
  /** Every item that has loaded, in server order, without duplicates. */
  items: Item[];
  /** The first page is still loading. */
  isPending: boolean;
  /** Any page request or refresh for this list is currently in flight. */
  isFetching: boolean;
  /**
   * When a page of the list last loaded, in milliseconds since the epoch, and
   * 0 before the first page.
   */
  updatedAt: number;
  /**
   * The first request failed, so no item has loaded. Retrying it reads the
   * list again from the first page.
   */
  error: unknown;
  /**
   * A refresh of a list that has loaded failed. The items stay and `refetch`
   * reads the list again from the first page.
   */
  refreshError: unknown;
  /** The list continues, so a later page is loading or has not loaded. */
  isLoadingMore: boolean;
  /**
   * The server ended the list with an empty token. A list without items shows
   * its empty state only then, because a page without items can have a next
   * page.
   */
  isExhausted: boolean;
  /**
   * A request for a later page failed. The items of the earlier pages stay
   * and `retryContinuation` resumes at the failed page.
   */
  continuationError: unknown;
  /** The number of failed requests of this query. */
  errorUpdateCount: number;
  refetch: () => Promise<unknown>;
  retryContinuation: () => Promise<unknown>;
}

type ListQuery = Pick<Query, "state">;

/** Optional React Query behavior overrides for `useAllPages`. */
interface AllPagesOptions {
  /**
   * Whether the list reads by itself. A gated list that waits for its retry
   * keeps its cached pages and retry action without reading when it enables.
   */
  enabled?: boolean;
  /** The request `page_size`. Defaults to `LIST_PAGE_SIZE`. */
  pageSize?: number;
  /**
   * Stop after the first page that returns items. The list then reads only
   * leading empty pages, and a nonempty last page can still have a next page.
   * Defaults to false, which reads every page.
   */
  stopAfterFirstNonEmptyPage?: boolean;
  staleTime?: number;
  refetchOnMount?:
    boolean | "always" | ((query: ListQuery) => boolean | "always");
  refetchOnReconnect?:
    boolean | "always" | ((query: ListQuery) => boolean | "always");
  refetchOnWindowFocus?:
    boolean | "always" | ((query: ListQuery) => boolean | "always");
}

/**
 * The failure of a chain whose last page returns a token that the chain has
 * already used. Following it would read a page again, forever for a cycle.
 * `DataLoss` keeps the generic error text and is not an ended session, so the
 * notice offers a retry.
 */
export const REPEATED_TOKEN_ERROR = new ConnectError(
  "The server returned a page token that the list already used.",
  Code.DataLoss,
);

/**
 * Whether `token` is a continuation that the chain of `usedParams` has used:
 * the page parameters of the loaded pages, which start with the empty token of
 * the first page. An empty token ends the list and is never a repeat.
 */
function isRepeatedToken(token: string, usedParams: readonly unknown[]) {
  return token !== "" && usedParams.includes(token);
}

/**
 * The `getNextPageParam` of a list that reads on with a button. Like
 * `useAllPages`, it returns no next page for a token that the chain has
 * already used, so the button never requests that cursor again. `hasRepeatedToken`
 * reports the same chain to the notice.
 */
export function getNextUnusedPageParam(
  last: { nextPageToken: string },
  _pages: unknown[],
  _lastParam: unknown,
  usedParams: unknown[],
): string | undefined {
  const token = last.nextPageToken;
  return token === "" || isRepeatedToken(token, usedParams) ? undefined : token;
}

/**
 * Whether the last loaded page of a list returned a token that the chain has
 * already used. The chain cannot finish, so the list shows a pagination
 * failure and the retry reads it again from the first page.
 */
export function hasRepeatedToken(
  data:
    | {
        pages: readonly { nextPageToken: string }[];
        pageParams: readonly unknown[];
      }
    | undefined,
): boolean {
  if (data === undefined) return false;
  const last = data.pages.at(-1);
  return (
    last !== undefined && isRepeatedToken(last.nextPageToken, data.pageParams)
  );
}

function isFailedContinuation(query: ListQuery): boolean {
  return (
    query.state.status === "error" &&
    query.state.fetchMeta?.fetchMore?.direction === "forward"
  );
}

/**
 * An automatic refetch starts at page one and can clear a continuation error.
 * Keep waiting for the user's retry while the cached query has a failed later
 * page. TanStack Query marks that failure with the `forward` direction of
 * `fetchMore`, as it does for `isFetchNextPageError`.
 *
 * A chain that ended with a repeated token is a successful query, but it shows
 * the same continuation notice, whose retry reads the list again. A lifecycle
 * refetch would replace the loaded rows and clear the notice without the
 * user's choice, so that chain waits for the retry too. `endsRepeated` reports
 * whether the cached data of the query ended with a repeated token.
 */
function canRefetchListOnLifecycle(
  query: ListQuery,
  endsRepeated: (data: unknown) => boolean,
): boolean {
  return !(isFailedContinuation(query) || endsRepeated(query.state.data));
}

// Home, Billing and remounted lists can observe the same query. Key the
// recovery snapshot by the cache entry so it follows the request scope and
// cannot outlive that entry or appear in a different list.
const recoveryPages = new WeakMap<ListQuery, InfiniteData<unknown>>();

// Queries whose failed continuation the user will retry while a mutation has
// already invalidated the list. A failed later page is itself invalidated, so
// a later invalidation leaves no state change; once the continuation retry
// succeeds, the successful fetch clears that flag. Keep the pending refresh
// here until the retry finishes and then read the list from the first page.
const pendingContinuationRefreshes = new WeakMap<ListQuery, () => void>();

function keepPendingContinuationRefresh(cache: QueryCache, query: ListQuery) {
  if (pendingContinuationRefreshes.has(query)) return;
  const unsubscribe = cache.subscribe((event) => {
    if (event.query !== query) return;
    if (
      event.type === "removed" ||
      (event.type === "updated" && query.state.status === "success")
    ) {
      pendingContinuationRefreshes.get(query)?.();
      pendingContinuationRefreshes.delete(query);
    }
  });
  pendingContinuationRefreshes.set(query, unsubscribe);
}

function takePendingContinuationRefresh(query: ListQuery): boolean {
  const unsubscribe = pendingContinuationRefreshes.get(query);
  if (unsubscribe === undefined) return false;
  unsubscribe();
  pendingContinuationRefreshes.delete(query);
  return true;
}

/**
 * Marks matching cached lists whose later page failed so that their next
 * successful continuation retry reads the list again from the first page.
 * Call this before invalidating a list after a mutation: an invalidated list
 * with a failed later page waits for the user's retry, and a mutation that
 * runs meanwhile would otherwise be lost when that retry completes the old
 * pages.
 */
export function markFailedContinuationRefresh(
  queryClient: QueryClient,
  filters: QueryFilters,
): void {
  const cache = queryClient.getQueryCache();
  for (const query of cache.findAll(filters)) {
    if (isFailedContinuation(query) && !query.isActive()) {
      keepPendingContinuationRefresh(cache, query);
    }
  }
}

function keepRecoveryPages<Page>(
  cache: QueryCache,
  query: ListQuery,
  data: InfiniteData<Page>,
  nextToken: (page: Page) => string,
) {
  if (recoveryPages.has(query)) return;
  recoveryPages.set(query, data);
  // Clear even when the replacement finishes without a mounted observer.
  const unsubscribe = cache.subscribe((event) => {
    if (event.query !== query) return;
    const state = query.state;
    const chain = state.data as InfiniteData<Page> | undefined;
    const last = chain?.pages.at(-1);
    if (
      event.type === "removed" ||
      (event.type === "updated" &&
        (chain === undefined ||
          (state.status === "success" &&
            state.fetchStatus === "idle" &&
            last !== undefined &&
            nextToken(last) === "")))
    ) {
      recoveryPages.delete(query);
      unsubscribe();
    }
  });
}

/**
 * Reads a list RPC that returns `page_token` pages until the server returns an
 * empty `next_page_token`, so that a list with more than one page of items
 * shows every item. Every page request keeps the request scope of the first
 * page and the page size of `LIST_PAGE_SIZE`; only `page_token` changes.
 *
 * `itemKey` identifies an item: the helper drops an item whose key an earlier
 * page already delivered, because a page boundary can move while the list
 * changes.
 */
export function useAllPages<I extends DescMessage, O extends DescMessage, Item>(
  schema: DescMethodUnary<I, O>,
  scope: Omit<MessageInitShape<I>, "pageToken" | "pageSize">,
  read: (response: MessageShape<O>) => ListPage<Item>,
  itemKey: (item: Item) => string,
  options?: AllPagesOptions,
): AllPages<Item> {
  const enabled = options?.enabled ?? true;
  const pageSize = options?.pageSize ?? LIST_PAGE_SIZE;
  const stopAfterFirstNonEmptyPage =
    options?.stopAfterFirstNonEmptyPage ?? false;
  const cache = useQueryClient().getQueryCache();
  const transport = useTransport();
  const endsRepeated = (cachedData: unknown) => {
    const chain = cachedData as InfiniteData<MessageShape<O>> | undefined;
    return hasRepeatedToken(
      chain && { pages: chain.pages.map(read), pageParams: chain.pageParams },
    );
  };
  const canRefetchOnLifecycle = (cached: ListQuery) =>
    !recoveryPages.has(cached) &&
    canRefetchListOnLifecycle(cached, endsRepeated);
  // A gated list that waits for its retry must not read from the first page
  // when its caller enables it: TanStack Query refetches an observer whose
  // `enabled` turns on while its cached chain is invalidated or stale. Keep
  // that observer disabled while the chain waits, so the cached pages and
  // retry action stay; the explicit retry works and enables the observer
  // again once the chain resumes.
  const enabledWhenReady = (cached: ListQuery) =>
    enabled && canRefetchOnLifecycle(cached);
  // Every list request has a pageToken field. Widen the descriptor for the
  // options factory because its generic key constraint cannot infer that field.
  const listOptions = createInfiniteQueryOptions<DescMessage, O, "pageToken">(
    schema,
    { ...scope, pageSize, pageToken: "" },
    {
      transport,
      pageParamKey: "pageToken",
      // A repeated token has no next page: the chain failed, see below.
      getNextPageParam: (last, _pages, _lastParam, usedParams) => {
        const page = read(last);
        const token = page.nextPageToken;
        return token === "" ||
          isRepeatedToken(token, usedParams) ||
          (stopAfterFirstNonEmptyPage && page.items.length > 0)
          ? undefined
          : token;
      },
    },
  );
  const query = useInfiniteQuery({
    ...listOptions,
    enabled: options?.enabled === undefined ? enabled : enabledWhenReady,
    ...(options?.staleTime !== undefined
      ? { staleTime: options.staleTime }
      : {}),
    refetchOnMount: options?.refetchOnMount ?? canRefetchOnLifecycle,
    refetchOnReconnect: options?.refetchOnReconnect ?? canRefetchOnLifecycle,
    refetchOnWindowFocus:
      options?.refetchOnWindowFocus ?? canRefetchOnLifecycle,
  });
  const {
    data,
    dataUpdatedAt,
    errorUpdateCount,
    hasNextPage,
    fetchStatus,
    isFetchNextPageError,
    isRefetchError,
    fetchNextPage,
    refetch,
  } = query;
  // The last loaded page returned a token that an earlier request of the
  // chain already used. The chain cannot finish, so it is a pagination
  // failure: the loaded items stay and the retry reads from the first page.
  const lastPage = data?.pages.at(-1);
  const repeatedToken =
    lastPage !== undefined &&
    isRepeatedToken(read(lastPage).nextPageToken, data?.pageParams ?? []);
  // Read the next page as soon as the previous one has loaded. A failed page
  // stops the loop until the user retries it, so a failing server is not
  // called in a tight loop. A failed refresh stops it too until the retry.
  // Wait for an offline refresh to resume and settle. A refresh can also
  // start after render, so the continuation call must preserve that fetch.
  // A fast response can update the data without a render in the fetching state.
  // A refresh that cancels an active continuation can also settle with a page
  // identical to the cached one. Structural sharing then keeps `data` and every
  // other input unchanged, so `dataUpdatedAt` reruns the effect to resume the
  // continuation from the token that the refresh returned. Failures set
  // `isRefetchError` or `isFetchNextPageError`, which stop the loop, so this
  // input cannot start a retry loop.
  useEffect(() => {
    if (
      enabled &&
      hasNextPage &&
      !repeatedToken &&
      fetchStatus === "idle" &&
      !isFetchNextPageError &&
      !isRefetchError
    ) {
      void fetchNextPage({ cancelRefetch: false });
    }
  }, [
    enabled,
    data,
    dataUpdatedAt,
    hasNextPage,
    repeatedToken,
    fetchStatus,
    isFetchNextPageError,
    isRefetchError,
    fetchNextPage,
  ]);

  const cached = cache.find({ queryKey: listOptions.queryKey, exact: true });
  const recovery = cached && (recoveryPages.get(cached) as typeof data);
  // Use the previous chain for display while the query loads or retries the
  // replacement. Paging and notices still follow the current query data.
  const shown = recovery ?? data;
  const seen = new Set<string>();
  const items: Item[] = [];
  for (const page of shown?.pages ?? []) {
    for (const item of read(page).items) {
      const id = itemKey(item);
      if (!seen.has(id)) {
        seen.add(id);
        items.push(item);
      }
    }
  }
  return {
    items,
    // A recovery still shows the rows of the failed chain, whose end the
    // server has not reported.
    isExhausted:
      recovery === undefined &&
      isListExhausted(data && { pages: data.pages.map(read) }),
    isPending: query.isPending,
    isFetching: fetchStatus === "fetching",
    updatedAt: dataUpdatedAt,
    error: query.isLoadingError ? query.error : undefined,
    errorUpdateCount,
    // TanStack Query reports a failed next page as `isFetchNextPageError` and
    // not as `isRefetchError` (the observer excludes it), so the two errors
    // are distinct and a failed refresh is never also the continuation error.
    refreshError: isRefetchError ? query.error : undefined,
    // After a failed refresh the cache can still hold the token of its last
    // loaded page, but the effect above pauses until the retry, so nothing
    // is loading.
    isLoadingMore:
      enabled &&
      hasNextPage &&
      !repeatedToken &&
      !isFetchNextPageError &&
      !isRefetchError,
    continuationError: isFetchNextPageError
      ? query.error
      : repeatedToken && !isRefetchError
        ? REPEATED_TOKEN_ERROR
        : undefined,
    refetch: () => refetch({ cancelRefetch: false }),
    // The token of a repeated chain cannot be requested again, so the retry
    // reads the list again from the first page. The loaded items stay until
    // the whole new chain has loaded. A retry of a later page that failed
    // resumes at that page.
    retryContinuation: () => {
      if (!repeatedToken) {
        const refreshAfterRetry =
          cached !== undefined && takePendingContinuationRefresh(cached);
        const retry = fetchNextPage({ cancelRefetch: false });
        if (!refreshAfterRetry) return retry;
        const restorePendingRefresh = () => {
          if (cached !== undefined && isFailedContinuation(cached)) {
            keepPendingContinuationRefresh(cache, cached);
          }
        };
        return retry.then(
          (result) => {
            if (result.isError) {
              restorePendingRefresh();
              return result;
            }
            return refetch({ cancelRefetch: false });
          },
          (error: unknown) => {
            restorePendingRefresh();
            throw error;
          },
        );
      }
      if (cached !== undefined && data !== undefined) {
        keepRecoveryPages(cache, cached, data, (page) => {
          const listPage = read(page);
          // A chain that stops after the first page with items ends even
          // when that page returns a continuation token.
          return stopAfterFirstNonEmptyPage && listPage.items.length > 0
            ? ""
            : listPage.nextPageToken;
        });
      }
      return refetch({ cancelRefetch: false });
    },
  };
}
