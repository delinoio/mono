// SPDX-License-Identifier: Apache-2.0
import type {
  DescMessage,
  DescMethodUnary,
  MessageInitShape,
  MessageShape,
} from "@bufbuild/protobuf";
import type { ConnectError } from "@connectrpc/connect";
import { useInfiniteQuery } from "@connectrpc/connect-query";
import type {
  InfiniteData,
  Query,
  UseInfiniteQueryResult,
} from "@tanstack/react-query";
import { useEffect } from "react";
import { LIST_PAGE_SIZE } from "./api.ts";

/** The page of a list RPC that this app reads completely. */
export interface ListPage<Item> {
  items: Item[];
  /** The continuation token; an empty string marks the last page. */
  nextPageToken: string;
}

/** The state of a list that is read through all of its pages. */
export interface AllPages<Item> {
  /** Every item that has loaded, in server order, without duplicates. */
  items: Item[];
  /** The first page is still loading. */
  isPending: boolean;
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
   * A request for a later page failed. The items of the earlier pages stay
   * and `retryContinuation` resumes at the failed page.
   */
  continuationError: unknown;
  refetch: () => Promise<unknown>;
  retryContinuation: () => Promise<unknown>;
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
    getNextPageParam: (last: MessageShape<O>) => string | undefined;
    refetchOnMount: (query: Query) => boolean;
    refetchOnReconnect: (query: Query) => boolean;
    refetchOnWindowFocus: (query: Query) => boolean;
  },
) => UseInfiniteQueryResult<
  InfiniteData<MessageShape<O>, unknown>,
  ConnectError
>;

/**
 * An automatic refetch starts at page one and can clear a continuation error.
 * Keep waiting for the user's retry while the cached query has a failed later
 * page. TanStack Query marks that failure with the `forward` direction of
 * `fetchMore`, as it does for `isFetchNextPageError`.
 */
function canRefetchListOnLifecycle(query: Query): boolean {
  return !(
    query.state.status === "error" &&
    query.state.fetchMeta?.fetchMore?.direction === "forward"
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
): AllPages<Item> {
  const query = (useInfiniteQuery as unknown as PageTokenInfiniteQuery)(
    schema,
    { ...scope, pageSize: LIST_PAGE_SIZE, pageToken: "" },
    {
      pageParamKey: "pageToken",
      getNextPageParam: (last) => read(last).nextPageToken || undefined,
      refetchOnMount: canRefetchListOnLifecycle,
      refetchOnReconnect: canRefetchListOnLifecycle,
      refetchOnWindowFocus: canRefetchListOnLifecycle,
    },
  );
  const {
    data,
    hasNextPage,
    fetchStatus,
    isFetchNextPageError,
    isRefetchError,
    fetchNextPage,
    refetch,
  } = query;
  // Read the next page as soon as the previous one has loaded. A failed page
  // stops the loop until the user retries it, so a failing server is not
  // called in a tight loop. A failed refresh stops it too until the retry.
  // Wait for an offline refresh to resume and settle. A refresh can also
  // start after render, so the continuation call must preserve that fetch.
  // A fast response can update the data without a render in the fetching state.
  useEffect(() => {
    if (
      hasNextPage &&
      fetchStatus === "idle" &&
      !isFetchNextPageError &&
      !isRefetchError
    ) {
      void fetchNextPage({ cancelRefetch: false });
    }
  }, [
    data,
    hasNextPage,
    fetchStatus,
    isFetchNextPageError,
    isRefetchError,
    fetchNextPage,
  ]);

  const seen = new Set<string>();
  const items: Item[] = [];
  for (const page of data?.pages ?? []) {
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
    isPending: query.isPending,
    error: query.isLoadingError ? query.error : undefined,
    // TanStack Query reports a failed next page as `isFetchNextPageError` and
    // not as `isRefetchError` (the observer excludes it), so the two errors
    // are distinct and a failed refresh is never also the continuation error.
    refreshError: isRefetchError ? query.error : undefined,
    // After a failed refresh the cache can still hold the token of its last
    // loaded page, but the effect above pauses until the retry, so nothing
    // is loading.
    isLoadingMore: hasNextPage && !isFetchNextPageError && !isRefetchError,
    continuationError: isFetchNextPageError ? query.error : undefined,
    refetch: () => refetch({ cancelRefetch: false }),
    retryContinuation: () => fetchNextPage({ cancelRefetch: false }),
  };
}
