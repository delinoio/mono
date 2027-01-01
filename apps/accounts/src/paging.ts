// SPDX-License-Identifier: Apache-2.0
import type {
  DescMessage,
  DescMethodUnary,
  MessageInitShape,
  MessageShape,
} from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { useInfiniteQuery } from "@connectrpc/connect-query";
import type {
  InfiniteData,
  Query,
  UseInfiniteQueryResult,
} from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { LIST_PAGE_SIZE } from "./api.ts";

/** The page of a list RPC that this app reads completely. */
export interface ListPage<Item> {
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

/** Optional React Query behavior overrides for `useAllPages`. */
export interface AllPagesOptions {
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
  refetchOnMount?: boolean | "always" | ((query: Query) => boolean | "always");
  refetchOnReconnect?:
    boolean | "always" | ((query: Query) => boolean | "always");
  refetchOnWindowFocus?:
    boolean | "always" | ((query: Query) => boolean | "always");
}

/**
 * `useInfiniteQuery` with the page parameter fixed to the `pageToken` request
 * field. The generic signature of connect-query constrains the parameter key
 * by the request type, which cannot be expressed for an arbitrary list RPC
 * here, so the call is typed by hand. `pageToken` is checked by the callers'
 * tests and by the `pageToken` field of every list request in the protos.
 */
type PageTokenInfiniteQuery = <I extends DescMessage, O extends DescMessage>(
  schema: DescMethodUnary<I, O>,
  input: object,
  options: {
    pageParamKey: "pageToken";
    getNextPageParam: (
      last: MessageShape<O>,
      allPages: MessageShape<O>[],
      lastPageParam: unknown,
      allPageParams: unknown[],
    ) => string | undefined;
    enabled?: boolean;
    staleTime?: number;
    refetchOnMount: boolean | "always" | ((query: Query) => boolean | "always");
    refetchOnReconnect:
      boolean | "always" | ((query: Query) => boolean | "always");
    refetchOnWindowFocus:
      boolean | "always" | ((query: Query) => boolean | "always");
  },
) => UseInfiniteQueryResult<
  InfiniteData<MessageShape<O>, unknown>,
  ConnectError
>;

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
  query: Query,
  endsRepeated: (data: unknown) => boolean,
): boolean {
  return !(
    (query.state.status === "error" &&
      query.state.fetchMeta?.fetchMore?.direction === "forward") ||
    endsRepeated(query.state.data)
  );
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
  const canRefetchOnLifecycle = (cached: Query) =>
    canRefetchListOnLifecycle(cached, (cachedData) => {
      const chain = cachedData as InfiniteData<MessageShape<O>> | undefined;
      return hasRepeatedToken(
        chain && { pages: chain.pages.map(read), pageParams: chain.pageParams },
      );
    });
  const query = (useInfiniteQuery as unknown as PageTokenInfiniteQuery)(
    schema,
    { ...scope, pageSize, pageToken: "" },
    {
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
      enabled,
      ...(options?.staleTime !== undefined
        ? { staleTime: options.staleTime }
        : {}),
      refetchOnMount: options?.refetchOnMount ?? canRefetchOnLifecycle,
      refetchOnReconnect: options?.refetchOnReconnect ?? canRefetchOnLifecycle,
      refetchOnWindowFocus:
        options?.refetchOnWindowFocus ?? canRefetchOnLifecycle,
    },
  );
  // The rows of a chain that failed with a repeated token while its
  // replacement chain loads; see the recovery below.
  const [recoveryItems, setRecoveryItems] = useState<Item[] | undefined>();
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

  const seen = new Set<string>();
  const loadedItems: Item[] = [];
  for (const page of data?.pages ?? []) {
    for (const item of read(page).items) {
      const id = itemKey(item);
      if (!seen.has(id)) {
        seen.add(id);
        loadedItems.push(item);
      }
    }
  }
  // The recovery of a repeated token reads the list again from the first page
  // with the page count of the failed chain, so TanStack Query publishes each
  // page of the replacement chain as it arrives and a page that fails later
  // would leave an incomplete replacement. The replacement chain is complete
  // when its last page has an empty token and nothing is fetching or failed.
  // Until then the rows of the failed chain stay, and the replacement appears
  // together. A failed recovery keeps them, and the next retry or a later
  // successful chain ends the recovery.
  const recoveryComplete =
    !hasNextPage &&
    !repeatedToken &&
    fetchStatus === "idle" &&
    !isFetchNextPageError &&
    !isRefetchError;
  const recovering =
    recoveryItems !== undefined && data !== undefined && !recoveryComplete;
  useEffect(() => {
    if (
      recoveryItems !== undefined &&
      (data === undefined || recoveryComplete)
    ) {
      setRecoveryItems(undefined);
    }
  }, [recoveryItems, data, recoveryComplete]);
  const items = recovering ? recoveryItems : loadedItems;
  return {
    items,
    // A recovery still shows the rows of the failed chain, whose end the
    // server has not reported.
    isExhausted:
      !recovering && isListExhausted(data && { pages: data.pages.map(read) }),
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
      if (!repeatedToken) return fetchNextPage({ cancelRefetch: false });
      setRecoveryItems(items);
      return refetch({ cancelRefetch: false });
    },
  };
}
