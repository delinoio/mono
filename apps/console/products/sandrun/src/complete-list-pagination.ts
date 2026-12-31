// SPDX-License-Identifier: Apache-2.0
import type {
  InfiniteData,
  QueryFunction,
  QueryKey,
} from "@tanstack/react-query";

const pageTokensByFetch = new WeakMap<AbortSignal, Set<string>>();

export function rejectRepeatedPageToken<
  Page extends { nextPageToken: string },
  Key extends QueryKey,
>(queryPage: QueryFunction<Page, Key, string | undefined>, cycleError: Error) {
  return async (
    context: Parameters<QueryFunction<Page, Key, string | undefined>>[0],
  ): Promise<Page> => {
    const { client, pageParam, queryKey, signal } = context;
    let pageTokens = pageTokensByFetch.get(signal);
    if (pageTokens === undefined) {
      // React Query shares a signal across one fetch. A continuation starts
      // with the cached prefix. A refresh starts a new walk at the first page.
      const cached = pageParam
        ? client.getQueryData<InfiniteData<Page, string>>(queryKey)
        : undefined;
      pageTokens = new Set(cached?.pageParams);
      pageTokensByFetch.set(signal, pageTokens);
    }

    const page = await queryPage(context);
    if (pageParam) pageTokens.add(pageParam);
    if (page.nextPageToken && pageTokens.has(page.nextPageToken)) {
      throw cycleError;
    }
    return page;
  };
}

/**
 * The continuation token of a list page, unless the chain already used it. A
 * repeated token ends paging, so the control stops offering the next page
 * instead of sending the same token again.
 */
export function nextPageTokenUnlessRepeated(
  last: { nextPageToken: string },
  _pages: readonly unknown[],
  _lastPageParam: unknown,
  pageParams: readonly unknown[],
): string | undefined {
  return last.nextPageToken !== "" && !pageParams.includes(last.nextPageToken)
    ? last.nextPageToken
    : undefined;
}

/** Whether the loaded pages end with a continuation token that the chain used. */
export function hasRepeatedContinuation(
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
    last !== undefined &&
    last.nextPageToken !== "" &&
    data.pageParams.includes(last.nextPageToken)
  );
}

/**
 * Lists each loaded row once, at its first position, with the last loaded copy
 * of its data.
 */
export function uniqueRows<Page, Row>(
  pages: readonly Page[] | undefined,
  rowsOf: (page: Page) => readonly Row[],
  idOf: (row: Row) => string,
): Row[] {
  const rows = new Map<string, Row>();
  for (const page of pages ?? []) {
    for (const row of rowsOf(page)) rows.set(idOf(row), row);
  }
  return [...rows.values()];
}

export function refetchUnlessContinuationFailed(query: {
  state: {
    status: string;
    fetchMeta: { fetchMore?: { direction: string } } | null;
  };
}): boolean {
  // Let manual retry request the failed page after a route change, window
  // focus or reconnect. An automatic refresh would restart at the first page.
  return !(
    query.state.status === "error" &&
    query.state.fetchMeta?.fetchMore?.direction === "forward"
  );
}
